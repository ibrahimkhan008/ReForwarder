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

package email

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/storage/repositories"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// GAP-01 (RF-F048): CancelScheduledEmail — cancelling a scheduled (send_at)
// email before it enters the delivery queue. These tests run the real service
// and repository against the same fake database/sql driver arrangement as the
// system-forward tests (sfRows/sfDrv are reused): the uuid lookup is answered
// with a canned row, and the claim UPDATE reports a knobbed RowsAffected so
// both the winner and the concurrent-claim loser are observed.

// cancelState is the fake-driver state: the canned email row the uuid lookup
// answers with (nil cols = the lookup misses), the rows-affected count the
// next claim UPDATE reports, and the bound variables of every UPDATE — the
// CAS guard and the SET pairs are asserted on the actual bound values, not
// on source code.
type cancelState struct {
	mu         sync.Mutex
	rowCols    []string
	rowVals    []driver.Value
	claimRows  int64
	updateVars [][]driver.Value
}

func (s *cancelState) seedRow(workspaceID driver.Value, status models.EmailStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rowCols = []string{"id", "uuid", "user_id", "workspace_id", "status"}
	s.rowVals = []driver.Value{int64(31), "sched-uuid-1", int64(7), workspaceID, string(status)}
}

func (s *cancelState) updates() [][]driver.Value {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]driver.Value(nil), s.updateVars...)
}

type cancelConn struct{ state *cancelState }

func (c *cancelConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("no prepare") }
func (c *cancelConn) Close() error                        { return nil }
func (c *cancelConn) Begin() (driver.Tx, error)           { return sfTx{}, nil }

type cancelResult struct{ rows int64 }

func (r cancelResult) LastInsertId() (int64, error) { return 0, nil }
func (r cancelResult) RowsAffected() (int64, error) { return r.rows, nil }

func (c *cancelConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if strings.Contains(strings.ToLower(query), "update") {
		vars := make([]driver.Value, len(args))
		for i, a := range args {
			vars[i] = a.Value
		}
		c.state.mu.Lock()
		c.state.updateVars = append(c.state.updateVars, vars)
		rows := c.state.claimRows
		c.state.mu.Unlock()
		return cancelResult{rows: rows}, nil
	}
	return sfResult{}, nil
}

func (c *cancelConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(strings.ToLower(query), "select") {
		c.state.mu.Lock()
		cols, vals := c.state.rowCols, c.state.rowVals
		c.state.mu.Unlock()
		if cols != nil {
			return &sfRows{cols: cols, rows: [][]driver.Value{vals}}, nil
		}
	}
	// Empty result for every other SELECT.
	return &sfRows{cols: []string{"id"}}, nil
}

type cancelConnector struct{ state *cancelState }

func (c cancelConnector) Connect(context.Context) (driver.Conn, error) {
	return &cancelConn{state: c.state}, nil
}
func (c cancelConnector) Driver() driver.Driver { return sfDrv{} }

func cancelGorm(t *testing.T, state *cancelState) *gorm.DB {
	t.Helper()
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: sql.OpenDB(cancelConnector{state})}), &gorm.Config{
		DisableAutomaticPing:   true,
		SkipDefaultTransaction: true,
		Logger:                 gormlogger.Discard,
	})
	if err != nil {
		t.Fatalf("open cancel fake gorm: %v", err)
	}
	return gdb
}

func newCancelService(t *testing.T, state *cancelState) (*Service, *stubEnqueuer) {
	t.Helper()
	svc := NewService(repositories.NewEmailRepository(cancelGorm(t, state)), nil, nil, nil, nil, nil, false)
	enq := &stubEnqueuer{}
	svc.SetEnqueuer(enq)
	return svc, enq
}

// updateArgsOf returns the bound values of the n-th captured UPDATE in a
// comparable string form (driver conversion may surface named string types as
// plain strings — compare through fmt.Sprint, never by interface identity).
func updateArgsOf(t *testing.T, state *cancelState, n int) []string {
	t.Helper()
	updates := state.updates()
	if n >= len(updates) {
		t.Fatalf("captured %d UPDATEs, want at least %d", len(updates), n+1)
	}
	out := make([]string, len(updates[n]))
	for i, v := range updates[n] {
		out[i] = fmt.Sprint(v)
	}
	return out
}

// TestCancelScheduledEmailClaimsScheduledRow is the happy path: the owner's
// scheduled row flips to cancelled through exactly one CAS UPDATE, the
// response carries the cancelled status, nothing is enqueued (the delayed
// queue task stays until its due time and no-ops on the cancelled row), and
// no new task is enqueued for the cancellation.
func TestCancelScheduledEmailClaimsScheduledRow(t *testing.T) {
	state := &cancelState{claimRows: 1}
	state.seedRow(nil, models.EmailStatusScheduled)
	svc, enq := newCancelService(t, state)

	resp, err := svc.CancelScheduledEmail("sched-uuid-1", 7, nil)
	if err != nil {
		t.Fatalf("CancelScheduledEmail: %v", err)
	}
	if resp.ID != "sched-uuid-1" {
		t.Errorf("resp.ID = %q, want sched-uuid-1", resp.ID)
	}
	if resp.Status != models.EmailStatusCancelled {
		t.Errorf("resp.Status = %q, want cancelled", resp.Status)
	}

	// The claim is the only write: one UPDATE whose bound values are the
	// scheduled→cancelled flip with the cancellation reason, guarded by
	// status = scheduled. gorm auto-binds updated_at (the model declares the
	// field), so the SET list carries a third value ahead of the guards.
	updates := state.updates()
	if len(updates) != 1 {
		t.Fatalf("UPDATEs = %d, want 1 (the claim)", len(updates))
	}
	args := updateArgsOf(t, state, 0)
	if len(args) != 5 {
		t.Fatalf("claim binds %d values, want 5 (status/error_message + auto updated_at + guards)", len(args))
	}
	if args[0] != "cancelled by sender" {
		t.Errorf("error_message bind = %q, want the cancellation reason", args[0])
	}
	if args[1] != string(models.EmailStatusCancelled) {
		t.Errorf("new status bind = %q, want cancelled", args[1])
	}
	if args[2] == "" {
		t.Errorf("auto updated_at bind = %q, want a timestamp", args[2])
	}
	if args[3] != "31" {
		t.Errorf("id bind = %q, want 31", args[3])
	}
	if args[4] != string(models.EmailStatusScheduled) {
		t.Errorf("CAS guard bind = %q, want scheduled", args[4])
	}

	// The delayed task is left alone: a cancel enqueues nothing new.
	if len(enq.enqueued) != 0 {
		t.Errorf("cancel enqueued %v, want none (the delayed task no-ops on the cancelled row)", enq.enqueued)
	}
}

// TestCancelScheduledEmailWorkspaceScope pins the workspace guard: a
// workspace-scoped caller can only cancel rows of that workspace, and a row
// without a workspace is invisible to a workspace-scoped caller.
func TestCancelScheduledEmailWorkspaceScope(t *testing.T) {
	ws3 := uint(3)
	ws4 := uint(4)
	cases := []struct {
		name        string
		rowWS       driver.Value
		callerWS    *uint
		wantErr     string
		wantUpdates int
	}{
		{"matching workspace", int64(3), &ws3, "", 1},
		{"mismatching workspace", int64(3), &ws4, "email not found", 0},
		{"personal row in workspace scope", nil, &ws3, "email not found", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state := &cancelState{claimRows: 1}
			state.seedRow(tc.rowWS, models.EmailStatusScheduled)
			svc, _ := newCancelService(t, state)

			resp, err := svc.CancelScheduledEmail("sched-uuid-1", 7, tc.callerWS)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("CancelScheduledEmail: %v", err)
				}
				if resp.Status != models.EmailStatusCancelled {
					t.Errorf("status = %q, want cancelled", resp.Status)
				}
			} else {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
			}
			if got := len(state.updates()); got != tc.wantUpdates {
				t.Errorf("UPDATEs = %d, want %d", got, tc.wantUpdates)
			}
		})
	}
}

// TestCancelScheduledEmailRefusesNonScheduled keeps the cancel strictly
// pre-queue: no status other than scheduled is claimable, and nothing is
// written when the refusal happens.
func TestCancelScheduledEmailRefusesNonScheduled(t *testing.T) {
	for _, status := range []models.EmailStatus{
		models.EmailStatusPending,
		models.EmailStatusQueued,
		models.EmailStatusProcessing,
		models.EmailStatusSent,
		models.EmailStatusFailed,
		models.EmailStatusSuppressed,
	} {
		state := &cancelState{claimRows: 1}
		state.seedRow(nil, status)
		svc, _ := newCancelService(t, state)

		if _, err := svc.CancelScheduledEmail("sched-uuid-1", 7, nil); err == nil || err.Error() != "only scheduled emails can be cancelled" {
			t.Errorf("status %q: err = %v, want the only-scheduled refusal", status, err)
		}
		if got := len(state.updates()); got != 0 {
			t.Errorf("status %q: refused cancel wrote %d UPDATEs", status, got)
		}
	}
}

// TestCancelScheduledEmailLosesRace is the concurrent-claim loser: the row
// left scheduled between the lookup and the claim (the delayed task fired at
// due time, or another cancel won), so the claim UPDATE matches nothing and
// the caller gets the conflict error — never a second write.
func TestCancelScheduledEmailLosesRace(t *testing.T) {
	state := &cancelState{claimRows: 0}
	state.seedRow(nil, models.EmailStatusScheduled)
	svc, _ := newCancelService(t, state)

	if _, err := svc.CancelScheduledEmail("sched-uuid-1", 7, nil); err == nil || err.Error() != "only scheduled emails can be cancelled" {
		t.Fatalf("err = %v, want the only-scheduled refusal", err)
	}
	// The losing claim is still one UPDATE — it just matched no rows.
	if got := len(state.updates()); got != 1 {
		t.Errorf("UPDATEs = %d, want 1 (the losing claim)", got)
	}
}

// TestCancelScheduledEmailNotFound pins the ownership guards: an unknown uuid
// and another user's email both answer "email not found" without touching
// any row.
func TestCancelScheduledEmailNotFound(t *testing.T) {
	t.Run("unknown uuid", func(t *testing.T) {
		state := &cancelState{}
		svc, _ := newCancelService(t, state)

		if _, err := svc.CancelScheduledEmail("no-such-email", 7, nil); err == nil || err.Error() != "email not found" {
			t.Fatalf("err = %v, want email not found", err)
		}
		if got := len(state.updates()); got != 0 {
			t.Errorf("UPDATEs = %d, want 0", got)
		}
	})
	t.Run("another user's email", func(t *testing.T) {
		state := &cancelState{claimRows: 1}
		state.seedRow(nil, models.EmailStatusScheduled)
		svc, _ := newCancelService(t, state)

		if _, err := svc.CancelScheduledEmail("sched-uuid-1", 8, nil); err == nil || err.Error() != "email not found" {
			t.Fatalf("err = %v, want email not found", err)
		}
		if got := len(state.updates()); got != 0 {
			t.Errorf("UPDATEs = %d, want 0", got)
		}
	})
}
