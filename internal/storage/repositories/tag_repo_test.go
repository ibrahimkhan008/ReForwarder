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
	"errors"
	"strings"
	"testing"

	"github.com/goposta/posta/internal/models"
	"gorm.io/gorm"
)

// tagTestDB migrates the tag surface on top of the shared test database
// helper (testDB skips when no TEST_DATABASE_DSN is reachable) and hands
// back a transaction-rolled-back handle so tests never persist rows. Users
// migrate too: the subscribers/tags foreign keys need a real user row on a
// fresh database (user id 1 cannot be assumed).
func tagTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testDB(t)
	if err := db.AutoMigrate(&models.User{}, &models.Subscriber{}, &models.Tag{}, &models.SubscriberTag{}); err != nil {
		t.Skipf("skipping: cannot migrate tag test schema: %v", err)
	}
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	return tx
}

func createSubscriber(t *testing.T, tx *gorm.DB, userID uint, email string, workspaceID *uint) *models.Subscriber {
	t.Helper()
	s := &models.Subscriber{UserID: userID, WorkspaceID: workspaceID, Email: email, Status: models.SubscriberStatusSubscribed}
	if err := tx.Create(s).Error; err != nil {
		t.Fatalf("create subscriber %s: %v", email, err)
	}
	return s
}

func TestNormalizeTagName(t *testing.T) {
	fits := strings.Repeat("a", 64)    // exactly the size:64 column
	tooLong := strings.Repeat("a", 65) // one rune over the column
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{in: "  VIP ", want: "vip", ok: true},
		{in: "Newsletter", want: "newsletter", ok: true},
		{in: "lead-2026", want: "lead-2026", ok: true},
		{in: fits, want: fits, ok: true},
		{in: "", want: "", ok: false},
		{in: "   ", want: "", ok: false},
		{in: "a\x00b", want: "", ok: false}, // control byte
		{in: "a\nb", want: "", ok: false},   // control rune
		{in: tooLong, want: "", ok: false},
	}

	for _, tc := range cases {
		got, ok := NormalizeTagName(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("NormalizeTagName(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestEnsureByNameFindsOrCreateAndNormalizes(t *testing.T) {
	tx := tagTestDB(t)
	repo := NewTagRepository(tx)
	userID := createUser(t, tx, "tag-ensure@test.local")
	scope := ResourceScope{UserID: userID, WorkspaceID: uintPtr(91001)}

	first, err := repo.EnsureByName(scope, "  VIP ")
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if first.Name != "vip" {
		t.Fatalf("expected normalized name %q, got %q", "vip", first.Name)
	}

	second, err := repo.EnsureByName(scope, "vip")
	if err != nil {
		t.Fatalf("ensure again: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("expected the existing tag %d to be reused, got %d", first.ID, second.ID)
	}

	var count int64
	tx.Model(&models.Tag{}).Where("workspace_id = ?", 91001).Count(&count)
	if count != 1 {
		t.Fatalf("expected exactly one tag in the workspace, got %d", count)
	}

	if _, err := repo.EnsureByName(scope, "   "); !errors.Is(err, ErrInvalidTagName) {
		t.Fatalf("expected ErrInvalidTagName for a blank label, got %v", err)
	}
}

func TestTagScopeIsolationSameName(t *testing.T) {
	tx := tagTestDB(t)
	repo := NewTagRepository(tx)
	userID := createUser(t, tx, "tag-scope@test.local")
	const wsA, wsB uint = 91002, 91003

	tagA, err := repo.EnsureByName(ResourceScope{UserID: userID, WorkspaceID: uintPtr(wsA)}, "vip")
	if err != nil {
		t.Fatalf("ensure A: %v", err)
	}
	tagB, err := repo.EnsureByName(ResourceScope{UserID: userID, WorkspaceID: uintPtr(wsB)}, "vip")
	if err != nil {
		t.Fatalf("ensure B: %v", err)
	}
	if tagA.ID == tagB.ID {
		t.Fatal("expected the same label in different workspaces to be distinct rows")
	}

	items, total, err := repo.FindByScope(ResourceScope{UserID: userID, WorkspaceID: uintPtr(wsA)}, "", 10, 0)
	if err != nil {
		t.Fatalf("find by scope: %v", err)
	}
	if total != 1 || len(items) != 1 || items[0].ID != tagA.ID {
		t.Fatalf("expected only workspace A's tag, got total=%d items=%v", total, items)
	}
}

func TestAttachDetachAndCounts(t *testing.T) {
	tx := tagTestDB(t)
	repo := NewTagRepository(tx)
	userID := createUser(t, tx, "tag-attach@test.local")
	ws := uintPtr(91004)
	scope := ResourceScope{UserID: userID, WorkspaceID: ws}

	tag, err := repo.EnsureByName(scope, "vip")
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	sub := createSubscriber(t, tx, userID, "attach-1@test.local", ws)

	if err := repo.Attach(tag.ID, sub.ID); err != nil {
		t.Fatalf("attach: %v", err)
	}
	// Idempotent: the second attach must not duplicate the join row.
	if err := repo.Attach(tag.ID, sub.ID); err != nil {
		t.Fatalf("attach again: %v", err)
	}

	counts, err := repo.CountMembers([]uint{tag.ID})
	if err != nil {
		t.Fatalf("count members: %v", err)
	}
	if counts[tag.ID] != 1 {
		t.Fatalf("expected 1 member, got %d", counts[tag.ID])
	}

	tags, err := repo.ListForSubscriber(sub.ID)
	if err != nil || len(tags) != 1 || tags[0].ID != tag.ID {
		t.Fatalf("expected the subscriber to carry exactly the tag, got %v (err %v)", tags, err)
	}

	if err := repo.Detach(tag.ID, sub.ID); err != nil {
		t.Fatalf("detach: %v", err)
	}
	counts, err = repo.CountMembers([]uint{tag.ID})
	if err != nil {
		t.Fatalf("count members after detach: %v", err)
	}
	if counts[tag.ID] != 0 {
		t.Fatalf("expected 0 members after detach, got %d", counts[tag.ID])
	}
	// Detaching a pair that is gone is not an error.
	if err := repo.Detach(tag.ID, sub.ID); err != nil {
		t.Fatalf("detach again: %v", err)
	}
}

func TestListSubscribersByTagFiltersScopeAndMembership(t *testing.T) {
	tx := tagTestDB(t)
	repo := NewTagRepository(tx)
	userID := createUser(t, tx, "tag-list@test.local")
	const wsA, wsB uint = 91005, 91006
	scopeA := ResourceScope{UserID: userID, WorkspaceID: uintPtr(wsA)}

	tag, err := repo.EnsureByName(scopeA, "vip")
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	inA := createSubscriber(t, tx, userID, "tagged-a@test.local", uintPtr(wsA))
	inA2 := createSubscriber(t, tx, userID, "tagged-a2@test.local", uintPtr(wsA))
	untagged := createSubscriber(t, tx, userID, "untagged@test.local", uintPtr(wsA))
	foreign := createSubscriber(t, tx, userID, "tagged-b@test.local", uintPtr(wsB))

	for _, s := range []*models.Subscriber{inA, inA2, foreign} {
		if err := repo.Attach(tag.ID, s.ID); err != nil {
			t.Fatalf("attach %s: %v", s.Email, err)
		}
	}

	items, total, err := repo.ListSubscribersByTag(scopeA, tag.ID, 10, 0)
	if err != nil {
		t.Fatalf("list by tag: %v", err)
	}
	if total != 2 {
		t.Fatalf("expected 2 tagged subscribers in scope A, got total=%d", total)
	}
	got := map[uint]bool{}
	for _, s := range items {
		got[s.ID] = true
	}
	if !got[inA.ID] || !got[inA2.ID] {
		t.Fatalf("expected the two in-scope tagged subscribers, got %v", items)
	}
	if got[untagged.ID] || got[foreign.ID] {
		t.Fatalf("untagged or foreign-workspace subscriber leaked into the tag listing: %v", items)
	}

	// Pagination slices the filtered set.
	page2, total, err := repo.ListSubscribersByTag(scopeA, tag.ID, 1, 1)
	if err != nil {
		t.Fatalf("list by tag page 2: %v", err)
	}
	if total != 2 || len(page2) != 1 {
		t.Fatalf("expected 1 row on the size-1 second page, got %d (total %d)", len(page2), total)
	}

	// A scope without a workspace matches nothing (ApplyScope posture).
	if _, _, err := repo.ListSubscribersByTag(ResourceScope{UserID: userID}, tag.ID, 10, 0); err != nil {
		t.Fatalf("nil-workspace scope should match nothing without error, got %v", err)
	}
}

func TestDeleteTagRemovesJoinRows(t *testing.T) {
	tx := tagTestDB(t)
	repo := NewTagRepository(tx)
	userID := createUser(t, tx, "tag-delete@test.local")
	ws := uintPtr(91007)
	scope := ResourceScope{UserID: userID, WorkspaceID: ws}

	tag, err := repo.EnsureByName(scope, "vip")
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	sub := createSubscriber(t, tx, userID, "delete-1@test.local", ws)
	if err := repo.Attach(tag.ID, sub.ID); err != nil {
		t.Fatalf("attach: %v", err)
	}

	if err := repo.Delete(tag.ID); err != nil {
		t.Fatalf("delete tag: %v", err)
	}

	var tagCount, joinCount int64
	tx.Model(&models.Tag{}).Where("id = ?", tag.ID).Count(&tagCount)
	tx.Model(&models.SubscriberTag{}).Where("tag_id = ?", tag.ID).Count(&joinCount)
	if tagCount != 0 || joinCount != 0 {
		t.Fatalf("expected tag and join rows gone, got tag=%d join=%d", tagCount, joinCount)
	}
}
