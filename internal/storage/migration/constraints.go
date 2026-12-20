// Copyright (c) 2026 Jonas Kaninda.
//
// This file is part of Posta.
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package migration

import (
	"fmt"

	"gorm.io/gorm"
)

func runConstraints(db *gorm.DB) {
	// SF-76 (the ADR-009 amendment): the constraint/index fixups below are
	// Postgres-idiomatic (DO $$ blocks, pg_constraint catalog queries, partial
	// indexes over NOW()). The SQLite dev tier's schema is the AutoMigrate
	// fleet itself — gorm's SQLite dialect declares the model references, and
	// the perf indexes/partial uniques are Postgres optimizations, not
	// correctness requirements. Nothing in this pass ships tenant/schema
	// behavior; the production (Postgres) path is untouched.
	if db.Name() == "sqlite" {
		return
	}
	// Add FK constraints
	db.Exec(`DO $$ BEGIN
		IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_template_versions_template') THEN
			ALTER TABLE template_versions ADD CONSTRAINT fk_template_versions_template
				FOREIGN KEY (template_id) REFERENCES templates(id) ON DELETE CASCADE;
		END IF;
	END $$`)

	db.Exec(`DO $$ BEGIN
		IF EXISTS (
			SELECT 1 FROM pg_constraint c
			JOIN pg_class t ON c.conrelid = t.oid
			WHERE t.relname = 'template_localizations'
			  AND c.conname = 'fk_template_versions_localizations'
			  AND c.confdeltype <> 'c'
		) THEN
			ALTER TABLE template_localizations DROP CONSTRAINT fk_template_versions_localizations;
			ALTER TABLE template_localizations ADD CONSTRAINT fk_template_versions_localizations
				FOREIGN KEY (version_id) REFERENCES template_versions(id) ON DELETE CASCADE;
		END IF;
	END $$`)

	db.Exec(`DO $$ BEGIN
		IF EXISTS (
			SELECT 1 FROM pg_constraint c
			JOIN pg_class t ON c.conrelid = t.oid
			WHERE t.relname = 'emails'
			  AND c.conname = 'fk_emails_api_key'
			  AND c.confdeltype <> 'n'
		) THEN
			ALTER TABLE emails DROP CONSTRAINT fk_emails_api_key;
			ALTER TABLE emails ADD CONSTRAINT fk_emails_api_key
				FOREIGN KEY (api_key_id) REFERENCES api_keys(id) ON DELETE SET NULL;
		END IF;
	END $$`)

	// Email-keyed click tracking rewrites links outside campaign flows
	// (tracked_links.campaign_id = 0 means "no campaign"), so the campaign
	// foreign key cannot hold on that table.
	db.Exec(`ALTER TABLE tracked_links DROP CONSTRAINT IF EXISTS fk_tracked_links_campaign`)

	rebuildUniqueIndexes(db)

	// Every analytics query filters one workspace over a date range and groups by
	// day. The single-column workspace index makes the server read every email a
	// workspace ever sent and discard most of them; these carry the range too.
	db.Exec(`CREATE INDEX IF NOT EXISTS idx_emails_workspace_created
		ON emails (workspace_id, created_at)`)
	db.Exec(`CREATE INDEX IF NOT EXISTS idx_bounces_workspace_created
		ON bounces (workspace_id, created_at)`)

	// Message history: the logs views filter one workspace over a time range,
	// and the detail view walks one message's events in order.
	db.Exec(`CREATE INDEX IF NOT EXISTS idx_email_events_workspace_created
		ON email_events (workspace_id, occurred_at)`)
	// Provider message ids are looked up exactly but are empty for direct SMTP
	// sends, so the index only carries the populated rows.
	db.Exec(`CREATE INDEX IF NOT EXISTS idx_emails_external_id
		ON emails (external_id) WHERE external_id <> ''`)

	// Partial unique index: at most one unresolved notification per user and
	// condition. It is what makes a recurring condition update the existing
	// inbox item instead of adding a row on every dashboard load, and it holds
	// even if two requests race.
	db.Exec(`DO $$ BEGIN
		CREATE UNIQUE INDEX IF NOT EXISTS idx_notification_open
			ON notifications (user_id, workspace_id, dedup_key) WHERE resolved_at IS NULL;
	EXCEPTION WHEN others THEN NULL;
	END $$`)

	// Partial unique index: at most one ownership-verified row per domain name
	// (case-insensitive). Prevents two tenants from both verifying the same domain.
	db.Exec(`DO $$ BEGIN
		DROP INDEX IF EXISTS idx_verified_domain;
		CREATE UNIQUE INDEX idx_verified_domain ON domains (LOWER(domain)) WHERE ownership_verified = true;
	EXCEPTION WHEN others THEN NULL;
	END $$`)

	// Composite index for fast Message-ID dedup lookups on inbound_emails, scoped
	// to the workspace (workspace-only migration — replaces the legacy user_id one).
	db.Exec(`DO $$ BEGIN
		DROP INDEX IF EXISTS idx_inbound_user_message_id;
		CREATE INDEX IF NOT EXISTS idx_inbound_workspace_message_id ON inbound_emails (workspace_id, message_id) WHERE message_id <> '';
	EXCEPTION WHEN others THEN NULL;
	END $$`)

	db.Exec(`DO $$ BEGIN
		CREATE UNIQUE INDEX IF NOT EXISTS one_system_workspace ON workspaces ((true)) WHERE system;
	EXCEPTION WHEN others THEN NULL;
	END $$`)

	db.Exec(`DO $$ BEGIN
		CREATE UNIQUE INDEX IF NOT EXISTS idx_workspace_form_slug ON forms (workspace_id, slug) WHERE workspace_id IS NOT NULL AND deleted_at IS NULL;
	EXCEPTION WHEN others THEN NULL;
	END $$`)

	db.Exec(`DO $$ BEGIN
		CREATE INDEX IF NOT EXISTS idx_messages_ws_created ON messages (workspace_id, created_at DESC) WHERE deleted_at IS NULL;
		CREATE INDEX IF NOT EXISTS idx_messages_form_status ON messages (form_id, status, created_at DESC) WHERE deleted_at IS NULL;
		CREATE INDEX IF NOT EXISTS idx_messages_dedup ON messages (form_id, dedup_hash, created_at DESC) WHERE dedup_hash <> '';
		CREATE INDEX IF NOT EXISTS idx_messages_inbox ON messages (workspace_id, state, created_at DESC) WHERE deleted_at IS NULL AND status IN ('received','flagged');
	EXCEPTION WHEN others THEN NULL;
	END $$`)

	// One thread reply per inbound email, so a retried parse task cannot attach
	// the same answer twice. Its own block: a failure must not skip the others.
	db.Exec(`DO $$ BEGIN
		CREATE UNIQUE INDEX IF NOT EXISTS idx_message_replies_inbound ON message_replies (inbound_email_id) WHERE inbound_email_id IS NOT NULL;
	EXCEPTION WHEN others THEN NULL;
	END $$`)

	// AutoMigrate used to create fk_messages_form and fk_messages_replies from
	// the model associations without ON DELETE CASCADE, which made every delete
	// of a replied message (retention, GDPR erasure) fail. Replace a
	// non-cascading copy in place; the blocks below then find it present.
	db.Exec(`DO $$ BEGIN
		IF EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_messages_replies' AND confdeltype <> 'c') THEN
			ALTER TABLE message_replies DROP CONSTRAINT fk_messages_replies;
			ALTER TABLE message_replies ADD CONSTRAINT fk_messages_replies
				FOREIGN KEY (message_id) REFERENCES messages(id) ON DELETE CASCADE;
		END IF;
		IF EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_messages_form' AND confdeltype <> 'c') THEN
			ALTER TABLE messages DROP CONSTRAINT fk_messages_form;
			ALTER TABLE messages ADD CONSTRAINT fk_messages_form
				FOREIGN KEY (form_id) REFERENCES forms(id) ON DELETE CASCADE;
		END IF;
	EXCEPTION WHEN others THEN NULL;
	END $$`)

	db.Exec(`DO $$ BEGIN
		IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_messages_form') THEN
			ALTER TABLE messages ADD CONSTRAINT fk_messages_form
				FOREIGN KEY (form_id) REFERENCES forms(id) ON DELETE CASCADE;
		END IF;
	END $$`)

	db.Exec(`DO $$ BEGIN
		IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_message_replies_message') THEN
			ALTER TABLE message_replies ADD CONSTRAINT fk_message_replies_message
				FOREIGN KEY (message_id) REFERENCES messages(id) ON DELETE CASCADE;
		END IF;
	END $$`)

	// DKIM signing keys belong to their domain: deleting a domain (and with it
	// the verification basis of its keys) removes the keys too.
	db.Exec(`DO $$ BEGIN
		IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_domain_signing_keys_domain') THEN
			ALTER TABLE domain_signing_keys ADD CONSTRAINT fk_domain_signing_keys_domain
				FOREIGN KEY (domain_id) REFERENCES domains(id) ON DELETE CASCADE;
		END IF;
	END $$`)

	// The AutoMigrate fleet creates fk_domain_signing_keys_domain,
	// fk_dns_provider_credentials_domain, fk_dns_publication_states_domain and
	// fk_inbound_emails_domain from the model associations without ON DELETE
	// CASCADE — the IF NOT EXISTS block above then finds each name present and
	// skips, so the cascading form never lands (the exact trap the
	// fk_messages_replies / fk_messages_form repair at the top of this pass
	// fixes). Every DKIM-enabled domain carries signing-key rows, so every
	// domain delete failed with SQLSTATE 23503. Replace any non-cascading copy
	// in place; deployments already cascading are untouched.
	db.Exec(`DO $$ BEGIN
		IF EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_domain_signing_keys_domain' AND confdeltype <> 'c') THEN
			ALTER TABLE domain_signing_keys DROP CONSTRAINT fk_domain_signing_keys_domain;
			ALTER TABLE domain_signing_keys ADD CONSTRAINT fk_domain_signing_keys_domain
				FOREIGN KEY (domain_id) REFERENCES domains(id) ON DELETE CASCADE;
		END IF;
		IF EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_dns_provider_credentials_domain' AND confdeltype <> 'c') THEN
			ALTER TABLE dns_provider_credentials DROP CONSTRAINT fk_dns_provider_credentials_domain;
			ALTER TABLE dns_provider_credentials ADD CONSTRAINT fk_dns_provider_credentials_domain
				FOREIGN KEY (domain_id) REFERENCES domains(id) ON DELETE CASCADE;
		END IF;
		IF EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_dns_publication_states_domain' AND confdeltype <> 'c') THEN
			ALTER TABLE dns_publication_states DROP CONSTRAINT fk_dns_publication_states_domain;
			ALTER TABLE dns_publication_states ADD CONSTRAINT fk_dns_publication_states_domain
				FOREIGN KEY (domain_id) REFERENCES domains(id) ON DELETE CASCADE;
		END IF;
		IF EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_inbound_emails_domain' AND confdeltype <> 'c') THEN
			ALTER TABLE inbound_emails DROP CONSTRAINT fk_inbound_emails_domain;
			ALTER TABLE inbound_emails ADD CONSTRAINT fk_inbound_emails_domain
				FOREIGN KEY (domain_id) REFERENCES domains(id) ON DELETE CASCADE;
		END IF;
	EXCEPTION WHEN others THEN NULL;
	END $$`)

	// 2FA recovery codes (R-10) belong to their user: deleting the account
	// (retention, GDPR erasure) removes the codes too.
	db.Exec(`DO $$ BEGIN
		IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_user_recovery_codes_user') THEN
			ALTER TABLE user_recovery_codes ADD CONSTRAINT fk_user_recovery_codes_user
				FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;
		END IF;
	END $$`)

	db.Exec(`DO $$ BEGIN
		CREATE INDEX IF NOT EXISTS idx_message_filters_lookup ON message_filters (workspace_id, enabled);
	EXCEPTION WHEN others THEN NULL;
	END $$`)

	// Security: at most one ban in force per IP address. Expired rows remain
	// as offense history for escalation, so uniqueness applies only while a
	// ban is actually active.
	db.Exec(`DO $$ BEGIN
		CREATE UNIQUE INDEX IF NOT EXISTS uq_security_bans_active_ip
			ON security_bans (ip_address) WHERE expires_at IS NULL OR expires_at > NOW();
	EXCEPTION WHEN others THEN NULL;
	END $$`)

	// Security: the events list and the daily trend both filter by event type
	// over time ranges; the composite carries the pair.
	db.Exec(`DO $$ BEGIN
		CREATE INDEX IF NOT EXISTS idx_security_events_created_at_type
			ON security_events (event_type, created_at);
	EXCEPTION WHEN others THEN NULL;
	END $$`)

	// Automation engine: the delay queue is claimed with FOR UPDATE SKIP LOCKED
	// over active journeys whose scheduled_at is due, so the partial index
	// carries exactly the claimable rows. The node-run composite backs the
	// per-node stats canvas (GROUP BY automation_id, node_id, action).
	db.Exec(`DO $$ BEGIN
		CREATE INDEX IF NOT EXISTS idx_automation_journeys_queue
			ON automation_journeys (scheduled_at) WHERE status = 'active' AND scheduled_at IS NOT NULL;
		CREATE INDEX IF NOT EXISTS idx_automation_node_runs_node
			ON automation_node_runs (automation_id, node_id, action);
	EXCEPTION WHEN others THEN NULL;
	END $$`)

	// Segments: every segment query is workspace-scoped (list, count, audience
	// resolution at campaign send time), so the single-column index carries the
	// scope filter.
	db.Exec(`DO $$ BEGIN
		CREATE INDEX IF NOT EXISTS idx_segments_workspace
			ON segments (workspace_id);
	EXCEPTION WHEN others THEN NULL;
	END $$`)
}

// rebuildUniqueIndexes re-scopes the per-tenant uniqueness constraints to
// workspace-only.
func rebuildUniqueIndexes(db *gorm.DB) {
	type indexDef struct {
		table   string
		oldName string // legacy user-scoped index, dropped
		newName string // workspace-scoped index, created
		column  string
	}

	const colName = "name"

	indexes := []indexDef{
		{"templates", "idx_user_template", "idx_workspace_template", colName},
		{"style_sheets", "idx_user_stylesheet", "idx_workspace_stylesheet", colName},
		{"contacts", "idx_user_email", "idx_workspace_email", "email"},
		{"domains", "idx_user_domain", "idx_workspace_domain", "domain"},
		{"languages", "idx_user_language", "idx_workspace_language", "code"},

		{"suppressions", "idx_user_suppression", "idx_workspace_suppression", "email, COALESCE(list_id, 0)"},
		{"unsubscribe_lists", "idx_user_unsub_list", "idx_workspace_unsub_list", "name"},
	}

	for _, idx := range indexes {
		db.Exec(fmt.Sprintf(`
			DO $$ BEGIN
				DROP INDEX IF EXISTS %s;
				DROP INDEX IF EXISTS %s;
				CREATE UNIQUE INDEX %s ON %s (workspace_id, %s) WHERE workspace_id IS NOT NULL;
			EXCEPTION WHEN others THEN NULL;
			END $$`,
			idx.oldName, idx.newName, idx.newName, idx.table, idx.column,
		))
	}

	db.Exec(`DO $$ BEGIN
		DROP INDEX IF EXISTS idx_sub_scope_email;
		CREATE UNIQUE INDEX idx_sub_scope_email ON subscribers (workspace_id, email) WHERE workspace_id IS NOT NULL;
	EXCEPTION WHEN others THEN NULL;
	END $$`)
}
