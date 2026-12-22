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
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/goposta/posta/internal/dto"
	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/email"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// The cancel endpoint's HTTP mapping (GAP-01): the service's typed outcomes —
// unknown/foreign email → 404, a non-scheduled email → 400, a won claim →
// 200 with the cancelled status in the standard envelope — exercised over the
// real EmailHandler and the real email service backed by the minimal fake
// driver below (the compose handler tests' arrangement: the email package's
// own suite covers the service; this only needs the mapping to run).

// ecState is the fake-driver state: the canned email row the uuid lookup
// answers with (nil cols = the lookup misses) and the rows-affected count
// the claim UPDATE reports.
type ecState struct {
	mu        sync.Mutex
	rowCols   []string
	rowVals   []driver.Value
	claimRows int64
}

func (s *ecState) seedRow(id int64, uuid string, userID int64, status models.EmailStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rowCols = []string{"id", "uuid", "user_id", "status"}
	s.rowVals = []driver.Value{id, uuid, userID, string(status)}
}

type ecConn struct{ state *ecState }

func (c *ecConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("no prepare") }
func (c *ecConn) Close() error                        { return nil }
func (c *ecConn) Begin() (driver.Tx, error)           { return ecTx{}, nil }

type ecTx struct{}

func (ecTx) Commit() error   { return nil }
func (ecTx) Rollback() error { return nil }

type ecResult struct{ rows int64 }

func (r ecResult) LastInsertId() (int64, error) { return 0, nil }
func (r ecResult) RowsAffected() (int64, error) { return r.rows, nil }

func (c *ecConn) ExecContext(_ context.Context, _ string, _ []driver.NamedValue) (driver.Result, error) {
	c.state.mu.Lock()
	rows := c.state.claimRows
	c.state.mu.Unlock()
	return ecResult{rows: rows}, nil
}

func (c *ecConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(strings.ToLower(query), "select") {
		c.state.mu.Lock()
		cols, vals := c.state.rowCols, c.state.rowVals
		c.state.mu.Unlock()
		if cols != nil {
			return &ecRows{cols: cols, rows: [][]driver.Value{vals}}, nil
		}
	}
	// Empty result for every other SELECT: unknown uuid, no servers, none.
	return &ecRows{cols: []string{"id"}}, nil
}

type ecRows struct {
	cols []string
	rows [][]driver.Value
	i    int
}

func (r *ecRows) Columns() []string { return r.cols }
func (r *ecRows) Close() error      { return nil }
func (r *ecRows) Next(dest []driver.Value) error {
	if r.i >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.i])
	r.i++
	return nil
}

type ecConnector struct{ state *ecState }

func (c ecConnector) Connect(context.Context) (driver.Conn, error) {
	return &ecConn{state: c.state}, nil
}
func (c ecConnector) Driver() driver.Driver { return ecDrv{} }

type ecDrv struct{}

func (ecDrv) Open(string) (driver.Conn, error) { return nil, errors.New("use sql.OpenDB") }

// ecHarness backs a real EmailHandler Cancel route with the canned-row fake
// driver. Only the caller identity is seeded into the context — the Retry /
// Cancel mapping reads nothing else.
func ecHarness(t *testing.T, state *ecState) *okapi.TestServer {
	t.Helper()
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: sql.OpenDB(ecConnector{state})}), &gorm.Config{
		DisableAutomaticPing:   true,
		SkipDefaultTransaction: true,
		Logger:                 gormlogger.Discard,
	})
	if err != nil {
		t.Fatalf("open cancel fake gorm: %v", err)
	}
	svc := email.NewService(repositories.NewEmailRepository(gdb), nil, nil, nil, nil, nil, false)
	o := okapi.NewTestServer(t)
	h := NewEmailHandler(svc, nil, nil, nil)
	g := o.Group("/api/v1", func(c *okapi.Context) error {
		c.Set("user_id", 7)
		return c.Next()
	})
	g.Post("/emails/{id}/cancel", okapi.H(h.Cancel))
	return o
}

func TestEmailCancelHandlerMapsServiceOutcomes(t *testing.T) {
	// Unknown uuid → 404.
	o := ecHarness(t, &ecState{})
	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/emails/no-such-email/cancel", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown uuid status = %d (body %s), want 404", rec.Code, rec.Body.String())
	}

	// A sent email is not cancellable → 400 with the typed refusal.
	sent := &ecState{claimRows: 1}
	sent.seedRow(31, "sched-uuid-1", 7, models.EmailStatusSent)
	o = ecHarness(t, sent)
	rec = httptest.NewRecorder()
	o.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/emails/sched-uuid-1/cancel", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("sent email status = %d (body %s), want 400", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "only scheduled emails can be cancelled") {
		t.Errorf("refusal body does not carry the typed error: %s", rec.Body.String())
	}

	// The owner's scheduled email cancels → 200, cancelled status, envelope.
	sched := &ecState{claimRows: 1}
	sched.seedRow(31, "sched-uuid-1", 7, models.EmailStatusScheduled)
	o = ecHarness(t, sched)
	rec = httptest.NewRecorder()
	o.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/emails/sched-uuid-1/cancel", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("scheduled email status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	var envelope dto.Response[email.SendResponse]
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v (body %s)", err, rec.Body.String())
	}
	if !envelope.Success || envelope.Data.ID != "sched-uuid-1" || envelope.Data.Status != models.EmailStatusCancelled {
		t.Errorf("envelope = %+v, want success with the cancelled status", envelope)
	}
}
