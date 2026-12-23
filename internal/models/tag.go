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

package models

import "time"

// Tag is one label of a workspace's subscriber-tag taxonomy (RF-F076 /
// GAP-29 / CON-006). Names are unique per workspace (unique index
// idx_tag_scope_name) so assignment by name is unambiguous and the
// autocomplete listing can return each distinct label once. Names are stored
// normalized (trimmed, lowercase) by the repository.
type Tag struct {
	ID          uint       `json:"id" gorm:"primaryKey"`
	UserID      uint       `json:"user_id" gorm:"index;not null"`
	WorkspaceID *uint      `json:"workspace_id,omitempty" gorm:"uniqueIndex:idx_tag_scope_name;index"`
	Name        string     `json:"name" gorm:"uniqueIndex:idx_tag_scope_name;not null;size:64"`
	Color       string     `json:"color" gorm:"size:20;default:''"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   *time.Time `json:"updated_at"`
	User        User       `json:"-" gorm:"foreignKey:UserID"`
}

// SubscriberTag is the join row attaching a subscriber to a tag (RF-F076).
// The pair is unique, so re-assigning an existing tag is an idempotent
// no-op. Both foreign keys cascade: deleting a tag or a subscriber removes
// its join rows automatically, mirroring how the subscriber-list join
// cleans up (subscriber_repo.go removes list members explicitly).
type SubscriberTag struct {
	ID           uint      `json:"id" gorm:"primaryKey"`
	TagID        uint      `json:"tag_id" gorm:"uniqueIndex:idx_subtag;not null;index"`
	SubscriberID uint      `json:"subscriber_id" gorm:"uniqueIndex:idx_subtag;not null;index"`
	CreatedAt    time.Time `json:"created_at"`

	Tag        Tag        `json:"-" gorm:"foreignKey:TagID;references:ID;constraint:OnDelete:CASCADE"`
	Subscriber Subscriber `json:"-" gorm:"foreignKey:SubscriberID;references:ID;constraint:OnDelete:CASCADE"`
}
