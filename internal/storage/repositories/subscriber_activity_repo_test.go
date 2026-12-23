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
	"testing"
	"time"

	"github.com/goposta/posta/internal/models"
	"gorm.io/gorm"
)

// The GAP-32 contact-activity read model joins email_events by the
// subscriber's email address and aggregates the unsubscribe reasons — SQL the
// in-process fake driver cannot execute, so it is pinned against real
// Postgres, skipped when TEST_DATABASE_DSN is unreachable (the
// subscriber_list_doi_repo_test.go arrangement).

func activityTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testDB(t)
	if err := db.AutoMigrate(
		&models.User{}, &models.Subscriber{}, &models.Email{}, &models.EmailEvent{},
		&models.Campaign{}, &models.CampaignMessage{},
		&models.SubscriberList{}, &models.SubscriberListUnsubscribe{},
	); err != nil {
		t.Skipf("skipping: cannot migrate activity schema: %v", err)
	}
	return db
}

func actSeedUser(t *testing.T, tx *gorm.DB, email string) uint {
	t.Helper()
	u := &models.User{Name: "act", Email: email, PasswordHash: "x"}
	if err := tx.Create(u).Error; err != nil {
		t.Fatalf("seed user %s: %v", email, err)
	}
	return u.ID
}

func actSeedSubscriber(t *testing.T, tx *gorm.DB, uid uint, ws *uint, email string) uint {
	t.Helper()
	sub := &models.Subscriber{UserID: uid, WorkspaceID: ws, Email: email, Status: models.SubscriberStatusSubscribed, SubscribedAt: &time.Time{}}
	*sub.SubscribedAt = time.Now()
	if err := tx.Create(sub).Error; err != nil {
		t.Fatalf("seed subscriber %s: %v", email, err)
	}
	return sub.ID
}

func actSeedEvent(t *testing.T, tx *gorm.DB, ws *uint, emailUUID, recipient, typ string, at time.Time, url, errMsg string) uint {
	t.Helper()
	ev := &models.EmailEvent{
		EmailUUID:   emailUUID,
		WorkspaceID: ws,
		Type:        typ,
		OccurredAt:  at,
		Recipient:   recipient,
		URL:         url,
		Error:       errMsg,
	}
	if err := tx.Create(ev).Error; err != nil {
		t.Fatalf("seed event %s/%s: %v", recipient, typ, err)
	}
	return ev.ID
}

func actSeedEmail(t *testing.T, tx *gorm.DB, uid uint, ws *uint, emailUUID string) uint {
	t.Helper()
	em := &models.Email{
		UUID:        emailUUID,
		UserID:      uid,
		WorkspaceID: ws,
		Sender:      "news@example.test",
		Recipients:  []string{"alice@test.local"},
		Subject:     "Act test",
	}
	if err := tx.Create(em).Error; err != nil {
		t.Fatalf("seed email %s: %v", emailUUID, err)
	}
	return em.ID
}

func actSeedCampaign(t *testing.T, tx *gorm.DB, uid uint, ws *uint) uint {
	t.Helper()
	c := &models.Campaign{
		UserID:      uid,
		Name:        "Act campaign",
		Subject:     "Act campaign",
		FromEmail:   "news@example.test",
		TemplateID:  1,
		ListID:      1,
		WorkspaceID: ws,
	}
	if err := tx.Create(c).Error; err != nil {
		t.Fatalf("seed campaign: %v", err)
	}
	return c.ID
}

func actSeedCampaignMessage(t *testing.T, tx *gorm.DB, campaignID, subscriberID, emailID uint) {
	t.Helper()
	cm := &models.CampaignMessage{CampaignID: campaignID, SubscriberID: subscriberID, EmailID: &emailID}
	if err := tx.Create(cm).Error; err != nil {
		t.Fatalf("seed campaign message: %v", err)
	}
}

func actSeedList(t *testing.T, tx *gorm.DB, uid uint, ws *uint, name string) uint {
	t.Helper()
	list := &models.SubscriberList{UserID: uid, WorkspaceID: ws, Name: name, Type: models.SubscriberListTypeStatic}
	if err := tx.Create(list).Error; err != nil {
		t.Fatalf("seed list %s: %v", name, err)
	}
	return list.ID
}

func actSeedUnsub(t *testing.T, tx *gorm.DB, listID, subscriberID uint, reason string, at time.Time) {
	t.Helper()
	row := &models.SubscriberListUnsubscribe{ListID: listID, SubscriberID: subscriberID, Reason: reason, UnsubscribedAt: at}
	if err := tx.Create(row).Error; err != nil {
		t.Fatalf("seed unsubscribe (list %d, sub %d): %v", listID, subscriberID, err)
	}
}

// actSeedTimeline seeds one subscriber's five lifecycle events (sent through
// bounced, newest last), one event for a different recipient in the same
// workspace, and one event for the same recipient in a foreign workspace. It
// returns the event types in strict newest-first order.
func actSeedTimeline(t *testing.T, tx *gorm.DB, uid uint, ws, foreignWS *uint, subscriberEmail string) []string {
	t.Helper()
	base := time.Now().UTC().Truncate(time.Second)
	campaignID := actSeedCampaign(t, tx, uid, ws)

	// The clicked event's message was dispatched by the campaign: the emails
	// row bridges email_events.email_uuid and campaign_messages.email_id.
	clickedUUID := "00000000-0000-0000-0000-0000000000c1"
	emailID := actSeedEmail(t, tx, uid, ws, clickedUUID)
	subID := uint(0)

	events := []struct {
		uuid      string
		typ       string
		at        time.Time
		url       string
		errMsg    string
		recipient string
		ws        *uint
	}{
		{"00000000-0000-0000-0000-0000000000a1", models.EmailEventSent, base.Add(-4 * time.Hour), "", "", subscriberEmail, ws},
		{"00000000-0000-0000-0000-0000000000a2", models.EmailEventDelivered, base.Add(-3 * time.Hour), "", "", subscriberEmail, ws},
		{"00000000-0000-0000-0000-0000000000a3", models.EmailEventOpened, base.Add(-2 * time.Hour), "", "", subscriberEmail, ws},
		{clickedUUID, models.EmailEventClicked, base.Add(-1 * time.Hour), "https://example.test/offer", "", subscriberEmail, ws},
		{"00000000-0000-0000-0000-0000000000a5", models.EmailEventBounced, base.Add(-30 * time.Minute), "", "mailbox unavailable", subscriberEmail, ws},
		// Noise that must never appear in the timeline:
		{"00000000-0000-0000-0000-0000000000a6", models.EmailEventOpened, base.Add(-20 * time.Minute), "", "", "bob@test.local", ws},
		{"00000000-0000-0000-0000-0000000000a7", models.EmailEventOpened, base.Add(-10 * time.Minute), "", "", subscriberEmail, foreignWS},
	}
	for _, e := range events {
		actSeedEvent(t, tx, e.ws, e.uuid, e.recipient, e.typ, e.at, e.url, e.errMsg)
	}

	// Resolve the seeded subscriber by email to link the campaign message.
	var sub models.Subscriber
	if err := tx.Where("email = ? AND workspace_id = ?", subscriberEmail, *ws).First(&sub).Error; err != nil {
		t.Fatalf("resolve seeded subscriber: %v", err)
	}
	subID = sub.ID
	actSeedCampaignMessage(t, tx, campaignID, subID, emailID)

	return []string{
		models.EmailEventBounced,
		models.EmailEventClicked,
		models.EmailEventOpened,
		models.EmailEventDelivered,
		models.EmailEventSent,
	}
}

func TestActivityPageJoinsCampaignAndOrdersNewestFirst(t *testing.T) {
	db := activityTestDB(t)
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })

	ws := uintPtr(7)
	foreignWS := uintPtr(8)
	uid := actSeedUser(t, tx, "act-owner-join@test.local")
	subID := actSeedSubscriber(t, tx, uid, ws, "alice@test.local")
	wantOrder := actSeedTimeline(t, tx, uid, ws, foreignWS, "alice@test.local")

	items, total, err := NewSubscriberActivityRepository(tx).ActivityPage(
		ResourceScope{UserID: uid, WorkspaceID: ws}, subID, 10, 0)
	if err != nil {
		t.Fatalf("ActivityPage: %v", err)
	}
	if total != 5 || len(items) != 5 {
		t.Fatalf("timeline = %d rows (total %d), want 5/5 — same-workspace other-recipient and foreign-workspace same-recipient events must be excluded", len(items), total)
	}
	for i, want := range wantOrder {
		if items[i].Type != want {
			t.Errorf("items[%d].type = %q, want %q (newest first)", i, items[i].Type, want)
		}
		if items[i].EmailUUID == "" {
			t.Errorf("items[%d] carries no message reference (email_uuid)", i)
		}
	}

	// The clicked row carries its URL and, through the emails + campaign_messages
	// join, the campaign reference; the other rows have no campaign.
	clicked := items[1]
	if clicked.URL != "https://example.test/offer" {
		t.Errorf("clicked URL = %q, want the tracked destination", clicked.URL)
	}
	if clicked.CampaignID == nil || *clicked.CampaignID == 0 || clicked.CampaignName != "Act campaign" {
		t.Errorf("clicked campaign = %v/%q, want the seeded campaign", clicked.CampaignID, clicked.CampaignName)
	}
	if items[0].CampaignID != nil {
		t.Errorf("bounced campaign = %v, want none (message was not a campaign send)", items[0].CampaignID)
	}
	if items[0].Detail != "mailbox unavailable" {
		t.Errorf("bounce detail = %q, want the failure reason", items[0].Detail)
	}
}

func TestActivityPagePaginatesNewestFirst(t *testing.T) {
	db := activityTestDB(t)
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })

	ws := uintPtr(7)
	foreignWS := uintPtr(8)
	uid := actSeedUser(t, tx, "act-owner-page@test.local")
	subID := actSeedSubscriber(t, tx, uid, ws, "alice@test.local")
	actSeedTimeline(t, tx, uid, ws, foreignWS, "alice@test.local")
	repo := NewSubscriberActivityRepository(tx)

	page0, total, err := repo.ActivityPage(ResourceScope{UserID: uid, WorkspaceID: ws}, subID, 2, 0)
	if err != nil {
		t.Fatalf("page 0: %v", err)
	}
	if total != 5 || len(page0) != 2 || page0[0].Type != models.EmailEventBounced || page0[1].Type != models.EmailEventClicked {
		t.Fatalf("page 0 = %v (total %d), want [bounced clicked]", pageTypes(page0), total)
	}

	page1, total, err := repo.ActivityPage(ResourceScope{UserID: uid, WorkspaceID: ws}, subID, 2, 2)
	if err != nil {
		t.Fatalf("page 1: %v", err)
	}
	if total != 5 || len(page1) != 2 || page1[0].Type != models.EmailEventOpened || page1[1].Type != models.EmailEventDelivered {
		t.Fatalf("page 1 = %v (total %d), want [opened delivered]", pageTypes(page1), total)
	}

	beyond, _, err := repo.ActivityPage(ResourceScope{UserID: uid, WorkspaceID: ws}, subID, 2, 8)
	if err != nil || len(beyond) != 0 {
		t.Fatalf("beyond-last page = %v (err %v), want empty", beyond, err)
	}
}

func pageTypes(items []SubscriberActivityItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Type)
	}
	return out
}

func TestActivityPageScopesForeignSubscriberAndNilWorkspace(t *testing.T) {
	db := activityTestDB(t)
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })

	ws := uintPtr(7)
	foreignWS := uintPtr(8)
	uid := actSeedUser(t, tx, "act-owner-scope@test.local")
	subID := actSeedSubscriber(t, tx, uid, ws, "alice@test.local")
	foreignSubID := actSeedSubscriber(t, tx, uid, foreignWS, "alice@test.local")
	actSeedTimeline(t, tx, uid, ws, foreignWS, "alice@test.local")
	repo := NewSubscriberActivityRepository(tx)

	// A foreign-workspace subscriber ID is indistinguishable from an unknown
	// one: the scoped resolution must not leak the ws8 row to a ws7 caller.
	if _, _, err := repo.ActivityPage(ResourceScope{UserID: uid, WorkspaceID: ws}, foreignSubID, 10, 0); !errors.Is(err, ErrActivitySubscriberNotFound) {
		t.Fatalf("foreign subscriber err = %v, want ErrActivitySubscriberNotFound", err)
	}
	if _, _, err := repo.ActivityPage(ResourceScope{UserID: uid}, subID, 10, 0); !errors.Is(err, ErrActivitySubscriberNotFound) {
		t.Fatalf("nil-workspace scope err = %v, want ErrActivitySubscriberNotFound (matching nothing)", err)
	}
}

func TestUnsubscribeReasonReportAggregatesWorkspaceListAndEmptyReason(t *testing.T) {
	db := activityTestDB(t)
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })

	ws := uintPtr(7)
	foreignWS := uintPtr(8)
	uid := actSeedUser(t, tx, "reason-owner@test.local")
	alice := actSeedSubscriber(t, tx, uid, ws, "alice@test.local")
	bob := actSeedSubscriber(t, tx, uid, ws, "bob@test.local")
	carol := actSeedSubscriber(t, tx, uid, ws, "carol@test.local")
	foreignSub := actSeedSubscriber(t, tx, uid, foreignWS, "dave@test.local")

	alpha := actSeedList(t, tx, uid, ws, "Alpha")
	beta := actSeedList(t, tx, uid, ws, "Beta")
	foreignList := actSeedList(t, tx, uid, foreignWS, "Foreign")

	at := time.Now().UTC()
	actSeedUnsub(t, tx, alpha, alice, "too_frequent", at)
	actSeedUnsub(t, tx, alpha, bob, "too_frequent", at)
	actSeedUnsub(t, tx, alpha, carol, "", at) // no reason captured
	actSeedUnsub(t, tx, beta, alice, "no_longer_relevant", at)
	actSeedUnsub(t, tx, foreignList, foreignSub, "too_frequent", at) // foreign workspace
	repo := NewSubscriberActivityRepository(tx)
	scope := ResourceScope{UserID: uid, WorkspaceID: ws}

	report, err := repo.UnsubscribeReasonReport(scope, 0)
	if err != nil {
		t.Fatalf("workspace report: %v", err)
	}
	wantReasons := []UnsubscribeReasonCount{
		{Reason: "too_frequent", Count: 2},
		{Reason: "", Count: 1},
		{Reason: "no_longer_relevant", Count: 1},
	}
	if len(report.Reasons) != len(wantReasons) {
		t.Fatalf("workspace reasons = %v, want %v", report.Reasons, wantReasons)
	}
	for i, w := range wantReasons {
		if report.Reasons[i] != w {
			t.Errorf("workspace reasons[%d] = %+v, want %+v (count DESC, reason ASC)", i, report.Reasons[i], w)
		}
	}
	wantByList := []UnsubscribeListReasonCount{
		{ListID: alpha, ListName: "Alpha", Reason: "too_frequent", Count: 2},
		{ListID: alpha, ListName: "Alpha", Reason: "", Count: 1},
		{ListID: beta, ListName: "Beta", Reason: "no_longer_relevant", Count: 1},
	}
	if len(report.ByList) != len(wantByList) {
		t.Fatalf("by-list rows = %v, want %v", report.ByList, wantByList)
	}
	for i, w := range wantByList {
		if report.ByList[i] != w {
			t.Errorf("by-list rows[%d] = %+v, want %+v", i, report.ByList[i], w)
		}
	}

	// The list-scoped report narrows to that list and omits the breakdown.
	listReport, err := repo.UnsubscribeReasonReport(scope, alpha)
	if err != nil {
		t.Fatalf("list report: %v", err)
	}
	if len(listReport.Reasons) != 2 || listReport.Reasons[0] != wantReasons[0] || listReport.Reasons[1] != wantReasons[1] {
		t.Fatalf("list reasons = %v, want %v", listReport.Reasons, wantReasons[:2])
	}
	if len(listReport.ByList) != 0 {
		t.Fatalf("list report by-list = %v, want empty (redundant for a named list)", listReport.ByList)
	}

	// A foreign list ID is a not-found, not a cross-workspace aggregate.
	if _, err := repo.UnsubscribeReasonReport(scope, foreignList); !errors.Is(err, ErrReasonListNotFound) {
		t.Fatalf("foreign list err = %v, want ErrReasonListNotFound", err)
	}

	// A scope without a workspace matches nothing rather than legacy rows.
	empty, err := repo.UnsubscribeReasonReport(ResourceScope{UserID: uid}, 0)
	if err != nil || len(empty.Reasons) != 0 || len(empty.ByList) != 0 {
		t.Fatalf("nil-workspace report = %+v (err %v), want an empty report", empty, err)
	}
}
