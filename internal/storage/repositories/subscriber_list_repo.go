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
	"gorm.io/gorm/clause"
)

type SubscriberListRepository struct {
	db *gorm.DB
}

func NewSubscriberListRepository(db *gorm.DB) *SubscriberListRepository {
	return &SubscriberListRepository{db: db}
}

func (r *SubscriberListRepository) Create(list *models.SubscriberList) error {
	return r.db.Create(list).Error
}

func (r *SubscriberListRepository) FindByID(id uint) (*models.SubscriberList, error) {
	var list models.SubscriberList
	if err := r.db.First(&list, id).Error; err != nil {
		return nil, err
	}
	return &list, nil
}

// FindByNameForScope resolves a list by name within the given scope.
func (r *SubscriberListRepository) FindByNameForScope(scope ResourceScope, name string) (*models.SubscriberList, error) {
	var list models.SubscriberList
	if err := ApplyScope(r.db, scope).Where("name = ?", name).First(&list).Error; err != nil {
		return nil, err
	}
	return &list, nil
}

func (r *SubscriberListRepository) FindByScope(scope ResourceScope, limit, offset int) ([]models.SubscriberList, int64, error) {
	var items []models.SubscriberList
	var total int64

	ApplyScope(r.db.Model(&models.SubscriberList{}), scope).Count(&total)

	if err := ApplyScope(r.db, scope).
		Order("created_at DESC").
		Limit(limit).Offset(offset).
		Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (r *SubscriberListRepository) Update(list *models.SubscriberList) error {
	return r.db.Save(list).Error
}

func (r *SubscriberListRepository) Delete(id uint) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("list_id = ?", id).Delete(&models.SubscriberListMember{}).Error; err != nil {
			return err
		}
		return tx.Delete(&models.SubscriberList{}, id).Error
	})
}

func (r *SubscriberListRepository) AddMember(member *models.SubscriberListMember) error {
	return r.db.Clauses(clause.OnConflict{DoNothing: true}).Create(member).Error
}

func (r *SubscriberListRepository) RemoveMember(listID, subscriberID uint) error {
	return r.db.Where("list_id = ? AND subscriber_id = ?", listID, subscriberID).
		Delete(&models.SubscriberListMember{}).Error
}

func (r *SubscriberListRepository) ListMembers(listID uint, limit, offset int) ([]models.Subscriber, int64, error) {
	var subscribers []models.Subscriber
	var total int64

	r.db.Model(&models.SubscriberListMember{}).Where("list_id = ?", listID).Count(&total)

	if err := r.db.
		Joins("JOIN subscriber_list_members ON subscriber_list_members.subscriber_id = subscribers.id").
		Where("subscriber_list_members.list_id = ?", listID).
		Order("subscribers.created_at DESC").
		Limit(limit).Offset(offset).
		Find(&subscribers).Error; err != nil {
		return nil, 0, err
	}
	return subscribers, total, nil
}

func (r *SubscriberListRepository) MemberCount(listID uint) int64 {
	var count int64
	r.db.Model(&models.SubscriberListMember{}).Where("list_id = ?", listID).Count(&count)
	return count
}

// IsMember returns true when the subscriber is currently a member of the list.
// Used by the API Subscribe endpoint to decide whether a call actually added
// a new member (so the response's member_added flag is accurate).
func (r *SubscriberListRepository) IsMember(listID, subscriberID uint) bool {
	var count int64
	r.db.Model(&models.SubscriberListMember{}).
		Where("list_id = ? AND subscriber_id = ?", listID, subscriberID).
		Count(&count)
	return count > 0
}

func (r *SubscriberListRepository) BulkAddMembers(listID uint, subscriberIDs []uint) (int, error) {
	if len(subscriberIDs) == 0 {
		return 0, nil
	}
	var members []models.SubscriberListMember
	for _, sid := range subscriberIDs {
		members = append(members, models.SubscriberListMember{
			ListID:       listID,
			SubscriberID: sid,
		})
	}
	result := r.db.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(members, 100)
	return int(result.RowsAffected), result.Error
}

// FindMember returns the membership row for one (list, subscriber) pair.
// gorm.ErrRecordNotFound when the contact is not currently a member —
// including after a list-scoped opt-out, which deletes the row.
func (r *SubscriberListRepository) FindMember(listID, subscriberID uint) (*models.SubscriberListMember, error) {
	var member models.SubscriberListMember
	if err := r.db.Where("list_id = ? AND subscriber_id = ?", listID, subscriberID).
		First(&member).Error; err != nil {
		return nil, err
	}
	return &member, nil
}

// MemberStatus reports the membership's consent status and existence for one
// (list, subscriber) pair (RF-F075).
func (r *SubscriberListRepository) MemberStatus(listID, subscriberID uint) (models.SubscriberListMemberStatus, bool) {
	member, err := r.FindMember(listID, subscriberID)
	if err != nil {
		return "", false
	}
	return member.Status, true
}

// ConfirmMember flips a pending membership to confirmed and stamps the
// confirmation time (RF-F075 consent evidence). Returns whether a pending
// row was actually updated — an already-confirmed row is left untouched, so
// the hosted confirm page treats a second click as an idempotent success.
func (r *SubscriberListRepository) ConfirmMember(listID, subscriberID uint) (bool, error) {
	now := time.Now()
	res := r.db.Model(&models.SubscriberListMember{}).
		Where("list_id = ? AND subscriber_id = ? AND status = ?", listID, subscriberID, models.MemberStatusPending).
		Updates(map[string]any{"status": models.MemberStatusConfirmed, "confirmed_at": now})
	return res.RowsAffected > 0, res.Error
}

// ListConfirmedMembers is the campaign-audience view of a static list
// (RF-F075): members whose membership is confirmed. A pending membership is
// still awaiting its double-opt-in confirmation and never resolves into an
// audience.
func (r *SubscriberListRepository) ListConfirmedMembers(listID uint, limit, offset int) ([]models.Subscriber, int64, error) {
	var subscribers []models.Subscriber
	var total int64

	r.db.Model(&models.SubscriberListMember{}).
		Where("list_id = ? AND status = ?", listID, models.MemberStatusConfirmed).
		Count(&total)

	if err := r.db.
		Joins("JOIN subscriber_list_members ON subscriber_list_members.subscriber_id = subscribers.id").
		Where("subscriber_list_members.list_id = ? AND subscriber_list_members.status = ?", listID, models.MemberStatusConfirmed).
		Order("subscribers.created_at DESC").
		Limit(limit).Offset(offset).
		Find(&subscribers).Error; err != nil {
		return nil, 0, err
	}
	return subscribers, total, nil
}

// ListMembersWithStatus is the dashboard member view (RF-F075): every current
// member with its membership consent status, so pending double-opt-in rows
// are visible (and resendable) next to confirmed ones.
func (r *SubscriberListRepository) ListMembersWithStatus(listID uint, limit, offset int) ([]models.SubscriberWithMemberStatus, int64, error) {
	var members []models.SubscriberWithMemberStatus
	var total int64

	r.db.Model(&models.SubscriberListMember{}).Where("list_id = ?", listID).Count(&total)

	if err := r.db.Table("subscribers").
		Select("subscribers.*, subscriber_list_members.status AS member_status").
		Joins("JOIN subscriber_list_members ON subscriber_list_members.subscriber_id = subscribers.id").
		Where("subscriber_list_members.list_id = ?", listID).
		Order("subscribers.created_at DESC").
		Limit(limit).Offset(offset).
		Find(&members).Error; err != nil {
		return nil, 0, err
	}
	return members, total, nil
}

// SuppressMember records a list-scoped opt-out (works for static and dynamic
func (r *SubscriberListRepository) SuppressMember(listID, subscriberID uint, reason string) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		row := models.SubscriberListUnsubscribe{
			ListID:         listID,
			SubscriberID:   subscriberID,
			Reason:         reason,
			UnsubscribedAt: time.Now(),
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
			return err
		}

		return tx.Where("list_id = ? AND subscriber_id = ?", listID, subscriberID).
			Delete(&models.SubscriberListMember{}).Error
	})
}

// SuppressedSubscriberIDs returns the set of subscriber IDs that have opted
func (r *SubscriberListRepository) SuppressedSubscriberIDs(listID uint) (map[uint]struct{}, error) {
	var ids []uint
	if err := r.db.Model(&models.SubscriberListUnsubscribe{}).
		Where("list_id = ?", listID).
		Pluck("subscriber_id", &ids).Error; err != nil {
		return nil, err
	}
	out := make(map[uint]struct{}, len(ids))
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return out, nil
}

// IsSuppressed checks whether a subscriber has opted out of a specific list.
func (r *SubscriberListRepository) IsSuppressed(listID, subscriberID uint) bool {
	var count int64
	r.db.Model(&models.SubscriberListUnsubscribe{}).
		Where("list_id = ? AND subscriber_id = ?", listID, subscriberID).
		Count(&count)
	return count > 0
}

func (r *SubscriberListRepository) UnsuppressMember(listID, subscriberID uint) error {
	return r.db.Where("list_id = ? AND subscriber_id = ?", listID, subscriberID).
		Delete(&models.SubscriberListUnsubscribe{}).Error
}

// BulkAddMembersWithStatus inserts memberships with an explicit consent
// status (GAP-31 bulk list add): pending rows on double-opt-in lists,
// confirmed otherwise — the single-member AddMember semantics, batched.
// Duplicates are ON CONFLICT no-ops; the handler accounts them as
// already-member skips via its own pre-check. Runs in bounded chunks inside
// one transaction. Returns the number of memberships created.
func (r *SubscriberListRepository) BulkAddMembersWithStatus(listID uint, subscriberIDs []uint, status models.SubscriberListMemberStatus) (int64, error) {
	if len(subscriberIDs) == 0 {
		return 0, nil
	}
	var affected int64
	err := r.db.Transaction(func(tx *gorm.DB) error {
		affected = 0
		for _, chunk := range bulkIDChunks(subscriberIDs) {
			members := make([]models.SubscriberListMember, 0, len(chunk))
			for _, sid := range chunk {
				members = append(members, models.SubscriberListMember{
					ListID:       listID,
					SubscriberID: sid,
					Status:       status,
				})
			}
			res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&members)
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

// BulkRemoveMembers deletes the given subscribers' memberships from one list
// (GAP-31 bulk list remove) in bounded chunks inside one transaction.
// Memberships that do not exist are no-ops; the difference to the requested
// set is the handler's not-member skip tail. Returns the number of
// memberships removed.
func (r *SubscriberListRepository) BulkRemoveMembers(listID uint, subscriberIDs []uint) (int64, error) {
	if len(subscriberIDs) == 0 {
		return 0, nil
	}
	var affected int64
	err := r.db.Transaction(func(tx *gorm.DB) error {
		affected = 0
		for _, chunk := range bulkIDChunks(subscriberIDs) {
			res := tx.Where("list_id = ?", listID).
				Where("subscriber_id IN ?", chunk).
				Delete(&models.SubscriberListMember{})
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

// MemberRowsForSubscriber returns every membership row of one subscriber
// across all lists (RF-F073 preference center). The list-scoped opt-out
// deletes the membership row, so what this returns is exactly the set of
// lists the recipient can currently opt out of.
func (r *SubscriberListRepository) MemberRowsForSubscriber(subscriberID uint) ([]models.SubscriberListMember, error) {
	var members []models.SubscriberListMember
	if err := r.db.Where("subscriber_id = ?", subscriberID).
		Find(&members).Error; err != nil {
		return nil, err
	}
	return members, nil
}

// SuppressionRowsForSubscriber returns every list-scoped opt-out row of one
// subscriber (RF-F073 preference center): the lists the recipient previously
// left and can opt back into.
func (r *SubscriberListRepository) SuppressionRowsForSubscriber(subscriberID uint) ([]models.SubscriberListUnsubscribe, error) {
	var rows []models.SubscriberListUnsubscribe
	if err := r.db.Where("subscriber_id = ?", subscriberID).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}
