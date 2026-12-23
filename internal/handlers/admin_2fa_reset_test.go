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
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/goposta/posta/internal/config"
	"github.com/goposta/posta/internal/middlewares"
	"github.com/goposta/posta/internal/services/audit"
	"github.com/goposta/posta/internal/services/eventbus"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
)

// R-10 admin reset: an administrator disabling a user's 2FA must drop the
// user's recovery codes together with the factor — a stale printout would
// otherwise keep verifying against a future re-enrollment, because recovery
// verification never consults the TOTP secret — and record the reset in the
// audit trail with the acting admin as the actor. Served through the real
// okapi stack behind the admin JWT middleware, on the same fake-database
// arrangement the recovery-code API tests use (rcApi* in
// recovery_code_handler_api_test.go): users, user_recovery_codes and events
// all ride the fake driver.

const admin2faTestSecret = "admin-2fa-reset-test-secret"

func newAdmin2FAHarness(t *testing.T) *rcApiHarness {
	t.Helper()
	h := newRcApiHarness(t)

	gdb := rcApiGorm(t, h.state)
	admin := NewAdminHandler(gdb, nil, repositories.NewUserRepository(gdb), nil, nil, nil, nil, nil,
		eventbus.New(repositories.NewEventRepository(gdb)), nil, false)
	admin.SetAuditLogger(audit.NewLogger(eventbus.New(repositories.NewEventRepository(gdb))))

	o := okapi.NewTestServer(t)
	adminAuth := middlewares.JWTAdminAuth(&config.Config{JWTSecret: admin2faTestSecret})
	g := o.Group("/admin", adminAuth.Middleware)
	g.Delete("/users/{id:int}/2fa", okapi.H(admin.Disable2FA))
	h.o = o
	return h
}

// admin2faToken mints the acting admin's session token.
func admin2faToken(t *testing.T) string {
	t.Helper()
	tok, err := okapi.GenerateJwtToken([]byte(admin2faTestSecret), map[string]any{
		"sub": 1, "email": "root@example.dev", "role": "admin", "aud": "posta", "jti": "jti-admin-2fa",
	}, time.Hour)
	if err != nil {
		t.Fatalf("GenerateJwtToken: %v", err)
	}
	return tok
}

func admin2faDo(t *testing.T, h *rcApiHarness, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodDelete, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.o.ServeHTTP(rec, req)
	return rec
}

// Disabling a user's 2FA resets their recovery codes (the used rows included)
// and audits the reset.
func TestAdminDisable2FAResetsRecoveryCodes(t *testing.T) {
	h := newAdmin2FAHarness(t)

	secret, _, err := twofactorSecretFor("alice@example.dev")
	if err != nil {
		t.Fatalf("generate secret: %v", err)
	}
	h.state.seedUser(7, "alice@example.dev", "hash", secret, true)
	store := NewRecoveryCodeStore(rcApiGorm(t, h.state))
	codes, err := store.Generate(7)
	if err != nil {
		t.Fatalf("seed codes: %v", err)
	}
	if got := h.state.unusedCodes(7); got != recoveryCodeCount {
		t.Fatalf("seeded %d unused codes, want %d", got, recoveryCodeCount)
	}
	// Burn one so the test also proves a consumed row does not survive.
	if !store.Consume(7, codes[0]) {
		t.Fatal("could not burn a seeded code")
	}

	rec := admin2faDo(t, h, "/admin/users/7/2fa", admin2faToken(t))
	if rec.Code != http.StatusOK {
		t.Fatalf("admin disable 2FA = %d: %s", rec.Code, rec.Body.String())
	}

	// Every recovery code is gone — the used row included.
	if got := h.state.unusedCodes(7); got != 0 {
		t.Fatalf("unused codes after admin reset = %d, want 0", got)
	}
	if len(h.state.codes) != 0 {
		t.Fatalf("recovery-code rows after admin reset = %d, want 0 (used rows dropped too)", len(h.state.codes))
	}

	// The factor is off and the secret cleared on the stored row.
	row := h.state.users[7]
	if row == nil {
		t.Fatal("target user vanished")
	}
	if enabled, ok := row[6].(bool); !ok || enabled { // rcApiUserColumns[6] == "two_factor_enabled"
		t.Fatalf("two_factor_enabled = %v, want false", row[6])
	}
	if row[7] != "" { // rcApiUserColumns[7] == "two_factor_secret"
		t.Fatalf("two_factor_secret = %v, want empty", row[7])
	}

	// The audit trail: both the bus event and the audit-logger entry record it.
	audited := map[string]bool{}
	for _, ev := range h.state.events {
		audited[ev] = true
	}
	if !audited["user.2fa_disabled"] || !audited["user.2fa_reset_by_admin"] {
		t.Fatalf("audit events = %v, want user.2fa_disabled and user.2fa_reset_by_admin", h.state.events)
	}

	// A user without 2FA is refused and nothing is audited for it.
	h.state.seedUser(8, "bob@example.dev", "hash", "", false)
	before := len(h.state.events)
	rec = admin2faDo(t, h, "/admin/users/8/2fa", admin2faToken(t))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("reset without 2FA = %d, want 400", rec.Code)
	}
	if len(h.state.events) != before {
		t.Fatalf("refused reset audited anyway: %v", h.state.events[before:])
	}
}
