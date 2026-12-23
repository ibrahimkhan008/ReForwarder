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

package repositories

import (
	"time"

	"github.com/goposta/posta/internal/models"
	"gorm.io/gorm"
)

type TrackingRepository struct {
	db *gorm.DB
}

func NewTrackingRepository(db *gorm.DB) *TrackingRepository {
	return &TrackingRepository{db: db}
}

func (r *TrackingRepository) CreateLink(link *models.TrackedLink) error {
	return r.db.Create(link).Error
}

func (r *TrackingRepository) FindLinkByHash(hash string) (*models.TrackedLink, error) {
	var link models.TrackedLink
	if err := r.db.Where("hash = ?", hash).First(&link).Error; err != nil {
		return nil, err
	}
	return &link, nil
}

func (r *TrackingRepository) FindLinksByCampaign(campaignID uint) ([]models.TrackedLink, error) {
	var links []models.TrackedLink
	if err := r.db.Where("campaign_id = ?", campaignID).
		Order("click_count DESC").Find(&links).Error; err != nil {
		return nil, err
	}
	return links, nil
}

func (r *TrackingRepository) IncrementLinkClickCount(linkID uint) {
	r.db.Model(&models.TrackedLink{}).Where("id = ?", linkID).
		Update("click_count", gorm.Expr("click_count + 1"))
}

// FindOrCreateLink finds existing or creates a new tracked link.
func (r *TrackingRepository) FindOrCreateLink(campaignID uint, originalURL, hash string) (*models.TrackedLink, error) {
	var link models.TrackedLink
	if err := r.db.Where("hash = ?", hash).First(&link).Error; err == nil {
		return &link, nil
	}
	link = models.TrackedLink{
		CampaignID:  campaignID,
		OriginalURL: originalURL,
		Hash:        hash,
	}
	if err := r.db.Create(&link).Error; err != nil {
		// Race condition: try to find again
		if err2 := r.db.Where("hash = ?", hash).First(&link).Error; err2 == nil {
			return &link, nil
		}
		return nil, err
	}
	return &link, nil
}

func (r *TrackingRepository) CreateEvent(event *models.TrackingEvent) error {
	return r.db.Create(event).Error
}

// RF-F029 per-workspace custom tracking domains. The URL builders on the
// tracking service receive message/campaign/email/list identifiers, not
// workspaces, so the workspace — and through it the workspace's verified
// tracking domain — is resolved here. Every lookup below is fail-open: an
// unknown identifier or a query error yields 0/"" and the caller falls back
// to the instance base URL. A DNS/database hiccup must never break a send.

// TrackingDomainBaseURL returns the https base URL of the workspace's verified
// custom tracking domain (RF-F029), or "" when the workspace has none or it is
// not verified yet. The verified flag is part of the WHERE clause, so an
// unverified hostname is never returned and never used for /t/* URLs.
func (r *TrackingRepository) TrackingDomainBaseURL(workspaceID uint) string {
	var row models.WorkspaceSetting
	err := r.db.Select("tracking_domain").
		Where("workspace_id = ? AND tracking_domain <> '' AND tracking_domain_verified", workspaceID).
		First(&row).Error
	if err != nil || row.TrackingDomain == "" {
		return ""
	}
	return "https://" + row.TrackingDomain
}

// WorkspaceIDByCampaignID returns the workspace a campaign belongs to.
func (r *TrackingRepository) WorkspaceIDByCampaignID(campaignID uint) uint {
	var row struct{ WorkspaceID *uint }
	if err := r.db.Table("campaigns").Select("workspace_id").
		Where("id = ?", campaignID).Scan(&row).Error; err != nil {
		return 0
	}
	return derefWorkspaceID(row.WorkspaceID)
}

// WorkspaceIDByMessageID returns the workspace a campaign message belongs to
// (campaign_messages carries no workspace column; the campaign does).
func (r *TrackingRepository) WorkspaceIDByMessageID(messageID uint) uint {
	var row struct{ WorkspaceID *uint }
	if err := r.db.Table("campaigns").Select("campaigns.workspace_id").
		Joins("JOIN campaign_messages ON campaign_messages.campaign_id = campaigns.id").
		Where("campaign_messages.id = ?", messageID).Scan(&row).Error; err != nil {
		return 0
	}
	return derefWorkspaceID(row.WorkspaceID)
}

// WorkspaceIDByEmailID returns the workspace a sent email belongs to.
func (r *TrackingRepository) WorkspaceIDByEmailID(emailID uint) uint {
	var row struct{ WorkspaceID *uint }
	if err := r.db.Table("emails").Select("workspace_id").
		Where("id = ?", emailID).Scan(&row).Error; err != nil {
		return 0
	}
	return derefWorkspaceID(row.WorkspaceID)
}

// WorkspaceIDByEmailUUID returns the workspace a sent email belongs to, keyed
// by the opaque UUID the email-keyed /t/* URLs carry.
func (r *TrackingRepository) WorkspaceIDByEmailUUID(emailUUID string) uint {
	var row struct{ WorkspaceID *uint }
	if err := r.db.Table("emails").Select("workspace_id").
		Where("uuid = ?", emailUUID).Scan(&row).Error; err != nil {
		return 0
	}
	return derefWorkspaceID(row.WorkspaceID)
}

// WorkspaceIDByListID returns the workspace a subscriber list belongs to.
func (r *TrackingRepository) WorkspaceIDByListID(listID uint) uint {
	var row struct{ WorkspaceID *uint }
	if err := r.db.Table("subscriber_lists").Select("workspace_id").
		Where("id = ?", listID).Scan(&row).Error; err != nil {
		return 0
	}
	return derefWorkspaceID(row.WorkspaceID)
}

func derefWorkspaceID(id *uint) uint {
	if id == nil {
		return 0
	}
	return *id
}

// HasEvent checks if an event of this type already exists for a campaign message (deduplication).
func (r *TrackingRepository) HasEvent(campaignMessageID uint, eventType models.TrackingEventType) bool {
	var count int64
	r.db.Model(&models.TrackingEvent{}).
		Where("campaign_message_id = ? AND event_type = ?", campaignMessageID, eventType).
		Count(&count)
	return count > 0
}

// HasClickEvent checks if a click event already exists for a specific link.
func (r *TrackingRepository) HasClickEvent(campaignMessageID uint, trackedLinkID uint) bool {
	var count int64
	r.db.Model(&models.TrackingEvent{}).
		Where("campaign_message_id = ? AND event_type = ? AND tracked_link_id = ?",
			campaignMessageID, models.TrackingEventClick, trackedLinkID).
		Count(&count)
	return count > 0
}

type CampaignAnalytics struct {
	TotalMessages   int64   `json:"total_messages"`
	SentMessages    int64   `json:"sent_messages"`
	FailedMessages  int64   `json:"failed_messages"`
	OpenedMessages  int64   `json:"opened_messages"`
	ClickedMessages int64   `json:"clicked_messages"`
	BouncedMessages int64   `json:"bounced_messages"`
	Unsubscribed    int64   `json:"unsubscribed"`
	DeliveryRate    float64 `json:"delivery_rate"`
	OpenRate        float64 `json:"open_rate"`
	ClickRate       float64 `json:"click_rate"`
	BounceRate      float64 `json:"bounce_rate"`
	UnsubscribeRate float64 `json:"unsubscribe_rate"`
}

func (r *TrackingRepository) CampaignAnalytics(campaignID uint) (*CampaignAnalytics, error) {
	a := &CampaignAnalytics{}

	// Single aggregation query instead of 7 separate COUNT queries
	err := r.db.Model(&models.CampaignMessage{}).
		Select(`COUNT(*) as total_messages,
			COUNT(CASE WHEN status = ? THEN 1 END) as sent_messages,
			COUNT(CASE WHEN status = ? THEN 1 END) as failed_messages,
			COUNT(CASE WHEN opened_at IS NOT NULL THEN 1 END) as opened_messages,
			COUNT(CASE WHEN clicked_at IS NOT NULL THEN 1 END) as clicked_messages,
			COUNT(CASE WHEN bounced_at IS NOT NULL THEN 1 END) as bounced_messages,
			COUNT(CASE WHEN unsubscribed_at IS NOT NULL THEN 1 END) as unsubscribed`,
			models.CampaignMsgSent, models.CampaignMsgFailed).
		Where("campaign_id = ?", campaignID).
		Scan(a).Error
	if err != nil {
		return nil, err
	}

	if a.TotalMessages > 0 {
		a.DeliveryRate = float64(a.SentMessages) / float64(a.TotalMessages) * 100
		a.BounceRate = float64(a.BouncedMessages) / float64(a.TotalMessages) * 100
		a.UnsubscribeRate = float64(a.Unsubscribed) / float64(a.TotalMessages) * 100
	}
	if a.SentMessages > 0 {
		a.OpenRate = float64(a.OpenedMessages) / float64(a.SentMessages) * 100
		a.ClickRate = float64(a.ClickedMessages) / float64(a.SentMessages) * 100
	}

	return a, nil
}

type TimeSeriesPoint struct {
	Time  string `json:"time"`
	Count int64  `json:"count"`
}

// EventTimeSeries returns hourly event counts since campaign started.
func (r *TrackingRepository) EventTimeSeries(campaignID uint, eventType models.TrackingEventType) ([]TimeSeriesPoint, error) {
	var results []TimeSeriesPoint
	err := r.db.Table("tracking_events").
		Select("TO_CHAR(tracking_events.created_at, 'YYYY-MM-DD HH24:00') as time, COUNT(*) as count").
		Joins("JOIN campaign_messages ON campaign_messages.id = tracking_events.campaign_message_id").
		Where("campaign_messages.campaign_id = ? AND tracking_events.event_type = ?", campaignID, eventType).
		Group("time").Order("time ASC").
		Find(&results).Error
	return results, err
}

// CampaignAnalyticsByVariant returns analytics grouped by A/B test variant.
func (r *TrackingRepository) CampaignAnalyticsByVariant(campaignID uint) (map[string]*CampaignAnalytics, error) {
	type variantRow struct {
		Variant         string
		TotalMessages   int64
		SentMessages    int64
		FailedMessages  int64
		OpenedMessages  int64
		ClickedMessages int64
		BouncedMessages int64
		Unsubscribed    int64
	}
	var rows []variantRow
	err := r.db.Model(&models.CampaignMessage{}).
		Select(`variant,
			COUNT(*) as total_messages,
			COUNT(CASE WHEN status = ? THEN 1 END) as sent_messages,
			COUNT(CASE WHEN status = ? THEN 1 END) as failed_messages,
			COUNT(CASE WHEN opened_at IS NOT NULL THEN 1 END) as opened_messages,
			COUNT(CASE WHEN clicked_at IS NOT NULL THEN 1 END) as clicked_messages,
			COUNT(CASE WHEN bounced_at IS NOT NULL THEN 1 END) as bounced_messages,
			COUNT(CASE WHEN unsubscribed_at IS NOT NULL THEN 1 END) as unsubscribed`,
			models.CampaignMsgSent, models.CampaignMsgFailed).
		Where("campaign_id = ? AND variant != ''", campaignID).
		Group("variant").
		Find(&rows).Error
	if err != nil {
		return nil, err
	}

	result := make(map[string]*CampaignAnalytics)
	for _, row := range rows {
		a := &CampaignAnalytics{
			TotalMessages:   row.TotalMessages,
			SentMessages:    row.SentMessages,
			FailedMessages:  row.FailedMessages,
			OpenedMessages:  row.OpenedMessages,
			ClickedMessages: row.ClickedMessages,
			BouncedMessages: row.BouncedMessages,
			Unsubscribed:    row.Unsubscribed,
		}
		if a.TotalMessages > 0 {
			a.DeliveryRate = float64(a.SentMessages) / float64(a.TotalMessages) * 100
			a.BounceRate = float64(a.BouncedMessages) / float64(a.TotalMessages) * 100
			a.UnsubscribeRate = float64(a.Unsubscribed) / float64(a.TotalMessages) * 100
		}
		if a.SentMessages > 0 {
			a.OpenRate = float64(a.OpenedMessages) / float64(a.SentMessages) * 100
			a.ClickRate = float64(a.ClickedMessages) / float64(a.SentMessages) * 100
		}
		result[row.Variant] = a
	}
	return result, nil
}

// DeleteOlderThan deletes tracking events older than the given time.
func (r *TrackingRepository) DeleteOlderThan(before time.Time) (int64, error) {
	result := r.db.Where("created_at < ?", before).Delete(&models.TrackingEvent{})
	return result.RowsAffected, result.Error
}
