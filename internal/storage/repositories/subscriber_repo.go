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
	"strings"
	"time"

	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/conditions"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type SubscriberRepository struct {
	db *gorm.DB
}

func NewSubscriberRepository(db *gorm.DB) *SubscriberRepository {
	return &SubscriberRepository{db: db}
}

func (r *SubscriberRepository) Create(s *models.Subscriber) error {
	return r.db.Create(s).Error
}

func (r *SubscriberRepository) FindByID(id uint) (*models.Subscriber, error) {
	var s models.Subscriber
	if err := r.db.First(&s, id).Error; err != nil {
		return nil, err
	}
	return &s, nil
}

func (r *SubscriberRepository) FindByEmail(scope ResourceScope, email string) (*models.Subscriber, error) {
	var s models.Subscriber
	q := ApplyScope(r.db, scope).Where("email = ?", strings.ToLower(strings.TrimSpace(email)))
	if err := q.First(&s).Error; err != nil {
		return nil, err
	}
	return &s, nil
}

// FindAllByEmail finds all subscribers with the given email address across all scopes.
func (r *SubscriberRepository) FindAllByEmail(email string, result *[]models.Subscriber) error {
	return r.db.Where("email = ?", strings.ToLower(strings.TrimSpace(email))).Find(result).Error
}

func (r *SubscriberRepository) FindByScope(scope ResourceScope, search, status string, limit, offset int) ([]models.Subscriber, int64, error) {
	var items []models.Subscriber
	var total int64

	q := ApplyScope(r.db.Model(&models.Subscriber{}), scope)
	if status != "" {
		q = q.Where("status = ?", status)
	}
	if search != "" {
		q = q.Where("email ILIKE ? OR name ILIKE ?", "%"+search+"%", "%"+search+"%")
	}
	q.Count(&total)

	qFind := ApplyScope(r.db, scope)
	if status != "" {
		qFind = qFind.Where("status = ?", status)
	}
	if search != "" {
		qFind = qFind.Where("email ILIKE ? OR name ILIKE ?", "%"+search+"%", "%"+search+"%")
	}
	if err := qFind.Order("created_at DESC").Limit(limit).Offset(offset).Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (r *SubscriberRepository) Update(s *models.Subscriber) error {
	return r.db.Save(s).Error
}

func (r *SubscriberRepository) Delete(id uint) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		// Remove from all static lists first
		if err := tx.Where("subscriber_id = ?", id).Delete(&models.SubscriberListMember{}).Error; err != nil {
			return err
		}
		return tx.Delete(&models.Subscriber{}, id).Error
	})
}

// BulkCreate inserts subscribers in batches, skipping duplicates.
func (r *SubscriberRepository) BulkCreate(subscribers []models.Subscriber) (created int, skipped int, err error) {
	if len(subscribers) == 0 {
		return 0, 0, nil
	}
	result := r.db.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(subscribers, 100)
	if result.Error != nil {
		return 0, 0, result.Error
	}
	created = int(result.RowsAffected)
	skipped = len(subscribers) - created
	return created, skipped, nil
}

// FindByFilterRules evaluates dynamic segment filter rules against subscribers.
func (r *SubscriberRepository) FindByFilterRules(scope ResourceScope, rules models.FilterRules, limit, offset int) ([]models.Subscriber, int64, error) {
	var items []models.Subscriber
	var total int64

	// SF-103: the FilterRule currency rides the unified evaluator — the same
	// SQL translation the delegating applyFilterRules below carries out.
	ev := conditions.NewFilterRuleEvaluator(rules)
	q, err := ev.WhereSQL(ApplyScope(r.db.Model(&models.Subscriber{}), scope))
	if err != nil {
		return nil, 0, err
	}
	q.Count(&total)

	qFind, err := ev.WhereSQL(ApplyScope(r.db, scope))
	if err != nil {
		return nil, 0, err
	}
	if err := qFind.Order("created_at DESC").Limit(limit).Offset(offset).Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// CountByFilterRules returns the count of subscribers matching filter rules.
func (r *SubscriberRepository) CountByFilterRules(scope ResourceScope, rules models.FilterRules) (int64, error) {
	var count int64
	ev := conditions.NewFilterRuleEvaluator(rules)
	q, err := ev.WhereSQL(ApplyScope(r.db.Model(&models.Subscriber{}), scope))
	if err != nil {
		return 0, err
	}
	if err := q.Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

// applyFilterRules translates FilterRules into SQL WHERE clauses — the
// SF-103 delegate: the implementation moved verbatim to the conditions
// package (ApplyFilterRuleSQL); this method keeps the repository's own name
// (and the cross-engine tests that drive it) working unchanged.
func (r *SubscriberRepository) applyFilterRules(q *gorm.DB, rules models.FilterRules) *gorm.DB {
	return conditions.ApplyFilterRuleSQL(q, rules)
}

// ---------- bulk operations (GAP-31 / CON-011) ----------
//
// The bulk mutations take an explicit, already-capped ID list (the handler
// validates the selector against MaxSubscriberBulkIDs and resolves segment
// selectors through SegmentRepository before calling in) and run in bounded
// chunks inside one transaction, so a full batch can never build a single
// unbounded statement.

// subscriberBulkChunkSize bounds every bulk statement: at most this many IDs
// per DELETE/UPDATE/SELECT, whatever the selector size.
const subscriberBulkChunkSize = 200

// bulkIDChunks splits a selector into chunk-sized slices.
func bulkIDChunks(ids []uint) [][]uint {
	var chunks [][]uint
	for start := 0; start < len(ids); start += subscriberBulkChunkSize {
		end := start + subscriberBulkChunkSize
		if end > len(ids) {
			end = len(ids)
		}
		chunks = append(chunks, ids[start:end])
	}
	return chunks
}

// FindByIDsInScope resolves a bulk selector's IDs to the subscriber rows that
// actually exist inside the scope (GAP-31): the difference to the requested
// set is the selector's skipped/not-found tail. Rows come back unordered
// beyond chunking — callers account by ID.
func (r *SubscriberRepository) FindByIDsInScope(scope ResourceScope, ids []uint) ([]models.Subscriber, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var items []models.Subscriber
	for _, chunk := range bulkIDChunks(ids) {
		var chunkItems []models.Subscriber
		if err := ApplyScope(r.db, scope).Where("id IN ?", chunk).Find(&chunkItems).Error; err != nil {
			return nil, err
		}
		items = append(items, chunkItems...)
	}
	return items, nil
}

// BulkDeleteByIDs removes the given in-scope subscribers and their static-list
// memberships in one transaction (GAP-31), mirroring the single-item Delete:
// memberships first, then the rows. Rows outside the scope are left untouched
// — the handler accounts them as skipped before calling in. Returns the
// number of subscribers deleted.
func (r *SubscriberRepository) BulkDeleteByIDs(scope ResourceScope, ids []uint) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	var affected int64
	err := r.db.Transaction(func(tx *gorm.DB) error {
		affected = 0
		for _, chunk := range bulkIDChunks(ids) {
			// The membership cleanup is narrowed to the in-scope rows via a
			// correlated subquery: an out-of-scope id that merely rides along
			// in the selector keeps its subscriber row, so its memberships
			// survive with it.
			scopedIDs := ApplyScope(tx.Model(&models.Subscriber{}), scope).Where("id IN ?", chunk).Select("id")
			if err := tx.Where("subscriber_id IN (?)", scopedIDs).Delete(&models.SubscriberListMember{}).Error; err != nil {
				return err
			}
			res := ApplyScope(tx.Model(&models.Subscriber{}), scope).Where("id IN ?", chunk).Delete(&models.Subscriber{})
			if res.Error != nil {
				return res.Error
			}
			affected += res.RowsAffected
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return affected, nil
}

// BulkUpdateStatus flips the given in-scope subscribers to the target status
// in one transaction (GAP-31). Rows already carrying the target status are
// guarded out (`status <> ?`) so they count as no-ops, and a transition to
// unsubscribed stamps unsubscribed_at exactly like the single-item Update —
// the domain's only persisted transition side effect. Returns the number of
// subscribers actually changed.
func (r *SubscriberRepository) BulkUpdateStatus(scope ResourceScope, ids []uint, to models.SubscriberStatus) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	updates := map[string]any{"status": to}
	if to == models.SubscriberStatusUnsubscribed {
		updates["unsubscribed_at"] = time.Now()
	}
	var affected int64
	err := r.db.Transaction(func(tx *gorm.DB) error {
		affected = 0
		for _, chunk := range bulkIDChunks(ids) {
			res := ApplyScope(tx.Model(&models.Subscriber{}), scope).
				Where("id IN ?", chunk).
				Where("status <> ?", to).
				Updates(updates)
			if res.Error != nil {
				return res.Error
			}
			affected += res.RowsAffected
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return affected, nil
}

// UpdateLanguage sets one subscriber's email-language preference
// (RF-F073 preference center). A single-column update, not a whole-row
// save: a preference-center save must never clobber a concurrent dashboard
// edit of another field. Reports gorm.ErrRecordNotFound when the subscriber
// is gone (RowsAffected 0).
func (r *SubscriberRepository) UpdateLanguage(id uint, language string) error {
	res := r.db.Model(&models.Subscriber{}).
		Where("id = ?", id).
		Update("language", language)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}
