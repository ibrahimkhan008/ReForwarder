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

package handlers

import (
	"context"
	"fmt"

	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/audit"
	"github.com/goposta/posta/internal/services/automation"
	"github.com/goposta/posta/internal/services/email"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
)

// GAP-31 / CON-011 — bulk subscriber operations. One workspace-scoped
// endpoint, POST /subscribers/bulk, carries {action, ids|segment_id} and
// performs delete, status change, or static-list add/remove over either an
// explicit ID array or a saved segment's audience. Selectors are capped, the
// mutations run transactionally in bounded chunks, and every action writes
// its own audit event. There is deliberately no per-row detail in the
// response — a per-item outcome summary (requested / affected / skipped with
// reason counts) keeps 1000-row replies readable.

// MaxSubscriberBulkIDs caps the bulk selector — explicit IDs and resolved
// segment audiences alike: an over-size selector is rejected up front instead
// of half-applying.
const MaxSubscriberBulkIDs = 1000

const (
	SubscriberBulkActionDelete     = "delete"
	SubscriberBulkActionStatus     = "status"
	SubscriberBulkActionListAdd    = "list_add"
	SubscriberBulkActionListRemove = "list_remove"
)

const (
	subscriberBulkSelectorIDs     = "ids"
	subscriberBulkSelectorSegment = "segment"
)

// skip-reason keys of the outcome summary
const (
	skipNotFound        = "not_found"
	skipAlreadyInStatus = "already_in_status"
	skipAlreadyMember   = "already_member"
	skipNotMember       = "not_member"
	skipDuplicateID     = "duplicate_id"
	skipInvalidID       = "invalid_id"
)

type SubscriberBulkHandler struct {
	repo              *repositories.SubscriberRepository
	listRepo          *repositories.SubscriberListRepository
	segmentRepo       *repositories.SegmentRepository
	audit             *audit.Logger
	automationTrigger automation.AutomationTrigger
	doiMailer         email.DOIConfirmationSender
	doiLinks          DOIConfirmLinkGenerator
	doiFrom           string
}

func NewSubscriberBulkHandler(
	repo *repositories.SubscriberRepository,
	listRepo *repositories.SubscriberListRepository,
	segmentRepo *repositories.SegmentRepository,
	audit *audit.Logger,
) *SubscriberBulkHandler {
	return &SubscriberBulkHandler{
		repo:        repo,
		listRepo:    listRepo,
		segmentRepo: segmentRepo,
		audit:       audit,
	}
}

// SetAutomationTrigger wires the automation engine behind the unsubscribe
// hook: bulk transitions into unsubscribed enroll the contacts into live
// unsubscribed automations, like the single-item Update. Nil (the default)
// leaves the hook inert.
func (h *SubscriberBulkHandler) SetAutomationTrigger(at automation.AutomationTrigger) {
	h.automationTrigger = at
}

// SetDOIConfirmation wires the double-opt-in seams for bulk list adds (the
// import path's SetListDOIImport posture): memberships on a double-opt-in
// list go pending and each freshly added pending member gets a confirmation
// email. Unwired (the default), memberships still go pending and the
// dashboard's resend action covers them.
func (h *SubscriberBulkHandler) SetDOIConfirmation(mailer email.DOIConfirmationSender, links DOIConfirmLinkGenerator, from string) {
	h.doiMailer = mailer
	h.doiLinks = links
	h.doiFrom = from
}

type SubscriberBulkRequest struct {
	Body struct {
		Action string `json:"action" required:"true" doc:"delete | status | list_add | list_remove"`
		// IDs is the explicit selector: at most MaxSubscriberBulkIDs unique
		// subscriber IDs. Exactly one of ids / segment_id must be set.
		IDs []uint `json:"ids" doc:"explicit subscriber IDs; either ids or segment_id"`
		// SegmentID resolves the selector through a saved segment's live
		// audience (the same evaluator the segment preview counts). The
		// resolved audience must fit the cap.
		SegmentID uint   `json:"segment_id" doc:"resolve the selector through a saved segment; either ids or segment_id"`
		Status    string `json:"status" doc:"target status for the status action: subscribed | unsubscribed | bounced | complained"`
		ListID    uint   `json:"list_id" doc:"target static list for the list_add / list_remove actions"`
	} `json:"body"`
}

// SubscriberBulkResult is the per-item outcome summary of a bulk operation.
// Requested counts the raw selector entries; every entry lands in exactly
// one bucket — Affected, or one of the SkipReasons — so Skipped is always
// Requested - Affected.
type SubscriberBulkResult struct {
	Action    string `json:"action"`
	Selector  string `json:"selector"`
	Requested int    `json:"requested"`
	Affected  int    `json:"affected"`
	Skipped   int    `json:"skipped"`
	// SkipReasons breaks the skipped tail down by reason (not_found,
	// already_in_status, already_member, not_member, duplicate_id,
	// invalid_id).
	SkipReasons map[string]int `json:"skip_reasons,omitempty"`
	// Status echoes the target for the status action; ListID echoes the
	// target for the list actions.
	Status string `json:"status,omitempty"`
	ListID uint   `json:"list_id,omitempty"`
	// MembersAdded / MembersRemoved name the membership change of the list
	// actions (BulkImportResult's vocabulary); for those actions Affected
	// carries the same count. ConfirmationsSent counts the double-opt-in
	// emails enqueued for freshly added pending members.
	MembersAdded      int `json:"members_added,omitempty"`
	MembersRemoved    int `json:"members_removed,omitempty"`
	ConfirmationsSent int `json:"confirmations_sent,omitempty"`
}

// subscriberBulkStatuses is the domain's status enum — the bulk status change
// accepts exactly these values (internal/models/subscriber.go).
var subscriberBulkStatuses = map[models.SubscriberStatus]struct{}{
	models.SubscriberStatusSubscribed:   {},
	models.SubscriberStatusUnsubscribed: {},
	models.SubscriberStatusBounced:      {},
	models.SubscriberStatusComplained:   {},
}

// Bulk runs one bulk operation over one selector.
func (h *SubscriberBulkHandler) Bulk(c *okapi.Context, req *SubscriberBulkRequest) error {
	if err := requireEdit(c); err != nil {
		return c.AbortForbidden("Insufficient workspace permissions", err)
	}
	scope := getScope(c)

	sel, resolved := h.resolveSelector(c, req, scope)
	if !resolved {
		return nil
	}
	if len(sel.ids) == 0 {
		// A segment matching nothing: a successful no-op, not an error. (An
		// unusable explicit selector aborts inside resolveSelector instead.)
		return ok(c, SubscriberBulkResult{Action: req.Body.Action, Selector: sel.selector})
	}

	var result SubscriberBulkResult
	switch req.Body.Action {
	case SubscriberBulkActionDelete:
		res, a := h.bulkDelete(c, scope, sel)
		if !a {
			return nil
		}
		result = res
	case SubscriberBulkActionStatus:
		res, a := h.bulkStatus(c, scope, req, sel)
		if !a {
			return nil
		}
		result = res
	case SubscriberBulkActionListAdd:
		res, a := h.bulkListAdd(c, scope, req, sel)
		if !a {
			return nil
		}
		result = res
	case SubscriberBulkActionListRemove:
		res, a := h.bulkListRemove(c, scope, req, sel)
		if !a {
			return nil
		}
		result = res
	default:
		return c.AbortBadRequest("unknown bulk action; want delete, status, list_add or list_remove")
	}
	result.Action = req.Body.Action
	result.Selector = sel.selector
	return ok(c, result)
}

// bulkSelection is a validated selector: the deduped candidate IDs, the raw
// requested count the summary accounts against, and the skip tail the
// dedupe produced.
type bulkSelection struct {
	selector     string
	ids          []uint
	rawRequested int
	skipReasons  map[string]int
}

// resolveSelector validates and resolves {ids | segment_id} into the
// deduped, capped candidate ID list. The boolean is false when the request
// was aborted (okapi's Abort helpers write the response and return a nil
// error, so the caller must stop on !ok, not on err).
func (h *SubscriberBulkHandler) resolveSelector(c *okapi.Context, req *SubscriberBulkRequest, scope repositories.ResourceScope) (bulkSelection, bool) {
	sel := bulkSelection{skipReasons: map[string]int{}}

	hasIDs := len(req.Body.IDs) > 0
	hasSegment := req.Body.SegmentID > 0
	if hasIDs == hasSegment {
		_ = c.AbortBadRequest("provide exactly one selector: ids or segment_id")
		return sel, false
	}

	if hasSegment {
		segment, err := h.segmentRepo.FindByID(req.Body.SegmentID)
		if err != nil || !ownsResource(c, segment.UserID, segment.WorkspaceID) {
			_ = c.AbortNotFound("segment not found")
			return sel, false
		}
		// The live audience resolves through the segment engine — the same
		// evaluator the segment preview counts, so a segment-scoped bulk
		// matches the preview count exactly.
		members, total, err := h.segmentRepo.FindSubscribersByCondition(scope, segment.Condition, MaxSubscriberBulkIDs, 0)
		if err != nil {
			_ = c.AbortInternalServerError("failed to resolve the segment audience")
			return sel, false
		}
		if total > MaxSubscriberBulkIDs {
			_ = c.AbortBadRequest(fmt.Sprintf(
				"segment matches %d subscribers, over the bulk cap of %d; narrow the segment or select ids instead",
				total, MaxSubscriberBulkIDs))
			return sel, false
		}
		ids := make([]uint, 0, len(members))
		for i := range members {
			ids = append(ids, members[i].ID)
		}
		sel.selector = subscriberBulkSelectorSegment
		sel.ids = ids
		sel.rawRequested = len(ids)
		return sel, true
	}

	sel.selector = subscriberBulkSelectorIDs
	sel.rawRequested = len(req.Body.IDs)
	sel.ids, sel.skipReasons = analyzeBulkIDs(req.Body.IDs)
	if len(sel.ids) > MaxSubscriberBulkIDs {
		_ = c.AbortBadRequest(fmt.Sprintf(
			"bulk selector carries %d unique ids, over the cap of %d",
			len(sel.ids), MaxSubscriberBulkIDs))
		return sel, false
	}
	if len(sel.ids) == 0 {
		_ = c.AbortBadRequest("ids carries no usable subscriber ids")
		return sel, false
	}
	return sel, true
}

// analyzeBulkIDs splits a raw explicit selector into the unique non-zero
// candidate IDs (first-seen order) and the skip tail: repeated entries and
// zero IDs, which can never reference a row.
func analyzeBulkIDs(ids []uint) ([]uint, map[string]int) {
	reasons := map[string]int{}
	seen := make(map[uint]struct{}, len(ids))
	out := make([]uint, 0, len(ids))
	for _, id := range ids {
		if id == 0 {
			reasons[skipInvalidID]++
			continue
		}
		if _, dup := seen[id]; dup {
			reasons[skipDuplicateID]++
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, reasons
}

// resolveExisting accounts the selector against the database: the requested
// tail that misses the scope comes back as not_found skips. The boolean is
// false when the request was aborted.
func (h *SubscriberBulkHandler) resolveExisting(c *okapi.Context, scope repositories.ResourceScope, sel bulkSelection) ([]models.Subscriber, bool) {
	existing, err := h.repo.FindByIDsInScope(scope, sel.ids)
	if err != nil {
		_ = c.AbortInternalServerError("failed to resolve the bulk selector")
		return nil, false
	}
	if sel.selector == subscriberBulkSelectorIDs {
		// For an explicit selector every missing ID is a skipped row; a
		// segment selector's members exist in scope by construction.
		found := make(map[uint]struct{}, len(existing))
		for i := range existing {
			found[existing[i].ID] = struct{}{}
		}
		for _, id := range sel.ids {
			if _, ok := found[id]; !ok {
				sel.skipReasons[skipNotFound]++
			}
		}
	}
	return existing, true
}

func (h *SubscriberBulkHandler) bulkDelete(c *okapi.Context, scope repositories.ResourceScope, sel bulkSelection) (SubscriberBulkResult, bool) {
	result := SubscriberBulkResult{SkipReasons: sel.skipReasons, Requested: sel.rawRequested}
	existing, ok2 := h.resolveExisting(c, scope, sel)
	if !ok2 {
		return SubscriberBulkResult{}, false
	}
	existingIDs := make([]uint, 0, len(existing))
	for i := range existing {
		existingIDs = append(existingIDs, existing[i].ID)
	}
	affected, err := h.repo.BulkDeleteByIDs(scope, existingIDs)
	if err != nil {
		_ = c.AbortInternalServerError("bulk delete failed")
		return SubscriberBulkResult{}, false
	}
	result.Affected = int(affected)
	result = sealBulkResult(result)
	h.auditLog(c, "subscriber.bulk_deleted", result,
		fmt.Sprintf("Bulk deleted %d of %d subscribers (%s selector)", result.Affected, result.Requested, sel.selector))
	return result, true
}

func (h *SubscriberBulkHandler) bulkStatus(c *okapi.Context, scope repositories.ResourceScope, req *SubscriberBulkRequest, sel bulkSelection) (SubscriberBulkResult, bool) {
	to := models.SubscriberStatus(req.Body.Status)
	if _, valid := subscriberBulkStatuses[to]; !valid {
		_ = c.AbortBadRequest("invalid status; want subscribed, unsubscribed, bounced or complained")
		return SubscriberBulkResult{}, false
	}

	result := SubscriberBulkResult{SkipReasons: sel.skipReasons, Requested: sel.rawRequested, Status: string(to)}
	existing, ok2 := h.resolveExisting(c, scope, sel)
	if !ok2 {
		return SubscriberBulkResult{}, false
	}

	// Rows already carrying the target status are no-ops (the single-item
	// Update saves them silently; the bulk summary names them instead).
	transitioning := make([]uint, 0, len(existing))
	for i := range existing {
		if existing[i].Status == to {
			result.SkipReasons[skipAlreadyInStatus]++
		} else {
			transitioning = append(transitioning, existing[i].ID)
		}
	}
	affected, err := h.repo.BulkUpdateStatus(scope, transitioning, to)
	if err != nil {
		_ = c.AbortInternalServerError("bulk status change failed")
		return SubscriberBulkResult{}, false
	}
	result.Affected = int(affected)
	result = sealBulkResult(result)

	// Mirror the single-item Update's automation hook: transitions into
	// unsubscribed enroll the contacts into live unsubscribed automations,
	// asynchronously — a 1000-row bulk must not wait on enrollment.
	h.notifyUnsubscribed(existing, to)

	h.auditLog(c, "subscriber.bulk_status_changed", result,
		fmt.Sprintf("Bulk set %d of %d subscribers to status %q (%s selector)", result.Affected, result.Requested, string(to), sel.selector))
	return result, true
}

func (h *SubscriberBulkHandler) bulkListAdd(c *okapi.Context, scope repositories.ResourceScope, req *SubscriberBulkRequest, sel bulkSelection) (SubscriberBulkResult, bool) {
	list, ok2 := h.resolveBulkList(c, req)
	if !ok2 {
		return SubscriberBulkResult{}, false
	}
	result := SubscriberBulkResult{SkipReasons: sel.skipReasons, Requested: sel.rawRequested, ListID: list.ID}
	existing, resolved := h.resolveExisting(c, scope, sel)
	if !resolved {
		return SubscriberBulkResult{}, false
	}

	// The import path's posture: pre-check membership so the summary can
	// name the already-member tail, then insert what is left.
	var toAdd []uint
	var pending []*models.Subscriber
	status := models.MemberStatusConfirmed
	if list.DoubleOptIn {
		status = models.MemberStatusPending
	}
	for i := range existing {
		if h.listRepo.IsMember(list.ID, existing[i].ID) {
			result.SkipReasons[skipAlreadyMember]++
			continue
		}
		toAdd = append(toAdd, existing[i].ID)
		if status == models.MemberStatusPending {
			pending = append(pending, &existing[i])
		}
	}
	added, err := h.listRepo.BulkAddMembersWithStatus(list.ID, toAdd, status)
	if err != nil {
		_ = c.AbortInternalServerError("bulk list add failed")
		return SubscriberBulkResult{}, false
	}
	result.MembersAdded = int(added)
	result.Affected = int(added)
	result = sealBulkResult(result)
	for _, sub := range pending {
		if sendDOIConfirmation(c.Request().Context(), h.doiMailer, h.doiLinks, h.doiFrom, scope, list, sub) {
			result.ConfirmationsSent++
		}
	}
	h.auditLog(c, "subscriber.bulk_list_added", result,
		fmt.Sprintf("Bulk added %d of %d subscribers to list %d (%s selector)", result.Affected, result.Requested, list.ID, sel.selector))
	return result, true
}

func (h *SubscriberBulkHandler) bulkListRemove(c *okapi.Context, scope repositories.ResourceScope, req *SubscriberBulkRequest, sel bulkSelection) (SubscriberBulkResult, bool) {
	list, ok2 := h.resolveBulkList(c, req)
	if !ok2 {
		return SubscriberBulkResult{}, false
	}
	result := SubscriberBulkResult{SkipReasons: sel.skipReasons, Requested: sel.rawRequested, ListID: list.ID}
	existing, resolved := h.resolveExisting(c, scope, sel)
	if !resolved {
		return SubscriberBulkResult{}, false
	}
	existingIDs := make([]uint, 0, len(existing))
	for i := range existing {
		existingIDs = append(existingIDs, existing[i].ID)
	}
	removed, err := h.listRepo.BulkRemoveMembers(list.ID, existingIDs)
	if err != nil {
		_ = c.AbortInternalServerError("bulk list remove failed")
		return SubscriberBulkResult{}, false
	}
	result.MembersRemoved = int(removed)
	result.Affected = int(removed)
	// Existing subscribers without a membership row were nothing to remove.
	if notMember := len(existingIDs) - result.Affected; notMember > 0 {
		result.SkipReasons[skipNotMember] += notMember
	}
	result = sealBulkResult(result)
	h.auditLog(c, "subscriber.bulk_list_removed", result,
		fmt.Sprintf("Bulk removed %d of %d subscribers from list %d (%s selector)", result.Affected, result.Requested, list.ID, sel.selector))
	return result, true
}

// sealBulkResult folds the skip tail into Skipped: every requested entry
// lands in exactly one bucket — Affected, or one of the SkipReasons.
func sealBulkResult(result SubscriberBulkResult) SubscriberBulkResult {
	skipped := 0
	for _, n := range result.SkipReasons {
		skipped += n
	}
	if skipped == 0 {
		result.SkipReasons = nil
	}
	result.Skipped = result.Requested - result.Affected
	return result
}

// resolveBulkList validates the list action's target: it must exist, be in
// scope, and be static — a dynamic list's membership is filter-driven, not
// editable (the import path's resolveImportList convention). The boolean is
// false when the request was aborted.
func (h *SubscriberBulkHandler) resolveBulkList(c *okapi.Context, req *SubscriberBulkRequest) (*models.SubscriberList, bool) {
	if req.Body.ListID == 0 {
		_ = c.AbortBadRequest("list_id is required for list_add and list_remove")
		return nil, false
	}
	list, err := h.listRepo.FindByID(req.Body.ListID)
	if err != nil || !ownsResource(c, list.UserID, list.WorkspaceID) {
		_ = c.AbortNotFound("target list not found")
		return nil, false
	}
	if list.Type != models.SubscriberListTypeStatic {
		_ = c.AbortBadRequest("cannot bulk-modify a dynamic list")
		return nil, false
	}
	return list, true
}

// auditLog writes the action's audit event (GAP-31: per-action audit
// events). The metadata carries the outcome summary; the logger may be nil
// (unwired), leaving the event unwritten.
func (h *SubscriberBulkHandler) auditLog(c *okapi.Context, action string, result SubscriberBulkResult, message string) {
	if h.audit == nil {
		return
	}
	meta := map[string]any{
		"action":    result.Action,
		"selector":  result.Selector,
		"requested": result.Requested,
		"affected":  result.Affected,
		"skipped":   result.Skipped,
	}
	if result.Status != "" {
		meta["status"] = result.Status
	}
	if result.ListID != 0 {
		meta["list_id"] = result.ListID
	}
	if len(result.SkipReasons) > 0 {
		meta["skip_reasons"] = result.SkipReasons
	}
	h.audit.LogCtx(c, action, message, meta)
}

// notifyUnsubscribed enrolls bulk unsubscribe transitions into live
// unsubscribed automations on one background goroutine — the import path's
// notifyCreated posture.
func (h *SubscriberBulkHandler) notifyUnsubscribed(existing []models.Subscriber, to models.SubscriberStatus) {
	if h.automationTrigger == nil || to != models.SubscriberStatusUnsubscribed {
		return
	}
	transitioned := make([]*models.Subscriber, 0, len(existing))
	for i := range existing {
		if existing[i].Status != models.SubscriberStatusUnsubscribed {
			transitioned = append(transitioned, &existing[i])
		}
	}
	if len(transitioned) == 0 {
		return
	}
	go func() {
		for _, sub := range transitioned {
			notifyAutomation(context.Background(), h.automationTrigger, automation.TriggerEvent{
				Kind:       models.AutomationEventUnsubscribed,
				Subscriber: sub,
			})
		}
	}()
}
