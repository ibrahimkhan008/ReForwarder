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
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goposta/posta/internal/dto"
	"github.com/goposta/posta/internal/services/audit"
	"github.com/goposta/posta/internal/services/eventbus"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// GAP-31 handler tests: the bulk endpoint's HTTP mapping — selector
// validation, the per-item outcome summary, permission and the audit event —
// exercised over the real SubscriberBulkHandler and the real repositories
// backed by the minimal fake driver below (the email-cancel handler tests'
// arrangement). The SQL the repositories build is pinned separately in the
// repositories package (dry-run capture + TEST_DATABASE_DSN suite); here the
// driver needs to answer only the statement shapes those repositories emit.

// ---------- fake driver state ----------

var sbColumns = map[string][]string{
	"subscribers": {
		"id", "user_id", "workspace_id", "email", "name", "status",
		"custom_fields", "timezone", "language", "subscribed_at",
		"unsubscribed_at", "created_at", "updated_at",
	},
	"subscriber_lists": {
		"id", "user_id", "workspace_id", "name", "description", "type",
		"filter_rules", "double_opt_in", "created_at", "updated_at",
	},
	"subscriber_list_members": {
		"id", "list_id", "subscriber_id", "status", "confirmed_at", "created_at",
	},
	"segments": {
		"id", "user_id", "workspace_id", "name", "description", "condition",
		"created_at", "updated_at",
	},
	"events": {
		"id", "category", "type", "workspace_id", "actor_id", "actor_name",
		"client_ip", "message", "metadata", "outcome", "target_type",
		"target_id", "created_at",
	},
}

type sbTable struct {
	columns []string
	rows    [][]driver.Value
}

type sbState struct {
	mu     sync.Mutex
	tables map[string]*sbTable
	seq    int64
}

func newSbState() *sbState {
	tables := make(map[string]*sbTable, len(sbColumns))
	for name, cols := range sbColumns {
		tables[name] = &sbTable{columns: cols}
	}
	return &sbState{tables: tables, seq: 500}
}

func (s *sbState) colIndex(table, col string) int {
	for i, c := range sbColumns[table] {
		if c == col {
			return i
		}
	}
	return -1
}

// sbSeed inserts one row; unspecified columns are nil. Times and JSON-typed
// columns stay nil/"{}" unless seeded explicitly.
func sbSeed(t *testing.T, s *sbState, table string, vals map[string]any) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	spec := sbColumns[table]
	row := make([]driver.Value, len(spec))
	for i := range spec {
		row[i] = nil
	}
	for col, v := range vals {
		idx := s.colIndex(table, col)
		if idx < 0 {
			t.Fatalf("table %s has no column %s", table, col)
		}
		row[idx] = sbVal(v)
	}
	if row[s.colIndex(table, "id")] == nil {
		s.seq++
		row[s.colIndex(table, "id")] = s.seq
	}
	s.tables[table].rows = append(s.tables[table].rows, row)
}

func sbVal(v any) driver.Value {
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
	case *uint:
		if t == nil {
			return nil
		}
		return int64(*t)
	default:
		panic(fmt.Sprintf("sbVal: unsupported type %T", v))
	}
}

func sbWsID(v uint) *uint { return &v }

func (s *sbState) rowsOf(table string) []map[string]driver.Value {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]driver.Value, 0, len(s.tables[table].rows))
	for _, row := range s.tables[table].rows {
		m := map[string]driver.Value{}
		for i, c := range sbColumns[table] {
			m[c] = row[i]
		}
		out = append(out, m)
	}
	return out
}

func (s *sbState) eventTypes() []string {
	var out []string
	for _, m := range s.rowsOf("events") {
		if t, ok := m["type"].(string); ok {
			out = append(out, t)
		}
	}
	return out
}

func sbSeedSubscriber(t *testing.T, s *sbState, id uint, status string) {
	t.Helper()
	sbSeed(t, s, "subscribers", map[string]any{
		"id": id, "user_id": 7, "workspace_id": 42,
		"email": fmt.Sprintf("sub-%d@test.local", id), "status": status,
	})
}

// ---------- fake driver: statement routing ----------

func sbGorm(t *testing.T, state *sbState) *gorm.DB {
	t.Helper()
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: sql.OpenDB(sbConnector{state})}), &gorm.Config{
		DisableAutomaticPing:   true,
		SkipDefaultTransaction: true,
		Logger:                 gormlogger.Discard,
	})
	if err != nil {
		t.Fatalf("open subscriber bulk fake gorm: %v", err)
	}
	return gdb
}

type sbConnector struct{ state *sbState }

func (c sbConnector) Connect(context.Context) (driver.Conn, error) { return &sbConn{s: c.state}, nil }
func (c sbConnector) Driver() driver.Driver                        { return sbDrv{} }

type sbDrv struct{}

func (sbDrv) Open(string) (driver.Conn, error) { return nil, errors.New("use sql.OpenDB") }

type sbConn struct{ s *sbState }

func (c *sbConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("no prepare") }
func (c *sbConn) Close() error                        { return nil }
func (c *sbConn) Begin() (driver.Tx, error)           { return sbTx{}, nil }

type sbTx struct{}

func (sbTx) Commit() error   { return nil }
func (sbTx) Rollback() error { return nil }

type sbRows struct {
	cols []string
	rows [][]driver.Value
	i    int
}

func (r *sbRows) Columns() []string { return r.cols }
func (r *sbRows) Close() error      { return nil }
func (r *sbRows) Next(dest []driver.Value) error {
	if r.i >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.i])
	r.i++
	return nil
}

type sbResult struct{ rows int64 }

func (r sbResult) LastInsertId() (int64, error) { return 0, nil }
func (r sbResult) RowsAffected() (int64, error) { return r.rows, nil }

// sbTableOf routes a compacted statement to its table.
func sbTableOf(lower string) string {
	for _, name := range []string{"subscriber_list_members", "subscriber_lists", "subscribers", "segments", "events"} {
		for _, pat := range []string{`from "` + name + `"`, `update "` + name + `"`, `into "` + name + `"`, `join ` + name} {
			if strings.Contains(lower, pat) {
				return name
			}
		}
	}
	return ""
}

func (c *sbConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	lower := strings.Join(strings.Fields(strings.ToLower(query)), " ")
	table := sbTableOf(lower)
	if table == "" {
		return nil, fmt.Errorf("sbState: cannot route query: %s", query)
	}
	if strings.Contains(lower, "insert into") {
		return c.handleInsert(lower, query, table, args)
	}
	sel := sbParsed{table: table}
	if err := sel.parseWhere(lower); err != nil {
		return nil, err
	}
	matched := c.s.match(table, sel, args)
	if strings.Contains(lower, "count(*)") {
		return &sbRows{cols: []string{"count"}, rows: [][]driver.Value{{int64(len(matched))}}}, nil
	}
	rows := make([][]driver.Value, len(matched))
	for i, r := range matched {
		rows[i] = append([]driver.Value(nil), r...)
	}
	return &sbRows{cols: sbColumns[table], rows: rows}, nil
}

func (c *sbConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	lower := strings.Join(strings.Fields(strings.ToLower(query)), " ")
	table := sbTableOf(lower)
	if table == "" {
		return nil, fmt.Errorf("sbState: cannot route exec: %s", query)
	}
	sel := sbParsed{table: table}
	if strings.Contains(lower, "update") {
		if err := sel.parseSet(lower); err != nil {
			return nil, err
		}
	}
	if err := sel.parseWhere(lower); err != nil {
		return nil, err
	}
	affected := c.s.mutate(table, sel, args)
	return sbResult{rows: int64(affected)}, nil
}

// handleInsert answers an INSERT ... [ON CONFLICT DO NOTHING] RETURNING "id":
// one result row per VALUES tuple, the ids the generated rows received.
func (c *sbConn) handleInsert(lower, query, table string, args []driver.NamedValue) (driver.Rows, error) {
	vi := strings.Index(lower, " values (")
	if vi < 0 {
		return nil, fmt.Errorf("sbState: insert without VALUES: %s", query)
	}
	open := strings.LastIndex(query[:vi], "(")
	close := strings.LastIndex(query[:vi], ")")
	if open < 0 || close < open {
		return nil, fmt.Errorf("sbState: insert without a column list")
	}
	var cols []string
	for _, p := range strings.Split(query[open+1:close], ",") {
		cols = append(cols, strings.Trim(strings.TrimSpace(p), `"`))
	}

	valuesText := query[vi+len(" values "):]
	lowerValues := lower[vi+len(" values "):]
	returning := ""
	if i := strings.Index(lowerValues, " returning "); i >= 0 {
		returning = strings.TrimSpace(query[vi+len(" values ")+i+len(" returning "):])
		valuesText = valuesText[:i]
	}
	if i := strings.Index(strings.ToLower(valuesText), ") on conflict"); i >= 0 {
		valuesText = valuesText[:i+1]
	}
	valuesText = strings.TrimSuffix(strings.TrimSpace(valuesText), ";")

	var returningCols []string
	for _, p := range strings.Split(returning, ",") {
		if p = strings.TrimSpace(p); p != "" {
			returningCols = append(returningCols, strings.Trim(p, `"`))
		}
	}

	s := c.s
	s.mu.Lock()
	defer s.mu.Unlock()
	var outRows [][]driver.Value
	// gorm emits multi-tuple VALUES as `),(` with no space — normalize so the
	// tuple split below sees the spaced form for both shapes.
	valuesText = strings.ReplaceAll(valuesText, "),(", "), (")
	for _, tuple := range strings.Split(valuesText, "), (") {
		tuple = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(tuple), "("), ")")
		parts := strings.Split(tuple, ",")
		if len(parts) != len(cols) {
			return nil, fmt.Errorf("sbState: %d columns but %d values", len(cols), len(parts))
		}
		row := make([]driver.Value, len(sbColumns[table]))
		for i, p := range parts {
			n, err := strconv.Atoi(strings.TrimSpace(p)[1:])
			if err != nil {
				return nil, fmt.Errorf("sbState: bad bindvar %q: %v", p, err)
			}
			col := cols[i]
			idx := s.colIndex(table, col)
			if idx < 0 {
				return nil, fmt.Errorf("sbState: %s has no column %q", table, col)
			}
			row[idx] = sbArg(args, n)
		}
		s.seq++
		row[s.colIndex(table, "id")] = s.seq
		s.tables[table].rows = append(s.tables[table].rows, row)

		out := make([]driver.Value, len(returningCols))
		for i, cn := range returningCols {
			out[i] = row[s.colIndex(table, cn)]
		}
		if len(returningCols) > 0 {
			outRows = append(outRows, out)
		}
	}
	return &sbRows{cols: returningCols, rows: outRows}, nil
}

// ---------- fake driver: WHERE/SET parsing ----------

// sbCond is one parsed predicate: col <op> bindvars.
type sbCond struct {
	col  string
	op   string // "=", "<>", "in", "in-sub"
	args []int  // bindvar ordinals
	// sub carries the correlated IN (SELECT ...) selector when op is
	// "in-sub": the subselect is evaluated against its own table each time
	// the cond is applied, and the outer row must match one projected value.
	sub *sbSubSelect
}

// sbSubSelect is the parsed form of `SELECT "col" FROM "table" WHERE ...`.
type sbSubSelect struct {
	table string
	col   string
	sel   sbParsed
}

// sbParsed is one routed statement: table, SET assignments, WHERE conds.
type sbParsed struct {
	table string
	set   map[string]int // column -> bindvar ordinal (UPDATE)
	conds []sbCond
}

// parseWhere parses the WHERE clause (equality, <>, IN) of a compacted
// statement — the shapes the bulk repositories emit.
func (p *sbParsed) parseWhere(lower string) error {
	i := strings.Index(lower, " where ")
	if i < 0 {
		return nil
	}
	where := lower[i+len(" where "):]
	for _, cut := range []string{" order by ", " limit ", " returning ", " on conflict "} {
		if i := strings.Index(where, cut); i >= 0 {
			where = where[:i]
		}
	}
	// A correlated `IN (SELECT ...)` — the bulk membership delete's scoping
	// form. Parse the subselect against its own table; the evaluator resolves
	// it per statement, so the cond then behaves as a plain IN.
	if i := strings.Index(where, " in (select"); i >= 0 {
		head := sbColName(where[:i])
		rest := where[i+len(" in "):]
		depth := 0
		end := -1
		for j := 0; j < len(rest); j++ {
			switch rest[j] {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					end = j
				}
			}
			if end >= 0 {
				break
			}
		}
		if end < 0 {
			return fmt.Errorf("sbState: unterminated IN (SELECT: %s", where)
		}
		inner := strings.TrimSpace(rest[1:end])
		sub := &sbSubSelect{}
		si := strings.Index(inner, " from ")
		if si < 0 {
			return fmt.Errorf("sbState: subselect without FROM: %s", inner)
		}
		// Projected column: the identifier(s) between SELECT and FROM.
		sub.col = sbColName(strings.Trim(strings.TrimSpace(inner[len("select "):si]), "()"))
		fromRest := strings.TrimPrefix(strings.TrimSpace(inner[si+len(" from "):]), `"`)
		sub.table = strings.Trim(strings.Fields(fromRest)[0], `"`)
		sub.sel.table = sub.table
		if wi := strings.Index(inner, " where "); wi >= 0 {
			if err := sub.sel.parseWhere(" where " + inner[wi+len(" where "):]); err != nil {
				return err
			}
		}
		p.conds = append(p.conds, sbCond{col: head, op: "in-sub", sub: sub})
		after := strings.TrimSpace(rest[end+1:])
		after = strings.TrimPrefix(after, "and ")
		where = after
	}
	for _, cond := range strings.Split(where, " and ") {
		cond = strings.TrimSpace(cond)
		if cond == "" {
			continue
		}
		if i := strings.Index(cond, " in "); i >= 0 {
			// IN binds a list: `id in ($2, $3)` — parens are optional
			// decoration once the evaluator wraps groups.
			head := strings.TrimSpace(cond[:i])
			tail := cond[i+len(" in "):]
			tail = strings.NewReplacer("(", " ", ")", " ").Replace(tail)
			var ordinals []int
			for _, tok := range strings.Split(tail, ",") {
				tok = strings.TrimSpace(tok)
				if tok == "" {
					continue
				}
				n, err := strconv.Atoi(strings.TrimPrefix(tok, "$"))
				if err != nil {
					return fmt.Errorf("sbState: bad IN bindvar %q", tok)
				}
				ordinals = append(ordinals, n)
			}
			p.conds = append(p.conds, sbCond{col: sbColName(head), op: "in", args: ordinals})
			continue
		}
		// Scalar predicates may arrive parenthesized by the segment
		// evaluator — `(status = $2)` — so strip the parens first.
		cond = strings.NewReplacer("(", " ", ")", " ").Replace(cond)
		cond = strings.TrimSpace(cond)
		switch {
		case strings.Contains(cond, " <> "):
			parts := strings.SplitN(cond, " <> ", 2)
			n, err := strconv.Atoi(strings.TrimSpace(parts[1])[1:])
			if err != nil {
				return fmt.Errorf("sbState: bad bindvar in %q", cond)
			}
			p.conds = append(p.conds, sbCond{col: sbColName(parts[0]), op: "<>", args: []int{n}})
		case strings.Contains(cond, " = "):
			parts := strings.SplitN(cond, " = ", 2)
			n, err := strconv.Atoi(strings.TrimSpace(parts[1])[1:])
			if err != nil {
				return fmt.Errorf("sbState: bad bindvar in %q", cond)
			}
			p.conds = append(p.conds, sbCond{col: sbColName(parts[0]), op: "=", args: []int{n}})
		default:
			return fmt.Errorf("sbState: unsupported condition %q", cond)
		}
	}
	return nil
}

// parseSet parses an UPDATE's SET clause: `"col"=$n, ...`.
func (p *sbParsed) parseSet(lower string) error {
	i := strings.Index(lower, " set ")
	if i < 0 {
		return nil
	}
	rest := lower[i+len(" set "):]
	if w := strings.Index(rest, " where "); w >= 0 {
		rest = rest[:w]
	}
	p.set = map[string]int{}
	for _, item := range strings.Split(rest, ",") {
		item = strings.TrimSpace(item)
		eq := strings.Index(item, "=")
		if eq < 0 {
			return fmt.Errorf("sbState: unsupported SET item %q", item)
		}
		n, err := strconv.Atoi(strings.TrimSpace(item[eq+1:])[1:])
		if err != nil {
			return fmt.Errorf("sbState: bad SET bindvar in %q", item)
		}
		p.set[sbColName(item[:eq])] = n
	}
	return nil
}

// sbColName strips a table qualifier and quoting: "subscribers"."id" → id.
func sbColName(expr string) string {
	expr = strings.TrimSpace(expr)
	if i := strings.LastIndex(expr, "."); i >= 0 {
		expr = expr[i+1:]
	}
	return strings.Trim(expr, `"`)
}

func sbArg(args []driver.NamedValue, n int) driver.Value {
	for _, a := range args {
		if a.Ordinal == n {
			return a.Value
		}
	}
	panic(fmt.Sprintf("sbState: no arg with ordinal %d", n))
}

func sbEqual(a, b driver.Value) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if ta, ok := a.(time.Time); ok {
		tb, ok2 := b.(time.Time)
		return ok2 && ta.Equal(tb)
	}
	if sa, ok := a.(string); ok {
		sb, ok2 := b.(string)
		return ok2 && sa == sb
	}
	return a == b
}

func (s *sbState) match(table string, sel sbParsed, args []driver.NamedValue) [][]driver.Value {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.matchLocked(table, sel, args)
}

// matchLocked is match without the state lock: match and mutate already hold
// it, and so does the in-sub cond's subselect evaluation.
func (s *sbState) matchLocked(table string, sel sbParsed, args []driver.NamedValue) [][]driver.Value {
	var out [][]driver.Value
	for _, row := range s.tables[table].rows {
		if sbRowMatches(row, table, sel, args, s) {
			out = append(out, row)
		}
	}
	return out
}

func (s *sbState) mutate(table string, sel sbParsed, args []driver.NamedValue) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := make([][]driver.Value, 0, len(s.tables[table].rows))
	affected := 0
	for _, row := range s.tables[table].rows {
		if sbRowMatches(row, table, sel, args, s) {
			affected++
			if sel.set == nil {
				continue // DELETE: the row is gone
			}
			// UPDATE: apply the SET assignments and keep the row.
			for col, ord := range sel.set {
				row[s.colIndex(table, col)] = sbArg(args, ord)
			}
		}
		kept = append(kept, row)
	}
	s.tables[table].rows = kept
	return affected
}

// sbRowMatches evaluates the parsed predicates against one row. Update args
// share the bindvar list with the WHERE clause, so mutations pass args too.
func sbRowMatches(row []driver.Value, table string, sel sbParsed, args []driver.NamedValue, s *sbState) bool {
	for _, cond := range sel.conds {
		idx := s.colIndex(table, cond.col)
		if idx < 0 {
			return false
		}
		switch cond.op {
		case "=":
			if !sbEqual(row[idx], sbArg(args, cond.args[0])) {
				return false
			}
		case "<>":
			if sbEqual(row[idx], sbArg(args, cond.args[0])) {
				return false
			}
		case "in":
			found := false
			for _, n := range cond.args {
				if sbEqual(row[idx], sbArg(args, n)) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		case "in-sub":
			// Evaluate the subselect against its own table (the state lock is
			// held by the caller) and require the outer value among the
			// projected values.
			ci := s.colIndex(cond.sub.table, cond.sub.col)
			if ci < 0 {
				return false
			}
			found := false
			for _, mrow := range s.matchLocked(cond.sub.table, cond.sub.sel, args) {
				if sbEqual(row[idx], mrow[ci]) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
	}
	return true
}

// ---------- harness ----------

func sbHarness(t *testing.T, state *sbState, role string) *okapi.TestServer {
	t.Helper()
	gdb := sbGorm(t, state)
	h := NewSubscriberBulkHandler(
		repositories.NewSubscriberRepository(gdb),
		repositories.NewSubscriberListRepository(gdb),
		repositories.NewSegmentRepository(gdb),
		audit.NewLogger(eventbus.New(repositories.NewEventRepository(gdb))),
	)
	o := okapi.NewTestServer(t)
	g := o.Group("/api/v1", func(c *okapi.Context) error {
		c.Set("user_id", 7)
		c.Set("workspace_id", 42)
		c.Set("workspace_role", role)
		return c.Next()
	})
	g.Post("/subscribers/bulk", okapi.H(h.Bulk))
	return o
}

func sbPost(t *testing.T, o *okapi.TestServer, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/subscribers/bulk", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, req)
	return rec
}

// sbDecode unwraps the standard envelope.
func sbDecode(t *testing.T, rec *httptest.ResponseRecorder) dto.Response[SubscriberBulkResult] {
	t.Helper()
	var envelope dto.Response[SubscriberBulkResult]
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v (body %s)", err, rec.Body.String())
	}
	return envelope
}

const sbSegmentCondition = `{"logic":"and","groups":[{"logic":"and","rules":[{"field":"status","operator":"equals","value":"subscribed"}]}]}`

// ---------- tests ----------

func TestSubscriberBulkDeleteHappyPath(t *testing.T) {
	state := newSbState()
	sbSeedSubscriber(t, state, 101, "subscribed")
	sbSeedSubscriber(t, state, 102, "unsubscribed")
	sbSeed(t, state, "subscribers", map[string]any{
		"id": 103, "user_id": 8, "workspace_id": 43, "email": "foreign@test.local", "status": "subscribed",
	})
	sbSeed(t, state, "subscriber_lists", map[string]any{
		"id": 5, "user_id": 7, "workspace_id": sbWsID(42), "name": "bulk", "type": "static",
	})
	sbSeed(t, state, "subscriber_list_members", map[string]any{
		"list_id": 5, "subscriber_id": 101, "status": "confirmed",
	})

	o := sbHarness(t, state, "editor")
	rec := sbPost(t, o, `{"action":"delete","ids":[101,102]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk delete = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	envelope := sbDecode(t, rec)
	res := envelope.Data
	if !envelope.Success {
		t.Fatalf("envelope not successful: %+v", envelope)
	}
	if res.Action != "delete" || res.Selector != "ids" {
		t.Errorf("action/selector = %q/%q, want delete/ids", res.Action, res.Selector)
	}
	if res.Requested != 2 || res.Affected != 2 || res.Skipped != 0 {
		t.Errorf("outcome = requested %d affected %d skipped %d, want 2/2/0", res.Requested, res.Affected, res.Skipped)
	}

	// Both in-scope rows and their memberships are gone; the foreign row stays.
	if rows := state.rowsOf("subscribers"); len(rows) != 1 || rows[0]["id"] != int64(103) {
		t.Errorf("remaining subscribers = %v, want only the foreign row 103", rows)
	}
	if rows := state.rowsOf("subscriber_list_members"); len(rows) != 0 {
		t.Errorf("remaining memberships = %v, want none (delete removes list joins)", rows)
	}

	// The action's audit event landed with the outcome summary.
	types := state.eventTypes()
	if len(types) != 1 || types[0] != "subscriber.bulk_deleted" {
		t.Fatalf("audit events = %v, want one subscriber.bulk_deleted", types)
	}
	for _, m := range state.rowsOf("events") {
		if m["type"] != "subscriber.bulk_deleted" {
			continue
		}
		meta, _ := m["metadata"].(string)
		if !strings.Contains(meta, `"affected":2`) || !strings.Contains(meta, `"requested":2`) {
			t.Errorf("audit metadata = %s, want the requested/affected summary", meta)
		}
	}
}

func TestSubscriberBulkStatusMixedOutcomes(t *testing.T) {
	state := newSbState()
	sbSeedSubscriber(t, state, 201, "subscribed")
	sbSeedSubscriber(t, state, 202, "unsubscribed")
	// 203 does not exist; 204 lives in another workspace.
	sbSeed(t, state, "subscribers", map[string]any{
		"id": 204, "user_id": 8, "workspace_id": 43, "email": "other-ws@test.local", "status": "subscribed",
	})

	o := sbHarness(t, state, "editor")
	rec := sbPost(t, o, `{"action":"status","status":"unsubscribed","ids":[201,202,203,204]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	res := sbDecode(t, rec).Data
	if res.Requested != 4 || res.Affected != 1 || res.Skipped != 3 {
		t.Fatalf("outcome = requested %d affected %d skipped %d, want 4/1/3", res.Requested, res.Affected, res.Skipped)
	}
	if res.SkipReasons["not_found"] != 2 || res.SkipReasons["already_in_status"] != 1 {
		t.Fatalf("skip reasons = %v, want not_found 2 (missing + foreign), already_in_status 1", res.SkipReasons)
	}

	rows := state.rowsOf("subscribers")
	byID := map[int64]map[string]driver.Value{}
	for _, r := range rows {
		byID[r["id"].(int64)] = r
	}
	if got := byID[201]["status"]; got != "unsubscribed" {
		t.Errorf("subscriber 201 status = %v, want unsubscribed", got)
	}
	if byID[201]["unsubscribed_at"] == nil {
		t.Errorf("subscriber 201 unsubscribed_at = nil, want stamped on transition")
	}
	if got := byID[202]["status"]; got != "unsubscribed" {
		t.Errorf("subscriber 202 status = %v, want untouched unsubscribed", got)
	}
	if got := byID[204]["status"]; got != "subscribed" {
		t.Errorf("subscriber 204 status = %v, want untouched (foreign workspace)", got)
	}
}

func TestSubscriberBulkListAddThenRemove(t *testing.T) {
	state := newSbState()
	sbSeedSubscriber(t, state, 301, "subscribed")
	sbSeedSubscriber(t, state, 302, "subscribed")
	sbSeed(t, state, "subscriber_lists", map[string]any{
		"id": 5, "user_id": 7, "workspace_id": sbWsID(42), "name": "launch", "type": "static",
	})
	sbSeed(t, state, "subscriber_list_members", map[string]any{
		"list_id": 5, "subscriber_id": 301, "status": "confirmed",
	})

	o := sbHarness(t, state, "editor")

	// Add: 301 is already a member and comes back as an already_member skip.
	rec := sbPost(t, o, `{"action":"list_add","list_id":5,"ids":[301,302]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk list_add = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	res := sbDecode(t, rec).Data
	if res.Requested != 2 || res.Affected != 1 || res.MembersAdded != 1 {
		t.Fatalf("add outcome = requested %d affected %d added %d, want 2/1/1", res.Requested, res.Affected, res.MembersAdded)
	}
	if res.SkipReasons["already_member"] != 1 {
		t.Fatalf("skip reasons = %v, want already_member 1", res.SkipReasons)
	}
	memberOf := func(subID int64) bool {
		for _, m := range state.rowsOf("subscriber_list_members") {
			if m["subscriber_id"] == subID && m["list_id"] == int64(5) {
				return true
			}
		}
		return false
	}
	if !memberOf(301) || !memberOf(302) {
		t.Fatalf("memberships after add: 301=%v 302=%v, want both members", memberOf(301), memberOf(302))
	}

	// Remove both: affected 2, nothing skipped.
	rec = sbPost(t, o, `{"action":"list_remove","list_id":5,"ids":[301,302]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk list_remove = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	res = sbDecode(t, rec).Data
	if res.Requested != 2 || res.Affected != 2 || res.MembersRemoved != 2 || res.Skipped != 0 {
		t.Fatalf("remove outcome = requested %d affected %d removed %d skipped %d, want 2/2/2/0",
			res.Requested, res.Affected, res.MembersRemoved, res.Skipped)
	}
	if memberOf(301) || memberOf(302) {
		t.Fatalf("memberships after remove: 301=%v 302=%v, want none", memberOf(301), memberOf(302))
	}
}

func TestSubscriberBulkListAddDOISeedsPending(t *testing.T) {
	state := newSbState()
	sbSeedSubscriber(t, state, 401, "subscribed")
	sbSeedSubscriber(t, state, 402, "subscribed")
	sbSeed(t, state, "subscriber_lists", map[string]any{
		"id": 6, "user_id": 7, "workspace_id": sbWsID(42), "name": "doi", "type": "static", "double_opt_in": true,
	})

	o := sbHarness(t, state, "editor")
	// The DOI seams are unwired here: memberships go pending, no emails are
	// counted (the dashboard resend covers them — SetDOIConfirmation posture).
	rec := sbPost(t, o, `{"action":"list_add","list_id":6,"ids":[401,402]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk list_add doi = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	res := sbDecode(t, rec).Data
	if res.Affected != 2 || res.ConfirmationsSent != 0 {
		t.Fatalf("doi add outcome = affected %d confirmations %d, want 2/0", res.Affected, res.ConfirmationsSent)
	}
	for _, m := range state.rowsOf("subscriber_list_members") {
		if m["status"] != "pending" {
			t.Errorf("membership status = %v, want pending on a double-opt-in list", m["status"])
		}
	}
}

func TestSubscriberBulkSegmentSelectorDeletesAudience(t *testing.T) {
	state := newSbState()
	sbSeedSubscriber(t, state, 501, "subscribed")
	sbSeedSubscriber(t, state, 502, "subscribed")
	sbSeedSubscriber(t, state, 503, "unsubscribed") // outside the segment
	sbSeed(t, state, "segments", map[string]any{
		"id": 9, "user_id": 7, "workspace_id": sbWsID(42), "name": "active", "condition": sbSegmentCondition,
	})

	o := sbHarness(t, state, "editor")
	rec := sbPost(t, o, `{"action":"delete","segment_id":9}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk segment delete = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	res := sbDecode(t, rec).Data
	if res.Selector != "segment" {
		t.Fatalf("selector = %q, want segment", res.Selector)
	}
	// The segment preview counts 2 subscribed contacts; the bulk must match.
	if res.Requested != 2 || res.Affected != 2 {
		t.Fatalf("segment outcome = requested %d affected %d, want 2/2 (preview count)", res.Requested, res.Affected)
	}
	rows := state.rowsOf("subscribers")
	if len(rows) != 1 || rows[0]["id"] != int64(503) {
		t.Fatalf("remaining subscribers = %v, want only 503", rows)
	}
}

func TestSubscriberBulkRejectsOversizeSelector(t *testing.T) {
	state := newSbState()
	sbSeedSubscriber(t, state, 601, "subscribed")

	o := sbHarness(t, state, "editor")
	ids := make([]string, 0, 1001)
	for i := 601; i <= 601+1000; i++ {
		ids = append(ids, strconv.Itoa(i))
	}
	body := `{"action":"delete","ids":[` + strings.Join(ids, ",") + `]}`
	rec := sbPost(t, o, body)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("oversize selector = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "over the cap") {
		t.Errorf("oversize body does not name the cap: %s", rec.Body.String())
	}
	if rows := state.rowsOf("subscribers"); len(rows) != 1 {
		t.Errorf("oversize request mutated state: %d rows, want 1", len(rows))
	}
}

func TestSubscriberBulkRejectsInvalidSelectors(t *testing.T) {
	state := newSbState()
	sbSeedSubscriber(t, state, 701, "subscribed")
	sbSeed(t, state, "segments", map[string]any{
		"id": 9, "user_id": 7, "workspace_id": sbWsID(42), "name": "seg", "condition": sbSegmentCondition,
	})
	o := sbHarness(t, state, "editor")

	cases := []struct {
		name string
		body string
		want string
	}{
		{"both selectors", `{"action":"delete","ids":[701],"segment_id":9}`, "exactly one selector"},
		{"no selector", `{"action":"delete"}`, "exactly one selector"},
		{"unknown action", `{"action":"purge","ids":[701]}`, "unknown bulk action"},
		{"invalid status", `{"action":"status","status":"paused","ids":[701]}`, "invalid status"},
		{"bad segment", `{"action":"delete","segment_id":999}`, "segment not found"},
		{"list action without list", `{"action":"list_add","ids":[701]}`, "list_id is required"},
		{"dynamic list", `{"action":"list_add","list_id":8,"ids":[701]}`, "cannot bulk-modify a dynamic list"},
	}
	// Seed a dynamic list for the dynamic-list case.
	sbSeed(t, state, "subscriber_lists", map[string]any{
		"id": 8, "user_id": 7, "workspace_id": sbWsID(42), "name": "dyn", "type": "dynamic",
	})

	for _, tc := range cases {
		rec := sbPost(t, o, tc.body)
		if rec.Code != http.StatusBadRequest && rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d (body %s), want 400/404", tc.name, rec.Code, rec.Body.String())
			continue
		}
		if !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s: body does not carry %q: %s", tc.name, tc.want, rec.Body.String())
		}
	}
	if rows := state.rowsOf("subscribers"); len(rows) != 1 {
		t.Errorf("invalid selectors mutated state: %d rows, want 1", len(rows))
	}
}

func TestSubscriberBulkPermissionDenied(t *testing.T) {
	state := newSbState()
	sbSeedSubscriber(t, state, 801, "subscribed")

	o := sbHarness(t, state, "viewer")
	rec := sbPost(t, o, `{"action":"delete","ids":[801]}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer bulk delete = %d (body %s), want 403", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Insufficient workspace permissions") {
		t.Errorf("denial body does not carry the permission error: %s", rec.Body.String())
	}
	if rows := state.rowsOf("subscribers"); len(rows) != 1 {
		t.Errorf("denied request mutated state: %d rows, want 1", len(rows))
	}
	if events := state.eventTypes(); len(events) != 0 {
		t.Errorf("denied request wrote audit events: %v, want none", events)
	}
}
