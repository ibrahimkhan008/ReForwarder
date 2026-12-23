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

// Package mcp exposes a Model Context Protocol (MCP) server endpoint so
// external AI clients can discover and call a small tool set backed by the
// service layer (GAP-24).
//
// The needed slice of MCP is implemented directly over net/http with
// encoding/json — no third-party MCP dependency. One POST endpoint speaks
// JSON-RPC 2.0 (Streamable HTTP style, single message per request):
//
//	initialize                 → protocol version + capabilities + server info
//	notifications/initialized  → accepted and ignored (202, empty body)
//	tools/list                 → tool descriptors (name, description, inputSchema)
//	tools/call                 → dispatch to a tool, structured JSON content result
//
// Tool execution failures are reported MCP-style inside the result
// (isError=true); protocol failures (unknown method, parse error, malformed
// envelope or params) are JSON-RPC error responses. Auth is the same API-key
// middleware the rest of the machine-facing API uses — the endpoint itself
// never accepts another credential, and every tool demands exactly the `read`
// or `send` scope (GAP-24: write/admin excluded by default, pinned by test).
//
// The tools call the service layer directly; they never loop back over HTTP.
// Tool results are plain JSON in the MCP content shape — the REST dto
// envelope is a REST-boundary convention and is deliberately not used here.
package mcp

import "encoding/json"

// ProtocolVersion is the MCP revision this server speaks when the client does
// not request one of the supportedProtocolVersions.
const ProtocolVersion = "2025-06-18"

// supportedProtocolVersions are the MCP revisions the initialize handshake
// accepts. A client requesting one of these gets it echoed back; anything
// else gets ProtocolVersion so the client can decide.
var supportedProtocolVersions = map[string]bool{
	"2024-11-05": true,
	"2025-03-26": true,
	"2025-06-18": true,
}

// jsonrpcVersion is the only JSON-RPC version accepted on the wire.
const jsonrpcVersion = "2.0"

// JSON-RPC 2.0 error codes (https://www.jsonrpc.org/specification#error_object).
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602

	// codeUnauthenticated sits in the server-defined range (-32000..-32099):
	// a request that never carried a valid API key is not a JSON-RPC protocol
	// failure but a server-side authorization refusal.
	codeUnauthenticated = -32000
)

// rpcRequest is one JSON-RPC 2.0 request object. A notification is a request
// whose id member is absent (ID nil); an id present but null decodes to
// RawMessage("null") and is an ordinary request that must be answered with
// id null.
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// isNotification reports whether the request carries no id member, i.e. the
// peer expects no response at all.
func (r rpcRequest) isNotification() bool { return len(r.ID) == 0 }

// rpcError is the JSON-RPC 2.0 error object.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// rpcResponse is one JSON-RPC 2.0 response object. Exactly one of Result and
// Error is set; ID is always serialized (null for a parse error, per spec).
type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

// decodeID turns the raw id member into the value echoed back: number
// (float64 once decoded), string, or null. A nil raw id decodes to nil so a
// parse-error response serializes "id": null as the spec requires.
func decodeID(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil
	}
	return v
}

// ---- MCP result shapes ----

// serverCapabilities advertises what this server implements. Only tools —
// there are no resources, prompts, or sampling features on this surface.
type serverCapabilities struct {
	Tools toolsCapability `json:"tools"`
}

// toolsCapability is the MCP tools capability; listChanged is constant false
// because the tool set is fixed at construction.
type toolsCapability struct {
	ListChanged bool `json:"listChanged"`
}

// implementation names an endpoint of the handshake (serverInfo in the
// initialize result).
type implementation struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// initializeResult is the result of the initialize handshake.
type initializeResult struct {
	ProtocolVersion string             `json:"protocolVersion"`
	Capabilities    serverCapabilities `json:"capabilities"`
	ServerInfo      implementation     `json:"serverInfo"`
}

// toolsListResult is the result of tools/list.
type toolsListResult struct {
	Tools []toolDescriptor `json:"tools"`
}

// toolDescriptor is one entry of tools/list: name, description and the JSON
// Schema of the arguments a tools/call may pass.
type toolDescriptor struct {
	Name        string       `json:"name"`
	Description string       `json:"description"`
	InputSchema *inputSchema `json:"inputSchema"`
}

// inputSchema is a minimal JSON Schema object schema: flat properties with
// primitive types (and string arrays), which is all the tool arguments need.
type inputSchema struct {
	Type                 string                `json:"type"`
	Properties           map[string]schemaProp `json:"properties"`
	Required             []string              `json:"required,omitempty"`
	AdditionalProperties bool                  `json:"additionalProperties"`
}

// schemaProp describes one property of an inputSchema.
type schemaProp struct {
	Type        string       `json:"type"`
	Description string       `json:"description,omitempty"`
	Items       *schemaItems `json:"items,omitempty"`
}

// schemaItems types the elements of an array property.
type schemaItems struct {
	Type string `json:"type"`
}

// callToolParams is the params object of tools/call.
type callToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// contentBlock is one item of a tool result's content list. This server
// always emits text blocks carrying serialized JSON.
type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// callToolResult is the result of tools/call. Successful calls carry the
// structured JSON both as structuredContent and, for clients that only read
// content, as one text block with the same JSON serialized; failed calls set
// IsError and describe the failure in a text block.
type callToolResult struct {
	Content           []contentBlock `json:"content"`
	StructuredContent any            `json:"structuredContent,omitempty"`
	IsError           bool           `json:"isError"`
}
