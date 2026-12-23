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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/goposta/posta/internal/metrics"
	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/emailhistory"
	"github.com/goposta/posta/internal/services/provider_events"
	"github.com/goposta/posta/internal/services/webhook"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/logger"
	"github.com/jkaninda/okapi"
)

// BounceWebhookHandler processes inbound bounce notifications posted to the
// legacy POST /webhooks/bounce endpoint.
//
// RF-F053 brought it to parity with the authenticated POST /bounces: the same
// side-effect chain (a bounces row, auto-suppression on hard bounce or
// complaint with the complaint kind, the complained timeline event, the
// email.complained emission) runs beside the marking it always did, and
// ESP-specific payload shapes (SES/SNS, SendGrid, Postmark, Mailgun — audit
// G-H NV-5) are accepted beside the flat legacy shape, verified with the
// provider webhook endpoint's posture: no configured secret answers 501, the
// adapter verifies the signature over the byte-exact body (401 on mismatch),
// the 2 MiB cap holds, and nothing is persisted before verification.
type BounceWebhookHandler struct {
	subscriberRepo *repositories.SubscriberRepository
	emailRepo      *repositories.EmailRepository
	messageRepo    *repositories.CampaignMessageRepository
	incomingRepo   *repositories.IncomingWebhookEventRepository
	recorder       *emailhistory.Recorder

	// chain carries the POST /bounces side-effect repositories used for the
	// flat legacy shape (RF-F053).
	chain bounceSideEffectChain

	// ingestor consumes normalized provider events for the ESP-specific
	// payload shapes — the same ingestion service the provider webhook
	// endpoint uses, so both paths apply identical side effects.
	ingestor ProviderEventIngestor

	// secrets holds the per-provider signing material for those shapes. A
	// provider without a configured secret answers 501.
	secrets map[string]provider_events.ProviderConfig

	// lookupEmail resolves an email UUID; a test seam over
	// emailRepo.FindByUUID.
	lookupEmail func(uuid string) (*models.Email, error)
}

func NewBounceWebhookHandler(
	subscriberRepo *repositories.SubscriberRepository,
	emailRepo *repositories.EmailRepository,
	messageRepo *repositories.CampaignMessageRepository,
) *BounceWebhookHandler {
	h := &BounceWebhookHandler{
		subscriberRepo: subscriberRepo,
		emailRepo:      emailRepo,
		messageRepo:    messageRepo,
	}
	if emailRepo != nil {
		h.lookupEmail = emailRepo.FindByUUID
	}
	return h
}

// SetIncomingWebhookRepo wires the store for raw bounce payloads, captured
// before processing. Nil (the default) skips the capture.
func (h *BounceWebhookHandler) SetIncomingWebhookRepo(r *repositories.IncomingWebhookEventRepository) {
	h.incomingRepo = r
}

// SetRecorder wires the message-history event recorder so bounces of known
// messages land on the timeline. Nil (the default) disables that recording.
func (h *BounceWebhookHandler) SetRecorder(r *emailhistory.Recorder) {
	h.recorder = r
}

// SetBounceRepo wires the bounces store, so legacy reports record the same row
// the authenticated POST /bounces records (RF-F053). Nil (the default) skips
// that.
func (h *BounceWebhookHandler) SetBounceRepo(r *repositories.BounceRepository) {
	h.chain.bounceRepo = r
}

// SetSuppressionRepo wires the suppression store behind the chain's
// auto-suppression (RF-F053). Nil (the default) skips that.
func (h *BounceWebhookHandler) SetSuppressionRepo(r *repositories.SuppressionRepository) {
	h.chain.suppressionRepo = r
}

// SetDispatcher wires the outbound webhook dispatcher behind the chain's
// email.complained emission. Nil (the default) leaves the emission riding
// RF-F099.
func (h *BounceWebhookHandler) SetDispatcher(d *webhook.Dispatcher) {
	h.chain.dispatcher = d
}

// SetIngestor wires the provider-event ingestion service used for the
// ESP-specific payload shapes (the same service instance the provider webhook
// endpoint uses). Nil (the default) leaves those shapes unsupported.
func (h *BounceWebhookHandler) SetIngestor(ingestor ProviderEventIngestor) {
	h.ingestor = ingestor
}

// SetProviderSecrets wires the per-provider signing material for the
// ESP-specific payload shapes. A provider without a configured secret answers
// 501 — like the provider webhook endpoint.
func (h *BounceWebhookHandler) SetProviderSecrets(secrets map[string]provider_events.ProviderConfig) {
	h.secrets = secrets
}

// WithEmailLookup overrides the email resolution seam (tests).
func (h *BounceWebhookHandler) WithEmailLookup(fn func(uuid string) (*models.Email, error)) {
	h.lookupEmail = fn
}

// BounceNotification is the legacy flat bounce report. Body also carries the
// byte-exact request body, so ESP-specific payload shapes posted to the same
// endpoint can be recognized and verified — they cannot bind into typed
// fields (SendGrid posts a JSON array).
type BounceNotification struct {
	Body bounceNotificationBody `json:"body"`
}

// bounceNotificationBody is the flat legacy payload plus the captured raw
// body. UnmarshalJSON stores the byte-exact bytes before decoding the flat
// fields, so okapi's typed binding never loses them.
type bounceNotificationBody struct {
	Email     string `json:"email" doc:"Bounced email address"`
	Type      string `json:"type" doc:"Bounce type: hard, soft or complaint"`
	EmailUUID string `json:"email_id" doc:"UUID of the original email"`
	Reason    string `json:"reason" doc:"Bounce reason"`

	// Raw is the byte-exact request body, set by UnmarshalJSON. Empty when the
	// body was oversized, malformed, or not JSON.
	Raw []byte `json:"-"`
	// Oversized flags a body beyond the 2 MiB webhook cap; the handler refuses
	// it before anything is read or persisted.
	Oversized bool `json:"-"`
}

// UnmarshalJSON captures the byte-exact body before decoding the flat legacy
// fields, so ESP-specific payload shapes survive the typed binding.
func (b *bounceNotificationBody) UnmarshalJSON(data []byte) error {
	*b = bounceNotificationBody{}
	if string(data) == "null" {
		return nil
	}
	if len(data) > maxProviderEventPayload {
		b.Oversized = true
		return nil
	}
	b.Raw = append(b.Raw, data...)
	var flat struct {
		Email     string `json:"email"`
		Type      string `json:"type"`
		EmailUUID string `json:"email_id"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal(data, &flat); err == nil {
		b.Email, b.Type, b.EmailUUID, b.Reason = flat.Email, flat.Type, flat.EmailUUID, flat.Reason
	}
	return nil
}

type BounceResponse struct {
	Processed bool   `json:"processed"`
	Action    string `json:"action"`
}

func (h *BounceWebhookHandler) HandleBounce(c *okapi.Context, req *BounceNotification) error {
	if req.Body.Oversized {
		return c.AbortRequestEntityTooLarge("payload exceeds the 2 MiB limit")
	}
	// ESP-specific payloads first (SNS envelope, SendGrid event array, Postmark
	// or Mailgun object): they dispatch through the provider's own adapter,
	// under the provider webhook's verification posture. Postmark carries an
	// "email" field, so shape detection must run before the flat shape's
	// required-email check. detectProviderPayload is key-case-sensitive and
	// returns nil for the flat legacy shape.
	if adapter := detectProviderPayload(req.Body.Raw); adapter != nil {
		return h.handleProviderPayload(c, adapter, req.Body.Raw, c.Request().Header)
	}
	email := strings.ToLower(strings.TrimSpace(req.Body.Email))
	if email == "" {
		return c.AbortBadRequest("email is required")
	}

	bounceType := req.Body.Type
	if bounceType == "" {
		bounceType = bounceTypeHard
	}
	if !validBounceTypes[bounceType] {
		return c.AbortBadRequest("invalid bounce type. Valid types: hard, soft, complaint")
	}

	action := "recorded"

	// Resolve the message the bounce refers to before processing, so the raw
	// payload can be stored with its message already attached.
	em := h.resolveEmail(req.Body.EmailUUID)

	// Capture the payload before processing so nothing is lost when
	// resolution or the downstream updates fail. EmailUUID is only set when it
	// actually resolved — the column is a real uuid and a caller-supplied
	// string may not be one; the raw reference stays in message_id.
	var stored *models.IncomingWebhookEvent
	if h.incomingRepo != nil {
		raw, _ := json.Marshal(req)
		stored = &models.IncomingWebhookEvent{
			Source:     "bounce",
			Type:       "bounced",
			Recipient:  email,
			MessageID:  req.Body.EmailUUID,
			RawPayload: string(raw),
		}
		if bounceType == bounceTypeComplaint {
			stored.Type = "complained"
		}
		if em != nil {
			stored.EmailUUID = em.UUID
		}
		if err := h.incomingRepo.Create(stored); err != nil {
			logger.Warn("bounce webhook: failed to store raw payload", "error", err)
			stored = nil
		} else if req.Body.EmailUUID != "" && em == nil {
			// The payload named a message we could not resolve: keep the
			// capture searchable with the reason it went nowhere.
			_ = h.incomingRepo.SetProcessError(stored.ID, "email_id did not resolve to a known message")
		}
	}

	// The POST /bounces side-effect chain (RF-F053): the bounces row and the
	// auto-suppression on hard bounce or complaint, owned by the message's
	// user and workspace — the webhook has no caller scope of its own.
	if em != nil {
		bounceTypeModel := models.BounceType(bounceType)
		if _, err := h.chain.recordBounceRow(em, email, bounceTypeModel, req.Body.Reason); err != nil {
			logger.Warn("bounce webhook: failed to record bounce row", "error", err)
		} else {
			metrics.IncrementBounce(bounceType)
		}
		if bounceType == bounceTypeHard || bounceType == bounceTypeComplaint {
			h.chain.suppressOnBounce(em.UserID, em.WorkspaceID, email, bounceTypeModel)
		}
	}

	// Mark subscribers: bounced for hard bounces, complained for complaints
	// (across all scopes).
	if bounceType == bounceTypeHard || bounceType == bounceTypeComplaint {
		status := models.SubscriberStatusBounced
		markedAction := "subscriber_bounced"
		if bounceType == bounceTypeComplaint {
			status = models.SubscriberStatusComplained
			markedAction = "complaint_recorded"
		}
		if h.markSubscribers(email, status) {
			action = markedAction
		}
	}

	// Update campaign message if email UUID is provided. A complaint stamps
	// complained_at on the timeline instead — the message was not bounced.
	if em != nil && bounceType != bounceTypeComplaint {
		if msg, err := h.messageRepo.FindByEmailID(em.ID); err == nil {
			_ = h.messageRepo.UpdateBouncedAt(msg.ID)
			action = "message_bounced"
		}
	}

	// Record the bounce or complaint on the message-history timeline. The
	// payload hash dedups provider retries of the same report.
	if em != nil {
		reason := strings.TrimSpace(req.Body.Reason)
		if reason == "" {
			reason = "bounce reported by provider (" + bounceType + ")"
		}
		if bounceType == bounceTypeComplaint {
			h.recordComplainedEvent(em, email, reason, payloadFingerprint(req))
		} else {
			emailhistory.RecordBounced(h.recorder, em, reason, payloadFingerprint(req),
				map[string]any{"bounce_type": bounceType, "source": "bounce_webhook"})
		}
	}

	// Complaints mirror the authenticated POST /bounces' email.complained
	// emission; without a wired dispatcher it rides RF-F099.
	if em != nil && bounceType == bounceTypeComplaint {
		h.chain.emitComplained(em, email)
	}

	logger.Info("bounce processed", "email", email, "type", bounceType, "action", action)
	return ok(c, BounceResponse{Processed: true, Action: action})
}

// markSubscribers sets one status on every subscriber row carrying this email,
// across all scopes (the bounce-webhook pattern). Reports whether the lookup
// ran.
func (h *BounceWebhookHandler) markSubscribers(email string, status models.SubscriberStatus) bool {
	var subscribers []models.Subscriber
	if err := h.subscriberRepo.FindAllByEmail(email, &subscribers); err != nil {
		return false
	}
	now := time.Now()
	for i := range subscribers {
		if subscribers[i].Status != status {
			subscribers[i].Status = status
			subscribers[i].UpdatedAt = &now
			_ = h.subscriberRepo.Update(&subscribers[i])
		}
	}
	return true
}

// recordComplainedEvent records the complained timeline row for a complaint
// reported through the legacy webhook (RF-F053): the same EmailEventComplained
// row the provider-event complaint chain records, deduped on the payload
// fingerprint so provider retries of the same report collapse.
func (h *BounceWebhookHandler) recordComplainedEvent(em *models.Email, recipient, reason, providerEventID string) {
	if h.recorder == nil {
		return
	}
	h.recorder.Record(context.Background(), emailhistory.EventInput{
		EmailUUID:       em.UUID,
		WorkspaceID:     em.WorkspaceID,
		Type:            models.EmailEventComplained,
		ProviderEventID: providerEventID,
		Recipient:       recipient,
		Error:           reason,
		Metadata:        map[string]any{"bounce_type": bounceTypeComplaint, "source": "bounce_webhook"},
	})
}

// handleProviderPayload processes an ESP-specific payload posted to the legacy
// endpoint through the provider's own adapter, under the provider webhook
// endpoint's security posture: no configured secret answers 501, the adapter
// verifies the signature over the byte-exact body (401 on mismatch), and
// nothing is persisted before verification. The normalized events then go to
// the same ingestion service the provider webhook endpoint uses, so both
// paths apply identical side effects (RF-F053 payload parity).
func (h *BounceWebhookHandler) handleProviderPayload(c *okapi.Context, adapter provider_events.ProviderAdapter, raw []byte, headers http.Header) error {
	config, configured := h.secrets[adapter.Name()]
	if !configured || config.Secret == "" {
		return c.AbortNotImplemented("provider webhook is not configured (set the provider secret environment variable)")
	}
	if err := adapter.VerifySignature(raw, headers, config); err != nil {
		return c.AbortUnauthorized("provider signature verification failed", err)
	}
	events, err := adapter.ParseEvent(raw)
	if err != nil {
		return c.AbortBadRequest("failed to parse the provider payload", err)
	}
	if h.ingestor != nil {
		h.ingestor.Ingest(c.Request().Context(), events, string(raw))
	}
	return ok(c, BounceResponse{Processed: true, Action: "recorded"})
}

// detectProviderPayload recognizes the ESP-specific payload shapes the
// provider webhook endpoint serves, so the legacy endpoint can accept them
// beside its flat shape (audit G-H NV-5): an SNS envelope (SES), a JSON event
// array (SendGrid), a Postmark object (RecordType) and a Mailgun event object
// (signature fields). Keys are probed on a raw map — struct-field matching is
// case-insensitive and would mistake the flat shape's "type" for an SNS
// "Type". Returns nil for everything else, malformed bodies included.
func detectProviderPayload(raw []byte) provider_events.ProviderAdapter {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil
	}
	if trimmed[0] == '[' {
		// SendGrid posts an RFC-style JSON array of event objects.
		return provider_events.Adapter("sendgrid")
	}
	if trimmed[0] != '{' {
		return nil
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &probe); err != nil {
		return nil
	}
	if _, ok := probe["RecordType"]; ok {
		// Postmark first: every Postmark event carries RecordType, and its
		// real-world payloads ALSO carry a "Type" (the bounce type) — a
		// plain "Type" probe alone would misfile Postmark under SES. A real
		// SNS envelope never carries RecordType.
		return provider_events.Adapter("postmark")
	}
	if _, ok := probe["Type"]; ok {
		// An SNS envelope: Notification, or a (un)subscription confirmation.
		return provider_events.Adapter("ses")
	}
	if _, ok := probe["signature"]; ok {
		// Mailgun signs both encodings — flat v1 fields or the nested v5
		// signature object — and both carry a top-level event name.
		if _, ok := probe["token"]; ok {
			return provider_events.Adapter("mailgun")
		}
		if _, ok := probe["event"]; ok {
			return provider_events.Adapter("mailgun")
		}
	}
	return nil
}

// resolveEmail looks up the message a bounce payload refers to. Returns nil
// when the payload carries no reference or the reference does not resolve.
func (h *BounceWebhookHandler) resolveEmail(emailUUID string) *models.Email {
	if emailUUID == "" || h.lookupEmail == nil {
		return nil
	}
	em, err := h.lookupEmail(emailUUID)
	if err != nil {
		return nil
	}
	return em
}

// payloadFingerprint hashes the payload so retries of an identical bounce
// report dedup on the timeline instead of piling up rows.
func payloadFingerprint(req *BounceNotification) string {
	raw, err := json.Marshal(req)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
