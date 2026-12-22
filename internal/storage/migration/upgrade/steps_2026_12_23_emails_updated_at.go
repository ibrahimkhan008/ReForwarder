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

// applyEmailsUpdatedAt backfills the emails.updated_at column the queue
// reconcile sweep's staleness window and CAS claims read (RF-F048). The
// column itself is added by the Email AutoMigrate on boot (additive nullable
// column, the SF-08 expires_at precedent), so on existing deployments every
// pre-existing row starts NULL — and `updated_at < cutoff` never matches a
// NULL, which would leave already-stuck rows unhealable forever. Backfill
// with the best-known last-touch time: the sent timestamp for delivered
// mail, else the creation time. Fresh installs seal this step without
// applying it — gorm writes updated_at on every insert and update, so no row
// is ever NULL there.
func applyEmailsUpdatedAt(tx *gorm.DB) error {
	if err := tx.Exec(
		`UPDATE emails SET updated_at = COALESCE(sent_at, created_at, now()) WHERE updated_at IS NULL`,
	).Error; err != nil {
		return fmt.Errorf("backfill null emails.updated_at: %w", err)
	}
	return nil
}
