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
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/mail"
	"strings"
	"time"

	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"
	"github.com/goposta/posta/internal/middlewares"
	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/email"
	"github.com/goposta/posta/internal/services/inbound"
	"github.com/goposta/posta/internal/services/security"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/logger"
)

type Backend struct {
	credRepo       *repositories.SMTPCredentialRepository
	userRepo       *repositories.UserRepository
	emailSvc       *email.Service
	maxMessageSize int64
	limiter        *inbound.IPRateLimiter
	sec            *security.Engine
	securityPort   int
	// memGuard is the SF-108 memory-pressure watchdog (nil = no budget).
	memGuard MemoryGuard
}

// MemoryGuard is the SF-108 pressure seam (mirrors the inbound backend).
type MemoryGuard interface {
	UnderPressure() bool
}

func NewBackend(credRepo *repositories.SMTPCredentialRepository, userRepo *repositories.UserRepository, emailSvc *email.Service, maxMessageSize int64) *Backend {
	return &Backend{
		credRepo:       credRepo,
		userRepo:       userRepo,
		emailSvc:       emailSvc,
		maxMessageSize: maxMessageSize,
	}
}

// SetRateLimiter enables per-IP rate limiting for new SMTP sessions.
func (b *Backend) SetRateLimiter(l *inbound.IPRateLimiter) { b.limiter = l }

// SetSecurity wires the security engine (setter-injection convention). A nil
// engine disables security enforcement for new sessions.
func (b *Backend) SetSecurity(eng *security.Engine) { b.sec = eng }

// SetMemoryGuard attaches the SF-108 memory-pressure watchdog (nil = none):
// new relay sessions are refused with a temporary 451 while the process is
// over its memory budget; in-flight sessions are never aborted.
func (b *Backend) SetMemoryGuard(g MemoryGuard) { b.memGuard = g }

func (b *Backend) NewSession(c *smtp.Conn) (smtp.Session, error) {
	// SF-108: backpressure at the front door under a memory-budget breach.
	if b.memGuard != nil && b.memGuard.UnderPressure() {
		return nil, &smtp.SMTPError{Code: 451, EnhancedCode: smtp.EnhancedCode{4, 3, 1}, Message: "server under memory pressure, try again later"}
	}
	remote := c.Conn().RemoteAddr().String()
	if b.limiter != nil {
		ip := remote
		if host, _, err := net.SplitHostPort(remote); err == nil {
			ip = host
		}
		if !b.limiter.Allow(ip) {
			logger.Warn("smtp relay: rate-limited remote", "ip", ip)
			return nil, &smtp.SMTPError{Code: 421, EnhancedCode: smtp.EnhancedCode{4, 7, 0}, Message: "rate limit exceeded"}
		}
	}
	guard := security.NewSessionGuard(b.sec, security.ParseRemoteIP(remote), b.securityPort, "smtp-relay")
	guard.WatchConn(c)
	if err := guard.GuardNewSession(); err != nil {
		return nil, err
	}
	return &session{
		backend: b,
		remote:  remote,
		guard:   guard,
	}, nil
}

// credential stays non-nil for the connection's lifetime once AUTH succeeds; Reset does not clear it.
type session struct {
	backend    *Backend
	remote     string
	credential *models.SMTPCredential
	ownerEmail string
	from       string
	to         []string
	// deliverBy is the strictest (shortest) DELIVERBY by-time carried by this
	// transaction's RCPT TO parameters (SF-09); zero = none carried.
	deliverBy time.Duration
	guard     *security.SessionGuard
}

func (s *session) AuthMechanisms() []string { return []string{sasl.Plain} }

func (s *session) Auth(mech string) (sasl.Server, error) {
	s.guard.MarkCommand()
	if mech != sasl.Plain {
		return nil, smtp.ErrAuthUnknownMechanism
	}
	return sasl.NewPlainServer(func(identity, username, password string) error {
		cred, err := s.backend.credRepo.FindByUsername(username)
		if err != nil || cred == nil || !cred.IsValid() {
			s.guard.RecordAuthFailure(username)
			return smtp.ErrAuthFailed
		}
		if !VerifyPassword(s.backend.credRepo, cred, password) {
			s.guard.RecordAuthFailure(username)
			return smtp.ErrAuthFailed
		}
		ip := s.remote
		if host, _, err := net.SplitHostPort(s.remote); err == nil {
			ip = host
		}
		if !middlewares.IPAllowed(cred.AllowedIPs, ip) {
			s.guard.RecordAuthFailure(username)
			return smtp.ErrAuthFailed
		}
		owner, err := s.backend.userRepo.FindByID(cred.UserID)
		if err != nil {
			s.guard.RecordAuthFailure(username)
			return smtp.ErrAuthFailed
		}

		s.credential = cred
		s.ownerEmail = owner.Email
		go func() { _ = s.backend.credRepo.UpdateLastUsed(cred.ID) }()
		return nil
	}), nil
}

func (s *session) Reset() {
	s.guard.MarkCommand()
	s.from = ""
	s.to = nil
	s.deliverBy = 0
}

func (s *session) Logout() error {
	s.guard.OnLogout()
	return nil
}

func (s *session) Mail(from string, _ *smtp.MailOptions) error {
	s.guard.MarkCommand()
	if s.credential == nil {
		return smtp.ErrAuthRequired
	}
	if from != "" {
		if addr, err := mail.ParseAddress(from); err == nil {
			s.from = addr.Address
		} else {
			s.from = from
		}
	}
	// Per-credential domain scope (RF-F033), enforced on both listeners (here
	// on the relay and on the MSA):
	//   - limited: only the explicitly allowlisted domains send (the tenant
	//     gate lives on the MSA; the relay-side listener has none, so the
	//     allowlist IS the gate here) — fail closed: an empty list refuses
	//     everything, as does any unparseable or domain-less sender
	//     (senderDomainOf answers "").
	//   - single (legacy): only the scoped domain sends — fail closed: an
	//     empty scoped domain refuses everything.
	//   - multiple: no per-credential gate (tenant-level verification applies
	//     downstream in the send pipeline).
	senderDomain := senderDomainOf(s.from)
	switch s.credential.DomainScope {
	case DomainScopeLimited:
		if !s.credential.AllowsDomain(senderDomain) {
			return &smtp.SMTPError{
				Code:         550,
				EnhancedCode: smtp.EnhancedCode{5, 7, 1},
				Message:      "sender domain not allowed for this credential",
			}
		}
	case DomainScopeSingle:
		allowed := strings.ToLower(strings.TrimSpace(s.credential.Domain))
		if allowed == "" || senderDomain != allowed {
			return &smtp.SMTPError{
				Code:         550,
				EnhancedCode: smtp.EnhancedCode{5, 7, 1},
				Message:      "sender domain not allowed for this credential",
			}
		}
	}
	return nil
}

// senderDomainOf returns the lowercased domain of a bare address, or "".
// Local to this package (mta.submission.go has its own): importing
// internal/services/mta here would create an import cycle.
func senderDomainOf(addr string) string {
	if i := strings.LastIndex(addr, "@"); i >= 0 && i+1 < len(addr) {
		return strings.ToLower(strings.TrimSpace(addr[i+1:]))
	}
	return ""
}

func (s *session) Rcpt(to string, opts *smtp.RcptOptions) error {
	s.guard.MarkCommand()
	if s.credential == nil {
		return smtp.ErrAuthRequired
	}
	addr := to
	if parsed, err := mail.ParseAddress(to); err == nil {
		addr = parsed.Address
	}
	// SF-09: the DELIVERBY by-time rides RCPT TO in the receiver dependency.
	// Non-honorable by-times (non-positive or above the 30-day cap) are
	// refused with a 501 before DATA, per the RFC 2852 §4.2 posture.
	if opts != nil && opts.DeliverBy != nil {
		if _, _, derr := email.DeliverByDeadline(opts.DeliverBy.Time, time.Now()); derr != nil {
			return &smtp.SMTPError{Code: 501, EnhancedCode: smtp.EnhancedCode{5, 5, 4}, Message: derr.Error()}
		}
		if s.deliverBy == 0 || opts.DeliverBy.Time < s.deliverBy {
			s.deliverBy = opts.DeliverBy.Time
		}
	}
	s.to = append(s.to, addr)
	return nil
}

// Data reads the raw message (bounded by MaxMessageSize), parses it, and
// relays it through the outbound email pipeline using the SMTP envelope
// (MAIL FROM / RCPT TO) rather than the parsed header addresses, matching
// normal MTA behavior.
func (s *session) Data(r io.Reader) error {
	s.guard.MarkCommand()
	if s.credential == nil {
		return smtp.ErrAuthRequired
	}

	limit := s.backend.maxMessageSize
	if limit <= 0 {
		limit = 26214400
	}
	// +1 to detect overflow.
	lr := &io.LimitedReader{R: r, N: limit + 1}
	raw, err := io.ReadAll(lr)
	if err != nil {
		return &smtp.SMTPError{Code: 451, EnhancedCode: smtp.EnhancedCode{4, 3, 0}, Message: "read error"}
	}
	if int64(len(raw)) > limit {
		return &smtp.SMTPError{Code: 552, EnhancedCode: smtp.EnhancedCode{5, 3, 4}, Message: "message size exceeds limit"}
	}

	parsed, perr := inbound.ParseRawEmail(raw)
	if perr != nil {
		return &smtp.SMTPError{Code: 554, EnhancedCode: smtp.EnhancedCode{5, 6, 0}, Message: "malformed message"}
	}

	attachments := make([]models.Attachment, 0, len(parsed.Attachments))
	for _, a := range parsed.Attachments {
		attachments = append(attachments, models.Attachment{
			Filename:    a.Filename,
			ContentType: a.ContentType,
			Content:     base64.StdEncoding.EncodeToString(a.Content),
		})
	}

	req := &email.SendRequest{
		From:        s.from,
		To:          s.to,
		Subject:     parsed.Subject,
		HTML:        parsed.HTMLBody,
		Text:        parsed.TextBody,
		Attachments: attachments,
	}
	// SF-09: the DELIVERBY deadline is computed at message acceptance —
	// acceptance time + the strictest by-time — and rides the SF-08 expiry
	// machinery (row expires_at + claim-time check + the retention sweep's
	// DSN-style expiry event).
	if s.deliverBy > 0 {
		deadline, secs, derr := email.DeliverByDeadline(s.deliverBy, time.Now())
		if derr != nil {
			return &smtp.SMTPError{Code: 501, EnhancedCode: smtp.EnhancedCode{5, 5, 4}, Message: derr.Error()}
		}
		req.ExpiresAt = &deadline
		req.DeliverBySeconds = secs
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, serr := s.backend.emailSvc.Send(ctx, s.credential.UserID, 0, &s.credential.WorkspaceID, s.ownerEmail, req)
	return mapSendError(serr, s.remote)
}

// mapSendError translates an error returned by email.Service.Send into the
// appropriate SMTP status for the submitting client.
func mapSendError(err error, remote string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	switch {
	case strings.HasPrefix(msg, "rate_limit:"):
		return &smtp.SMTPError{Code: 452, EnhancedCode: smtp.EnhancedCode{4, 7, 0}, Message: "rate limit exceeded, try again later"}
	case strings.HasPrefix(msg, "domain_verification:"):
		return &smtp.SMTPError{Code: 550, EnhancedCode: smtp.EnhancedCode{5, 7, 1}, Message: "sender domain not verified for this workspace"}
	default:
		logger.Error("smtp relay: send failed", "remote", remote, "error", err)
		return &smtp.SMTPError{Code: 451, EnhancedCode: smtp.EnhancedCode{4, 3, 0}, Message: "temporary failure"}
	}
}
