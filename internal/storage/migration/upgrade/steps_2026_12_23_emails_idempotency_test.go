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
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/goposta/posta/internal/models"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// TestEmailsIdempotencyKeyStepProvisionsColumnAndUniqueIndex runs the GAP-05
// step against a real Postgres (TEST_DATABASE_DSN): starting from a
// pre-GAP-05 shape — the column and its unique index dropped — the step must
// provision both, keyless rows must never conflict (Postgres treats NULLs as
// distinct), and a repeated (workspace_id, idempotency_key) pair must violate
// the unique index while a different key — and the same key with a NULL
// workspace — must not.
func TestEmailsIdempotencyKeyStepProvisionsColumnAndUniqueIndex(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_DSN")
	if dsn == "" {
		dsn = "host=localhost user=posta password=posta dbname=posta port=5432 sslmode=disable"
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger:                                   logger.Default.LogMode(logger.Silent),
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	if err != nil {
		t.Skipf("skipping: no test database available: %v", err)
	}
	if err := db.AutoMigrate(&models.User{}, &models.Email{}); err != nil {
		t.Skipf("skipping: cannot migrate test schema: %v", err)
	}
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })

	seedUser := models.User{Email: "idem-step@example.test", PasswordHash: "x", Name: "idem step"}
	if err := tx.Create(&seedUser).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}

	// Simulate a deployed instance from before the feature: the model tags
	// provision the column and index on fresh installs and on migrate, but the
	// upgrade step must be able to create both on its own.
	if err := tx.Exec(`DROP INDEX IF EXISTS idx_emails_workspace_idempotency`).Error; err != nil {
		t.Fatalf("drop index: %v", err)
	}
	if err := tx.Exec(`ALTER TABLE emails DROP COLUMN IF EXISTS idempotency_key`).Error; err != nil {
		t.Fatalf("drop column: %v", err)
	}

	// Seed legacy rows via raw SQL: gorm's Create binds every model column,
	// including the just-dropped one. Two keyless rows share a workspace —
	// the shape every pre-existing row has.
	insertLegacy := `INSERT INTO emails (user_id, sender, recipients, subject, workspace_id) VALUES (?, ?, ARRAY['rcpt@example.test']::text[], ?, ?)`
	for _, subject := range []string{"idem-step-a", "idem-step-b"} {
		if err := tx.Exec(insertLegacy, seedUser.ID, "legacy@example.test", subject, int64(4242)).Error; err != nil {
			t.Fatalf("seed legacy email %q: %v", subject, err)
		}
	}

	if err := applyEmailsIdempotencyKey(tx); err != nil {
		t.Fatalf("apply: %v", err)
	}

	// The column exists and is nullable.
	var isNullable string
	if err := tx.Raw(
		`SELECT is_nullable FROM information_schema.columns WHERE table_name = 'emails' AND column_name = 'idempotency_key'`,
	).Scan(&isNullable).Error; err != nil {
		t.Fatalf("read column metadata: %v", err)
	}
	if isNullable != "YES" {
		t.Errorf("emails.idempotency_key is_nullable = %q, want YES", isNullable)
	}

	// The per-workspace unique index exists — unique, on the exact column pair.
	var indexDef string
	if err := tx.Raw(
		`SELECT indexdef FROM pg_indexes WHERE indexname = 'idx_emails_workspace_idempotency'`,
	).Scan(&indexDef).Error; err != nil {
		t.Fatalf("read index def: %v", err)
	}
	if indexDef == "" {
		t.Fatalf("idx_emails_workspace_idempotency was not created")
	}
	for _, want := range []string{"UNIQUE", "(workspace_id, idempotency_key)"} {
		if !strings.Contains(indexDef, want) {
			t.Errorf("indexdef %q misses %q", indexDef, want)
		}
	}

	// A key on one row: the same (workspace, key) pair is refused by the index.
	if err := tx.Exec(`UPDATE emails SET idempotency_key = 'replay-1' WHERE subject = 'idem-step-a'`).Error; err != nil {
		t.Fatalf("stamp key: %v", err)
	}
	insertKeyed := `INSERT INTO emails (user_id, sender, recipients, subject, workspace_id, idempotency_key) VALUES (?, ?, ARRAY['rcpt@example.test']::text[], ?, ?, ?)`
	// The probe runs inside a savepoint: the expected unique violation aborts
	// the surrounding transaction (SQLSTATE 25P02) until rolled back, and the
	// assertions after it still need a live transaction.
	if err := tx.Exec(`SAVEPOINT idem_conflict_probe`).Error; err != nil {
		t.Fatalf("savepoint: %v", err)
	}
	err = tx.Exec(insertKeyed, seedUser.ID, "conflict@example.test", "idem-step-conflict", int64(4242), "replay-1").Error
	if err == nil {
		t.Fatalf("second insert with the same (workspace, key) was accepted; the unique index does not enforce")
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		t.Errorf("conflicting insert err = %v, want a 23505 unique violation", err)
	}
	if err := tx.Exec(`ROLLBACK TO SAVEPOINT idem_conflict_probe`).Error; err != nil {
		t.Fatalf("rollback to savepoint: %v", err)
	}
	if err := tx.Exec(`RELEASE SAVEPOINT idem_conflict_probe`).Error; err != nil {
		t.Fatalf("release savepoint: %v", err)
	}

	// A different key in the same workspace is accepted.
	if err := tx.Exec(insertKeyed, seedUser.ID, "other@example.test", "idem-step-other", int64(4242), "replay-2").Error; err != nil {
		t.Errorf("different key in the same workspace: err = %v, want accepted", err)
	}
	// The same key with a NULL workspace is accepted: Postgres treats NULLs as
	// distinct, so legacy personal-mode rows never conflict on the index (the
	// send path's pre-check lookup covers them).
	if err := tx.Exec(insertKeyed, seedUser.ID, "personal@example.test", "idem-step-personal", nil, "replay-1").Error; err != nil {
		t.Errorf("same key with NULL workspace err = %v, want accepted (NULLs distinct)", err)
	}
	// The pre-existing keyless row is untouched and still keyless (its sibling
	// idem-step-a was keyed above; the two step-created rows carry keys).
	var keyless int64
	if err := tx.Raw(
		`SELECT count(*) FROM emails WHERE workspace_id = ? AND idempotency_key IS NULL`, int64(4242),
	).Scan(&keyless).Error; err != nil {
		t.Fatalf("count keyless: %v", err)
	}
	if keyless != 1 {
		t.Errorf("keyless rows = %d, want the 1 pre-existing legacy row untouched", keyless)
	}
}
