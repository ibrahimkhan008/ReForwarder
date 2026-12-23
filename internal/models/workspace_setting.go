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

package models

import "time"

type WorkspaceSetting struct {
	ID                    uint   `json:"id" gorm:"primaryKey"`
	WorkspaceID           uint   `json:"workspace_id" gorm:"uniqueIndex;not null"`
	Timezone              string `json:"timezone" gorm:"default:UTC"`
	DefaultSenderName     string `json:"default_sender_name"`
	DefaultSenderEmail    string `json:"default_sender_email"`
	WebhookRetryCount     int    `json:"webhook_retry_count" gorm:"default:3"`
	APIKeyExpiryDays      int    `json:"api_key_expiry_days" gorm:"default:90"`
	BounceAutoSuppress    bool   `json:"bounce_auto_suppress" gorm:"default:true"`
	RequireVerifiedDomain bool   `json:"require_verified_domain" gorm:"default:false"`
	// RF-F029 per-workspace custom tracking domain. TrackingDomain holds the
	// branded hostname (e.g. "track.brand.example") that replaces the instance
	// domain as the base of every /t/* link, pixel and web-view URL generated
	// for this workspace's emails — but ONLY once it is verified. Ownership is
	// proven with a TXT record carrying TrackingDomainToken (the same
	// verification mechanism as sender domains), and an unverified hostname is
	// never used: URL generation reads rows where tracking_domain_verified is
	// true. TrackingDomainVerifiedAt stamps the successful TXT check; changing
	// the hostname resets the verification state.
	TrackingDomain           string     `json:"tracking_domain"`
	TrackingDomainToken      string     `json:"tracking_domain_token"`
	TrackingDomainVerified   bool       `json:"tracking_domain_verified"`
	TrackingDomainVerifiedAt *time.Time `json:"tracking_domain_verified_at,omitempty"`
	CreatedAt                time.Time  `json:"created_at"`
	UpdatedAt                time.Time  `json:"updated_at"`
}
