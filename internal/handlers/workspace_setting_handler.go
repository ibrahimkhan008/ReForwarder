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
	"errors"

	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/tracking"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
)

type WorkspaceSettingHandler struct {
	repo *repositories.WorkspaceSettingRepository
}

func NewWorkspaceSettingHandler(repo *repositories.WorkspaceSettingRepository) *WorkspaceSettingHandler {
	return &WorkspaceSettingHandler{repo: repo}
}

type UpdateWorkspaceSettingsRequest struct {
	Body struct {
		Timezone              *string `json:"timezone" format:"timezone" minLength:"1" example:"Africa/Kinshasa" doc:"IANA timezone name"`
		DefaultSenderName     *string `json:"default_sender_name"`
		DefaultSenderEmail    *string `json:"default_sender_email"`
		WebhookRetryCount     *int    `json:"webhook_retry_count"`
		APIKeyExpiryDays      *int    `json:"api_key_expiry_days"`
		BounceAutoSuppress    *bool   `json:"bounce_auto_suppress"`
		RequireVerifiedDomain *bool   `json:"require_verified_domain"`
		// RF-F029 custom tracking domain: the hostname that replaces the
		// instance domain in this workspace's /t/* URLs once verified. Setting
		// (or changing) it stores the hostname as unverified and mints the
		// TXT token to publish; an empty string clears it.
		TrackingDomain *string `json:"tracking_domain" example:"track.brand.example" doc:"Custom tracking hostname; verified via a posta-tracking= TXT record before it is used"`
		// VerifyTrackingDomain asks the server to check the tracking domain's
		// TXT record now (the settings UI "Verify" action). A failed check
		// leaves the domain unverified — the response's
		// tracking_domain_verified says which way it went.
		VerifyTrackingDomain *bool `json:"verify_tracking_domain" doc:"Re-check the tracking domain's posta-tracking= TXT record immediately"`
	} `json:"body"`
}

// GetSettings returns the current workspace's operational settings. Any member
// may read them.
func (h *WorkspaceSettingHandler) GetSettings(c *okapi.Context) error {
	wsID := uint(c.GetInt("workspace_id"))

	settings, err := h.repo.FindByWorkspaceID(wsID)
	if err != nil {
		return c.AbortInternalServerError("failed to load settings", err)
	}
	return ok(c, settings)
}

// UpdateSettings updates the current workspace's operational settings. Restricted
// to admin/owner via the RequireWorkspaceRole middleware on the route.
func (h *WorkspaceSettingHandler) UpdateSettings(c *okapi.Context, req *UpdateWorkspaceSettingsRequest) error {
	wsID := uint(c.GetInt("workspace_id"))

	settings, err := h.repo.FindByWorkspaceID(wsID)
	if err != nil {
		return c.AbortInternalServerError("failed to load settings", err)
	}

	if err := applyWorkspaceSettingsUpdate(settings, req); err != nil {
		return c.AbortBadRequest(err.Error())
	}

	if err := h.repo.CreateOrUpdate(settings); err != nil {
		return c.AbortInternalServerError("failed to update settings", err)
	}

	return ok(c, settings)
}

// applyWorkspaceSettingsUpdate mutates the settings row per the request body.
// Extracted from UpdateSettings so the field-mapping rules (including the
// RF-F029 tracking-domain state machine, which lives in the tracking service)
// are unit-testable without a database. The caller persists the row.
func applyWorkspaceSettingsUpdate(settings *models.WorkspaceSetting, req *UpdateWorkspaceSettingsRequest) error {
	if req.Body.Timezone != nil {
		settings.Timezone = *req.Body.Timezone
	}
	if req.Body.DefaultSenderName != nil {
		settings.DefaultSenderName = *req.Body.DefaultSenderName
	}
	if req.Body.DefaultSenderEmail != nil {
		settings.DefaultSenderEmail = *req.Body.DefaultSenderEmail
	}
	if req.Body.WebhookRetryCount != nil {
		settings.WebhookRetryCount = *req.Body.WebhookRetryCount
	}
	if req.Body.APIKeyExpiryDays != nil {
		settings.APIKeyExpiryDays = *req.Body.APIKeyExpiryDays
	}
	if req.Body.BounceAutoSuppress != nil {
		settings.BounceAutoSuppress = *req.Body.BounceAutoSuppress
	}
	if req.Body.RequireVerifiedDomain != nil {
		settings.RequireVerifiedDomain = *req.Body.RequireVerifiedDomain
	}
	if req.Body.TrackingDomain != nil {
		if err := tracking.ApplyTrackingDomainSetting(settings, *req.Body.TrackingDomain); err != nil {
			return err
		}
	}
	if req.Body.VerifyTrackingDomain != nil && *req.Body.VerifyTrackingDomain {
		if settings.TrackingDomain == "" {
			return errors.New("no tracking domain configured")
		}
		// A failed check intentionally leaves the row unverified: the response
		// still carries the settings, and tracking_domain_verified tells the
		// UI whether the record was found.
		tracking.VerifyTrackingDomainSetting(settings)
	}
	return nil
}
