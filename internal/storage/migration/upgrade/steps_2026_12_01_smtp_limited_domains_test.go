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
	"os"
	"testing"

	"github.com/goposta/posta/internal/models"
	"github.com/lib/pq"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSMTPCredentialLimitedDomainsBackfill(t *testing.T) {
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
	// Migrate the parent users table too: on a fresh database (CI) nothing
	// else has created it, and on a shared one the smtp_credentials FK to
	// users may already exist — so seed a real user and reference its ID
	// instead of assuming any fixed user ID exists.
	if err := db.AutoMigrate(&models.User{}, &models.SMTPCredential{}); err != nil {
		t.Skipf("skipping: cannot migrate test schema: %v", err)
	}
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })

	seedUser := models.User{Email: "backfill-seed@example.test", PasswordHash: "x", Name: "backfill seed"}
	if err := tx.Create(&seedUser).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}

	// Seed the legacy shapes: a single-scope credential with a scoped domain
	// (the row the backfill targets), a single-scope credential with an empty
	// domain (nothing to allowlist — stays single, fail-closed), and a
	// multiple-scope credential (untouched).
	rows := []models.SMTPCredential{
		{WorkspaceID: 3, UserID: seedUser.ID, Name: "legacy", Username: "backfill.single", DomainScope: "single", Domain: "Legacy.Example"},
		{WorkspaceID: 3, UserID: seedUser.ID, Name: "degenerate", Username: "backfill.empty", DomainScope: "single", Domain: ""},
		{WorkspaceID: 3, UserID: seedUser.ID, Name: "multi", Username: "backfill.multi", DomainScope: "multiple"},
	}
	for i := range rows {
		if err := tx.Create(&rows[i]).Error; err != nil {
			t.Fatalf("seed credential %q: %v", rows[i].Username, err)
		}
	}
	// Force a NULL array onto the multiple row to exercise the
	// belt-and-suspenders normalization branch.
	if err := tx.Exec(`UPDATE smtp_credentials SET allowed_domains = NULL WHERE username = ?`, "backfill.multi").Error; err != nil {
		t.Fatalf("null out allowed_domains: %v", err)
	}

	if err := applySMTPCredentialLimitedDomains(tx); err != nil {
		t.Fatalf("apply: %v", err)
	}

	var legacy models.SMTPCredential
	if err := tx.Where("username = ?", "backfill.single").First(&legacy).Error; err != nil {
		t.Fatalf("load legacy single row: %v", err)
	}
	if legacy.DomainScope != "limited" {
		t.Errorf("legacy single row scope = %q, want \"limited\"", legacy.DomainScope)
	}
	if want := (pq.StringArray{"legacy.example"}); len(legacy.AllowedDomains) != 1 || legacy.AllowedDomains[0] != want[0] {
		t.Errorf("legacy single row allowed_domains = %v, want [legacy.example] (the scoped domain, normalized)", legacy.AllowedDomains)
	}

	var degenerate models.SMTPCredential
	if err := tx.Where("username = ?", "backfill.empty").First(&degenerate).Error; err != nil {
		t.Fatalf("load empty-domain single row: %v", err)
	}
	if degenerate.DomainScope != "single" {
		t.Errorf("empty-domain single row scope = %q, want \"single\" (nothing to allowlist)", degenerate.DomainScope)
	}
	if len(degenerate.AllowedDomains) != 0 {
		t.Errorf("empty-domain single row allowed_domains = %v, want empty", degenerate.AllowedDomains)
	}

	var multi models.SMTPCredential
	if err := tx.Where("username = ?", "backfill.multi").First(&multi).Error; err != nil {
		t.Fatalf("load multiple row: %v", err)
	}
	if multi.DomainScope != "multiple" {
		t.Errorf("multiple row scope = %q, want \"multiple\" (untouched)", multi.DomainScope)
	}
	if len(multi.AllowedDomains) != 0 {
		t.Errorf("multiple row allowed_domains = %v, want empty (NULL normalized to '{}')", multi.AllowedDomains)
	}
}

func TestSMTPCredentialLimitedDomainsStepIsRegistered(t *testing.T) {
	for _, s := range Registry() {
		if s.ID == "2026-12-01-smtp-credential-limited-domains" {
			return
		}
	}
	t.Fatal(`upgrade step "2026-12-01-smtp-credential-limited-domains" is not registered`)
}
