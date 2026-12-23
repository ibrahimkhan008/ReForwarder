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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/audit"
	"github.com/goposta/posta/internal/services/eventbus"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// RF-F104: the campaign retry-failed endpoint's HTTP mapping — exactly the
// failed campaign_messages rows are re-queued (optionally narrowed by the
// since filter), the editor gate holds, a second invocation re-selects
// nothing (the re-queue is one-shot per failure), and the action lands on the
// audit trail. Like the tag handler suite this runs against
// TEST_DATABASE_DSN and skips when the test database is unreachable; each
// test works inside a rolled-back transaction.

// campaignRetryDB hands back a transaction-rolled-back handle with the
// campaign schema migrated (testDB's posture, local to this file because the
// handlers package has no shared database helper).
func campaignRetryDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_DSN")
	if dsn == "" {
		dsn = "host=localhost user=posta password=posta dbname=posta port=5432 sslmode=disable"
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Skipf("skipping: no test database available: %v", err)
	}
	if err := db.AutoMigrate(&models.User{}, &models.Subscriber{}, &models.Campaign{}, &models.CampaignMessage{}, &models.Event{}); err != nil {
		t.Skipf("skipping: cannot migrate campaign retry test schema: %v", err)
	}
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	return tx
}

// campaignRetryServer mounts the retry-failed route exactly as
// internal/routes/workspace_resource_routes.go registers it, with the caller
// identity seeded into the context. role "" means personal mode (edits
// allowed, like the other handler suites' default caller).
func campaignRetryServer(t *testing.T, tx *gorm.DB, userID uint, role string) (*CampaignHandler, *okapi.TestServer) {
	t.Helper()
	h := NewCampaignHandler(
		repositories.NewCampaignRepository(tx),
		repositories.NewCampaignMessageRepository(tx),
		nil, nil, nil, nil, nil, nil,
	)
	o := okapi.NewTestServer(t)
	g := o.Group("/workspaces/current", func(c *okapi.Context) error {
		c.Set("user_id", int(userID))
		c.Set("workspace_id", 42)
		if role != "" {
			c.Set("workspace_role", role)
		}
		return c.Next()
	})
	g.Post("/campaigns/{id:int}/retry-failed", okapi.H(h.RetryFailed))
	return h, o
}

// campaignRetrySeedUser creates the users row the seeded rows reference (a
// real user id cannot be assumed on a fresh database).
func campaignRetrySeedUser(t *testing.T, tx *gorm.DB, email string) uint {
	t.Helper()
	u := &models.User{Name: "test", Email: email, PasswordHash: "x"}
	if err := tx.Create(u).Error; err != nil {
		t.Fatalf("create user %s: %v", email, err)
	}
	return u.ID
}

func campaignRetrySeedCampaign(t *testing.T, tx *gorm.DB, ownerID uint, workspaceID uint, status models.CampaignStatus) *models.Campaign {
	t.Helper()
	ws := workspaceID
	campaign := &models.Campaign{
		UserID:      ownerID,
		WorkspaceID: &ws,
		Name:        "Retry wave",
		Subject:     "Hi",
		FromEmail:   "hello@example.com",
		TemplateID:  5,
		Status:      status,
		ListID:      1,
	}
	if err := tx.Create(campaign).Error; err != nil {
		t.Fatalf("create campaign: %v", err)
	}
	return campaign
}

func campaignRetrySeedSubscriber(t *testing.T, tx *gorm.DB, ownerID, workspaceID, id uint, email string) {
	t.Helper()
	ws := workspaceID
	sub := &models.Subscriber{ID: id, UserID: ownerID, WorkspaceID: &ws, Email: email, Status: models.SubscriberStatusSubscribed}
	if err := tx.Create(sub).Error; err != nil {
		t.Fatalf("create subscriber %d: %v", id, err)
	}
}

// campaignRetrySeedMessage inserts a campaign_messages row with full control
// over the fields the endpoint reads (status, created_at).
func campaignRetrySeedMessage(t *testing.T, tx *gorm.DB, campaignID, subscriberID uint, status models.CampaignMessageStatus, createdAt time.Time) *models.CampaignMessage {
	t.Helper()
	msg := &models.CampaignMessage{
		CampaignID:   campaignID,
		SubscriberID: subscriberID,
		Status:       status,
		CreatedAt:    createdAt,
	}
	if err := tx.Create(msg).Error; err != nil {
		t.Fatalf("create campaign message (subscriber %d): %v", subscriberID, err)
	}
	return msg
}

func campaignRetryDo(t *testing.T, o *okapi.TestServer, campaignID uint, query string) *httptest.ResponseRecorder {
	t.Helper()
	path := fmt.Sprintf("/workspaces/current/campaigns/%d/retry-failed", campaignID)
	if query != "" {
		path += "?" + query
	}
	req := httptest.NewRequest(http.MethodPost, path, nil)
	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, req)
	return rec
}

// campaignRetryStatus reads back a message row's status.
func campaignRetryStatus(t *testing.T, tx *gorm.DB, id uint) models.CampaignMessageStatus {
	t.Helper()
	var msg models.CampaignMessage
	if err := tx.First(&msg, id).Error; err != nil {
		t.Fatalf("reload campaign message %d: %v", id, err)
	}
	return msg.Status
}

func campaignRetryCount(t *testing.T, tx *gorm.DB, campaignID uint, status models.CampaignMessageStatus) int64 {
	t.Helper()
	var n int64
	if err := tx.Model(&models.CampaignMessage{}).Where("campaign_id = ? AND status = ?", campaignID, status).Count(&n).Error; err != nil {
		t.Fatalf("count %s messages: %v", status, err)
	}
	return n
}

// campaignRetryRetried unwraps the envelope's data.retried.
func campaignRetryRetried(t *testing.T, rec *httptest.ResponseRecorder) int64 {
	t.Helper()
	var envelope struct {
		Success bool `json:"success"`
		Data    struct {
			Retried int64 `json:"retried"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v (body %s)", err, rec.Body.String())
	}
	return envelope.Data.Retried
}

// recordingBatchEnqueuer captures the retry-failed action's batch ticks (the
// seam production leaves nil; a *worker.Producer satisfies the interface).
type recordingBatchEnqueuer struct {
	calls []uint
}

func (r *recordingBatchEnqueuer) EnqueueCampaignBatch(campaignID uint, _ time.Duration) error {
	r.calls = append(r.calls, campaignID)
	return nil
}

// base is a fixed fan-out time; failures selected by the default (no-since)
// call carry it or later.
var campaignRetryBase = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func TestCampaignRetryFailedRequeuesOnlyFailed(t *testing.T) {
	tx := campaignRetryDB(t)
	owner := campaignRetrySeedUser(t, tx, "retry-owner@example.com")
	campaign := campaignRetrySeedCampaign(t, tx, owner, 42, models.CampaignStatusSent)
	emails := []string{"a@example.com", "b@example.com", "c@example.com", "d@example.com", "e@example.com", "f@example.com"}
	for i, email := range emails {
		campaignRetrySeedSubscriber(t, tx, owner, 42, 100+uint(i), email)
	}
	failed1 := campaignRetrySeedMessage(t, tx, campaign.ID, 100, models.CampaignMsgFailed, campaignRetryBase)
	failed2 := campaignRetrySeedMessage(t, tx, campaign.ID, 101, models.CampaignMsgFailed, campaignRetryBase)
	sent := campaignRetrySeedMessage(t, tx, campaign.ID, 102, models.CampaignMsgSent, campaignRetryBase)
	pending := campaignRetrySeedMessage(t, tx, campaign.ID, 103, models.CampaignMsgPending, campaignRetryBase)
	queued := campaignRetrySeedMessage(t, tx, campaign.ID, 104, models.CampaignMsgQueued, campaignRetryBase)
	skipped := campaignRetrySeedMessage(t, tx, campaign.ID, 105, models.CampaignMsgSkipped, campaignRetryBase)

	h, o := campaignRetryServer(t, tx, owner, "")
	h.batchEnqueuer = &recordingBatchEnqueuer{}

	rec := campaignRetryDo(t, o, campaign.ID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("retry-failed = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	if retried := campaignRetryRetried(t, rec); retried != 2 {
		t.Errorf("retried = %d, want 2 (exactly the failed rows)", retried)
	}

	// Exactly the failed rows flipped to pending; every other status untouched.
	for _, id := range []uint{failed1.ID, failed2.ID} {
		if got := campaignRetryStatus(t, tx, id); got != models.CampaignMsgPending {
			t.Errorf("failed message %d status = %s, want pending", id, got)
		}
	}
	if got := campaignRetryStatus(t, tx, sent.ID); got != models.CampaignMsgSent {
		t.Errorf("sent message status = %s, want sent (never selected)", got)
	}
	if got := campaignRetryStatus(t, tx, pending.ID); got != models.CampaignMsgPending {
		t.Errorf("pending message status = %s, want pending (was already pending, never selected)", got)
	}
	if got := campaignRetryStatus(t, tx, queued.ID); got != models.CampaignMsgQueued {
		t.Errorf("queued message status = %s, want queued (never selected)", got)
	}
	if got := campaignRetryStatus(t, tx, skipped.ID); got != models.CampaignMsgSkipped {
		t.Errorf("skipped message status = %s, want skipped (never selected)", got)
	}

	// A completed campaign re-enters sending so the batch re-runs.
	var updated models.Campaign
	if err := tx.First(&updated, campaign.ID).Error; err != nil {
		t.Fatalf("reload campaign: %v", err)
	}
	if updated.Status != models.CampaignStatusSending {
		t.Errorf("campaign status = %s, want sending", updated.Status)
	}

	// Double-fire guard: the now-sending campaign refuses a second attempt
	// instead of re-kicking the batch.
	if rec := campaignRetryDo(t, o, campaign.ID, ""); rec.Code != http.StatusBadRequest {
		t.Errorf("second invocation on a sending campaign = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestCampaignRetryFailedSinceFilter(t *testing.T) {
	tx := campaignRetryDB(t)
	owner := campaignRetrySeedUser(t, tx, "since-owner@example.com")
	campaign := campaignRetrySeedCampaign(t, tx, owner, 42, models.CampaignStatusSent)
	campaignRetrySeedSubscriber(t, tx, owner, 42, 200, "old@example.com")
	campaignRetrySeedSubscriber(t, tx, owner, 42, 201, "new@example.com")

	oldMsg := campaignRetrySeedMessage(t, tx, campaign.ID, 200, models.CampaignMsgFailed, campaignRetryBase.Add(-time.Hour))
	newMsg := campaignRetrySeedMessage(t, tx, campaign.ID, 201, models.CampaignMsgFailed, campaignRetryBase.Add(time.Hour))

	h, o := campaignRetryServer(t, tx, owner, "")
	h.batchEnqueuer = &recordingBatchEnqueuer{}

	// Failures fanned out at/after the cutoff: the later row only; the cutoff
	// itself is inclusive.
	rec := campaignRetryDo(t, o, campaign.ID, "since="+campaignRetryBase.Format(time.RFC3339))
	if rec.Code != http.StatusOK {
		t.Fatalf("retry-failed (since) = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	if retried := campaignRetryRetried(t, rec); retried != 1 {
		t.Errorf("retried = %d, want 1 (only the row at/after the cutoff)", retried)
	}
	if got := campaignRetryStatus(t, tx, oldMsg.ID); got != models.CampaignMsgFailed {
		t.Errorf("pre-cutoff failed row status = %s, want failed (outside the window)", got)
	}
	if got := campaignRetryStatus(t, tx, newMsg.ID); got != models.CampaignMsgPending {
		t.Errorf("post-cutoff failed row status = %s, want pending", got)
	}
}

func TestCampaignRetryFailedSinceParsing(t *testing.T) {
	tx := campaignRetryDB(t)
	owner := campaignRetrySeedUser(t, tx, "since-parse-owner@example.com")

	// Date-only cutoffs parse the same way as the audit filters (a paused
	// campaign needs no producer, keeping this parse-check self-contained).
	campaign := campaignRetrySeedCampaign(t, tx, owner, 42, models.CampaignStatusPaused)
	campaignRetrySeedSubscriber(t, tx, owner, 42, 211, "date-only@example.com")
	campaignRetrySeedMessage(t, tx, campaign.ID, 211, models.CampaignMsgFailed, campaignRetryBase)

	_, o := campaignRetryServer(t, tx, owner, "")
	rec := campaignRetryDo(t, o, campaign.ID, "since=2026-12-01")
	if rec.Code != http.StatusOK {
		t.Fatalf("date-only since = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	if retried := campaignRetryRetried(t, rec); retried != 1 {
		t.Errorf("retried = %d, want 1 (the date-only cutoff includes the row)", retried)
	}

	// Malformed since is a 400 and re-queues nothing.
	other := campaignRetrySeedCampaign(t, tx, owner, 42, models.CampaignStatusPaused)
	campaignRetrySeedSubscriber(t, tx, owner, 42, 212, "bad-since@example.com")
	campaignRetrySeedMessage(t, tx, other.ID, 212, models.CampaignMsgFailed, campaignRetryBase)

	rec = campaignRetryDo(t, o, other.ID, "since=yesterday")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("invalid since = %d, want 400", rec.Code)
	}
	if got := campaignRetryCount(t, tx, other.ID, models.CampaignMsgPending); got != 0 {
		t.Errorf("pending rows = %d, want 0 (invalid since rejected before mutation)", got)
	}
}

func TestCampaignRetryFailedPausedStaysPaused(t *testing.T) {
	tx := campaignRetryDB(t)
	owner := campaignRetrySeedUser(t, tx, "paused-owner@example.com")
	campaign := campaignRetrySeedCampaign(t, tx, owner, 42, models.CampaignStatusPaused)
	campaignRetrySeedSubscriber(t, tx, owner, 42, 210, "paused@example.com")
	failed := campaignRetrySeedMessage(t, tx, campaign.ID, 210, models.CampaignMsgFailed, campaignRetryBase)

	// No producer wired: a paused campaign needs no batch tick (the rows go
	// out on the next Resume), so the action must not require one.
	_, o := campaignRetryServer(t, tx, owner, "")
	rec := campaignRetryDo(t, o, campaign.ID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("retry-failed (paused) = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	if retried := campaignRetryRetried(t, rec); retried != 1 {
		t.Errorf("retried = %d, want 1", retried)
	}
	if got := campaignRetryStatus(t, tx, failed.ID); got != models.CampaignMsgPending {
		t.Errorf("failed row status = %s, want pending", got)
	}

	var updated models.Campaign
	if err := tx.First(&updated, campaign.ID).Error; err != nil {
		t.Fatalf("reload campaign: %v", err)
	}
	if updated.Status != models.CampaignStatusPaused {
		t.Errorf("campaign status = %s, want paused (retry-failed never auto-resumes)", updated.Status)
	}
}

func TestCampaignRetryFailedDedupDoubleInvoke(t *testing.T) {
	tx := campaignRetryDB(t)
	owner := campaignRetrySeedUser(t, tx, "dedup-owner@example.com")
	campaign := campaignRetrySeedCampaign(t, tx, owner, 42, models.CampaignStatusPaused)
	campaignRetrySeedSubscriber(t, tx, owner, 42, 250, "once@example.com")
	failed := campaignRetrySeedMessage(t, tx, campaign.ID, 250, models.CampaignMsgFailed, campaignRetryBase)

	_, o := campaignRetryServer(t, tx, owner, "")

	rec := campaignRetryDo(t, o, campaign.ID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("first retry-failed = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	if retried := campaignRetryRetried(t, rec); retried != 1 {
		t.Fatalf("first invocation retried = %d, want 1", retried)
	}

	// The re-queue is one-shot per failure: the second invocation re-selects
	// nothing (the row left `failed`), so no second re-queue and no second
	// batch kick can arise from repeating the action. Exactly-once delivery
	// itself rests on the batch processor's pending→queued CAS, which only
	// one batch tick can win per row.
	rec = campaignRetryDo(t, o, campaign.ID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("second retry-failed = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	if retried := campaignRetryRetried(t, rec); retried != 0 {
		t.Errorf("second invocation retried = %d, want 0 (re-selection is one-shot)", retried)
	}
	if got := campaignRetryStatus(t, tx, failed.ID); got != models.CampaignMsgPending {
		t.Errorf("row status = %s, want pending (flipped exactly once)", got)
	}
}

func TestCampaignRetryFailedStatusGate(t *testing.T) {
	tx := campaignRetryDB(t)
	owner := campaignRetrySeedUser(t, tx, "gate-owner@example.com")
	campaignRetrySeedSubscriber(t, tx, owner, 42, 220, "gate@example.com")

	cases := []struct {
		status models.CampaignStatus
		want   int
	}{
		{models.CampaignStatusDraft, http.StatusBadRequest},
		{models.CampaignStatusScheduled, http.StatusBadRequest},
		{models.CampaignStatusSending, http.StatusBadRequest},
		{models.CampaignStatusCancelled, http.StatusBadRequest},
	}
	for _, tc := range cases {
		campaign := campaignRetrySeedCampaign(t, tx, owner, 42, tc.status)
		campaignRetrySeedMessage(t, tx, campaign.ID, 220, models.CampaignMsgFailed, campaignRetryBase)
		_, o := campaignRetryServer(t, tx, owner, "")
		if rec := campaignRetryDo(t, o, campaign.ID, ""); rec.Code != tc.want {
			t.Errorf("status %s: code = %d, want %d (body %s)", tc.status, rec.Code, tc.want, rec.Body.String())
		}
		if got := campaignRetryCount(t, tx, campaign.ID, models.CampaignMsgPending); got != 0 {
			t.Errorf("status %s: pending rows = %d, want 0 (gate rejected before any mutation)", tc.status, got)
		}
	}
}

func TestCampaignRetryFailedNonEditorRejected(t *testing.T) {
	tx := campaignRetryDB(t)
	owner := campaignRetrySeedUser(t, tx, "gate-role-owner@example.com")
	campaign := campaignRetrySeedCampaign(t, tx, owner, 42, models.CampaignStatusSent)
	campaignRetrySeedSubscriber(t, tx, owner, 42, 230, "viewer@example.com")
	failed := campaignRetrySeedMessage(t, tx, campaign.ID, 230, models.CampaignMsgFailed, campaignRetryBase)

	h, o := campaignRetryServer(t, tx, owner, "viewer")
	h.SetAuditLogger(audit.NewLogger(eventbus.New(repositories.NewEventRepository(tx))))

	rec := campaignRetryDo(t, o, campaign.ID, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer retry-failed = %d (body %s), want 403", rec.Code, rec.Body.String())
	}
	if got := campaignRetryStatus(t, tx, failed.ID); got != models.CampaignMsgFailed {
		t.Errorf("failed row status = %s, want failed (denied before mutation)", got)
	}

	var updated models.Campaign
	if err := tx.First(&updated, campaign.ID).Error; err != nil {
		t.Fatalf("reload campaign: %v", err)
	}
	if updated.Status != models.CampaignStatusSent {
		t.Errorf("campaign status = %s, want sent (denied before mutation)", updated.Status)
	}

	// A denied action writes no audit events (same posture as the bulk suite).
	var events int64
	if err := tx.Model(&models.Event{}).Where("type = ?", "campaign.retry_failed").Count(&events).Error; err != nil {
		t.Fatalf("count audit events: %v", err)
	}
	if events != 0 {
		t.Errorf("denied request wrote %d audit events, want 0", events)
	}
}

func TestCampaignRetryFailedAuditEvent(t *testing.T) {
	tx := campaignRetryDB(t)
	owner := campaignRetrySeedUser(t, tx, "audit-owner@example.com")
	campaign := campaignRetrySeedCampaign(t, tx, owner, 42, models.CampaignStatusSent)
	campaignRetrySeedSubscriber(t, tx, owner, 42, 240, "audit@example.com")
	campaignRetrySeedMessage(t, tx, campaign.ID, 240, models.CampaignMsgFailed, campaignRetryBase)

	h, o := campaignRetryServer(t, tx, owner, "editor")
	h.SetAuditLogger(audit.NewLogger(eventbus.New(repositories.NewEventRepository(tx))))
	h.batchEnqueuer = &recordingBatchEnqueuer{}

	rec := campaignRetryDo(t, o, campaign.ID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("retry-failed = %d (body %s), want 200", rec.Code, rec.Body.String())
	}

	var events []models.Event
	if err := tx.Where("type = ?", "campaign.retry_failed").Find(&events).Error; err != nil {
		t.Fatalf("load audit events: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("audit events = %d, want one campaign.retry_failed", len(events))
	}
	ev := events[0]
	if ev.Category != models.EventCategoryAudit {
		t.Errorf("event category = %s, want audit", ev.Category)
	}
	if ev.ActorID == nil || *ev.ActorID != owner {
		t.Errorf("event actor = %v, want %d", ev.ActorID, owner)
	}
	if ev.WorkspaceID == nil || *ev.WorkspaceID != 42 {
		t.Errorf("event workspace = %v, want 42", ev.WorkspaceID)
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(ev.Metadata), &meta); err != nil {
		t.Fatalf("decode event metadata %q: %v", ev.Metadata, err)
	}
	if meta["campaign_id"] != float64(campaign.ID) {
		t.Errorf("metadata campaign_id = %v, want %d", meta["campaign_id"], campaign.ID)
	}
	if meta["retried"] != float64(1) {
		t.Errorf("metadata retried = %v, want 1", meta["retried"])
	}
	if ev.Message == "" {
		t.Errorf("event message empty, want the outcome summary")
	}
}

func TestCampaignRetryFailedForeignScopeNotFound(t *testing.T) {
	tx := campaignRetryDB(t)
	owner := campaignRetrySeedUser(t, tx, "scope-owner@example.com")
	foreigner := campaignRetrySeedUser(t, tx, "scope-foreigner@example.com")

	campaign := campaignRetrySeedCampaign(t, tx, foreigner, 43, models.CampaignStatusSent)
	campaignRetrySeedSubscriber(t, tx, foreigner, 43, 260, "foreign@example.com")
	campaignRetrySeedMessage(t, tx, campaign.ID, 260, models.CampaignMsgFailed, campaignRetryBase)

	// The caller sits in workspace 42 as user `owner`; the foreign campaign
	// (workspace 43) and an unknown id are both 404, like any cross-tenant
	// lookup.
	_, o := campaignRetryServer(t, tx, owner, "")
	for _, id := range []uint{campaign.ID, campaign.ID + 999} {
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/workspaces/current/campaigns/%d/retry-failed", id), nil)
		rec := httptest.NewRecorder()
		o.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("campaign %d: code = %d, want 404 (body %s)", id, rec.Code, rec.Body.String())
		}
	}
	if got := campaignRetryCount(t, tx, campaign.ID, models.CampaignMsgPending); got != 0 {
		t.Errorf("pending rows = %d, want 0 (out-of-scope lookups mutate nothing)", got)
	}
}
