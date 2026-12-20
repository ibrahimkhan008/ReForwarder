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

import (
	"strings"
	"time"

	"github.com/lib/pq"
)

type SMTPCredential struct {
	ID           uint           `json:"id" gorm:"primaryKey"`
	WorkspaceID  uint           `json:"workspace_id" gorm:"index;not null"`
	UserID       uint           `json:"user_id" gorm:"index;not null"` // creator, for audit
	Name         string         `json:"name" gorm:"not null"`
	Username     string         `json:"username" gorm:"uniqueIndex;not null"`
	PasswordHash string         `json:"-" gorm:"not null"`
	AllowedIPs   pq.StringArray `json:"allowed_ips" gorm:"type:text[]"`
	// DomainScope restricts the sender domains the credential may use at
	// SMTP time: "multiple" (default, no restriction beyond the tenant's
	// verified domains) or "single" (only the scoped Domain is allowed).
	DomainScope string `json:"domain_scope" gorm:"not null;default:multiple"`
	// Domain is the single allowed sender domain when DomainScope=single;
	// empty otherwise. Enforced on both listeners (MSA + relay), fail-closed.
	// AllowedDomains is the explicit sender-domain allowlist when
	// DomainScope=limited: the credential may send ONLY as these domains, on
	// both listeners, without any workspace ownership verification (the
	// creator explicitly allowlisted them — the point is a dedicated sending
	// domain that is not verified in the workspace still works through the
	// credential). Empty for the other scopes; an empty list on a limited
	// credential refuses everything (fail-closed).
	AllowedDomains pq.StringArray `json:"allowed_domains" gorm:"type:text[];default:'{}'"`
	// ConnectionType is display metadata for the dashboard: which SMTP
	// hostname to show the creator ("internal" = the server's internal relay
	// hostname, "public" = the public endpoint). It is fixed at creation and
	// carries no authentication weight — the same credential authenticates on
	// either hostname. Existing rows backfill to "internal" (the pre-existing
	// displayed-host behavior) via ADD COLUMN DEFAULT.
	ConnectionType string `json:"connection_type" gorm:"not null;default:internal"`
	// Hostname is the optional per-credential display-hostname override: when
	// set, the dashboard shows it as the SMTP host for this credential (both
	// connection types); empty keeps the server-derived host for the
	// connection type (cfg.SMTPRelayHostname for internal,
	// cfg.SMTPRelayPublicHostname for public). Display metadata only — it
	// never gates authentication — and it is not unique per credential.
	// Existing rows backfill to '' (server-derived) via ADD COLUMN DEFAULT.
	Hostname   string     `json:"hostname" gorm:"not null;default:''"`
	Domain     string     `json:"domain" gorm:""`
	Revoked    bool       `json:"revoked" gorm:"default:false"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`

	User User `json:"-" gorm:"foreignKey:UserID"`
}

func (k *SMTPCredential) IsValid() bool {
	return !k.Revoked
}

// AllowsDomain reports whether the credential may send as the given domain.
// Limited scope: case-insensitive membership of the allowlist (empty list
// fails closed). Legacy single scope: exact match against Domain. Empty or
// unknown sender domains never pass.
//
// The "single" literal below is smtprelay.DomainScopeSingle; the models
// package cannot import smtprelay (smtprelay imports models).
func (c *SMTPCredential) AllowsDomain(domain string) bool {
	d := strings.ToLower(strings.TrimSpace(domain))
	if d == "" {
		return false
	}
	if c.DomainScope == "single" {
		return d == strings.ToLower(strings.TrimSpace(c.Domain))
	}
	for _, allowed := range c.AllowedDomains {
		if strings.ToLower(strings.TrimSpace(allowed)) == d {
			return true
		}
	}
	return false
}
