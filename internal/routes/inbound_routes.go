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

import (
	"net/http"

	"github.com/goposta/posta/internal/dto"
	"github.com/goposta/posta/internal/handlers"
	"github.com/goposta/posta/internal/models"
	"github.com/jkaninda/okapi"
)

// Protected by opaque secret/token — no JWT.
func (r *Router) inboundWebhookRoutes() []okapi.RouteDefinition {
	inboundGroup := r.app.Group("/api/v1/inbound").WithTagInfo(okapi.GroupTag{
		Name:        tagInbound,
		Description: "Inbound email ingestion and retrieval: receive messages from upstream providers, browse history, and stream live events.",
	})
	return []okapi.RouteDefinition{
		{
			Method:   http.MethodPost,
			Path:     "/webhook",
			Handler:  okapi.H(r.h.inbound.Receive),
			Group:    inboundGroup,
			Summary:  "Receive inbound email via webhook",
			Request:  &handlers.InboundWebhookRequest{},
			Response: &handlers.InboundWebhookResponse{},
		},
		{
			Method:  http.MethodGet,
			Path:    "/attachments/{uuid}/{idx:int}",
			Handler: okapi.H(r.h.inbound.ServeAttachment),
			Group:   inboundGroup,
			Summary: "Download an inbound email attachment (signed token)",
			Options: []okapi.RouteOption{okapi.DocHide()},
		},
	}
}

func (r *Router) inboundWorkspaceRoutes() []okapi.RouteDefinition {
	// The SSE stream shares this group: EventSource cannot set an Authorization
	// header, but it does send the session cookie, which r.mw.auth reads. Machine
	// clients may stream with an API key via `?token=psk_…`.
	userGroup := r.v1.Group("/workspaces/current", r.mw.auth, r.mw.workspaceQuery).WithTagInfo(okapi.GroupTag{
		Name:        tagInbound,
		Description: "Inbound email ingestion and retrieval: receive messages from upstream providers, browse history, and stream live events. Public ingest endpoints use opaque secrets; user endpoints use a dashboard session or an API key.",
	})
	userGroup.WithBearerAuth()

	return []okapi.RouteDefinition{
		{
			Method:   http.MethodGet,
			Path:     "/inbound-emails",
			Handler:  okapi.H(r.h.inbound.List),
			Group:    userGroup,
			Summary:  "List inbound emails",
			Request:  &handlers.InboundListRequest{},
			Response: &dto.PageableResponse[models.InboundEmail]{},
		},
		{
			Method:   http.MethodGet,
			Path:     "/inbound-emails/{id}",
			Handler:  okapi.H(r.h.inbound.Get),
			Group:    userGroup,
			Summary:  "Get an inbound email by UUID",
			Request:  &handlers.GetEmailRequest{},
			Response: &dto.Response[models.InboundEmail]{},
			Options:  []okapi.RouteOption{okapi.DocPathParam("id", "string", "Inbound email UUID")},
		},
		{
			Method:  http.MethodDelete,
			Path:    "/inbound-emails/{id}",
			Handler: okapi.H(r.h.inbound.Delete),
			Group:   userGroup,
			Summary: "Delete an inbound email",
			Request: &handlers.GetEmailRequest{},
			Options: []okapi.RouteOption{okapi.DocPathParam("id", "string", "Inbound email UUID")},
		},
		{
			Method:  http.MethodPost,
			Path:    "/inbound-emails/{id}/retry",
			Handler: okapi.H(r.h.inbound.Retry),
			Group:   userGroup,
			Summary: "Retry webhook dispatch for a failed inbound email",
			Request: &handlers.GetEmailRequest{},
			Options: []okapi.RouteOption{okapi.DocPathParam("id", "string", "Inbound email UUID")},
		},
		{
			Method:  http.MethodGet,
			Path:    "/inbound-emails/{id}/raw",
			Handler: okapi.H(r.h.inbound.GetRaw),
			Group:   userGroup,
			Summary: "Download the raw RFC 5322 message (.eml)",
			Request: &handlers.GetEmailRequest{},
			Options: []okapi.RouteOption{okapi.DocPathParam("id", "string", "Inbound email UUID")},
		},
		{
			Method:  http.MethodGet,
			Path:    "/inbound-emails/{id}/attachments/{idx:int}",
			Handler: okapi.H(r.h.inbound.DownloadAttachmentAuthed),
			Group:   userGroup,
			Summary: "Download an inbound email attachment (authenticated)",
			Request: &handlers.InboundAttachmentOwnedRequest{},
		},
		{
			Method:  http.MethodGet,
			Path:    "/inbound-stream",
			Handler: r.h.inbound.Stream,
			Group:   userGroup,
			Summary: "Server-sent events stream of inbound-email events",
			Options: []okapi.RouteOption{okapi.DocHide()},
		},
	}
}

// inboundRouteRulesRoutes returns the per-domain routing-rules CRUD surface
// (RF-F040, OB-2, ADR-002 decision 1): the workspace-scoped management of the
// inbound_routes rows the routing engine evaluates. Create/update/delete are
// workspace-edit gated inside the handler (requireEdit) on top of the auth
// middleware; reads are available to every workspace member.
func (r *Router) inboundRouteRulesRoutes() []okapi.RouteDefinition {
	rulesGroup := r.v1.Group("/workspaces/current", r.mw.auth, r.mw.workspaceQuery).WithTagInfo(okapi.GroupTag{
		Name:        tagInbound,
		Description: "Per-domain inbound routing rules (alias/catch-all/forward targets): manage the recipient patterns and actions the routing engine executes. Create/update/delete require workspace edit rights.",
	})
	rulesGroup.WithBearerAuth()

	return []okapi.RouteDefinition{
		{
			Method:   http.MethodGet,
			Path:     "/inbound-routes",
			Handler:  okapi.H(r.h.inboundRoutes.List),
			Group:    rulesGroup,
			Summary:  "List inbound routing rules",
			Request:  &handlers.InboundRouteListRequest{},
			Response: &dto.PageableResponse[models.InboundRoute]{},
		},
		{
			Method:   http.MethodPost,
			Path:     "/inbound-routes",
			Handler:  okapi.H(r.h.inboundRoutes.Create),
			Group:    rulesGroup,
			Summary:  "Create an inbound routing rule",
			Request:  &handlers.CreateInboundRouteRequest{},
			Response: &dto.Response[models.InboundRoute]{},
			Options: []okapi.RouteOption{
				okapi.DocResponse(403, &dto.ErrorResponseBody{}),
				okapi.DocResponse(422, &dto.ErrorResponseBody{}),
			},
		},
		{
			Method:   http.MethodPut,
			Path:     "/inbound-routes/{id:int}",
			Handler:  okapi.H(r.h.inboundRoutes.Update),
			Group:    rulesGroup,
			Summary:  "Update an inbound routing rule",
			Request:  &handlers.UpdateInboundRouteRequest{},
			Response: &dto.Response[models.InboundRoute]{},
			Options: []okapi.RouteOption{
				okapi.DocPathParam("id", "integer", "Routing rule ID"),
				okapi.DocResponse(403, &dto.ErrorResponseBody{}),
				okapi.DocResponse(404, &dto.ErrorResponseBody{}),
				okapi.DocResponse(422, &dto.ErrorResponseBody{}),
			},
		},
		{
			Method:   http.MethodDelete,
			Path:     "/inbound-routes/{id:int}",
			Handler:  okapi.H(r.h.inboundRoutes.Delete),
			Group:    rulesGroup,
			Summary:  "Delete an inbound routing rule",
			Request:  &handlers.InboundRouteActionRequest{},
			Response: &dto.Response[models.InboundRoute]{},
			Options: []okapi.RouteOption{
				okapi.DocPathParam("id", "integer", "Routing rule ID"),
				okapi.DocResponse(403, &dto.ErrorResponseBody{}),
				okapi.DocResponse(404, &dto.ErrorResponseBody{}),
			},
		},
	}
}
