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

package handlers

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goposta/posta/internal/dto"
	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/cache"
	"github.com/goposta/posta/internal/services/email"
	"github.com/goposta/posta/internal/services/ratelimit"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// eidGorm opens the fake-driver gorm the send harness runs on.
func eidGorm(t *testing.T, state *eidState) *gorm.DB {
	t.Helper()
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: sql.OpenDB(eidConnector{state})}), &gorm.Config{
		DisableAutomaticPing:   true,
		SkipDefaultTransaction: true,
		Logger:                 gormlogger.Discard,
	})
	if err != nil {
		t.Fatalf("open send fake gorm: %v", err)
	}
	return gdb
}

// The send endpoint's Idempotency-Key mapping (GAP-05): the header is
// extracted, trimmed and length-checked by the handler and passed down as the
// service request's dedup key — exercised over the real EmailHandler and the
// real email service backed by the minimal fake driver below (the cancel
// handler tests' arrangement). The keyed lookup SELECT is answered with a
// canned winner row, so the replay response and the absence of any INSERT are
// observed end to end; without the header no keyed lookup runs at all.

// eidState is the fake-driver state: the bound key of every dedup lookup
// SELECT, the canned replay row (empty uuid = lookups miss), and the INSERTs
// the create path attempted.
type eidState struct {
	mu           sync.Mutex
	keyedLookups [][]driver.Value
	winnerUUID   string
	inserts      []eidInsert
	updates      int
	insertID     int64
}

type eidInsert struct {
	table  string
	values map[string]driver.Value
}

func (s *eidState) recordKeyedLookup(vals []driver.Value) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keyedLookups = append(s.keyedLookups, vals)
}

func (s *eidState) recordInsert(table string, values map[string]driver.Value) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inserts = append(s.inserts, eidInsert{table: table, values: values})
}

func (s *eidState) noteUpdate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.updates++
}

type eidConn struct{ state *eidState }

func (c *eidConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("no prepare") }
func (c *eidConn) Close() error                        { return nil }
func (c *eidConn) Begin() (driver.Tx, error)           { return eidTx{}, nil }

type eidTx struct{}

func (eidTx) Commit() error   { return nil }
func (eidTx) Rollback() error { return nil }

type eidResult struct{}

func (eidResult) LastInsertId() (int64, error) { return 0, nil }
func (eidResult) RowsAffected() (int64, error) { return 1, nil }

// eidReturningFrom answers the RETURNING columns of an INSERT the way postgres
// does: the values the statement bound, with the server-side defaults standing
// in for columns the insert left to the database.
func eidReturningFrom(values map[string]driver.Value, cols []string, insertID int64) ([][]driver.Value, []string) {
	if len(cols) == 0 {
		return [][]driver.Value{{insertID}}, []string{"id"}
	}
	row := make([]driver.Value, 0, len(cols))
	for _, col := range cols {
		if v, ok := values[col]; ok && v != nil {
			row = append(row, v)
			continue
		}
		switch col {
		case "id":
			row = append(row, insertID)
		case "created_at", "updated_at":
			row = append(row, time.Now())
		default:
			row = append(row, int64(1))
		}
	}
	return [][]driver.Value{row}, cols
}

func (c *eidConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if table, values, ok := eidParseInsert(query, args); ok {
		c.state.recordInsert(table, values)
		return eidResult{}, nil
	}
	if strings.Contains(strings.ToLower(query), "update") {
		c.state.noteUpdate()
	}
	return eidResult{}, nil
}

func (c *eidConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if table, values, ok := eidParseInsert(query, args); ok {
		c.state.recordInsert(table, values)
		returnCols := eidReturningOf(query)
		rows, cols := eidReturningFrom(values, returnCols, c.state.insertID)
		return &eidRows{cols: cols, rows: rows}, nil
	}
	lower := strings.ToLower(query)
	if strings.Contains(lower, "select") && strings.Contains(lower, "idempotency_key") {
		vals := make([]driver.Value, len(args))
		for i, a := range args {
			vals[i] = a.Value
		}
		c.state.recordKeyedLookup(vals)
		c.state.mu.Lock()
		uuid := c.state.winnerUUID
		c.state.mu.Unlock()
		if uuid != "" {
			return &eidRows{
				cols: []string{"id", "uuid", "user_id", "workspace_id", "status"},
				rows: [][]driver.Value{{int64(31), uuid, int64(7), nil, string(models.EmailStatusQueued)}},
			}, nil
		}
		// Key unseen: empty result.
		return &eidRows{cols: []string{"id"}}, nil
	}
	// Empty result for every other SELECT (no SMTP servers, nothing).
	return &eidRows{cols: []string{"id"}}, nil
}

type eidRows struct {
	cols []string
	rows [][]driver.Value
	i    int
}

func (r *eidRows) Columns() []string { return r.cols }
func (r *eidRows) Close() error      { return nil }
func (r *eidRows) Next(dest []driver.Value) error {
	if r.i >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.i])
	r.i++
	return nil
}

type eidConnector struct{ state *eidState }

func (c eidConnector) Connect(context.Context) (driver.Conn, error) {
	return &eidConn{state: c.state}, nil
}
func (c eidConnector) Driver() driver.Driver { return eidDrv{} }

type eidDrv struct{}

func (eidDrv) Open(string) (driver.Conn, error) { return nil, errors.New("use sql.OpenDB") }

// eidTableName extracts the first quoted table name from a statement.
func eidTableName(query string) string {
	i := strings.Index(query, `"`)
	if i < 0 {
		return ""
	}
	j := strings.Index(query[i+1:], `"`)
	if j < 0 {
		return ""
	}
	return query[i+1 : i+1+j]
}

// eidParseInsert extracts the table and the column→value map of a single-row
// INSERT (gorm binds one arg per $N placeholder, in column order).
func eidParseInsert(query string, args []driver.NamedValue) (string, map[string]driver.Value, bool) {
	if !strings.Contains(strings.ToUpper(query), "INSERT INTO") {
		return "", nil, false
	}
	table := eidTableName(query)
	open := strings.Index(query, "(")
	closeIdx := strings.Index(query, ")")
	if open < 0 || closeIdx < open {
		return "", nil, false
	}
	colPart := query[open+1 : closeIdx]
	var cols []string
	for _, c := range strings.Split(colPart, ",") {
		col := strings.Trim(strings.TrimSpace(c), `"`)
		if col != "" {
			cols = append(cols, col)
		}
	}
	values := map[string]driver.Value{}
	for i, col := range cols {
		if i < len(args) {
			values[col] = args[i].Value
		}
	}
	return table, values, true
}

// eidReturningOf parses the RETURNING column list.
func eidReturningOf(query string) []string {
	lower := strings.ToLower(query)
	i := strings.Index(lower, "returning")
	if i < 0 {
		return nil
	}
	var cols []string
	for _, p := range strings.Split(query[i+len("returning"):], ",") {
		col := strings.Trim(strings.TrimSpace(p), `"`)
		if col != "" && !strings.Contains(col, " ") {
			cols = append(cols, col)
		}
	}
	return cols
}

// eidStubEnqueuer records the enqueue calls the async send path makes.
type eidStubEnqueuer struct{ enqueued []uint }

func (s *eidStubEnqueuer) EnqueueEmailSend(emailID uint, _ string) error {
	s.enqueued = append(s.enqueued, emailID)
	return nil
}

func (s *eidStubEnqueuer) EnqueueEmailSendAt(emailID uint, _ string, _ time.Time) error {
	s.enqueued = append(s.enqueued, emailID)
	return nil
}

// eidFakeRedis is the minimal redis.Cmdable the rate limiter's Allow touches
// (INCR + EXPIRE) — the email package's no-Redis-test-dependency arrangement.
type eidFakeRedis struct{ redis.Cmdable }

func (eidFakeRedis) Incr(context.Context, string) *redis.IntCmd {
	cmd := redis.NewIntCmd(context.Background())
	cmd.SetVal(1)
	return cmd
}

func (eidFakeRedis) Expire(context.Context, string, time.Duration) *redis.BoolCmd {
	cmd := redis.NewBoolCmd(context.Background())
	cmd.SetVal(true)
	return cmd
}

// eidHarness backs a real EmailHandler Send route with the real email service
// over the canned-row fake driver. The cache client points at a refused loopback
// port (fast, error-ignored): the handler's post-send invalidations never
// observe a live Redis in tests.
func eidHarness(t *testing.T, state *eidState) *okapi.TestServer {
	t.Helper()
	gdb := eidGorm(t, state)
	svc := email.NewService(repositories.NewEmailRepository(gdb), nil, nil, nil,
		ratelimit.NewRedisLimiter(eidFakeRedis{}, 1000000, 1000000), nil, false)
	enq := &eidStubEnqueuer{}
	svc.SetEnqueuer(enq)
	cc := cache.New(redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", DialTimeout: 50 * time.Millisecond, MaxRetries: -1}))
	o := okapi.NewTestServer(t)
	h := NewEmailHandler(svc, nil, nil, cc)
	g := o.Group("/api/v1", func(c *okapi.Context) error {
		c.Set("user_id", 7)
		return c.Next()
	})
	g.Post("/emails/send", okapi.H(h.Send))
	return o
}

func eidSendRequest(key string) *http.Request {
	body := `{"from":"sender@example.test","to":["rcpt@example.test"],"subject":"hello"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/emails/send", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	return req
}

// TestEmailSendHandlerForwardsIdempotencyKeyHeader proves the header is
// extracted, trimmed, and passed down: the service's dedup lookup carries the
// exact key, and its hit replays the existing email in the standard envelope.
func TestEmailSendHandlerForwardsIdempotencyKeyHeader(t *testing.T) {
	state := &eidState{winnerUUID: "replayed-uuid-1", insertID: 55}
	o := eidHarness(t, state)

	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, eidSendRequest("  key-abc  "))
	if rec.Code != http.StatusOK {
		t.Fatalf("replay status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	var envelope dto.Response[email.SendResponse]
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v (body %s)", err, rec.Body.String())
	}
	if !envelope.Success || envelope.Data.ID != "replayed-uuid-1" || envelope.Data.Status != models.EmailStatusQueued {
		t.Errorf("envelope = %+v, want success replaying the existing email", envelope)
	}
	if got := len(state.keyedLookups); got != 1 {
		t.Fatalf("dedup lookups = %d, want 1", got)
	}
	if got := state.keyedLookups[0][0]; got != "key-abc" {
		t.Errorf("dedup lookup bound %v, want the trimmed key-abc", got)
	}
	if got := len(state.inserts); got != 0 {
		t.Errorf("replay inserted %d rows, want 0", got)
	}
}

// TestEmailSendHandlerAbsentHeaderKeepsLegacyPath proves the nil-key behavior:
// an absent header (and a whitespace-only one) never triggers the dedup lookup
// and the send proceeds exactly as before — create, enqueue, standard envelope.
func TestEmailSendHandlerAbsentHeaderKeepsLegacyPath(t *testing.T) {
	cases := []struct {
		name    string
		headers string
	}{
		{"absent header", ""},
		{"whitespace-only header", "   "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state := &eidState{insertID: 55}
			o := eidHarness(t, state)

			rec := httptest.NewRecorder()
			o.ServeHTTP(rec, eidSendRequest(tc.headers))
			if rec.Code != http.StatusOK {
				t.Fatalf("send status = %d (body %s), want 200", rec.Code, rec.Body.String())
			}
			var envelope dto.Response[email.SendResponse]
			if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
				t.Fatalf("decode envelope: %v (body %s)", err, rec.Body.String())
			}
			// The created email's uuid is the service-generated value bound in
			// the INSERT (RETURNING only carries the DB-generated id here).
			if len(state.inserts) != 1 {
				t.Fatalf("inserts = %d, want 1 before asserting the envelope", len(state.inserts))
			}
			wantID := fmt.Sprint(state.inserts[0].values["uuid"])
			if !envelope.Success || envelope.Data.ID != wantID || envelope.Data.Status != models.EmailStatusQueued {
				t.Errorf("envelope = %+v, want success with the created email %q", envelope, wantID)
			}
			if got := len(state.keyedLookups); got != 0 {
				t.Errorf("dedup lookups = %d, want 0 (nil key)", got)
			}
			if got := len(state.inserts); got != 1 {
				t.Errorf("inserts = %d, want 1 (the ordinary create)", got)
			}
		})
	}
}

// TestEmailSendHandlerRejectsOverLengthKey proves the over-length key is
// refused with the standard error envelope before anything is looked up or
// created.
func TestEmailSendHandlerRejectsOverLengthKey(t *testing.T) {
	state := &eidState{insertID: 55}
	o := eidHarness(t, state)

	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, eidSendRequest(strings.Repeat("k", 256)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("over-length key status = %d (body %s), want 400", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "exceeds 255 characters") {
		t.Errorf("refusal body does not carry the typed error: %s", rec.Body.String())
	}
	if got := len(state.keyedLookups); got != 0 {
		t.Errorf("dedup lookups = %d, want 0 (refused up front)", got)
	}
	if got := len(state.inserts); got != 0 {
		t.Errorf("inserts = %d, want 0 (refused up front)", got)
	}
}
