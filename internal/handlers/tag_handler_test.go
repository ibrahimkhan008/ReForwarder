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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/goposta/posta/internal/dto"
	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The tag endpoints' HTTP mapping (RF-F076): the standard envelope, the
// workspace scope on every read, ownership checks on subscriber-targeted
// writes, and find-or-create assignment semantics. Like the repositories
// suite this runs against TEST_DATABASE_DSN and skips when the test database
// is unreachable; each test works inside a rolled-back transaction.

// tagHandlerDB hands back a transaction-rolled-back handle with the tag
// schema migrated (testDB's posture, local to this file because the handlers
// package has no shared database helper).
func tagHandlerDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_DSN")
	if dsn == "" {
		dsn = "host=localhost user=posta password=posta dbname=posta port=5432 sslmode=disable"
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Skipf("skipping: no test database available: %v", err)
	}
	if err := db.AutoMigrate(&models.User{}, &models.Subscriber{}, &models.Tag{}, &models.SubscriberTag{}); err != nil {
		t.Skipf("skipping: cannot migrate tag handler test schema: %v", err)
	}
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	return tx
}

// tagHandlerCreateUser seeds one users row: the subscribers and tags foreign
// keys need a real user id — user id 1 cannot be assumed on a fresh database.
func tagHandlerCreateUser(t *testing.T, tx *gorm.DB, email string) uint {
	t.Helper()
	u := &models.User{Name: "test", Email: email, PasswordHash: "x"}
	if err := tx.Create(u).Error; err != nil {
		t.Fatalf("create user %s: %v", email, err)
	}
	return u.ID
}

// tagHandlerServer mounts the tag routes exactly as
// internal/routes/workspace_resource_routes.go registers them, with the
// caller identity seeded into the context (personal mode: no workspace_role,
// so edits are allowed).
func tagHandlerServer(t *testing.T, tx *gorm.DB, userID, workspaceID uint) *okapi.TestServer {
	t.Helper()
	h := NewTagHandler(repositories.NewTagRepository(tx), repositories.NewSubscriberRepository(tx))
	o := okapi.NewTestServer(t)
	g := o.Group("/api/v1", func(c *okapi.Context) error {
		c.Set("user_id", int(userID))
		c.Set("workspace_id", int(workspaceID))
		return c.Next()
	})
	g.Get("/tags", okapi.H(h.List))
	g.Post("/tags", okapi.H(h.Create))
	g.Put("/tags/{id:int}", okapi.H(h.Update))
	g.Delete("/tags/{id:int}", okapi.H(h.Delete))
	g.Get("/tags/{id:int}/subscribers", okapi.H(h.TagSubscribers))
	g.Get("/subscribers/{id:int}/tags", okapi.H(h.SubscriberTags))
	g.Post("/subscribers/{id:int}/tags", okapi.H(h.AssignSubscriberTags))
	g.Delete("/subscribers/{id:int}/tags/{tag_id:int}", okapi.H(h.DetachSubscriberTag))
	return o
}

func tagHandlerDo(t *testing.T, o *okapi.TestServer, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		reader = bytes.NewReader(payload)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, req)
	return rec
}

// tagViewRow mirrors the handler's tagView list shape for envelope decoding.
type tagViewRow struct {
	models.Tag
	SubscriberCount int64 `json:"subscriber_count"`
}

func tagHandlerSubscriber(t *testing.T, tx *gorm.DB, userID uint, email string, workspaceID uint) *models.Subscriber {
	t.Helper()
	ws := workspaceID
	s := &models.Subscriber{UserID: userID, WorkspaceID: &ws, Email: email, Status: models.SubscriberStatusSubscribed}
	if err := tx.Create(s).Error; err != nil {
		t.Fatalf("create subscriber %s: %v", email, err)
	}
	return s
}

func TestTagHandlerCreateListCounts(t *testing.T) {
	tx := tagHandlerDB(t)
	userID := tagHandlerCreateUser(t, tx, "tag-handler-create@test.local")
	o := tagHandlerServer(t, tx, userID, 91101)

	// Create normalizes the label and answers with the envelope.
	rec := tagHandlerDo(t, o, http.MethodPost, "/api/v1/tags", map[string]any{"name": "  VIP ", "color": "#2563eb"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d (body %s), want 201", rec.Code, rec.Body.String())
	}
	var made dto.Response[models.Tag]
	if err := json.Unmarshal(rec.Body.Bytes(), &made); err != nil {
		t.Fatalf("decode create envelope: %v (body %s)", err, rec.Body.String())
	}
	if !made.Success || made.Data.Name != "vip" || made.Data.Color != "#2563eb" {
		t.Fatalf("created tag = %+v, want normalized vip with color", made.Data)
	}

	// The list carries subscriber_count (0 until someone is tagged).
	rec = tagHandlerDo(t, o, http.MethodGet, "/api/v1/tags?page=0&size=20", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	var page dto.PageableResponse[tagViewRow]
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode list envelope: %v", err)
	}
	if !page.Success || len(page.Data) != 1 || page.Data[0].Name != "vip" || page.Data[0].SubscriberCount != 0 {
		t.Fatalf("list = %+v, want one vip row with zero members", page.Data)
	}
	if page.Pageable.TotalElements != 1 {
		t.Fatalf("pageable total = %d, want 1", page.Pageable.TotalElements)
	}

	// The search narrows the autocomplete listing.
	if rec := tagHandlerDo(t, o, http.MethodGet, "/api/v1/tags?search=zz", nil); rec.Code != http.StatusOK {
		t.Fatalf("search status = %d, want 200", rec.Code)
	} else if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode search envelope: %v", err)
	} else if len(page.Data) != 0 {
		t.Fatalf("search zz returned rows: %+v", page.Data)
	}

	// An unnormalizable label is a bad request.
	if rec := tagHandlerDo(t, o, http.MethodPost, "/api/v1/tags", map[string]any{"name": "   "}); rec.Code != http.StatusBadRequest {
		t.Fatalf("blank label status = %d (body %s), want 400", rec.Code, rec.Body.String())
	}

	// A duplicate label is a conflict. The refusal is the insert's unique-
	// index violation surfaced as a 409, so it runs LAST: the violation
	// aborts this test's shared transaction, and nothing may query after it.
	if rec := tagHandlerDo(t, o, http.MethodPost, "/api/v1/tags", map[string]any{"name": "vip"}); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate create status = %d (body %s), want 409", rec.Code, rec.Body.String())
	}
}

func TestTagHandlerAssignDetachSubscriberTags(t *testing.T) {
	tx := tagHandlerDB(t)
	userID := tagHandlerCreateUser(t, tx, "tag-handler-assign@test.local")
	o := tagHandlerServer(t, tx, userID, 91102)
	foreign := tagHandlerServer(t, tx, userID, 91103)
	sub := tagHandlerSubscriber(t, tx, userID, "tagged@test.local", 91102)

	// Assign creates missing labels, normalizes, dedupes, and returns the
	// subscriber's full set.
	rec := tagHandlerDo(t, o, http.MethodPost, fmt.Sprintf("/api/v1/subscribers/%d/tags", sub.ID),
		map[string]any{"tags": []string{"Vip", "lead", "vip"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("assign status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	var assigned dto.Response[[]models.Tag]
	if err := json.Unmarshal(rec.Body.Bytes(), &assigned); err != nil {
		t.Fatalf("decode assign envelope: %v", err)
	}
	if len(assigned.Data) != 2 || assigned.Data[0].Name != "lead" || assigned.Data[1].Name != "vip" {
		t.Fatalf("assigned set = %+v, want [lead vip] (deduped, ordered)", assigned.Data)
	}

	// Re-assigning an attached label is idempotent.
	rec = tagHandlerDo(t, o, http.MethodPost, fmt.Sprintf("/api/v1/subscribers/%d/tags", sub.ID),
		map[string]any{"tags": []string{"vip"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("re-assign status = %d, want 200", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &assigned); err != nil {
		t.Fatalf("decode re-assign envelope: %v", err)
	}
	if len(assigned.Data) != 2 {
		t.Fatalf("re-assign set = %+v, want the same two tags", assigned.Data)
	}

	// The standalone read agrees.
	rec = tagHandlerDo(t, o, http.MethodGet, fmt.Sprintf("/api/v1/subscribers/%d/tags", sub.ID), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("subscriber tags status = %d, want 200", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &assigned); err != nil {
		t.Fatalf("decode subscriber tags: %v", err)
	}
	if len(assigned.Data) != 2 {
		t.Fatalf("subscriber tags = %+v, want two", assigned.Data)
	}

	// Detach one label.
	vipID := assigned.Data[1].ID
	if rec := tagHandlerDo(t, o, http.MethodDelete,
		fmt.Sprintf("/api/v1/subscribers/%d/tags/%d", sub.ID, vipID), nil); rec.Code != http.StatusNoContent {
		t.Fatalf("detach status = %d (body %s), want 204", rec.Code, rec.Body.String())
	}
	rec = tagHandlerDo(t, o, http.MethodGet, fmt.Sprintf("/api/v1/subscribers/%d/tags", sub.ID), nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &assigned); err != nil {
		t.Fatalf("decode post-detach tags: %v", err)
	}
	if len(assigned.Data) != 1 || assigned.Data[0].Name != "lead" {
		t.Fatalf("post-detach tags = %+v, want only lead", assigned.Data)
	}

	// A subscriber of another workspace is not reachable.
	if rec := tagHandlerDo(t, foreign, http.MethodPost, fmt.Sprintf("/api/v1/subscribers/%d/tags", sub.ID),
		map[string]any{"tags": []string{"vip"}}); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign subscriber status = %d (body %s), want 404", rec.Code, rec.Body.String())
	}

	// An empty batch is a bad request, not a silent no-op.
	if rec := tagHandlerDo(t, o, http.MethodPost, fmt.Sprintf("/api/v1/subscribers/%d/tags", sub.ID),
		map[string]any{"tags": []string{}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty assign status = %d, want 400", rec.Code)
	}
}

func TestTagHandlerTagSubscribersScoped(t *testing.T) {
	tx := tagHandlerDB(t)
	userID := tagHandlerCreateUser(t, tx, "tag-handler-scoped@test.local")
	o := tagHandlerServer(t, tx, userID, 91104)
	foreign := tagHandlerServer(t, tx, userID, 91105)

	// Seed the taxonomy through the API: create the tag, then attach it.
	rec := tagHandlerDo(t, o, http.MethodPost, "/api/v1/tags", map[string]any{"name": "vip"})
	var made dto.Response[models.Tag]
	if err := json.Unmarshal(rec.Body.Bytes(), &made); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	tagID := made.Data.ID

	inA := tagHandlerSubscriber(t, tx, userID, "list-a@test.local", 91104)
	inA2 := tagHandlerSubscriber(t, tx, userID, "list-a2@test.local", 91104)
	_ = tagHandlerSubscriber(t, tx, userID, "untagged@test.local", 91104)
	foreignSub := tagHandlerSubscriber(t, tx, userID, "list-b@test.local", 91105)

	for _, s := range []*models.Subscriber{inA, inA2, foreignSub} {
		if err := repositories.NewTagRepository(tx).Attach(tagID, s.ID); err != nil {
			t.Fatalf("attach %s: %v", s.Email, err)
		}
	}

	rec = tagHandlerDo(t, o, http.MethodGet, fmt.Sprintf("/api/v1/tags/%d/subscribers?page=0&size=20", tagID), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("tagged listing status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	var page dto.PageableResponse[models.Subscriber]
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode tagged listing: %v", err)
	}
	if page.Pageable.TotalElements != 2 || len(page.Data) != 2 {
		t.Fatalf("tagged listing = %d rows (total %d), want the two in-scope rows", len(page.Data), page.Pageable.TotalElements)
	}
	got := map[uint]bool{}
	for _, s := range page.Data {
		got[s.ID] = true
	}
	if !got[inA.ID] || !got[inA2.ID] {
		t.Fatalf("tagged listing rows = %+v, want subscribers of workspace 91104 only", page.Data)
	}

	// The tag itself belongs to 91104, so 91105's caller gets a 404.
	if rec := tagHandlerDo(t, foreign, http.MethodGet,
		fmt.Sprintf("/api/v1/tags/%d/subscribers", tagID), nil); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign tag listing status = %d, want 404", rec.Code)
	}
}

func TestTagHandlerRenameConflictAndDelete(t *testing.T) {
	tx := tagHandlerDB(t)
	userID := tagHandlerCreateUser(t, tx, "tag-handler-rename@test.local")
	o := tagHandlerServer(t, tx, userID, 91106)

	var vip, lead dto.Response[models.Tag]
	rec := tagHandlerDo(t, o, http.MethodPost, "/api/v1/tags", map[string]any{"name": "vip"})
	if err := json.Unmarshal(rec.Body.Bytes(), &vip); err != nil {
		t.Fatalf("decode vip: %v", err)
	}
	rec = tagHandlerDo(t, o, http.MethodPost, "/api/v1/tags", map[string]any{"name": "lead"})
	if err := json.Unmarshal(rec.Body.Bytes(), &lead); err != nil {
		t.Fatalf("decode lead: %v", err)
	}

	// Renaming onto an existing label is a conflict — and must not create it.
	if rec := tagHandlerDo(t, o, http.MethodPut, fmt.Sprintf("/api/v1/tags/%d", lead.Data.ID),
		map[string]any{"name": "vip"}); rec.Code != http.StatusConflict {
		t.Fatalf("rename conflict status = %d (body %s), want 409", rec.Code, rec.Body.String())
	}

	// A clean rename + recolor answers with the updated tag.
	rec = tagHandlerDo(t, o, http.MethodPut, fmt.Sprintf("/api/v1/tags/%d", lead.Data.ID),
		map[string]any{"name": " Newsletter ", "color": "#0ea5e9"})
	if rec.Code != http.StatusOK {
		t.Fatalf("rename status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	var updated dto.Response[models.Tag]
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode rename: %v", err)
	}
	if updated.Data.Name != "newsletter" || updated.Data.Color != "#0ea5e9" {
		t.Fatalf("renamed tag = %+v, want newsletter with color", updated.Data)
	}

	// Delete removes the tag (and any join rows with it).
	if rec := tagHandlerDo(t, o, http.MethodDelete, fmt.Sprintf("/api/v1/tags/%d", lead.Data.ID), nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204", rec.Code)
	}
	rec = tagHandlerDo(t, o, http.MethodGet, "/api/v1/tags?page=0&size=20", nil)
	var page dto.PageableResponse[tagViewRow]
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode post-delete list: %v", err)
	}
	if len(page.Data) != 1 || page.Data[0].Name != "vip" {
		t.Fatalf("post-delete list = %+v, want only vip", page.Data)
	}
}
