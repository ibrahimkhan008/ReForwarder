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
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/emailhistory"
	"github.com/goposta/posta/internal/services/provider_events"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
	"github.com/lib/pq"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// RF-F053: the legacy POST /webhooks/bounce reaches parity with the
// authenticated POST /bounces (same suppression with its kind, same bounces
// row, complaint semantics) and accepts ESP-specific payload shapes
// (SES/SNS, SendGrid, Postmark, Mailgun — audit G-H NV-5) under the provider
// webhook endpoint's security posture. These tests run the real handlers and
// the real ingestion service over a DryRun gorm session whose callbacks
// capture every write (the provider_events/service_test.go arrangement) — no
// SQL is ever executed.

// bwSESSecret, bwSendGridSecret, bwPostmarkSecret and bwMailgunSecret are the
// per-provider webhook secrets the fixtures sign with.
const (
	bwSESSecret      = "sns-topic-secret"
	bwSendGridSecret = "sg-verify-key"
	bwPostmarkSecret = "pm-webhook-token"
	bwMailgunSecret  = "mg-signing-key"
)

// bwCapture collects the writes both bounce paths attempt.
type bwCapture struct {
	mu           sync.Mutex
	emailEvents  []models.EmailEvent
	incoming     []models.IncomingWebhookEvent
	bounces      []models.Bounce
	suppressions []models.Suppression
	updates      []string // UPDATE statement SQL
	updateVars   [][]any  // bind vars per UPDATE (the status values)
	raws         []string // raw Exec SQL (write-once timestamp updates)
}

func (c *bwCapture) addEmailEvent(ev models.EmailEvent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.emailEvents = append(c.emailEvents, ev)
}

func (c *bwCapture) addIncoming(ev models.IncomingWebhookEvent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.incoming = append(c.incoming, ev)
}

func (c *bwCapture) addBounce(b models.Bounce) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bounces = append(c.bounces, b)
}

func (c *bwCapture) addSuppression(s models.Suppression) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.suppressions = append(c.suppressions, s)
}

func (c *bwCapture) addUpdate(stmt string, vars []any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.updates = append(c.updates, stmt)
	c.updateVars = append(c.updateVars, vars)
}

func (c *bwCapture) addRaw(stmt string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.raws = append(c.raws, stmt)
}

func (c *bwCapture) empty() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.emailEvents) == 0 && len(c.incoming) == 0 && len(c.bounces) == 0 &&
		len(c.suppressions) == 0 && len(c.updates) == 0 && len(c.raws) == 0
}

// hasUpdateOn reports whether an UPDATE touched the named table.
func (c *bwCapture) hasUpdateOn(table string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, stmt := range c.updates {
		if strings.Contains(strings.ToLower(stmt), strings.ToLower(table)) {
			return true
		}
	}
	return false
}

// updateSetsValue reports whether any UPDATE carried the given bind value.
// Bind values keep their Go types (gorm binds models.SubscriberStatus as the
// named string type, not string), so the comparison goes through fmt.
func (c *bwCapture) updateSetsValue(value string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, vars := range c.updateVars {
		for _, v := range vars {
			if s, ok := v.(string); ok && s == value {
				return true
			}
			if fmt.Sprintf("%v", v) == value {
				return true
			}
		}
	}
	return false
}

// bwnopConnector yields connections that refuse every operation; with DryRun
// gorm never touches them, it only builds statements.
type bwnopConnector struct{}

func (bwnopConnector) Connect(context.Context) (driver.Conn, error) { return bwnopConn{}, nil }
func (bwnopConnector) Driver() driver.Driver                        { return bwnopDrv{} }

type bwnopDrv struct{}

func (bwnopDrv) Open(string) (driver.Conn, error) { return bwnopConn{}, nil }

type bwnopConn struct{}

func (bwnopConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("nop conn") }
func (bwnopConn) Close() error                        { return nil }
func (bwnopConn) Begin() (driver.Tx, error)           { return nil, errors.New("nop conn") }

// bwEnv is one scenario: the DryRun session with capture callbacks, the
// capture, and the email row both bounce paths resolve through the seam.
type bwEnv struct {
	gormDB *gorm.DB
	cap    *bwCapture
	em     *models.Email
}

func newBWEnv(t *testing.T) *bwEnv {
	t.Helper()
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: sql.OpenDB(bwnopConnector{})}), &gorm.Config{
		DisableAutomaticPing:   true,
		SkipDefaultTransaction: true,
		Logger:                 gormlogger.Discard,
	})
	if err != nil {
		t.Fatalf("open bounce-webhook test gorm: %v", err)
	}
	env := &bwEnv{cap: &bwCapture{}}
	ws := uint(5)
	env.em = &models.Email{
		ID:          7,
		UUID:        "em-uuid-1",
		UserID:      7,
		WorkspaceID: &ws,
		Recipients:  pq.StringArray{"gone@example.com"},
		Status:      models.EmailStatusSent,
	}
	if err := gdb.Callback().Create().Before("gorm:create").Register("bw-test:capture-create", func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *models.EmailEvent:
			env.cap.addEmailEvent(*dest)
		case *models.IncomingWebhookEvent:
			env.cap.addIncoming(*dest)
		case *models.Bounce:
			env.cap.addBounce(*dest)
		case *models.Suppression:
			env.cap.addSuppression(*dest)
		}
	}); err != nil {
		t.Fatalf("register create capture: %v", err)
	}
	if err := gdb.Callback().Update().After("gorm:update").Register("bw-test:capture-update", func(tx *gorm.DB) {
		env.cap.addUpdate(tx.Statement.SQL.String(), tx.Statement.Vars)
	}); err != nil {
		t.Fatalf("register update capture: %v", err)
	}
	if err := gdb.Callback().Raw().Before("gorm:raw").Register("bw-test:capture-raw", func(tx *gorm.DB) {
		env.cap.addRaw(tx.Statement.SQL.String())
	}); err != nil {
		t.Fatalf("register raw capture: %v", err)
	}
	// Fake query results so FindAllByEmail / FindByEmailID see one row each.
	if err := gdb.Callback().Query().After("gorm:query").Register("bw-test:fake-rows", func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *[]models.Subscriber:
			*dest = append(*dest, models.Subscriber{ID: 9, Email: "gone@example.com", Status: models.SubscriberStatusSubscribed})
		case *models.CampaignMessage:
			*dest = models.CampaignMessage{ID: 55, CampaignID: 11}
		}
	}); err != nil {
		t.Fatalf("register query fake: %v", err)
	}
	env.gormDB = gdb.Session(&gorm.Session{DryRun: true})
	return env
}

// lookup is the email resolution seam both handlers are wired with.
func (e *bwEnv) lookup(uuid string) (*models.Email, error) {
	if uuid == e.em.UUID {
		return e.em, nil
	}
	return nil, gorm.ErrRecordNotFound
}

// ingestor builds the provider-event ingestion service over the same capture,
// wired the way routes.go wires it (every repository, auto-suppress on).
func (e *bwEnv) ingestor() *provider_events.IngestionService {
	svc := provider_events.NewIngestionService(repositories.NewEmailRepository(e.gormDB), emailhistory.NewRecorder(e.gormDB))
	svc.WithEmailLookup(e.lookup)
	svc.SetSubscriberRepo(repositories.NewSubscriberRepository(e.gormDB))
	svc.SetSuppressionRepo(repositories.NewSuppressionRepository(e.gormDB))
	svc.SetBounceRepo(repositories.NewBounceRepository(e.gormDB))
	svc.SetCampaignMessageRepo(repositories.NewCampaignMessageRepository(e.gormDB))
	svc.SetIncomingWebhookRepo(repositories.NewIncomingWebhookEventRepository(e.gormDB))
	svc.SetAutoSuppress(true)
	return svc
}

// bwWebhookServer registers the legacy webhook over env, with the RF-F053
// chain wired from the same repositories the authenticated path uses.
func bwWebhookServer(t *testing.T, env *bwEnv, secrets map[string]provider_events.ProviderConfig) *okapi.TestServer {
	t.Helper()
	wh := NewBounceWebhookHandler(
		repositories.NewSubscriberRepository(env.gormDB),
		repositories.NewEmailRepository(env.gormDB),
		repositories.NewCampaignMessageRepository(env.gormDB),
	)
	wh.WithEmailLookup(env.lookup)
	wh.SetRecorder(emailhistory.NewRecorder(env.gormDB))
	wh.SetIncomingWebhookRepo(repositories.NewIncomingWebhookEventRepository(env.gormDB))
	wh.SetBounceRepo(repositories.NewBounceRepository(env.gormDB))
	wh.SetSuppressionRepo(repositories.NewSuppressionRepository(env.gormDB))
	wh.SetProviderSecrets(secrets)
	wh.SetIngestor(env.ingestor())
	o := okapi.NewTestServer(t)
	g := o.Group("/api/v1", func(c *okapi.Context) error {
		c.Set("user_id", 7)
		c.Set("workspace_id", 5)
		return c.Next()
	})
	g.Post("/webhooks/bounce", okapi.H(wh.HandleBounce))
	return o
}

// bwAuthenticatedServer registers the authenticated POST /bounces over the
// same arrangement — the parity reference.
func bwAuthenticatedServer(t *testing.T, env *bwEnv) *okapi.TestServer {
	t.Helper()
	bh := NewBounceHandler(
		repositories.NewBounceRepository(env.gormDB),
		repositories.NewSuppressionRepository(env.gormDB),
		repositories.NewEmailRepository(env.gormDB),
		nil, // no dispatcher: the complained emission rides RF-F099 here
	)
	bh.lookupEmail = env.lookup
	o := okapi.NewTestServer(t)
	g := o.Group("/api/v1", func(c *okapi.Context) error {
		c.Set("user_id", 7)
		c.Set("workspace_id", 5)
		return c.Next()
	})
	g.Post("/bounces", okapi.H(bh.Record))
	return o
}

func bwPost(t *testing.T, o *okapi.TestServer, path string, body []byte, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, req)
	return rec
}

// ---------- parity with the authenticated POST /bounces ----------

// TestBounceWebhookParityWithAuthenticatedBounce proves the legacy webhook
// suppresses and records exactly like the authenticated POST /bounces for the
// same hard-bounce report: same suppression (kind, reason, address, scope),
// same bounces row (type, recipient, reason, message), while keeping the
// legacy path's own extras (subscriber marking, timeline, raw capture).
func TestBounceWebhookParityWithAuthenticatedBounce(t *testing.T) {
	const reason = "smtp; 550 5.1.1 user unknown"

	envW := newBWEnv(t)
	rec := bwPost(t, bwWebhookServer(t, envW, nil), "/api/v1/webhooks/bounce",
		[]byte(`{"email":"gone@example.com","type":"hard","email_id":"em-uuid-1","reason":"`+reason+`"}`), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("webhook status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}

	envA := newBWEnv(t)
	recA := bwPost(t, bwAuthenticatedServer(t, envA), "/api/v1/bounces",
		[]byte(`{"email_id":"em-uuid-1","recipient":"gone@example.com","type":"hard","reason":"`+reason+`"}`), nil)
	if recA.Code != http.StatusCreated {
		t.Fatalf("authenticated status = %d (body %s), want 201", recA.Code, recA.Body.String())
	}

	// Suppression parity: kind, reason, address and scope identical.
	if len(envW.cap.suppressions) != 1 || len(envA.cap.suppressions) != 1 {
		t.Fatalf("suppressions webhook=%d authenticated=%d, want 1/1",
			len(envW.cap.suppressions), len(envA.cap.suppressions))
	}
	w, a := envW.cap.suppressions[0], envA.cap.suppressions[0]
	if w.Kind != a.Kind || w.Kind != models.SuppressionKindBounce {
		t.Fatalf("suppression kind webhook=%s authenticated=%s, want %s", w.Kind, a.Kind, models.SuppressionKindBounce)
	}
	if w.Reason != a.Reason || w.Reason != "auto-suppressed: hard bounce" {
		t.Fatalf("suppression reason webhook=%q authenticated=%q", w.Reason, a.Reason)
	}
	if w.Email != a.Email || w.Email != "gone@example.com" {
		t.Fatalf("suppression email webhook=%q authenticated=%q", w.Email, a.Email)
	}
	if w.UserID != a.UserID || w.UserID != 7 || w.WorkspaceID == nil || a.WorkspaceID == nil ||
		*w.WorkspaceID != *a.WorkspaceID || *w.WorkspaceID != 5 {
		t.Fatalf("suppression scope webhook=(%d/%v) authenticated=(%d/%v), want user 7 workspace 5",
			w.UserID, w.WorkspaceID, a.UserID, a.WorkspaceID)
	}

	// Bounce row parity: type, recipient, reason and message identical.
	if len(envW.cap.bounces) != 1 || len(envA.cap.bounces) != 1 {
		t.Fatalf("bounces webhook=%d authenticated=%d, want 1/1", len(envW.cap.bounces), len(envA.cap.bounces))
	}
	wb, ab := envW.cap.bounces[0], envA.cap.bounces[0]
	if wb.Type != ab.Type || wb.Type != models.BounceTypeHard {
		t.Fatalf("bounce type webhook=%s authenticated=%s, want hard", wb.Type, ab.Type)
	}
	if wb.Recipient != ab.Recipient || wb.Recipient != "gone@example.com" {
		t.Fatalf("bounce recipient webhook=%q authenticated=%q", wb.Recipient, ab.Recipient)
	}
	if wb.Reason != ab.Reason || wb.Reason != reason {
		t.Fatalf("bounce reason webhook=%q authenticated=%q", wb.Reason, ab.Reason)
	}
	if wb.EmailID != ab.EmailID || wb.EmailID != 7 {
		t.Fatalf("bounce email_id webhook=%d authenticated=%d, want 7", wb.EmailID, ab.EmailID)
	}
	if wb.UserID != 7 || wb.WorkspaceID == nil || *wb.WorkspaceID != 5 {
		t.Fatalf("bounce scope webhook=(%d/%v), want user 7 workspace 5", wb.UserID, wb.WorkspaceID)
	}

	// The legacy path keeps its own extras: the subscriber is marked bounced,
	// the report lands on the timeline, and the raw payload is captured.
	if !envW.cap.hasUpdateOn("subscribers") || !envW.cap.updateSetsValue(string(models.SubscriberStatusBounced)) {
		t.Fatalf("subscriber not marked bounced; updates = %v", envW.cap.updates)
	}
	if len(envW.cap.emailEvents) != 1 || envW.cap.emailEvents[0].Type != models.EmailEventBounced {
		t.Fatalf("timeline rows = %+v, want one bounced event", envW.cap.emailEvents)
	}
	if len(envW.cap.incoming) != 1 || envW.cap.incoming[0].Source != "bounce" ||
		!strings.Contains(envW.cap.incoming[0].RawPayload, "gone@example.com") {
		t.Fatalf("incoming captures = %+v, want the raw bounce payload", envW.cap.incoming)
	}
}

// TestBounceWebhookComplaintParityAndTimeline proves complaint payloads are
// accepted end-to-end (RF-F053): suppression with kind=complaint identical to
// the authenticated POST /bounces, a complaint-typed bounces row, the
// complained email_event row, and the subscriber marked complained. The
// email.complained webhook emission rides RF-F099 (no dispatcher wired here).
func TestBounceWebhookComplaintParityAndTimeline(t *testing.T) {
	envW := newBWEnv(t)
	rec := bwPost(t, bwWebhookServer(t, envW, nil), "/api/v1/webhooks/bounce",
		[]byte(`{"email":"gone@example.com","type":"complaint","email_id":"em-uuid-1","reason":"spam complaint"}`), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("webhook status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}

	envA := newBWEnv(t)
	recA := bwPost(t, bwAuthenticatedServer(t, envA), "/api/v1/bounces",
		[]byte(`{"email_id":"em-uuid-1","recipient":"gone@example.com","type":"complaint","reason":"spam complaint"}`), nil)
	if recA.Code != http.StatusCreated {
		t.Fatalf("authenticated status = %d (body %s), want 201", recA.Code, recA.Body.String())
	}

	// Suppression with kind=complaint, identical to the authenticated path.
	if len(envW.cap.suppressions) != 1 || len(envA.cap.suppressions) != 1 {
		t.Fatalf("suppressions webhook=%d authenticated=%d, want 1/1",
			len(envW.cap.suppressions), len(envA.cap.suppressions))
	}
	w, a := envW.cap.suppressions[0], envA.cap.suppressions[0]
	if w.Kind != models.SuppressionKindComplaint || a.Kind != models.SuppressionKindComplaint || w.Kind != a.Kind {
		t.Fatalf("suppression kind webhook=%s authenticated=%s, want %s", w.Kind, a.Kind, models.SuppressionKindComplaint)
	}
	if w.Reason != a.Reason || w.Reason != "auto-suppressed: complaint bounce" {
		t.Fatalf("suppression reason webhook=%q authenticated=%q", w.Reason, a.Reason)
	}

	// Complaint-typed bounces row.
	if len(envW.cap.bounces) != 1 || envW.cap.bounces[0].Type != models.BounceTypeComplaint {
		t.Fatalf("bounce rows = %+v, want one complaint row", envW.cap.bounces)
	}

	// The complained email_event row, deduped on the payload fingerprint.
	if len(envW.cap.emailEvents) != 1 {
		t.Fatalf("timeline rows = %d, want 1", len(envW.cap.emailEvents))
	}
	ev := envW.cap.emailEvents[0]
	if ev.Type != models.EmailEventComplained || ev.EmailUUID != "em-uuid-1" || ev.Recipient != "gone@example.com" {
		t.Fatalf("event = %s/%s/%s, want complained/em-uuid-1/gone@example.com", ev.EmailUUID, ev.Type, ev.Recipient)
	}
	if ev.Error != "spam complaint" {
		t.Fatalf("event reason = %q, want the payload reason", ev.Error)
	}
	if len(ev.ProviderEventID) != 64 {
		t.Fatalf("provider_event_id = %q, want the 64-char payload fingerprint", ev.ProviderEventID)
	}

	// The subscriber is marked complained.
	if !envW.cap.updateSetsValue(string(models.SubscriberStatusComplained)) {
		t.Fatalf("no subscriber update to %q; vars = %v", models.SubscriberStatusComplained, envW.cap.updateVars)
	}
	// A complaint does not stamp bounced_at on the campaign message: the
	// complained_at timeline timestamp carries it.
	for _, stmt := range envW.cap.updates {
		if strings.Contains(stmt, "bounced_at") {
			t.Fatalf("complaint must not mark the campaign message bounced: %s", stmt)
		}
	}
	// The raw capture records the complaint kind.
	if len(envW.cap.incoming) != 1 || envW.cap.incoming[0].Type != "complained" {
		t.Fatalf("incoming captures = %+v, want one complained capture", envW.cap.incoming)
	}
}

// TestBounceWebhookTypeTable pins the flat-shape type semantics: an empty type
// defaults to hard (documented behavior), soft records without suppression,
// and unknown types are refused like the authenticated API refuses them.
func TestBounceWebhookTypeTable(t *testing.T) {
	cases := []struct {
		name         string
		body         string
		wantStatus   int
		wantBounce   bool
		wantSuppress bool
	}{
		{"empty type defaults to hard", `{"email":"gone@example.com","email_id":"em-uuid-1"}`, http.StatusOK, true, true},
		{"soft records without suppression", `{"email":"gone@example.com","type":"soft","email_id":"em-uuid-1"}`, http.StatusOK, true, false},
		{"unknown type refused", `{"email":"gone@example.com","type":"weird","email_id":"em-uuid-1"}`, http.StatusBadRequest, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newBWEnv(t)
			rec := bwPost(t, bwWebhookServer(t, env, nil), "/api/v1/webhooks/bounce", []byte(tc.body), nil)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d (body %s), want %d", rec.Code, rec.Body.String(), tc.wantStatus)
			}
			if got := len(env.cap.bounces) > 0; got != tc.wantBounce {
				t.Fatalf("bounce rows = %d, wantBounce %v", len(env.cap.bounces), tc.wantBounce)
			}
			if got := len(env.cap.suppressions) > 0; got != tc.wantSuppress {
				t.Fatalf("suppression rows = %d, wantSuppress %v", len(env.cap.suppressions), tc.wantSuppress)
			}
		})
	}
}

// TestBounceWebhookUnresolvedReferenceKeepsCapture pins the legacy behavior
// for reports whose email_id does not resolve: 200, the subscriber is still
// marked bounced (all scopes), no bounce row or suppression can be attributed
// (both key on the message owner), and the raw capture keeps the report with
// the reason it went nowhere.
func TestBounceWebhookUnresolvedReferenceKeepsCapture(t *testing.T) {
	env := newBWEnv(t)
	rec := bwPost(t, bwWebhookServer(t, env, nil), "/api/v1/webhooks/bounce",
		[]byte(`{"email":"gone@example.com","type":"hard","email_id":"not-a-known-uuid"}`), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (body %s), want 200", rec.Code, rec.Body.String())
	}
	if len(env.cap.bounces) != 0 || len(env.cap.suppressions) != 0 {
		t.Fatalf("bounce/suppression rows = %d/%d, want 0/0 without a resolved message",
			len(env.cap.bounces), len(env.cap.suppressions))
	}
	if !env.cap.updateSetsValue(string(models.SubscriberStatusBounced)) {
		t.Fatalf("subscriber not marked bounced; vars = %v", env.cap.updateVars)
	}
	if len(env.cap.incoming) != 1 {
		t.Fatalf("incoming captures = %d, want 1", len(env.cap.incoming))
	}
	if !env.cap.updateSetsValue("email_id did not resolve to a known message") {
		t.Fatalf("capture process_error not recorded; updates = %v", env.cap.updates)
	}
}

// ---------- ESP-specific payload fixtures (audit G-H NV-5) ----------

// bwSNSFixture signs an SNS envelope by hand so the signature format is pinned
// by the test, not by the implementation.
func bwSNSFixture(t *testing.T, secret, message, messageID string) []byte {
	t.Helper()
	const timestamp = "2026-05-01T10:00:00.000Z"
	const topicArn = "arn:aws:sns:us-east-1:111111111111:posta-bounces"
	base := "Message\n" + message + "\nMessageId\n" + messageID + "\nTimestamp\n" + timestamp + "\nTopicArn\n" + topicArn + "\nType\nNotification\n"
	mac := hmac.New(sha1.New, []byte(secret))
	mac.Write([]byte(base))
	raw, err := json.Marshal(map[string]string{
		"Type":             "Notification",
		"MessageId":        messageID,
		"TopicArn":         topicArn,
		"Timestamp":        timestamp,
		"SignatureVersion": "1",
		"Signature":        base64.StdEncoding.EncodeToString(mac.Sum(nil)),
		"Message":          message,
	})
	if err != nil {
		t.Fatalf("marshal SNS envelope: %v", err)
	}
	return raw
}

// bwSESMessage is a real-world-shaped SES event carried in the SNS Message
// field, with the stamped X-Posta-ID header the resolution reads.
func bwSESMessage(event string) string {
	switch event {
	case "Bounce":
		return `{"eventType":"Bounce","mail":{"timestamp":"2026-05-01T09:59:59.000Z","messageId":"01000190abcd@example.ars-ses.amazonaws.com","source":"bounce@posta.dev","destination":["gone@example.com"],"headers":[{"name":"X-Posta-ID","value":"em-uuid-1"},{"name":"Message-ID","value":"<em-uuid-1@posta.dev>"}]},"bounce":{"bounceType":"Permanent","bounceSubType":"General","bouncedRecipients":[{"emailAddress":"gone@example.com","action":"failed","status":"5.1.1","diagnosticCode":"smtp; 550 5.1.1 user unknown"}],"timestamp":"2026-05-01T10:00:00.000Z","feedbackId":"01000190abcd-feedback"}}`
	case "Complaint":
		return `{"eventType":"Complaint","mail":{"timestamp":"2026-05-01T09:59:59.000Z","messageId":"01000190efgh@example.ars-ses.amazonaws.com","source":"bounce@posta.dev","destination":["gone@example.com"],"headers":[{"name":"X-Posta-ID","value":"em-uuid-1"}]},"complaint":{"complaintSubType":"","complainedRecipients":[{"emailAddress":"gone@example.com"}],"timestamp":"2026-05-01T10:02:00.000Z","feedbackId":"01000190efgh-feedback","complaintFeedbackType":"abuse"}}`
	}
	return ""
}

// bwSendGridFixture signs a SendGrid event batch the way the Signed Event
// Webhook documents it: base64(HMAC-SHA256(key, timestamp + "." + body)).
func bwSendGridFixture(t *testing.T, secret string, events string) ([]byte, map[string]string) {
	t.Helper()
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write([]byte(events))
	return []byte(events), map[string]string{
		"X-SendGrid-Signature":           base64.StdEncoding.EncodeToString(mac.Sum(nil)),
		"X-SendGrid-Signature-Timestamp": ts,
	}
}

// bwMailgunFixture signs a Mailgun JSON event the way the v1 webhooks do:
// hex(HMAC-SHA256(key, timestamp + token)).
func bwMailgunFixture(t *testing.T, secret, event, severity string) []byte {
	t.Helper()
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	token := "mg-token-" + event
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write([]byte(token))
	payload := map[string]any{
		"event":      event,
		"timestamp":  ts,
		"token":      token,
		"signature":  hex.EncodeToString(mac.Sum(nil)),
		"recipient":  "gone@example.com",
		"message-id": "<em-uuid-1@posta.dev>",
	}
	if severity != "" {
		payload["severity"] = severity
		payload["delivery-status"] = map[string]any{"code": "550", "message": "5.1.1 user unknown"}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal mailgun payload: %v", err)
	}
	return raw
}

// TestBounceWebhookESPPayloadFixtures feeds real-world-shaped bounce and
// complaint payloads for each integrated provider through the legacy endpoint
// and pins the outcome: verified payloads produce the same side effects the
// provider webhook endpoint produces (bounce row, suppression with its kind,
// timeline event, raw capture), and refused payloads — tampered signature,
// unconfigured provider, oversized body, unknown shape — persist nothing at
// all.
func TestBounceWebhookESPPayloadFixtures(t *testing.T) {
	sgBounce, sgBounceHeader := bwSendGridFixture(t, bwSendGridSecret,
		`[{"email":"gone@example.com","timestamp":1746084000,"event":"bounce","sg_message_id":"em-uuid-1@posta.dev.filter-1","sg_event_id":"sg-b-1","type":"bounce","reason":"550 5.1.1 user unknown","status":"550"}]`)
	sgComplaint, sgComplaintHeader := bwSendGridFixture(t, bwSendGridSecret,
		`[{"email":"gone@example.com","timestamp":1746084100,"event":"spamreport","sg_message_id":"em-uuid-1@posta.dev.filter-2","sg_event_id":"sg-c-1"}]`)
	sgTampered, sgTamperedHeader := bwSendGridFixture(t, "wrong-key",
		`[{"email":"gone@example.com","timestamp":1746084000,"event":"bounce","sg_message_id":"em-uuid-1@posta.dev.f","sg_event_id":"sg-b-2","type":"bounce","reason":"550","status":"550"}]`)

	cases := []struct {
		name                string
		secret              string
		payload             []byte
		header              map[string]string
		wantStatus          int
		wantBounceType      models.BounceType // "" = no bounce row
		wantSuppressKind    models.SuppressionKind
		wantEventType       string // timeline event type, "" = none
		wantIncomingCapture bool
	}{
		{
			name:                "SES/SNS permanent bounce",
			secret:              bwSESSecret,
			payload:             bwSNSFixture(t, bwSESSecret, bwSESMessage("Bounce"), "sns-b-1"),
			wantStatus:          http.StatusOK,
			wantBounceType:      models.BounceTypeHard,
			wantSuppressKind:    models.SuppressionKindBounce,
			wantEventType:       models.EmailEventBounced,
			wantIncomingCapture: true,
		},
		{
			name:                "SES/SNS complaint",
			secret:              bwSESSecret,
			payload:             bwSNSFixture(t, bwSESSecret, bwSESMessage("Complaint"), "sns-c-1"),
			wantStatus:          http.StatusOK,
			wantBounceType:      models.BounceTypeComplaint,
			wantSuppressKind:    models.SuppressionKindComplaint,
			wantEventType:       models.EmailEventComplained,
			wantIncomingCapture: true,
		},
		{
			name:                "SendGrid bounce batch",
			secret:              bwSendGridSecret,
			payload:             sgBounce,
			header:              sgBounceHeader,
			wantStatus:          http.StatusOK,
			wantBounceType:      models.BounceTypeHard,
			wantSuppressKind:    models.SuppressionKindBounce,
			wantEventType:       models.EmailEventBounced,
			wantIncomingCapture: true,
		},
		{
			name:                "SendGrid spam report",
			secret:              bwSendGridSecret,
			payload:             sgComplaint,
			header:              sgComplaintHeader,
			wantStatus:          http.StatusOK,
			wantBounceType:      models.BounceTypeComplaint,
			wantSuppressKind:    models.SuppressionKindComplaint,
			wantEventType:       models.EmailEventComplained,
			wantIncomingCapture: true,
		},
		{
			name:                "Postmark hard bounce",
			secret:              bwPostmarkSecret,
			payload:             []byte(`{"RecordType":"Bounce","ID":42001,"Type":"HardBounce","TypeCode":1,"Name":"Hard bounce","Tag":"posta-test","MessageID":"em-uuid-1","Metadata":{"email_uuid":"em-uuid-1"},"BouncedAt":"2026-05-01T10:00:00Z","Description":"","Details":"smtp;550 5.1.1 unknown recipient","Email":"gone@example.com"}`),
			header:              map[string]string{"X-Postmark-Webhook": bwPostmarkSecret},
			wantStatus:          http.StatusOK,
			wantBounceType:      models.BounceTypeHard,
			wantSuppressKind:    models.SuppressionKindBounce,
			wantEventType:       models.EmailEventBounced,
			wantIncomingCapture: true,
		},
		{
			name:                "Postmark spam complaint",
			secret:              bwPostmarkSecret,
			payload:             []byte(`{"RecordType":"SpamComplaint","ID":42002,"Type":"SpamComplaint","TypeCode":100000,"Name":"Spam complaint","MessageID":"em-uuid-1","Metadata":{"email_uuid":"em-uuid-1"},"BouncedAt":"2026-05-01T10:02:00Z","Email":"gone@example.com"}`),
			header:              map[string]string{"X-Postmark-Webhook": bwPostmarkSecret},
			wantStatus:          http.StatusOK,
			wantBounceType:      models.BounceTypeComplaint,
			wantSuppressKind:    models.SuppressionKindComplaint,
			wantEventType:       models.EmailEventComplained,
			wantIncomingCapture: true,
		},
		{
			name:                "Mailgun permanent bounce",
			secret:              bwMailgunSecret,
			payload:             bwMailgunFixture(t, bwMailgunSecret, "bounced", "permanent"),
			wantStatus:          http.StatusOK,
			wantBounceType:      models.BounceTypeHard,
			wantSuppressKind:    models.SuppressionKindBounce,
			wantEventType:       models.EmailEventBounced,
			wantIncomingCapture: true,
		},
		{
			name:                "Mailgun complaint",
			secret:              bwMailgunSecret,
			payload:             bwMailgunFixture(t, bwMailgunSecret, "complained", ""),
			wantStatus:          http.StatusOK,
			wantBounceType:      models.BounceTypeComplaint,
			wantSuppressKind:    models.SuppressionKindComplaint,
			wantEventType:       models.EmailEventComplained,
			wantIncomingCapture: true,
		},
		{
			name:                "Mailgun temporary bounce records without suppression",
			secret:              bwMailgunSecret,
			payload:             bwMailgunFixture(t, bwMailgunSecret, "bounced", "temporary"),
			wantStatus:          http.StatusOK,
			wantEventType:       models.EmailEventBounced,
			wantIncomingCapture: true,
		},
		{
			name:       "SES tampered signature refused",
			secret:     bwSESSecret,
			payload:    bwSNSFixture(t, "wrong-topic-secret", bwSESMessage("Bounce"), "sns-t-1"),
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "SendGrid wrong key refused",
			secret:     bwSendGridSecret,
			payload:    sgTampered,
			header:     sgTamperedHeader,
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "unconfigured provider answers 501",
			payload:    bwSNSFixture(t, bwSESSecret, bwSESMessage("Bounce"), "sns-u-1"),
			wantStatus: http.StatusNotImplemented,
		},
		{
			name:       "unrecognized shape refused",
			payload:    []byte(`{"foo":"bar"}`),
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "oversized payload refused",
			payload:    []byte(`{"padding":"` + strings.Repeat("x", maxProviderEventPayload) + `"}`),
			wantStatus: http.StatusRequestEntityTooLarge,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Configure only the secret the case names; the unconfigured case
			// runs with an empty map and must answer 501.
			cfg := map[string]provider_events.ProviderConfig{}
			if tc.secret != "" {
				if adapter := detectProviderPayload(tc.payload); adapter != nil {
					cfg[adapter.Name()] = provider_events.ProviderConfig{Secret: tc.secret}
				} else {
					t.Fatalf("fixture not recognized as a provider payload: %s", tc.name)
				}
			}
			env := newBWEnv(t)
			rec := bwPost(t, bwWebhookServer(t, env, cfg), "/api/v1/webhooks/bounce", tc.payload, tc.header)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d (body %s), want %d", rec.Code, rec.Body.String(), tc.wantStatus)
			}

			// Refused payloads must persist nothing at all.
			if tc.wantStatus != http.StatusOK {
				if !env.cap.empty() {
					t.Fatalf("refused payload persisted data: bounces=%d suppressions=%d events=%d incoming=%d updates=%d",
						len(env.cap.bounces), len(env.cap.suppressions), len(env.cap.emailEvents), len(env.cap.incoming), len(env.cap.updates))
				}
				return
			}

			if tc.wantBounceType == "" {
				if len(env.cap.bounces) != 0 {
					t.Fatalf("bounce rows = %d, want 0", len(env.cap.bounces))
				}
			} else {
				if len(env.cap.bounces) != 1 || env.cap.bounces[0].Type != tc.wantBounceType {
					t.Fatalf("bounce rows = %+v, want one %s row", env.cap.bounces, tc.wantBounceType)
				}
			}
			if tc.wantSuppressKind == "" {
				if len(env.cap.suppressions) != 0 {
					t.Fatalf("suppression rows = %d, want 0", len(env.cap.suppressions))
				}
			} else {
				if len(env.cap.suppressions) != 1 || env.cap.suppressions[0].Kind != tc.wantSuppressKind {
					t.Fatalf("suppression rows = %+v, want one %s row", env.cap.suppressions, tc.wantSuppressKind)
				}
			}
			if tc.wantEventType == "" {
				if len(env.cap.emailEvents) != 0 {
					t.Fatalf("timeline rows = %d, want 0", len(env.cap.emailEvents))
				}
			} else {
				if len(env.cap.emailEvents) != 1 || env.cap.emailEvents[0].Type != tc.wantEventType {
					t.Fatalf("timeline rows = %+v, want one %s row", env.cap.emailEvents, tc.wantEventType)
				}
			}
			if tc.wantIncomingCapture != (len(env.cap.incoming) > 0) {
				t.Fatalf("incoming captures = %d, wantCapture %v", len(env.cap.incoming), tc.wantIncomingCapture)
			}
		})
	}
}
