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
	"fmt"
	"strings"

	"github.com/goposta/posta/internal/config"
	"github.com/goposta/posta/internal/services/audit"
	"github.com/goposta/posta/internal/services/smtprelay"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
)

type SMTPCredentialHandler struct {
	service    *smtprelay.CredentialService
	repo       *repositories.SMTPCredentialRepository
	domainRepo *repositories.DomainRepository
	cfg        *config.Config
	audit      *audit.Logger
}

func NewSMTPCredentialHandler(service *smtprelay.CredentialService, repo *repositories.SMTPCredentialRepository, cfg *config.Config, audit *audit.Logger) *SMTPCredentialHandler {
	return &SMTPCredentialHandler{
		service: service,
		repo:    repo,
		cfg:     cfg,
		audit:   audit,
	}
}

// SetDomainRepo attaches the domain repository used to validate the single-
// domain scope at create time (setter injection: the SMTP-relay handler block
// in routes.go sits in a different scope than the domain repo, so the route
// layer calls h.smtpCredential.SetDomainRepo(domainRepo) after construction).
// A nil repository disables single-scope credentials (400 at create).
func (h *SMTPCredentialHandler) SetDomainRepo(repo *repositories.DomainRepository) {
	h.domainRepo = repo
}

type CreateSMTPCredentialRequest struct {
	Body struct {
		Name           string   `json:"name" required:"true"`
		AllowedIPs     []string `json:"allowed_ips"`
		Username       string   `json:"username"`
		DomainScope    string   `json:"domain_scope"`
		Domain         string   `json:"domain"`
		ConnectionType string   `json:"connection_type"`
		// AllowedDomains is the limited-scope sender-domain allowlist: the
		// explicit list of domains the credential may send as, with NO
		// workspace ownership verification (the creator allowlisted them — a
		// dedicated sending domain that is not verified in the workspace must
		// still work through the credential). Consulted only when
		// domain_scope is "limited"; at least one domain is required there.
		AllowedDomains []string `json:"allowed_domains"`
		// Hostname is the optional display-hostname override: when set, the
		// generated SMTP connection configuration shows it as the host (both
		// connection types); empty keeps the server-derived host. Never
		// mandatory, not unique per credential.
		Hostname string `json:"hostname"`
	} `json:"body"`
}

type GetSMTPCredentialRequest struct {
	ID int `param:"id" doc:"SMTP credential ID"`
}

type UpdateSMTPCredentialRequest struct {
	ID   int `param:"id" doc:"SMTP credential ID"`
	Body struct {
		Name     string `json:"name" required:"true"`
		Username string `json:"username" required:"true"`
		// Hostname is optional and pointer-typed so three cases are
		// distinguishable: key absent → override unchanged; present with ""
		// → reset to the server-derived host; present with a value → the
		// new validated override.
		Hostname *string `json:"hostname"`
	} `json:"body"`
}

type RevokeSMTPCredentialRequest struct {
	ID int `param:"id"`
}

type DeleteSMTPCredentialRequest struct {
	ID int `param:"id"`
}

func (h *SMTPCredentialHandler) Create(c *okapi.Context, req *CreateSMTPCredentialRequest) error {
	if err := requireEdit(c); err != nil {
		return c.AbortForbidden("Insufficient workspace permissions", err)
	}
	scope := getScope(c)
	if scope.WorkspaceID == nil {
		return c.AbortBadRequest("a workspace is required to create SMTP credentials")
	}

	// Connection type: display metadata picking which SMTP hostname the
	// dashboard shows. Fixed at creation; the same credential authenticates on
	// either hostname. Normalized here exactly like domain_scope above; the
	// service re-validates (ErrInvalidConnectionType → 400). A public type is
	// refused when the server has no public endpoint configured — never
	// advertise an unconfigured hostname. The displayed host itself is
	// resolved after creation via smtprelay.DisplayHost: the per-credential
	// override, when set, wins over the connection type.
	connectionType := strings.ToLower(strings.TrimSpace(req.Body.ConnectionType))
	switch connectionType {
	case "":
		connectionType = smtprelay.ConnectionTypeInternal
	case smtprelay.ConnectionTypeInternal, smtprelay.ConnectionTypePublic:
		// pass through
	default:
		return c.AbortBadRequest(`connection_type must be "", "internal" or "public"`)
	}
	if connectionType == smtprelay.ConnectionTypePublic && strings.TrimSpace(h.cfg.SMTPRelayPublicHostname) == "" {
		return c.AbortBadRequest("Public SMTP endpoint is not configured on this server")
	}

	// Optional display-hostname override: normalized (trim + lowercase) and
	// shape-validated up front (ErrInvalidHostname → 400); the service
	// re-validates. Empty keeps the connection-type-derived host.
	hostname, err := smtprelay.NormalizeHostname(req.Body.Hostname)
	if err != nil {
		return c.AbortBadRequest("invalid hostname: must be 1-253 characters of [a-z0-9._-] starting and ending with a letter or digit, with no empty labels", err)
	}

	domainScope := req.Body.DomainScope
	domain := ""
	var allowedDomains []string
	switch domainScope {
	case "":
		domainScope = smtprelay.DomainScopeMultiple
	case smtprelay.DomainScopeMultiple:
		// The domain and the allowlist carry no meaning for a multiple-scope
		// credential (the allowlist stays nil).
		domain = ""
	case smtprelay.DomainScopeSingle:
		domain = strings.ToLower(strings.TrimSpace(req.Body.Domain))
		if domain == "" {
			return c.AbortBadRequest("a domain is required when domain_scope is single")
		}
		if h.domainRepo == nil {
			return c.AbortInternalServerError("domain scope validation is unavailable")
		}
		if !h.domainRepo.IsOwnershipVerifiedInWorkspace(*scope.WorkspaceID, domain) {
			return c.AbortBadRequest(fmt.Sprintf("domain %s is not an ownership-verified domain of this workspace", domain))
		}
	case smtprelay.DomainScopeLimited:
		// Limited allowlist: the creator explicitly allowlists the domains the
		// credential may send as. NO workspace ownership verification applies
		// here — that is the feature (a dedicated sending domain that is not
		// verified in the workspace must still work through the credential),
		// an explicit operator decision for the public SMTP offering. The
		// domain repository is deliberately not consulted. At least one
		// non-empty entry is required up front; per-entry shape validation and
		// deduplication stay with the service (ErrInvalidDomains → 400).
		allowedDomains = make([]string, 0, len(req.Body.AllowedDomains))
		for _, d := range req.Body.AllowedDomains {
			if t := strings.ToLower(strings.TrimSpace(d)); t != "" {
				allowedDomains = append(allowedDomains, t)
			}
		}
		if len(allowedDomains) == 0 {
			return c.AbortBadRequest("at least one domain is required for limited scope")
		}
	default:
		return c.AbortBadRequest(`domain_scope must be "", "multiple", "limited" or "single"`)
	}

	username, password, cred, err := h.service.GenerateCredentialWithOpts(
		scope.UserID, *scope.WorkspaceID, req.Body.Name, req.Body.AllowedIPs,
		req.Body.Username, domainScope, domain, connectionType, hostname, allowedDomains)
	if err != nil {
		switch {
		case errors.Is(err, smtprelay.ErrUsernameTaken):
			return c.AbortConflict("an SMTP credential with this username already exists", err)
		case errors.Is(err, smtprelay.ErrInvalidUsername):
			return c.AbortBadRequest("invalid username: must be 3-64 characters of [a-z0-9._-] starting with a letter or digit", err)
		case errors.Is(err, smtprelay.ErrInvalidName):
			return c.AbortBadRequest(err.Error(), err)
		case errors.Is(err, smtprelay.ErrInvalidDomainScope), errors.Is(err, smtprelay.ErrDomainRequired), errors.Is(err, smtprelay.ErrDomainsRequired), errors.Is(err, smtprelay.ErrInvalidDomains), errors.Is(err, smtprelay.ErrInvalidConnectionType), errors.Is(err, smtprelay.ErrInvalidHostname):
			return c.AbortBadRequest(err.Error(), err)
		default:
			return c.AbortInternalServerError("failed to create SMTP credential", err)
		}
	}

	auditMessage := "SMTP relay credential created: " + cred.Name
	if connectionType == smtprelay.ConnectionTypePublic {
		auditMessage += " (public)"
	}
	h.audit.LogCtx(c, "smtprelay.created", auditMessage, nil)

	return created(c, okapi.M{
		"id":         cred.ID,
		"name":       cred.Name,
		"username":   username,
		"password":   password,
		"host":       smtprelay.DisplayHost(cred, h.cfg.SMTPRelayHostname, h.cfg.SMTPRelayPublicHostname),
		"port":       h.cfg.SMTPRelayPort,
		"encryption": h.cfg.SMTPRelayTLSMode,
		"created_at": cred.CreatedAt,
		"message":    "Save this password securely. It will not be shown again.",
	})
}

func (h *SMTPCredentialHandler) List(c *okapi.Context, req *ListRequest) error {
	page, size, offset := normalizePageParams(req.Page, req.Size)

	scope := getScope(c)
	if scope.WorkspaceID == nil {
		return c.AbortBadRequest("a workspace is required to list SMTP credentials")
	}

	creds, total, err := h.repo.FindByWorkspaceID(*scope.WorkspaceID, size, offset)
	if err != nil {
		return c.AbortInternalServerError("failed to list SMTP credentials")
	}

	return paginated(c, creds, total, page, size)
}

func (h *SMTPCredentialHandler) Get(c *okapi.Context, req *GetSMTPCredentialRequest) error {
	cred, err := h.repo.FindByID(uint(req.ID))
	if err != nil || !ownsResource(c, cred.UserID, &cred.WorkspaceID) {
		return c.AbortNotFound("SMTP credential not found")
	}
	return ok(c, cred)
}

// Update renames a credential and/or changes its username and/or changes its
// display-hostname override (RF-F033). The hostname is pointer-typed: absent
// → unchanged, "" → reset to the server-derived host, a value → the new
// validated override. Editing a revoked credential is refused with a 400; a
// taken username is a 409.
func (h *SMTPCredentialHandler) Update(c *okapi.Context, req *UpdateSMTPCredentialRequest) error {
	if err := requireEdit(c); err != nil {
		return c.AbortForbidden("Insufficient workspace permissions", err)
	}
	cred, err := h.repo.FindByID(uint(req.ID))
	if err != nil || !ownsResource(c, cred.UserID, &cred.WorkspaceID) {
		return c.AbortNotFound("SMTP credential not found")
	}

	if err := h.service.UpdateIdentity(cred, req.Body.Name, req.Body.Username, req.Body.Hostname); err != nil {
		switch {
		case errors.Is(err, smtprelay.ErrUsernameTaken):
			return c.AbortConflict("an SMTP credential with this username already exists", err)
		case errors.Is(err, smtprelay.ErrCredentialRevoked):
			return c.AbortBadRequest("revoked SMTP credentials cannot be edited", err)
		case errors.Is(err, smtprelay.ErrInvalidName), errors.Is(err, smtprelay.ErrInvalidUsername), errors.Is(err, smtprelay.ErrInvalidHostname):
			return c.AbortBadRequest(err.Error(), err)
		default:
			return c.AbortInternalServerError("failed to update SMTP credential", err)
		}
	}

	h.audit.LogCtx(c, "smtprelay.updated", "SMTP relay credential updated: "+cred.Name, nil)

	return ok(c, cred)
}

func (h *SMTPCredentialHandler) Revoke(c *okapi.Context, req *RevokeSMTPCredentialRequest) error {
	if err := requireEdit(c); err != nil {
		return c.AbortForbidden("Insufficient workspace permissions", err)
	}
	cred, err := h.repo.FindByID(uint(req.ID))
	if err != nil || !ownsResource(c, cred.UserID, &cred.WorkspaceID) {
		return c.AbortNotFound("SMTP credential not found")
	}

	if err := h.repo.Revoke(cred.ID); err != nil {
		return c.AbortInternalServerError("failed to revoke SMTP credential")
	}

	h.audit.LogCtx(c, "smtprelay.revoked", "SMTP relay credential revoked: "+cred.Name, nil)

	return ok(c, okapi.M{"message": "SMTP credential revoked"})
}

func (h *SMTPCredentialHandler) Delete(c *okapi.Context, req *DeleteSMTPCredentialRequest) error {
	if err := requireEdit(c); err != nil {
		return c.AbortForbidden("Insufficient workspace permissions", err)
	}
	cred, err := h.repo.FindByID(uint(req.ID))
	if err != nil || !ownsResource(c, cred.UserID, &cred.WorkspaceID) {
		return c.AbortNotFound("SMTP credential not found")
	}

	if err := h.repo.Delete(cred.ID); err != nil {
		return c.AbortInternalServerError("failed to delete SMTP credential")
	}

	h.audit.LogCtx(c, "smtprelay.deleted", "SMTP relay credential deleted: "+cred.Name, nil)

	return ok(c, okapi.M{"message": "SMTP credential deleted"})
}
