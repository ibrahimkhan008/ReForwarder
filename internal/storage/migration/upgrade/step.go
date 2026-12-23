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

import "gorm.io/gorm"

type Step struct {
	ID    string
	Apply func(tx *gorm.DB) error
}

// registry is the in-tree list of upgrade steps, in the order they should be
// applied. Append-only: new steps go at the end, old steps never move.
//
// To register a step, add an entry here and define its Apply func in a sibling
// file (e.g. steps_2026_05_30_default_plan.go).
var registry = []Step{
	{

		ID:    "2026-05-31-personal-workspaces",
		Apply: applyPersonalWorkspaces,
	},
	{
		ID:    "2026-06-04-dedupe-contacts",
		Apply: applyDedupeContacts,
	},
	{
		ID:    "2026-06-11-api-key-scopes",
		Apply: applyAPIKeyScopes,
	},
	{
		ID:    "2026-08-28-system-workspace",
		Apply: applySystemWorkspace,
	},
	{
		ID:    "2026-08-28-personal-to-normal",
		Apply: applyPersonalToNormal,
	},
	{
		ID:    "2026-08-28-default-workspace",
		Apply: applyDefaultWorkspace,
	},
	{
		ID:    "2026-10-13-decode-email-senders",
		Apply: applyDecodeEmailSenders,
	},
	{
		ID:    "2026-11-07-mailstore-fts",
		Apply: applyMailstoreSearchIndex,
	},
	{
		ID:    "2026-12-01-smtp-credential-limited-domains",
		Apply: applySMTPCredentialLimitedDomains,
	},
	{
		ID:    "2026-12-23-emails-updated-at",
		Apply: applyEmailsUpdatedAt,
	},
	{
		ID:    "2026-12-23-emails-idempotency",
		Apply: applyEmailsIdempotencyKey,
	},
}

func Registry() []Step {
	out := make([]Step, len(registry))
	copy(out, registry)
	return out
}
