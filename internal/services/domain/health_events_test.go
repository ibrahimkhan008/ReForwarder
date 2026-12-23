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

package domain

import (
	"fmt"
	"testing"
	"time"

	"github.com/goposta/posta/internal/models"
)

// The health report's sending view distinguishes the SMTP-accept proxy (Sent)
// from the provider-event-sourced outcomes (Delivered/Bounced/Complained off
// the email_events timeline). These tests pin the report math and the advisory
// posture; the SQL source of the counts is pinned against a real postgres in
// TestGormSendingStatsSenderDomainSQL.

// Rates are computed from the provider-event count set: a delivered or
// complained event moves the reported numbers.
func TestHealthReportProviderEventRates(t *testing.T) {
	probe := &fakeStats{stats: SendingStats{Sent: 200, Delivered: 150, Bounced: 10, Complained: 4}}
	svc := newHealthTestService(probe)

	report, err := svc.Report(healthTestDomain(), 0)
	if err != nil {
		t.Fatalf("Report: %v", err)
	}

	s := report.Sending
	if s.Sent != 200 || s.Delivered != 150 || s.Bounced != 10 || s.Complained != 4 {
		t.Fatalf("event counts not carried: %+v", s)
	}
	if s.DeliveredRate < 74.9 || s.DeliveredRate > 75.1 {
		t.Errorf("delivered rate = %v, want 75 (150/200 provider-confirmed)", s.DeliveredRate)
	}
	if s.BounceRate < 4.9 || s.BounceRate > 5.1 {
		t.Errorf("bounce rate = %v, want 5", s.BounceRate)
	}
	if s.ComplaintRate < 1.9 || s.ComplaintRate > 2.1 {
		t.Errorf("complaint rate = %v, want 2", s.ComplaintRate)
	}

	// A provider-event row landing later (delivered 150→160, complained 4→8)
	// must move the reported numbers even though acceptance did not change.
	probe.stats = SendingStats{Sent: 200, Delivered: 160, Bounced: 10, Complained: 8}
	moved, err := svc.Report(healthTestDomain(), 0)
	if err != nil {
		t.Fatalf("Report after new events: %v", err)
	}
	if moved.Sending.DeliveredRate <= s.DeliveredRate {
		t.Errorf("a delivered event must raise the delivered rate: %v → %v", s.DeliveredRate, moved.Sending.DeliveredRate)
	}
	if moved.Sending.ComplaintRate <= s.ComplaintRate {
		t.Errorf("a complained event must raise the complaint rate: %v → %v", s.ComplaintRate, moved.Sending.ComplaintRate)
	}
}

// The health view is advisory: catastrophic sending health (100% bounce and
// complaint rates, every auth check failing) still yields a complete report
// — never an error, never a refusal, and the stored send-gate booleans are
// left untouched by a read.
func TestHealthReportAdvisoryOnWorstHealth(t *testing.T) {
	probe := &fakeStats{stats: SendingStats{Sent: 10, Delivered: 0, Bounced: 10, Complained: 10}}
	svc := newHealthTestService(probe)

	d := healthTestDomain()
	d.SPFVerified = false
	d.DKIMVerified = false
	d.DMARCVerified = false

	report, err := svc.Report(d, 0)
	if err != nil {
		t.Fatalf("worst-case health must not fail the report: %v", err)
	}
	if report.Sending.BounceRate != 100 || report.Sending.ComplaintRate != 100 {
		t.Errorf("100%% rates expected, got %+v", report.Sending)
	}
	for _, chk := range []CheckResult{report.SPF, report.DKIM, report.DMARC} {
		if chk.Verified || chk.Guidance == "" {
			t.Fatalf("failing check must be reported with guidance: %+v", chk)
		}
	}
	if report.DNSRecheck != nil {
		t.Errorf("nil db must omit the dns recheck section, got %+v", report.DNSRecheck)
	}
	// Advisory: a read mutates nothing the send gate (IsFullyVerified) reads.
	if d.OwnershipVerified != true || d.SPFVerified != false || d.DKIMVerified != false || d.DMARCVerified != false {
		t.Fatal("health read must not touch the stored verification booleans")
	}
}

// The persisted DNS re-verification verdict (the drift cron's last stored
// comparison) surfaces on the report; a domain with no stored verdict omits
// the section. Gated on TEST_DATABASE_DSN like the SQL probe above.
func TestHealthReportSurfacesDNSRecheck(t *testing.T) {
	db := healthProbeDB(t)
	if err := db.AutoMigrate(&models.Domain{}, &models.DNSPublicationState{}); err != nil {
		t.Skipf("skipping: cannot migrate test schema: %v", err)
	}

	domID := uint(time.Now().UnixNano()%1_000_000) + 2_000_000
	defer func() {
		db.Exec(`DELETE FROM dns_publication_states WHERE domain_id = ?`, domID)
		db.Exec(`DELETE FROM domains WHERE id = ?`, domID)
	}()

	// The state row references its domain; seed the domain first so the seed
	// satisfies the foreign key whether or not the migration created one.
	if err := db.Create(&models.Domain{
		ID:                domID,
		UserID:            1,
		Domain:            fmt.Sprintf("recheck-%d.invalid", domID),
		VerificationToken: "posta-verification-token",
	}).Error; err != nil {
		t.Skipf("skipping: cannot seed domain row: %v", err)
	}
	checked := time.Date(2026, 12, 20, 8, 30, 0, 0, time.UTC)
	if err := db.Create(&models.DNSPublicationState{
		UserID:           1,
		DomainID:         domID,
		DriftStatus:      models.DNSDriftFound,
		DriftDetail:      `[{"kind":"missing","record":"TXT example.com"},{"kind":"changed","record":"CNAME posta._domainkey.example.com"}]`,
		LastDriftCheckAt: &checked,
	}).Error; err != nil {
		t.Skipf("skipping: cannot seed publication state: %v", err)
	}

	svc := NewHealthService(db, nil)
	svc.now = func() time.Time { return time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC) }
	probe := &fakeStats{stats: SendingStats{Sent: 1}}
	svc.SetStats(probe)

	d := healthTestDomain()
	d.ID = domID
	report, err := svc.Report(d, 0)
	if err != nil {
		t.Fatalf("Report: %v", err)
	}
	rc := report.DNSRecheck
	if rc == nil {
		t.Fatal("stored drift verdict must surface on the health report")
	}
	if rc.Status != models.DNSDriftFound {
		t.Errorf("status = %q, want %q", rc.Status, models.DNSDriftFound)
	}
	if rc.LastCheckedAt == nil || !rc.LastCheckedAt.Equal(checked) {
		t.Errorf("last_checked_at = %v, want %v", rc.LastCheckedAt, checked)
	}
	if rc.FindingCount != 2 {
		t.Errorf("finding_count = %d, want 2", rc.FindingCount)
	}

	// A domain with no stored verdict (never published through the automation
	// layer) simply omits the section.
	d2 := healthTestDomain()
	d2.ID = domID + 1
	report2, err := svc.Report(d2, 0)
	if err != nil {
		t.Fatalf("Report(no state): %v", err)
	}
	if report2.DNSRecheck != nil {
		t.Errorf("missing verdict must omit the section, got %+v", report2.DNSRecheck)
	}
}
