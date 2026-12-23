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
	"fmt"
	"time"

	"github.com/jkaninda/logger"

	"github.com/goposta/posta/internal/dto"
	"github.com/goposta/posta/internal/models"
)

// TestFireEvent is the delivery-history event name recorded on test-fire
// deliveries (GAP-18 residual). It is deliberately not a subscribable event
// name, so an operator scanning the delivery history can tell a synthetic
// test-fire apart from live event traffic at a glance.
const TestFireEvent = "test.fire"

// TestFireResult reports the outcome of one test-fire delivery.
type TestFireResult struct {
	// DeliveryID is the recorded webhook_deliveries row (0 when delivery
	// recording is disabled).
	DeliveryID uint
	// StatusCode is the HTTP status the endpoint answered (0 when the request
	// never left or the endpoint blocked the policy).
	StatusCode int
	// Status is the delivery outcome, mirroring the live-delivery statuses.
	Status models.WebhookDeliveryStatus
	// Error carries the sanitized failure reason (never transport internals).
	Error string
	// Filtered reports that the endpoint's sender filters excluded the sample
	// event, so nothing was sent and nothing was recorded — the same outcome
	// a live event with this sender would have.
	Filtered bool
}

// TestFire sends one representative sample payload to the SINGLE endpoint wh
// through the real delivery path, synchronously: the same sender-filter gate
// as DispatchJSON, the same signed post() as every other delivery — the
// timestamped HMAC signature (GAP-14), the static SSRF URL gate and the
// guarded (or pinned-proxy) transport — with one attempt and no retries, so
// an operator gets fast feedback instead of a retry loop. The attempt is
// recorded in the delivery history under the synthetic TestFireEvent name and
// carries the exact payload that was sent.
func (d *Dispatcher) TestFire(wh models.Webhook, body []byte, fromAddr string) (*TestFireResult, error) {
	if !matchesFilters(wh.Filters, fromAddr) {
		return &TestFireResult{Filtered: true}, nil
	}

	start := time.Now()
	attemptedAt := time.Now().UTC()
	statusCode, responseBody, err := d.post(wh.URL, wh.Secret, body)

	result := &TestFireResult{StatusCode: statusCode, Status: models.WebhookDeliveryFailed}
	switch {
	case err != nil:
		result.Error = SanitizeDeliveryError(err.Error())
	case statusCode >= 400:
		result.Error = fmt.Sprintf("HTTP %d", statusCode)
	default:
		result.Status = models.WebhookDeliverySuccess
	}

	// The delivery row is the history record of the test fire: same table,
	// same shape as live deliveries, distinguishable by its event name.
	delivery := d.recordDelivery(wh.UserID, wh.ID, wh.WorkspaceID, TestFireEvent, result.Status, statusCode, result.Error, 1, body)
	if delivery != nil && d.attemptRepo != nil {
		recorded := models.WebhookDeliveryAttempt{
			DeliveryID:   delivery.ID,
			Attempt:      1,
			StatusCode:   statusCode,
			ResponseBody: responseBody,
			CreatedAt:    attemptedAt,
		}
		if err != nil {
			recorded.Error = SanitizeDeliveryError(err.Error())
		}
		if err := d.attemptRepo.Create(&recorded); err != nil {
			logger.Error("test fire: failed to record attempt", "error", err, "delivery_id", delivery.ID)
		}
	}

	if result.Status == models.WebhookDeliverySuccess {
		if d.onDeliverySuccess != nil {
			d.onDeliverySuccess()
		}
	} else if d.onDeliveryFailed != nil {
		d.onDeliveryFailed()
	}
	if d.onDeliveryDone != nil {
		d.onDeliveryDone(time.Since(start).Seconds())
	}

	return result, nil
}

// SampleEventBody builds a representative sample payload for one subscribable
// event, using the exact outbound shape that event family really carries
// (the dispatcher's own payload structs for the email lifecycle and campaign
// events, the documented dto shapes for the rest) with obviously synthetic
// values. It returns ok=false for event names outside the subscribable
// registry.
func SampleEventBody(event string) ([]byte, bool) {
	now := time.Now().UTC().Format(time.RFC3339)

	var payload any
	switch event {
	case "email.sent", "email.failed":
		payload = Payload{Event: event, EmailID: sampleEmailID, Timestamp: now}
	case "email.inbound":
		payload = dto.InboundWebhookEvent{
			Event:      event,
			Timestamp:  now,
			InboundID:  sampleEmailID,
			From:       sampleSenderAddr,
			To:         []string{sampleRecipient},
			Subject:    "Test-fire sample inbound message",
			TextBody:   samplePayloadText,
			Size:       int64(len(samplePayloadText)),
			Source:     "test-fire",
			ReceivedAt: now,
		}
	case "email.unsubscribed":
		payload = dto.UnsubscribeWebhookEvent{
			Event:     event,
			EmailUUID: sampleEmailID,
			Email:     sampleRecipient,
			Timestamp: now,
		}
	case "email.complained":
		payload = dto.ComplaintWebhookEvent{
			Event:     event,
			EmailUUID: sampleEmailID,
			Email:     sampleRecipient,
			Timestamp: now,
		}
	case "message.received", "message.spam":
		payload = dto.MessageWebhookEvent{
			Event:      event,
			Timestamp:  now,
			MessageID:  sampleEmailID,
			FormID:     sampleEmailID,
			FormName:   "Test-fire sample form",
			SenderName: "Test Fire",
			Subject:    "Test-fire sample message",
			Body:       samplePayloadText,
			Status:     "received",
			ReceivedAt: now,
		}
	case "message.replied", "message.reply_received":
		payload = dto.MessageReplyWebhookEvent{
			Event:     event,
			Timestamp: now,
			MessageID: sampleEmailID,
			ReplyID:   sampleEmailID,
			FormID:    sampleEmailID,
			FormName:  "Test-fire sample form",
			Kind:      "operator",
			From:      sampleSenderAddr,
			To:        sampleRecipient,
			Subject:   "Test-fire sample reply",
			TextBody:  samplePayloadText,
			CreatedAt: now,
		}
	case "campaign.started", "campaign.completed":
		payload = CampaignPayload{
			Event:      event,
			CampaignID: 0,
			Name:       "Test-fire sample campaign",
			Timestamp:  now,
		}
	default:
		return nil, false
	}

	body, err := json.Marshal(payload)
	if err != nil {
		logger.Error("failed to marshal webhook sample payload", "event", event, "error", err)
		return nil, false
	}
	return body, true
}

// samplePayloadText is the synthetic body text the sample payloads carry;
// the inbound sample's announced Size is that same text's len.
const samplePayloadText = "This is a synthetic sample payload from a webhook test fire."

// Synthetic placeholder values for the sample payloads: recognizable in a
// receiver's logs without colliding with real identifiers.
const (
	sampleEmailID    = "test-fire-sample"
	sampleRecipient  = "recipient@example.com"
	sampleSenderAddr = "sender@example.com"
)
