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
	"os"
	"testing"
	"time"

	"github.com/goposta/posta/internal/models"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestEmailsUpdatedAtBackfill(t *testing.T) {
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

	seedUser := models.User{Email: "updated-at-backfill@example.test", PasswordHash: "x", Name: "updated-at backfill"}
	if err := tx.Create(&seedUser).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}

	// Seed the legacy shapes the backfill targets: rows with a NULL
	// updated_at — one sent (backfills from sent_at), one unsent (backfills
	// from created_at) — plus a row that already carries a timestamp, which
	// must keep its value. The exact timestamps are forced via SQL because
	// gorm auto-touches updated_at/created_at on Create once the model
	// declares the field.
	sent := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	created := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	kept := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	rows := []models.Email{
		{UserID: seedUser.ID, Sender: "a@example.test", Recipients: []string{"x@example.test"}, Subject: "sent", Status: models.EmailStatusSent},
		{UserID: seedUser.ID, Sender: "b@example.test", Recipients: []string{"x@example.test"}, Subject: "unsent", Status: models.EmailStatusQueued},
		{UserID: seedUser.ID, Sender: "c@example.test", Recipients: []string{"x@example.test"}, Subject: "kept", Status: models.EmailStatusQueued},
	}
	for i := range rows {
		if err := tx.Create(&rows[i]).Error; err != nil {
			t.Fatalf("seed email %q: %v", rows[i].Subject, err)
		}
	}
	shapes := []string{
		// Legacy NULL rows: backfill sources are sent_at (delivered mail) or
		// created_at (never sent).
		fmt.Sprintf(`UPDATE emails SET created_at = '%s', sent_at = '%s', updated_at = NULL WHERE subject = 'sent'`, created.Format(time.RFC3339), sent.Format(time.RFC3339)),
		fmt.Sprintf(`UPDATE emails SET created_at = '%s', sent_at = NULL, updated_at = NULL WHERE subject = 'unsent'`, created.Format(time.RFC3339)),
		// A row that already carries a value: the backfill must leave it.
		fmt.Sprintf(`UPDATE emails SET created_at = '%s', sent_at = NULL, updated_at = '%s' WHERE subject = 'kept'`, created.Format(time.RFC3339), kept.Format(time.RFC3339)),
	}
	for _, stmt := range shapes {
		if err := tx.Exec(stmt).Error; err != nil {
			t.Fatalf("seed shape: %v", err)
		}
	}

	if err := applyEmailsUpdatedAt(tx); err != nil {
		t.Fatalf("apply: %v", err)
	}

	var sentBackfill, unsentBackfill, keptValue time.Time
	if err := tx.Raw(`SELECT updated_at FROM emails WHERE subject = 'sent'`).Scan(&sentBackfill).Error; err != nil {
		t.Fatalf("read sent: %v", err)
	}
	if err := tx.Raw(`SELECT updated_at FROM emails WHERE subject = 'unsent'`).Scan(&unsentBackfill).Error; err != nil {
		t.Fatalf("read unsent: %v", err)
	}
	if err := tx.Raw(`SELECT updated_at FROM emails WHERE subject = 'kept'`).Scan(&keptValue).Error; err != nil {
		t.Fatalf("read kept: %v", err)
	}
	if !sentBackfill.Equal(sent) {
		t.Errorf("sent row updated_at = %v, want the sent_at value %v", sentBackfill, sent)
	}
	if !unsentBackfill.Equal(created) {
		t.Errorf("unsent row updated_at = %v, want the created_at value %v", unsentBackfill, created)
	}
	if !keptValue.Equal(kept) {
		t.Errorf("kept row updated_at = %v, want the pre-existing value %v left untouched", keptValue, kept)
	}
}
