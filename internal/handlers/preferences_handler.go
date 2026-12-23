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

package handlers

import (
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/email"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
)

// preferencesPageCSP mirrors the /t/v web-view hardening (WebView in
// tracking_handler.go) with one divergence: form-action 'self' instead of
// 'none', because this page's toggles and language form POST back to the
// page itself. No script, frame, connection or external style is permitted.
const preferencesPageCSP = "default-src 'none'; img-src https: http: data:; style-src 'unsafe-inline' https:; font-src https: data:; base-uri 'none'; form-action 'self'"

// errPreferencesRepositoryMissing marks an unwired subscriber repository
// (construction passes nil repositories in tests); it renders as the generic
// failure notice, never as token detail.
var errPreferencesRepositoryMissing = errors.New("preferences: subscriber repository not wired")

// The hosted preference center (RF-F073 / GAP-35): a public, server-rendered
// page — same pattern as the unsubscribe and double-opt-in pages — where a
// recipient toggles their list memberships and email language. The HMAC
// preference token is the only credential and names exactly one recipient,
// so every toggle on this file acts on the token's subscriber and on nothing
// else. Toggles write through the existing suppression layer
// (SuppressMember / UnsuppressMember), which is what campaign audience
// resolution gates on (worker/campaign_processor SuppressedSubscriberIDs).

// PreferencesToggleRequest addresses one list toggle under one preference
// token. The recipient is never a request parameter: it comes from the token.
type PreferencesToggleRequest struct {
	Token  string `param:"token"`
	ListID int    `param:"list_id"`
}

// PreferencesPageRequest is the GET of the hosted preference page; Done is
// set when a toggle or language save redirects back.
type PreferencesPageRequest struct {
	Token string `param:"token"`
	Done  string `query:"done"`
}

// SetDOIConfirmation wires the double-opt-in confirmation seams behind the
// preference center's opt-in (RF-F073): re-subscribing to a DOI list re-uses
// the same re-consent flow as the API resubscribe — the membership starts
// pending and the emailed token confirms it. Any nil or empty part leaves
// the confirmation email step inert; memberships still become pending.
func (h *TrackingHandler) SetDOIConfirmation(mailer email.DOIConfirmationSender, links DOIConfirmLinkGenerator, from string) {
	h.doiMailer = mailer
	h.doiLinks = links
	h.doiFrom = strings.TrimSpace(from)
}

// resolvePreferencesRecipient verifies the preference token and loads the one
// recipient it grants access to. Every failure collapses into the same
// not-found notice the other hosted pages render, so tokens stay
// non-enumerable.
func (h *TrackingHandler) resolvePreferencesRecipient(token string) (*models.Subscriber, error) {
	subscriberID, err := h.trackingService.VerifyPreferencesToken(token)
	if err != nil {
		return nil, err
	}
	if h.subRepo == nil {
		return nil, errPreferencesRepositoryMissing
	}
	sub, err := h.subRepo.FindByID(subscriberID)
	if err != nil {
		return nil, err
	}
	return sub, nil
}

// PreferencesPage renders the hosted preference center: every list the
// recipient currently belongs to or has opted out of, with the toggle for
// each, plus the email-language preference.
func (h *TrackingHandler) PreferencesPage(c *okapi.Context, req *PreferencesPageRequest) error {
	sub, err := h.resolvePreferencesRecipient(req.Token)
	if err != nil {
		return trackingNotice(c, http.StatusNotFound, "Link expired", "This preferences link is invalid or has expired.", "error")
	}
	if h.listRepo == nil {
		return trackingNotice(c, http.StatusInternalServerError, "Something went wrong", "We couldn't load your preferences right now. Please try again.", "error")
	}

	rows, err := h.preferenceRows(sub)
	if err != nil {
		return trackingNotice(c, http.StatusInternalServerError, "Something went wrong", "We couldn't load your preferences right now. Please try again.", "error")
	}

	hdr := c.ResponseWriter().Header()
	hdr.Set("Content-Security-Policy", preferencesPageCSP)
	hdr.Set("X-Robots-Tag", "noindex, nofollow")
	hdr.Set("Referrer-Policy", "no-referrer")

	return trackingHTMLView(c, http.StatusOK, "preferences", preferencesData{
		Title:     "Your preferences",
		Heading:   "Manage your subscriptions",
		Recipient: sub.Email,
		Token:     req.Token,
		Lists:     rows,
		Language:  sub.Language,
		Done:      req.Done,
	})
}

// preferenceRows merges the recipient's membership rows and list-scoped
// opt-out rows into one toggle list. Only lists with an existing
// relationship are shown: the preference center toggles existing
// subscriptions, it never signs the recipient up for anything new.
func (h *TrackingHandler) preferenceRows(sub *models.Subscriber) ([]preferencesListRow, error) {
	members, err := h.listRepo.MemberRowsForSubscriber(sub.ID)
	if err != nil {
		return nil, err
	}
	suppressions, err := h.listRepo.SuppressionRowsForSubscriber(sub.ID)
	if err != nil {
		return nil, err
	}

	byList := make(map[uint]*preferencesListRow, len(members)+len(suppressions))
	ids := make([]uint, 0, len(members)+len(suppressions))
	ensure := func(listID uint) *preferencesListRow {
		if row, ok := byList[listID]; ok {
			return row
		}
		row := &preferencesListRow{ListID: listID}
		byList[listID] = row
		ids = append(ids, listID)
		return row
	}
	for _, m := range members {
		row := ensure(m.ListID)
		row.Member = true
		row.Pending = m.Status == models.MemberStatusPending
	}
	for _, s := range suppressions {
		// An opt-out row is authoritative: SuppressMember removes the
		// membership in the same transaction, so a lingering member flag
		// (re-added from another path without UnsuppressMember) still
		// presents as unsubscribed with the opt-in toggle.
		row := ensure(s.ListID)
		row.Suppressed = true
		row.Member = false
		row.Pending = false
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	rows := make([]preferencesListRow, 0, len(ids))
	for _, id := range ids {
		list, err := h.listRepo.FindByID(id)
		if err != nil {
			// The list no longer resolves (deleted lists remove their member
			// rows but a suppression row can outlive a race); skip the row
			// rather than rendering a toggle for a missing list.
			continue
		}
		if !preferencesListInScope(sub, list) {
			continue
		}
		row := byList[id]
		row.Name = list.Name
		row.Description = list.Description
		rows = append(rows, *row)
	}
	return rows, nil
}

// preferencesListInScope reports whether a list belongs to the same
// workspace as the recipient. The preference token never crosses workspace
// boundaries, mirroring the resource scoping of every dashboard write.
func preferencesListInScope(sub *models.Subscriber, list *models.SubscriberList) bool {
	if list == nil || list.UserID != sub.UserID {
		return false
	}
	if (list.WorkspaceID == nil) != (sub.WorkspaceID == nil) {
		return false
	}
	if list.WorkspaceID != nil && *list.WorkspaceID != *sub.WorkspaceID {
		return false
	}
	return true
}

// PreferencesOptOut opts the token's recipient out of one list. It writes
// through the existing suppression layer: a subscriber_list_unsubscribes row
// (which campaign audience resolution skips) plus the membership removal.
func (h *TrackingHandler) PreferencesOptOut(c *okapi.Context, req *PreferencesToggleRequest) error {
	sub, err := h.resolvePreferencesRecipient(req.Token)
	if err != nil {
		return trackingNotice(c, http.StatusNotFound, "Link expired", "This preferences link is invalid or has expired.", "error")
	}
	if h.listRepo == nil {
		return trackingNotice(c, http.StatusInternalServerError, "Something went wrong", "We couldn't update your subscription right now. Please try again.", "error")
	}
	list, err := h.listRepo.FindByID(uint(req.ListID))
	if err != nil || !preferencesListInScope(sub, list) {
		return trackingNotice(c, http.StatusNotFound, "Not found", "We couldn't find that subscription.", "error")
	}
	if err := h.listRepo.SuppressMember(list.ID, sub.ID, "preference_center"); err != nil {
		return trackingNotice(c, http.StatusInternalServerError, "Something went wrong", "We couldn't update your subscription right now. Please try again.", "error")
	}
	return redirectPreferencesDone(c, req.Token)
}

// PreferencesOptIn reverses one prior opt-out of the token's recipient. An
// opt-in requires an existing opt-out row — the preference center restores a
// withdrawn subscription, it never creates a first subscription (new
// subscriptions go through the sender's subscribe flow, double-opt-in when
// configured). Mirrors the API resubscribe semantics: static lists re-add
// the membership (pending on DOI lists, with the confirmation email),
// dynamic lists drop the opt-out so the filter rules re-resolve the
// recipient.
func (h *TrackingHandler) PreferencesOptIn(c *okapi.Context, req *PreferencesToggleRequest) error {
	sub, err := h.resolvePreferencesRecipient(req.Token)
	if err != nil {
		return trackingNotice(c, http.StatusNotFound, "Link expired", "This preferences link is invalid or has expired.", "error")
	}
	if h.listRepo == nil {
		return trackingNotice(c, http.StatusInternalServerError, "Something went wrong", "We couldn't update your subscription right now. Please try again.", "error")
	}
	list, err := h.listRepo.FindByID(uint(req.ListID))
	if err != nil || !preferencesListInScope(sub, list) {
		return trackingNotice(c, http.StatusNotFound, "Not found", "We couldn't find that subscription.", "error")
	}
	if !h.listRepo.IsSuppressed(list.ID, sub.ID) {
		// No prior opt-out: the recipient never left this list, so there is
		// nothing to restore and no consent to self-subscribe from here.
		return trackingNotice(c, http.StatusNotFound, "Not found", "We couldn't find that subscription.", "error")
	}
	if err := h.listRepo.UnsuppressMember(list.ID, sub.ID); err != nil {
		return trackingNotice(c, http.StatusInternalServerError, "Something went wrong", "We couldn't update your subscription right now. Please try again.", "error")
	}
	if list.Type == models.SubscriberListTypeStatic {
		status := models.MemberStatusConfirmed
		// RF-F075: a DOI list re-consents through the same confirmation flow
		// — the prior opt-out was an explicit withdrawal, so the re-join is
		// pending until the emailed token is redeemed again.
		if list.DoubleOptIn {
			status = models.MemberStatusPending
		}
		if err := h.listRepo.AddMember(&models.SubscriberListMember{
			ListID:       list.ID,
			SubscriberID: sub.ID,
			Status:       status,
		}); err != nil {
			return trackingNotice(c, http.StatusInternalServerError, "Something went wrong", "We couldn't update your subscription right now. Please try again.", "error")
		}
		if status == models.MemberStatusPending {
			sendDOIConfirmation(c.Request().Context(), h.doiMailer, h.doiLinks, h.doiFrom,
				repositories.ResourceScope{UserID: sub.UserID, WorkspaceID: sub.WorkspaceID}, list, sub)
		}
	}
	return redirectPreferencesDone(c, req.Token)
}

// PreferencesLanguage saves the recipient's email-language preference.
func (h *TrackingHandler) PreferencesLanguage(c *okapi.Context, req *TrackingUnsubscribeRequest) error {
	sub, err := h.resolvePreferencesRecipient(req.Token)
	if err != nil {
		return trackingNotice(c, http.StatusNotFound, "Link expired", "This preferences link is invalid or has expired.", "error")
	}
	language := strings.TrimSpace(c.Request().FormValue("language"))
	if len(language) > 10 {
		// The column is varchar(10); anything longer is a bad request, not a
		// silent truncation.
		return trackingNotice(c, http.StatusBadRequest, "Invalid language", "That language code is too long.", "error")
	}
	if h.subRepo == nil {
		return trackingNotice(c, http.StatusInternalServerError, "Something went wrong", "We couldn't save your preference right now. Please try again.", "error")
	}
	if err := h.subRepo.UpdateLanguage(sub.ID, language); err != nil {
		return trackingNotice(c, http.StatusInternalServerError, "Something went wrong", "We couldn't save your preference right now. Please try again.", "error")
	}
	return redirectPreferencesDone(c, req.Token)
}

// redirectPreferencesDone sends the browser back to the preference page with
// the confirmation band after a successful POST (POST-redirect-GET, so a
// refresh never resubmits a toggle).
func redirectPreferencesDone(c *okapi.Context, token string) error {
	c.Redirect(http.StatusSeeOther, "/t/prefs/"+token+"?done=1")
	return nil
}
