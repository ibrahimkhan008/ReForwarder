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
	"testing"
	"time"

	"github.com/goposta/posta/internal/models"
	"github.com/lib/pq"
)

// ListMessagesForExport (the GAP-27 message-history CSV export's read) needs a
// real engine: the recipient filter compiles an unnest() over the text[]
// column, the scope filter must exclude foreign workspaces, and the row
// fidelity the CSV mapping downstream depends on — commas, double quotes and
// newlines inside values surviving the driver untouched — cannot be faithfully
// reproduced by the fake-driver suites. Posture: testDB's shared Postgres,
// rows hung off a seeded user and removed on cleanup (idemRepoDB's shape).

func TestListMessagesForExportScopesAndFilters(t *testing.T) {
	db := testDB(t)
	if err := db.AutoMigrate(&models.Email{}); err != nil {
		t.Skipf("skipping: cannot migrate email test schema: %v", err)
	}
	repo := NewEmailRepository(db)
	user := createUser(t, db, "msg-export-owner@test.local")
	t.Cleanup(func() {
		db.Where("user_id = ?", user).Delete(&models.Email{})
		db.Delete(&models.User{}, user)
	})
	wsA := uintPtr(8601)
	wsB := uintPtr(8602)
	now := time.Now()

	a1 := &models.Email{
		UserID: user, WorkspaceID: wsA, Sender: "news@example.test",
		Recipients: pq.StringArray{"r1@example.test", "r2@example.test"},
		Subject:    `Export, "quoted" and` + "\nnewlined", Status: models.EmailStatusSent,
		SentAt: &now, HTMLBody: "<p>body that must not travel</p>", CreatedAt: now.Add(-2 * time.Hour),
	}
	a2 := &models.Email{
		UserID: user, WorkspaceID: wsA, Sender: "news@example.test",
		Recipients: pq.StringArray{"r3@example.test"},
		Subject:    "plain", Status: models.EmailStatusFailed, ErrorMessage: "boom", CreatedAt: now.Add(-1 * time.Hour),
	}
	b1 := &models.Email{
		UserID: user, WorkspaceID: wsB, Sender: "news@example.test",
		Recipients: pq.StringArray{"r1@example.test"},
		Subject:    "foreign", Status: models.EmailStatusSent, SentAt: &now, CreatedAt: now,
	}
	for i, em := range []*models.Email{a1, a2, b1} {
		if err := repo.Create(em); err != nil {
			t.Fatalf("seed email %d: %v", i, err)
		}
	}
	scopeA := ResourceScope{UserID: user, WorkspaceID: wsA}

	// The scope is the export's boundary: the foreign workspace's row never
	// leaves, whatever its filters say.
	items, total, err := repo.ListMessagesForExport(scopeA, EmailFilter{}, 100, 0)
	if err != nil {
		t.Fatalf("export page: %v", err)
	}
	if total != 2 || len(items) != 2 {
		t.Fatalf("workspace export = %d rows (total %d), want 2", len(items), total)
	}

	// Newest first, the message-history list's order.
	if items[0].Subject != "plain" || items[1].Subject != a1.Subject {
		t.Errorf("export order = %q, %q — want newest first", items[0].Subject, items[1].Subject)
	}

	// Row fidelity: the nasty subject survives the driver byte for byte —
	// the CSV writer's quoting downstream only works on exact values.
	if items[1].Subject != `Export, "quoted" and`+"\nnewlined" {
		t.Errorf("nasty subject round-trip = %q", items[1].Subject)
	}

	// The status flag filter matches like the message-history list: sent
	// resolves through the timestamp, failed through the status column.
	items, _, err = repo.ListMessagesForExport(scopeA, EmailFilter{StatusFlags: []string{"sent"}}, 100, 0)
	if err != nil {
		t.Fatalf("status-flagged export: %v", err)
	}
	if len(items) != 1 || items[0].Subject != a1.Subject {
		t.Errorf("status=sent export = %d rows, want the one sent message", len(items))
	}

	// The recipient filter compiles unnest() over the text[] column — the
	// query the fake driver cannot answer.
	items, _, err = repo.ListMessagesForExport(scopeA, EmailFilter{Recipient: "r3"}, 100, 0)
	if err != nil {
		t.Fatalf("recipient-filtered export: %v", err)
	}
	if len(items) != 1 || items[0].Subject != "plain" {
		t.Errorf("recipient filter = %d rows, want the one matching message", len(items))
	}

	// Paging honors the caller's bounds (the list endpoint's 100-row clamp
	// must not apply): a 1-row page comes back short, the next offset
	// continues after it.
	items, _, err = repo.ListMessagesForExport(scopeA, EmailFilter{}, 1, 1)
	if err != nil {
		t.Fatalf("second page: %v", err)
	}
	if len(items) != 1 || items[0].Subject != a1.Subject {
		t.Errorf("offset page = %v, want the older message", items)
	}
}

func TestListMessagesForExportNeverCarriesBodies(t *testing.T) {
	db := testDB(t)
	if err := db.AutoMigrate(&models.Email{}); err != nil {
		t.Skipf("skipping: cannot migrate email test schema: %v", err)
	}
	repo := NewEmailRepository(db)
	user := createUser(t, db, "msg-export-slim@test.local")
	t.Cleanup(func() {
		db.Where("user_id = ?", user).Delete(&models.Email{})
		db.Delete(&models.User{}, user)
	})
	now := time.Now()
	em := &models.Email{
		UserID: user, WorkspaceID: uintPtr(8603), Sender: "news@example.test",
		Recipients: pq.StringArray{"r1@example.test"}, Subject: "slim",
		Status: models.EmailStatusSent, SentAt: &now,
		HTMLBody: "<p>secret body</p>", TextBody: "secret body",
	}
	if err := repo.Create(em); err != nil {
		t.Fatalf("seed email: %v", err)
	}

	items, _, err := repo.ListMessagesForExport(
		ResourceScope{UserID: user, WorkspaceID: uintPtr(8603)}, EmailFilter{}, 100, 0)
	if err != nil {
		t.Fatalf("export page: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("export = %d rows, want 1", len(items))
	}
	// Slim columns: the export reads metadata, never the bodies — the same
	// shape the message-history list serves (slimEmailColumns).
	if items[0].HTMLBody != "" || items[0].TextBody != "" {
		t.Errorf("export row carries bodies (%q / %q) — slim columns were not selected",
			items[0].HTMLBody, items[0].TextBody)
	}
	if items[0].Subject != "slim" || items[0].SentAt == nil {
		t.Errorf("export row lost its metadata: subject %q sent_at %v", items[0].Subject, items[0].SentAt)
	}
}
