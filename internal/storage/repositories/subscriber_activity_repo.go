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

package repositories

import (
	"errors"
	"time"

	"github.com/goposta/posta/internal/models"
	"gorm.io/gorm"
)

// The GAP-32 contact-activity read model: a pure read layer over the event
// data the send pipeline already records. The per-subscriber timeline joins
// email_events by the subscriber's email address (the recipient key the
// events carry) and decorates each event with the campaign reference via
// emails + campaign_messages; the unsubscribe-reason report aggregates the
// SubscriberListUnsubscribe rows (the reason column has no analytics surface
// before this). No new tables — every query reads existing ones.

// ErrActivitySubscriberNotFound reports that the requested subscriber does not
// exist in the caller's workspace (or at all): the endpoint maps it to a 404.
var ErrActivitySubscriberNotFound = errors.New("subscriber not found")

// ErrReasonListNotFound reports that the requested unsubscribe-reason list
// does not exist in the caller's workspace: the endpoint maps it to a 404.
var ErrReasonListNotFound = errors.New("list not found")

// reasonBreakdownLimit caps the per-list reason breakdown of the workspace
// report — a pathological workspace with thousands of lists must not turn the
// panel query into an unbounded result set.
const reasonBreakdownLimit = 500

// SubscriberActivityItem is one row of the per-subscriber timeline: a single
// lifecycle event (sent/delivered/failed/opened/clicked/bounced/complained/
// unsubscribed/forwarded/composed) of one message the contact received.
// EmailUUID is the message reference; CampaignID is set when the message was
// dispatched by a campaign to this subscriber.
type SubscriberActivityItem struct {
	Type         string    `json:"type"`
	OccurredAt   time.Time `json:"occurred_at"`
	EmailUUID    string    `json:"email_uuid"`
	CampaignID   *uint     `json:"campaign_id,omitempty"`
	CampaignName string    `json:"campaign_name,omitempty"`
	// URL is the clicked destination (click events); Detail carries the
	// bounce / failure error text.
	URL    string `json:"url,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// UnsubscribeReasonCount is one histogram row of the reason report.
type UnsubscribeReasonCount struct {
	Reason string `json:"reason"`
	Count  int64  `json:"count"`
}

// UnsubscribeListReasonCount is one per-list row of the reason report: a
// (list, reason) pair with its unsubscribe count.
type UnsubscribeListReasonCount struct {
	ListID   uint   `json:"list_id"`
	ListName string `json:"list_name"`
	Reason   string `json:"reason"`
	Count    int64  `json:"count"`
}

// UnsubscribeReasonReport is the reason histogram read model: the workspace
// (or, with a list filter, single-list) per-reason totals plus the per-list
// breakdown. ByList is only populated for the workspace-level report.
type UnsubscribeReasonReport struct {
	Reasons []UnsubscribeReasonCount     `json:"reasons"`
	ByList  []UnsubscribeListReasonCount `json:"by_list"`
}

// SubscriberActivityRepository answers the contact-activity read model.
type SubscriberActivityRepository struct {
	db *gorm.DB
}

func NewSubscriberActivityRepository(db *gorm.DB) *SubscriberActivityRepository {
	return &SubscriberActivityRepository{db: db}
}

// activityWhere returns the event filters both the count and the page query
// share: the caller's workspace (never the subscriber's — the scope decides)
// narrowed to the events of the subscriber's email address. The workspace
// predicate is qualified because the page query joins other workspace-bearing
// tables.
func (r *SubscriberActivityRepository) activityWhere(scope ResourceScope, email string) *gorm.DB {
	return r.db.Table("email_events AS ee").
		Where("ee.workspace_id = ?", *scope.WorkspaceID).
		Where("ee.recipient = ?", email)
}

// ActivityPage returns one page of the subscriber's event timeline, newest
// first, after resolving the subscriber inside the caller's workspace. The
// campaign reference resolves through emails (uuid) and campaign_messages
// (email_id, subscriber_id): a LEFT JOIN, so non-campaign traffic keeps its
// timeline rows with no campaign fields.
func (r *SubscriberActivityRepository) ActivityPage(scope ResourceScope, subscriberID uint, limit, offset int) ([]SubscriberActivityItem, int64, error) {
	// Resolve the subscriber scoped, exactly like every other workspace
	// resource: a foreign-workspace ID is indistinguishable from an unknown
	// one. ApplyScope matches nothing when the scope carries no workspace, so
	// a successful lookup guarantees a non-nil scope workspace below.
	var sub models.Subscriber
	if err := ApplyScope(r.db.Model(&models.Subscriber{}), scope).
		Where("id = ?", subscriberID).
		First(&sub).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, 0, ErrActivitySubscriberNotFound
		}
		return nil, 0, err
	}

	var total int64
	if err := r.activityWhere(scope, sub.Email).Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var items []SubscriberActivityItem
	if err := r.activityWhere(scope, sub.Email).
		Joins("LEFT JOIN emails AS e ON e.uuid = ee.email_uuid").
		Joins("LEFT JOIN campaign_messages AS cm ON cm.email_id = e.id AND cm.subscriber_id = ?", sub.ID).
		Joins("LEFT JOIN campaigns AS c ON c.id = cm.campaign_id").
		Select("ee.type AS type, ee.occurred_at AS occurred_at, ee.email_uuid AS email_uuid, " +
			"COALESCE(ee.url, '') AS url, COALESCE(ee.error, '') AS detail, " +
			"cm.campaign_id AS campaign_id, c.name AS campaign_name").
		Order("ee.occurred_at DESC, ee.id DESC").
		Limit(limit).Offset(offset).
		Scan(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// UnsubscribeReasonReport aggregates the unsubscribe reasons of the caller's
// workspace, or of one list when listID is set. The list filter is validated
// against the scope first, so a foreign list ID is a not-found, not a leak.
// Rows without a reason (NULL or empty) aggregate under the empty string; the
// presentation labels them "Unspecified".
func (r *SubscriberActivityRepository) UnsubscribeReasonReport(scope ResourceScope, listID uint) (*UnsubscribeReasonReport, error) {
	report := &UnsubscribeReasonReport{
		Reasons: []UnsubscribeReasonCount{},
		ByList:  []UnsubscribeListReasonCount{},
	}
	if scope.WorkspaceID == nil {
		// ApplyScope's posture: no workspace matches nothing rather than the
		// legacy personal rows.
		return report, nil
	}

	if listID != 0 {
		var list models.SubscriberList
		if err := ApplyScope(r.db.Model(&models.SubscriberList{}), scope).
			Where("id = ?", listID).
			First(&list).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrReasonListNotFound
			}
			return nil, err
		}
	}

	reasons := r.db.Table("subscriber_list_unsubscribes AS slu").
		Joins("JOIN subscriber_lists AS sl ON sl.id = slu.list_id").
		Where("sl.workspace_id = ?", *scope.WorkspaceID)
	if listID != 0 {
		reasons = reasons.Where("slu.list_id = ?", listID)
	}
	if err := reasons.
		Select("COALESCE(slu.reason, '') AS reason, COUNT(*) AS count").
		Group("COALESCE(slu.reason, '')").
		Order("COUNT(*) DESC, reason ASC").
		Scan(&report.Reasons).Error; err != nil {
		return nil, err
	}

	// The per-list breakdown is a workspace-report companion; a list-scoped
	// request already names its list, so its breakdown rows would be redundant.
	if listID == 0 {
		if err := r.db.Table("subscriber_list_unsubscribes AS slu").
			Joins("JOIN subscriber_lists AS sl ON sl.id = slu.list_id").
			Where("sl.workspace_id = ?", *scope.WorkspaceID).
			Select("slu.list_id AS list_id, sl.name AS list_name, COALESCE(slu.reason, '') AS reason, COUNT(*) AS count").
			Group("slu.list_id, sl.name, COALESCE(slu.reason, '')").
			Order("list_name ASC, COUNT(*) DESC, reason ASC").
			Limit(reasonBreakdownLimit).
			Scan(&report.ByList).Error; err != nil {
			return nil, err
		}
	}

	return report, nil
}
