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

package handlers

import (
	"errors"
	"strings"
	"time"

	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
)

// TagHandler serves the workspace tag taxonomy (RF-F076 / GAP-29 / CON-006):
// tag CRUD, the autocompletion-friendly listing, and the attach/detach of
// tags on subscribers plus the tag-filtered subscriber listing. Tags live in
// their own repository; the subscriber repository is consulted only to
// resolve and ownership-check the tagged subscriber.
type TagHandler struct {
	tags        *repositories.TagRepository
	subscribers *repositories.SubscriberRepository
}

func NewTagHandler(tags *repositories.TagRepository, subscribers *repositories.SubscriberRepository) *TagHandler {
	return &TagHandler{tags: tags, subscribers: subscribers}
}

// TagView is the API shape of a tag row in listings: the tag plus how many
// subscribers in the workspace carry it. The Tag is embedded, so the JSON is
// the flat tag object with subscriber_count added.
type TagView struct {
	models.Tag
	SubscriberCount int64 `json:"subscriber_count"`
}

type ListTagsRequest struct {
	Page   int    `query:"page" default:"0"`
	Size   int    `query:"size" default:"20"`
	Search string `query:"search"`
}

type CreateTagRequest struct {
	Body struct {
		Name  string `json:"name" required:"true" maxLength:"64"`
		Color string `json:"color" maxLength:"20"`
	} `json:"body"`
}

type UpdateTagRequest struct {
	ID   int `param:"id"`
	Body struct {
		// Empty fields are kept (the subscriber Update convention).
		Name  string `json:"name" maxLength:"64"`
		Color string `json:"color" maxLength:"20"`
	} `json:"body"`
}

type DeleteTagRequest struct {
	ID int `param:"id"`
}

type ListTagSubscribersRequest struct {
	ID   int `param:"id"`
	Page int `query:"page" default:"0"`
	Size int `query:"size" default:"20"`
}

type ListSubscriberTagsRequest struct {
	ID int `param:"id"`
}

type AssignSubscriberTagsRequest struct {
	ID   int `param:"id"`
	Body struct {
		// Tags are labels; unknown ones are created in the workspace on the
		// fly (find-or-create), so assigning is a single round trip.
		Tags []string `json:"tags" required:"true"`
	} `json:"body"`
}

type DetachSubscriberTagRequest struct {
	ID    int `param:"id"`
	TagID int `param:"tag_id"`
}

// maxAssignBatch caps one assign call so a hostile body cannot fan out into
// an unbounded tag-creation loop.
const maxAssignBatch = 100

// List returns the workspace's tags ordered by name with their subscriber
// counts — the autocompletion-friendly listing (distinct labels, guaranteed
// by the per-workspace unique index).
func (h *TagHandler) List(c *okapi.Context, req *ListTagsRequest) error {
	scope := getScope(c)
	page, size, offset := normalizePageParams(req.Page, req.Size)

	tags, total, err := h.tags.FindByScope(scope, req.Search, size, offset)
	if err != nil {
		return c.AbortInternalServerError("failed to list tags")
	}

	counts, err := h.tags.CountMembers(tagIDs(tags))
	if err != nil {
		return c.AbortInternalServerError("failed to count tag members")
	}

	views := make([]TagView, 0, len(tags))
	for _, tag := range tags {
		views = append(views, TagView{Tag: tag, SubscriberCount: counts[tag.ID]})
	}
	return paginated(c, views, total, page, size)
}

// Create adds a label to the workspace taxonomy. Labels are stored
// normalized (trimmed, lowercase); a duplicate is a 409.
func (h *TagHandler) Create(c *okapi.Context, req *CreateTagRequest) error {
	if err := requireEdit(c); err != nil {
		return c.AbortForbidden("Insufficient workspace permissions", err)
	}
	scope := getScope(c)

	name, okName := repositories.NormalizeTagName(req.Body.Name)
	if !okName {
		return c.AbortBadRequest(repositories.ErrInvalidTagName.Error())
	}

	tag := &models.Tag{
		UserID:      scope.UserID,
		WorkspaceID: scope.WorkspaceID,
		Name:        name,
		Color:       strings.TrimSpace(req.Body.Color),
	}
	if err := h.tags.Create(tag); err != nil {
		return c.AbortConflict("tag already exists")
	}
	return created(c, tag)
}

// Update renames a tag or recolors it. Renames propagate everywhere (the
// name lives only on the tag row); a rename colliding with another tag is a
// 409.
func (h *TagHandler) Update(c *okapi.Context, req *UpdateTagRequest) error {
	if err := requireEdit(c); err != nil {
		return c.AbortForbidden("Insufficient workspace permissions", err)
	}
	tag, err := h.tags.FindByID(uint(req.ID))
	if err != nil || !ownsResource(c, tag.UserID, tag.WorkspaceID) {
		return c.AbortNotFound("tag not found")
	}

	if req.Body.Name != "" {
		name, okName := repositories.NormalizeTagName(req.Body.Name)
		if !okName {
			return c.AbortBadRequest(repositories.ErrInvalidTagName.Error())
		}
		// Find-only duplicate check (EnsureByName would create the row).
		if existing, err := h.tags.FindByNames(getScope(c), []string{name}); err == nil &&
			len(existing) > 0 && existing[0].ID != tag.ID {
			return c.AbortConflict("tag name already in use")
		}
		tag.Name = name
	}
	if req.Body.Color != "" {
		tag.Color = strings.TrimSpace(req.Body.Color)
	}
	now := time.Now()
	tag.UpdatedAt = &now

	if err := h.tags.Update(tag); err != nil {
		return c.AbortInternalServerError("failed to update tag")
	}
	return ok(c, tag)
}

// Delete removes a tag and its associations (the join rows go with it;
// subscribers are untouched).
func (h *TagHandler) Delete(c *okapi.Context, req *DeleteTagRequest) error {
	if err := requireEdit(c); err != nil {
		return c.AbortForbidden("Insufficient workspace permissions", err)
	}
	tag, err := h.tags.FindByID(uint(req.ID))
	if err != nil || !ownsResource(c, tag.UserID, tag.WorkspaceID) {
		return c.AbortNotFound("tag not found")
	}
	if err := h.tags.Delete(tag.ID); err != nil {
		return c.AbortInternalServerError("failed to delete tag")
	}
	return noContent(c)
}

// TagSubscribers pages the subscribers carrying one tag — the list-contacts-
// filtered-by-tag read. The tag must belong to the caller's workspace.
func (h *TagHandler) TagSubscribers(c *okapi.Context, req *ListTagSubscribersRequest) error {
	scope := getScope(c)
	tag, err := h.tags.FindByID(uint(req.ID))
	if err != nil || !ownsResource(c, tag.UserID, tag.WorkspaceID) {
		return c.AbortNotFound("tag not found")
	}
	page, size, offset := normalizePageParams(req.Page, req.Size)
	items, total, err := h.tags.ListSubscribersByTag(scope, tag.ID, size, offset)
	if err != nil {
		return c.AbortInternalServerError("failed to list tagged subscribers")
	}
	return paginated(c, items, total, page, size)
}

// SubscriberTags lists one subscriber's tags.
func (h *TagHandler) SubscriberTags(c *okapi.Context, req *ListSubscriberTagsRequest) error {
	sub, err := h.subscribers.FindByID(uint(req.ID))
	if err != nil || !ownsResource(c, sub.UserID, sub.WorkspaceID) {
		return c.AbortNotFound("subscriber not found")
	}
	tags, err := h.tags.ListForSubscriber(sub.ID)
	if err != nil {
		return c.AbortInternalServerError("failed to list subscriber tags")
	}
	if tags == nil {
		tags = []models.Tag{}
	}
	return ok(c, tags)
}

// AssignSubscriberTags attaches every named tag to the subscriber, creating
// labels that do not exist yet (find-or-create per name). Assigning an
// already-attached tag is an idempotent no-op. The subscriber's full tag set
// is returned so the UI can re-render its chips from the response.
func (h *TagHandler) AssignSubscriberTags(c *okapi.Context, req *AssignSubscriberTagsRequest) error {
	if err := requireEdit(c); err != nil {
		return c.AbortForbidden("Insufficient workspace permissions", err)
	}
	scope := getScope(c)

	sub, err := h.subscribers.FindByID(uint(req.ID))
	if err != nil || !ownsResource(c, sub.UserID, sub.WorkspaceID) {
		return c.AbortNotFound("subscriber not found")
	}
	if len(req.Body.Tags) == 0 {
		return c.AbortBadRequest("tags is required")
	}
	if len(req.Body.Tags) > maxAssignBatch {
		return c.AbortBadRequest("assign at most 100 tags in one request")
	}

	for _, raw := range req.Body.Tags {
		tag, err := h.tags.EnsureByName(scope, raw)
		if err != nil {
			if errors.Is(err, repositories.ErrInvalidTagName) {
				return c.AbortBadRequest(err.Error())
			}
			return c.AbortInternalServerError("failed to assign tags")
		}
		if err := h.tags.Attach(tag.ID, sub.ID); err != nil {
			return c.AbortInternalServerError("failed to assign tags")
		}
	}

	tags, err := h.tags.ListForSubscriber(sub.ID)
	if err != nil {
		return c.AbortInternalServerError("failed to list subscriber tags")
	}
	if tags == nil {
		tags = []models.Tag{}
	}
	return ok(c, tags)
}

// DetachSubscriberTag removes one tag from one subscriber.
func (h *TagHandler) DetachSubscriberTag(c *okapi.Context, req *DetachSubscriberTagRequest) error {
	if err := requireEdit(c); err != nil {
		return c.AbortForbidden("Insufficient workspace permissions", err)
	}
	sub, err := h.subscribers.FindByID(uint(req.ID))
	if err != nil || !ownsResource(c, sub.UserID, sub.WorkspaceID) {
		return c.AbortNotFound("subscriber not found")
	}
	tag, err := h.tags.FindByID(uint(req.TagID))
	if err != nil || !ownsResource(c, tag.UserID, tag.WorkspaceID) {
		return c.AbortNotFound("tag not found")
	}
	if err := h.tags.Detach(tag.ID, sub.ID); err != nil {
		return c.AbortInternalServerError("failed to remove tag")
	}
	return noContent(c)
}

// tagIDs extracts the ids of a tag page for the member-count query.
func tagIDs(tags []models.Tag) []uint {
	ids := make([]uint, 0, len(tags))
	for _, tag := range tags {
		ids = append(ids, tag.ID)
	}
	return ids
}
