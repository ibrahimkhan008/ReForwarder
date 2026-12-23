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
	"github.com/goposta/posta/internal/models"
)

// ListMessagesForExport returns one page of the message history for the CSV
// export stream (GAP-27): the same rows and filters as ListFilteredMessages,
// but the page bounds are the caller's — the export pager walks fixed-size
// batches under its own row cap, so the list endpoint's page-size clamp does
// not apply. Rows stay slim (slimEmailColumns): an export never reads the
// bodies or content blobs, exactly like the message-history list.
func (r *EmailRepository) ListMessagesForExport(scope ResourceScope, f EmailFilter, limit, offset int) ([]models.Email, int64, error) {
	var items []models.Email
	var total int64

	if err := applyEmailFilter(r.db.Model(&models.Email{}), scope, f).Count(&total).Error; err != nil {
		return nil, 0, err
	}

	if err := applyEmailFilter(r.db, scope, f).
		Select(slimEmailColumns).
		Order("created_at DESC").
		Limit(limit).Offset(offset).
		Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}
