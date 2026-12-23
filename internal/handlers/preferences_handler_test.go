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
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package handlers

import (
	"database/sql/driver"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/tracking"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
)

// The RF-F073 preference-center handler tests run on the automation harness's
// fake database/sql driver (autoHState), like the RF-F075 double-opt-in
// tests. The pages are served through the real okapi stack and the toggles
// go through the REAL suppression layer — SuppressMember/UnsuppressMember —
// so an asserted state change here is the same write the campaign audience
// resolution gates on (worker/campaign_processor.go SuppressedSubscriberIDs
// reads subscriber_list_unsubscribes; static-list audiences read
// subscriber_list_members with status confirmed).

const prefsTestHMACKey = "prefs-handler-test-hmac-key"

// ---------- server + fixtures ----------

func newPrefsServer(t *testing.T, state *autoHState) (*okapi.TestServer, *doiMailerStub, *tracking.Service, *repositories.SubscriberListRepository) {
	t.Helper()
	gdb := autoGorm(t, state)
	subRepo := repositories.NewSubscriberRepository(gdb)
	listRepo := repositories.NewSubscriberListRepository(gdb)
	mailer := &doiMailerStub{}
	svc := tracking.NewService(nil, "http://prefs.test/", []byte(prefsTestHMACKey))

	trackingH := NewTrackingHandler(nil, nil, nil, subRepo, listRepo, nil, nil, svc, nil)
	trackingH.SetDOIConfirmation(mailer, svc, "prefs@test.example")

	o := okapi.NewTestServer(t)
	pub := o.Group("/t")
	pub.Get("/prefs/{token}", okapi.H(trackingH.PreferencesPage))
	pub.Post("/prefs/{token}/list/{list_id:int}/optout", okapi.H(trackingH.PreferencesOptOut))
	pub.Post("/prefs/{token}/list/{list_id:int}/optin", okapi.H(trackingH.PreferencesOptIn))
	pub.Post("/prefs/{token}/language", okapi.H(trackingH.PreferencesLanguage))
	return o, mailer, svc, listRepo
}

func prefsSeedList(t *testing.T, state *autoHState, id uint, name string, doubleOptIn bool) {
	t.Helper()
	autoHSeed(t, state, "subscriber_lists", map[string]any{
		"id": id, "user_id": uint(7), "workspace_id": uint(3),
		"name": name, "type": "static", "double_opt_in": doubleOptIn,
	})
}

func prefsSeedSubscriber(t *testing.T, state *autoHState, id uint, email string) {
	t.Helper()
	autoHSeed(t, state, "subscribers", map[string]any{
		"id": id, "user_id": uint(7), "workspace_id": uint(3),
		"email": email, "status": string(models.SubscriberStatusSubscribed),
	})
}

func prefsSeedMember(t *testing.T, state *autoHState, subscriberID uint) {
	t.Helper()
	autoHSeed(t, state, "subscriber_list_members", map[string]any{
		"list_id": uint(5), "subscriber_id": subscriberID,
		"status": string(models.MemberStatusConfirmed),
	})
}

func prefsSeedSuppression(t *testing.T, state *autoHState, listID, subscriberID uint) {
	t.Helper()
	autoHSeed(t, state, "subscriber_list_unsubscribes", map[string]any{
		"list_id": listID, "subscriber_id": subscriberID,
		"reason": "seeded", "unsubscribed_at": autoTestTime,
	})
}

// prefsSuppressionRows returns the list-scoped opt-out rows for one
// (list, subscriber) pair as column maps.
func prefsSuppressionRows(t *testing.T, state *autoHState, listID, subscriberID uint) []map[string]driver.Value {
	t.Helper()
	state.mu.Lock()
	defer state.mu.Unlock()
	table := state.tables["subscriber_list_unsubscribes"]
	listIdx, subIdx := -1, -1
	for i, c := range autoHColumns["subscriber_list_unsubscribes"] {
		switch c {
		case "list_id":
			listIdx = i
		case "subscriber_id":
			subIdx = i
		}
	}
	var out []map[string]driver.Value
	for _, row := range table.rows {
		if row[listIdx] == int64(listID) && row[subIdx] == int64(subscriberID) {
			m := make(map[string]driver.Value, len(row))
			for i, c := range autoHColumns["subscriber_list_unsubscribes"] {
				m[c] = row[i]
			}
			out = append(out, m)
		}
	}
	return out
}

func prefsSubscriberLanguage(t *testing.T, state *autoHState, subscriberID uint) string {
	t.Helper()
	state.mu.Lock()
	defer state.mu.Unlock()
	table := state.tables["subscribers"]
	idIdx, langIdx := -1, -1
	for i, c := range autoHColumns["subscribers"] {
		switch c {
		case "id":
			idIdx = i
		case "language":
			langIdx = i
		}
	}
	for _, row := range table.rows {
		if row[idIdx] == int64(subscriberID) {
			if row[langIdx] == nil {
				return ""
			}
			if s, ok := row[langIdx].(string); ok {
				return s
			}
			return ""
		}
	}
	t.Fatalf("no subscriber row %d", subscriberID)
	return ""
}

func prefsGet(t *testing.T, o *okapi.TestServer, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func prefsFormPost(t *testing.T, o *okapi.TestServer, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, req)
	return rec
}

// ---------- the page ----------

func TestPreferencesPageShowsRelatedListsOnly(t *testing.T) {
	state := newAutoHState()
	o, _, svc, _ := newPrefsServer(t, state)
	prefsSeedList(t, state, 5, "Newsletter", false)
	prefsSeedList(t, state, 6, "Promotions", false)
	prefsSeedList(t, state, 7, "Never Touched", false)
	prefsSeedSubscriber(t, state, 42, "reader@example.com")
	prefsSeedMember(t, state, 42)
	prefsSeedSuppression(t, state, 6, 42)

	rec := prefsGet(t, o, "/t/prefs/"+svc.SignPreferencesToken(42, time.Hour))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Manage your subscriptions", "reader@example.com",
		"Newsletter", "Subscribed", "Unsubscribe",
		"Promotions", "Not subscribed", "Subscribe again",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("page missing %q", want)
		}
	}
	// A list with neither a membership nor an opt-out is not the recipient's
	// business: the preference center toggles existing relationships only.
	if strings.Contains(body, "Never Touched") {
		t.Fatal("page must not list lists the recipient has no relationship with")
	}
}

func TestPreferencesPageCSPMatchesHardenedHostedPages(t *testing.T) {
	state := newAutoHState()
	o, _, svc, _ := newPrefsServer(t, state)
	prefsSeedSubscriber(t, state, 42, "reader@example.com")

	rec := prefsGet(t, o, "/t/prefs/"+svc.SignPreferencesToken(42, time.Hour))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	// The /t/v web-view hardening, with the single documented divergence:
	// form-action 'self' because the toggles POST back to this page. No
	// script, frame, connection or external style is permitted.
	wantCSP := "default-src 'none'; img-src https: http: data:; style-src 'unsafe-inline' https:; font-src https: data:; base-uri 'none'; form-action 'self'"
	if got := rec.Header().Get("Content-Security-Policy"); got != wantCSP {
		t.Fatalf("Content-Security-Policy = %q, want %q", got, wantCSP)
	}
	if got := rec.Header().Get("X-Robots-Tag"); got != "noindex, nofollow" {
		t.Fatalf("X-Robots-Tag = %q, want %q", got, "noindex, nofollow")
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q, want %q", got, "no-referrer")
	}
}

func TestPreferencesPageInvalidTokenRendersNotFound(t *testing.T) {
	state := newAutoHState()
	o, _, svc, _ := newPrefsServer(t, state)
	prefsSeedSubscriber(t, state, 42, "reader@example.com")

	badTokens := []string{
		"garbage",
		"no-separator",
		// Wrong token kinds must not open the preference center.
		svc.SignUnsubscribeToken(1),
		svc.SignTxUnsubscribeToken(1),
		svc.SignWebViewToken("some-uuid", time.Hour),
		svc.SignDOIConfirmToken(1, 2, time.Hour),
		// A validly signed token for a recipient that does not exist.
		svc.SignPreferencesToken(999, time.Hour),
	}
	for _, token := range badTokens {
		rec := prefsGet(t, o, "/t/prefs/"+token)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("token %q: status = %d, want 404", token, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "invalid or has expired") {
			t.Fatalf("token %q: body must render the not-found notice, got %s", token, rec.Body.String())
		}
	}
}

func TestPreferencesPageExpiredTokenRendersNotFound(t *testing.T) {
	state := newAutoHState()
	o, _, svc, _ := newPrefsServer(t, state)
	prefsSeedSubscriber(t, state, 42, "reader@example.com")

	rec := prefsGet(t, o, "/t/prefs/"+svc.SignPreferencesToken(42, -time.Minute))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for an expired token", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "invalid or has expired") {
		t.Fatalf("body must render the not-found notice, got %s", rec.Body.String())
	}
}

// ---------- opt-out ----------

func TestPreferencesOptOutRemovesMembershipAndRecordsSuppression(t *testing.T) {
	state := newAutoHState()
	o, _, svc, listRepo := newPrefsServer(t, state)
	prefsSeedList(t, state, 5, "Newsletter", false)
	prefsSeedSubscriber(t, state, 42, "reader@example.com")
	prefsSeedMember(t, state, 42)
	token := svc.SignPreferencesToken(42, time.Hour)

	rec := prefsFormPost(t, o, "/t/prefs/"+token+"/list/5/optout", url.Values{})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 (body %s)", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "/t/prefs/"+token+"?done=1" {
		t.Fatalf("Location = %q, want the preference page with the done flag", loc)
	}

	// SuppressMember's two writes, asserted on the stored rows: the opt-out
	// record exists and the membership row is gone — exactly the state the
	// campaign audience resolution reads (SuppressedSubscriberIDs over
	// subscriber_list_unsubscribes; confirmed members over
	// subscriber_list_members).
	if rows := doiMemberRows(t, state, 5, 42); len(rows) != 0 {
		t.Fatalf("membership rows after opt-out = %d, want 0", len(rows))
	}
	supp := prefsSuppressionRows(t, state, 5, 42)
	if len(supp) != 1 {
		t.Fatalf("suppression rows after opt-out = %d, want 1", len(supp))
	}
	if reason, _ := supp[0]["reason"].(string); reason != "preference_center" {
		t.Fatalf("suppression reason = %q, want %q", reason, "preference_center")
	}
	if listRepo.IsMember(5, 42) {
		t.Fatal("IsMember must be false after the opt-out")
	}
	if !listRepo.IsSuppressed(5, 42) {
		t.Fatal("IsSuppressed must be true after the opt-out")
	}

	// Redirecting back shows the list as off with the confirmation band.
	page := prefsGet(t, o, "/t/prefs/"+token+"?done=1")
	if page.Code != http.StatusOK {
		t.Fatalf("page status = %d, want 200", page.Code)
	}
	body := page.Body.String()
	for _, want := range []string{"Your preferences have been updated.", "Newsletter", "Not subscribed", "Subscribe again"} {
		if !strings.Contains(body, want) {
			t.Fatalf("page missing %q", want)
		}
	}
	if strings.Contains(body, ">Subscribed<") {
		t.Fatal("the opted-out list must not render as subscribed")
	}
}

// TestPreferencesOptOutReflectsInCampaignEligibility pins the eligibility
// semantics end to end: after the opt-out the recipient is absent from the
// list's confirmed-member audience source and present in the suppression set
// the campaign processor filters audiences by.
func TestPreferencesOptOutReflectsInCampaignEligibility(t *testing.T) {
	state := newAutoHState()
	o, _, svc, listRepo := newPrefsServer(t, state)
	prefsSeedList(t, state, 5, "Newsletter", false)
	prefsSeedSubscriber(t, state, 42, "one@example.com")
	prefsSeedSubscriber(t, state, 43, "two@example.com")
	prefsSeedMember(t, state, 42)
	prefsSeedMember(t, state, 43)
	token := svc.SignPreferencesToken(42, time.Hour)

	if rec := prefsFormPost(t, o, "/t/prefs/"+token+"/list/5/optout", url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}

	// The suppressed set (the exact table the campaign processor's
	// SuppressedSubscriberIDs reads at send time) now contains recipient 42
	// and not 43.
	if !listRepo.IsSuppressed(5, 42) {
		t.Fatal("recipient 42 must be suppressed on list 5 after the opt-out")
	}
	if listRepo.IsSuppressed(5, 43) {
		t.Fatal("recipient 43 must not be affected by recipient 42's opt-out")
	}
	// The static-list audience source (ListConfirmedMembers reads
	// subscriber_list_members with status confirmed) no longer holds 42.
	if listRepo.IsMember(5, 42) {
		t.Fatal("recipient 42 must have no membership row after the opt-out")
	}
	if !listRepo.IsMember(5, 43) {
		t.Fatal("recipient 43 keeps their membership")
	}
	if rows := doiMemberRows(t, state, 5, 43); len(rows) != 1 {
		t.Fatalf("recipient 43 membership rows = %d, want 1", len(rows))
	}
	if rows := doiMemberRows(t, state, 5, 42); len(rows) != 0 {
		t.Fatalf("recipient 42 membership rows = %d, want 0", len(rows))
	}
}

// ---------- opt-in ----------

func TestPreferencesOptInRestoresMembershipAfterOptOut(t *testing.T) {
	state := newAutoHState()
	o, mailer, svc, listRepo := newPrefsServer(t, state)
	prefsSeedList(t, state, 5, "Newsletter", false)
	prefsSeedSubscriber(t, state, 42, "reader@example.com")
	prefsSeedSuppression(t, state, 5, 42)
	token := svc.SignPreferencesToken(42, time.Hour)

	rec := prefsFormPost(t, o, "/t/prefs/"+token+"/list/5/optin", url.Values{})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 (body %s)", rec.Code, rec.Body.String())
	}

	// UnsuppressMember removed the opt-out; the membership is back confirmed
	// (static, non-DOI list) — eligible again for campaigns.
	if rows := prefsSuppressionRows(t, state, 5, 42); len(rows) != 0 {
		t.Fatalf("suppression rows after opt-in = %d, want 0", len(rows))
	}
	memberRows := doiMemberRows(t, state, 5, 42)
	if len(memberRows) != 1 {
		t.Fatalf("membership rows after opt-in = %d, want 1", len(memberRows))
	}
	if status, _ := memberRows[0]["status"].(string); status != string(models.MemberStatusConfirmed) {
		t.Fatalf("restored membership status = %q, want %q", status, string(models.MemberStatusConfirmed))
	}
	if !listRepo.IsMember(5, 42) || listRepo.IsSuppressed(5, 42) {
		t.Fatal("after opt-in the recipient is a member and not suppressed")
	}
	if mailer.count() != 0 {
		t.Fatal("a non-DOI opt-in must not send a confirmation email")
	}

	body := prefsGet(t, o, "/t/prefs/"+token).Body.String()
	if !strings.Contains(body, "Subscribed") || strings.Contains(body, "Not subscribed") {
		t.Fatal("the page must show the list as subscribed again")
	}
}

func TestPreferencesOptInOnDOIListStartsPendingAndSendsConfirmation(t *testing.T) {
	state := newAutoHState()
	o, mailer, svc, _ := newPrefsServer(t, state)
	prefsSeedList(t, state, 5, "Newsletter", true)
	prefsSeedSubscriber(t, state, 42, "reader@example.com")
	prefsSeedSuppression(t, state, 5, 42)
	token := svc.SignPreferencesToken(42, time.Hour)

	if rec := prefsFormPost(t, o, "/t/prefs/"+token+"/list/5/optin", url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}

	// RF-F075 re-consent semantics: the prior opt-out was an explicit
	// withdrawal, so the re-join is pending until the emailed token is
	// redeemed — the membership is NOT campaign-eligible yet.
	memberRows := doiMemberRows(t, state, 5, 42)
	if len(memberRows) != 1 {
		t.Fatalf("membership rows after DOI opt-in = %d, want 1", len(memberRows))
	}
	if status, _ := memberRows[0]["status"].(string); status != string(models.MemberStatusPending) {
		t.Fatalf("DOI re-join status = %q, want %q", status, string(models.MemberStatusPending))
	}
	if mailer.count() != 1 {
		t.Fatalf("confirmation emails sent = %d, want 1", mailer.count())
	}
	if sent := mailer.last(); sent == nil || len(sent.To) != 1 || sent.To[0] != "reader@example.com" {
		t.Fatalf("confirmation email recipients = %v, want [reader@example.com]", sent.To)
	}
}

func TestPreferencesOptInWithoutPriorOptOutIsRejected(t *testing.T) {
	state := newAutoHState()
	o, _, svc, _ := newPrefsServer(t, state)
	prefsSeedList(t, state, 5, "Newsletter", false)
	prefsSeedList(t, state, 6, "Other List", false)
	prefsSeedSubscriber(t, state, 42, "reader@example.com")
	prefsSeedMember(t, state, 42)
	token := svc.SignPreferencesToken(42, time.Hour)

	// Opt-in to a list the recipient never touched: no consent path runs
	// from the preference center, so this is a 404 and nothing is written.
	rec := prefsFormPost(t, o, "/t/prefs/"+token+"/list/6/optin", url.Values{})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for a self-subscribe attempt", rec.Code)
	}
	if rows := doiMemberRows(t, state, 6, 42); len(rows) != 0 {
		t.Fatalf("membership rows created = %d, want 0", len(rows))
	}
	if rows := prefsSuppressionRows(t, state, 6, 42); len(rows) != 0 {
		t.Fatalf("suppression rows created = %d, want 0", len(rows))
	}

	// Opt-in on the list they are still a member of (no opt-out to reverse):
	// rejected as well, and the existing membership is not duplicated.
	rec = prefsFormPost(t, o, "/t/prefs/"+token+"/list/5/optin", url.Values{})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 without a prior opt-out", rec.Code)
	}
	if rows := doiMemberRows(t, state, 5, 42); len(rows) != 1 {
		t.Fatalf("membership rows after rejected opt-in = %d, want the original 1", len(rows))
	}
}

// ---------- scope ----------

// TestPreferencesToggleScopeLimitedToTokenRecipient is the token-scope
// guarantee end to end: the token names recipient 42, so every toggle under
// it acts on recipient 42 only. Recipient 43's memberships and suppressions
// are unreachable from recipient 42's preference center.
func TestPreferencesToggleScopeLimitedToTokenRecipient(t *testing.T) {
	state := newAutoHState()
	o, _, svc, listRepo := newPrefsServer(t, state)
	prefsSeedList(t, state, 5, "Newsletter", false)
	prefsSeedSubscriber(t, state, 42, "one@example.com")
	prefsSeedSubscriber(t, state, 43, "two@example.com")
	prefsSeedMember(t, state, 42)
	prefsSeedMember(t, state, 43)
	token := svc.SignPreferencesToken(42, time.Hour)

	if rec := prefsFormPost(t, o, "/t/prefs/"+token+"/list/5/optout", url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}

	if len(prefsSuppressionRows(t, state, 5, 43)) != 0 {
		t.Fatal("recipient 43 must have no suppression row from recipient 42's toggle")
	}
	if rows := doiMemberRows(t, state, 5, 43); len(rows) != 1 {
		t.Fatalf("recipient 43 membership rows = %d, want 1", len(rows))
	}
	if listRepo.IsSuppressed(5, 43) || !listRepo.IsMember(5, 43) {
		t.Fatal("recipient 43's membership state must be untouched")
	}
	// And the page itself shows only recipient 42's relationships: 43's
	// membership on the same list does not leak into 42's view.
	body := prefsGet(t, o, "/t/prefs/"+token).Body.String()
	if !strings.Contains(body, "one@example.com") || strings.Contains(body, "two@example.com") {
		t.Fatal("the page must render only the token recipient's address")
	}
}

func TestPreferencesToggleRejectsForeignWorkspaceList(t *testing.T) {
	state := newAutoHState()
	o, _, svc, _ := newPrefsServer(t, state)
	prefsSeedSubscriber(t, state, 42, "reader@example.com")
	// A list in another workspace (user 8, workspace 9).
	autoHSeed(t, state, "subscriber_lists", map[string]any{
		"id": 9, "user_id": uint(8), "workspace_id": uint(9),
		"name": "Foreign", "type": "static", "double_opt_in": false,
	})
	token := svc.SignPreferencesToken(42, time.Hour)

	rec := prefsFormPost(t, o, "/t/prefs/"+token+"/list/9/optout", url.Values{})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for a list outside the recipient's workspace", rec.Code)
	}
	if rows := prefsSuppressionRows(t, state, 9, 42); len(rows) != 0 {
		t.Fatalf("suppression rows written = %d, want 0", len(rows))
	}
}

// ---------- language ----------

func TestPreferencesLanguageToggle(t *testing.T) {
	state := newAutoHState()
	o, _, svc, _ := newPrefsServer(t, state)
	prefsSeedSubscriber(t, state, 42, "reader@example.com")
	token := svc.SignPreferencesToken(42, time.Hour)

	rec := prefsFormPost(t, o, "/t/prefs/"+token+"/language", url.Values{"language": {"de"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 (body %s)", rec.Code, rec.Body.String())
	}
	if got := prefsSubscriberLanguage(t, state, 42); got != "de" {
		t.Fatalf("saved language = %q, want %q", got, "de")
	}

	// The page reflects the saved preference in the input.
	body := prefsGet(t, o, "/t/prefs/"+token).Body.String()
	if !strings.Contains(body, `value="de"`) {
		t.Fatal("the language input must carry the saved value")
	}

	// Whitespace is trimmed before saving.
	if rec := prefsFormPost(t, o, "/t/prefs/"+token+"/language", url.Values{"language": {"  fr  "}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if got := prefsSubscriberLanguage(t, state, 42); got != "fr" {
		t.Fatalf("saved language = %q, want %q", got, "fr")
	}

	// Longer than the varchar(10) column is a bad request, not a silent
	// truncation, and the stored value is unchanged.
	long := strings.Repeat("x", 11)
	rec = prefsFormPost(t, o, "/t/prefs/"+token+"/language", url.Values{"language": {long}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for an over-long language", rec.Code)
	}
	if got := prefsSubscriberLanguage(t, state, 42); got != "fr" {
		t.Fatalf("saved language after rejected save = %q, want %q", got, "fr")
	}
}
