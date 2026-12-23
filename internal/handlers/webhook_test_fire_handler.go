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
	"fmt"
	"strings"

	"github.com/goposta/posta/internal/dto"
	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/audit"
	"github.com/goposta/posta/internal/services/webhook"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
)

// WebhookTestFireHandler serves the webhook test-fire endpoint (GAP-18
// residual, RF-F056): dispatch a representative sample event to one webhook
// endpoint through the real dispatcher, so an operator can verify the
// endpoint's reachability, signature verification and payload handling
// without firing a real campaign or message.
type WebhookTestFireHandler struct {
	webhookRepo *repositories.WebhookRepository
	dispatcher  *webhook.Dispatcher
	audit       *audit.Logger
}

func NewWebhookTestFireHandler(
	webhookRepo *repositories.WebhookRepository,
	dispatcher *webhook.Dispatcher,
	auditLogger *audit.Logger,
) *WebhookTestFireHandler {
	return &WebhookTestFireHandler{webhookRepo: webhookRepo, dispatcher: dispatcher, audit: auditLogger}
}

type TestFireWebhookRequest struct {
	ID int `param:"id"`
	// Body is optional — send at least {} to use the endpoint's first
	// subscribed event and an empty sender.
	Body struct {
		// Event picks the sample event. Empty selects the endpoint's first
		// subscribed event.
		Event string `json:"event"`
		// From exercises the endpoint's sender filters exactly like a live
		// dispatch would; empty passes any filter set.
		From string `json:"from"`
	} `json:"body"`
}

// WebhookTestFireResponse reports what the test fire did. Status and
// HTTPStatusCode mirror the delivery-history fields; Filtered marks a sample
// the endpoint's sender filters excluded (nothing was sent, no delivery row).
type WebhookTestFireResponse struct {
	WebhookID      uint                         `json:"webhook_id"`
	Event          string                       `json:"event"`
	DeliveryID     uint                         `json:"delivery_id"`
	Status         models.WebhookDeliveryStatus `json:"status"`
	HTTPStatusCode int                          `json:"http_status_code"`
	ErrorMessage   string                       `json:"error_message,omitempty"`
	Filtered       bool                         `json:"filtered"`
}

// Test dispatches one sample event to the webhook endpoint. The send goes
// through the dispatcher's real delivery path — the sender-filter gate, the
// timestamped signature, the static SSRF gate and the guarded transport — and
// the attempt is recorded in the delivery history under the synthetic
// webhook.TestFireEvent event name. One attempt, no retries.
func (h *WebhookTestFireHandler) Test(c *okapi.Context, req *TestFireWebhookRequest) error {
	if err := requireEdit(c); err != nil {
		return c.AbortForbidden("Insufficient workspace permissions", err)
	}

	wh, err := h.webhookRepo.FindByID(uint(req.ID))
	if err != nil || wh == nil || !ownsResource(c, wh.UserID, wh.WorkspaceID) {
		return c.AbortNotFound("webhook not found")
	}

	event := strings.TrimSpace(req.Body.Event)
	if event == "" {
		if len(wh.Events) == 0 {
			return c.AbortBadRequest("this webhook has no subscribed events to sample")
		}
		event = wh.Events[0]
	} else {
		if !containsString(dto.WebhookEventNames(), event) {
			return c.AbortBadRequest("unknown webhook event: " + event)
		}
		if len(wh.Events) > 0 && !containsString(wh.Events, event) {
			return c.AbortBadRequest("this webhook is not subscribed to " + event)
		}
	}

	body, found := webhook.SampleEventBody(event)
	if !found {
		return c.AbortBadRequest("no sample payload available for " + event)
	}

	result, err := h.dispatcher.TestFire(*wh, body, strings.TrimSpace(req.Body.From))
	if err != nil {
		return c.AbortInternalServerError("failed to send the test event")
	}

	if h.audit != nil {
		message := fmt.Sprintf("test event %s sent to webhook %s — outcome %s (HTTP %d)", event, wh.URL, result.Status, result.StatusCode)
		if result.Filtered {
			message = fmt.Sprintf("test event %s for webhook #%d was excluded by its sender filters — nothing sent", event, wh.ID)
		}
		h.audit.LogCtx(c, "webhook.test_fired", message, map[string]any{
			"webhook_id":       wh.ID,
			"event":            event,
			"filtered":         result.Filtered,
			"outcome":          string(result.Status),
			"http_status_code": result.StatusCode,
			"delivery_id":      result.DeliveryID,
		})
	}

	return ok(c, WebhookTestFireResponse{
		WebhookID:      wh.ID,
		Event:          event,
		DeliveryID:     result.DeliveryID,
		Status:         result.Status,
		HTTPStatusCode: result.StatusCode,
		ErrorMessage:   result.Error,
		Filtered:       result.Filtered,
	})
}

// containsString reports whether list contains value exactly.
func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}
