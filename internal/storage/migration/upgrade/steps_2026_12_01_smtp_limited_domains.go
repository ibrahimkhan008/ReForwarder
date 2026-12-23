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

package upgrade

import (
	"fmt"

	"gorm.io/gorm"
)

// applySMTPCredentialLimitedDomains backfills the limited-domains allowlist
// scope (RF-F033 round 4): legacy "single"-scoped credentials become
// "limited" with the scoped domain as the sole allowlist entry (the scope
// options are now "multiple"/"limited"; "single" survives only as a legacy
// branch), and NULL allowed_domains arrays normalize to '{}' so the
// membership check reads a deterministic value. The backfilled entry is
// normalized (btrim+lower) to the same canonical shape the service writes.
// Fresh installs seal this
// step without applying it — AutoMigrate creates the allowed_domains column
// with its '{}' default and new rows never carry the legacy single scope.
// (Runtime AllowsDomain is case-insensitive on both sides, so databases that
// already ran the earlier verbatim form of this step remain correct.)
func applySMTPCredentialLimitedDomains(tx *gorm.DB) error {
	if err := tx.Exec(
		`UPDATE smtp_credentials SET domain_scope = 'limited', allowed_domains = ARRAY[btrim(lower(domain))] WHERE domain_scope = 'single' AND domain IS NOT NULL AND btrim(domain) <> ''`,
	).Error; err != nil {
		return fmt.Errorf("backfill single-scope smtp_credentials to limited: %w", err)
	}
	if err := tx.Exec(
		`UPDATE smtp_credentials SET allowed_domains = '{}' WHERE allowed_domains IS NULL`,
	).Error; err != nil {
		return fmt.Errorf("normalize null smtp_credentials.allowed_domains: %w", err)
	}
	return nil
}
