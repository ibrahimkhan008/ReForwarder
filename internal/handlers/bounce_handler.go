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
	"encoding/json"
	"time"

	"github.com/goposta/posta/internal/metrics"
	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/webhook"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
)

const (
	bounceTypeHard      = "hard"
	bounceTypeSoft      = "soft"
	bounceTypeComplaint = "complaint"
)

// validBounceTypes is the closed set of bounce types both ingestion paths —
// the authenticated POST /bounces and the legacy /webhooks/bounce webhook —
// accept (RF-F053 parity).
var validBounceTypes = map[string]bool{bounceTypeHard: true, bounceTypeSoft: true, bounceTypeComplaint: true}

type BounceHandler struct {
	bounceRepo      *repositories.BounceRepository
	suppressionRepo *repositories.SuppressionRepository
	emailRepo       *repositories.EmailRepository
	dispatcher      *webhook.Dispatcher
	// lookupEmail resolves an email UUID; a test seam over
	// emailRepo.FindByUUID.
	lookupEmail func(uuid string) (*models.Email, error)
}
type RecordBounceRequest struct {
	Body struct {
		EmailID   string `json:"email_id" required:"true"`
		Recipient string `json:"recipient" required:"true" format:"email"`
		Type      string `json:"type" required:"true"`
		Reason    string `json:"reason"`
	} `json:"body"`
}

func NewBounceHandler(bounceRepo *repositories.BounceRepository, suppressionRepo *repositories.SuppressionRepository, emailRepo *repositories.EmailRepository, dispatcher *webhook.Dispatcher) *BounceHandler {
	h := &BounceHandler{bounceRepo: bounceRepo, suppressionRepo: suppressionRepo, emailRepo: emailRepo, dispatcher: dispatcher}
	if emailRepo != nil {
		h.lookupEmail = emailRepo.FindByUUID
	}
	return h
}

func (h *BounceHandler) Record(c *okapi.Context, req *RecordBounceRequest) error {
	if err := requireEdit(c); err != nil {
		return c.AbortForbidden("insufficient workspace permissions", err)
	}
	scope := getScope(c)

	if !validBounceTypes[req.Body.Type] {
		return c.AbortBadRequest("invalid bounce type. Valid types: hard, soft, complaint")
	}

	em, err := h.lookupEmail(req.Body.EmailID)
	if err != nil {
		return c.AbortNotFound("email not found")
	}

	bounce, err := h.chain().recordBounceRow(em, req.Body.Recipient, models.BounceType(req.Body.Type), req.Body.Reason)
	if err != nil {
		return c.AbortInternalServerError("failed to record bounce")
	}

	metrics.IncrementBounce(req.Body.Type)

	// Auto-suppress on hard bounce or complaint. Kind is set explicitly so the
	// row is distinguishable from a manual block in the suppression table.
	if req.Body.Type == bounceTypeHard || req.Body.Type == bounceTypeComplaint {
		// Ignore error if already suppressed
		if err := h.suppressionRepo.Create(newAutoSuppression(scope.UserID, scope.WorkspaceID, req.Body.Recipient, models.BounceType(req.Body.Type))); err == nil {
			metrics.IncrementSuppression()
		}
	}

	// Complaint webhook: high-value signal for senders to mirror into their own
	// CRM. Mirrors the email.unsubscribed payload shape.
	if req.Body.Type == bounceTypeComplaint {
		h.chain().emitComplained(em, req.Body.Recipient)
	}

	return created(c, bounce)
}

// bounceSideEffectChain bundles the repositories behind the bounce side
// effects the authenticated POST /bounces and the legacy /webhooks/bounce
// webhook share (RF-F053): the bounces row, the auto-suppression on hard
// bounce or complaint, and the email.complained webhook emission.
type bounceSideEffectChain struct {
	bounceRepo      *repositories.BounceRepository
	suppressionRepo *repositories.SuppressionRepository
	dispatcher      *webhook.Dispatcher
}

// chain exposes this handler's repositories as the shared side-effect chain.
func (h *BounceHandler) chain() bounceSideEffectChain {
	return bounceSideEffectChain{bounceRepo: h.bounceRepo, suppressionRepo: h.suppressionRepo, dispatcher: h.dispatcher}
}

// recordBounceRow records the bounces row both ingestion paths write (RF-F053):
// owned by the message's user and workspace, keyed on the message. A nil
// repository (feature not wired) is a no-op.
func (ch bounceSideEffectChain) recordBounceRow(em *models.Email, recipient string, bounceType models.BounceType, reason string) (*models.Bounce, error) {
	if ch.bounceRepo == nil {
		return nil, nil
	}
	bounce := &models.Bounce{
		UserID:      em.UserID,
		WorkspaceID: em.WorkspaceID,
		EmailID:     em.ID,
		Recipient:   recipient,
		Type:        bounceType,
		Reason:      reason,
	}
	if err := ch.bounceRepo.Create(bounce); err != nil {
		return nil, err
	}
	return bounce, nil
}

// newAutoSuppression builds the auto-suppression row a hard bounce or
// complaint creates — the kind distinguishes it from a manual block, the
// reason names the trigger. This is the exact row POST /bounces writes, and
// the legacy webhook reuses it so both paths suppress alike (RF-F053).
func newAutoSuppression(userID uint, workspaceID *uint, recipient string, bounceType models.BounceType) *models.Suppression {
	kind := models.SuppressionKindBounce
	if bounceType == models.BounceTypeComplaint {
		kind = models.SuppressionKindComplaint
	}
	return &models.Suppression{
		UserID:      userID,
		WorkspaceID: workspaceID,
		Email:       recipient,
		Kind:        kind,
		Reason:      "auto-suppressed: " + string(bounceType) + " bounce",
	}
}

// suppressOnBounce upserts the auto-suppression for one reported bounce and
// counts it. Idempotent: an already-suppressed address is kept as it is. A nil
// repository (feature not wired) is a no-op.
func (ch bounceSideEffectChain) suppressOnBounce(userID uint, workspaceID *uint, recipient string, bounceType models.BounceType) {
	if ch.suppressionRepo == nil {
		return
	}
	if err := ch.suppressionRepo.Upsert(newAutoSuppression(userID, workspaceID, recipient, bounceType)); err == nil {
		metrics.IncrementSuppression()
	}
}

// emitComplained fires the email.complained webhook for a recorded complaint.
// Mirrors the email.unsubscribed payload shape. A nil dispatcher (feature not
// wired) is a no-op — the emission then rides RF-F099.
func (ch bounceSideEffectChain) emitComplained(em *models.Email, addr string) {
	if ch.dispatcher == nil {
		return
	}
	payload := struct {
		Event     string `json:"event"`
		EmailUUID string `json:"email_uuid"`
		Email     string `json:"email"`
		Timestamp string `json:"timestamp"`
	}{
		Event:     "email.complained",
		EmailUUID: em.UUID,
		Email:     addr,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	ch.dispatcher.DispatchJSON(em.UserID, em.WorkspaceID, "email.complained", body, em.Sender)
}

func (h *BounceHandler) List(c *okapi.Context, req *ListRequest) error {
	page, size, offset := normalizePageParams(req.Page, req.Size)

	bounces, total, err := h.bounceRepo.FindByScope(getScope(c), size, offset)
	if err != nil {
		return c.AbortInternalServerError("failed to list bounces")
	}

	return paginated(c, bounces, total, page, size)
}
