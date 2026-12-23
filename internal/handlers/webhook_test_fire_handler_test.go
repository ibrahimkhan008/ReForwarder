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
// along with this program. If not, see <https://www.gnu.org/licenses/>.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/goposta/posta/internal/config"
	"github.com/goposta/posta/internal/middlewares"
	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/audit"
	"github.com/goposta/posta/internal/services/eventbus"
	"github.com/goposta/posta/internal/services/webhook"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
)

// GAP-18 residual handler tests for POST /webhooks/{id}/test. The arrangement
// follows webhook_replay_handler_test.go: the handler runs through the real
// okapi stack (JWT + workspace binding) against a fake database/sql driver.
// Unlike the replay tests, the dispatcher's delivery writes here run on that
// same fake driver too, so the history-visible criterion — the test fire
// landing in webhook_deliveries as a distinguishable synthetic event — is
// asserted on the state itself. The endpoint URL is the replay fixture's
// loopback address, which the dispatcher's static SSRF gate deterministically
// refuses, so the test fire exercises the real guarded path with no network.

func newTestFireServer(t *testing.T, state *wrState) *okapi.TestServer {
	t.Helper()
	gdb := wrGorm(t, state)
	dispatcher := webhook.NewDispatcher(repositories.NewWebhookRepository(gdb))
	dispatcher.SetDeliveryRepo(repositories.NewWebhookDeliveryRepository(gdb))
	dispatcher.SetAttemptRepo(repositories.NewWebhookDeliveryAttemptRepository(gdb))
	h := NewWebhookTestFireHandler(
		repositories.NewWebhookRepository(gdb),
		dispatcher,
		audit.NewLogger(eventbus.New(repositories.NewEventRepository(gdb))),
	)
	o := okapi.NewTestServer(t)
	g := o.Group("/workspaces/current",
		middlewares.Authenticate(middlewares.JWTAuth(&config.Config{JWTSecret: logsTestJWTSecret}), nil, nil, nil),
		testWorkspaceBinding,
	)
	g.Post("/webhooks/{id:int}/test", okapi.H(h.Test))
	return o
}

func doTestFireReq(t *testing.T, o *okapi.TestServer, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+logsTestJWT(t, "user"))
	req.Header.Set("X-Test-Workspace", wrTestWorkspace)
	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, req)
	return rec
}

// A test fire through the real dispatch path: the SSRF-guarded send is
// recorded as a failed delivery under the synthetic test.fire event (the
// loopback fixture URL never sees a request), and the webhook.test_fired
// audit event is written.
func TestWebhookTestFireDispatchesAndAudits(t *testing.T) {
	state := newWrState()
	f := &wrFixture{state: state}
	f.seedWebhook(t, 5, map[string]any{"secret": "s"})
	o := newTestFireServer(t, state)

	rec := doTestFireReq(t, o, "/workspaces/current/webhooks/5/test", `{"event":"email.sent"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("test fire = %d: %s", rec.Code, rec.Body.String())
	}
	var res struct {
		Data WebhookTestFireResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if res.Data.WebhookID != 5 || res.Data.Event != "email.sent" {
		t.Fatalf("test-fire response wrong: %+v", res.Data)
	}
	if res.Data.Filtered {
		t.Errorf("unfiltered endpoint must not report filtered: %+v", res.Data)
	}
	if res.Data.Status != models.WebhookDeliveryFailed {
		t.Errorf("status = %q, want failed (the SSRF gate refuses the loopback fixture URL)", res.Data.Status)
	}
	if !strings.Contains(res.Data.ErrorMessage, "blocked by security policy") {
		t.Errorf("error message = %q, want the sanitized policy message", res.Data.ErrorMessage)
	}

	// History-visible: the attempt landed in webhook_deliveries as the
	// synthetic event, with an attempt row attached to it.
	deliveries := state.rowsOf("webhook_deliveries")
	if len(deliveries) != 1 {
		t.Fatalf("delivery rows = %d, want 1", len(deliveries))
	}
	if got := deliveries[0]["event"]; got != webhook.TestFireEvent {
		t.Errorf("delivery event = %v, want the synthetic %q", got, webhook.TestFireEvent)
	}
	if got := deliveries[0]["webhook_id"]; got != int64(5) {
		t.Errorf("delivery webhook_id = %v, want 5", got)
	}
	attempts := state.rowsOf("webhook_delivery_attempts")
	if len(attempts) != 1 {
		t.Fatalf("attempt rows = %d, want 1", len(attempts))
	}
	if got := attempts[0]["delivery_id"]; got != deliveries[0]["id"] {
		t.Errorf("attempt delivery_id = %v, want the recorded delivery's id %v", got, deliveries[0]["id"])
	}

	got := state.eventTypes()
	if len(got) != 1 || got[0] != "webhook.test_fired" {
		t.Fatalf("audit events = %v, want one webhook.test_fired", got)
	}
}

// Ownership scoping: a missing webhook and a webhook outside the caller's
// scope answer 404 — and neither writes history rows nor an audit event.
func TestWebhookTestFireScope(t *testing.T) {
	state := newWrState()
	f := &wrFixture{state: state}
	o := newTestFireServer(t, state)

	if rec := doTestFireReq(t, o, "/workspaces/current/webhooks/999/test", `{"event":"email.sent"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("missing webhook = %d, want 404", rec.Code)
	}

	f.seedWebhook(t, 6, map[string]any{"workspace_id": wrWsID(99), "user_id": uint(42)})
	if rec := doTestFireReq(t, o, "/workspaces/current/webhooks/6/test", `{"event":"email.sent"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign webhook = %d, want 404", rec.Code)
	}

	if got := state.eventTypes(); len(got) != 0 {
		t.Fatalf("no scoped test fire may write an audit event, got %v", got)
	}
	if len(state.rowsOf("webhook_deliveries")) != 0 {
		t.Fatalf("no scoped test fire may write delivery history")
	}
}

// An event outside the subscribable registry is refused before anything is
// dispatched.
func TestWebhookTestFireRejectsUnknownEvent(t *testing.T) {
	state := newWrState()
	f := &wrFixture{state: state}
	f.seedWebhook(t, 5, map[string]any{"secret": "s"})
	o := newTestFireServer(t, state)

	rec := doTestFireReq(t, o, "/workspaces/current/webhooks/5/test", `{"event":"not.an.event"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown event = %d, want 400", rec.Code)
	}
	if got := state.eventTypes(); len(got) != 0 {
		t.Fatalf("rejected test fire must not write an audit event, got %v", got)
	}
	if len(state.rowsOf("webhook_deliveries")) != 0 {
		t.Fatalf("rejected test fire must not write delivery history")
	}
}

// An endpoint with no subscribed events has nothing to sample; the defensive
// refusal fires before any dispatch (unreachable through the API, which
// requires at least one event at create time).
func TestWebhookTestFireRefusesEventlessEndpoint(t *testing.T) {
	state := newWrState()
	f := &wrFixture{state: state}
	f.seedWebhook(t, 5, map[string]any{"secret": "s"})
	o := newTestFireServer(t, state)

	rec := doTestFireReq(t, o, "/workspaces/current/webhooks/5/test", `{}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("eventless webhook = %d, want 400", rec.Code)
	}
	if got := state.eventTypes(); len(got) != 0 {
		t.Fatalf("refused test fire must not write an audit event, got %v", got)
	}
}
