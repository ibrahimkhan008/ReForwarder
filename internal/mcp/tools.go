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
	"fmt"
	"time"

	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/email"
	"github.com/goposta/posta/internal/storage/repositories"
)

// Service-layer seams (GAP-24: the tools call the service layer directly,
// never self-HTTP). The concrete implementations wired in production are the
// same ones the REST handlers use:
//
//   - *email.Service            → EmailSender (the send path)
//   - *repositories.EmailRepository    → EmailLister
//   - *repositories.ContactRepository  → ContactLister
//   - *repositories.WebhookRepository  → WebhookLister
//
// Interfaces rather than the concrete types so tests can fake storage without
// a database (the repo's usual seam pattern).
type (
	// EmailSender is the slice of the email service send path the send tool
	// reuses. userID/apiKeyID/workspaceID/userEmail carry the same attribution
	// the REST send endpoint passes.
	EmailSender interface {
		Send(ctx context.Context, userID, apiKeyID uint, workspaceID *uint, userEmail string, req *email.SendRequest) (*email.SendResponse, error)
	}

	// EmailLister reads emails workspace-scoped and by UUID.
	EmailLister interface {
		FindByScopeFiltered(scope repositories.ResourceScope, f repositories.EmailFilter, sort string, limit, offset int) ([]models.Email, int64, error)
		FindByUUID(uuid string) (*models.Email, error)
	}

	// ContactLister reads contacts workspace-scoped and by ID.
	ContactLister interface {
		FindByScope(scope repositories.ResourceScope, search string, limit, offset int) ([]models.Contact, int64, error)
		FindByID(id uint) (*models.Contact, error)
	}

	// WebhookLister lists webhook endpoints workspace-scoped.
	WebhookLister interface {
		FindByScope(scope repositories.ResourceScope, limit, offset int) ([]models.Webhook, int64, error)
	}
)

// mcpTool is one tool of the registry: its MCP descriptor, the API-key scope
// a caller must hold to invoke it, and the run function that validates its
// arguments and calls the service layer. run returns the value that becomes
// the result's structuredContent, or an error that becomes an isError result.
type mcpTool struct {
	descriptor toolDescriptor
	scope      string
	run        func(ctx context.Context, h *Handler, p Principal, args json.RawMessage) (any, error)
}

// toolNames are the six tools of the GAP-24 set, in registry order.
const (
	toolListEmails   = "list_emails"
	toolGetEmail     = "get_email"
	toolSendEmail    = "send_email"
	toolListContacts = "list_contacts"
	toolGetContact   = "get_contact"
	toolListWebhooks = "list_webhooks"
)

// schemaTypeString is the JSON-schema type of the string-typed tool arguments.
const schemaTypeString = "string"

// schemaTypeInteger is the JSON-schema type of the integer-typed tool arguments.
const schemaTypeInteger = "integer"

// Shared descriptions of the pagination arguments the list tools repeat.
const (
	mcpPageDesc = "Zero-based page number (default 0)"
	mcpSizeDesc = "Page size, 1..100 (default 20)"
)

// buildTools assembles the fixed tool set. Every tool demands exactly the
// `read` or the `send` scope — no write/admin tool exists on this surface
// (GAP-24, pinned by TestToolScopesAreReadOrSendOnly).
func buildTools() []mcpTool {
	return []mcpTool{
		{
			descriptor: toolDescriptor{
				Name:        toolListEmails,
				Description: "List emails sent from the workspace the API key is bound to, newest first by default. Supports the same search operators as the REST message list (from:, to:, subject:, template:, has:attachment, after:, before:, status:) via `q`. Returns id, recipients, subject, status, and delivery timestamps — not message bodies.",
				InputSchema: objectSchema(map[string]schemaProp{
					"page": {Type: schemaTypeInteger, Description: mcpPageDesc},
					"size": {Type: schemaTypeInteger, Description: mcpSizeDesc},
					"q":    {Type: schemaTypeString, Description: "Search query, e.g. \"from:billing@example.com status:failed\""},
					"sort": {Type: schemaTypeString, Description: "Sort key: created_at|sent_at|subject|sender|template|status; prefix '-' for descending (default: -created_at)"},
				}, nil),
			},
			scope: models.ScopeRead,
			run:   runListEmails,
		},
		{
			descriptor: toolDescriptor{
				Name:        toolGetEmail,
				Description: "Get one email by UUID (delivery status, recipients, subject, timestamps). Returns metadata only — message bodies are not exposed over MCP; fetch them through the REST API with the same key.",
				InputSchema: objectSchema(map[string]schemaProp{
					"id": {Type: schemaTypeString, Description: "Email UUID (the `uuid` of a list_emails item, or the `id` a send returned)"},
				}, []string{"id"}),
			},
			scope: models.ScopeRead,
			run:   runGetEmail,
		},
		{
			descriptor: toolDescriptor{
				Name:        toolSendEmail,
				Description: "Send one transactional email through the workspace's configured SMTP server: from, to, subject and an html and/or text body. Scheduling, templates, batch sends and attachments are not available over MCP — use the REST API for those.",
				InputSchema: objectSchema(map[string]schemaProp{
					"from":        {Type: schemaTypeString, Description: "Sender address; plain (hello@example.com) or RFC 5322 display-name form (Acme <hello@example.com>). Must be a verified domain of the workspace."},
					"to":          {Type: "array", Description: "Recipient addresses (plain or display-name form)", Items: &schemaItems{Type: schemaTypeString}},
					"subject":     {Type: schemaTypeString, Description: "Subject line"},
					"html":        {Type: schemaTypeString, Description: "HTML body (provide html and/or text)"},
					"text":        {Type: schemaTypeString, Description: "Plain-text body (provide html and/or text)"},
					"headers":     {Type: "object", Description: "Extra mail headers as name/value pairs"},
					"external_id": {Type: schemaTypeString, Description: "Caller-supplied correlation id stored on the message and searchable in the message history"},
				}, []string{"from", "to", "subject"}),
			},
			scope: models.ScopeSend,
			run:   runSendEmail,
		},
		{
			descriptor: toolDescriptor{
				Name:        toolListContacts,
				Description: "List contacts of the workspace the API key is bound to, optionally filtered by a free-text search over email address and name.",
				InputSchema: objectSchema(map[string]schemaProp{
					"page": {Type: schemaTypeInteger, Description: mcpPageDesc},
					"size": {Type: schemaTypeInteger, Description: mcpSizeDesc},
					"q":    {Type: schemaTypeString, Description: "Free-text search over email address and name"},
				}, nil),
			},
			scope: models.ScopeRead,
			run:   runListContacts,
		},
		{
			descriptor: toolDescriptor{
				Name:        toolGetContact,
				Description: "Get one contact by numeric ID: email address, name, send/fail counters and last-sent date.",
				InputSchema: objectSchema(map[string]schemaProp{
					"id": {Type: schemaTypeInteger, Description: "Contact ID (the `id` of a list_contacts item)"},
				}, []string{"id"}),
			},
			scope: models.ScopeRead,
			run:   runGetContact,
		},
		{
			descriptor: toolDescriptor{
				Name:        toolListWebhooks,
				Description: "List the webhook endpoints configured for the workspace the API key is bound to: URL, subscribed events and filters. Signing secrets are never returned.",
				InputSchema: objectSchema(map[string]schemaProp{
					"page": {Type: schemaTypeInteger, Description: mcpPageDesc},
					"size": {Type: schemaTypeInteger, Description: mcpSizeDesc},
				}, nil),
			},
			scope: models.ScopeRead,
			run:   runListWebhooks,
		},
	}
}

// objectSchema builds the object-typed input schema for a tool.
func objectSchema(properties map[string]schemaProp, required []string) *inputSchema {
	return &inputSchema{
		Type:       "object",
		Properties: properties,
		Required:   required,
	}
}

// ---- tool implementations ----

// pageArgs are the shared pagination arguments of the list tools.
type pageArgs struct {
	Page int `json:"page"`
	Size int `json:"size"`
}

// normalizePage mirrors the REST list pagination clamp (normalizePageParams):
// size outside 1..100 falls back to 20, negative pages read as 0.
func (a pageArgs) normalize() (page, size, offset int) {
	if a.Size <= 0 || a.Size > 100 {
		size = 20
	} else {
		size = a.Size
	}
	page = a.Page
	if page < 0 {
		page = 0
	}
	return page, size, page * size
}

// listResult is the uniform shape of the list tools' structured content.
type listResult[T any] struct {
	Items      []T   `json:"items"`
	Page       int   `json:"page"`
	Size       int   `json:"size"`
	Total      int64 `json:"total"`
	TotalPages int   `json:"total_pages"`
}

func totalPages(total int64, size int) int {
	if size <= 0 {
		return 0
	}
	return int((total + int64(size) - 1) / int64(size))
}

// decodeArgs unmarshals a tool's arguments object; absent arguments read as
// an empty object so argument-less tools need no special case.
func decodeArgs(args json.RawMessage, out any) error {
	if len(args) == 0 {
		return nil
	}
	if err := json.Unmarshal(args, out); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

// scopeFor returns the resource scope of the caller — the same workspace
// binding the REST handlers resolve from the API-key context (a scope without
// a workspace matches nothing, exactly as repositories.ApplyScope treats it).
func scopeFor(p Principal) repositories.ResourceScope {
	return repositories.ResourceScope{UserID: p.UserID, WorkspaceID: p.WorkspaceID}
}

// runListEmails lists emails workspace-scoped and paginated.
func runListEmails(_ context.Context, h *Handler, p Principal, args json.RawMessage) (any, error) {
	var a struct {
		pageArgs
		Q    string `json:"q"`
		Sort string `json:"sort"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	page, size, offset := a.normalize()

	emails, total, err := h.deps.Emails.FindByScopeFiltered(
		scopeFor(p), repositories.ParseSearchQuery(a.Q), a.Sort, size, offset)
	if err != nil {
		return nil, fmt.Errorf("failed to list emails: %w", err)
	}

	items := make([]emailSummary, 0, len(emails))
	for i := range emails {
		items = append(items, summarizeEmail(&emails[i]))
	}
	return listResult[emailSummary]{Items: items, Page: page, Size: size, Total: total, TotalPages: totalPages(total, size)}, nil
}

// runGetEmail fetches one email by UUID within the caller's workspace.
func runGetEmail(_ context.Context, h *Handler, p Principal, args json.RawMessage) (any, error) {
	var a struct {
		ID string `json:"id"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	if a.ID == "" {
		return nil, errors.New("id is required")
	}

	em, err := h.deps.Emails.FindByUUID(a.ID)
	if err != nil || !repositories.OwnsResource(scopeFor(p), em.UserID, em.WorkspaceID) {
		return nil, errors.New("email not found")
	}
	return summarizeEmail(em), nil
}

// runSendEmail sends one transactional email through the email service's send
// path — the same service the REST send endpoint calls, with the same caller
// attribution (user, API key, workspace binding).
func runSendEmail(ctx context.Context, h *Handler, p Principal, args json.RawMessage) (any, error) {
	var a sendEmailArgs
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	if err := a.validate(); err != nil {
		return nil, err
	}

	resp, err := h.deps.Sender.Send(ctx, p.UserID, p.APIKeyID, p.WorkspaceID, p.UserEmail, a.request())
	if err != nil {
		return nil, err
	}
	return sendResult{ID: resp.ID, Status: resp.Status}, nil
}

// runListContacts lists contacts workspace-scoped, paginated, free-text search.
func runListContacts(_ context.Context, h *Handler, p Principal, args json.RawMessage) (any, error) {
	var a struct {
		pageArgs
		Q string `json:"q"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	page, size, offset := a.normalize()

	contacts, total, err := h.deps.Contacts.FindByScope(scopeFor(p), a.Q, size, offset)
	if err != nil {
		return nil, fmt.Errorf("failed to list contacts: %w", err)
	}

	items := make([]contactSummary, 0, len(contacts))
	for i := range contacts {
		items = append(items, contactSummary{
			ID:         contacts[i].ID,
			Email:      contacts[i].Email,
			Name:       contacts[i].Name,
			SentCount:  contacts[i].SentCount,
			FailCount:  contacts[i].FailCount,
			LastSentAt: contacts[i].LastSentAt,
			CreatedAt:  contacts[i].CreatedAt,
		})
	}
	return listResult[contactSummary]{Items: items, Page: page, Size: size, Total: total, TotalPages: totalPages(total, size)}, nil
}

// runGetContact fetches one contact by ID within the caller's workspace.
func runGetContact(_ context.Context, h *Handler, p Principal, args json.RawMessage) (any, error) {
	var a struct {
		ID uint `json:"id"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	if a.ID == 0 {
		return nil, errors.New("id is required")
	}

	contact, err := h.deps.Contacts.FindByID(a.ID)
	if err != nil || !repositories.OwnsResource(scopeFor(p), contact.UserID, contact.WorkspaceID) {
		return nil, errors.New("contact not found")
	}
	return contactSummary{
		ID:         contact.ID,
		Email:      contact.Email,
		Name:       contact.Name,
		SentCount:  contact.SentCount,
		FailCount:  contact.FailCount,
		LastSentAt: contact.LastSentAt,
		CreatedAt:  contact.CreatedAt,
	}, nil
}

// runListWebhooks lists webhook endpoints workspace-scoped. The signing
// secret is deliberately not returned — the REST list exposes the model as
// stored, but a tool result summarizing credentials is an unnecessary leak.
func runListWebhooks(_ context.Context, h *Handler, p Principal, args json.RawMessage) (any, error) {
	var a pageArgs
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	page, size, offset := a.normalize()

	webhooks, total, err := h.deps.Webhooks.FindByScope(scopeFor(p), size, offset)
	if err != nil {
		return nil, fmt.Errorf("failed to list webhooks: %w", err)
	}

	items := make([]webhookSummary, 0, len(webhooks))
	for i := range webhooks {
		items = append(items, webhookSummary{
			ID:        webhooks[i].ID,
			URL:       webhooks[i].URL,
			Events:    []string(webhooks[i].Events),
			Filters:   []string(webhooks[i].Filters),
			CreatedAt: webhooks[i].CreatedAt,
		})
	}
	return listResult[webhookSummary]{Items: items, Page: page, Size: size, Total: total, TotalPages: totalPages(total, size)}, nil
}

// ---- result shapes ----

// emailSummary is the metadata view of an email exposed over MCP. HTML/text
// bodies are deliberately excluded (content-privacy parity with the REST
// default, which redacts them unless the deployment opts out).
type emailSummary struct {
	UUID         string             `json:"uuid"`
	ExternalID   string             `json:"external_id,omitempty"`
	Sender       string             `json:"sender"`
	Recipients   []string           `json:"recipients"`
	Subject      string             `json:"subject"`
	Template     string             `json:"template_name,omitempty"`
	Status       models.EmailStatus `json:"status"`
	ErrorMessage string             `json:"error_message,omitempty"`
	RetryCount   int                `json:"retry_count"`
	CreatedAt    time.Time          `json:"created_at"`
	SentAt       *time.Time         `json:"sent_at,omitempty"`
	ScheduledAt  *time.Time         `json:"scheduled_at,omitempty"`
}

func summarizeEmail(em *models.Email) emailSummary {
	recipients := []string(em.Recipients)
	if recipients == nil {
		recipients = []string{}
	}
	return emailSummary{
		UUID:         em.UUID,
		ExternalID:   em.ExternalID,
		Sender:       em.Sender,
		Recipients:   recipients,
		Subject:      em.Subject,
		Template:     em.TemplateName,
		Status:       em.Status,
		ErrorMessage: em.ErrorMessage,
		RetryCount:   em.RetryCount,
		CreatedAt:    em.CreatedAt,
		SentAt:       em.SentAt,
		ScheduledAt:  em.ScheduledAt,
	}
}

// contactSummary is the contact view exposed over MCP.
type contactSummary struct {
	ID         uint       `json:"id"`
	Email      string     `json:"email"`
	Name       string     `json:"name,omitempty"`
	SentCount  int64      `json:"sent_count"`
	FailCount  int64      `json:"fail_count"`
	LastSentAt *time.Time `json:"last_sent_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

// webhookSummary is the webhook-endpoint view exposed over MCP. It carries no
// signing secret.
type webhookSummary struct {
	ID        uint      `json:"id"`
	URL       string    `json:"url"`
	Events    []string  `json:"events"`
	Filters   []string  `json:"filters,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// sendResult mirrors email.SendResponse for the send tool.
type sendResult struct {
	ID     string             `json:"id"`
	Status models.EmailStatus `json:"status"`
}

// sendEmailArgs are the send tool's arguments — the REST send body reduced to
// what one transactional send needs (attachments, templates, scheduling and
// unsubscribe configuration stay REST-only).
type sendEmailArgs struct {
	From       string            `json:"from"`
	To         []string          `json:"to"`
	Subject    string            `json:"subject"`
	HTML       string            `json:"html"`
	Text       string            `json:"text"`
	Headers    map[string]string `json:"headers"`
	ExternalID string            `json:"external_id"`
}

func (a *sendEmailArgs) validate() error {
	if a.From == "" {
		return errors.New("from is required")
	}
	if len(a.To) == 0 {
		return errors.New("to must list at least one recipient")
	}
	for _, r := range a.To {
		if r == "" {
			return errors.New("to must not contain empty addresses")
		}
	}
	if a.Subject == "" {
		return errors.New("subject is required")
	}
	if a.HTML == "" && a.Text == "" {
		return errors.New("provide an html and/or text body")
	}
	return nil
}

// request maps the tool arguments onto the email service's send request.
func (a *sendEmailArgs) request() *email.SendRequest {
	return &email.SendRequest{
		From:       a.From,
		To:         a.To,
		Subject:    a.Subject,
		HTML:       a.HTML,
		Text:       a.Text,
		Headers:    a.Headers,
		ExternalID: a.ExternalID,
	}
}
