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

package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/goposta/posta/internal/models"
	"github.com/jkaninda/okapi"
	"github.com/lib/pq"
)

// fakeWebhookRows builds one stored webhook endpoint carrying a signing
// secret, to prove the tool result leaves it out.
func fakeWebhookRows() []models.Webhook {
	return []models.Webhook{{
		ID:     2,
		URL:    "https://hooks.example.com/main",
		Events: pq.StringArray{"email.delivered"},
		Secret: "signing-secret",
	}}
}

// TestToolScopesAreReadOrSendOnly pins the GAP-24 scope posture: the tool set
// is read + send only — no tool demands (or even exists for) the write or
// admin scopes, so a key minted for this surface can never mutate workspace
// resources through it.
func TestToolScopesAreReadOrSendOnly(t *testing.T) {
	h := NewHandler(Deps{})
	if len(h.tools) != 6 {
		t.Fatalf("tool registry holds %d tools, want 6", len(h.tools))
	}

	allowed := map[string]bool{models.ScopeRead: true, models.ScopeSend: true}
	for _, tool := range h.tools {
		if !allowed[tool.scope] {
			t.Errorf("tool %q demands scope %q — only read/send may gate MCP tools (GAP-24)",
				tool.descriptor.Name, tool.scope)
		}
	}

	if got := toolScope(h, toolSendEmail); got != models.ScopeSend {
		t.Errorf("tool %q demands scope %q, want %q", toolSendEmail, got, models.ScopeSend)
	}
	for _, name := range []string{toolListEmails, toolGetEmail, toolListContacts, toolGetContact, toolListWebhooks} {
		if got := toolScope(h, name); got != models.ScopeRead {
			t.Errorf("tool %q demands scope %q, want %q", name, got, models.ScopeRead)
		}
	}
}

// toolScope returns the required scope of a registry entry by name.
func toolScope(h *Handler, name string) string {
	for _, tool := range h.tools {
		if tool.descriptor.Name == name {
			return tool.scope
		}
	}
	return ""
}

// callTool posts one tools/call and returns the HTTP status and result.
func callTool(t *testing.T, o *okapi.TestServer, tool, args string) (*httptest.ResponseRecorder, callToolResult) {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + args + `}}`
	rec := postMCP(t, o, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	return rec, decodeToolResult(t, rec)
}

// A send-only key may send but not read; a read-only key may read but not
// send; the wildcard unlocks both. A denial is an isError tool result naming
// the missing scope — never a silent empty success.
func TestToolsCallDeniedWithoutRequiredScope(t *testing.T) {
	t.Run("send-only key cannot list emails", func(t *testing.T) {
		o := mcpTestServer(t, testDeps(), models.ScopeSend)
		_, res := callTool(t, o, toolListEmails, `{}`)
		if !res.IsError || !strings.Contains(res.Content[0].Text, "missing required scope: "+models.ScopeRead) {
			t.Errorf("result = %+v, want a scope denial naming %q", res, models.ScopeRead)
		}
	})
	t.Run("read-only key cannot send", func(t *testing.T) {
		o := mcpTestServer(t, testDeps(), models.ScopeRead)
		_, res := callTool(t, o, toolSendEmail, `{"from":"noreply@example.com","to":["d@example.com"],"subject":"s","text":"b"}`)
		if !res.IsError || !strings.Contains(res.Content[0].Text, "missing required scope: "+models.ScopeSend) {
			t.Errorf("result = %+v, want a scope denial naming %q", res, models.ScopeSend)
		}
	})
	t.Run("wildcard key may do both", func(t *testing.T) {
		o := mcpTestServer(t, testDeps(), models.ScopeAll)
		if _, res := callTool(t, o, toolListEmails, `{}`); res.IsError {
			t.Errorf("wildcard list_emails failed: %v", res.Content)
		}
		if _, res := callTool(t, o, toolSendEmail, `{"from":"noreply@example.com","to":["d@example.com"],"subject":"s","text":"b"}`); res.IsError {
			t.Errorf("wildcard send_email failed: %v", res.Content)
		}
	})
}

// The send tool validates its arguments before the service layer is called,
// so a malformed invocation never reaches the send path.
func TestSendEmailValidationRunsBeforeService(t *testing.T) {
	deps := testDeps()
	sender := deps.Sender.(*fakeEmailSender)
	o := mcpTestServer(t, deps, models.ScopeSend)

	cases := []struct {
		name    string
		args    string
		wantErr string
	}{
		{"missing from", `{"to":["d@example.com"],"subject":"s","text":"b"}`, "from is required"},
		{"missing recipients", `{"from":"noreply@example.com","subject":"s","text":"b"}`, "to must list at least one recipient"},
		{"empty recipient entry", `{"from":"noreply@example.com","to":[""],"subject":"s","text":"b"}`, "to must not contain empty addresses"},
		{"missing subject", `{"from":"noreply@example.com","to":["d@example.com"],"text":"b"}`, "subject is required"},
		{"no body", `{"from":"noreply@example.com","to":["d@example.com"],"subject":"s"}`, "provide an html and/or text body"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, res := callTool(t, o, toolSendEmail, tc.args)
			if !res.IsError || !strings.Contains(res.Content[0].Text, tc.wantErr) {
				t.Errorf("result = %+v, want a denial naming %q", res, tc.wantErr)
			}
		})
	}
	if sender.sendCallCount != 0 {
		t.Errorf("send was called %d times, want 0 — invalid arguments must not reach the service layer",
			sender.sendCallCount)
	}
}

// List tools expose items — never null — so clients can iterate the result
// unconditionally.
func TestToolsCallListToolsReturnNonNilItems(t *testing.T) {
	deps := testDeps()
	o := mcpTestServer(t, deps, models.ScopeRead)

	for _, tc := range []struct{ tool string }{
		{toolListEmails}, {toolListContacts}, {toolListWebhooks},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			rec, res := callTool(t, o, tc.tool, `{}`)
			if res.IsError {
				t.Fatalf("unexpected tool error: %v", res.Content)
			}
			var structured struct {
				Items []any `json:"items"`
			}
			if err := json.Unmarshal(mustJSON(res.StructuredContent), &structured); err != nil {
				t.Fatalf("structuredContent: %v", err)
			}
			if structured.Items == nil {
				t.Errorf("%s returned null items, want an empty list", tc.tool)
			}
			if !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
				t.Errorf("content type = %q, want application/json", rec.Header().Get("Content-Type"))
			}
		})
	}
}

// Webhook listings must not carry the signing secret, whatever the storage
// row holds.
func TestToolsCallListWebhooksOmitsSecret(t *testing.T) {
	deps := testDeps()
	deps.Webhooks = &fakeWebhookLister{webhooks: fakeWebhookRows(), total: 1}
	o := mcpTestServer(t, deps, models.ScopeRead)

	rec, res := callTool(t, o, toolListWebhooks, `{}`)
	if res.IsError {
		t.Fatalf("unexpected tool error: %v", res.Content)
	}
	if strings.Contains(rec.Body.String(), "signing-secret") {
		t.Error("webhook tool result leaked the signing secret")
	}
	if !strings.Contains(rec.Body.String(), `"url":"https://hooks.example.com/main"`) {
		t.Errorf("webhook summary missing url (body %s)", rec.Body.String())
	}
}
