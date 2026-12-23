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
	"errors"

	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
)

// The GAP-32 contact-activity endpoints, mounted on the subscriber handler
// (they are subscriber-domain reads): the per-subscriber event timeline and
// the unsubscribe-reason report. Both are read-only — requireEdit does not
// apply, matching Get.

// Route-facing aliases of the read-model row types (declared next to the
// queries in the repositories layer) so the route table keeps referencing
// handlers-owned names.
type (
	// SubscriberActivityItem is one timeline row of GET /subscribers/{id}/activity.
	SubscriberActivityItem = repositories.SubscriberActivityItem
	// UnsubscribeReasonReport is the data of GET /subscribers/unsubscribe-reasons.
	UnsubscribeReasonReport = repositories.UnsubscribeReasonReport
)

type SubscriberActivityRequest struct {
	ID   int `param:"id"`
	Page int `query:"page" default:"0"`
	Size int `query:"size" default:"20"`
}

type UnsubscribeReasonsRequest struct {
	// ListID narrows the report to one list; 0 aggregates the whole workspace.
	ListID uint `query:"list_id"`
}

// SetActivityRepo wires the activity read model behind the Activity and
// UnsubscribeReasons endpoints. Nil (the default) leaves both endpoints
// failing closed with a 500 rather than answering from partial data.
func (h *SubscriberHandler) SetActivityRepo(repo *repositories.SubscriberActivityRepository) {
	h.activityRepo = repo
}

// Activity serves GET /subscribers/{id}/activity: the subscriber's message
// timeline (sends, deliveries, opens, clicks, bounces, unsubscribes, ...),
// newest first, each row carrying the message reference (email_uuid) and the
// campaign context when the message was a campaign send. Unknown and
// foreign-workspace IDs are the same 404 the sibling Get returns.
func (h *SubscriberHandler) Activity(c *okapi.Context, req *SubscriberActivityRequest) error {
	if h.activityRepo == nil {
		return c.AbortInternalServerError("subscriber activity is not available")
	}
	page, size, offset := normalizePageParams(req.Page, req.Size)
	items, total, err := h.activityRepo.ActivityPage(getScope(c), uint(req.ID), size, offset)
	if errors.Is(err, repositories.ErrActivitySubscriberNotFound) {
		return c.AbortNotFound("subscriber not found")
	}
	if err != nil {
		return c.AbortInternalServerError("failed to load subscriber activity")
	}
	return paginated(c, items, total, page, size)
}

// UnsubscribeReasons serves GET /subscribers/unsubscribe-reasons: the reason
// histogram over the workspace's list unsubscribes, optionally narrowed to
// one list via list_id. A list_id outside the workspace is a 404, like every
// other foreign resource reference.
func (h *SubscriberHandler) UnsubscribeReasons(c *okapi.Context, req *UnsubscribeReasonsRequest) error {
	if h.activityRepo == nil {
		return c.AbortInternalServerError("unsubscribe reporting is not available")
	}
	report, err := h.activityRepo.UnsubscribeReasonReport(getScope(c), req.ListID)
	if errors.Is(err, repositories.ErrReasonListNotFound) {
		return c.AbortNotFound("list not found")
	}
	if err != nil {
		return c.AbortInternalServerError("failed to load unsubscribe reasons")
	}
	return ok(c, report)
}
