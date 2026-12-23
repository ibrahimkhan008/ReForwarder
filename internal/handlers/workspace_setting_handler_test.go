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
	"testing"

	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/tracking"
)

// The RF-F029 workspace-settings battery: the tracking-domain fields on
// UpdateWorkspaceSettingsRequest are applied to the settings row through
// applyWorkspaceSettingsUpdate, exercised here directly (the handler around
// it is load → apply → save).

func reqWithTrackingDomain(v string) *UpdateWorkspaceSettingsRequest {
	req := &UpdateWorkspaceSettingsRequest{}
	req.Body.TrackingDomain = &v
	return req
}

func reqVerifyTrackingDomain() *UpdateWorkspaceSettingsRequest {
	req := &UpdateWorkspaceSettingsRequest{}
	verify := true
	req.Body.VerifyTrackingDomain = &verify
	return req
}

// TestApplySettingsTrackingDomainSet: setting a hostname stores it normalized
// and pending, with the TXT token the UI displays.
func TestApplySettingsTrackingDomainSet(t *testing.T) {
	settings := &models.WorkspaceSetting{}
	if err := applyWorkspaceSettingsUpdate(settings, reqWithTrackingDomain("Track.Brand.Example")); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if settings.TrackingDomain != "track.brand.example" {
		t.Fatalf("hostname must be normalized, got %q", settings.TrackingDomain)
	}
	if settings.TrackingDomainToken == "" || settings.TrackingDomainVerified {
		t.Fatalf("fresh hostname must be pending with a token: %+v", settings)
	}
	if tracking.TrackingDomainTXTRecord(settings.TrackingDomainToken) != "posta-tracking="+settings.TrackingDomainToken {
		t.Fatalf("token must form the published TXT record")
	}
}

// TestApplySettingsUnrelatedFieldsStillApplied: the tracking fields ride the
// existing settings endpoint and must not disturb the others.
func TestApplySettingsUnrelatedFieldsStillApplied(t *testing.T) {
	settings := &models.WorkspaceSetting{}
	req := &UpdateWorkspaceSettingsRequest{}
	timezone := "Europe/Berlin"
	retries := 7
	suppress := false
	req.Body.Timezone = &timezone
	req.Body.WebhookRetryCount = &retries
	req.Body.BounceAutoSuppress = &suppress

	if err := applyWorkspaceSettingsUpdate(settings, req); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if settings.Timezone != "Europe/Berlin" || settings.WebhookRetryCount != 7 || settings.BounceAutoSuppress {
		t.Fatalf("unrelated settings must still apply: %+v", settings)
	}
}

// TestApplySettingsVerifyAction: the verify action flips the row only when
// DNS carries the expected record; a failed check keeps it pending.
func TestApplySettingsVerifyAction(t *testing.T) {
	prev := tracking.TestLookupTXT
	t.Cleanup(func() { tracking.TestLookupTXT = prev })

	settings := &models.WorkspaceSetting{}
	if err := applyWorkspaceSettingsUpdate(settings, reqWithTrackingDomain("track.brand.example")); err != nil {
		t.Fatalf("set: %v", err)
	}

	// Pending: TXT not published yet.
	tracking.TestLookupTXT = func(string) ([]string, error) { return nil, errors.New("NXDOMAIN") }
	if err := applyWorkspaceSettingsUpdate(settings, reqVerifyTrackingDomain()); err != nil {
		t.Fatalf("verify (pending): %v", err)
	}
	if settings.TrackingDomainVerified {
		t.Fatalf("failed TXT check must keep the domain pending: %+v", settings)
	}

	// Verified: the record shows up.
	tracking.TestLookupTXT = func(string) ([]string, error) {
		return []string{tracking.TrackingDomainTXTRecord(settings.TrackingDomainToken)}, nil
	}
	if err := applyWorkspaceSettingsUpdate(settings, reqVerifyTrackingDomain()); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !settings.TrackingDomainVerified || settings.TrackingDomainVerifiedAt == nil {
		t.Fatalf("matching TXT must verify the domain: %+v", settings)
	}

	// Verify without a configured domain is a bad request.
	if err := applyWorkspaceSettingsUpdate(&models.WorkspaceSetting{}, reqVerifyTrackingDomain()); err == nil {
		t.Fatalf("verify without a domain must be rejected")
	}
}

// TestApplySettingsInvalidTrackingDomain: a malformed hostname is rejected and
// leaves the row untouched.
func TestApplySettingsInvalidTrackingDomain(t *testing.T) {
	settings := &models.WorkspaceSetting{TrackingDomain: "existing.example", TrackingDomainToken: "t"}
	if err := applyWorkspaceSettingsUpdate(settings, reqWithTrackingDomain("bad host:name")); err == nil {
		t.Fatalf("invalid hostname must be rejected")
	}
	if settings.TrackingDomain != "existing.example" || settings.TrackingDomainToken != "t" {
		t.Fatalf("rejected input must not mutate the row: %+v", settings)
	}
}
