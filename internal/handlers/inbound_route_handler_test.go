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
// along with this program.  If not, see <https://www.gnu.org/licenses/>.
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
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goposta/posta/internal/middlewares"
	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// RF-F040 tests: the per-domain routing-rules CRUD surface (ADR-002
// decision 1) over the repo's established fake database/sql driver
// arrangement: real handler + real workspace-binding middleware + fake
// tables, so the workspace scoping, the verified-domain gate, the engine
// grammar validation and the CRUD round trip run in every battery without a
// live database.

// ---------- the fake tables ----------

var irhColumns = map[string][]string{
	"domains": {"id", "user_id", "workspace_id", "domain", "ownership_verified", "created_at"},
	"inbound_routes": {"id", "user_id", "workspace_id", "domain_id", "pattern", "action",
		"target", "priority", "enabled", "created_at", "updated_at"},
}

// irhDefaults are the DB-side defaults gorm reads back via RETURNING for
// columns it omitted from the INSERT (zero-valued fields carrying a default
// tag) — the migration's column defaults, not magic.
var irhDefaults = map[string]driver.Value{
	"priority": int64(100),
	"enabled":  true,
}

type irhState struct {
	mu   sync.Mutex
	seq  int64
	rows map[string][]map[string]driver.Value
}

func newIRHState() *irhState {
	return &irhState{seq: 400, rows: map[string][]map[string]driver.Value{}}
}

func (s *irhState) seed(table string, vals map[string]any) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	row := map[string]driver.Value{"id": s.seq}
	for _, c := range irhColumns[table] {
		if v, ok := vals[c]; ok {
			row[c] = irhVal(v)
		}
	}
	s.rows[table] = append(s.rows[table], row)
	return s.seq
}

func irhVal(v any) driver.Value {
	switch t := v.(type) {
	case nil:
		return nil
	case uint:
		return int64(t)
	case int:
		return int64(t)
	case int64:
		return t
	case bool:
		return t
	case string:
		return t
	case time.Time:
		return t
	default:
		panic(fmt.Sprintf("irhVal: unsupported %T", v))
	}
}

func irhNormalize(q string) string {
	return strings.Join(strings.Fields(strings.ToLower(q)), " ")
}

func irhGorm(t *testing.T, state *irhState) *gorm.DB {
	t.Helper()
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: sql.OpenDB(irhConnector{state})}), &gorm.Config{
		DisableAutomaticPing:   true,
		SkipDefaultTransaction: true,
		Logger:                 gormlogger.Discard,
	})
	if err != nil {
		t.Fatalf("open inbound-route fake gorm: %v", err)
	}
	return gdb
}

type irhConnector struct{ state *irhState }

func (c irhConnector) Connect(context.Context) (driver.Conn, error) { return &irhConn{s: c.state}, nil }
func (c irhConnector) Driver() driver.Driver                        { return irhDrv{} }

type irhDrv struct{}

func (irhDrv) Open(string) (driver.Conn, error) { return nil, errors.New("use sql.OpenDB") }

type irhConn struct{ s *irhState }

func (c *irhConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("no prepare") }
func (c *irhConn) Close() error                        { return nil }
func (c *irhConn) Begin() (driver.Tx, error)           { return irhTx{}, nil }

type irhTx struct{}

func (irhTx) Commit() error   { return nil }
func (irhTx) Rollback() error { return nil }

type irhResult struct{ rows int64 }

func (r irhResult) LastInsertId() (int64, error) { return 0, nil }
func (r irhResult) RowsAffected() (int64, error) { return r.rows, nil }

func (c *irhConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	lower := irhNormalize(query)
	switch {
	case strings.Contains(lower, `update "inbound_routes"`):
		return c.execUpdate(lower, args)
	case strings.Contains(lower, `delete from "inbound_routes"`):
		return c.execDelete(lower, args)
	}
	// gorm routes some INSERTs through Exec when no RETURNING is requested.
	if strings.Contains(lower, "insert into") {
		rows, err := c.QueryContext(context.Background(), query, args)
		if err != nil {
			return nil, err
		}
		var n int64
		for {
			if err := rows.Next([]driver.Value{make([]driver.Value, len(rows.Columns()))}); err != nil {
				break
			}
			n++
		}
		_ = rows.Close()
		return irhResult{rows: n}, nil
	}
	return nil, fmt.Errorf("irhState: unsupported exec: %s", query)
}

func (c *irhConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	lower := irhNormalize(query)
	table := ""
	for _, t := range []string{"inbound_routes", "domains"} {
		if strings.Contains(lower, `from "`+t+`"`) {
			table = t
			break
		}
	}
	switch {
	case strings.Contains(lower, "insert into"):
		return c.insert(query, args)
	case table != "":
		return c.selectWhere(lower, args, table)
	}
	return nil, fmt.Errorf("irhState: cannot route query: %s", query)
}

// insert handles gorm's single-tuple INSERT ... RETURNING ...: stores the row
// and answers the RETURNING columns (the omitted zero-value-default fields
// read back the column defaults).
func (c *irhConn) insert(query string, args []driver.NamedValue) (driver.Rows, error) {
	lower := strings.ToLower(query)
	rest := strings.TrimSpace(lower[strings.Index(lower, "insert into")+len("insert into"):])
	table := strings.Trim(strings.TrimSpace(rest[:strings.Index(rest, "(")]), `"`)

	open := strings.Index(lower, "(")
	closeIdx := strings.Index(lower[open:], ")")
	parts := strings.Split(lower[open+1:open+closeIdx], ",")
	cols := make([]string, 0, len(parts))
	for _, p := range parts {
		cols = append(cols, strings.Trim(strings.TrimSpace(p), `"`))
	}

	vi := strings.Index(lower, "values (")
	valText := strings.TrimSpace(query[vi+len(" values "):])
	for _, kw := range []string{" on conflict", " returning"} {
		if i := strings.Index(strings.ToLower(valText), kw); i >= 0 {
			valText = valText[:i]
		}
	}
	valText = strings.TrimSpace(valText)
	valText = strings.TrimSuffix(strings.TrimPrefix(valText, "("), ")")

	var ret []string
	if i := strings.Index(lower, "returning"); i >= 0 {
		for _, p := range strings.Split(lower[i+len("returning"):], ",") {
			p = strings.Trim(strings.TrimSpace(p), `"`)
			if p != "" {
				ret = append(ret, p)
			}
		}
	}

	var vals []driver.Value
	for _, p := range strings.Split(valText, ",") {
		p = strings.TrimSpace(p)
		if !strings.HasPrefix(p, "$") {
			return nil, fmt.Errorf("irhState: non-bindvar value %q", p)
		}
		n, _ := strconv.Atoi(p[1:])
		vals = append(vals, irhArg(args, n))
	}
	if len(vals) != len(cols) {
		return nil, fmt.Errorf("irhState: %d columns but %d values", len(cols), len(vals))
	}

	s := c.s
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	row := map[string]driver.Value{"id": s.seq}
	for i, col := range cols {
		row[col] = vals[i]
	}
	s.rows[table] = append(s.rows[table], row)

	out := make([]driver.Value, len(ret))
	for i, col := range ret {
		if v, ok := row[col]; ok {
			out[i] = v
			continue
		}
		switch col {
		case "id":
			out[i] = s.seq
		default:
			out[i] = irhDefaults[col]
		}
	}
	return &irhRows{cols: ret, rows: [][]driver.Value{out}}, nil
}

func irhArg(args []driver.NamedValue, n int) driver.Value {
	for _, a := range args {
		if a.Ordinal == n {
			return irhVal(a.Value)
		}
	}
	panic(fmt.Sprintf("irhState: no arg with ordinal %d", n))
}

// selectWhere answers the SELECTs: a WHERE of `col = $n` / `col <> $n`
// conjunctions (values may be bindvars or gorm-inlined literals), an optional
// ORDER BY priority/id, and aggregate counts. LIMIT is ignored — every caller
// either uses First over a unique match or wants the full ordered scan.
func (c *irhConn) selectWhere(lower string, args []driver.NamedValue, table string) (driver.Rows, error) {
	where := ""
	if i := strings.Index(lower, " where "); i >= 0 {
		where = lower[i+len(" where "):]
	}
	for _, cut := range []string{" order by ", " limit ", " returning "} {
		if i := strings.Index(where, cut); i >= 0 {
			where = where[:i]
		}
	}

	s := c.s
	// gorm parenthesizes a Where whose string itself contains " AND " —
	// `(domain_id = $2 and pattern = $3)`. The fake only evaluates flat AND
	// conjunctions, so strip the grouping parens before term splitting.
	where = strings.ReplaceAll(strings.ReplaceAll(where, "(", " "), ")", " ")
	s.mu.Lock()
	matched := make([]map[string]driver.Value, 0, len(s.rows[table]))
	for _, row := range s.rows[table] {
		ok := true
		if strings.TrimSpace(where) != "" {
			for _, term := range strings.Split(where, " and ") {
				if !irhMatchTerm(row, strings.TrimSpace(term), args) {
					ok = false
					break
				}
			}
		}
		if ok {
			matched = append(matched, row)
		}
	}
	if i := strings.Index(lower, " order by "); i >= 0 {
		rest := lower[i+len(" order by "):]
		if j := strings.Index(rest, " limit "); j >= 0 {
			rest = rest[:j]
		}
		if strings.Contains(rest, "priority") {
			sort.SliceStable(matched, func(a, b int) bool {
				pa, _ := matched[a]["priority"].(int64)
				pb, _ := matched[b]["priority"].(int64)
				if pa != pb {
					return pa < pb
				}
				ia, _ := matched[a]["id"].(int64)
				ib, _ := matched[b]["id"].(int64)
				return ia < ib
			})
		}
	}
	s.mu.Unlock()

	if strings.Contains(lower, "count(*)") {
		return &irhRows{cols: []string{"count"}, rows: [][]driver.Value{{int64(len(matched))}}}, nil
	}

	cols := append([]string(nil), irhColumns[table]...)
	rows := make([][]driver.Value, 0, len(matched))
	for _, row := range matched {
		vals := make([]driver.Value, len(cols))
		for i, col := range cols {
			vals[i] = row[col]
		}
		rows = append(rows, vals)
	}
	return &irhRows{cols: cols, rows: rows}, nil
}

// irhMatchTerm evaluates one WHERE term: `col = <val>` / `col <> <val>` with
// table-qualified or plain columns, the value a bindvar or an inline literal
// (gorm inlines primary-key conditions).
func irhMatchTerm(row map[string]driver.Value, term string, args []driver.NamedValue) bool {
	op := "="
	if i := strings.Index(term, "<>"); i >= 0 {
		op = "<>"
		term = term[:i] + "=" + term[i+2:]
	} else if i := strings.Index(term, "!="); i >= 0 {
		op = "<>"
		term = term[:i] + "=" + term[i+2:]
	}
	i := strings.Index(term, "=")
	if i < 0 {
		return false
	}
	col := strings.TrimSpace(term[:i])
	col = strings.ReplaceAll(col, `"`, "")
	if j := strings.LastIndex(col, "."); j >= 0 {
		col = col[j+1:]
	}
	valTok := strings.TrimSpace(term[i+1:])

	var val driver.Value
	if strings.HasPrefix(valTok, "$") {
		n, _ := strconv.Atoi(valTok[1:])
		val = irhArg(args, n)
	} else if strings.HasPrefix(valTok, "'") {
		val = strings.Trim(valTok, "'")
	} else if iv, err := strconv.ParseInt(valTok, 10, 64); err == nil {
		val = iv
	} else {
		return false
	}

	cell, okc := row[col]
	if !okc {
		return false
	}
	if op == "<>" {
		return !irhEqual(cell, val)
	}
	return irhEqual(cell, val)
}

func irhEqual(a, b driver.Value) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	ta, aok := a.(time.Time)
	tb, bok := b.(time.Time)
	if aok || bok {
		return aok && bok && ta.Equal(tb)
	}
	return a == b
}

func (c *irhConn) execUpdate(lower string, args []driver.NamedValue) (driver.Result, error) {
	setStart := strings.Index(lower, " set ") + len(" set ")
	whereStart := strings.Index(lower, " where ")
	if whereStart < 0 {
		return nil, errors.New("irhState: update without where")
	}
	var setters []struct {
		col string
		val driver.Value
	}
	for _, pair := range strings.Split(lower[setStart:whereStart], ",") {
		pieces := strings.SplitN(pair, "=", 2)
		col := strings.ReplaceAll(strings.TrimSpace(pieces[0]), `"`, "")
		rhs := strings.TrimSpace(pieces[1])
		if !strings.HasPrefix(rhs, "$") {
			return nil, fmt.Errorf("irhState: bad SET pair %q", pair)
		}
		n, _ := strconv.Atoi(rhs[1:])
		setters = append(setters, struct {
			col string
			val driver.Value
		}{col, irhArg(args, n)})
	}

	matched := 0
	s := c.s
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, row := range s.rows["inbound_routes"] {
		ok := true
		for _, term := range strings.Split(strings.TrimSpace(lower[whereStart+len(" where "):]), " and ") {
			if !irhMatchTerm(row, strings.TrimSpace(term), args) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		matched++
		for _, st := range setters {
			row[st.col] = st.val
		}
	}
	return irhResult{rows: int64(matched)}, nil
}

func (c *irhConn) execDelete(lower string, args []driver.NamedValue) (driver.Result, error) {
	whereStart := strings.Index(lower, " where ")
	if whereStart < 0 {
		return nil, errors.New("irhState: delete without where")
	}
	matched := 0
	s := c.s
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.rows["inbound_routes"][:0]
	for _, row := range s.rows["inbound_routes"] {
		ok := true
		for _, term := range strings.Split(strings.TrimSpace(lower[whereStart+len(" where "):]), " and ") {
			if !irhMatchTerm(row, strings.TrimSpace(term), args) {
				ok = false
				break
			}
		}
		if ok {
			matched++
			continue
		}
		kept = append(kept, row)
	}
	s.rows["inbound_routes"] = kept
	return irhResult{rows: int64(matched)}, nil
}

type irhRows struct {
	cols []string
	rows [][]driver.Value
	i    int
}

func (r *irhRows) Columns() []string { return r.cols }
func (r *irhRows) Close() error      { return nil }
func (r *irhRows) Next(dest []driver.Value) error {
	if r.i >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.i])
	r.i++
	return nil
}

// ---------- fixtures + server ----------

// irhBindWorkspace plays the production middleware pair's context binding:
// the workspace named by X-Test-Workspace and the role named by
// X-Test-Workspace-Role (admin unless stated — the separate role header lets
// the tests exercise the edit gate).
func irhBindWorkspace(c *okapi.Context) error {
	if ws := c.Request().Header.Get("X-Test-Workspace"); ws != "" {
		id, _ := strconv.Atoi(ws)
		c.Set(middlewares.CtxWorkspaceID, id)
		role := c.Request().Header.Get("X-Test-Workspace-Role")
		if role == "" {
			role = string(models.WorkspaceRoleAdmin)
		}
		c.Set(middlewares.CtxWorkspaceRole, role)
	}
	c.Set(middlewares.CtxUserID, 7)
	return c.Next()
}

type irhHarness struct {
	o     *okapi.TestServer
	state *irhState
	db    *gorm.DB
}

func newIRHHarness(t *testing.T) *irhHarness {
	t.Helper()
	state := newIRHState()
	db := irhGorm(t, state)
	h := NewInboundRouteHandler(repositories.NewInboundRouteRepository(db), repositories.NewDomainRepository(db))
	o := okapi.NewTestServer(t)
	g := o.Group("/api/v1/workspaces/current", irhBindWorkspace)
	g.Get("/inbound-routes", okapi.H(h.List))
	g.Post("/inbound-routes", okapi.H(h.Create))
	g.Put("/inbound-routes/{id:int}", okapi.H(h.Update))
	g.Delete("/inbound-routes/{id:int}", okapi.H(h.Delete))
	return &irhHarness{o: o, state: state, db: db}
}

func (h *irhHarness) seedDomain(id uint, workspaceID *uint, name string, verified bool) {
	vals := map[string]any{
		"id": id, "user_id": uint(7), "domain": name, "ownership_verified": verified,
		"created_at": time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC),
	}
	if workspaceID != nil {
		vals["workspace_id"] = *workspaceID
	}
	h.state.seed("domains", vals)
}

// do runs one request as workspace 5 (or the named workspace) with the given
// role and body; role "" means admin.
func (h *irhHarness) do(t *testing.T, method, path, role, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	req.Header.Set("X-Test-Workspace", "5")
	if role != "" {
		req.Header.Set("X-Test-Workspace-Role", role)
	}
	rec := httptest.NewRecorder()
	h.o.ServeHTTP(rec, req)
	return rec
}

// irhDecodeEnvelope decodes {success, data} / pageable envelopes.
func irhDecodeEnvelope(t *testing.T, rec *httptest.ResponseRecorder) (bool, json.RawMessage) {
	t.Helper()
	var env struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode envelope: %v — body: %s", err, rec.Body.String())
	}
	return env.Success, env.Data
}

func irhErrorInfo(t *testing.T, rec *httptest.ResponseRecorder) (string, string) {
	t.Helper()
	var env struct {
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error envelope: %v — body: %s", err, rec.Body.String())
	}
	if env.Error == nil {
		return "", ""
	}
	return env.Error.Code, env.Error.Message
}

// ---------- tests ----------

// TestInboundRouteHandler_CRUDRoundTrip — the full CRUD: create persists a
// normalized row scoped to the caller's workspace and verified domain, the
// list serves both the whole workspace (priority order) and a single domain's
// slice, the PUT replaces the configuration, and the delete removes it with
// foreign and repeat reads as 404.
func TestInboundRouteHandler_CRUDRoundTrip(t *testing.T) {
	h := newIRHHarness(t)
	ws5 := uint(5)
	h.seedDomain(901, &ws5, "routed.test", true)
	h.seedDomain(902, &ws5, "other.test", true)

	// Create an exact-address (alias) rule.
	rec := h.do(t, http.MethodPost, "/api/v1/workspaces/current/inbound-routes", "",
		`{"domain_id": 901, "pattern": "Team@Routed.test", "action": "forward", "target": " dest@elsewhere.test ", "priority": 10}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	success, data := irhDecodeEnvelope(t, rec)
	if !success {
		t.Fatalf("create answered success=false: %s", rec.Body.String())
	}
	var created struct {
		ID          uint   `json:"id"`
		UserID      uint   `json:"user_id"`
		WorkspaceID *uint  `json:"workspace_id"`
		DomainID    uint   `json:"domain_id"`
		Pattern     string `json:"pattern"`
		Action      string `json:"action"`
		Target      string `json:"target"`
		Priority    int    `json:"priority"`
		Enabled     bool   `json:"enabled"`
	}
	if err := json.Unmarshal(data, &created); err != nil {
		t.Fatalf("decode created: %v", err)
	}
	if created.Pattern != "team@routed.test" || created.Action != "forward" {
		t.Fatalf("created = %+v, want the normalized team@routed.test forward rule", created)
	}
	if created.Target != "dest@elsewhere.test" {
		t.Fatalf("created target = %q, want the trimmed destination", created.Target)
	}
	if created.WorkspaceID == nil || *created.WorkspaceID != 5 || created.DomainID != 901 {
		t.Fatalf("created scope = %+v, want workspace 5 / domain 901", created)
	}
	if created.UserID != 7 || !created.Enabled {
		t.Fatalf("created ownership/enabled = %+v", created)
	}

	// List narrowed to the domain and to the workspace as a whole.
	rec = h.do(t, http.MethodGet, "/api/v1/workspaces/current/inbound-routes?domain_id=901", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("domain list = %d: %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Data     []struct{ ID uint } `json:"data"`
		Pageable struct {
			TotalElements int64 `json:"total_elements"`
		} `json:"pageable"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list.Data) != 1 || list.Data[0].ID != created.ID || list.Pageable.TotalElements != 1 {
		t.Fatalf("domain list = %+v, want exactly the created rule", list)
	}

	// A second rule on another domain is invisible through the first's
	// domain filter but present in the workspace-wide list.
	rec = h.do(t, http.MethodPost, "/api/v1/workspaces/current/inbound-routes", "",
		`{"domain_id": 902, "pattern": "@other.test", "action": "deliver", "priority": 100}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("catch-all create = %d: %s", rec.Code, rec.Body.String())
	}
	rec = h.do(t, http.MethodGet, "/api/v1/workspaces/current/inbound-routes?domain_id=901", "", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode filtered list: %v", err)
	}
	if len(list.Data) != 1 {
		t.Fatalf("domain filter leaked: %+v", list)
	}
	rec = h.do(t, http.MethodGet, "/api/v1/workspaces/current/inbound-routes", "", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode workspace list: %v", err)
	}
	if len(list.Data) != 2 || list.Pageable.TotalElements != 2 {
		t.Fatalf("workspace list = %+v, want both rules", list)
	}

	// Update replaces the configuration.
	rec = h.do(t, http.MethodPut, fmt.Sprintf("/api/v1/workspaces/current/inbound-routes/%d", created.ID), "",
		`{"domain_id": 901, "pattern": "team@routed.test", "action": "quarantine", "priority": 3, "enabled": false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("update = %d: %s", rec.Code, rec.Body.String())
	}
	var updated struct {
		Action   string `json:"action"`
		Target   string `json:"target"`
		Priority int    `json:"priority"`
		Enabled  bool   `json:"enabled"`
	}
	_, data = irhDecodeEnvelope(t, rec)
	if err := json.Unmarshal(data, &updated); err != nil {
		t.Fatalf("decode updated: %v", err)
	}
	if updated.Action != "quarantine" || updated.Target != "" || updated.Priority != 3 || updated.Enabled {
		t.Fatalf("updated = %+v, want the quarantine replacement", updated)
	}

	// Delete: once OK, then 404 (missing reads as missing).
	rec = h.do(t, http.MethodDelete, fmt.Sprintf("/api/v1/workspaces/current/inbound-routes/%d", created.ID), "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("delete = %d: %s", rec.Code, rec.Body.String())
	}
	rec = h.do(t, http.MethodDelete, fmt.Sprintf("/api/v1/workspaces/current/inbound-routes/%d", created.ID), "", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("second delete = %d, want 404", rec.Code)
	}
}

// TestInboundRouteHandler_ValidationAndIsolation — the gates: a foreign or
// missing domain reads as 404 (never confirming existence across scopes), an
// unverified domain is 422 (rules of an unverified domain never evaluate),
// the engine grammar rejections are 422 with the dashboard's error codes, the
// duplicate pattern is refused, a foreign rule ID reads as 404, and
// view-only members cannot write.
func TestInboundRouteHandler_ValidationAndIsolation(t *testing.T) {
	h := newIRHHarness(t)
	ws5 := uint(5)
	ws6 := uint(6)
	h.seedDomain(901, &ws5, "routed.test", true)
	h.seedDomain(902, &ws5, "unverified.test", false)
	h.seedDomain(903, &ws6, "foreign.test", true)

	// Foreign domain: 404 like a missing one.
	rec := h.do(t, http.MethodPost, "/api/v1/workspaces/current/inbound-routes", "",
		`{"domain_id": 903, "pattern": "x@foreign.test", "action": "deliver"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("foreign domain create = %d, want 404: %s", rec.Code, rec.Body.String())
	}
	// Missing domain: same.
	rec = h.do(t, http.MethodPost, "/api/v1/workspaces/current/inbound-routes", "",
		`{"domain_id": 999, "pattern": "x@routed.test", "action": "deliver"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing domain create = %d, want 404", rec.Code)
	}
	// Unverified domain: 422 — the engine would never evaluate the rule.
	rec = h.do(t, http.MethodPost, "/api/v1/workspaces/current/inbound-routes", "",
		`{"domain_id": 902, "pattern": "x@unverified.test", "action": "deliver"}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unverified domain create = %d, want 422: %s", rec.Code, rec.Body.String())
	}
	if code, _ := irhErrorInfo(t, rec); code != "domain_not_verified" {
		t.Fatalf("unverified domain code = %q, want domain_not_verified", code)
	}

	// The engine grammar: unknown action, patternless exact form, a
	// mismatched catch-all spec, and a forward without an address.
	for _, tc := range []struct {
		name string
		body string
		code string
	}{
		{"unknown action", `{"domain_id": 901, "pattern": "a@routed.test", "action": "burn"}`, "invalid_action"},
		{"pattern without domain", `{"domain_id": 901, "pattern": "bare", "action": "deliver"}`, "invalid_pattern"},
		{"mismatched catch-all", `{"domain_id": 901, "pattern": "@elsewhere.test", "action": "deliver"}`, "invalid_pattern"},
		{"forward without target", `{"domain_id": 901, "pattern": "a@routed.test", "action": "forward"}`, "invalid_forward_target"},
	} {
		rec := h.do(t, http.MethodPost, "/api/v1/workspaces/current/inbound-routes", "", tc.body)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: = %d, want 422: %s", tc.name, rec.Code, rec.Body.String())
		}
		if code, _ := irhErrorInfo(t, rec); code != tc.code {
			t.Fatalf("%s: code = %q, want %q", tc.name, code, tc.code)
		}
	}

	// The catch-all spec for the domain itself is accepted.
	rec = h.do(t, http.MethodPost, "/api/v1/workspaces/current/inbound-routes", "",
		`{"domain_id": 901, "pattern": "@routed.test", "action": "deliver", "priority": 100}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("catch-all create = %d: %s", rec.Code, rec.Body.String())
	}
	_, data := irhDecodeEnvelope(t, rec)
	var catchAll struct {
		ID      uint   `json:"id"`
		Pattern string `json:"pattern"`
	}
	if err := json.Unmarshal(data, &catchAll); err != nil {
		t.Fatalf("decode catch-all: %v", err)
	}

	// Duplicate pattern refusal: the first-match-wins table never stores a
	// second rule with an already-claimed pattern.
	rec = h.do(t, http.MethodPost, "/api/v1/workspaces/current/inbound-routes", "",
		`{"domain_id": 901, "pattern": "@routed.test", "action": "deliver"}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("duplicate create = %d, want 422: %s", rec.Code, rec.Body.String())
	}
	if code, msg := irhErrorInfo(t, rec); code != "invalid_pattern" || msg != "pattern conflicts with an existing rule" {
		t.Fatalf("duplicate error = %q / %q", code, msg)
	}

	// The same pattern on ANOTHER domain of the workspace is fine (rules are
	// per-domain), and updating a rule keeps its own pattern out of the
	// duplicate check.
	rec = h.do(t, http.MethodPut, fmt.Sprintf("/api/v1/workspaces/current/inbound-routes/%d", catchAll.ID), "",
		`{"domain_id": 901, "pattern": "@routed.test", "action": "quarantine", "priority": 100, "enabled": true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("self-pattern update = %d: %s", rec.Code, rec.Body.String())
	}

	// Foreign rule ID: 404 on both update and delete.
	rec = h.do(t, http.MethodPut, "/api/v1/workspaces/current/inbound-routes/777", "",
		`{"domain_id": 901, "pattern": "x@routed.test", "action": "deliver"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing update = %d, want 404", rec.Code)
	}
	rec = h.do(t, http.MethodDelete, "/api/v1/workspaces/current/inbound-routes/777", "", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing delete = %d, want 404", rec.Code)
	}

	// View-only members: reads stay available, writes are refused.
	rec = h.do(t, http.MethodGet, "/api/v1/workspaces/current/inbound-routes", "viewer", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer list = %d, want 200", rec.Code)
	}
	rec = h.do(t, http.MethodPost, "/api/v1/workspaces/current/inbound-routes", "viewer",
		`{"domain_id": 901, "pattern": "v@routed.test", "action": "deliver"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer create = %d, want 403", rec.Code)
	}
	rec = h.do(t, http.MethodPut, fmt.Sprintf("/api/v1/workspaces/current/inbound-routes/%d", catchAll.ID), "viewer",
		`{"domain_id": 901, "pattern": "@routed.test", "action": "deliver"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer update = %d, want 403", rec.Code)
	}
	rec = h.do(t, http.MethodDelete, fmt.Sprintf("/api/v1/workspaces/current/inbound-routes/%d", catchAll.ID), "viewer", "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer delete = %d, want 403", rec.Code)
	}
}
