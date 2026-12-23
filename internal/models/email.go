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

package models

import (
	"time"

	"github.com/lib/pq"
)

type EmailStatus string

const (
	EmailStatusPending    EmailStatus = "pending"
	EmailStatusQueued     EmailStatus = "queued"
	EmailStatusProcessing EmailStatus = "processing"
	EmailStatusSent       EmailStatus = "sent"
	EmailStatusFailed     EmailStatus = "failed"
	EmailStatusSuppressed EmailStatus = "suppressed"
	EmailStatusScheduled  EmailStatus = "scheduled"
	EmailStatusCancelled  EmailStatus = "cancelled"
)

// EmailProvenanceSystemForward stamps a transactional Email row that the
// inbound forwarding executor enqueued as a system message (OB-2, ADR-002
// decision 2). Forwarding is not a marketing-send path: consent and
// suppression layers are never consulted for system forwards.
const EmailProvenanceSystemForward = "system_forward"

// EmailProvenanceMailCompose stamps a transactional Email row that the webmail
// compose seam enqueued (OB-5, ADR-005 decision 2): the outbound twin of a
// message stored in the composer's Sent folder. Compose is not a
// marketing-send path either — suppression/unsubscribe layers are not
// consulted — but the sender domain must be verified (ADR-001 non-negotiable).
const EmailProvenanceMailCompose = "mail-compose"

// EmailProvenanceSystemDSN stamps a transactional Email row holding an
// RFC 3464 delivery-status notification this system generated for a
// locally-originated message that permanently failed (SF-10). The row carries
// the complete multipart/report message in TextBody — the worker sends it
// verbatim with a null reverse path, which is also the double-bounce stop
// (an undeliverable DSN cannot bounce again).
const EmailProvenanceSystemDSN = "system_dsn"

// EmailProvenanceSystemARF stamps a transactional Email row holding an
// RFC 5965/6591 auth-failure feedback report this system generated for a
// received message that failed DKIM/SPF authentication (SF-26). The row
// carries the complete multipart/report message in TextBody — the worker
// sends it verbatim with a null reverse path (the double-bounce stop), the
// same relay semantics as the system_dsn rows.
const EmailProvenanceSystemARF = "system_arf"

// IsSystemNotification reports whether the provenance marks a system-
// generated notification row (a DSN or an ARF feedback report): such rows
// relay verbatim with a null reverse path and are never themselves the
// subject of another notification.
func IsSystemNotification(provenance string) bool {
	return provenance == EmailProvenanceSystemDSN || provenance == EmailProvenanceSystemARF
}

type Email struct {
	ID          uint   `json:"id" gorm:"primaryKey"`
	UUID        string `json:"uuid" gorm:"type:uuid;default:gen_random_uuid();uniqueIndex;not null"`
	ExternalID  string `json:"external_id,omitempty" gorm:"size:120;index"`
	UserID      uint   `json:"user_id" gorm:"index;not null"`
	WorkspaceID *uint  `json:"workspace_id,omitempty" gorm:"index;index:idx_emails_workspace_idempotency"`
	APIKeyID    *uint  `json:"api_key_id" gorm:"index"`
	// IdempotencyKey is the caller-supplied dedup key (GAP-05, INF-031,
	// additive nullable column): a repeated send carrying the same key in the
	// same workspace replays the first email instead of creating a duplicate.
	// The per-workspace unique index (idx_emails_workspace_idempotency, also
	// created by the 2026-12-23 emails-idempotency upgrade step) makes two
	// concurrent same-key sends unable to both insert; Postgres unique indexes
	// treat NULLs as distinct, so keyless rows — and rows without a workspace —
	// never conflict. Set only from the API's Idempotency-Key header by the
	// send handler; nil = not requested, the pre-GAP-05 behavior.
	IdempotencyKey  *string        `json:"idempotency_key,omitempty" gorm:"size:255;index:idx_emails_workspace_idempotency,unique"`
	Sender          string         `json:"sender" gorm:"not null"`
	Recipients      pq.StringArray `json:"recipients" gorm:"type:text[];not null"`
	Subject         string         `json:"subject" gorm:"not null"`
	TemplateName    string         `json:"template_name,omitempty"`
	HTMLBody        string         `json:"html_body"`
	TextBody        string         `json:"text_body"`
	AttachmentsJSON string         `json:"attachments_json,omitempty" gorm:"type:text"`
	HeadersJSON     string         `json:"headers_json,omitempty" gorm:"type:text"`
	// TemplateData holds the render data of the template as a JSON object
	// string. The default keeps Create-safe behavior: gorm omits the zero
	// value, and jsonb rejects ''.
	TemplateData          string `json:"template_data,omitempty" gorm:"type:jsonb;not null;default:'{}'"`
	ListUnsubscribeURL    string `json:"list_unsubscribe_url,omitempty" gorm:"type:text"`
	ListUnsubscribeMailto string `json:"list_unsubscribe_mailto,omitempty" gorm:"type:text"`
	ListUnsubscribePost   bool   `json:"list_unsubscribe_post,omitempty"`
	UnsubscribeListID     *uint  `json:"unsubscribe_list_id,omitempty" gorm:"index"`
	AutomationID          *uint  `json:"automation_id,omitempty" gorm:"index"`
	// Provenance stamps system-generated messages (OB-2, ADR-002 decision 2):
	// "system_forward" marks the re-send copy a forwarding executor enqueued
	// from a routed inbound message. Empty = a tenant/API-originated message.
	// Additive column; the constant lives below.
	Provenance   string      `json:"provenance,omitempty" gorm:"size:32;index;default:''"`
	Status       EmailStatus `json:"status" gorm:"default:pending;not null"`
	ErrorMessage string      `json:"error_message"`
	RetryCount   int         `json:"retry_count" gorm:"default:0;not null"`
	CreatedAt    time.Time   `json:"created_at"`
	UpdatedAt    time.Time   `json:"updated_at"`
	SentAt       *time.Time  `json:"sent_at"`
	ScheduledAt  *time.Time  `json:"scheduled_at"`
	Provider     string      `json:"provider,omitempty" gorm:"index;size:32"`

	// ExpiresAt is the message's queue expiry deadline (SF-08, additive
	// column): the expiry sweep marks still-undelivered rows
	// (pending/queued/scheduled) failed once the deadline passes. Nil means
	// no TTL was requested for the message — the pre-SF-08 behavior.
	ExpiresAt *time.Time `json:"expires_at,omitempty" gorm:"index"`

	// DeliverBySeconds is the RFC 2852 DELIVERBY provenance (SF-09, additive
	// column): the by-time in seconds when the deadline above came from the
	// SMTP DELIVERBY parameter carried at the MSA/relay receivers, 0 when the
	// deadline came from the API/settings TTL. The expiry event carries it as
	// DSN-style metadata. The by-mode (N/R) is not stored: the queue enforces
	// the deadline identically for both modes (failure at the deadline), and
	// mode-differentiated success notifications are not implemented.
	DeliverBySeconds int `json:"deliver_by_seconds,omitempty" gorm:"default:0;not null"`

	// SRSReturnPath is the SF-12 sender-rewrite envelope sender (the ADR-001
	// amendment, additive column): the SRS-encoded MAIL FROM for a forwarded
	// copy — the address on the forwarder domain carrying the original
	// inbound message's identity, HMAC-signed with the bounce secret. The
	// delivery seam prefers it over the VERP computation for forwarded mail;
	// the bounce ingestion decodes it for the RFC 3464 match-back. Empty on
	// every non-forwarded row.
	SRSReturnPath string `json:"srs_return_path,omitempty" gorm:"size:255;index"`

	// RequireTLS is the RFC 8689 REQUIRETLS requirement (SF-02, additive
	// column): set at the MSA when the submitting client carried the
	// REQUIRETLS MAIL FROM parameter. A REQUIRETLS-marked message is never
	// delivered over a plaintext hop: the direct session runner refuses a
	// next hop that does not offer STARTTLS (transient, so the MX loop tries
	// the next host or defers), the REQUIRETLS parameter propagates on the
	// outbound MAIL FROM when the next hop advertises the extension, and a
	// relay hop configured without TLS refuses the send.
	RequireTLS bool `json:"require_tls,omitempty" gorm:"default:false;not null"`

	// Write-once lifecycle timestamps: denormalized from the message-history
	// event timeline and set only the first time the state is reached, so the
	// logs list can filter and sort without joining email_events.
	DeliveredAt    *time.Time `json:"delivered_at,omitempty"`
	OpenedAt       *time.Time `json:"opened_at,omitempty"`
	ClickedAt      *time.Time `json:"clicked_at,omitempty"`
	BouncedAt      *time.Time `json:"bounced_at,omitempty"`
	ComplainedAt   *time.Time `json:"complained_at,omitempty"`
	UnsubscribedAt *time.Time `json:"unsubscribed_at,omitempty"`

	SMTPHostname string `json:"smtp_hostname,omitempty"`

	User   User   `json:"-" gorm:"foreignKey:UserID"`
	APIKey APIKey `json:"-" gorm:"foreignKey:APIKeyID;constraint:OnDelete:SET NULL"`

	APIKeyName string `json:"api_key_name,omitempty" gorm:"-"`
}

// Attachment represents a file attachment in an email.
type Attachment struct {
	Filename    string `json:"filename"`
	Content     string `json:"content,omitempty"`
	ContentType string `json:"content_type"`
	// StorageKey is set when the attachment content is stored in blob storage
	// (S3 or filesystem). When present, Content may be empty and the actual
	// bytes should be fetched from the blob store using this key.
	StorageKey string `json:"storage_key,omitempty"`
}
