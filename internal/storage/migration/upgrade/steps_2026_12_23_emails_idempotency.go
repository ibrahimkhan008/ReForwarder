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

package upgrade

import (
	"fmt"

	"gorm.io/gorm"
)

// applyEmailsIdempotencyKey provisions the caller-supplied idempotency keys on
// transactional sends (GAP-05, INF-031): a nullable emails.idempotency_key
// column plus the per-workspace unique index that makes two concurrent
// same-key sends unable to both insert — the loser re-fetches and replays the
// winner's row. Both statements are idempotent and purely additive.
//
// Postgres unique indexes treat NULLs as distinct, so the index never
// conflicts on the keyless rows that dominate the table (every pre-existing
// row starts NULL, as does every row sent without the Idempotency-Key
// header). The same NULLs-distinct rule applies to workspace_id: rows sent
// from a legacy personal-mode context (NULL workspace) are deduped only by
// the send path's pre-check lookup, never atomically by the index.
//
// The Email AutoMigrate declares the same column and index from the model
// tags, so fresh installs — whose step registry is sealed without applying —
// get both from boot; this step covers existing deployments and any drift.
func applyEmailsIdempotencyKey(tx *gorm.DB) error {
	if err := tx.Exec(
		`ALTER TABLE emails ADD COLUMN IF NOT EXISTS idempotency_key varchar(255)`,
	).Error; err != nil {
		return fmt.Errorf("add nullable emails.idempotency_key column: %w", err)
	}
	if err := tx.Exec(
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_emails_workspace_idempotency ON emails (workspace_id, idempotency_key)`,
	).Error; err != nil {
		return fmt.Errorf("add emails per-workspace idempotency unique index: %w", err)
	}
	return nil
}
