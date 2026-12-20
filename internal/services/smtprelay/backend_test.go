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

package smtprelay

import (
	"errors"
	"testing"
	"time"

	"github.com/emersion/go-smtp"
	"github.com/goposta/posta/internal/models"
	"github.com/lib/pq"
)

func TestMapSendError(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantNil  bool
		wantCode int
	}{
		{name: "nil error accepted", err: nil, wantNil: true},
		{name: "rate limit", err: errors.New("rate_limit: too many requests"), wantCode: 452},
		{name: "domain verification", err: errors.New("domain_verification: sender domain not verified"), wantCode: 550},
		{name: "other error", err: errors.New("boom"), wantCode: 451},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mapSendError(tt.err, "127.0.0.1:1234")
			if tt.wantNil {
				if got != nil {
					t.Fatalf("expected nil error, got %v", got)
				}
				return
			}
			smtpErr, ok := got.(*smtp.SMTPError)
			if !ok {
				t.Fatalf("expected *smtp.SMTPError, got %T", got)
			}
			if smtpErr.Code != tt.wantCode {
				t.Fatalf("expected code %d, got %d", tt.wantCode, smtpErr.Code)
			}
		})
	}
}

// ---------- SF-09: DELIVERBY capture on the relay session ----------

// newRelaySession builds a relay session with an authenticated credential and
// no guard (MarkCommand is nil-safe): the unit under test is the BY state
// machine, not the security guard.
func newRelaySession() *session {
	return &session{credential: &models.SMTPCredential{UserID: 7, WorkspaceID: 3}}
}

// The by-time rides RCPT TO: accepted values are captured, multiple
// recipients with different by-times resolve to the strictest (shortest).
func TestRelaySessionDeliverByCapturedStrictest(t *testing.T) {
	s := newRelaySession()
	if err := s.Rcpt("a@example.net", &smtp.RcptOptions{
		DeliverBy: &smtp.DeliverByOptions{Time: 120 * time.Second, Mode: smtp.DeliverByReturn},
	}); err != nil {
		t.Fatalf("RCPT with BY=120: %v", err)
	}
	if err := s.Rcpt("b@example.net", &smtp.RcptOptions{
		DeliverBy: &smtp.DeliverByOptions{Time: 60 * time.Second, Mode: smtp.DeliverByNotify},
	}); err != nil {
		t.Fatalf("RCPT with BY=60: %v", err)
	}
	if s.deliverBy != 60*time.Second {
		t.Fatalf("deliverBy = %s, want 60s (the strictest by-time)", s.deliverBy)
	}
	if len(s.to) != 2 {
		t.Fatalf("recipients = %v, want both captured", s.to)
	}

	// A plain recipient after a BY one leaves the captured by-time alone.
	if err := s.Rcpt("c@example.net", nil); err != nil {
		t.Fatalf("plain RCPT: %v", err)
	}
	if s.deliverBy != 60*time.Second {
		t.Fatalf("deliverBy after plain RCPT = %s, want unchanged 60s", s.deliverBy)
	}
}

// A by-time the server cannot honor — non-positive or above the 30-day cap —
// is refused with a 501 before DATA (RFC 2852 §4.2 posture) and never
// captured.
func TestRelaySessionDeliverByRefusesNonHonorableByTime(t *testing.T) {
	s := newRelaySession()

	err := s.Rcpt("dest@example.net", &smtp.RcptOptions{
		DeliverBy: &smtp.DeliverByOptions{Time: 0, Mode: smtp.DeliverByNotify},
	})
	smtpErr, ok := err.(*smtp.SMTPError)
	if !ok || smtpErr.Code != 501 {
		t.Fatalf("BY=0 error = %v, want 501 SMTPError", err)
	}
	if s.deliverBy != 0 {
		t.Fatalf("deliverBy after refused BY=0 = %s, want 0 (never captured)", s.deliverBy)
	}

	err = s.Rcpt("dest@example.net", &smtp.RcptOptions{
		DeliverBy: &smtp.DeliverByOptions{Time: 31 * 24 * time.Hour, Mode: smtp.DeliverByNotify},
	})
	smtpErr, ok = err.(*smtp.SMTPError)
	if !ok || smtpErr.Code != 501 {
		t.Fatalf("oversize BY error = %v, want 501 SMTPError", err)
	}
	if s.deliverBy != 0 {
		t.Fatalf("deliverBy after refused oversize BY = %s, want 0", s.deliverBy)
	}

	// A transaction reset clears the captured state.
	if err := s.Rcpt("ok@example.net", &smtp.RcptOptions{
		DeliverBy: &smtp.DeliverByOptions{Time: 90 * time.Second, Mode: smtp.DeliverByReturn},
	}); err != nil {
		t.Fatalf("RCPT with BY=90: %v", err)
	}
	s.Reset()
	if s.deliverBy != 0 {
		t.Fatalf("deliverBy after Reset = %s, want 0", s.deliverBy)
	}
}

// ---------- RF-F033: per-credential domain scope on the relay listener ----------

// newSingleScopeRelaySession is the newRelaySession fixture pinned to a
// single-domain scope.
func newSingleScopeRelaySession(domain string) *session {
	s := newRelaySession()
	s.credential.DomainScope = DomainScopeSingle
	s.credential.Domain = domain
	return s
}

// A single-scope credential accepts MAIL FROM from its scoped domain — bare
// address and display-name form alike.
func TestRelaySessionSingleScopeAcceptsMatchingSender(t *testing.T) {
	s := newSingleScopeRelaySession("example.com")
	if err := s.Mail("hello@example.com", nil); err != nil {
		t.Fatalf("MAIL FROM within scope: %v", err)
	}
	if s.from != "hello@example.com" {
		t.Fatalf("s.from = %q, want the envelope sender", s.from)
	}
	if err := s.Mail("Sender <hello@example.com>", nil); err != nil {
		t.Fatalf("MAIL FROM with display name: %v", err)
	}
	if s.from != "hello@example.com" {
		t.Fatalf("s.from = %q, want the parsed address", s.from)
	}
}

// A single-scope credential refuses a mismatched sender domain (and any
// sender without a parseable domain) with 550 5.7.1.
func TestRelaySessionSingleScopeRefusesMismatchedSender(t *testing.T) {
	s := newSingleScopeRelaySession("example.com")

	err := s.Mail("hello@other.example", nil)
	smtpErr, ok := err.(*smtp.SMTPError)
	if !ok || smtpErr.Code != 550 || smtpErr.EnhancedCode != (smtp.EnhancedCode{5, 7, 1}) {
		t.Fatalf("mismatched sender error = %v, want 550 {5,7,1}", err)
	}
	if smtpErr.Message != "sender domain not allowed for this credential" {
		t.Fatalf("message = %q, want the per-credential refusal", smtpErr.Message)
	}

	// An unparseable sender carries no domain → refused.
	err = s.Mail("not-an-address", nil)
	smtpErr, ok = err.(*smtp.SMTPError)
	if !ok || smtpErr.Code != 550 {
		t.Fatalf("domain-less sender error = %v, want 550", err)
	}
}

// Fail closed: a single-scope credential with an empty scoped Domain refuses
// every sender, including well-formed ones.
func TestRelaySessionSingleScopeFailsClosedOnEmptyDomain(t *testing.T) {
	s := newSingleScopeRelaySession("")
	err := s.Mail("hello@example.com", nil)
	smtpErr, ok := err.(*smtp.SMTPError)
	if !ok || smtpErr.Code != 550 {
		t.Fatalf("empty scoped domain error = %v, want 550", err)
	}
}

// The multiple scope (and the zero-value scope on rows predating the feature)
// is unchanged: any sender domain is accepted at Mail time — the tenant-level
// verification gate remains the only domain check.
func TestRelaySessionMultipleScopeUnchanged(t *testing.T) {
	s := newRelaySession() // DomainScope zero value ("")
	for _, from := range []string{"hello@example.com", "hello@anywhere.example"} {
		if err := s.Mail(from, nil); err != nil {
			t.Fatalf("multiple-scope MAIL FROM %q: %v", from, err)
		}
	}
}

// ---------- RF-F033 round 4: the limited allowlist scope on the relay listener ----------

// newLimitedScopeRelaySession is the newRelaySession fixture pinned to a
// limited allowlist scope.
func newLimitedScopeRelaySession(domains ...string) *session {
	s := newRelaySession()
	s.credential.DomainScope = DomainScopeLimited
	s.credential.AllowedDomains = pq.StringArray(domains)
	return s
}

// A limited-scope credential accepts MAIL FROM from an allowlisted domain —
// bare address and display-name form alike.
func TestRelaySessionLimitedScopeAcceptsAllowlistedSender(t *testing.T) {
	s := newLimitedScopeRelaySession("allowed.example", "second.example")
	if err := s.Mail("hello@allowed.example", nil); err != nil {
		t.Fatalf("MAIL FROM within the allowlist: %v", err)
	}
	if s.from != "hello@allowed.example" {
		t.Fatalf("s.from = %q, want the envelope sender", s.from)
	}
	if err := s.Mail("Sender <hello@second.example>", nil); err != nil {
		t.Fatalf("MAIL FROM with display name: %v", err)
	}
	if s.from != "hello@second.example" {
		t.Fatalf("s.from = %q, want the parsed address", s.from)
	}
}

// A limited-scope credential refuses a sender domain outside its allowlist —
// verified or not (the relay listener has no tenant gate, so the allowlist IS
// the gate) — with 550 5.7.1, as does any sender without a parseable domain.
func TestRelaySessionLimitedScopeRefusesNonAllowlistedSender(t *testing.T) {
	s := newLimitedScopeRelaySession("allowed.example")

	err := s.Mail("hello@verified.example", nil)
	smtpErr, ok := err.(*smtp.SMTPError)
	if !ok || smtpErr.Code != 550 || smtpErr.EnhancedCode != (smtp.EnhancedCode{5, 7, 1}) {
		t.Fatalf("non-allowlisted sender error = %v, want 550 {5,7,1}", err)
	}
	if smtpErr.Message != "sender domain not allowed for this credential" {
		t.Fatalf("message = %q, want the per-credential refusal", smtpErr.Message)
	}

	// An unparseable sender carries no domain → refused.
	err = s.Mail("not-an-address", nil)
	smtpErr, ok = err.(*smtp.SMTPError)
	if !ok || smtpErr.Code != 550 {
		t.Fatalf("domain-less sender error = %v, want 550", err)
	}
}

// Fail closed: a limited-scope credential with an empty allowlist refuses
// every sender, including well-formed ones.
func TestRelaySessionLimitedScopeFailsClosedOnEmptyList(t *testing.T) {
	s := newLimitedScopeRelaySession()
	err := s.Mail("hello@allowed.example", nil)
	smtpErr, ok := err.(*smtp.SMTPError)
	if !ok || smtpErr.Code != 550 {
		t.Fatalf("empty allowlist error = %v, want 550", err)
	}
}

// The multiple scope ignores any stored allowlist: no per-credential gate at
// Mail time.
func TestRelaySessionMultipleScopeIgnoresAllowlist(t *testing.T) {
	s := newRelaySession()
	s.credential.DomainScope = DomainScopeMultiple
	s.credential.AllowedDomains = pq.StringArray{"locked.example"}
	if err := s.Mail("hello@anywhere.example", nil); err != nil {
		t.Fatalf("multiple-scope MAIL FROM: %v", err)
	}
}
