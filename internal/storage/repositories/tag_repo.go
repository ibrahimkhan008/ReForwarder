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
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/goposta/posta/internal/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TagRepository owns the workspace tag taxonomy and the tag↔subscriber join
// (RF-F076 / GAP-29 / CON-006). Tags are unique per workspace by name, which
// makes assignment-by-name unambiguous and keeps the autocomplete listing
// duplicate-free. Subscriber rows are never written here — tagging only
// touches the join table; the subscriber itself belongs to
// SubscriberRepository.
type TagRepository struct {
	db *gorm.DB
}

func NewTagRepository(db *gorm.DB) *TagRepository {
	return &TagRepository{db: db}
}

// tagNameMaxRunes is the longest label the size:64 column accepts (Postgres
// varchar counts characters, not bytes).
const tagNameMaxRunes = 64

// ErrInvalidTagName reports a label that failed normalization; the handler
// maps it to a 400.
var ErrInvalidTagName = errors.New("tag name must be 1-64 characters without control characters")

// NormalizeTagName canonicalizes a tag label for storage and matching:
// trimmed and lowercased, mirroring the email normalization posture. It is
// valid when 1..64 runes long with no control characters; the boolean is
// false otherwise.
func NormalizeTagName(name string) (string, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || utf8.RuneCountInString(name) > tagNameMaxRunes {
		return "", false
	}
	for _, c := range name {
		if unicode.IsControl(c) {
			return "", false
		}
	}
	return name, true
}

func (r *TagRepository) Create(tag *models.Tag) error {
	return r.db.Create(tag).Error
}

func (r *TagRepository) FindByID(id uint) (*models.Tag, error) {
	var tag models.Tag
	if err := r.db.First(&tag, id).Error; err != nil {
		return nil, err
	}
	return &tag, nil
}

// FindByScope lists the workspace's tags ordered by name (the autocomplete
// listing is alphabetical). The search narrows by label substring.
func (r *TagRepository) FindByScope(scope ResourceScope, search string, limit, offset int) ([]models.Tag, int64, error) {
	var items []models.Tag
	var total int64

	q := ApplyScope(r.db.Model(&models.Tag{}), scope)
	if search != "" {
		q = q.Where("name ILIKE ?", "%"+search+"%")
	}
	q.Count(&total)

	qFind := ApplyScope(r.db, scope)
	if search != "" {
		qFind = qFind.Where("name ILIKE ?", "%"+search+"%")
	}
	if err := qFind.Order("name ASC").Limit(limit).Offset(offset).Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// CountMembers counts, for each given tag, how many subscribers carry it.
// Tags without members are absent from the map (the caller treats a missing
// key as zero).
func (r *TagRepository) CountMembers(tagIDs []uint) (map[uint]int64, error) {
	counts := make(map[uint]int64, len(tagIDs))
	if len(tagIDs) == 0 {
		return counts, nil
	}
	var rows []struct {
		TagID uint
		Count int64
	}
	if err := r.db.Model(&models.SubscriberTag{}).
		Select("tag_id, COUNT(*) AS count").
		Where("tag_id IN ?", tagIDs).
		Group("tag_id").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		counts[row.TagID] = row.Count
	}
	return counts, nil
}

// FindByNames resolves existing tags by their (normalized) labels in scope.
// Missing labels are simply absent — EnsureByName creates them.
func (r *TagRepository) FindByNames(scope ResourceScope, names []string) ([]models.Tag, error) {
	if len(names) == 0 {
		return nil, nil
	}
	var tags []models.Tag
	if err := ApplyScope(r.db, scope).Where("name IN ?", names).Find(&tags).Error; err != nil {
		return nil, err
	}
	return tags, nil
}

// EnsureByName returns the workspace's tag with the given label, creating it
// when missing (find-or-create). Two requests racing to create the same
// label are settled by the unique index: the loser's insert fails and it
// re-reads the winner's row.
func (r *TagRepository) EnsureByName(scope ResourceScope, name string) (*models.Tag, error) {
	normalized, ok := NormalizeTagName(name)
	if !ok {
		return nil, ErrInvalidTagName
	}
	existing, err := r.findByName(scope, normalized)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	tag := &models.Tag{
		UserID:      scope.UserID,
		WorkspaceID: scope.WorkspaceID,
		Name:        normalized,
	}
	if err := r.db.Create(tag).Error; err != nil {
		if existing, lookupErr := r.findByName(scope, normalized); lookupErr == nil {
			return existing, nil
		}
		return nil, err
	}
	return tag, nil
}

func (r *TagRepository) findByName(scope ResourceScope, name string) (*models.Tag, error) {
	var tag models.Tag
	if err := ApplyScope(r.db, scope).Where("name = ?", name).First(&tag).Error; err != nil {
		return nil, err
	}
	return &tag, nil
}

func (r *TagRepository) Update(tag *models.Tag) error {
	return r.db.Save(tag).Error
}

// Delete removes a tag and its join rows. The FK constraints cascade too;
// the explicit delete keeps the cleanup local and readable, the same way
// SubscriberRepository.Delete removes list members first.
func (r *TagRepository) Delete(id uint) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("tag_id = ?", id).Delete(&models.SubscriberTag{}).Error; err != nil {
			return err
		}
		return tx.Delete(&models.Tag{}, id).Error
	})
}

// ListForSubscriber returns the tags attached to one subscriber, ordered by
// name.
func (r *TagRepository) ListForSubscriber(subscriberID uint) ([]models.Tag, error) {
	var tags []models.Tag
	err := r.db.
		Joins("JOIN subscriber_tags ON subscriber_tags.tag_id = tags.id").
		Where("subscriber_tags.subscriber_id = ?", subscriberID).
		Order("tags.name ASC").
		Find(&tags).Error
	return tags, err
}

// Attach joins a subscriber to a tag. Re-attaching an existing pair is an
// idempotent no-op (unique index, ON CONFLICT DO NOTHING).
func (r *TagRepository) Attach(tagID, subscriberID uint) error {
	return r.db.Clauses(clause.OnConflict{DoNothing: true}).
		Create(&models.SubscriberTag{TagID: tagID, SubscriberID: subscriberID}).Error
}

// Detach removes one tag from one subscriber. Detaching a pair that is not
// attached is not an error.
func (r *TagRepository) Detach(tagID, subscriberID uint) error {
	return r.db.Where("tag_id = ? AND subscriber_id = ?", tagID, subscriberID).
		Delete(&models.SubscriberTag{}).Error
}

// ListSubscribersByTag pages the subscribers carrying a tag, newest first —
// the same shape SubscriberRepository.FindByScope returns so the tagged
// listing drops into the dashboard's subscriber tables unchanged. Columns
// are qualified because the join brings a second workspace_id (tags) into
// scope, which would make an unqualified predicate ambiguous. The tag ID
// must already be scope-verified by the caller (FindByID + ownsResource).
func (r *TagRepository) ListSubscribersByTag(scope ResourceScope, tagID uint, limit, offset int) ([]models.Subscriber, int64, error) {
	if scope.WorkspaceID == nil {
		// ApplyScope's posture: no workspace means no rows, not a fallback.
		return nil, 0, nil
	}
	join := "JOIN subscriber_tags ON subscriber_tags.subscriber_id = subscribers.id"
	scoped := func() *gorm.DB {
		return r.db.Model(&models.Subscriber{}).
			Joins(join).
			Where("subscriber_tags.tag_id = ?", tagID).
			Where("subscribers.workspace_id = ?", *scope.WorkspaceID)
	}

	var total int64
	if err := scoped().Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var items []models.Subscriber
	if err := scoped().
		Order("subscribers.created_at DESC").
		Limit(limit).Offset(offset).
		Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}
