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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goposta/posta/internal/config"
	"github.com/goposta/posta/internal/middlewares"
	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/audit"
	"github.com/goposta/posta/internal/services/eventbus"
	"github.com/goposta/posta/internal/services/smtprelay"
	"github.com/goposta/posta/internal/storage"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
	"gorm.io/gorm"
)

// smtpCredentialScope plays the auth+workspace middleware: the SMTP-credential
// create flow reads only user_id / workspace_id / workspace_role from the
// request context (helper.go getScope / requireEdit), which the production
// middlewares set as plain ints and strings.
var smtpCredentialScope okapi.Middleware = func(c *okapi.Context) error {
	c.Set(middlewares.CtxUserID, 7)
	c.Set(middlewares.CtxWorkspaceID, 3)
	c.Set(middlewares.CtxWorkspaceRole, string(models.WorkspaceRoleAdmin))
	return c.Next()
}

// newSMTPCredentialTestServer wires the credential-create and credential-
// update routes over a temp SQLite database with the given relay public
// hostname (the internal relay hostname is fixed to the deployment default).
func newSMTPCredentialTestServer(t *testing.T, publicHostname string) (*okapi.TestServer, *gorm.DB) {
	t.Helper()
	db, err := storage.ConnectSQLite(filepath.Join(t.TempDir(), "smtp_creds.db"))
	if err != nil {
		t.Fatalf("connect sqlite: %v", err)
	}
	if err := db.AutoMigrate(&models.SMTPCredential{}, &models.Event{}); err != nil {
		t.Fatalf("migrate smtp_credentials/events: %v", err)
	}
	repo := repositories.NewSMTPCredentialRepository(db)
	h := NewSMTPCredentialHandler(
		smtprelay.NewCredentialService(repo),
		repo,
		&config.Config{
			SMTPRelayHostname:       "relay.internal.example",
			SMTPRelayPublicHostname: publicHostname,
			SMTPRelayPort:           2526,
			SMTPRelayTLSMode:        "none",
		},
		audit.NewLogger(eventbus.New(repositories.NewEventRepository(db))),
	)
	o := okapi.NewTestServer(t)
	g := o.Group("/workspaces/current", smtpCredentialScope)
	g.Post("/smtp/credentials", okapi.H(h.Create))
	g.Put("/smtp/credentials/{id:int}", okapi.H(h.Update))
	return o, db
}

func smtpCreateRequest(t *testing.T, o *okapi.TestServer, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/workspaces/current/smtp/credentials", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, req)
	return rec
}

type smtpCreateResponse struct {
	Success bool `json:"success"`
	Data    struct {
		ID         uint   `json:"id"`
		Username   string `json:"username"`
		Password   string `json:"password"`
		Host       string `json:"host"`
		Port       int    `json:"port"`
		Encryption string `json:"encryption"`
	} `json:"data"`
}

func smtpDecodeCreate(t *testing.T, rec *httptest.ResponseRecorder) smtpCreateResponse {
	t.Helper()
	var res smtpCreateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode create response %s: %v", rec.Body.String(), err)
	}
	return res
}

func smtpUpdateRequest(t *testing.T, o *okapi.TestServer, id uint, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/workspaces/current/smtp/credentials/%d", id), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, req)
	return rec
}

type smtpUpdateResponse struct {
	Success bool `json:"success"`
	Data    struct {
		ID       uint   `json:"id"`
		Name     string `json:"name"`
		Username string `json:"username"`
		Hostname string `json:"hostname"`
	} `json:"data"`
}

func smtpDecodeUpdate(t *testing.T, rec *httptest.ResponseRecorder) smtpUpdateResponse {
	t.Helper()
	var res smtpUpdateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode update response %s: %v", rec.Body.String(), err)
	}
	return res
}

func smtpStoredCredential(t *testing.T, db *gorm.DB, id uint) models.SMTPCredential {
	t.Helper()
	var stored models.SMTPCredential
	if err := db.Where("id = ?", id).First(&stored).Error; err != nil {
		t.Fatalf("load credential %d: %v", id, err)
	}
	return stored
}

// The create flow picks the displayed host from the credential's connection
// type: empty/internal shows the internal relay hostname, public shows the
// public endpoint (and is refused when none is configured). The type persists
// on the row; the port and encryption are connection-type independent.
func TestSMTPCredentialCreateConnectionTypeHost(t *testing.T) {
	const internalHost = "relay.internal.example"
	const publicHost = "smtp.public.example"

	t.Run("empty connection type defaults to the internal host", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, "")
		rec := smtpCreateRequest(t, o, `{"name": "ci"}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
		}
		res := smtpDecodeCreate(t, rec)
		if res.Data.Host != internalHost {
			t.Fatalf("host = %q, want the internal hostname %q", res.Data.Host, internalHost)
		}
		if res.Data.Port != 2526 || res.Data.Encryption != "none" {
			t.Fatalf("port/encryption = (%d, %q), want (2526, \"none\")", res.Data.Port, res.Data.Encryption)
		}
		if res.Data.Username == "" || res.Data.Password == "" {
			t.Fatal("create response missing username or password")
		}
		var n int64
		if err := db.Model(&models.SMTPCredential{}).Count(&n).Error; err != nil {
			t.Fatalf("count credentials: %v", err)
		}
		if n != 1 {
			t.Fatalf("credential rows = %d, want 1", n)
		}
		var stored models.SMTPCredential
		if err := db.First(&stored).Error; err != nil {
			t.Fatalf("load credential: %v", err)
		}
		if stored.ConnectionType != smtprelay.ConnectionTypeInternal {
			t.Fatalf("persisted connection_type = %q, want %q", stored.ConnectionType, smtprelay.ConnectionTypeInternal)
		}
	})

	t.Run("public connection type advertises the public hostname", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, publicHost)
		// Any casing is accepted: the type is normalized before use.
		rec := smtpCreateRequest(t, o, `{"name": "edge", "connection_type": "PuBlIc"}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
		}
		res := smtpDecodeCreate(t, rec)
		if res.Data.Host != publicHost {
			t.Fatalf("host = %q, want the public hostname %q", res.Data.Host, publicHost)
		}
		var stored models.SMTPCredential
		if err := db.First(&stored).Error; err != nil {
			t.Fatalf("load credential: %v", err)
		}
		if stored.ConnectionType != smtprelay.ConnectionTypePublic {
			t.Fatalf("persisted connection_type = %q, want %q", stored.ConnectionType, smtprelay.ConnectionTypePublic)
		}
	})

	t.Run("public without a configured endpoint is refused", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, "")
		rec := smtpCreateRequest(t, o, `{"name": "edge", "connection_type": "public"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("create = %d: %s, want 400", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "Public SMTP endpoint is not configured on this server") {
			t.Fatalf("error body does not name the missing public endpoint: %s", rec.Body.String())
		}
		var n int64
		if err := db.Model(&models.SMTPCredential{}).Count(&n).Error; err != nil {
			t.Fatalf("count credentials: %v", err)
		}
		if n != 0 {
			t.Fatalf("refused create still wrote %d credential row(s)", n)
		}
	})

	t.Run("invalid connection type is refused", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, publicHost)
		rec := smtpCreateRequest(t, o, `{"name": "edge", "connection_type": "both"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("create = %d: %s, want 400", rec.Code, rec.Body.String())
		}
		var n int64
		if err := db.Model(&models.SMTPCredential{}).Count(&n).Error; err != nil {
			t.Fatalf("count credentials: %v", err)
		}
		if n != 0 {
			t.Fatalf("refused create still wrote %d credential row(s)", n)
		}
	})
}

// The optional per-credential hostname override: when set at create (either
// connection type) the response's host shows it; when left empty the host is
// the server-derived one for the connection type. Invalid hostnames are
// refused with a 400 and no row. On PUT the hostname is pointer-typed: key
// absent → unchanged, a value → replaced (normalized), "" → reset to the
// server-derived host; revoked credentials still refuse edits.
func TestSMTPCredentialHostnameOverride(t *testing.T) {
	const publicHost = "smtp.public.example"

	t.Run("create with a custom hostname shows it as the host (internal type)", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, publicHost)
		rec := smtpCreateRequest(t, o, `{"name": "ci", "hostname": "  SMTP.Custom.Example  "}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
		}
		res := smtpDecodeCreate(t, rec)
		if res.Data.Host != "smtp.custom.example" {
			t.Fatalf("host = %q, want the normalized override %q", res.Data.Host, "smtp.custom.example")
		}
		stored := smtpStoredCredential(t, db, res.Data.ID)
		if stored.Hostname != "smtp.custom.example" {
			t.Fatalf("persisted hostname = %q, want %q", stored.Hostname, "smtp.custom.example")
		}
		if stored.ConnectionType != smtprelay.ConnectionTypeInternal {
			t.Fatalf("persisted connection_type = %q, want %q", stored.ConnectionType, smtprelay.ConnectionTypeInternal)
		}
	})

	t.Run("create with a custom hostname shows it as the host (public type, override wins)", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, publicHost)
		rec := smtpCreateRequest(t, o, `{"name": "edge", "connection_type": "public", "hostname": "Brand.Mail"}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
		}
		res := smtpDecodeCreate(t, rec)
		if res.Data.Host != "brand.mail" {
			t.Fatalf("host = %q, want the normalized override %q", res.Data.Host, "brand.mail")
		}
		stored := smtpStoredCredential(t, db, res.Data.ID)
		if stored.Hostname != "brand.mail" || stored.ConnectionType != smtprelay.ConnectionTypePublic {
			t.Fatalf("persisted = (hostname %q, type %q), want (%q, %q)", stored.Hostname, stored.ConnectionType, "brand.mail", smtprelay.ConnectionTypePublic)
		}
	})

	t.Run("empty hostname with a public type shows the configured public host", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, publicHost)
		rec := smtpCreateRequest(t, o, `{"name": "edge", "connection_type": "public"}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
		}
		res := smtpDecodeCreate(t, rec)
		if res.Data.Host != publicHost {
			t.Fatalf("host = %q, want the configured public hostname %q", res.Data.Host, publicHost)
		}
		stored := smtpStoredCredential(t, db, res.Data.ID)
		if stored.Hostname != "" {
			t.Fatalf("persisted hostname = %q, want the empty (server-derived) value", stored.Hostname)
		}
	})

	t.Run("invalid hostname is refused with no row", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, publicHost)
		rec := smtpCreateRequest(t, o, `{"name": "bad", "hostname": "a..b"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("create = %d: %s, want 400", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "invalid hostname") {
			t.Fatalf("error body does not name the invalid hostname: %s", rec.Body.String())
		}
		var n int64
		if err := db.Model(&models.SMTPCredential{}).Count(&n).Error; err != nil {
			t.Fatalf("count credentials: %v", err)
		}
		if n != 0 {
			t.Fatalf("refused create still wrote %d credential row(s)", n)
		}
	})

	// seedCredential creates a credential with a fixed username and hostname
	// override and returns its ID, ready for the PUT subtests below.
	seedCredential := func(t *testing.T, o *okapi.TestServer) uint {
		t.Helper()
		rec := smtpCreateRequest(t, o, `{"name": "seeded", "username": "put.user", "hostname": "host.example"}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("seed create = %d: %s", rec.Code, rec.Body.String())
		}
		return smtpDecodeCreate(t, rec).Data.ID
	}

	t.Run("PUT without a hostname key leaves the override unchanged", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, publicHost)
		id := seedCredential(t, o)
		rec := smtpUpdateRequest(t, o, id, `{"name": "Renamed", "username": "put.user"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("update = %d: %s", rec.Code, rec.Body.String())
		}
		res := smtpDecodeUpdate(t, rec)
		if res.Data.Hostname != "host.example" {
			t.Fatalf("response hostname = %q, want the unchanged %q", res.Data.Hostname, "host.example")
		}
		if stored := smtpStoredCredential(t, db, id); stored.Hostname != "host.example" {
			t.Fatalf("persisted hostname = %q, want the unchanged %q", stored.Hostname, "host.example")
		}
	})

	t.Run("PUT with a hostname value replaces it (normalized)", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, publicHost)
		id := seedCredential(t, o)
		rec := smtpUpdateRequest(t, o, id, `{"name": "Renamed", "username": "put.user", "hostname": "New.Host"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("update = %d: %s", rec.Code, rec.Body.String())
		}
		res := smtpDecodeUpdate(t, rec)
		if res.Data.Hostname != "new.host" {
			t.Fatalf("response hostname = %q, want %q", res.Data.Hostname, "new.host")
		}
		if stored := smtpStoredCredential(t, db, id); stored.Hostname != "new.host" {
			t.Fatalf("persisted hostname = %q, want %q", stored.Hostname, "new.host")
		}
	})

	t.Run("PUT with an empty hostname resets to the server-derived host", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, publicHost)
		id := seedCredential(t, o)
		rec := smtpUpdateRequest(t, o, id, `{"name": "Renamed", "username": "put.user", "hostname": ""}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("update = %d: %s", rec.Code, rec.Body.String())
		}
		res := smtpDecodeUpdate(t, rec)
		if res.Data.Hostname != "" {
			t.Fatalf("response hostname = %q, want the empty (server-derived) value", res.Data.Hostname)
		}
		if stored := smtpStoredCredential(t, db, id); stored.Hostname != "" {
			t.Fatalf("persisted hostname = %q, want the empty (server-derived) value", stored.Hostname)
		}
	})

	t.Run("PUT with an invalid hostname is refused and keeps the stored one", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, publicHost)
		id := seedCredential(t, o)
		rec := smtpUpdateRequest(t, o, id, `{"name": "Renamed", "username": "put.user", "hostname": "a..b"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("update = %d: %s, want 400", rec.Code, rec.Body.String())
		}
		if stored := smtpStoredCredential(t, db, id); stored.Hostname != "host.example" {
			t.Fatalf("refused update changed the persisted hostname to %q", stored.Hostname)
		}
	})

	t.Run("PUT on a revoked credential is refused", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, publicHost)
		id := seedCredential(t, o)
		if err := db.Model(&models.SMTPCredential{}).Where("id = ?", id).Update("revoked", true).Error; err != nil {
			t.Fatalf("revoke: %v", err)
		}
		rec := smtpUpdateRequest(t, o, id, `{"name": "Renamed", "username": "put.user", "hostname": "again.example"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("update = %d: %s, want 400", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "revoked SMTP credentials cannot be edited") {
			t.Fatalf("error body does not name the revoked refusal: %s", rec.Body.String())
		}
		if stored := smtpStoredCredential(t, db, id); stored.Hostname != "host.example" {
			t.Fatalf("refused update changed the persisted hostname to %q", stored.Hostname)
		}
	})
}

// ---------- RF-F033 round 4: the limited allowlist scope ----------

// The limited scope: the explicit allowlist is stored normalized and NO
// workspace ownership verification applies — the creator allowlisted the
// domains, so a dedicated sending domain that is not verified in the
// workspace must still work through the credential (an explicit operator
// decision for the public SMTP offering). The test server deliberately wires
// no domain repository, so a 201 on a limited create proves the ownership
// gate is bypassed entirely. An empty allowlist (or an invalid entry) is
// refused with 400 and no row; allowed_domains sent under the multiple scope
// is ignored and stored empty; the legacy single scope keeps its gate.
func TestSMTPCredentialCreateLimitedDomains(t *testing.T) {
	t.Run("create limited stores the normalized, deduplicated allowlist", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, "relay.internal.example", "")
		rec := smtpCreateRequest(t, o, `{"name": "dedicated", "domain_scope": "limited", "allowed_domains": ["  Send.Dedicated.Example  ", "send.dedicated.example", "other.example"]}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
		}
		res := smtpDecodeCreate(t, rec)
		stored := smtpStoredCredential(t, db, res.Data.ID)
		if stored.DomainScope != smtprelay.DomainScopeLimited {
			t.Fatalf("persisted domain_scope = %q, want %q", stored.DomainScope, smtprelay.DomainScopeLimited)
		}
		if stored.Domain != "" {
			t.Fatalf("persisted domain = %q, want empty (the single domain carries no meaning for limited)", stored.Domain)
		}
		if len(stored.AllowedDomains) != 2 || stored.AllowedDomains[0] != "send.dedicated.example" || stored.AllowedDomains[1] != "other.example" {
			t.Fatalf("persisted allowed_domains = %v, want [send.dedicated.example other.example]", stored.AllowedDomains)
		}
	})

	t.Run("limited with an unverified domain is accepted (no ownership check)", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, "relay.internal.example", "")
		// unverified.example is deliberately not verified anywhere: the 201 —
		// with no domain repository wired at all — proves the ownership gate
		// does not apply to the limited scope.
		rec := smtpCreateRequest(t, o, `{"name": "unverified", "domain_scope": "limited", "allowed_domains": ["unverified.example"]}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create = %d: %s, want 201 without any ownership verification", rec.Code, rec.Body.String())
		}
		stored := smtpStoredCredential(t, db, smtpDecodeCreate(t, rec).Data.ID)
		if len(stored.AllowedDomains) != 1 || stored.AllowedDomains[0] != "unverified.example" {
			t.Fatalf("persisted allowed_domains = %v, want [unverified.example]", stored.AllowedDomains)
		}
	})

	t.Run("limited with an empty allowlist is refused with no row", func(t *testing.T) {
		for _, body := range []string{
			`{"name": "empty", "domain_scope": "limited"}`,
			`{"name": "empty", "domain_scope": "limited", "allowed_domains": []}`,
			`{"name": "empty", "domain_scope": "limited", "allowed_domains": ["  ", ""]}`,
		} {
			o, db := newSMTPCredentialTestServer(t, "relay.internal.example", "")
			rec := smtpCreateRequest(t, o, body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("create %s = %d: %s, want 400", body, rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "at least one domain is required") {
				t.Fatalf("error body does not name the empty allowlist: %s", rec.Body.String())
			}
			var n int64
			if err := db.Model(&models.SMTPCredential{}).Count(&n).Error; err != nil {
				t.Fatalf("count credentials: %v", err)
			}
			if n != 0 {
				t.Fatalf("refused create still wrote %d credential row(s)", n)
			}
		}
	})

	t.Run("allowed_domains sent under the multiple scope is ignored and stored empty", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, "relay.internal.example", "")
		rec := smtpCreateRequest(t, o, `{"name": "multi", "domain_scope": "multiple", "allowed_domains": ["ignored.example"]}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
		}
		stored := smtpStoredCredential(t, db, smtpDecodeCreate(t, rec).Data.ID)
		if stored.DomainScope != smtprelay.DomainScopeMultiple || len(stored.AllowedDomains) != 0 || stored.Domain != "" {
			t.Fatalf("persisted = (scope %q, domains %v, domain %q), want (multiple, [], \"\")", stored.DomainScope, stored.AllowedDomains, stored.Domain)
		}
	})

	t.Run("an invalid allowlist entry is refused with no row", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, "relay.internal.example", "")
		rec := smtpCreateRequest(t, o, `{"name": "bad", "domain_scope": "limited", "allowed_domains": ["a..b"]}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("create = %d: %s, want 400", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "invalid allowed_domains entry") {
			t.Fatalf("error body does not name the invalid entry: %s", rec.Body.String())
		}
		var n int64
		if err := db.Model(&models.SMTPCredential{}).Count(&n).Error; err != nil {
			t.Fatalf("count credentials: %v", err)
		}
		if n != 0 {
			t.Fatalf("refused create still wrote %d credential row(s)", n)
		}
	})

	t.Run("legacy single scope keeps its domain-repo gate", func(t *testing.T) {
		// The test server wires no domain repository, so a single-scope create
		// still hits the "validation is unavailable" refusal — the legacy
		// ownership-verification gate is intact.
		o, _ := newSMTPCredentialTestServer(t, "relay.internal.example", "")
		rec := smtpCreateRequest(t, o, `{"name": "legacy", "domain_scope": "single", "domain": "legacy.example"}`)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("create = %d: %s, want 500 (single scope keeps its domain-repo gate)", rec.Code, rec.Body.String())
		}
	})
}
