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
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program. If not, see <https://www.gnu.org/licenses/>.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package repositories

import (
	"errors"
	"os"
	"testing"

	"github.com/goposta/posta/internal/models"
	"github.com/lib/pq"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// idemRepoDB opens the shared test Postgres (TEST_DATABASE_DSN) with the
// email schema migrated — the column and the per-workspace unique index come
// from the model tags — and hands out a transaction that is rolled back on
// cleanup, so each test starts from a clean slice of the emails table. The
// concurrent-duplicate semantics under test (a real unique violation and the
// re-fetch of the winner's row) need a real engine: the fake-driver suites
// cannot reproduce a unique violation faithfully. The handle is the pool, not
// a wrapping transaction: a failed statement aborts a Postgres transaction
// (SQLSTATE 25P02) until rollback, which would kill the race resolution's
// re-fetch — statement-per-connection is the shape production runs, and
// idemCleanup removes a test's rows by its seeded user.
func idemRepoDB(t *testing.T) *gorm.DB {
	t.Helper()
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
	return db
}

// idemCleanup registers the cleanup for one idempotency test: every row the
// test creates hangs off its seeded user.
func idemCleanup(t *testing.T, db *gorm.DB, userID uint) {
	t.Cleanup(func() {
		db.Where("user_id = ?", userID).Delete(&models.Email{})
		db.Delete(&models.User{}, userID)
	})
}

func idemKeyPtr(key string) *string { return &key }

// TestEmailCreateWithIdempotencyKeyCreatesThenReplaysWinnerRow is the GAP-05
// storage contract: create with a key persists the row and the keyed lookup
// returns that same row; a second CreateWithIdempotencyKey with the same
// (workspace, key) loses the unique index, re-fetches the winner's row and
// reports existed=true — while a different key creates a new email and keyless
// rows never conflict (NULLs distinct).
func TestEmailCreateWithIdempotencyKeyCreatesThenReplaysWinnerRow(t *testing.T) {
	db := idemRepoDB(t)
	repo := NewEmailRepository(db)
	user := createUser(t, db, "idem-repo-owner@test.local")
	idemCleanup(t, db, user)
	ws := uintPtr(777)

	first := &models.Email{
		UserID:         user,
		WorkspaceID:    ws,
		Sender:         "noreply@example.test",
		Recipients:     pq.StringArray{"rcpt@example.test"},
		Subject:        "idem first",
		IdempotencyKey: idemKeyPtr("send-retry-1"),
	}
	row, existed, err := repo.CreateWithIdempotencyKey(first)
	if err != nil {
		t.Fatalf("create with key: %v", err)
	}
	if existed {
		t.Fatalf("first create with an unseen key reported existed=true")
	}
	if row.UUID == "" {
		t.Fatalf("created row carries no uuid")
	}

	// The keyed lookup resolves exactly the created row.
	found, err := repo.FindByIdempotencyKey(ws, "send-retry-1")
	if err != nil {
		t.Fatalf("FindByIdempotencyKey: %v", err)
	}
	if found.UUID != row.UUID || found.ID != row.ID {
		t.Errorf("lookup returned uuid %s (id %d), want the created row %s (id %d)", found.UUID, found.ID, row.UUID, row.ID)
	}

	// The concurrent-duplicate path: a second sender with the same key loses
	// the unique index and is answered with the winner's row — no duplicate
	// email exists for the pair.
	loser := &models.Email{
		UserID:         user,
		WorkspaceID:    ws,
		Sender:         "noreply@example.test",
		Recipients:     pq.StringArray{"other@example.test"},
		Subject:        "second",
		IdempotencyKey: idemKeyPtr("send-retry-1"),
	}
	replayed, existedAgain, err := repo.CreateWithIdempotencyKey(loser)
	if err != nil {
		t.Fatalf("conflicting create: %v", err)
	}
	if !existedAgain {
		t.Fatalf("conflicting create reported existed=false; the violation was not resolved")
	}
	if replayed.UUID != row.UUID {
		t.Errorf("replayed uuid = %s, want the winner's %s", replayed.UUID, row.UUID)
	}
	var keyedCount int64
	if err := db.Model(&models.Email{}).Where("workspace_id = ? AND idempotency_key = ?", int64(777), "send-retry-1").Count(&keyedCount).Error; err != nil {
		t.Fatalf("count keyed rows: %v", err)
	}
	if keyedCount != 1 {
		t.Errorf("rows with key send-retry-1 = %d, want exactly 1", keyedCount)
	}

	// A different key creates a new email.
	second := &models.Email{
		UserID:         user,
		WorkspaceID:    ws,
		Sender:         "noreply@example.test",
		Recipients:     pq.StringArray{"rcpt@example.test"},
		Subject:        "different key",
		IdempotencyKey: idemKeyPtr("send-retry-2"),
	}
	row3, existed3, err := repo.CreateWithIdempotencyKey(second)
	if err != nil {
		t.Fatalf("create with a different key: %v", err)
	}
	if existed3 {
		t.Errorf("create with a fresh key reported existed=true")
	}
	if row3.UUID == row.UUID {
		t.Errorf("different key replayed the same email %s, want a new row", row3.UUID)
	}

	// Keyless rows never conflict: Postgres treats NULLs as distinct.
	for i := 0; i < 2; i++ {
		keyless := &models.Email{
			UserID:      user,
			WorkspaceID: ws,
			Sender:      "noreply@example.test",
			Recipients:  pq.StringArray{"rcpt@example.test"},
			Subject:     "keyless",
		}
		if _, existed, err := repo.CreateWithIdempotencyKey(keyless); err != nil || existed {
			t.Errorf("keyless create %d: err = %v, existed = %v, want a plain create", i, err, existed)
		}
	}
}

// TestEmailFindByIdempotencyKeyIsWorkspaceScopedAndCaseSensitive pins the key
// scope (GAP-05): a key is invisible from another workspace and from a
// personal-mode (NULL workspace) lookup, and keys compare case-sensitively.
func TestEmailFindByIdempotencyKeyIsWorkspaceScopedAndCaseSensitive(t *testing.T) {
	db := idemRepoDB(t)
	repo := NewEmailRepository(db)
	user := createUser(t, db, "idem-scope-owner@test.local")
	idemCleanup(t, db, user)

	first := &models.Email{
		UserID:         user,
		WorkspaceID:    uintPtr(888),
		Sender:         "noreply@example.test",
		Recipients:     pq.StringArray{"rcpt@example.test"},
		Subject:        "scoped",
		IdempotencyKey: idemKeyPtr("shared"),
	}
	if _, _, err := repo.CreateWithIdempotencyKey(first); err != nil {
		t.Fatalf("create: %v", err)
	}

	found, err := repo.FindByIdempotencyKey(uintPtr(888), "shared")
	if err != nil {
		t.Fatalf("same-workspace lookup: %v", err)
	}
	if found.UUID != first.UUID {
		t.Errorf("lookup uuid = %s, want %s", found.UUID, first.UUID)
	}

	for _, tc := range []struct {
		name        string
		workspaceID *uint
		key         string
	}{
		{"another workspace", uintPtr(889), "shared"},
		{"personal-mode lookup (NULL workspace)", nil, "shared"},
		{"different case", uintPtr(888), "Shared"},
	} {
		if _, err := repo.FindByIdempotencyKey(tc.workspaceID, tc.key); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Errorf("%s: err = %v, want gorm.ErrRecordNotFound", tc.name, err)
		}
	}
}
