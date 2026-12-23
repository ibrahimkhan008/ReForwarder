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
	"time"

	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/ratelimit"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// GAP-05 (INF-031): caller-supplied idempotency keys on the send endpoints —
// a repeated Send with the same key in the same workspace replays the first
// email instead of creating a duplicate, and the concurrent-duplicate race at
// Create is answered by replaying the winner's row. These tests run the real
// service and repository against the same fake database/sql driver arrangement
// as the scheduled-cancel and system-forward tests (sfRows/sfDrv/sfParseInsert
// are reused): the keyed lookup is answered with a canned winner row, and the
// emails INSERT can be knobbed to fail with a unique violation so the loser's
// re-fetch path is observed.

// idemState is the fake-driver state: the canned winner row answered to keyed
// lookups (nil = never), how many keyed lookups miss before the winner is
// answered (so the pre-check can miss and the re-fetch can hit), whether the
// emails INSERT fails with a unique violation (the concurrent duplicate), and
// everything the driver saw.
type idemState struct {
	mu             sync.Mutex
	insertID       int64
	inserts        []sfInsert
	keyedLookups   [][]driver.Value
	winnerRow      []driver.Value
	missesLeft     int
	insertConflict bool
	updates        int
}

func (s *idemState) recordInsert(table string, values map[string]driver.Value) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inserts = append(s.inserts, sfInsert{table: table, values: values})
}

func (s *idemState) insertsFor() []sfInsert {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []sfInsert
	for _, ins := range s.inserts {
		if ins.table == "emails" {
			out = append(out, ins)
		}
	}
	return out
}

func (s *idemState) recordKeyedLookup(vals []driver.Value) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keyedLookups = append(s.keyedLookups, vals)
}

func (s *idemState) keyedLookupsSeen() [][]driver.Value {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]driver.Value(nil), s.keyedLookups...)
}

// winnerAnswer decides the response to a keyed lookup: nil (empty result)
// while the miss budget lasts or no winner is seeded, the canned winner row
// after.
func (s *idemState) winnerAnswer() []driver.Value {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.winnerRow == nil {
		return nil
	}
	if s.missesLeft > 0 {
		s.missesLeft--
		return nil
	}
	return s.winnerRow
}

func (s *idemState) noteUpdate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.updates++
}

// idemConflictErr is the unique violation the per-workspace idempotency index
// raises for a concurrent duplicate — the signal the repo re-fetches on.
func idemConflictErr() error {
	return &pgconn.PgError{
		Code:           "23505",
		Message:        "duplicate key value violates unique constraint",
		ConstraintName: "idx_emails_workspace_idempotency",
	}
}

type idemConn struct{ state *idemState }

func (c *idemConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("no prepare") }
func (c *idemConn) Close() error                        { return nil }
func (c *idemConn) Begin() (driver.Tx, error)           { return sfTx{}, nil }

func (c *idemConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if table, values, ok := sfParseInsert(query, args); ok {
		c.state.recordInsert(table, values)
		if c.state.insertConflict && table == "emails" {
			return nil, idemConflictErr()
		}
		return sfResult{}, nil
	}
	if strings.Contains(strings.ToLower(query), "update") {
		c.state.noteUpdate()
	}
	return sfResult{}, nil
}

func (c *idemConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if table, values, ok := sfParseInsert(query, args); ok {
		c.state.recordInsert(table, values)
		if c.state.insertConflict && table == "emails" {
			return nil, idemConflictErr()
		}
		// gorm reads the RETURNING columns; answer with the values the
		// statement bound (postgres semantics — RETURNING echoes the insert),
		// with the canned id standing in for the server-generated serial.
		cols := sfReturningOf(query)
		rows := make([][]driver.Value, 1)
		for _, col := range cols {
			if v, ok := values[col]; ok && v != nil {
				rows[0] = append(rows[0], v)
				continue
			}
			rows[0] = append(rows[0], c.state.insertID)
		}
		if len(cols) == 0 {
			cols = []string{"id"}
			rows[0] = []driver.Value{c.state.insertID}
		}
		return &sfRows{cols: cols, rows: rows}, nil
	}
	lower := strings.ToLower(query)
	if strings.Contains(lower, "select") && strings.Contains(lower, "idempotency_key") {
		vals := make([]driver.Value, len(args))
		for i, a := range args {
			vals[i] = a.Value
		}
		c.state.recordKeyedLookup(vals)
		if row := c.state.winnerAnswer(); row != nil {
			return &sfRows{
				cols: []string{"id", "uuid", "user_id", "workspace_id", "status"},
				rows: [][]driver.Value{row},
			}, nil
		}
		// Key unseen: empty result.
		return &sfRows{cols: []string{"id"}}, nil
	}
	// Empty result for every other SELECT (no SMTP servers, nothing).
	return &sfRows{cols: []string{"id"}}, nil
}

type idemConnector struct{ state *idemState }

func (c idemConnector) Connect(context.Context) (driver.Conn, error) {
	return &idemConn{state: c.state}, nil
}
func (c idemConnector) Driver() driver.Driver { return sfDrv{} }

func idemGorm(t *testing.T, state *idemState) *gorm.DB {
	t.Helper()
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: sql.OpenDB(idemConnector{state})}), &gorm.Config{
		DisableAutomaticPing:   true,
		SkipDefaultTransaction: true,
		Logger:                 gormlogger.Discard,
	})
	if err != nil {
		t.Fatalf("open idempotency fake gorm: %v", err)
	}
	return gdb
}

// idemFakeRedis is the minimal redis.Cmdable the rate limiter's Allow touches
// (INCR + EXPIRE): the email package carries no Redis test dependency (the
// SF-91 limiter suite's arrangement).
type idemFakeRedis struct{ redis.Cmdable }

func (idemFakeRedis) Incr(context.Context, string) *redis.IntCmd {
	cmd := redis.NewIntCmd(context.Background())
	cmd.SetVal(1)
	return cmd
}

func (idemFakeRedis) Expire(context.Context, string, time.Duration) *redis.BoolCmd {
	cmd := redis.NewBoolCmd(context.Background())
	cmd.SetVal(true)
	return cmd
}

func newIdemService(t *testing.T, state *idemState) (*Service, *stubEnqueuer) {
	t.Helper()
	limiter := ratelimit.NewRedisLimiter(idemFakeRedis{}, 1000000, 1000000)
	svc := NewService(repositories.NewEmailRepository(idemGorm(t, state)), nil, nil, nil, limiter, nil, false)
	enq := &stubEnqueuer{}
	svc.SetEnqueuer(enq)
	return svc, enq
}

// idemWinnerRow builds the canned email row the keyed lookup answers with.
func idemWinnerRow(uuid string, status models.EmailStatus) []driver.Value {
	return []driver.Value{int64(31), uuid, int64(7), nil, string(status)}
}

// idemSendReq is a minimal valid immediate send.
func idemSendReq(key string) *SendRequest {
	return &SendRequest{
		From:           "sender@example.test",
		To:             []string{"rcpt@example.test"},
		Subject:        "idempotency probe",
		IdempotencyKey: key,
	}
}

// TestSendReplaysExistingEmailForRepeatedIdempotencyKey is the replay fast
// path: the keyed lookup hits, the first email's identity comes back in the
// standard response shape, and nothing is created or enqueued a second time.
func TestSendReplaysExistingEmailForRepeatedIdempotencyKey(t *testing.T) {
	state := &idemState{winnerRow: idemWinnerRow("first-uuid-1", models.EmailStatusQueued)}
	svc, enq := newIdemService(t, state)

	resp, err := svc.Send(context.Background(), 7, 0, nil, "caller@example.test", idemSendReq("abc"))
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if resp.ID != "first-uuid-1" {
		t.Errorf("resp.ID = %q, want the existing first-uuid-1", resp.ID)
	}
	if resp.Status != models.EmailStatusQueued {
		t.Errorf("resp.Status = %q, want the existing row's queued status", resp.Status)
	}
	if got := len(state.insertsFor()); got != 0 {
		t.Errorf("replay created %d email rows, want 0", got)
	}
	if len(enq.enqueued) != 0 {
		t.Errorf("replay enqueued %v, want nothing", enq.enqueued)
	}
	lookups := state.keyedLookupsSeen()
	if len(lookups) != 1 {
		t.Fatalf("keyed lookups = %d, want 1", len(lookups))
	}
	if got := fmt.Sprint(lookups[0][0]); got != "abc" {
		t.Errorf("keyed lookup bound %q, want the caller's key abc", got)
	}
}

// TestSendDifferentIdempotencyKeyCreatesNewEmail keeps the dedup keyed: an
// unseen key behaves exactly like the pre-GAP-05 path — the email is created
// (carrying the key on the row) and enqueued once.
func TestSendDifferentIdempotencyKeyCreatesNewEmail(t *testing.T) {
	state := &idemState{insertID: 55}
	svc, enq := newIdemService(t, state)

	resp, err := svc.Send(context.Background(), 7, 0, nil, "caller@example.test", idemSendReq("other-key"))
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	inserts := state.insertsFor()
	if len(inserts) != 1 {
		t.Fatalf("email inserts = %d, want 1", len(inserts))
	}
	if got := fmt.Sprint(inserts[0].values["idempotency_key"]); got != "other-key" {
		t.Errorf("created row idempotency_key = %q, want other-key", got)
	}
	if got := fmt.Sprint(inserts[0].values["uuid"]); resp.ID != got {
		t.Errorf("resp.ID = %q, want the created row's uuid %q", resp.ID, got)
	}
	if resp.Status != models.EmailStatusQueued {
		t.Errorf("resp.Status = %q, want queued", resp.Status)
	}
	if len(enq.enqueued) != 1 || enq.enqueued[0] != 55 {
		t.Errorf("enqueued = %v, want [55]", enq.enqueued)
	}
}

// TestSendWithoutIdempotencyKeyNeverLooksUp pins the unchanged behavior: no
// header, no keyed lookup at all — the ordinary create-and-enqueue path.
func TestSendWithoutIdempotencyKeyNeverLooksUp(t *testing.T) {
	state := &idemState{insertID: 55}
	svc, enq := newIdemService(t, state)

	resp, err := svc.Send(context.Background(), 7, 0, nil, "caller@example.test", idemSendReq(""))
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if got := len(state.keyedLookupsSeen()); got != 0 {
		t.Errorf("keyed lookups = %d, want 0 (no key, no lookup)", got)
	}
	if got := len(state.insertsFor()); got != 1 {
		t.Errorf("email inserts = %d, want 1", got)
	}
	if resp.Status != models.EmailStatusQueued {
		t.Errorf("resp.Status = %q, want queued", resp.Status)
	}
	if len(enq.enqueued) != 1 {
		t.Errorf("enqueued = %v, want the single delivery task", enq.enqueued)
	}
}

// TestSendConcurrentDuplicateKeyReplaysWinnerRow is the race loser's path: the
// pre-check misses (the concurrent winner is still committing), the INSERT
// violates the per-workspace unique index, the repo re-fetches by (workspace,
// key) and the loser replays the winner's identity — one enqueue in total.
func TestSendConcurrentDuplicateKeyReplaysWinnerRow(t *testing.T) {
	state := &idemState{
		insertID:       55,
		winnerRow:      idemWinnerRow("winner-uuid-1", models.EmailStatusPending),
		missesLeft:     1,
		insertConflict: true,
	}
	svc, enq := newIdemService(t, state)

	resp, err := svc.Send(context.Background(), 7, 0, nil, "caller@example.test", idemSendReq("abc"))
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if resp.ID != "winner-uuid-1" {
		t.Errorf("resp.ID = %q, want the winner's winner-uuid-1", resp.ID)
	}
	if resp.Status != models.EmailStatusPending {
		t.Errorf("resp.Status = %q, want the winner's pending status", resp.Status)
	}
	if got := len(state.insertsFor()); got != 1 {
		t.Errorf("email inserts = %d, want exactly 1 (the losing INSERT)", got)
	}
	// Both the pre-check and the re-fetch ran, in that order.
	if got := len(state.keyedLookupsSeen()); got != 2 {
		t.Errorf("keyed lookups = %d, want 2 (pre-check miss, then re-fetch)", got)
	}
	if len(enq.enqueued) != 0 {
		t.Errorf("the loser enqueued %v, want nothing — the winner owns the delivery", enq.enqueued)
	}
}

// TestSendScheduledIdempotencyKeyReplaysExistingScheduledEmail covers the
// send_at branch of the dedup: the scheduled-send replay returns the existing
// scheduled email and schedules nothing new.
func TestSendScheduledIdempotencyKeyReplaysExistingScheduledEmail(t *testing.T) {
	state := &idemState{winnerRow: idemWinnerRow("sched-uuid-1", models.EmailStatusScheduled)}
	svc, enq := newIdemService(t, state)

	req := idemSendReq("abc")
	sendAt := time.Now().Add(time.Hour)
	req.SendAt = &sendAt

	resp, err := svc.Send(context.Background(), 7, 0, nil, "caller@example.test", req)
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if resp.ID != "sched-uuid-1" {
		t.Errorf("resp.ID = %q, want the existing sched-uuid-1", resp.ID)
	}
	if resp.Status != models.EmailStatusScheduled {
		t.Errorf("resp.Status = %q, want scheduled", resp.Status)
	}
	if got := len(state.insertsFor()); got != 0 {
		t.Errorf("replay created %d email rows, want 0", got)
	}
	if len(enq.enqueued) != 0 {
		t.Errorf("replay scheduled %v, want nothing", enq.enqueued)
	}
}

// TestSendScheduledIdempotencyKeyCreatesScheduledEmail proves the key rides
// the scheduled branch on the create path: the row is created with the key,
// flips to scheduled, and the delayed task is enqueued once.
func TestSendScheduledIdempotencyKeyCreatesScheduledEmail(t *testing.T) {
	state := &idemState{insertID: 55}
	svc, enq := newIdemService(t, state)

	req := idemSendReq("abc")
	sendAt := time.Now().Add(time.Hour)
	req.SendAt = &sendAt

	resp, err := svc.Send(context.Background(), 7, 0, nil, "caller@example.test", req)
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	inserts := state.insertsFor()
	if len(inserts) != 1 {
		t.Fatalf("email inserts = %d, want 1", len(inserts))
	}
	if got := fmt.Sprint(inserts[0].values["idempotency_key"]); got != "abc" {
		t.Errorf("scheduled row idempotency_key = %q, want abc", got)
	}
	if resp.Status != models.EmailStatusScheduled {
		t.Errorf("resp.Status = %q, want scheduled", resp.Status)
	}
	if len(enq.enqueued) != 1 || enq.enqueued[0] != 55 {
		t.Errorf("enqueued = %v, want [55] (the delayed task)", enq.enqueued)
	}
}
