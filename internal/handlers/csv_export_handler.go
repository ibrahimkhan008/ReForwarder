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
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program. If not, see <https://www.gnu.org/licenses/>.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package handlers

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/audit"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
)

// GAP-27 CSV exports: subscribers, subscriber-list members, segment members
// and the message history. One streamed CSV mechanism shared by all four —
// the same headers, cap, batching and in-band truncation marker as the audit
// log exporter (ExportAudit) — so there is still exactly one CSV idiom per
// codebase. Exports are read-only and follow the authorization of the list
// endpoints they mirror: the workspace scope decides what leaves, no editor
// role required.

// csvExportMaxRows caps one CSV export — the same bound as the audit log's
// auditExportMaxRows. The stream never buffers the whole result set (rows are
// read in csvExportReadBatch-sized pages), so the cap exists to bound query
// time and download size, not memory.
const csvExportMaxRows = 100000

// csvExportFlushEvery streams the export in batches so the response starts
// moving before the whole body is rendered (same cadence as the audit export).
const csvExportFlushEvery = 500

// csvExportReadBatch is the page size of the export's read loop: one filter
// query per batch, memory bounded by the batch rather than the cap.
const csvExportReadBatch = 1000

// csvColumnEmail is the email column's name shared by the CSV export header
// rows and the CSV import's column mapping.
const csvColumnEmail = "email"

// csvColumnName is the name column's name shared by the CSV export header
// rows and the CSV import's column mapping.
const csvColumnName = "name"

// csvColumnCreatedAt is the created_at column's name shared by the CSV
// export header rows.
const csvColumnCreatedAt = "created_at"

// CSVExportHandler streams the workspace CSV exports (GAP-27).
type CSVExportHandler struct {
	subscriberRepo *repositories.SubscriberRepository
	listRepo       *repositories.SubscriberListRepository
	segmentRepo    *repositories.SegmentRepository
	emailRepo      *repositories.EmailRepository
	audit          *audit.Logger
}

func NewCSVExportHandler(
	subscriberRepo *repositories.SubscriberRepository,
	listRepo *repositories.SubscriberListRepository,
	segmentRepo *repositories.SegmentRepository,
	emailRepo *repositories.EmailRepository,
) *CSVExportHandler {
	return &CSVExportHandler{
		subscriberRepo: subscriberRepo,
		listRepo:       listRepo,
		segmentRepo:    segmentRepo,
		emailRepo:      emailRepo,
	}
}

// SetAuditLogger wires the audit trail the exports are recorded on. Nil (the
// default) leaves the exports unlogged rather than pretending they were.
func (h *CSVExportHandler) SetAuditLogger(l *audit.Logger) { h.audit = l }

func (h *CSVExportHandler) logAudit(c *okapi.Context, action, message string, metadata map[string]any) {
	if h.audit != nil {
		h.audit.LogCtx(c, action, message, metadata)
	}
}

// csvExportSpec describes one streamed export: the download's filename prefix,
// the header row, and the paged row provider. maxRows and flushEvery default
// to the shared constants when unset, so tests can shrink them.
type csvExportSpec struct {
	filePrefix string
	header     []string
	// page returns the rows at the given offset (at most limit of them) as
	// ready-to-write CSV fields.
	page func(offset, limit int) ([][]string, error)
	// auditAction/auditMessage name the audit event recorded after a complete
	// stream; empty skips the event.
	auditAction  string
	auditMessage string
	maxRows      int
	flushEvery   int
}

// writeCSVMarker appends a padded in-band marker row — the way the audit
// export reports a truncation cap in-band (ExportAudit). The first column
// carries the marker, the second the reason, and the row is padded to the
// header width so column-aware parsers stay aligned.
func writeCSVMarker(csvw *csv.Writer, header []string, marker, message string) {
	row := make([]string, len(header))
	row[0] = marker
	if len(row) > 1 {
		row[1] = message
	}
	_ = csvw.Write(row)
}

// streamCSVExport runs one export against the response stream, mirroring
// ExportAudit: text/csv with a filename-bearing Content-Disposition, flushed
// batches, and a 100k row cap reported in-band. The first page is read before
// the first byte so a failing query is still a JSON error; a failure after the
// body has begun can only be reported in-band (the status line is already
// committed), so the stream stops with an export.error marker row.
func (h *CSVExportHandler) streamCSVExport(c *okapi.Context, spec csvExportSpec) error {
	maxRows := spec.maxRows
	if maxRows <= 0 {
		maxRows = csvExportMaxRows
	}
	flushEvery := spec.flushEvery
	if flushEvery <= 0 {
		flushEvery = csvExportFlushEvery
	}

	firstLimit := csvExportReadBatch
	if maxRows < firstLimit {
		firstLimit = maxRows
	}
	first, err := spec.page(0, firstLimit)
	if err != nil {
		return c.AbortInternalServerError("failed to export " + spec.filePrefix)
	}

	w := c.ResponseWriter()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf("attachment; filename=\"%s-%s.csv\"", spec.filePrefix, time.Now().UTC().Format("20060102")))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)

	csvw := csv.NewWriter(w)
	_ = csvw.Write(spec.header)

	flusher, canFlush := w.(http.Flusher)
	flush := func() {
		csvw.Flush()
		if canFlush {
			flusher.Flush()
		}
	}

	written := 0
	truncated := false
	offset := 0
	requested := firstLimit
	page := first
	for {
		for _, row := range page {
			_ = csvw.Write(row)
			written++
			if written%flushEvery == 0 {
				flush()
			}
		}
		flush()

		if len(page) < requested {
			break // the page came back short: the source is exhausted
		}
		offset += len(page)
		if written >= maxRows {
			truncated = true
			break
		}

		limit := csvExportReadBatch
		if remaining := maxRows - written; remaining < limit {
			limit = remaining
		}
		page, err = spec.page(offset, limit)
		if err != nil {
			writeCSVMarker(csvw, spec.header, "export.error", "export stopped after a read failure")
			flush()
			return nil
		}
		requested = limit
	}
	if truncated {
		writeCSVMarker(csvw, spec.header, "export.truncated",
			fmt.Sprintf("export stopped at the %d row cap", maxRows))
	}
	flush()

	if spec.auditAction != "" {
		h.logAudit(c, spec.auditAction, spec.auditMessage, map[string]any{"rows": written})
	}
	return nil
}

// ---------- Subscribers ----------

// subscriberCSVHeader is the subscriber export's column set. The tags feature
// (RF-F076, GAP-29) pairs with this export — its CSV columns land with that
// feature, not as a permanent empty placeholder here.
var subscriberCSVHeader = []string{
	"id", csvColumnEmail, csvColumnName, "status", "custom_fields", "timezone", "language",
	"subscribed_at", "unsubscribed_at", csvColumnCreatedAt,
}

// subscriberCSVRow renders one subscriber's export row. custom_fields travels
// as its stored JSON so re-imports round-trip; commas, quotes and newlines in
// values are the csv writer's quoting problem, not the mapping's.
func subscriberCSVRow(s models.Subscriber) []string {
	customFields := ""
	if s.CustomFields != nil {
		if b, err := json.Marshal(s.CustomFields); err == nil {
			customFields = string(b)
		}
	}
	subscribedAt, unsubscribedAt := "", ""
	if s.SubscribedAt != nil {
		subscribedAt = s.SubscribedAt.UTC().Format(time.RFC3339Nano)
	}
	if s.UnsubscribedAt != nil {
		unsubscribedAt = s.UnsubscribedAt.UTC().Format(time.RFC3339Nano)
	}
	return []string{
		strconv.FormatUint(uint64(s.ID), 10),
		s.Email,
		s.Name,
		string(s.Status),
		customFields,
		s.Timezone,
		s.Language,
		subscribedAt,
		unsubscribedAt,
		s.CreatedAt.UTC().Format(time.RFC3339Nano),
	}
}

// ExportSubscribers streams the workspace's subscribers as CSV, matching the
// subscriber list's search and status filters row for row (same query, same
// newest-first order).
func (h *CSVExportHandler) ExportSubscribers(c *okapi.Context) error {
	q := c.Request().URL.Query()
	scope := getScope(c)
	search := strings.TrimSpace(q.Get("search"))
	status := strings.TrimSpace(q.Get("status"))

	spec := csvExportSpec{
		filePrefix:   "subscribers",
		header:       subscriberCSVHeader,
		auditAction:  "subscribers.exported",
		auditMessage: "Subscriber CSV export streamed",
		page: func(offset, limit int) ([][]string, error) {
			items, _, err := h.subscriberRepo.FindByScope(scope, search, status, limit, offset)
			if err != nil {
				return nil, err
			}
			rows := make([][]string, 0, len(items))
			for _, s := range items {
				rows = append(rows, subscriberCSVRow(s))
			}
			return rows, nil
		},
	}
	return h.streamCSVExport(c, spec)
}

// ---------- Subscriber list members ----------

// listMemberCSVHeader exports a list's current memberships: the member view's
// columns — the member_status is the membership's own consent state, distinct
// from the subscriber's global status.
var listMemberCSVHeader = []string{
	"id", csvColumnEmail, csvColumnName, "member_status", "subscriber_status",
	"subscribed_at", csvColumnCreatedAt,
}

func listMemberCSVRow(m models.SubscriberWithMemberStatus) []string {
	subscribedAt := ""
	if m.SubscribedAt != nil {
		subscribedAt = m.SubscribedAt.UTC().Format(time.RFC3339Nano)
	}
	return []string{
		strconv.FormatUint(uint64(m.ID), 10),
		m.Email,
		m.Name,
		string(m.MemberStatus),
		string(m.Status),
		subscribedAt,
		m.CreatedAt.UTC().Format(time.RFC3339Nano),
	}
}

// ExportSubscriberList streams one list's member rows as CSV. The list must
// belong to the caller's workspace — the check runs before the first byte so
// a foreign id is still a JSON 404.
func (h *CSVExportHandler) ExportSubscriberList(c *okapi.Context, req *GetByIDRequest) error {
	list, err := h.listRepo.FindByID(uint(req.ID))
	if err != nil || !ownsResource(c, list.UserID, list.WorkspaceID) {
		return c.AbortNotFound("subscriber list not found")
	}

	spec := csvExportSpec{
		filePrefix:   fmt.Sprintf("subscriber-list-%d", list.ID),
		header:       listMemberCSVHeader,
		auditAction:  "subscriber_list.exported",
		auditMessage: "Subscriber list CSV export streamed: " + list.Name,
		page: func(offset, limit int) ([][]string, error) {
			members, _, err := h.listRepo.ListMembersWithStatus(list.ID, limit, offset)
			if err != nil {
				return nil, err
			}
			rows := make([][]string, 0, len(members))
			for _, m := range members {
				rows = append(rows, listMemberCSVRow(m))
			}
			return rows, nil
		},
	}
	return h.streamCSVExport(c, spec)
}

// ---------- Segment members ----------

// ExportSegment streams the members of a saved segment as CSV, resolving the
// audience through the same guarded condition evaluator the segment contacts
// endpoint uses — the export matches the segment definition row for row.
func (h *CSVExportHandler) ExportSegment(c *okapi.Context, req *GetByIDRequest) error {
	segment, err := h.segmentRepo.FindByID(uint(req.ID))
	if err != nil || !ownsResource(c, segment.UserID, segment.WorkspaceID) {
		return c.AbortNotFound("segment not found")
	}
	scope := getScope(c)

	spec := csvExportSpec{
		filePrefix:   fmt.Sprintf("segment-%d", segment.ID),
		header:       subscriberCSVHeader,
		auditAction:  "segment.exported",
		auditMessage: "Segment CSV export streamed: " + segment.Name,
		page: func(offset, limit int) ([][]string, error) {
			items, _, err := h.segmentRepo.FindSubscribersByCondition(scope, segment.Condition, limit, offset)
			if err != nil {
				return nil, err
			}
			rows := make([][]string, 0, len(items))
			for _, s := range items {
				rows = append(rows, subscriberCSVRow(s))
			}
			return rows, nil
		},
	}
	return h.streamCSVExport(c, spec)
}

// ---------- Message history ----------

// messageCSVHeader is the message-history export's column set: the slim
// message-history list's metadata, no bodies — content never leaves the
// server through an export (the content visibility gate stays in force for
// the dedicated content endpoint).
var messageCSVHeader = []string{
	"uuid", "external_id", "sender", "recipients", "subject", "status",
	"template_name", "provider", "smtp_hostname", "error", "list_id",
	csvColumnCreatedAt, "scheduled_at", "sent_at", "delivered_at", "opened_at",
	"clicked_at", "bounced_at", "complained_at", "unsubscribed_at",
}

// messageCSVRow renders one message's export row. recipients is the full
// address list joined with ", " — lossless, unlike the list row's first-
// recipient-only display. Timestamps use RFC3339; absent ones stay empty.
func messageCSVRow(em models.Email) []string {
	timeCol := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.UTC().Format(time.RFC3339Nano)
	}
	listID := ""
	if em.UnsubscribeListID != nil {
		listID = strconv.FormatUint(uint64(*em.UnsubscribeListID), 10)
	}
	return []string{
		em.UUID,
		em.ExternalID,
		em.Sender,
		strings.Join(em.Recipients, ", "),
		em.Subject,
		string(em.Status),
		em.TemplateName,
		em.Provider,
		em.SMTPHostname,
		em.ErrorMessage,
		listID,
		timeCol(&em.CreatedAt),
		timeCol(em.ScheduledAt),
		timeCol(em.SentAt),
		timeCol(em.DeliveredAt),
		timeCol(em.OpenedAt),
		timeCol(em.ClickedAt),
		timeCol(em.BouncedAt),
		timeCol(em.ComplainedAt),
		timeCol(em.UnsubscribedAt),
	}
}

// ExportMessages streams the workspace message history as CSV with the same
// filters and authorization as the message-history list (status is repeatable
// and non-exclusive; from/to bound the created_at window). This is the
// message-history scope of GAP-27's "analytics/message history" export: full
// analytics aggregates stay behind the analytics endpoints.
func (h *CSVExportHandler) ExportMessages(c *okapi.Context) error {
	q := c.Request().URL.Query()

	if channel := q.Get("channel"); channel != "" && !strings.EqualFold(channel, "email") {
		return c.AbortBadRequest("unsupported channel: this platform sends email only")
	}
	listID, err := parseOptionalID(c, "list_id", q.Get("list_id"))
	if err != nil {
		return err
	}
	blockID, err := parseOptionalID(c, "block_id", q.Get("block_id"))
	if err != nil {
		return err
	}
	broadcastID, err := parseOptionalID(c, "broadcast_id", q.Get("broadcast_id"))
	if err != nil {
		return err
	}
	after, ok := parseAuditTime(q.Get("from"), false)
	if !ok {
		return c.AbortBadRequest("invalid from: expected RFC3339 or YYYY-MM-DD")
	}
	before, ok := parseAuditTime(q.Get("to"), true)
	if !ok {
		return c.AbortBadRequest("invalid to: expected RFC3339 or YYYY-MM-DD")
	}

	filter := repositories.EmailFilter{
		StatusFlags: q["status"],
		Recipient:   q.Get("contact"),
		ExternalID:  q.Get("external_id"),
		Template:    q.Get("template_id"),
		MessageUUID: q.Get("message_id"),
		ListID:      listID,
		BlockID:     blockID,
		BroadcastID: broadcastID,
		After:       after,
		Before:      before,
	}
	scope := getScope(c)

	spec := csvExportSpec{
		filePrefix:   "messages",
		header:       messageCSVHeader,
		auditAction:  "messages.exported",
		auditMessage: "Message history CSV export streamed",
		page: func(offset, limit int) ([][]string, error) {
			items, _, err := h.emailRepo.ListMessagesForExport(scope, filter, limit, offset)
			if err != nil {
				return nil, err
			}
			rows := make([][]string, 0, len(items))
			for _, em := range items {
				rows = append(rows, messageCSVRow(em))
			}
			return rows, nil
		},
	}
	return h.streamCSVExport(c, spec)
}
