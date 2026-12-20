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

package routes

// Route paths registered by more than one definition, typically the GET, PUT,
// and DELETE of a single resource. They are named rather than repeated so a
// change to one method's path cannot leave the others behind, which would turn
// into a 404 on exactly one verb.
//
// They live together because goconst counts occurrences per package, not per
// file, and several are shared across route files.
const (
	tagWebhooks       = "Webhooks"
	pathBounces       = "/bounces"
	pathNotifications = "/notifications"
	pathAnnouncements = "/announcements"
	pathDomains       = "/domains"
	pathSettings      = "/settings"
	pathSuppressions  = "/suppressions"
	pathWebhooks      = "/webhooks"
	pathWorkspaces    = "/workspaces"
	pathMailboxes     = "/mailboxes"
	pathIPPools       = "/ip-pools"

	// Provider event ingestion (R-04): the bounce webhook's sibling.
	pathWebhookBounce   = "/webhooks/bounce"
	pathProviderWebhook = "/webhooks/provider"

	pathAnnouncementByID = "/announcements/{id:int}"
	pathAutomationByID   = "/automations/{id:int}"
	pathCampaignByID     = "/campaigns/{id:int}"
	pathDomainByID       = "/domains/{id:int}"
	pathDomainHealth     = "/domains/{id:int}/health"
	pathDomainDiagnose   = "/domains/{id:int}/health/diagnose"
	// OB-6 DNS automation (ADR-007 decision 1): connect/revoke the domain's
	// DNS provider, publish the planned record set, and read the drift
	// verdict. Registered only when POSTA_DNS_AUTOMATION_ENABLED is set.
	pathDomainDNSProvider     = "/domains/{id:int}/dns-provider"
	pathDomainDNSPublish      = "/domains/{id:int}/dns-records/publish"
	pathDomainDNSDrift        = "/domains/{id:int}/dns-drift"
	pathFormByID              = "/forms/{id:int}"
	pathPlanByID              = "/plans/{id:int}"
	pathSegmentByID           = "/segments/{id:int}"
	pathSegmentContacts       = "/segments/{id:int}/contacts"
	pathServerByID            = "/servers/{id:int}"
	pathSMTPCredentialByID    = "/smtp-credentials/{id:int}"
	pathSMTPServerByID        = "/smtp-servers/{id:int}"
	pathSubscriberByID        = "/subscribers/{id:int}"
	pathSubscriberListByID    = "/subscriber-lists/{id:int}"
	pathSubscriberListMembers = "/subscriber-lists/{id:int}/members"
	// pathSubscriberListMemberResend is the RF-F075 double-opt-in resend.
	pathSubscriberListMemberResend = "/subscriber-lists/{id:int}/members/{subscriberId:int}/resend-confirmation"
	pathUnsubscribeListByID        = "/unsubscribe-lists/{id:int}"
	pathWorkspaceByID              = "/workspaces/{id:int}"
	pathIDParam                    = "/{id:int}"
)
