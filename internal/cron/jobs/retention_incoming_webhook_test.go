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

package jobs

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goposta/posta/internal/services/settings"
	"github.com/goposta/posta/internal/storage/repositories"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// RF-F053 retention verification: the raw `incoming_webhook_events` payloads
// (bounce posts, tracking callbacks, provider webhooks — the payload lives in
// the row's raw_payload column, so sweeping the row sweeps the bytes) are
// swept by the retention job's email-events family. These tests run the real
// job over a fake database/sql driver (same arrangement as
// retention_security_test.go) and pin: rows past the email_events window are
// purged with a parameterized cutoff, and a 0 window keeps them forever.

var riwColumns = map[string][]string{
	"settings":                {"id", "key", "value", "type", "created_at", "updated_at"},
	"email_events":            {"id", "email_uuid", "workspace_id", "type", "occurred_at", "provider", "provider_event_id", "recipient", "metadata", "created_at"},
	"incoming_webhook_events": {"id", "source", "type", "email_uuid", "recipient", "message_id", "raw_payload", "process_error", "created_at"},
}

type riwTable struct {
	columns []string
	rows    [][]driver.Value
}

type riwState struct {
	mu     sync.Mutex
	tables map[string]*riwTable
	calls  []string
}

func newRiwState() *riwState {
	tables := make(map[string]*riwTable, len(riwColumns))
	for name, cols := range riwColumns {
		tables[name] = &riwTable{columns: cols}
	}
	return &riwState{tables: tables}
}

func (s *riwState) colIndex(table, col string) int {
	for i, c := range riwColumns[table] {
		if c == col {
			return i
		}
	}
	return -1
}

func riwSeed(t *testing.T, s *riwState, table string, vals map[string]any) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	spec := riwColumns[table]
	row := make([]driver.Value, len(spec))
	for i := range spec {
		row[i] = nil
	}
	for col, v := range vals {
		idx := s.colIndex(table, col)
		if idx < 0 {
			t.Fatalf("table %s has no column %s", table, col)
		}
		row[idx] = riwVal(v)
	}
	s.tables[table].rows = append(s.tables[table].rows, row)
}

func riwVal(v any) driver.Value {
	switch t := v.(type) {
	case nil:
		return nil
	case uint:
		return int64(t)
	case int:
		return int64(t)
	case bool:
		return t
	case string:
		return t
	case time.Time:
		return t
	default:
		panic(fmt.Sprintf("riwVal: unsupported type %T", v))
	}
}

func (s *riwState) rowsOf(table string) [][]driver.Value {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]driver.Value(nil), s.tables[table].rows...)
}

// deleteCalls lists the DELETE statements the fake has seen.
func (s *riwState) deleteCalls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, call := range s.calls {
		if strings.Contains(strings.ToLower(call), "delete from") {
			out = append(out, call)
		}
	}
	return out
}

func riwGorm(t *testing.T, state *riwState) *gorm.DB {
	t.Helper()
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: sql.OpenDB(riwConnector{state})}), &gorm.Config{
		DisableAutomaticPing:   true,
		SkipDefaultTransaction: true,
		Logger:                 gormlogger.Discard,
	})
	if err != nil {
		t.Fatalf("open retention-incoming-webhook fake gorm: %v", err)
	}
	return gdb
}

// newRetentionIncomingWebhookJob builds the retention job with only the
// email-events family wired (the family that sweeps incoming_webhook_events);
// every other family is left nil and, with its window seeded to 0, skipped.
func newRetentionIncomingWebhookJob(t *testing.T, state *riwState) *RetentionCleanupJob {
	t.Helper()
	gdb := riwGorm(t, state)
	sp := settings.NewProvider(repositories.NewSettingRepository(gdb))
	job := NewRetentionCleanupJob(nil, nil, nil, nil, sp)
	job.SetEmailEventRepo(repositories.NewEmailEventRepository(gdb))
	job.SetIncomingWebhookEventRepo(repositories.NewIncomingWebhookEventRepository(gdb))
	return job
}

// seedIncomingWebhookScenario seeds the retention windows and one old and one
// recent raw payload row (plus email_events rows, so the whole family runs).
func seedIncomingWebhookScenario(t *testing.T, s *riwState, emailEventsWindow string) {
	t.Helper()
	now := time.Now().UTC()
	for _, kv := range [][2]string{
		{"retention_days", "0"},
		{"audit_log_retention_days", "0"},
		{"webhook_delivery_retention_days", "0"},
		{"tracking_event_retention_days", "0"},
		{"email_events_retention_days", emailEventsWindow},
		{"message_retention_days", "0"},
		{"message_spam_retention_days", "0"},
		{"security_events_retention_days", "0"},
	} {
		riwSeed(t, s, "settings", map[string]any{
			"id": uint(len(s.rowsOf("settings")) + 1), "key": kv[0], "value": kv[1],
			"type": "int", "created_at": now, "updated_at": now,
		})
	}
	riwSeed(t, s, "incoming_webhook_events", map[string]any{
		"id": uint(1), "source": "bounce", "type": "bounced", "recipient": "gone@example.com",
		"raw_payload": `{"body":{"email":"gone@example.com","type":"hard"}}`,
		"created_at":  now.Add(-100 * 24 * time.Hour),
	})
	riwSeed(t, s, "incoming_webhook_events", map[string]any{
		"id": uint(2), "source": "bounce", "type": "bounced", "recipient": "gone@example.com",
		"raw_payload": `{"body":{"email":"gone@example.com","type":"hard"}}`,
		"created_at":  now.Add(-1 * 24 * time.Hour),
	})
	riwSeed(t, s, "email_events", map[string]any{
		"id": uint(1), "email_uuid": "em-uuid-1", "type": "bounced",
		"occurred_at": now.Add(-100 * 24 * time.Hour), "metadata": "{}", "created_at": now,
	})
	riwSeed(t, s, "email_events", map[string]any{
		"id": uint(2), "email_uuid": "em-uuid-1", "type": "bounced",
		"occurred_at": now.Add(-1 * 24 * time.Hour), "metadata": "{}", "created_at": now,
	})
}

// TestRetentionSweepsIncomingWebhookPayloads: with the email-events window at
// 30 days, the raw payload row captured 100 days ago is purged — the row is
// the payload (raw_payload lives on it) — and the recent one survives, exactly
// like the timeline rows the same window governs.
func TestRetentionSweepsIncomingWebhookPayloads(t *testing.T) {
	state := newRiwState()
	seedIncomingWebhookScenario(t, state, "30")
	job := newRetentionIncomingWebhookJob(t, state)

	if err := job.Run(context.Background(), nil); err != nil {
		t.Fatalf("retention run: %v", err)
	}

	rows := state.rowsOf("incoming_webhook_events")
	if len(rows) != 1 {
		t.Fatalf("expected 1 surviving incoming webhook payload, got %d", len(rows))
	}
	if rows[0][state.colIndex("incoming_webhook_events", "id")].(int64) != 2 {
		t.Errorf("survivor = the old row, want the recent one (id 2)")
	}

	// The email-events family's own rows follow the same window.
	events := state.rowsOf("email_events")
	if len(events) != 1 {
		t.Errorf("expected 1 surviving email event, got %d", len(events))
	}

	// The cutoff travels as a bindvar, never concatenated SQL.
	found := false
	for _, call := range state.deleteCalls() {
		lower := strings.ToLower(call)
		if strings.Contains(lower, `"incoming_webhook_events"`) {
			found = true
			if !strings.Contains(lower, "created_at <") || !strings.Contains(lower, "$") {
				t.Errorf("incoming webhook payloads DELETE must parameterize the cutoff: %s", call)
			}
		}
	}
	if !found {
		t.Errorf("expected an incoming_webhook_events DELETE, calls: %v", state.deleteCalls())
	}
}

// TestRetentionIncomingWebhookPayloadsZeroKeepsForever pins the 0 semantics:
// no DELETE is issued against incoming_webhook_events at all.
func TestRetentionIncomingWebhookPayloadsZeroKeepsForever(t *testing.T) {
	state := newRiwState()
	seedIncomingWebhookScenario(t, state, "0")
	job := newRetentionIncomingWebhookJob(t, state)

	if err := job.Run(context.Background(), nil); err != nil {
		t.Fatalf("retention run: %v", err)
	}

	if rows := state.rowsOf("incoming_webhook_events"); len(rows) != 2 {
		t.Errorf("0 = keep forever: expected both payloads to survive, got %d", len(rows))
	}
	for _, call := range state.deleteCalls() {
		if strings.Contains(strings.ToLower(call), `"incoming_webhook_events"`) {
			t.Errorf("no DELETE may run for incoming_webhook_events when the window is 0, saw: %s", call)
		}
	}
}

// ---------- fake driver ----------

type riwConnector struct{ state *riwState }

func (c riwConnector) Connect(context.Context) (driver.Conn, error) { return &riwConn{s: c.state}, nil }
func (c riwConnector) Driver() driver.Driver                        { return riwDrv{} }

type riwDrv struct{}

func (riwDrv) Open(string) (driver.Conn, error) { return nil, errors.New("use sql.OpenDB") }

type riwConn struct{ s *riwState }

func (c *riwConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("no prepare") }
func (c *riwConn) Close() error                        { return nil }
func (c *riwConn) Begin() (driver.Tx, error)           { return riwTx{}, nil }

type riwTx struct{}

func (riwTx) Commit() error   { return nil }
func (riwTx) Rollback() error { return nil }

type riwResult struct{ rows int64 }

func (r riwResult) LastInsertId() (int64, error) { return 0, nil }
func (r riwResult) RowsAffected() (int64, error) { return r.rows, nil }

type riwRows struct {
	cols []string
	rows [][]driver.Value
	i    int
}

func (r *riwRows) Columns() []string { return r.cols }
func (r *riwRows) Close() error      { return nil }
func (r *riwRows) Next(dest []driver.Value) error {
	if r.i >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.i])
	r.i++
	return nil
}

func (c *riwConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.record(query)
	lower := strings.Join(strings.Fields(strings.ToLower(query)), " ")
	table := riwTableOf(lower)
	if table == "" {
		return nil, fmt.Errorf("riwState: cannot route query: %s", query)
	}
	matched, err := c.s.evalWhere(table, lower, args)
	if err != nil {
		return nil, err
	}
	rows := make([][]driver.Value, len(matched))
	for i, r := range matched {
		rows[i] = append([]driver.Value(nil), r...)
	}
	return &riwRows{cols: riwColumns[table], rows: rows}, nil
}

func (c *riwConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.record(query)
	lower := strings.Join(strings.Fields(strings.ToLower(query)), " ")
	table := riwTableOf(lower)
	if table == "" {
		return nil, fmt.Errorf("riwState: unsupported exec: %s", query)
	}
	if !strings.Contains(lower, "delete from") {
		return nil, fmt.Errorf("riwState: unsupported exec: %s", query)
	}
	matched, err := c.s.evalWhere(table, lower, args)
	if err != nil {
		return nil, err
	}
	s := c.s
	s.mu.Lock()
	defer s.mu.Unlock()
	var kept [][]driver.Value
	for _, row := range s.tables[table].rows {
		removed := false
		for _, m := range matched {
			if &row[0] == &m[0] {
				removed = true
				break
			}
		}
		if !removed {
			kept = append(kept, row)
		}
	}
	s.tables[table].rows = kept
	return riwResult{rows: int64(len(matched))}, nil
}

func (c *riwConn) record(query string) {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	c.s.calls = append(c.s.calls, query)
}

func riwTableOf(lower string) string {
	for _, name := range []string{"incoming_webhook_events", "email_events", "settings"} {
		for _, pat := range []string{`from "` + name + `"`, `update "` + name + `"`, `into "` + name + `"`} {
			if strings.Contains(lower, pat) {
				return name
			}
		}
	}
	return ""
}

// evalWhere evaluates a single-condition WHERE clause ("col < $n") against the
// fake's rows; the retention deletes this family issues carry exactly one.
func (s *riwState) evalWhere(table, compact string, args []driver.NamedValue) ([][]driver.Value, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	where := ""
	if i := strings.Index(compact, " where "); i >= 0 {
		where = compact[i+len(" where "):]
	}
	for _, cut := range []string{" order by ", " limit ", " returning "} {
		if i := strings.Index(where, cut); i >= 0 {
			where = where[:i]
		}
	}
	where = strings.NewReplacer("(", " ", ")", " ").Replace(where)

	var preds []func([]driver.Value) bool
	for _, cond := range strings.Split(where, " and ") {
		cond = strings.TrimSpace(cond)
		if cond == "" {
			continue
		}
		op := " = "
		if strings.Contains(cond, " < ") {
			op = " < "
		}
		eq := strings.Index(cond, op)
		if eq < 0 {
			return nil, fmt.Errorf("riwState: unsupported condition %q", cond)
		}
		idx := s.colIndex(table, riwColumnOf(cond[:eq]))
		n, err := strconv.Atoi(strings.TrimSpace(cond[eq+len(op):])[1:])
		if err != nil {
			return nil, fmt.Errorf("riwState: bad bindvar in %q", cond)
		}
		want := riwArg(args, n)
		if op == " < " {
			wantT, ok := want.(time.Time)
			if !ok {
				return nil, fmt.Errorf("riwState: < comparison needs a time arg")
			}
			preds = append(preds, func(row []driver.Value) bool {
				rowT, ok := row[idx].(time.Time)
				return ok && rowT.Before(wantT)
			})
			continue
		}
		preds = append(preds, func(row []driver.Value) bool { return riwEqual(row[idx], want) })
	}

	var out [][]driver.Value
	for _, row := range s.tables[table].rows {
		ok := true
		for _, p := range preds {
			if !p(row) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, row)
		}
	}
	return out, nil
}

func riwColumnOf(expr string) string {
	expr = strings.TrimSpace(expr)
	if i := strings.LastIndex(expr, "."); i >= 0 {
		expr = expr[i+1:]
	}
	return strings.Trim(expr, `"`)
}

func riwArg(args []driver.NamedValue, n int) driver.Value {
	for _, a := range args {
		if a.Ordinal == n {
			return a.Value
		}
	}
	panic(fmt.Sprintf("riwState: no arg with ordinal %d", n))
}

func riwEqual(a, b driver.Value) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if ta, ok := a.(time.Time); ok {
		tb, ok2 := b.(time.Time)
		return ok2 && ta.Equal(tb)
	}
	if sa, ok := a.(string); ok {
		sb, ok2 := b.(string)
		if !ok2 {
			sb = fmt.Sprint(b)
		}
		return sa == sb
	}
	return a == b
}
