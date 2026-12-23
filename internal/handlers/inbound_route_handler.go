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
	"strings"

	"github.com/goposta/posta/internal/dto"
	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
	"gorm.io/gorm"
)

// InboundRouteHandler serves the per-domain routing-rules CRUD surface
// (RF-F040, OB-2, ADR-002 decision 1): list/create/update/delete the
// inbound_routes rows the routing engine evaluates. Workspace-scoped on top
// of the auth middleware (the same ResourceScope discipline as the
// neighboring forward-target surface); create/update/delete are
// workspace-edit gated inside the handler (requireEdit).
//
// Rules resolve only through the workspace's tenant-verified domains
// (ADR-002 non-negotiable), so every write re-proves the referenced domain
// from the row, never from a client-supplied authority, and the catch-all
// spec is pinned to the domain's own name.
type InboundRouteHandler struct {
	routes  *repositories.InboundRouteRepository
	domains *repositories.DomainRepository
}

func NewInboundRouteHandler(routes *repositories.InboundRouteRepository, domains *repositories.DomainRepository) *InboundRouteHandler {
	return &InboundRouteHandler{routes: routes, domains: domains}
}

// ─── Requests ────────────────────────────────────────────────────────────────

// InboundRouteListRequest is the list query. domain_id narrows the list to
// one domain's rules (the dashboard's per-domain grouping); omitting it lists
// the whole workspace ordered by priority.
type InboundRouteListRequest struct {
	Page     int  `query:"page" default:"0"`
	Size     int  `query:"size" default:"100"`
	DomainID uint `query:"domain_id" doc:"Optional: restrict the list to one domain's rules"`
}

// CreateInboundRouteRequest is the create payload (flat body, the workspace
// resource convention).
type CreateInboundRouteRequest struct {
	Body struct {
		DomainID uint                      `json:"domain_id" required:"true" doc:"The tenant-verified domain the rule belongs to"`
		Pattern  string                    `json:"pattern" required:"true" doc:"user@domain, user+tag@domain, or @domain for the catch-all"`
		Action   models.InboundRouteAction `json:"action" required:"true" doc:"deliver | forward | webhook | quarantine"`
		Target   string                    `json:"target" doc:"Forward: destination address. Webhook: event name (empty = the established email.inbound default). Ignored for deliver/quarantine."`
		Priority int                       `json:"priority" doc:"Lower evaluates first (default 100)"`
		Enabled  *bool                     `json:"enabled" doc:"Defaults to true"`
	} `json:"body"`
}

// UpdateInboundRouteRequest replaces one rule's configuration (PUT, the
// frontend's full-object update).
type UpdateInboundRouteRequest struct {
	ID   uint `param:"id" doc:"Routing rule ID"`
	Body struct {
		DomainID uint                      `json:"domain_id" doc:"Must stay within the workspace; defaults to the rule's current domain"`
		Pattern  string                    `json:"pattern" required:"true"`
		Action   models.InboundRouteAction `json:"action" required:"true"`
		Target   string                    `json:"target"`
		Priority int                       `json:"priority"`
		Enabled  *bool                     `json:"enabled"`
	} `json:"body"`
}

// InboundRouteActionRequest identifies one rule by ID.
type InboundRouteActionRequest struct {
	ID uint `param:"id" doc:"Routing rule ID"`
}

// ─── Endpoints ───────────────────────────────────────────────────────────────

// List returns the workspace's routing rules (priority order), optionally
// narrowed to one domain. Reads are available to every workspace member.
func (h *InboundRouteHandler) List(c *okapi.Context, req *InboundRouteListRequest) error {
	scope := getScope(c)
	page, size, offset := normalizePageParams(req.Page, req.Size)
	var (
		items []models.InboundRoute
		total int64
		err   error
	)
	if req.DomainID > 0 {
		items, total, err = h.routes.ListByDomainInScope(scope, req.DomainID, size, offset)
	} else {
		items, total, err = h.routes.ListByScope(scope, size, offset)
	}
	if err != nil {
		return c.AbortInternalServerError("failed to list inbound routes", err)
	}
	return paginated(c, items, total, page, size)
}

// Create adds a routing rule. Workspace-edit gated; the referenced domain
// must be the workspace's own and ownership-verified, the pattern/action
// validated against the engine's grammar, and a duplicate pattern refused
// (a second rule with an already-claimed pattern could never match).
func (h *InboundRouteHandler) Create(c *okapi.Context, req *CreateInboundRouteRequest) error {
	if err := requireEdit(c); err != nil {
		return c.AbortForbidden("insufficient workspace permissions", err)
	}
	scope := getScope(c)

	domain, eresp := h.ownedVerifiedDomain(c, scope, req.Body.DomainID)
	if eresp != nil {
		return eresp
	}
	route, eresp := h.buildRoute(c, scope, domain, req.Body.Pattern, req.Body.Action,
		req.Body.Target, req.Body.Priority, req.Body.Enabled, 0)
	if eresp != nil {
		return eresp
	}
	if err := h.routes.Create(route); err != nil {
		return c.AbortInternalServerError("failed to create inbound route", err)
	}
	return created(c, route)
}

// Update replaces one rule's configuration. Workspace-edit gated; a foreign
// or missing ID is a 404 (never confirming existence across scopes).
func (h *InboundRouteHandler) Update(c *okapi.Context, req *UpdateInboundRouteRequest) error {
	if err := requireEdit(c); err != nil {
		return c.AbortForbidden("insufficient workspace permissions", err)
	}
	scope := getScope(c)

	route, err := h.routes.FindByID(scope, req.ID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return c.AbortNotFound("inbound route not found")
		}
		return c.AbortInternalServerError("failed to load inbound route", err)
	}

	// The domain may be re-stated (the dashboard keeps the current one) or
	// moved; either way it must be the workspace's own verified domain.
	domainID := route.DomainID
	if req.Body.DomainID > 0 {
		domainID = req.Body.DomainID
	}
	domain, eresp := h.ownedVerifiedDomain(c, scope, domainID)
	if eresp != nil {
		return eresp
	}
	if _, eresp := h.buildRoute(c, scope, domain, req.Body.Pattern, req.Body.Action,
		req.Body.Target, req.Body.Priority, req.Body.Enabled, route.ID); eresp != nil {
		return eresp
	}

	route.DomainID = domain.ID
	route.Pattern = strings.ToLower(strings.TrimSpace(req.Body.Pattern))
	route.Action = req.Body.Action
	route.Target = normalizedTarget(req.Body.Action, req.Body.Target)
	route.Priority = req.Body.Priority
	if req.Body.Enabled != nil {
		route.Enabled = *req.Body.Enabled
	}
	if err := h.routes.Update(route); err != nil {
		return c.AbortInternalServerError("failed to update inbound route", err)
	}
	return ok(c, route)
}

// Delete removes one rule. Workspace-edit gated; a foreign or missing ID is a
// 404. After deletion its recipients fall through to the catch-all or the
// explicit default-reject.
func (h *InboundRouteHandler) Delete(c *okapi.Context, req *InboundRouteActionRequest) error {
	if err := requireEdit(c); err != nil {
		return c.AbortForbidden("insufficient workspace permissions", err)
	}
	scope := getScope(c)

	route, err := h.routes.FindByID(scope, req.ID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return c.AbortNotFound("inbound route not found")
		}
		return c.AbortInternalServerError("failed to load inbound route", err)
	}
	if err := h.routes.Delete(scope, req.ID); err != nil {
		return c.AbortInternalServerError("failed to delete inbound route", err)
	}
	return ok(c, route)
}

// ─── Validation ──────────────────────────────────────────────────────────────

// errInboundRouteRejected marks "the rejection response is already written":
// okapi's abort helpers return nil once the response is committed, so the
// two-value helpers below signal a written rejection with this sentinel and
// the endpoint returns it — okapi discards a returned error when the response
// is committed (the same contract as errCampaignAudienceRejected).
var errInboundRouteRejected = errors.New("inbound routing rule rejected (response already written)")

// The domain-not-found rejection envelope (foreign ID, missing ID and the
// defensive nil-row read share one shape, deliberately not confirming
// existence across scopes).
const (
	inboundRouteDomainNotFoundCode    = "inbound_route_domain_not_found"
	inboundRouteDomainNotFoundMessage = "routing rule domain not found in this workspace"
)

// ownedVerifiedDomain re-proves the referenced domain from the row: the
// workspace's own resource (a foreign ID reads as not found, never confirming
// existence across scopes) and ownership-verified (rules of an unverified
// domain would never evaluate — the engine resolves only through verified
// domains). Returns the domain, or (nil, errInboundRouteRejected) with the
// rejection already written.
func (h *InboundRouteHandler) ownedVerifiedDomain(c *okapi.Context, scope repositories.ResourceScope, domainID uint) (*models.Domain, error) {
	domain, err := h.domains.FindByID(domainID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			_ = c.JSON(http.StatusNotFound, dto.ErrorResponseBody{
				Success: false,
				Error: &dto.ErrorInfo{
					Code:    inboundRouteDomainNotFoundCode,
					Message: inboundRouteDomainNotFoundMessage,
				},
			})
			return nil, errInboundRouteRejected
		}
		_ = c.AbortInternalServerError("failed to load domain", err)
		return nil, errInboundRouteRejected
	}
	if domain == nil {
		// Defensive: the repository contract returns a row with a nil error;
		// a nil row here must never panic the writer — read it as missing.
		_ = c.JSON(http.StatusNotFound, dto.ErrorResponseBody{
			Success: false,
			Error: &dto.ErrorInfo{
				Code:    inboundRouteDomainNotFoundCode,
				Message: inboundRouteDomainNotFoundMessage,
			},
		})
		return nil, errInboundRouteRejected
	}
	if !repositories.OwnsWorkspaceResource(scope, domain.WorkspaceID) {
		_ = c.JSON(http.StatusNotFound, dto.ErrorResponseBody{
			Success: false,
			Error: &dto.ErrorInfo{
				Code:    inboundRouteDomainNotFoundCode,
				Message: inboundRouteDomainNotFoundMessage,
			},
		})
		return nil, errInboundRouteRejected
	}
	if !domain.OwnershipVerified {
		_ = c.JSON(http.StatusUnprocessableEntity, dto.ErrorResponseBody{
			Success: false,
			Error: &dto.ErrorInfo{
				Code:    "domain_not_verified",
				Message: "routing rules resolve only through verified domains — verify the domain's ownership first",
			},
		})
		return nil, errInboundRouteRejected
	}
	return domain, nil
}

// buildRoute validates the pattern/action/target triple against the engine's
// grammar (ADR-002 §1: exact/sub-address/catch-all patterns, four actions)
// and assembles the row. excludeID is the rule being updated (duplicate
// check) or 0 on create. Returns the row, or (nil, errInboundRouteRejected)
// with the rejection already written.
func (h *InboundRouteHandler) buildRoute(c *okapi.Context, scope repositories.ResourceScope, domain *models.Domain, pattern string, action models.InboundRouteAction, target string, priority int, enabled *bool, excludeID uint) (*models.InboundRoute, error) {
	pattern = strings.ToLower(strings.TrimSpace(pattern))
	switch {
	case pattern == "":
		return nil, h.invalidPattern(c, "pattern is required")
	case strings.HasPrefix(pattern, "@"):
		// The catch-all spec is the domain's own name — a "@other" pattern
		// would be dead configuration (the engine matches it against the
		// recipient's host, which is always this domain).
		if !strings.EqualFold(pattern, "@"+domain.Domain) {
			return nil, h.invalidPattern(c, "the catch-all pattern must be @"+domain.Domain)
		}
	case !isAddressPattern(pattern):
		return nil, h.invalidPattern(c, "use an exact address (user@example.com), a sub-address spec (user+tag@example.com), or @example.com for the catch-all")
	}

	switch action {
	case models.InboundRouteActionDeliver, models.InboundRouteActionQuarantine:
	case models.InboundRouteActionForward:
		if !isAddressPattern(strings.ToLower(strings.TrimSpace(target))) {
			_ = c.JSON(http.StatusUnprocessableEntity, dto.ErrorResponseBody{
				Success: false,
				Error: &dto.ErrorInfo{
					Code:    "invalid_forward_target",
					Message: "forward needs a valid destination email address",
				},
			})
			return nil, errInboundRouteRejected
		}
	case models.InboundRouteActionWebhook:
		// The event name is optional: the empty default selects the
		// established "email.inbound" event (ADR-002 §1).
	default:
		_ = c.JSON(http.StatusUnprocessableEntity, dto.ErrorResponseBody{
			Success: false,
			Error: &dto.ErrorInfo{
				Code:    "invalid_action",
				Message: "action must be one of deliver, forward, webhook, quarantine",
			},
		})
		return nil, errInboundRouteRejected
	}

	dupCount, err := h.routes.CountByDomainPattern(scope, domain.ID, pattern, excludeID)
	if err != nil {
		_ = c.AbortInternalServerError("failed to check pattern conflicts", err)
		return nil, errInboundRouteRejected
	}
	if dupCount > 0 {
		return nil, h.invalidPattern(c, "pattern conflicts with an existing rule")
	}

	route := &models.InboundRoute{
		UserID:      domain.UserID,
		WorkspaceID: scope.WorkspaceID,
		DomainID:    domain.ID,
		Pattern:     pattern,
		Action:      action,
		Target:      normalizedTarget(action, target),
		Priority:    priority,
		Enabled:     enabled == nil || *enabled,
	}
	return route, nil
}

// isAddressPattern reports whether spec is a routable address form: a local
// part, one '@', and a host — the exact / sub-address grammar the engine
// matches (the catch-all "@domain" form is checked by the caller).
func isAddressPattern(spec string) bool {
	at := strings.LastIndex(spec, "@")
	return at > 0 && at < len(spec)-1
}

// normalizedTarget keeps the action-specific target contract: a destination
// address for forward, the webhook event name for webhook (empty selects the
// default), nothing for deliver/quarantine.
func normalizedTarget(action models.InboundRouteAction, target string) string {
	if action != models.InboundRouteActionForward && action != models.InboundRouteActionWebhook {
		return ""
	}
	return strings.TrimSpace(target)
}

// invalidPattern is the 422 envelope for pattern rejections. The code matches
// the dashboard's error surface, which renders the message inline in the
// rule editor. It returns errInboundRouteRejected (the envelope is written
// here; the sentinel tells the caller the response is committed).
func (h *InboundRouteHandler) invalidPattern(c *okapi.Context, message string) error {
	_ = c.JSON(http.StatusUnprocessableEntity, dto.ErrorResponseBody{
		Success: false,
		Error: &dto.ErrorInfo{
			Code:    "invalid_pattern",
			Message: message,
		},
	})
	return errInboundRouteRejected
}
