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
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/goposta/posta/internal/models"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// The GAP-31 bulk subscriber operations. Two layers are pinned here:
//
//   - the statement shape on a DryRun session — the scoping, the chunking and
//     the already-in-status guard are load-bearing. The bulk methods run
//     inside real transactions, so the capture connector's Begin must succeed
//     (dryCapture's nop conn refuses to, hence this file's own connector);
//   - the behavior against real Postgres, skipped without TEST_DATABASE_DSN
//     (the subscriber_list_doi_repo_test.go arrangement): rows, memberships
//     and the segment-selector resolution.

// ---------- dry-run capture ----------

type sbCaptureTx struct{}

func (sbCaptureTx) Commit() error   { return nil }
func (sbCaptureTx) Rollback() error { return nil }

type sbCaptureConn struct{}

func (sbCaptureConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("sbCapture: no prepare")
}
func (sbCaptureConn) Close() error              { return nil }
func (sbCaptureConn) Begin() (driver.Tx, error) { return sbCaptureTx{}, nil }

type sbCaptureConnector struct{}

func (sbCaptureConnector) Connect(context.Context) (driver.Conn, error) { return sbCaptureConn{}, nil }
func (sbCaptureConnector) Driver() driver.Driver                        { return sbCaptureDrv{} }

type sbCaptureDrv struct{}

func (sbCaptureDrv) Open(string) (driver.Conn, error) { return nil, errors.New("use sql.OpenDB") }

// sbCapture builds a DryRun postgres-dialect gorm whose query, delete, update
// and raw statements are captured — dryCapture plus the update callback the
// bulk status change needs, over a conn that can begin a transaction.
func sbCapture(t *testing.T) (*gorm.DB, *sqlCapture) {
	t.Helper()
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: sql.OpenDB(sbCaptureConnector{})}), &gorm.Config{
		DisableAutomaticPing:   true,
		SkipDefaultTransaction: true,
		Logger:                 gormlogger.Discard,
	})
	if err != nil {
		t.Fatalf("open bulk dry-run gorm: %v", err)
	}
	cap := &sqlCapture{}
	if err := gdb.Callback().Query().After("gorm:query").Register("bulk-test:capture-query", func(tx *gorm.DB) {
		cap.addQuery(tx.Statement.SQL.String(), tx.Statement.Vars)
	}); err != nil {
		t.Fatalf("register query capture: %v", err)
	}
	if err := gdb.Callback().Delete().After("gorm:delete").Register("bulk-test:capture-delete", func(tx *gorm.DB) {
		cap.addDelete(tx.Statement.SQL.String(), tx.Statement.Vars)
	}); err != nil {
		t.Fatalf("register delete capture: %v", err)
	}
	if err := gdb.Callback().Update().After("gorm:update").Register("bulk-test:capture-update", func(tx *gorm.DB) {
		cap.addRaw(tx.Statement.SQL.String(), tx.Statement.Vars)
	}); err != nil {
		t.Fatalf("register update capture: %v", err)
	}
	return gdb.Session(&gorm.Session{DryRun: true}), cap
}

// TestBulkDeleteByIDsBuildsScopedChunkedDelete pins the bulk delete's
// statement shape: per chunk, memberships are removed first, then the
// subscribers themselves — and the subscriber DELETE is always narrowed to
// the caller's workspace, so a forged ID list can never cross workspaces.
func TestBulkDeleteByIDsBuildsScopedChunkedDelete(t *testing.T) {
	dry, cap := sbCapture(t)
	repo := NewSubscriberRepository(dry)

	ids := make([]uint, 0, 250)
	for i := uint(1); i <= 250; i++ {
		ids = append(ids, i)
	}
	if _, err := repo.BulkDeleteByIDs(bulkScope(42), ids); err != nil {
		t.Fatalf("BulkDeleteByIDs: %v", err)
	}

	// 250 ids at a 200 chunk: two chunk pairs — members first, then rows.
	if len(cap.deletes) != 4 {
		t.Fatalf("delete statements = %d, want 4 (2 chunks x memberships+rows)", len(cap.deletes))
	}
	for chunk := 0; chunk < 2; chunk++ {
		members := cap.deletes[chunk*2]
		rows := cap.deletes[chunk*2+1]

		if !strings.Contains(strings.ToLower(members.sql), `delete from "subscriber_list_members"`) ||
			!strings.Contains(strings.ToLower(members.sql), "subscriber_id in") {
			t.Errorf("chunk %d membership delete = %s, want a subscriber_id-scoped membership delete", chunk, members.sql)
		}
		lower := strings.ToLower(rows.sql)
		if !strings.Contains(lower, `delete from "subscribers"`) {
			t.Errorf("chunk %d row delete = %s, want a subscribers delete", chunk, rows.sql)
		}
		if !strings.Contains(lower, "workspace_id =") || !strings.Contains(lower, "id in") {
			t.Errorf("chunk %d row delete = %s, want workspace scoping plus the id selector", chunk, rows.sql)
		}
		// Bound values: the workspace first (ApplyScope), then the chunk ids.
		if got := fmt.Sprint(rows.vars[0]); got != "42" {
			t.Errorf("chunk %d row delete var[0] = %v, want the workspace id 42", chunk, got)
		}
	}
}

// TestBulkUpdateStatusBuildsGuardedUpdate pins the bulk status change's
// statement shape: the SET flips status and stamps unsubscribed_at + the
// auto updated_at, and the WHERE carries the scope, the id selector and the
// `status <> target` guard that keeps already-transitioned rows out.
func TestBulkUpdateStatusBuildsGuardedUpdate(t *testing.T) {
	dry, cap := sbCapture(t)
	repo := NewSubscriberRepository(dry)

	ids := []uint{7, 9, 11}
	if _, err := repo.BulkUpdateStatus(bulkScope(42), ids, models.SubscriberStatusUnsubscribed); err != nil {
		t.Fatalf("BulkUpdateStatus: %v", err)
	}
	if len(cap.raws) != 1 {
		t.Fatalf("update statements = %d, want 1", len(cap.raws))
	}
	stmt := cap.raws[0]
	lower := strings.ToLower(stmt.sql)

	if !strings.Contains(lower, `update "subscribers"`) {
		t.Errorf("statement targets the wrong table:\n%s", stmt.sql)
	}
	for _, col := range []string{`"status"=`, `"unsubscribed_at"=`, `"updated_at"=`} {
		if !strings.Contains(lower, col) {
			t.Errorf("SET missing %q:\n%s", col, stmt.sql)
		}
	}
	for _, cond := range []string{"workspace_id =", "id in", "status <>"} {
		if !strings.Contains(lower, cond) {
			t.Errorf("WHERE missing %q:\n%s", cond, stmt.sql)
		}
	}
	// Bound values: [status, unsubscribed_at, updated_at, workspace, ids...,
	// guard] — the guard binds the target status so no-op rows stay out.
	if got := fmt.Sprint(stmt.vars[0]); got != string(models.SubscriberStatusUnsubscribed) {
		t.Errorf("SET status var = %v, want unsubscribed", got)
	}
	if _, ok := stmt.vars[1].(time.Time); !ok {
		t.Errorf("SET unsubscribed_at var = %v (%T), want the transition stamp", stmt.vars[1], stmt.vars[1])
	}
	if got := fmt.Sprint(stmt.vars[len(stmt.vars)-1]); got != string(models.SubscriberStatusUnsubscribed) {
		t.Errorf("guard var = %v, want unsubscribed", got)
	}
}

// ---------- real-database tests ----------

func bulkTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testDB(t)
	if err := db.AutoMigrate(&models.Subscriber{}, &models.SubscriberList{}, &models.SubscriberListMember{}, &models.Segment{}); err != nil {
		t.Skipf("skipping: cannot migrate bulk schema: %v", err)
	}
	return db
}

func bulkSeedUser(t *testing.T, tx *gorm.DB, email string) uint {
	t.Helper()
	u := &models.User{Name: "bulk", Email: email, PasswordHash: "x"}
	if err := tx.Create(u).Error; err != nil {
		t.Fatalf("seed user %s: %v", email, err)
	}
	return u.ID
}

func bulkSeedSubscriber(t *testing.T, tx *gorm.DB, uid uint, wsID uint, email, status string) uint {
	t.Helper()
	sub := &models.Subscriber{UserID: uid, WorkspaceID: &wsID, Email: email, Status: models.SubscriberStatus(status)}
	if err := tx.Create(sub).Error; err != nil {
		t.Fatalf("seed subscriber %s: %v", email, err)
	}
	return sub.ID
}

func bulkSeedList(t *testing.T, tx *gorm.DB, uid uint, name string, wsID uint) uint {
	t.Helper()
	list := &models.SubscriberList{UserID: uid, WorkspaceID: &wsID, Name: name, Type: models.SubscriberListTypeStatic}
	if err := tx.Create(list).Error; err != nil {
		t.Fatalf("seed list %s: %v", name, err)
	}
	return list.ID
}

func bulkSeedMember(t *testing.T, tx *gorm.DB, listID, subscriberID uint) {
	t.Helper()
	if err := tx.Create(&models.SubscriberListMember{ListID: listID, SubscriberID: subscriberID}).Error; err != nil {
		t.Fatalf("seed member (list %d, sub %d): %v", listID, subscriberID, err)
	}
}

func bulkScope(wsID uint) ResourceScope {
	return ResourceScope{UserID: 1, WorkspaceID: &wsID}
}

func TestBulkDeleteByIDsRemovesScopedRowsAndMemberships(t *testing.T) {
	db := bulkTestDB(t)
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	uid := bulkSeedUser(t, tx, "bulk-delete@test.local")
	mine := uint(42)
	foreign := uint(43)

	listID := bulkSeedList(t, tx, uid, "bulk delete", mine)
	foreignListID := bulkSeedList(t, tx, uid, "foreign list", foreign)
	s1 := bulkSeedSubscriber(t, tx, uid, mine, "del-1@test.local", "subscribed")
	s2 := bulkSeedSubscriber(t, tx, uid, mine, "del-2@test.local", "unsubscribed")
	f1 := bulkSeedSubscriber(t, tx, uid, foreign, "del-foreign@test.local", "subscribed")
	bulkSeedMember(t, tx, listID, s1)
	bulkSeedMember(t, tx, listID, f1)
	bulkSeedMember(t, tx, foreignListID, f1)

	repo := NewSubscriberRepository(tx)
	// f1's ID rides along in the selector but lives outside the scope.
	affected, err := repo.BulkDeleteByIDs(bulkScope(mine), []uint{s1, s2, f1})
	if err != nil {
		t.Fatalf("BulkDeleteByIDs: %v", err)
	}
	if affected != 2 {
		t.Fatalf("affected = %d, want 2 (the two in-scope rows)", affected)
	}

	var mineCount, foreignCount int64
	tx.Model(&models.Subscriber{}).Where("workspace_id = ?", mine).Count(&mineCount)
	tx.Model(&models.Subscriber{}).Where("workspace_id = ?", foreign).Count(&foreignCount)
	if mineCount != 0 {
		t.Errorf("in-scope rows left: %d, want 0", mineCount)
	}
	if foreignCount != 1 {
		t.Errorf("foreign rows: %d remain, want 1 untouched", foreignCount)
	}

	// Memberships of the deleted rows are gone; the foreign subscriber's
	// membership in its own list survives.
	var memberCount int64
	tx.Model(&models.SubscriberListMember{}).Where("subscriber_id IN ?", []uint{s1, s2}).Count(&memberCount)
	if memberCount != 0 {
		t.Errorf("deleted rows' memberships left: %d, want 0", memberCount)
	}
	var foreignMemberCount int64
	tx.Model(&models.SubscriberListMember{}).Where("subscriber_id = ? AND list_id = ?", f1, foreignListID).Count(&foreignMemberCount)
	if foreignMemberCount != 1 {
		t.Errorf("foreign membership rows: %d, want 1 untouched", foreignMemberCount)
	}
}

func TestBulkUpdateStatusGuardsNoOpsAndStampsUnsubscribedAt(t *testing.T) {
	db := bulkTestDB(t)
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	uid := bulkSeedUser(t, tx, "bulk-status@test.local")
	mine := uint(42)
	foreign := uint(43)

	s1 := bulkSeedSubscriber(t, tx, uid, mine, "st-1@test.local", "subscribed")
	s2 := bulkSeedSubscriber(t, tx, uid, mine, "st-2@test.local", "unsubscribed")
	// s2 keeps its historical opt-out stamp: an already-unsubscribed row is
	// a no-op and must not be re-stamped.
	historical := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	if err := tx.Model(&models.Subscriber{}).Where("id = ?", s2).Update("unsubscribed_at", historical).Error; err != nil {
		t.Fatalf("stamp historical opt-out: %v", err)
	}
	f1 := bulkSeedSubscriber(t, tx, uid, foreign, "st-foreign@test.local", "subscribed")

	repo := NewSubscriberRepository(tx)
	affected, err := repo.BulkUpdateStatus(bulkScope(mine), []uint{s1, s2, f1}, models.SubscriberStatusUnsubscribed)
	if err != nil {
		t.Fatalf("BulkUpdateStatus: %v", err)
	}
	if affected != 1 {
		t.Fatalf("affected = %d, want 1 (s2 is already unsubscribed, f1 is out of scope)", affected)
	}

	var s1row, s2row, f1row models.Subscriber
	if err := tx.First(&s1row, s1).Error; err != nil {
		t.Fatalf("reload s1: %v", err)
	}
	if err := tx.First(&s2row, s2).Error; err != nil {
		t.Fatalf("reload s2: %v", err)
	}
	if err := tx.First(&f1row, f1).Error; err != nil {
		t.Fatalf("reload f1: %v", err)
	}
	if s1row.Status != models.SubscriberStatusUnsubscribed || s1row.UnsubscribedAt == nil {
		t.Errorf("s1 = %q (stamp %v), want unsubscribed with a fresh stamp", s1row.Status, s1row.UnsubscribedAt)
	}
	if s2row.UnsubscribedAt == nil || !s2row.UnsubscribedAt.Equal(historical) {
		t.Errorf("s2 stamp = %v, want the historical %v preserved (no-op row)", s2row.UnsubscribedAt, historical)
	}
	if f1row.Status != models.SubscriberStatusSubscribed {
		t.Errorf("foreign row status = %q, want untouched subscribed", f1row.Status)
	}

	// The reverse transition flips both rows but never clears the opt-out
	// stamp — the single-item Update's convention.
	affected, err = repo.BulkUpdateStatus(bulkScope(mine), []uint{s1, s2}, models.SubscriberStatusSubscribed)
	if err != nil {
		t.Fatalf("BulkUpdateStatus back: %v", err)
	}
	if affected != 2 {
		t.Fatalf("reverse affected = %d, want 2", affected)
	}
	var s1again models.Subscriber
	if err := tx.First(&s1again, s1).Error; err != nil {
		t.Fatalf("reload s1 again: %v", err)
	}
	if s1again.UnsubscribedAt == nil {
		t.Errorf("reverse transition cleared unsubscribed_at; the single-item Update convention keeps it")
	}
}

func TestBulkAddRemoveMembersWithStatusIdempotent(t *testing.T) {
	db := bulkTestDB(t)
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	uid := bulkSeedUser(t, tx, "bulk-members@test.local")
	ws := uint(42)

	listID := bulkSeedList(t, tx, uid, "bulk members", ws)
	s1 := bulkSeedSubscriber(t, tx, uid, ws, "mem-1@test.local", "subscribed")
	s2 := bulkSeedSubscriber(t, tx, uid, ws, "mem-2@test.local", "subscribed")

	repo := NewSubscriberListRepository(tx)
	added, err := repo.BulkAddMembersWithStatus(listID, []uint{s1, s2}, models.MemberStatusPending)
	if err != nil {
		t.Fatalf("BulkAddMembersWithStatus: %v", err)
	}
	if added != 2 {
		t.Fatalf("added = %d, want 2", added)
	}
	status, ok := repo.MemberStatus(listID, s1)
	if !ok || status != models.MemberStatusPending {
		t.Errorf("membership status = %q (ok %v), want the explicit pending", status, ok)
	}

	// The re-add is the ON CONFLICT no-op, not a second row.
	added, err = repo.BulkAddMembersWithStatus(listID, []uint{s1, s2}, models.MemberStatusPending)
	if err != nil {
		t.Fatalf("re-add: %v", err)
	}
	if added != 0 {
		t.Errorf("re-add = %d, want 0", added)
	}
	var count int64
	tx.Model(&models.SubscriberListMember{}).Where("list_id = ?", listID).Count(&count)
	if count != 2 {
		t.Errorf("membership rows = %d, want 2", count)
	}

	removed, err := repo.BulkRemoveMembers(listID, []uint{s1, s2})
	if err != nil {
		t.Fatalf("BulkRemoveMembers: %v", err)
	}
	if removed != 2 {
		t.Fatalf("removed = %d, want 2", removed)
	}
	removed, err = repo.BulkRemoveMembers(listID, []uint{s1, s2})
	if err != nil {
		t.Fatalf("re-remove: %v", err)
	}
	if removed != 0 {
		t.Errorf("re-remove = %d, want 0", removed)
	}
}

// TestBulkSegmentSelectorMatchesPreviewCount pins the GAP-31 segment-selector
// contract end to end: the bulk delete's affected count must equal the
// segment preview count (CountByCondition — the number the segment preview
// shows), and rows outside the scope or the segment stay untouched.
func TestBulkSegmentSelectorMatchesPreviewCount(t *testing.T) {
	db := bulkTestDB(t)
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	uid := bulkSeedUser(t, tx, "bulk-segment@test.local")
	mine := uint(42)
	foreign := uint(43)

	condition := models.SegmentCondition{
		Logic: "and",
		Groups: []models.SegmentConditionGroup{{
			Logic: "and",
			Rules: []models.SegmentConditionRule{{Field: "status", Operator: "equals", Value: "subscribed"}},
		}},
	}
	seg := &models.Segment{UserID: uid, WorkspaceID: &mine, Name: "subscribed only", Condition: condition}
	if err := tx.Create(seg).Error; err != nil {
		t.Fatalf("seed segment: %v", err)
	}

	bulkSeedSubscriber(t, tx, uid, mine, "seg-1@test.local", "subscribed")
	bulkSeedSubscriber(t, tx, uid, mine, "seg-2@test.local", "unsubscribed") // outside the segment
	bulkSeedSubscriber(t, tx, uid, mine, "seg-3@test.local", "subscribed")
	bulkSeedSubscriber(t, tx, uid, foreign, "seg-foreign@test.local", "subscribed") // out of scope

	scope := bulkScope(mine)
	segRepo := NewSegmentRepository(tx)
	preview, err := segRepo.CountByCondition(scope, seg.Condition)
	if err != nil {
		t.Fatalf("CountByCondition: %v", err)
	}
	if preview != 2 {
		t.Fatalf("segment preview = %d, want 2", preview)
	}

	// 1000 is the handler layer's bulk cap (handlers.MaxSubscriberBulkIDs);
	// the resolution itself is capped here the same way.
	members, total, err := segRepo.FindSubscribersByCondition(scope, seg.Condition, 1000, 0)
	if err != nil {
		t.Fatalf("FindSubscribersByCondition: %v", err)
	}
	if total != preview || len(members) != int(preview) {
		t.Fatalf("resolved audience = %d rows (total %d), want the preview count %d", len(members), total, preview)
	}
	ids := make([]uint, 0, len(members))
	for i := range members {
		ids = append(ids, members[i].ID)
	}

	repo := NewSubscriberRepository(tx)
	affected, err := repo.BulkDeleteByIDs(scope, ids)
	if err != nil {
		t.Fatalf("BulkDeleteByIDs: %v", err)
	}
	if affected != preview {
		t.Fatalf("bulk affected = %d, want the preview count %d", affected, preview)
	}
	var remaining []models.Subscriber
	if err := tx.Where("workspace_id = ?", mine).Find(&remaining).Error; err != nil {
		t.Fatalf("reload remaining: %v", err)
	}
	if len(remaining) != 1 || remaining[0].Status != models.SubscriberStatusUnsubscribed {
		t.Fatalf("remaining in-scope rows = %+v, want only the unsubscribed contact", remaining)
	}
}
