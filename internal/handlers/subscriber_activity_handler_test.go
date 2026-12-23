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
	"time"

	"github.com/goposta/posta/internal/dto"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// The GAP-32 activity endpoints' HTTP mapping over the minimal fake driver
// (the cancel handler tests' arrangement): the envelope shapes, the
// foreign-resource 404s and the fail-closed posture of an unwired repo. The
// SQL-level scoping itself is pinned against real Postgres in
// internal/storage/repositories/subscriber_activity_repo_test.go.

// actState is the fake-driver state: each SELECT the flow issues is answered
// by canned rows keyed on the queried table (nil rows = the lookup misses).
type actState struct {
	mu sync.Mutex

	subRows  [][]driver.Value // "subscribers": the scoped subscriber lookup
	subCols  []string
	countRow driver.Value // "email_events" + count(*): the timeline total
	evRows   [][]driver.Value
	evCols   []string

	listRows [][]driver.Value // "subscriber_lists": the reason-report list lookup
	listCols []string

	reasonRows [][]driver.Value // "subscriber_list_unsubscribes": histogram rows
	reasonCols []string
	byListRows [][]driver.Value // the per-list breakdown (query carries list_name)
	byListCols []string
}

func (s *actState) seedSubscriber(id, ws int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subCols = []string{"id", "email", "workspace_id", "user_id"}
	s.subRows = [][]driver.Value{{id, "alice@test.local", ws, int64(3)}}
}

type actConn struct{ state *actState }

func (c *actConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("no prepare") }
func (c *actConn) Close() error                        { return nil }
func (c *actConn) Begin() (driver.Tx, error)           { return actTx{}, nil }

type actTx struct{}

func (actTx) Commit() error   { return nil }
func (actTx) Rollback() error { return nil }

type actResult struct{}

func (actResult) LastInsertId() (int64, error) { return 0, nil }
func (actResult) RowsAffected() (int64, error) { return 0, nil }

func (c *actConn) ExecContext(_ context.Context, _ string, _ []driver.NamedValue) (driver.Result, error) {
	return actResult{}, nil
}

func (c *actConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	q := strings.ToLower(query)
	s := c.state
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case strings.Contains(q, "subscriber_list_unsubscribes"):
		if strings.Contains(q, "list_name") {
			return &actRows{cols: orDefault(s.byListCols, "list_id"), rows: s.byListRows}, nil
		}
		return &actRows{cols: orDefault(s.reasonCols, "reason"), rows: s.reasonRows}, nil
	case strings.Contains(q, "subscriber_lists"):
		return &actRows{cols: orDefault(s.listCols, "id"), rows: s.listRows}, nil
	case strings.Contains(q, "email_events"):
		if strings.Contains(q, "count(") {
			return &actRows{cols: []string{"count"}, rows: [][]driver.Value{{s.countRow}}}, nil
		}
		return &actRows{cols: orDefault(s.evCols, "type"), rows: s.evRows}, nil
	case strings.Contains(q, `"subscribers"`):
		return &actRows{cols: orDefault(s.subCols, "id"), rows: s.subRows}, nil
	}
	return &actRows{cols: []string{"id"}}, nil
}

func orDefault(cols []string, fallback string) []string {
	if cols == nil {
		return []string{fallback}
	}
	return cols
}

type actRows struct {
	cols []string
	rows [][]driver.Value
	i    int
}

func (r *actRows) Columns() []string { return r.cols }
func (r *actRows) Close() error      { return nil }
func (r *actRows) Next(dest []driver.Value) error {
	if r.i >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.i])
	r.i++
	return nil
}

type actConnector struct{ state *actState }

func (c actConnector) Connect(context.Context) (driver.Conn, error) {
	return &actConn{state: c.state}, nil
}
func (c actConnector) Driver() driver.Driver { return actDrv{} }

type actDrv struct{}

func (actDrv) Open(string) (driver.Conn, error) { return nil, errors.New("use sql.OpenDB") }

// actHarness backs the real SubscriberHandler activity routes with the canned
// fake driver. wire=false leaves the repo unwired to pin the fail-closed 500.
func actHarness(t *testing.T, state *actState, wire bool) *okapi.TestServer {
	t.Helper()
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: sql.OpenDB(actConnector{state})}), &gorm.Config{
		DisableAutomaticPing:   true,
		SkipDefaultTransaction: true,
		Logger:                 gormlogger.Discard,
	})
	if err != nil {
		t.Fatalf("open activity fake gorm: %v", err)
	}
	h := NewSubscriberHandler(nil)
	if wire {
		h.SetActivityRepo(repositories.NewSubscriberActivityRepository(gdb))
	}
	o := okapi.NewTestServer(t)
	g := o.Group("/api/v1", func(c *okapi.Context) error {
		c.Set("user_id", 7)
		c.Set("workspace_id", 7)
		return c.Next()
	})
	g.Get("/subscribers/{id}/activity", okapi.H(h.Activity))
	g.Get("/subscribers/unsubscribe-reasons", okapi.H(h.UnsubscribeReasons))
	return o
}

func TestSubscriberActivityHandlerReturnsPaginatedEnvelope(t *testing.T) {
	state := &actState{countRow: int64(2)}
	state.seedSubscriber(5, 7)
	state.evCols = []string{"type", "occurred_at", "email_uuid", "url", "detail", "campaign_id", "campaign_name"}
	state.evRows = [][]driver.Value{
		{"bounced", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), "uuid-1", "", "mailbox unavailable", nil, ""},
		{"clicked", time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC), "uuid-2", "https://example.test/offer", "", int64(11), "Act campaign"},
	}
	o := actHarness(t, state, true)

	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/subscribers/5/activity?page=0&size=20", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("activity status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	var envelope dto.PageableResponse[SubscriberActivityItem]
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v (body %s)", err, rec.Body.String())
	}
	if !envelope.Success || len(envelope.Data) != 2 {
		t.Fatalf("envelope = %+v, want success with 2 timeline rows", envelope)
	}
	if envelope.Pageable.TotalElements != 2 || envelope.Pageable.CurrentPage != 0 || envelope.Pageable.Size != 20 {
		t.Errorf("pageable = %+v, want total 2 / page 0 / size 20", envelope.Pageable)
	}
	if envelope.Data[0].Type != "bounced" || envelope.Data[0].EmailUUID != "uuid-1" || envelope.Data[0].Detail != "mailbox unavailable" {
		t.Errorf("row 0 = %+v, want the newest bounce with its message reference", envelope.Data[0])
	}
	if envelope.Data[1].CampaignID == nil || *envelope.Data[1].CampaignID != 11 || envelope.Data[1].CampaignName != "Act campaign" {
		t.Errorf("row 1 campaign = %v/%q, want the joined campaign reference", envelope.Data[1].CampaignID, envelope.Data[1].CampaignName)
	}
	if envelope.Data[1].URL != "https://example.test/offer" {
		t.Errorf("row 1 url = %q, want the clicked destination", envelope.Data[1].URL)
	}
}

func TestSubscriberActivityHandlerMapsUnknownSubscriberTo404(t *testing.T) {
	// No canned subscriber row: the scoped lookup misses → 404, the same
	// mapping a foreign-workspace ID gets after the repo's scoped resolution.
	o := actHarness(t, &actState{}, true)
	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/subscribers/99/activity", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown subscriber status = %d (body %s), want 404", rec.Code, rec.Body.String())
	}
}

func TestSubscriberActivityHandlerFailsClosedWhenUnwired(t *testing.T) {
	o := actHarness(t, &actState{}, false)
	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/subscribers/5/activity", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("unwired repo status = %d (body %s), want 500", rec.Code, rec.Body.String())
	}
}

func TestUnsubscribeReasonsHandlerReturnsHistogramEnvelope(t *testing.T) {
	state := &actState{
		reasonCols: []string{"reason", "count"},
		reasonRows: [][]driver.Value{
			{"too_frequent", int64(2)},
			{"", int64(1)},
		},
		byListCols: []string{"list_id", "list_name", "reason", "count"},
		byListRows: [][]driver.Value{
			{int64(3), "Alpha", "too_frequent", int64(2)},
		},
	}
	o := actHarness(t, state, true)

	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/subscribers/unsubscribe-reasons", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("reasons status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	var envelope dto.Response[UnsubscribeReasonReport]
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v (body %s)", err, rec.Body.String())
	}
	if !envelope.Success {
		t.Fatalf("envelope = %+v, want success", envelope)
	}
	if len(envelope.Data.Reasons) != 2 || envelope.Data.Reasons[0].Reason != "too_frequent" || envelope.Data.Reasons[0].Count != 2 {
		t.Errorf("reasons = %+v, want the workspace histogram", envelope.Data.Reasons)
	}
	if len(envelope.Data.ByList) != 1 || envelope.Data.ByList[0].ListName != "Alpha" || envelope.Data.ByList[0].ListID != 3 {
		t.Errorf("by_list = %+v, want the per-list breakdown", envelope.Data.ByList)
	}
}

func TestUnsubscribeReasonsHandlerMapsForeignListTo404(t *testing.T) {
	// list_id set but the scoped list lookup misses (foreign or unknown list)
	// → 404, never a cross-workspace aggregate.
	o := actHarness(t, &actState{}, true)
	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/subscribers/unsubscribe-reasons?list_id=99", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("foreign list status = %d (body %s), want 404", rec.Code, rec.Body.String())
	}
}
