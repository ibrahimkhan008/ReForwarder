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
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/goposta/posta/internal/middlewares"
	"github.com/goposta/posta/internal/models"
	"github.com/jkaninda/okapi"
)

// The JSON-RPC methods this endpoint serves. Any other request method gets a
// -32601 "method not found" response; any notification (id absent) is
// accepted and ignored with 202 — that is where notifications/initialized
// lands.
const (
	methodInitialize = "initialize"
	methodToolsList  = "tools/list"
	methodToolsCall  = "tools/call"
)

const (
	defaultServerName    = "posta"
	defaultServerVersion = "dev"

	// maxRequestBytes caps one JSON-RPC request body. The tool arguments are
	// JSON only (no attachments over MCP), so a few MiB is generous.
	maxRequestBytes = 4 << 20
)

// Principal is the authenticated API-key caller the endpoint acts for. It is
// derived from exactly what middlewares.APIKeyAuth stashes in the request
// context (middlewares.authenticateAPIKey): the owning user, the workspace
// the key is bound to, the key itself, and the key's scopes.
type Principal struct {
	UserID      uint
	UserEmail   string
	WorkspaceID *uint
	APIKeyID    uint
	Scopes      []string
}

// hasScope mirrors the middleware's scope check: "*" grants every scope.
func (p Principal) hasScope(scope string) bool {
	for _, s := range p.Scopes {
		if s == models.ScopeAll || s == scope {
			return true
		}
	}
	return false
}

// principalFromContext reads the API-key identity the auth middleware set.
// It reports false for anything that is not an API-key session — the MCP
// endpoint is API-key only (GAP-24): a dashboard JWT is not a credential here
// even if a route were mounted with the broader Authenticate middleware.
func principalFromContext(c *okapi.Context) (Principal, bool) {
	if c.GetString(middlewares.CtxAuthMethod) != middlewares.AuthMethodAPIKey {
		return Principal{}, false
	}
	p := Principal{
		UserID:    uint(c.GetInt(middlewares.CtxUserID)),
		UserEmail: c.GetString(middlewares.CtxUserEmail),
		APIKeyID:  uint(c.GetInt(middlewares.CtxAPIKeyID)),
	}
	if ws := c.GetInt(middlewares.CtxWorkspaceID); ws > 0 {
		id := uint(ws)
		p.WorkspaceID = &id
	}
	if raw := c.GetString(middlewares.CtxAPIKeyScopes); raw != "" {
		p.Scopes = strings.Split(raw, ",")
	}
	return p, true
}

// Handler is the MCP endpoint. Construct it with NewHandler and register
// Handle as a single POST route behind middlewares.APIKeyAuth (see the GAP-24
// wiring notes for the exact route registration).
type Handler struct {
	deps  Deps
	tools []mcpTool
}

// Deps wires the MCP tools onto the service layer. Emails, Sender, Contacts
// and Webhooks are the same concrete collaborators the REST handlers use —
// *email.Service for the send path and the storage repositories for the
// reads. ServerName/ServerVersion fill the initialize handshake's serverInfo
// (defaults "posta"/"dev"; pass config.Version at the wiring site).
type Deps struct {
	Emails   EmailLister
	Sender   EmailSender
	Contacts ContactLister
	Webhooks WebhookLister

	ServerName    string
	ServerVersion string
}

// NewHandler builds the endpoint with the fixed six-tool registry.
func NewHandler(deps Deps) *Handler {
	if deps.ServerName == "" {
		deps.ServerName = defaultServerName
	}
	if deps.ServerVersion == "" {
		deps.ServerVersion = defaultServerVersion
	}
	return &Handler{deps: deps, tools: buildTools()}
}

// toolByName resolves a tools/call name against the registry.
func (h *Handler) toolByName(name string) (mcpTool, bool) {
	for _, t := range h.tools {
		if t.descriptor.Name == name {
			return t, true
		}
	}
	return mcpTool{}, false
}

// toolDescriptors returns the tools/list payload entries.
func (h *Handler) toolDescriptors() []toolDescriptor {
	out := make([]toolDescriptor, 0, len(h.tools))
	for _, t := range h.tools {
		out = append(out, t.descriptor)
	}
	return out
}

// Handle is the endpoint body, bound to a single POST route. It answers raw
// JSON-RPC through the response writer — the same raw-write pattern the
// Prometheus endpoint uses — because the REST dto envelope is a REST-boundary
// convention and tool results travel in the MCP content shape instead.
func (h *Handler) Handle(c *okapi.Context) error {
	w := c.Response().(http.ResponseWriter)

	if c.Request().Method != http.MethodPost {
		writeRPCError(w, http.StatusMethodNotAllowed, nil, codeInvalidRequest,
			"method not allowed; the MCP endpoint accepts POST only")
		return nil
	}

	p, ok := principalFromContext(c)
	if !ok {
		// Defense in depth: the wired route carries middlewares.APIKeyAuth, so
		// this branch is unreachable through the production route. Keeping the
		// gate here pins the API-key-only posture (GAP-24) should the handler
		// ever be mounted looser, and is what the no-principal test exercises.
		writeRPCError(w, http.StatusUnauthorized, nil, codeUnauthenticated,
			"authentication required: present an API key as \"Authorization: Bearer psk_...\"")
		return nil
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, c.Request().Body, maxRequestBytes))
	if err != nil {
		writeRPCError(w, http.StatusBadRequest, nil, codeParseError,
			"parse error: could not read request body")
		return nil
	}

	status, payload := h.dispatch(c.Request().Context(), p, body)
	writePayload(w, status, payload)
	return nil
}

// dispatch parses one JSON-RPC 2.0 message and answers it. Requests return
// 200 with a JSON-RPC response (including -32601/-32602 protocol errors —
// those are valid JSON-RPC answers); unparseable or malformed envelopes get
// 400; notifications get 202 with an empty body.
func (h *Handler) dispatch(ctx context.Context, p Principal, body []byte) (int, []byte) {
	// A JSON array is a batch. Batching is not part of the implemented slice:
	// refuse it as an invalid request rather than mis-parsing it.
	trimmed := bytes.TrimLeft(body, " \t\r\n")
	if len(trimmed) > 0 && trimmed[0] == '[' {
		return rpcFailure(http.StatusBadRequest, nil, codeInvalidRequest,
			"batch requests are not supported; send one JSON-RPC object per POST")
	}

	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return rpcFailure(http.StatusBadRequest, nil, codeParseError,
			"parse error: request is not valid JSON")
	}
	id := decodeID(req.ID)

	if req.JSONRPC != jsonrpcVersion || req.Method == "" {
		return rpcFailure(http.StatusBadRequest, id, codeInvalidRequest,
			`invalid request: jsonrpc must be "2.0" and method must be set`)
	}

	// A notification carries no id and must not be answered with a body.
	if req.isNotification() {
		return http.StatusAccepted, nil
	}

	switch req.Method {
	case methodInitialize:
		return h.initialize(req.Params, id)
	case methodToolsList:
		return http.StatusOK, rpcSuccess(id, toolsListResult{Tools: h.toolDescriptors()})
	case methodToolsCall:
		return h.callTool(ctx, p, req.Params, id)
	default:
		return rpcFailure(http.StatusOK, id, codeMethodNotFound, "method not found: "+req.Method)
	}
}

// initialize answers the handshake: echo the client's protocol version when
// this server supports it, advertise the tools capability, and name this
// server.
func (h *Handler) initialize(params json.RawMessage, id any) (int, []byte) {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return rpcInvalidParams(id, err.Error())
		}
	}
	version := ProtocolVersion
	if supportedProtocolVersions[p.ProtocolVersion] {
		version = p.ProtocolVersion
	}
	return http.StatusOK, rpcSuccess(id, initializeResult{
		ProtocolVersion: version,
		Capabilities:    serverCapabilities{Tools: toolsCapability{ListChanged: false}},
		ServerInfo:      implementation{Name: h.deps.ServerName, Version: h.deps.ServerVersion},
	})
}

// callTool dispatches one tool invocation. Authorization (the caller's
// scopes), argument decoding, and the service call are all reported
// MCP-style inside the tool result: an isError result with a text block
// describing the failure. Only protocol-level mistakes — unparseable params
// or an unknown tool name — are JSON-RPC errors.
func (h *Handler) callTool(ctx context.Context, p Principal, params json.RawMessage, id any) (int, []byte) {
	var cp callToolParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &cp); err != nil {
			return rpcInvalidParams(id, err.Error())
		}
	}
	if cp.Name == "" {
		return rpcInvalidParams(id, "tool name is required")
	}

	tool, ok := h.toolByName(cp.Name)
	if !ok {
		return rpcFailure(http.StatusOK, id, codeInvalidParams, "unknown tool: "+cp.Name)
	}

	if !p.hasScope(tool.scope) {
		return http.StatusOK, rpcSuccess(id,
			errorToolResult("API key missing required scope: "+tool.scope))
	}

	structured, err := tool.run(ctx, h, p, cp.Arguments)
	if err != nil {
		return http.StatusOK, rpcSuccess(id, errorToolResult(err.Error()))
	}
	return http.StatusOK, rpcSuccess(id, okToolResult(structured))
}

// ---- response building ----

// rpcSuccess marshals a success response.
func rpcSuccess(id any, result any) []byte {
	return mustJSON(rpcResponse{JSONRPC: jsonrpcVersion, ID: id, Result: result})
}

// rpcFailure marshals a JSON-RPC error response with its HTTP status. A
// protocol error that still answers a well-formed request is a normal 200
// JSON-RPC exchange; only transport-level failures (parse error, malformed
// envelope, wrong HTTP method, unauthenticated) carry a 4xx status.
func rpcFailure(status int, id any, code int, message string) (int, []byte) {
	return status, mustJSON(rpcResponse{JSONRPC: jsonrpcVersion, ID: id,
		Error: &rpcError{Code: code, Message: message}})
}

// rpcInvalidParams is a -32602 answer to a well-formed request whose params
// cannot be honored (an unparseable params object, a missing tool name, an
// unknown tool). HTTP stays 200 — the JSON-RPC exchange itself succeeded.
func rpcInvalidParams(id any, message string) (int, []byte) {
	return rpcFailure(http.StatusOK, id, codeInvalidParams, "invalid params: "+message)
}

// writeRPCError writes one JSON-RPC error object with the given HTTP status.
func writeRPCError(w http.ResponseWriter, status int, id any, code int, message string) {
	writePayload(w, status, mustJSON(rpcResponse{JSONRPC: jsonrpcVersion, ID: id,
		Error: &rpcError{Code: code, Message: message}}))
}

// writePayload writes the response body. A nil payload is a bare status (the
// 202 of an accepted notification).
func writePayload(w http.ResponseWriter, status int, payload []byte) {
	if len(payload) == 0 {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		// v is always a locally-built rpcResponse of JSON-safe fields.
		return []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32603,"message":"internal error: failed to serialize response"}}`)
	}
	return b
}

// okToolResult wraps a tool's structured JSON as a successful MCP result:
// both structuredContent (for clients that read it) and one text block with
// the same JSON serialized (the universally-readable form).
func okToolResult(structured any) callToolResult {
	text, err := json.Marshal(structured)
	if err != nil {
		return errorToolResult("failed to serialize tool result")
	}
	return callToolResult{
		Content:           []contentBlock{{Type: "text", Text: string(text)}},
		StructuredContent: structured,
	}
}

// errorToolResult reports a tool failure MCP-style: isError with a text
// block. HTTP stays 200 — the JSON-RPC exchange itself succeeded.
func errorToolResult(message string) callToolResult {
	return callToolResult{
		Content: []contentBlock{{Type: "text", Text: message}},
		IsError: true,
	}
}
