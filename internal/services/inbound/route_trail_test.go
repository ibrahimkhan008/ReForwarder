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

package inbound

import (
	"database/sql/driver"
	"strings"
	"testing"

	"github.com/goposta/posta/internal/models"
)

// RF-F040 acceptance: the routing decision rides on the durable inbound row
// (route_id + route_action) — the trail the review/export surfaces read.
// These tests pin the stamp for each match kind (exact alias, catch-all,
// sub-address base) and the explicit unknown-recipient reject record, reading
// the persisted fake-table rows directly, so a refactor that drops the stamp
// fails here rather than silently.

// trailRow returns the single persisted inbound row of the fixture.
func trailRow(t *testing.T, f *raFixture) map[string]driver.Value {
	t.Helper()
	rows := f.state.rows(t, "inbound_emails")
	if len(rows) != 1 {
		t.Fatalf("want exactly 1 persisted inbound row, got %d", len(rows))
	}
	return rows[0]
}

// The persisted record of an EXACT (alias) match carries the matched rule's
// ID and action.
func TestTrailStampsExactAliasMatch(t *testing.T) {
	f := raNewFixture(t, route(12, "user@routed.test", models.InboundRouteActionDeliver, 10, true))

	rec, err := f.raIngestRaw(t, "user@routed.test")
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if rec.Status != models.InboundStatusReceived {
		t.Fatalf("status = %q, want received", rec.Status)
	}
	row := trailRow(t, f)
	if row["route_id"] != int64(12) {
		t.Fatalf("persisted route_id = %v (%T), want 12", row["route_id"], row["route_id"])
	}
	if row["route_action"] != string(models.InboundRouteActionDeliver) {
		t.Fatalf("persisted route_action = %v, want deliver", row["route_action"])
	}
}

// The persisted record of a CATCH-ALL fallback match carries the catch-all
// rule's ID and action.
func TestTrailStampsCatchAllMatch(t *testing.T) {
	f := raNewFixture(t, route(21, "@routed.test", models.InboundRouteActionQuarantine, 100, true))

	rec, err := f.raIngestRaw(t, "anyone@routed.test")
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if rec.Status != models.InboundStatusQuarantined {
		t.Fatalf("status = %q, want quarantined (the catch-all's action)", rec.Status)
	}
	row := trailRow(t, f)
	if row["route_id"] != int64(21) {
		t.Fatalf("persisted route_id = %v, want 21", row["route_id"])
	}
	if row["route_action"] != string(models.InboundRouteActionQuarantine) {
		t.Fatalf("persisted route_action = %v, want quarantine", row["route_action"])
	}
}

// A sub-address recipient falls back to its base address's route and the
// persisted record is stamped with that rule.
func TestTrailStampsSubAddressBaseMatch(t *testing.T) {
	f := raNewFixture(t, route(33, "user@routed.test", models.InboundRouteActionWebhook, 10, true))
	f.state.setRouteTarget(33, "email.inbound")

	rec, err := f.raIngestRaw(t, "user+shop@routed.test")
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if rec.RouteID == nil || *rec.RouteID != 33 {
		t.Fatalf("in-memory route stamp = %v, want 33 (the base address's rule)", rec.RouteID)
	}
	row := trailRow(t, f)
	if row["route_id"] != int64(33) {
		t.Fatalf("persisted route_id = %v, want 33", row["route_id"])
	}
	if row["route_action"] != string(models.InboundRouteActionWebhook) {
		t.Fatalf("persisted route_action = %v, want webhook", row["route_action"])
	}
}

// A recipient matching no enabled rule and no catch-all is the explicit
// default-reject: the durable record is the REJECTED trail with the reason —
// no route stamp, never a silent accept.
func TestTrailRecordsExplicitUnknownUserReject(t *testing.T) {
	f := raNewFixture(t, route(44, "known@routed.test", models.InboundRouteActionDeliver, 10, true))

	if _, err := f.raIngestRaw(t, "nobody@routed.test"); err == nil || !strings.Contains(err.Error(), "no inbound route") {
		t.Fatalf("ingest err = %v, want the explicit no-route rejection", err)
	}
	row := trailRow(t, f)
	if row["status"] != string(models.InboundStatusRejected) {
		t.Fatalf("persisted status = %v, want rejected", row["status"])
	}
	if msg, _ := row["error_message"].(string); !strings.Contains(msg, "no matching inbound route") {
		t.Fatalf("persisted trail reason = %q", msg)
	}
	// The rejected record carries no route stamp: nothing matched.
	if rid, _ := row["route_id"].(int64); rid != 0 {
		t.Fatalf("rejected record route_id = %v, want no stamp", row["route_id"])
	}
	if action, _ := row["route_action"].(string); action != "" {
		t.Fatalf("rejected record route_action = %q, want empty", action)
	}
}
