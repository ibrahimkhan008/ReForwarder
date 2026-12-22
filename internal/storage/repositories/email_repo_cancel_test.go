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
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/goposta/posta/internal/models"
	"gorm.io/gorm"
)

// cancelDryCapture mirrors dryCapture (email_event_repo_test.go) but captures
// the update callback too: ClaimCancelScheduled is an UPDATE, which the shared
// helper does not record.
func cancelDryCapture(t *testing.T) (*gorm.DB, *sqlCapture) {
	t.Helper()
	gdb, cap := dryCapture(t)
	if err := gdb.Callback().Update().After("gorm:update").Register("repo-test:capture-update", func(tx *gorm.DB) {
		cap.addRaw(tx.Statement.SQL.String(), tx.Statement.Vars)
	}); err != nil {
		t.Fatalf("register update capture: %v", err)
	}
	return gdb, cap
}

// TestClaimCancelScheduledBuildsCasUpdate pins the cancellation claim's CAS
// shape on the built statement (the behavioral winner/loser semantics of the
// R-26 claims are pinned over the fake driver in internal/worker): the guard
// is `id = ? AND status = scheduled` — so a user cancel and the delayed task
// firing at due time, or two cancels, can never both claim the row — and the
// SET flips scheduled→cancelled while recording why in error_message.
func TestClaimCancelScheduledBuildsCasUpdate(t *testing.T) {
	dry, cap := cancelDryCapture(t)
	repo := NewEmailRepository(dry)

	if _, err := repo.ClaimCancelScheduled(42); err != nil {
		t.Fatalf("ClaimCancelScheduled: %v", err)
	}
	if len(cap.raws) != 1 {
		t.Fatalf("update statements = %d, want 1", len(cap.raws))
	}
	stmt := cap.raws[0]

	set, where, found := strings.Cut(stmt.sql, " WHERE ")
	if !found {
		t.Fatalf("claim UPDATE carries no WHERE clause:\n%s", stmt.sql)
	}
	if !strings.Contains(set, `UPDATE "emails"`) {
		t.Errorf("claim UPDATE targets the wrong table:\n%s", stmt.sql)
	}
	for _, col := range []string{`"error_message"`, `"status"`} {
		if !strings.Contains(set, col+"=") {
			t.Errorf("claim SET missing %q:\n%s", col, stmt.sql)
		}
	}
	for _, cond := range []string{"id =", "AND status ="} {
		if !strings.Contains(where, cond) {
			t.Errorf("claim WHERE missing %q:\n%s", cond, stmt.sql)
		}
	}

	// Bound values: [error_message, status, auto updated_at, id, status
	// guard] — the SET values record the cancellation (gorm auto-binds the
	// model's updated_at), the guard binds the scheduled status.
	if len(stmt.vars) != 5 {
		t.Fatalf("claim vars = %v, want 5", stmt.vars)
	}
	if _, ok := stmt.vars[2].(time.Time); !ok {
		t.Errorf("claim var[2] = %v (%T), want the auto updated_at timestamp", stmt.vars[2], stmt.vars[2])
	}
	want := []string{"cancelled by sender", string(models.EmailStatusCancelled), "42", string(models.EmailStatusScheduled)}
	for i, w := range want {
		idx := i
		if i >= 2 {
			idx = i + 1
		}
		if got := fmt.Sprint(stmt.vars[idx]); got != w {
			t.Errorf("claim var[%d] = %v, want %q", idx, stmt.vars[idx], w)
		}
	}
}
