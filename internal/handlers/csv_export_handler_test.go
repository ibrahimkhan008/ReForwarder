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
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/csv"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// The GAP-27 CSV exports' HTTP mapping: text/csv with a filename-bearing
// Content-Disposition (never the JSON envelope once the stream opens), JSON
// errors for the refusals that happen before the first byte (unknown list or
// segment, malformed filters), and csv.Writer quoting that round-trips commas,
// quotes and newlines in values. Arranged over the real handlers backed by the
// minimal fake driver below (the email cancel handler tests' arrangement);
// ListMessagesForExport's SQL shape is covered DB-backed in the repositories
// package.

// cexRow is one canned result set: the columns the fake driver reports and
// the values of a single row.
type cexRow struct {
	cols []string
	vals []driver.Value
}

// cexState is the fake-driver state, dispatched on the query's table name:
// the count rows every paged read also issues, the single lookups (segment,
// list) and the repeated paged result sets (subscribers, emails).
type cexState struct {
	mu         sync.Mutex
	countVal   int64
	segmentRow *cexRow
	listRow    *cexRow
	subCols    []string
	subRows    [][]driver.Value
	emailCols  []string
	emailRows  [][]driver.Value
}

func (s *cexState) snapshot() (count int64, seg, list *cexRow, subCols, emailCols []string, subRows, emailRows [][]driver.Value) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.countVal, s.segmentRow, s.listRow, s.subCols, s.emailCols, s.subRows, s.emailRows
}

type cexConn struct{ state *cexState }

func (c *cexConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("no prepare") }
func (c *cexConn) Close() error                        { return nil }
func (c *cexConn) Begin() (driver.Tx, error)           { return cexTx{}, nil }

type cexTx struct{}

func (cexTx) Commit() error   { return nil }
func (cexTx) Rollback() error { return nil }

func (c *cexConn) ExecContext(_ context.Context, _ string, _ []driver.NamedValue) (driver.Result, error) {
	return cexResult{}, nil
}

type cexResult struct{}

func (cexResult) LastInsertId() (int64, error) { return 0, nil }
func (cexResult) RowsAffected() (int64, error) { return 0, nil }

func (c *cexConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	lq := strings.ToLower(query)
	count, seg, list, subCols, emailCols, subRows, emailRows := c.state.snapshot()

	// Every paged repo read opens with a COUNT; the canned count value is
	// never asserted — the export pager decides exhaustion by short pages.
	if strings.Contains(lq, "count(") {
		return &cexRows{cols: []string{"count"}, rows: [][]driver.Value{{count}}}, nil
	}
	switch {
	case strings.Contains(lq, `"segments"`):
		if seg != nil {
			return &cexRows{cols: seg.cols, rows: [][]driver.Value{seg.vals}}, nil
		}
	case strings.Contains(lq, `"subscriber_lists"`):
		if list != nil {
			return &cexRows{cols: list.cols, rows: [][]driver.Value{list.vals}}, nil
		}
	case strings.Contains(lq, `"emails"`):
		return &cexRows{cols: emailCols, rows: emailRows}, nil
	case strings.Contains(lq, `"subscribers"`):
		return &cexRows{cols: subCols, rows: subRows}, nil
	}
	// Empty result for everything else: unknown segment/list, no rows.
	return &cexRows{cols: []string{"id"}}, nil
}

type cexRows struct {
	cols []string
	rows [][]driver.Value
	i    int
}

func (r *cexRows) Columns() []string { return r.cols }
func (r *cexRows) Close() error      { return nil }
func (r *cexRows) Next(dest []driver.Value) error {
	if r.i >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.i])
	r.i++
	return nil
}

type cexConnector struct{ state *cexState }

func (c cexConnector) Connect(context.Context) (driver.Conn, error) {
	return &cexConn{state: c.state}, nil
}
func (c cexConnector) Driver() driver.Driver { return cexDrv{} }

type cexDrv struct{}

func (cexDrv) Open(string) (driver.Conn, error) { return nil, errors.New("use sql.OpenDB") }

// cexHarness backs the real CSVExportHandler with the canned-row fake driver,
// mounting the four export paths the way internal/routes registers them. The
// caller identity is seeded into the context (user 7 in workspace 3).
func cexHarness(t *testing.T, state *cexState) *okapi.TestServer {
	t.Helper()
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: sql.OpenDB(cexConnector{state})}), &gorm.Config{
		DisableAutomaticPing:   true,
		SkipDefaultTransaction: true,
		Logger:                 gormlogger.Discard,
	})
	if err != nil {
		t.Fatalf("open csv export fake gorm: %v", err)
	}
	h := NewCSVExportHandler(
		repositories.NewSubscriberRepository(gdb),
		repositories.NewSubscriberListRepository(gdb),
		repositories.NewSegmentRepository(gdb),
		repositories.NewEmailRepository(gdb),
	)
	o := okapi.NewTestServer(t)
	g := o.Group("/api/v1", func(c *okapi.Context) error {
		c.Set("user_id", 7)
		c.Set("workspace_id", 3)
		return c.Next()
	})
	g.Get("/subscribers/export", h.ExportSubscribers)
	g.Get("/subscriber-lists/{id:int}/export", okapi.H(h.ExportSubscriberList))
	g.Get("/segments/{id:int}/export", okapi.H(h.ExportSegment))
	g.Get("/logs/messages/export", h.ExportMessages)
	return o
}

// cexGet performs one GET and returns the recorder.
func cexGet(t *testing.T, o *okapi.TestServer, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// cexParseCSV parses a streamed body with the real csv reader — the same
// parser an import side would run — so quoting/escaping is exercised
// end-to-end.
func cexParseCSV(t *testing.T, body string) [][]string {
	t.Helper()
	records, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v (body %q)", err, body)
	}
	return records
}

var cexExportDay = time.Now().UTC().Format("20060102")

// seedSubscriberRow builds one canned subscriber result row; nasty values
// (comma, double quotes, newline) exercise the csv writer's quoting.
func seedSubscriberRow(id int64, email, name string, customFields string) []driver.Value {
	created := time.Date(2026, 3, 14, 9, 26, 53, 0, time.UTC)
	return []driver.Value{
		id, email, name, "subscribed", customFields, "Europe/Berlin", "en",
		nil, nil, created,
	}
}

var cexSubCols = []string{
	"id", "email", "name", "status", "custom_fields", "timezone", "language",
	"subscribed_at", "unsubscribed_at", "created_at",
}

func TestExportSubscribersStreamsCSV(t *testing.T) {
	nastyName := `Doe, Jane "JD"` + "\nLine2"
	state := &cexState{
		subCols: cexSubCols,
		subRows: [][]driver.Value{
			seedSubscriberRow(1, "one@example.test", "Plain Name", `{"plan":"pro"}`),
			seedSubscriberRow(2, "two@example.test", nastyName, `{"note":"say \"hi\", ok"}`),
		},
	}
	o := cexHarness(t, state)
	rec := cexGet(t, o, "/api/v1/subscribers/export?search=example&status=subscribed")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	// The stream's headers: CSV content type, a filename-bearing disposition,
	// no caching, no sniffing — the audit export's exact idiom.
	if got := rec.Header().Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/csv; charset=utf-8", got)
	}
	wantDisposition := `attachment; filename="subscribers-` + cexExportDay + `.csv"`
	if got := rec.Header().Get("Content-Disposition"); got != wantDisposition {
		t.Errorf("Content-Disposition = %q, want %q", got, wantDisposition)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}

	records := cexParseCSV(t, rec.Body.String())
	if len(records) != 3 { // header + 2 rows
		t.Fatalf("csv records = %d, want 3 (header + 2 rows)", len(records))
	}
	wantHeader := []string{
		"id", "email", "name", "status", "custom_fields", "timezone", "language",
		"subscribed_at", "unsubscribed_at", "created_at",
	}
	for i, w := range wantHeader {
		if records[0][i] != w {
			t.Errorf("header[%d] = %q, want %q", i, records[0][i], w)
		}
	}
	if records[1][0] != "1" || records[1][1] != "one@example.test" || records[1][4] != `{"plan":"pro"}` {
		t.Errorf("plain row = %v, want the seeded values", records[1])
	}
	// Row fidelity: commas, double quotes and newlines inside values survive
	// the writer/parser round-trip exactly.
	if records[2][2] != nastyName {
		t.Errorf("nasty name round-trip = %q, want %q", records[2][2], nastyName)
	}
	if records[2][4] != `{"note":"say \"hi\", ok"}` {
		t.Errorf("custom fields round-trip = %q", records[2][4])
	}
	// Absent timestamps stay empty, present ones RFC3339.
	if records[1][7] != "" || records[1][8] != "" {
		t.Errorf("absent timestamps = %q/%q, want empty", records[1][7], records[1][8])
	}
	if records[1][9] != "2026-03-14T09:26:53Z" {
		t.Errorf("created_at = %q, want 2026-03-14T09:26:53Z", records[1][9])
	}
}

func TestExportSubscriberListNotFoundReturnsJSONError(t *testing.T) {
	o := cexHarness(t, &cexState{}) // no list seeded: the lookup misses
	rec := cexGet(t, o, "/api/v1/subscriber-lists/42/export")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d (body %s), want 404", rec.Code, rec.Body.String())
	}
	// The refusal happens before the first byte, so it is still a JSON error,
	// never a half-opened CSV stream.
	if strings.Contains(rec.Body.String(), "id,email,name") {
		t.Errorf("404 body carries CSV header: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "subscriber list not found") {
		t.Errorf("404 body does not carry the typed error: %s", rec.Body.String())
	}
}

func TestExportSubscriberListStreamsMemberRows(t *testing.T) {
	created := time.Date(2026, 3, 14, 9, 26, 53, 0, time.UTC)
	state := &cexState{
		listRow: &cexRow{
			cols: []string{"id", "user_id", "workspace_id", "name", "description", "type", "filter_rules", "double_opt_in", "created_at", "updated_at"},
			vals: []driver.Value{int64(5), int64(7), int64(3), "Newsletter", "", "static", nil, false, created, nil},
		},
		subCols: []string{"id", "email", "name", "status", "custom_fields", "timezone", "language", "subscribed_at", "unsubscribed_at", "created_at", "member_status"},
		subRows: [][]driver.Value{
			{int64(1), "one@example.test", "One", "subscribed", nil, "", "", nil, nil, created, "confirmed"},
			{int64(2), "two@example.test", "Two", "subscribed", nil, "", "", nil, nil, created, "pending"},
		},
	}
	o := cexHarness(t, state)
	rec := cexGet(t, o, "/api/v1/subscriber-lists/5/export")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	wantDisposition := `attachment; filename="subscriber-list-5-` + cexExportDay + `.csv"`
	if got := rec.Header().Get("Content-Disposition"); got != wantDisposition {
		t.Errorf("Content-Disposition = %q, want %q", got, wantDisposition)
	}
	records := cexParseCSV(t, rec.Body.String())
	if len(records) != 3 {
		t.Fatalf("csv records = %d, want 3 (header + 2 members)", len(records))
	}
	if records[0][3] != "member_status" || records[0][4] != "subscriber_status" {
		t.Errorf("member header = %v, want member_status + subscriber_status columns", records[0])
	}
	// The membership's own consent state travels next to the subscriber's
	// global status — the two must not be conflated.
	if records[1][3] != "confirmed" || records[1][4] != "subscribed" {
		t.Errorf("confirmed member row = %v", records[1])
	}
	if records[2][3] != "pending" {
		t.Errorf("pending member row member_status = %q, want pending", records[2][3])
	}
}

func TestExportSegmentStreamsMemberRows(t *testing.T) {
	created := time.Date(2026, 3, 14, 9, 26, 53, 0, time.UTC)
	state := &cexState{
		segmentRow: &cexRow{
			cols: []string{"id", "user_id", "workspace_id", "name", "description", "condition", "created_at", "updated_at"},
			vals: []driver.Value{int64(9), int64(7), int64(3), "Deutschland", "", []byte(`{"logic":"and","groups":[{"logic":"and","rules":[{"field":"status","operator":"equals","value":"subscribed"}]}]}`), created, nil},
		},
		subCols: cexSubCols,
		subRows: [][]driver.Value{
			seedSubscriberRow(1, "one@example.test", "One", `{}`),
			seedSubscriberRow(2, "two@example.test", "Two", `{}`),
		},
	}
	o := cexHarness(t, state)
	rec := cexGet(t, o, "/api/v1/segments/9/export")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	wantDisposition := `attachment; filename="segment-9-` + cexExportDay + `.csv"`
	if got := rec.Header().Get("Content-Disposition"); got != wantDisposition {
		t.Errorf("Content-Disposition = %q, want %q", got, wantDisposition)
	}
	records := cexParseCSV(t, rec.Body.String())
	if len(records) != 3 {
		t.Fatalf("csv records = %d, want 3 (header + 2 members)", len(records))
	}
	if records[1][1] != "one@example.test" || records[2][1] != "two@example.test" {
		t.Errorf("segment member rows = %v / %v, want the segment's subscribers", records[1], records[2])
	}
}

func TestExportSegmentNotFoundReturnsJSONError(t *testing.T) {
	o := cexHarness(t, &cexState{}) // no segment seeded
	rec := cexGet(t, o, "/api/v1/segments/41/export")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d (body %s), want 404", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "segment not found") {
		t.Errorf("404 body does not carry the typed error: %s", rec.Body.String())
	}
}

func TestExportMessagesStreamsCSV(t *testing.T) {
	created := time.Date(2026, 3, 14, 9, 26, 53, 0, time.UTC)
	sent := time.Date(2026, 3, 14, 9, 27, 10, 0, time.UTC)
	nastySubject := `Subject, with "quotes" and` + "\nnewline"
	state := &cexState{
		emailCols: []string{
			"id", "uuid", "external_id", "workspace_id", "user_id", "api_key_id",
			"sender", "recipients", "subject", "template_name", "status", "error_message", "retry_count",
			"provider", "smtp_hostname", "unsubscribe_list_id", "created_at", "scheduled_at", "sent_at",
			"delivered_at", "opened_at", "clicked_at", "bounced_at", "complained_at", "unsubscribed_at",
		},
		emailRows: [][]driver.Value{
			{int64(1), "em-uuid-1", "ext-1", int64(3), int64(7), nil,
				"news@example.test", []byte(`{"r1@example.test","r2@example.test"}`), nastySubject, "welcome", "sent", "", int64(0),
				"smtp", "mx1.example.test", nil, created, nil, sent,
				nil, nil, nil, nil, nil, nil},
		},
	}
	o := cexHarness(t, state)
	rec := cexGet(t, o, "/api/v1/logs/messages/export?status=sent&contact=r1")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	wantDisposition := `attachment; filename="messages-` + cexExportDay + `.csv"`
	if got := rec.Header().Get("Content-Disposition"); got != wantDisposition {
		t.Errorf("Content-Disposition = %q, want %q", got, wantDisposition)
	}
	records := cexParseCSV(t, rec.Body.String())
	if len(records) != 2 { // header + 1 message
		t.Fatalf("csv records = %d, want 2 (header + 1 message)", len(records))
	}
	if records[0][0] != "uuid" || records[0][3] != "recipients" || records[0][19] != "unsubscribed_at" {
		t.Errorf("message header = %v", records[0])
	}
	row := records[1]
	if row[0] != "em-uuid-1" {
		t.Errorf("uuid = %q, want em-uuid-1", row[0])
	}
	// The full address list is exported (the list row shows only the first).
	if row[3] != "r1@example.test, r2@example.test" {
		t.Errorf("recipients = %q, want the joined address list", row[3])
	}
	if row[4] != nastySubject {
		t.Errorf("subject round-trip = %q, want %q", row[4], nastySubject)
	}
	if row[13] != "2026-03-14T09:27:10Z" {
		t.Errorf("sent_at = %q, want 2026-03-14T09:27:10Z", row[13])
	}
	// Absent lifecycle timestamps stay empty.
	if row[15] != "" || row[19] != "" {
		t.Errorf("absent timestamps = %q/%q, want empty", row[15], row[19])
	}
}

func TestExportMessagesValidatesFiltersBeforeStreaming(t *testing.T) {
	o := cexHarness(t, &cexState{})

	// A malformed from/to is a client error — before the first byte.
	rec := cexGet(t, o, "/api/v1/logs/messages/export?from=not-a-date")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad from status = %d (body %s), want 400", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "invalid from") {
		t.Errorf("bad from body = %s, want the typed refusal", rec.Body.String())
	}

	// The platform sends email only.
	rec = cexGet(t, o, "/api/v1/logs/messages/export?channel=sms")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad channel status = %d (body %s), want 400", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "unsupported channel") {
		t.Errorf("bad channel body = %s, want the typed refusal", rec.Body.String())
	}

	// A date-only boundary is accepted (the audit filter's format).
	rec = cexGet(t, o, "/api/v1/logs/messages/export?from=2026-03-01&to=2026-03-31")
	if rec.Code != http.StatusOK {
		t.Fatalf("date-only window status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
}

// ---------- The shared stream mechanism, driven with in-memory pages ----------

// cexStreamHarness mounts one route that runs streamCSVExport against a
// caller-provided spec — the mechanism tests need no database at all.
func cexStreamHarness(t *testing.T, spec csvExportSpec) *okapi.TestServer {
	t.Helper()
	h := NewCSVExportHandler(nil, nil, nil, nil)
	o := okapi.NewTestServer(t)
	g := o.Group("/api/v1", func(c *okapi.Context) error {
		c.Set("user_id", 7)
		c.Set("workspace_id", 3)
		return c.Next()
	})
	g.Get("/test-export", func(c *okapi.Context) error {
		return h.streamCSVExport(c, spec)
	})
	return o
}

// TestStreamCSVExportStopsAtExhaustion pins the pager's stop rule: a page
// shorter than the requested limit ends the stream without a marker row.
func TestStreamCSVExportStopsAtExhaustion(t *testing.T) {
	var seenOffsets []int
	spec := csvExportSpec{
		filePrefix: "paged",
		header:     []string{"a", "b"},
		page: func(offset, limit int) ([][]string, error) {
			seenOffsets = append(seenOffsets, offset)
			if offset == 0 {
				return [][]string{{"x", "y"}}, nil // 1 of 1 requested: short page
			}
			return nil, nil
		},
	}
	o := cexStreamHarness(t, spec)
	rec := cexGet(t, o, "/api/v1/test-export")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	records := cexParseCSV(t, rec.Body.String())
	if len(records) != 2 { // header + 1 row, no marker
		t.Fatalf("csv records = %d, want 2: %v", len(records), records)
	}
	if records[1][0] == "export.truncated" {
		t.Errorf("exhausted stream carries a truncation marker: %v", records)
	}
	if len(seenOffsets) != 1 || seenOffsets[0] != 0 {
		t.Errorf("page offsets = %v, want [0] — a short page must end the stream", seenOffsets)
	}
}

// TestStreamCSVExportPaginatesByBatch pins the read loop: the next page is
// requested at offset += the previous page's length, until the source runs out.
func TestStreamCSVExportPaginatesByBatch(t *testing.T) {
	type pageCall struct {
		offset, limit int
	}
	var calls []pageCall
	spec := csvExportSpec{
		filePrefix: "paged",
		header:     []string{"a"},
		page: func(offset, limit int) ([][]string, error) {
			calls = append(calls, pageCall{offset, limit})
			rows := make([][]string, 0, limit)
			// The first call returns a full batch, the second a short one.
			n := limit
			if offset > 0 {
				n = limit - 1
			}
			for i := 0; i < n; i++ {
				rows = append(rows, []string{"r"})
			}
			return rows, nil
		},
	}
	o := cexStreamHarness(t, spec)
	rec := cexGet(t, o, "/api/v1/test-export")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	records := cexParseCSV(t, rec.Body.String())
	wantRows := csvExportReadBatch + (csvExportReadBatch - 1)
	if len(records) != wantRows+1 { // + header
		t.Fatalf("csv records = %d, want %d (header + both pages)", len(records), wantRows+1)
	}
	if len(calls) != 2 || calls[0].offset != 0 || calls[1].offset != csvExportReadBatch {
		t.Errorf("page calls = %v, want offsets [0, %d]", calls, csvExportReadBatch)
	}
}

// TestStreamCSVExportTruncatesAtCap pins the cap: a full page reaching the cap
// stops the stream and reports the truncation in-band, the way the audit
// export does.
func TestStreamCSVExportTruncatesAtCap(t *testing.T) {
	spec := csvExportSpec{
		filePrefix: "capped",
		header:     []string{"a", "b"},
		maxRows:    5,
		page: func(offset, limit int) ([][]string, error) {
			// An endless source: every request is answered in full.
			rows := make([][]string, 0, limit)
			for i := 0; i < limit; i++ {
				rows = append(rows, []string{"x", "y"})
			}
			return rows, nil
		},
	}
	o := cexStreamHarness(t, spec)
	rec := cexGet(t, o, "/api/v1/test-export")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	records := cexParseCSV(t, rec.Body.String())
	if len(records) != 7 { // header + 5 capped rows + marker
		t.Fatalf("csv records = %d, want 7 (header + cap + marker)", len(records))
	}
	last := records[len(records)-1]
	if last[0] != "export.truncated" || last[1] != "export stopped at the 5 row cap" {
		t.Errorf("truncation marker = %v, want export.truncated + the cap reason", last)
	}
	for _, col := range last[2:] {
		if col != "" {
			t.Errorf("marker padding = %v, want empty trailing columns", last)
			break
		}
	}
}

// TestStreamCSVExportFirstPageFailureIsJSONError pins the failure contract: a
// query failing before the first byte is still a JSON error, never a CSV
// stream with a 200 status and no rows.
func TestStreamCSVExportFirstPageFailureIsJSONError(t *testing.T) {
	spec := csvExportSpec{
		filePrefix: "failing",
		header:     []string{"a"},
		page: func(offset, limit int) ([][]string, error) {
			return nil, errors.New("driver exploded")
		},
	}
	o := cexStreamHarness(t, spec)
	rec := cexGet(t, o, "/api/v1/test-export")

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d (body %s), want 500", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "a,b") {
		t.Errorf("failed export body carries CSV header: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "failed to export failing") {
		t.Errorf("failure body = %s, want the generic export error", rec.Body.String())
	}
}

// ---------- The full fidelity chain, DB-backed ----------

// csvExportDB opens the shared test Postgres (TEST_DATABASE_DSN) with the
// subscriber schema migrated and hands out a transaction rolled back on
// cleanup — the tag handler tests' posture, local to this file. Skipped when
// no test database is reachable; the fake-driver suites above carry the
// mapping whenever the database is not.
func csvExportDB(t *testing.T) *gorm.DB {
	t.Helper()
	gdb, err := gorm.Open(postgres.Open(csvExportDSN()), &gorm.Config{
		Logger: gormlogger.Discard,
	})
	if err != nil {
		t.Skipf("skipping: no test database available: %v", err)
	}
	if err := gdb.AutoMigrate(&models.User{}, &models.Subscriber{}); err != nil {
		t.Skipf("skipping: cannot migrate csv export test schema: %v", err)
	}
	tx := gdb.Begin()
	t.Cleanup(func() { tx.Rollback() })
	return tx
}

func csvExportDSN() string {
	if dsn := os.Getenv("TEST_DATABASE_DSN"); dsn != "" {
		return dsn
	}
	return "host=localhost user=posta password=posta dbname=posta port=5432 sslmode=disable"
}

// TestSubscriberCSVRowFidelityFromDatabase runs the whole chain against real
// storage: a subscriber whose name and custom fields carry commas, double
// quotes and newlines is loaded through the real driver, mapped by the real
// row mapping, written by the real csv.Writer and parsed by the real
// csv.Reader — the byte-for-byte round-trip an import side depends on.
func TestSubscriberCSVRowFidelityFromDatabase(t *testing.T) {
	tx := csvExportDB(t)
	ws := uint(8610)
	nastyName := `Doe, Jane "JD"` + "\nLine2"
	owner := &models.User{Name: "csv-export", Email: "csv-export-owner@test.local", PasswordHash: "x"}
	if err := tx.Create(owner).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	sub := &models.Subscriber{
		UserID: owner.ID, WorkspaceID: &ws, Email: "nasty@example.test",
		Name:         nastyName,
		Status:       models.SubscriberStatusSubscribed,
		CustomFields: models.CustomFields{"note": `say "hi", ok`, "plan": "pro"},
		Timezone:     "Europe/Berlin", Language: "en",
	}
	if err := tx.Create(sub).Error; err != nil {
		t.Fatalf("seed subscriber: %v", err)
	}

	items, _, err := repositories.NewSubscriberRepository(tx).
		FindByScope(repositories.ResourceScope{UserID: owner.ID, WorkspaceID: &ws}, "", "", 100, 0)
	if err != nil {
		t.Fatalf("FindByScope: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("scope read = %d rows, want 1", len(items))
	}

	var buf bytes.Buffer
	csvw := csv.NewWriter(&buf)
	if err := csvw.Write(subscriberCSVHeader); err != nil {
		t.Fatalf("write header: %v", err)
	}
	if err := csvw.Write(subscriberCSVRow(items[0])); err != nil {
		t.Fatalf("write row: %v", err)
	}
	csvw.Flush()

	records, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v (body %q)", err, buf.String())
	}
	if len(records) != 2 {
		t.Fatalf("csv records = %d, want 2 (header + row)", len(records))
	}
	row := records[1]
	if row[1] != "nasty@example.test" {
		t.Errorf("email = %q", row[1])
	}
	if row[2] != nastyName {
		t.Errorf("name round-trip = %q, want %q", row[2], nastyName)
	}
	// The custom fields travel as stored JSON: re-marshaling sorts keys, so
	// both fields come back in one exact cell.
	if row[4] != `{"note":"say \"hi\", ok","plan":"pro"}` {
		t.Errorf("custom fields round-trip = %q", row[4])
	}
	if row[3] != "subscribed" {
		t.Errorf("status = %q, want subscribed", row[3])
	}
}
