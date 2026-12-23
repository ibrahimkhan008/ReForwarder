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

package webhook

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/goposta/posta/internal/dto"
	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/storage/repositories"
	"gorm.io/gorm"
)

// GAP-18 residual tests: the test-fire path. The sample payload builder must
// cover the whole subscribable registry, the dispatch must go through the
// real signed post() (SSRF gate included), honor the endpoint's sender
// filters, and land in the delivery history as a distinguishable synthetic
// event.

// TestSampleEventBodyCoversRegistry pins that every event in the subscribable
// registry has a representative sample payload carrying its own event name —
// a registry entry without a sample would break the test-fire endpoint.
func TestSampleEventBodyCoversRegistry(t *testing.T) {
	for _, name := range dto.WebhookEventNames() {
		body, ok := SampleEventBody(name)
		if !ok {
			t.Errorf("SampleEventBody(%q) = not ok, want a sample for every registry event", name)
			continue
		}
		var decoded struct {
			Event string `json:"event"`
		}
		if err := json.Unmarshal(body, &decoded); err != nil {
			t.Errorf("SampleEventBody(%q) = %s, not valid JSON: %v", name, body, err)
			continue
		}
		if decoded.Event != name {
			t.Errorf("SampleEventBody(%q) carries event %q", name, decoded.Event)
		}
	}
	if _, ok := SampleEventBody("not.an.event"); ok {
		t.Error("SampleEventBody must reject event names outside the registry")
	}
}

// TestTestFireRecordsSyntheticDelivery is the history-visible happy path: the
// sample goes out through the real post(), the delivery row is recorded under
// the synthetic test.fire event name with the exact payload that was sent,
// and the attempt row is attached to it.
func TestTestFireRecordsSyntheticDelivery(t *testing.T) {
	const responseBody = `{"received":true}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(responseBody))
	}))
	defer srv.Close()

	d, cap := newCapturingDispatcher(t)
	var successes, failures atomic.Int32
	var doneSeconds = -1.0
	d.OnDeliverySuccess(func() { successes.Add(1) })
	d.OnDeliveryFailed(func() { failures.Add(1) })
	d.OnDeliveryDone(func(s float64) { doneSeconds = s })

	body, ok := SampleEventBody("email.sent")
	if !ok {
		t.Fatal("sample body for email.sent missing")
	}
	wh := models.Webhook{ID: 5, UserID: 1, URL: srv.URL, Secret: "s"}

	result, err := d.TestFire(wh, body, "")
	if err != nil {
		t.Fatalf("TestFire error: %v", err)
	}
	if result.Filtered {
		t.Fatal("unfiltered endpoint must not report filtered")
	}
	if result.Status != models.WebhookDeliverySuccess || result.StatusCode != http.StatusOK {
		t.Fatalf("test-fire result = %s/%d, want success/200", result.Status, result.StatusCode)
	}
	if result.Error != "" {
		t.Errorf("test-fire error = %q, want empty", result.Error)
	}
	if successes.Load() != 1 || failures.Load() != 0 || doneSeconds < 0 {
		t.Errorf("delivery callbacks = success %d / failed %d / done %v", successes.Load(), failures.Load(), doneSeconds)
	}

	if cap.deliveryCount() != 1 {
		t.Fatalf("deliveries recorded = %d, want 1", cap.deliveryCount())
	}
	delivery := cap.lastDelivery()
	if delivery.Event != TestFireEvent {
		t.Errorf("delivery event = %q, want the synthetic %q", delivery.Event, TestFireEvent)
	}
	if delivery.WebhookID != 5 || delivery.UserID != 1 || delivery.Status != models.WebhookDeliverySuccess {
		t.Errorf("delivery = %+v", delivery)
	}
	if delivery.Payload != string(body) {
		t.Errorf("stored payload = %q, want the exact sample body %q", delivery.Payload, string(body))
	}
	attempts := cap.allAttempts()
	if len(attempts) != 1 {
		t.Fatalf("attempt rows = %d, want 1", len(attempts))
	}
	if attempts[0].DeliveryID != capturedDeliveryID || attempts[0].Attempt != 1 || attempts[0].StatusCode != http.StatusOK {
		t.Errorf("attempt row = %+v", attempts[0])
	}
	if attempts[0].ResponseBody != responseBody {
		t.Errorf("attempt response body = %q, want %q", attempts[0].ResponseBody, responseBody)
	}
}

// TestTestFireFailurePath pins the failure recording: a 5xx answer yields a
// failed delivery row and attempt row, one attempt only (no retries on a
// test fire), and the failure callback fires.
func TestTestFireFailurePath(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	d, cap := newCapturingDispatcher(t)
	var failures atomic.Int32
	d.OnDeliveryFailed(func() { failures.Add(1) })

	body, ok := SampleEventBody("email.failed")
	if !ok {
		t.Fatal("sample body for email.failed missing")
	}
	wh := models.Webhook{ID: 6, UserID: 1, URL: srv.URL}

	result, err := d.TestFire(wh, body, "")
	if err != nil {
		t.Fatalf("TestFire error: %v", err)
	}
	if result.Status != models.WebhookDeliveryFailed || result.StatusCode != http.StatusInternalServerError {
		t.Fatalf("test-fire result = %s/%d, want failed/500", result.Status, result.StatusCode)
	}
	if result.Error != "HTTP 500" {
		t.Errorf("test-fire error = %q, want HTTP 500", result.Error)
	}
	if failures.Load() != 1 {
		t.Errorf("failure callback fired %d times, want 1", failures.Load())
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("endpoint received %d requests, want exactly 1 (no test-fire retries)", got)
	}
	if cap.deliveryCount() != 1 || cap.deliveryCount() != cap.attemptCount() {
		t.Fatalf("history rows = %d deliveries / %d attempts, want 1/1", cap.deliveryCount(), cap.attemptCount())
	}
	if cap.lastDelivery().Event != TestFireEvent || cap.lastDelivery().Status != models.WebhookDeliveryFailed {
		t.Errorf("delivery = %+v", cap.lastDelivery())
	}
}

// TestTestFireHonorsFilters pins the filter gate: a sample whose sender does
// not match the endpoint's filters is never sent and never recorded, while a
// matching sender delivers. An empty sample sender passes any filter set —
// the same semantics a live dispatch with no sender has.
func TestTestFireHonorsFilters(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	d, cap := newCapturingDispatcher(t)
	wh := models.Webhook{ID: 7, UserID: 1, URL: srv.URL, Filters: []string{"example.com"}}
	body, ok := SampleEventBody("email.sent")
	if !ok {
		t.Fatal("sample body missing")
	}

	result, err := d.TestFire(wh, body, "someone@else.org")
	if err != nil {
		t.Fatalf("TestFire error: %v", err)
	}
	if !result.Filtered || result.Status != "" || result.StatusCode != 0 {
		t.Fatalf("filtered result = %+v, want Filtered with no delivery outcome", result)
	}
	if got := cap.deliveryCount(); got != 0 {
		t.Fatalf("filtered sample recorded %d deliveries, want 0", got)
	}

	if _, err := d.TestFire(wh, body, "user@example.com"); err != nil {
		t.Fatalf("TestFire error: %v", err)
	}
	if got := cap.deliveryCount(); got != 1 {
		t.Fatalf("matching sample recorded %d deliveries, want 1", got)
	}

	if _, err := d.TestFire(wh, body, ""); err != nil {
		t.Fatalf("TestFire error: %v", err)
	}
	if got := cap.deliveryCount(); got != 2 {
		t.Fatalf("empty-sender sample recorded %d deliveries total, want 2", got)
	}
}

// TestTestFirePolicyBlockIsSanitized is the SSRF regression for the test-fire
// path: a test fire at a loopback destination must be refused by the guarded
// delivery path — the SAME enforcement as live deliveries — recorded as a
// failed delivery with the sanitized message, and must never reach the
// listener.
func TestTestFirePolicyBlockIsSanitized(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	gdb, cap := newReplayGorm(t)
	res := &stubResolver{addrs: []netip.Addr{ip(t, "127.0.0.1")}}
	d := newPermissiveDispatcher()
	d.urlPolicy = ValidateWebhookURL
	d.client = &http.Client{
		Timeout:   defaultTimeout,
		Transport: NewGuardedTransport(res),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	d.SetDeliveryRepo(repositories.NewWebhookDeliveryRepository(gdb.Session(&gorm.Session{DryRun: true})))
	d.SetAttemptRepo(repositories.NewWebhookDeliveryAttemptRepository(gdb.Session(&gorm.Session{DryRun: true})))

	wh := models.Webhook{ID: 8, UserID: 1, URL: "http://testfire-blocked.test/hook"}
	body, ok := SampleEventBody("email.sent")
	if !ok {
		t.Fatal("sample body missing")
	}

	result, err := d.TestFire(wh, body, "")
	if err != nil {
		t.Fatalf("TestFire error: %v", err)
	}
	if result.Status != models.WebhookDeliveryFailed {
		t.Errorf("test-fire status = %s, want failed", result.Status)
	}
	if result.Error != msgBlocked {
		t.Errorf("test-fire error = %q, want %q", result.Error, msgBlocked)
	}
	if strings.Contains(result.Error, "127.0.0.1") {
		t.Errorf("test-fire error %q must not leak the resolved address", result.Error)
	}
	if hits != 0 {
		t.Fatalf("listener received %d requests, want 0", hits)
	}
	if got := len(cap.deliveries); got != 1 {
		t.Fatalf("delivery rows = %d, want 1 (the blocked attempt is recorded)", got)
	}
	if cap.deliveries[0].Event != TestFireEvent {
		t.Errorf("blocked delivery event = %q, want %q", cap.deliveries[0].Event, TestFireEvent)
	}
}
