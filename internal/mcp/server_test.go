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
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/goposta/posta/internal/middlewares"
	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/email"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
	"github.com/lib/pq"
)

// ---- fakes ----

// fakeEmailLister stands in for *repositories.EmailRepository and records what
// the list/get tools actually passed down.
type fakeEmailLister struct {
	emails    []models.Email
	total     int64
	listErr   error
	gotScope  repositories.ResourceScope
	gotFilter repositories.EmailFilter
	gotSort   string
	gotLimit  int
	gotOffset int

	byUUID map[string]models.Email
}

func (f *fakeEmailLister) FindByScopeFiltered(scope repositories.ResourceScope, filter repositories.EmailFilter, sort string, limit, offset int) ([]models.Email, int64, error) {
	f.gotScope, f.gotFilter, f.gotSort, f.gotLimit, f.gotOffset = scope, filter, sort, limit, offset
	if f.listErr != nil {
		return nil, 0, f.listErr
	}
	return f.emails, f.total, nil
}

func (f *fakeEmailLister) FindByUUID(uuid string) (*models.Email, error) {
	if em, ok := f.byUUID[uuid]; ok {
		return &em, nil
	}
	return nil, errors.New("email not found")
}

// fakeEmailSender stands in for *email.Service.Send.
type fakeEmailSender struct {
	resp *email.SendResponse
	err  error

	gotUserID     uint
	gotAPIKeyID   uint
	gotWorkspace  *uint
	gotUserEmail  string
	gotRequest    *email.SendRequest
	sendCallCount int
}

func (s *fakeEmailSender) Send(_ context.Context, userID, apiKeyID uint, workspaceID *uint, userEmail string, req *email.SendRequest) (*email.SendResponse, error) {
	s.gotUserID, s.gotAPIKeyID, s.gotWorkspace, s.gotUserEmail, s.gotRequest = userID, apiKeyID, workspaceID, userEmail, req
	s.sendCallCount++
	if s.err != nil {
		return nil, s.err
	}
	if s.resp == nil {
		s.resp = &email.SendResponse{ID: "sent-uuid", Status: models.EmailStatusQueued}
	}
	return s.resp, nil
}

// fakeContactLister stands in for *repositories.ContactRepository.
type fakeContactLister struct {
	contacts []models.Contact
	total    int64
	gotScope repositories.ResourceScope
	byID     map[uint]models.Contact
}

func (f *fakeContactLister) FindByScope(scope repositories.ResourceScope, _ string, _, _ int) ([]models.Contact, int64, error) {
	f.gotScope = scope
	return f.contacts, f.total, nil
}

func (f *fakeContactLister) FindByID(id uint) (*models.Contact, error) {
	if c, ok := f.byID[id]; ok {
		return &c, nil
	}
	return nil, errors.New("contact not found")
}

// fakeWebhookLister stands in for *repositories.WebhookRepository.
type fakeWebhookLister struct {
	webhooks []models.Webhook
	total    int64
	gotScope repositories.ResourceScope
}

func (f *fakeWebhookLister) FindByScope(scope repositories.ResourceScope, _, _ int) ([]models.Webhook, int64, error) {
	f.gotScope = scope
	return f.webhooks, f.total, nil
}

// ---- harness ----

// testWorkspaceID is the workspace the stash-auth middleware binds every
// test principal to.
const testWorkspaceID = uint(3)

func workspacePtr() *uint { w := testWorkspaceID; return &w }

// testDeps builds a fully faked dependency set: no database anywhere.
func testDeps() Deps {
	return Deps{
		Emails:        &fakeEmailLister{},
		Sender:        &fakeEmailSender{},
		Contacts:      &fakeContactLister{},
		Webhooks:      &fakeWebhookLister{},
		ServerName:    "posta",
		ServerVersion: "test",
	}
}

// stashAPIKeyAuth mimics what middlewares.authenticateAPIKey stashes in the
// context after a key validates (middlewares/middleware.go), with the scopes
// parameterized per test.
func stashAPIKeyAuth(scopes string) okapi.Middleware {
	return func(c *okapi.Context) error {
		c.Set(middlewares.CtxAuthMethod, middlewares.AuthMethodAPIKey)
		c.Set(middlewares.CtxUserID, 7)
		c.Set(middlewares.CtxUserEmail, "ops@example.com")
		c.Set(middlewares.CtxWorkspaceID, int(testWorkspaceID))
		c.Set(middlewares.CtxAPIKeyID, 11)
		c.Set(middlewares.CtxAPIKeyScopes, scopes)
		return c.Next()
	}
}

// mcpTestServer mounts the MCP handler the way production does: one POST
// route under /api/v1 behind an API-key middleware.
func mcpTestServer(t *testing.T, deps Deps, scopes string) *okapi.TestServer {
	t.Helper()
	h := NewHandler(deps)
	o := okapi.NewTestServer(t)
	g := o.Group("/api/v1", stashAPIKeyAuth(scopes))
	g.Post("/mcp", h.Handle)
	return o
}

func postMCP(t *testing.T, o *okapi.TestServer, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, req)
	return rec
}

// rpcEnvelope is the JSON-RPC response as a client sees it.
type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeRPC(t *testing.T, rec *httptest.ResponseRecorder) rpcEnvelope {
	t.Helper()
	var env rpcEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("response is not JSON-RPC: %v (status %d, body %q)", err, rec.Code, rec.Body.String())
	}
	return env
}

// decodeToolResult asserts a successful JSON-RPC exchange and returns the
// tools/call result.
func decodeToolResult(t *testing.T, rec *httptest.ResponseRecorder) callToolResult {
	t.Helper()
	env := decodeRPC(t, rec)
	if env.Error != nil {
		t.Fatalf("unexpected JSON-RPC error %d: %s", env.Error.Code, env.Error.Message)
	}
	var res callToolResult
	if err := json.Unmarshal(env.Result, &res); err != nil {
		t.Fatalf("result is not a tool result: %v (raw %s)", err, string(env.Result))
	}
	return res
}

func initializeBody(version string) string {
	return `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` + version + `","capabilities":{},"clientInfo":{"name":"test-client","version":"0"}}}`
}

// ---- protocol: initialize ----

func TestInitializeHandshakeEchoesSupportedVersion(t *testing.T) {
	o := mcpTestServer(t, testDeps(), "read")

	rec := postMCP(t, o, initializeBody("2025-03-26"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	env := decodeRPC(t, rec)
	if env.Error != nil {
		t.Fatalf("initialize failed: %d %s", env.Error.Code, env.Error.Message)
	}

	var res initializeResult
	if err := json.Unmarshal(env.Result, &res); err != nil {
		t.Fatalf("result is not an initialize result: %v", err)
	}
	if res.ProtocolVersion != "2025-03-26" {
		t.Errorf("protocolVersion = %q, want the requested supported version", res.ProtocolVersion)
	}
	if res.ServerInfo.Name != "posta" || res.ServerInfo.Version != "test" {
		t.Errorf("serverInfo = %+v, want {posta test}", res.ServerInfo)
	}
	if !strings.Contains(string(env.Result), `"capabilities":{"tools":`) {
		t.Error("capabilities.tools missing — a tools-only server must advertise tools")
	}
	if string(env.ID) != "1" {
		t.Errorf("id = %s, want the request id echoed", env.ID)
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Errorf("content type = %q, want application/json", rec.Header().Get("Content-Type"))
	}
}

func TestInitializeHandshakeFallsBackToOwnVersion(t *testing.T) {
	o := mcpTestServer(t, testDeps(), "read")

	rec := postMCP(t, o, initializeBody("1999-01-01"))
	env := decodeRPC(t, rec)
	var res initializeResult
	if err := json.Unmarshal(env.Result, &res); err != nil {
		t.Fatalf("result is not an initialize result: %v", err)
	}
	if res.ProtocolVersion != ProtocolVersion {
		t.Errorf("protocolVersion = %q, want the server default %q", res.ProtocolVersion, ProtocolVersion)
	}
}

// ---- protocol: notifications ----

func TestNotificationsInitializedAcceptedAndIgnored(t *testing.T) {
	o := mcpTestServer(t, testDeps(), "read")

	rec := postMCP(t, o, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (body %q)", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() != 0 {
		t.Errorf("notification must not be answered with a body, got %q", rec.Body.String())
	}
}

// ---- protocol: tools/list ----

func TestToolsListShape(t *testing.T) {
	o := mcpTestServer(t, testDeps(), "read")

	rec := postMCP(t, o, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	env := decodeRPC(t, rec)
	var res toolsListResult
	if err := json.Unmarshal(env.Result, &res); err != nil {
		t.Fatalf("result is not a tools list: %v", err)
	}

	want := map[string]bool{
		toolListEmails: true, toolGetEmail: true, toolSendEmail: true,
		toolListContacts: true, toolGetContact: true, toolListWebhooks: true,
	}
	if len(res.Tools) != len(want) {
		t.Fatalf("tools/list returned %d tools, want %d", len(res.Tools), len(want))
	}
	for _, tool := range res.Tools {
		if !want[tool.Name] {
			t.Errorf("unexpected tool %q", tool.Name)
			continue
		}
		delete(want, tool.Name)
		if tool.Description == "" {
			t.Errorf("tool %q has no description", tool.Name)
		}
		if tool.InputSchema == nil || tool.InputSchema.Type != "object" {
			t.Errorf("tool %q: inputSchema must be an object schema", tool.Name)
			continue
		}
		if len(tool.InputSchema.Properties) == 0 {
			t.Errorf("tool %q: inputSchema has no properties", tool.Name)
		}
	}
	if len(want) != 0 {
		t.Errorf("tools/list is missing: %v", want)
	}
}

// ---- protocol: tools/call ----

func TestToolsCallListEmailsReturnsStructuredJSON(t *testing.T) {
	emails := &fakeEmailLister{
		emails: []models.Email{{
			UUID:        "e-1",
			UserID:      7,
			WorkspaceID: workspacePtr(),
			Sender:      "noreply@example.com",
			Recipients:  pq.StringArray{"dest@example.com"},
			Subject:     "Welcome",
			Status:      models.EmailStatusQueued,
			CreatedAt:   time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC),
		}},
		total: 1,
	}
	deps := testDeps()
	deps.Emails = emails
	o := mcpTestServer(t, deps, "read")

	rec := postMCP(t, o, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_emails","arguments":{"page":1,"size":10,"q":"status:failed"}}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	res := decodeToolResult(t, rec)
	if res.IsError {
		t.Fatalf("unexpected tool error: %v", res.Content)
	}

	// structuredContent carries the JSON object...
	var structured struct {
		Items []emailSummary `json:"items"`
		Page  int            `json:"page"`
		Size  int            `json:"size"`
		Total int64          `json:"total"`
	}
	if err := json.Unmarshal(mustJSON(res.StructuredContent), &structured); err != nil {
		t.Fatalf("structuredContent is not JSON: %v", err)
	}
	if len(structured.Items) != 1 || structured.Items[0].UUID != "e-1" {
		t.Errorf("structuredContent.items = %+v, want the faked email", structured.Items)
	}
	if structured.Page != 1 || structured.Size != 10 || structured.Total != 1 {
		t.Errorf("page/size/total = %d/%d/%d, want 1/10/1", structured.Page, structured.Size, structured.Total)
	}
	if strings.Contains(string(mustJSON(res.StructuredContent)), "success") {
		t.Error("tool results are plain MCP JSON — the REST dto envelope leaked")
	}

	// ...and content carries the same JSON as one text block.
	if len(res.Content) != 1 || res.Content[0].Type != "text" {
		t.Fatalf("content = %+v, want one text block", res.Content)
	}
	var fromText struct {
		Items []emailSummary `json:"items"`
	}
	if err := json.Unmarshal([]byte(res.Content[0].Text), &fromText); err != nil {
		t.Fatalf("content[0].text is not the serialized JSON: %v (%q)", err, res.Content[0].Text)
	}
	if len(fromText.Items) != 1 || fromText.Items[0].UUID != "e-1" {
		t.Errorf("content[0].text items = %+v, want the faked email", fromText.Items)
	}

	// The repository saw the caller's workspace scope, the parsed search
	// operators, and the clamped page.
	if emails.gotScope.UserID != 7 || emails.gotScope.WorkspaceID == nil || *emails.gotScope.WorkspaceID != testWorkspaceID {
		t.Errorf("scope = %+v, want user 7 workspace %d", emails.gotScope, testWorkspaceID)
	}
	if len(emails.gotFilter.Statuses) != 1 || emails.gotFilter.Statuses[0] != "failed" {
		t.Errorf("filter statuses = %v, want [failed] — the q operators must reach the repository", emails.gotFilter.Statuses)
	}
	if emails.gotSort != "" {
		t.Errorf("sort = %q, want the untouched default", emails.gotSort)
	}
	if emails.gotLimit != 10 || emails.gotOffset != 10 {
		t.Errorf("limit/offset = %d/%d, want 10/10 (page 1, size 10)", emails.gotLimit, emails.gotOffset)
	}
}

func TestToolsCallSendEmailReachesServiceLayer(t *testing.T) {
	sender := &fakeEmailSender{resp: &email.SendResponse{ID: "sent-uuid", Status: models.EmailStatusQueued}}
	deps := testDeps()
	deps.Sender = sender
	o := mcpTestServer(t, deps, "send")

	rec := postMCP(t, o, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"send_email","arguments":{"from":"noreply@example.com","to":["dest@example.com"],"subject":"Hello","text":"body"}}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	res := decodeToolResult(t, rec)
	if res.IsError {
		t.Fatalf("unexpected tool error: %v", res.Content)
	}

	if sender.sendCallCount != 1 {
		t.Fatalf("send calls = %d, want 1 — the tool must call the service layer directly", sender.sendCallCount)
	}
	if sender.gotUserID != 7 || sender.gotAPIKeyID != 11 {
		t.Errorf("attribution user/key = %d/%d, want 7/11", sender.gotUserID, sender.gotAPIKeyID)
	}
	if sender.gotWorkspace == nil || *sender.gotWorkspace != testWorkspaceID {
		t.Errorf("workspace = %v, want %d", sender.gotWorkspace, testWorkspaceID)
	}
	if sender.gotUserEmail != "ops@example.com" {
		t.Errorf("userEmail = %q, want ops@example.com", sender.gotUserEmail)
	}
	if sender.gotRequest == nil || sender.gotRequest.From != "noreply@example.com" ||
		len(sender.gotRequest.To) != 1 || sender.gotRequest.To[0] != "dest@example.com" ||
		sender.gotRequest.Subject != "Hello" || sender.gotRequest.Text != "body" {
		t.Errorf("send request = %+v, want the tool arguments forwarded", sender.gotRequest)
	}

	var structured sendResult
	if err := json.Unmarshal(mustJSON(res.StructuredContent), &structured); err != nil {
		t.Fatalf("structuredContent is not a send result: %v", err)
	}
	if structured.ID != "sent-uuid" || structured.Status != models.EmailStatusQueued {
		t.Errorf("send result = %+v, want {sent-uuid queued}", structured)
	}
}

func TestToolsCallToolFailureIsErrorResult(t *testing.T) {
	sender := &fakeEmailSender{err: errors.New("no smtp server configured")}
	deps := testDeps()
	deps.Sender = sender
	o := mcpTestServer(t, deps, "send")

	rec := postMCP(t, o, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"send_email","arguments":{"from":"noreply@example.com","to":["dest@example.com"],"subject":"Hello","text":"body"}}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 — a tool failure is still a valid JSON-RPC exchange", rec.Code)
	}
	res := decodeToolResult(t, rec)
	if !res.IsError {
		t.Fatal("result must be isError=true when the send fails")
	}
	if len(res.Content) != 1 || !strings.Contains(res.Content[0].Text, "no smtp server configured") {
		t.Errorf("content = %+v, want a text block naming the failure", res.Content)
	}
	if res.StructuredContent != nil {
		t.Errorf("a failed result carries no structuredContent, got %v", res.StructuredContent)
	}
}

func TestToolsCallGetEmailScopedToWorkspace(t *testing.T) {
	emails := &fakeEmailLister{byUUID: map[string]models.Email{
		"mine":  {UUID: "mine", WorkspaceID: workspacePtr()},
		"other": {UUID: "other", WorkspaceID: func() *uint { w := uint(9); return &w }()},
	}}
	deps := testDeps()
	deps.Emails = emails
	o := mcpTestServer(t, deps, "read")

	call := func(id string) callToolResult {
		t.Helper()
		body := `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"get_email","arguments":{"id":"` + id + `"}}}`
		rec := postMCP(t, o, body)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		return decodeToolResult(t, rec)
	}

	own := call("mine")
	if own.IsError {
		t.Fatalf("own workspace email must be readable, got %v", own.Content)
	}
	var structured emailSummary
	if err := json.Unmarshal(mustJSON(own.StructuredContent), &structured); err != nil {
		t.Fatalf("structuredContent is not an email summary: %v", err)
	}
	if structured.UUID != "mine" {
		t.Errorf("uuid = %q, want mine", structured.UUID)
	}

	if foreign := call("other"); !foreign.IsError || !strings.Contains(foreign.Content[0].Text, "email not found") {
		t.Errorf("a foreign workspace email must read as a tool error, got %+v", foreign)
	}
	if missing := call("nope"); !missing.IsError || !strings.Contains(missing.Content[0].Text, "email not found") {
		t.Errorf("a missing email must read as a tool error, got %+v", missing)
	}
}

// ---- protocol errors ----

func TestUnknownMethodIsJSONRPCError(t *testing.T) {
	o := mcpTestServer(t, testDeps(), "read")

	rec := postMCP(t, o, `{"jsonrpc":"2.0","id":"abc-1","method":"resources/list"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	env := decodeRPC(t, rec)
	if env.Error == nil || env.Error.Code != codeMethodNotFound {
		t.Fatalf("error = %+v, want code %d", env.Error, codeMethodNotFound)
	}
	if !strings.Contains(env.Error.Message, "resources/list") {
		t.Errorf("error message %q should name the method", env.Error.Message)
	}
	if string(env.ID) != `"abc-1"` {
		t.Errorf("id = %s, want the string id echoed", env.ID)
	}
}

func TestParseErrorIsJSONRPCErrorWithNullID(t *testing.T) {
	o := mcpTestServer(t, testDeps(), "read")

	rec := postMCP(t, o, `{"jsonrpc":"2.0","id":7,"method":`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	env := decodeRPC(t, rec)
	if env.Error == nil || env.Error.Code != codeParseError {
		t.Fatalf("error = %+v, want code %d", env.Error, codeParseError)
	}
	if string(env.ID) != "null" {
		t.Errorf("id = %s, want null for a parse error", env.ID)
	}
}

func TestBatchRequestIsRejectedAsInvalid(t *testing.T) {
	o := mcpTestServer(t, testDeps(), "read")

	rec := postMCP(t, o, `[{"jsonrpc":"2.0","id":8,"method":"tools/list"}]`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	env := decodeRPC(t, rec)
	if env.Error == nil || env.Error.Code != codeInvalidRequest {
		t.Fatalf("error = %+v, want code %d", env.Error, codeInvalidRequest)
	}
}

func TestMalformedEnvelopeIsInvalidRequest(t *testing.T) {
	o := mcpTestServer(t, testDeps(), "read")

	for name, body := range map[string]string{
		"wrong jsonrpc version": `{"jsonrpc":"1.0","id":9,"method":"tools/list"}`,
		"missing method":        `{"jsonrpc":"2.0","id":10}`,
	} {
		t.Run(name, func(t *testing.T) {
			rec := postMCP(t, o, body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
			env := decodeRPC(t, rec)
			if env.Error == nil || env.Error.Code != codeInvalidRequest {
				t.Fatalf("error = %+v, want code %d", env.Error, codeInvalidRequest)
			}
		})
	}
}

func TestToolsCallWithoutNameIsInvalidParams(t *testing.T) {
	o := mcpTestServer(t, testDeps(), "read")

	rec := postMCP(t, o, `{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"arguments":{}}}`)
	env := decodeRPC(t, rec)
	if env.Error == nil || env.Error.Code != codeInvalidParams {
		t.Fatalf("error = %+v, want code %d", env.Error, codeInvalidParams)
	}
}

func TestUnknownToolIsInvalidParams(t *testing.T) {
	o := mcpTestServer(t, testDeps(), "read")

	rec := postMCP(t, o, `{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"delete_workspace"}}`)
	env := decodeRPC(t, rec)
	if env.Error == nil || env.Error.Code != codeInvalidParams {
		t.Fatalf("error = %+v, want code %d", env.Error, codeInvalidParams)
	}
	if !strings.Contains(env.Error.Message, "delete_workspace") {
		t.Errorf("error message %q should name the unknown tool", env.Error.Message)
	}
}

// ---- auth ----

// realAuthTestServer mounts the production API-key middleware — the exact
// middleware the reported GAP-24 wiring puts in front of the route — with nil
// storage collaborators. That is safe for these cases only because each of
// them is rejected before any storage access: a missing header, a
// non-psk_ credential, and a key too short to be well-formed.
func realAuthTestServer(t *testing.T, deps Deps) *okapi.TestServer {
	t.Helper()
	h := NewHandler(deps)
	o := okapi.NewTestServer(t)
	g := o.Group("/api/v1", middlewares.APIKeyAuth(nil, nil, nil))
	g.Post("/mcp", h.Handle)
	return o
}

func TestMCPEndpointRequiresAPIKeyAuth(t *testing.T) {
	o := realAuthTestServer(t, testDeps())

	cases := []struct {
		name   string
		header string
	}{
		{"missing authorization header", ""},
		{"bearer credential without the psk_ prefix", "Bearer not-an-api-key"},
		{"psk_ key too short to be well-formed", "Bearer psk_abc"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp", strings.NewReader(initializeBody(ProtocolVersion)))
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			rec := httptest.NewRecorder()
			o.ServeHTTP(rec, req)

			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401 (body %s)", rec.Code, rec.Body.String())
			}
		})
	}
}

// The MCP surface is API-key only (GAP-24): a dashboard session stashing a
// JWT identity must be refused by the handler itself, even though the wider
// Authenticate middleware would have let it through.
func TestMCPHandlerRejectsNonAPIKeyCaller(t *testing.T) {
	h := NewHandler(testDeps())
	o := okapi.NewTestServer(t)
	g := o.Group("/api/v1", func(c *okapi.Context) error {
		c.Set(middlewares.CtxAuthMethod, middlewares.AuthMethodJWT)
		c.Set(middlewares.CtxUserID, 7)
		return c.Next()
	})
	g.Post("/mcp", h.Handle)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp", strings.NewReader(initializeBody(ProtocolVersion)))
	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 — MCP is API-key only (body %s)", rec.Code, rec.Body.String())
	}
	env := decodeRPC(t, rec)
	if env.Error == nil || env.Error.Code != codeUnauthenticated {
		t.Fatalf("error = %+v, want code %d", env.Error, codeUnauthenticated)
	}
}
