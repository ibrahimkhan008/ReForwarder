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

package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/goposta/posta/internal/metrics"
	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/automation"
	"github.com/goposta/posta/internal/services/email"
	"github.com/goposta/posta/internal/services/emailhistory"
	"github.com/goposta/posta/internal/services/inbound"
	"github.com/goposta/posta/internal/services/mta"
	"github.com/goposta/posta/internal/services/provider_events"
	"github.com/goposta/posta/internal/services/queue"
	"github.com/goposta/posta/internal/services/webhook"
	"github.com/goposta/posta/internal/storage/blob"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/hibiken/asynq"
	"github.com/jkaninda/logger"
)

// EmailSendHandler processes email:send tasks from the Asynq queue.
type EmailSendHandler struct {
	emailRepo       *repositories.EmailRepository
	smtpRepo        *repositories.SMTPRepository
	serverRepo      *repositories.ServerRepository
	domainRepo      *repositories.DomainRepository
	contactRepo     *repositories.ContactRepository
	messageRepo     *repositories.CampaignMessageRepository
	campaignRepo    *repositories.CampaignRepository
	suppressionRepo *repositories.SuppressionRepository
	bounceRepo      *repositories.BounceRepository
	autoSuppress    bool
	sender          *email.SMTPSender
	stamper         *email.Stamper
	dispatcher      *webhook.Dispatcher
	blobStore       blob.Store
	recorder        *emailhistory.Recorder
	automations     automation.AutomationTrigger
	subscriberRepo  *repositories.SubscriberRepository
	// mta is the outbound MTA executor for domains with delivery_mode=direct
	// (ADR-001, OB-1). Nil disables direct delivery: such emails fail closed
	// with a clear message instead of silently falling back to the relay.
	mta *mta.Executor
	// verp stamps VERP bounce envelope senders on direct-to-MX deliveries
	// (OB-2, ADR-002 decision 4). Nil or disabled keeps today's envelope:
	// MAIL FROM is the plain sender address and bounce handling stays with
	// the relay upstream.
	verp *inbound.Verp
	// ipPools resolves a sending domain's IP pool members and its active
	// warm-up schedule (OB-6 W3, ADR-007 decision 7). Nil keeps the OB-1
	// behavior: the domain's static bind IP alone, no warm-up cap.
	ipPools  *repositories.IPPoolRepository
	onSent   func()
	onFailed func()
	// dsnMailer builds and enqueues RFC 3464 delivery-status notifications
	// for permanently failed locally-originated mail (SF-10). Nil, or
	// dsnEnabled false (POSTA_DSN_ENABLED default), keeps the pre-SF-10
	// behavior: failures are recorded but no bounce notice goes out.
	dsnMailer       email.DSNMailer
	dsnEnabled      bool
	dsnReportingMTA string
	// queue is the SF-08 persistent multi-queue manager's schedule layer: the
	// per-recipient retry/notify schedules consulted at claim time and
	// advanced on failures. Nil (the default) keeps the pre-SF-08 behavior:
	// no schedule consults, no schedule bookkeeping.
	queue *queue.Manager
}

func NewEmailSendHandler(
	emailRepo *repositories.EmailRepository,
	smtpRepo *repositories.SMTPRepository,
	serverRepo *repositories.ServerRepository,
	domainRepo *repositories.DomainRepository,
	contactRepo *repositories.ContactRepository,
	dispatcher *webhook.Dispatcher,
) *EmailSendHandler {
	return &EmailSendHandler{
		emailRepo:   emailRepo,
		smtpRepo:    smtpRepo,
		serverRepo:  serverRepo,
		domainRepo:  domainRepo,
		contactRepo: contactRepo,
		sender:      email.NewSMTPSender(),
		dispatcher:  dispatcher,
	}
}

// SetBlobStore sets the blob storage backend for fetching attachment content.
func (h *EmailSendHandler) SetBlobStore(bs blob.Store) { h.blobStore = bs }

// SetCampaignMessageRepo sets the campaign message repository so that
// campaign message statuses are updated when emails are sent or fail.
func (h *EmailSendHandler) SetCampaignMessageRepo(r *repositories.CampaignMessageRepository) {
	h.messageRepo = r
}

// SetCampaignRepo lets the handler consult the campaign's live status before
// sending. When set, already-queued emails for cancelled/paused campaigns are
// dropped instead of dispatched.
func (h *EmailSendHandler) SetCampaignRepo(r *repositories.CampaignRepository) {
	h.campaignRepo = r
}

// SetStamper enables X-Mailer/X-Posta-* header stamping and optional
// X-Posta-Signature HMAC. Nil disables stamping.
func (h *EmailSendHandler) SetStamper(s *email.Stamper) {
	h.stamper = s
}

// SetSuppressionRepo enables auto-suppression of recipients permanently
// rejected by the receiving server.
func (h *EmailSendHandler) SetSuppressionRepo(r *repositories.SuppressionRepository) {
	h.suppressionRepo = r
}

// SetBounceRepo lets the handler record a hard bounce when a recipient is
// permanently rejected.
func (h *EmailSendHandler) SetBounceRepo(r *repositories.BounceRepository) {
	h.bounceRepo = r
}

// SetRecorder wires the message-history event recorder so send transitions
// write their timeline events. Nil (the default) disables recording; recording
// failures never affect sending either way.
func (h *EmailSendHandler) SetRecorder(r *emailhistory.Recorder) {
	h.recorder = r
}

// SetSubscriberRepo lets bounced emails resolve the subscriber so automation
// triggers keyed on email.bounced can fire. Nil (default) disables that.
func (h *EmailSendHandler) SetSubscriberRepo(r *repositories.SubscriberRepository) {
	h.subscriberRepo = r
}

// SetAutomationTriggers wires the automation engine so email.bounced events
// can enroll matching automations. Nil (the default) disables that.
func (h *EmailSendHandler) SetAutomationTriggers(t automation.AutomationTrigger) {
	h.automations = t
}

// SetAutoSuppress toggles auto-suppression on permanent (5xx) recipient
// rejection. When false, such failures fall back to the normal retry path.
func (h *EmailSendHandler) SetAutoSuppress(enabled bool) {
	h.autoSuppress = enabled
}

// SetMTAExecutor wires the outbound MTA executor (ADR-001, OB-1) used for
// domains whose delivery_mode is 'direct'. Nil (the default) leaves relay as
// the only delivery path; a direct-mode email on such a worker fails closed.
func (h *EmailSendHandler) SetMTAExecutor(e *mta.Executor) {
	h.mta = e
}

// SetIPPoolRepo wires the IP pool substrate (OB-6 W3, ADR-007 decision 7):
// direct-mode domains assigned to a pool rotate across its enabled member
// IPs, and their active warm-up schedule caps the hourly budget. Nil (the
// default) keeps the OB-1 behavior.
func (h *EmailSendHandler) SetIPPoolRepo(r *repositories.IPPoolRepository) {
	h.ipPools = r
}

// SetVerp enables the VERP return-path envelope on direct-to-MX deliveries
// (OB-2, ADR-002 decision 4): MAIL FROM becomes the signed bounce address
// bounce+<uuid+sig>@<subdomain>.<sender-domain>, so the inbound receiver can
// match DSN bounces back to this exact message. Nil keeps today's envelope.
func (h *EmailSendHandler) SetVerp(v *inbound.Verp) { h.verp = v }

// SetDSNMailer wires the RFC 3464 notification seam (SF-10); nil disables it.
func (h *EmailSendHandler) SetDSNMailer(m email.DSNMailer) { h.dsnMailer = m }

// SetDSNEnabled gates DSN generation (POSTA_DSN_ENABLED, default false).
func (h *EmailSendHandler) SetDSNEnabled(enabled bool) { h.dsnEnabled = enabled }

// SetDSNReportingMTA sets the identity stamped into the DSN's Reporting-MTA
// field (POSTA_MTA_EHLO_NAME).
func (h *EmailSendHandler) SetDSNReportingMTA(name string) {
	if name != "" {
		h.dsnReportingMTA = name
	}
}

// SetQueueManager wires the SF-08 schedule layer (per-recipient retry/notify
// schedules + message expiry). Nil (the default) keeps the pre-SF-08 behavior.
func (h *EmailSendHandler) SetQueueManager(m *queue.Manager) { h.queue = m }

// envelopeSender is the SMTP MAIL FROM for em: the VERP bounce address when
// the return-path feature is on and the message/sender allow one, else the
// plain envelope address (the pre-VERP behavior, also the relay-path seam —
// relay mode delegates the return path to the upstream provider). SF-10: a
// system_dsn row always carries a NULL reverse path — an undeliverable DSN
// must never bounce again.
func (h *EmailSendHandler) envelopeSender(em *models.Email) string {
	if models.IsSystemNotification(em.Provenance) {
		return ""
	}
	// SF-12 (the ADR-001 amendment): a forwarded copy's persisted SRS return
	// path IS its MAIL FROM — the encoded address on the forwarder domain
	// carrying the original inbound message's identity, so bounces decode
	// back to the forwarding chain. VERP keeps handling tenant-originated
	// mail unchanged.
	if em.SRSReturnPath != "" {
		return em.SRSReturnPath
	}
	if h.verp != nil {
		if addr, ok := h.verp.EnvelopeFrom(em.UUID, em.Sender); ok {
			return addr
		}
	}
	return email.EnvelopeAddress(em.Sender)
}

// OnSent sets a callback invoked after each successful email send.
func (h *EmailSendHandler) OnSent(fn func()) { h.onSent = fn }

// OnFailed sets a callback invoked after each permanently failed email send.
func (h *EmailSendHandler) OnFailed(fn func()) { h.onFailed = fn }

// ProcessTask handles an email:send task.
func (h *EmailSendHandler) ProcessTask(ctx context.Context, t *asynq.Task) error {
	var payload EmailSendPayload
	if err := json.Unmarshal(t.Payload(), &payload); err != nil {
		return fmt.Errorf("failed to unmarshal payload: %w", err)
	}

	em, err := h.emailRepo.FindByID(payload.EmailID)
	if err != nil {
		return fmt.Errorf("email not found: %w", err)
	}

	// If this email was enqueued as part of a campaign, respect the live
	// campaign status. A paused campaign releases the message back to pending
	// so a Resume will re-dispatch it; cancelled drops it permanently.
	campLinked := false
	if h.messageRepo != nil && h.campaignRepo != nil {
		if msg, mErr := h.messageRepo.FindByEmailID(em.ID); mErr == nil {
			campLinked = true
			if camp, cErr := h.campaignRepo.FindByID(msg.CampaignID); cErr == nil {
				switch camp.Status {
				case models.CampaignStatusCancelled:
					_ = h.messageRepo.UpdateStatus(msg.ID, models.CampaignMsgSkipped, "campaign cancelled")
					em.Status = models.EmailStatusFailed
					em.ErrorMessage = "campaign cancelled"
					_ = h.emailRepo.Update(em)
					logger.Info("worker: dropping email for cancelled campaign", "email_id", em.ID, "campaign_id", camp.ID)
					return nil
				case models.CampaignStatusPaused:
					_ = h.messageRepo.UpdateStatus(msg.ID, models.CampaignMsgPending, "")
					em.Status = models.EmailStatusQueued
					_ = h.emailRepo.Update(em)
					logger.Info("worker: releasing email back to pending (campaign paused)", "email_id", em.ID, "campaign_id", camp.ID)
					return nil
				}
			}
		}
	}

	// SF-09: DELIVERBY/deadline honoring at the delivery boundary — a message
	// past its expires_at is never delivered, however its task reached this
	// claim (a fired retry, a manual re-enqueue landing before the retention
	// sweep's daily pass). The manager CAS-finalizes the row (processing
	// redeliveries included) with the DSN-style expiry event; without a
	// manager the plain terminal path applies (no schedule rows can exist
	// unwired). Campaign mail is exempt for the same lifecycle-ownership
	// reason as the schedule consult below — the sweep is its backstop.
	if em.ExpiresAt != nil && !em.ExpiresAt.After(time.Now()) && !campLinked {
		if h.queue != nil {
			if err := h.queue.ExpireByDeadline(em, time.Now()); err == nil {
				return nil
			}
			// A claim error falls through to the plain finalize below — the
			// message must not be delivered past its deadline on a CAS hiccup.
		}
		h.markFailed(em, queue.ExpiryReason)
		return nil
	}

	// SF-08: consult the per-recipient queue schedule at claim time — the
	// ProcessIn/ProcessAt consult. A schedule holding the next attempt in the
	// future releases the task WITHOUT claiming or sending: the task
	// completes, the row stays queued, and the schedule-aware queue-reconcile
	// cron re-enqueues it exactly at the due time (asynq v0.26 cannot delete
	// or reschedule an active task, and a retry-slot-consuming error return
	// here would let wait-returns exhaust MaxRetry and kill the message).
	// Exhausted schedules finalize the message through the existing terminal
	// path. Campaign mail is exempt: the campaign machinery owns its
	// lifecycle (queue-reconcile skips it too, so a held task there could
	// strand). No rows → DecisionNone → untouched behavior.
	if h.queue != nil && !campLinked {
		switch d, due := h.queue.DecideRetry(em.ID, time.Now()); d {
		case queue.DecisionWait:
			logger.Info("worker: queue schedule holds the next attempt, releasing task",
				"id", em.ID, "due", due.UTC().Format(time.RFC3339))
			return nil
		case queue.DecisionExhausted:
			h.markFailed(em, "per-recipient retry schedules exhausted")
			return nil
		}
	}

	// Claim the email atomically (R-26): the queued→processing flip happens in
	// a single UPDATE, so when a duplicate task is delivered (archived-task
	// re-enqueue race, redelivery) only one handler wins and sends. The loser
	// returns success — asynq must not retry a task it already delivered.
	claimed, err := h.emailRepo.ClaimForProcessing(em.ID)
	if err != nil {
		return fmt.Errorf("failed to claim email %d for processing: %w", em.ID, err)
	}
	if !claimed {
		logger.Info("worker: email already claimed by another delivery, skipping",
			"id", em.ID, "status", em.Status)
		return nil
	}
	em.Status = models.EmailStatusProcessing

	// Resolve sender address for validation/domain matching
	senderAddr := em.Sender
	if parsed, err := mail.ParseAddress(em.Sender); err == nil {
		senderAddr = parsed.Address
	}

	// OB-1 (ADR-001): per-domain delivery mode. 'relay' (the default) takes
	// today's path unchanged below; 'direct' hands the claimed email to the
	// outbound MTA executor. Claim/atomicity semantics are identical — the
	// claim above already flipped queued→processing exactly once (R-26).
	if dom := h.lookupDeliveryDomain(em, senderAddr); dom != nil && dom.DeliveryMode == models.DeliveryModeDirect {
		return h.processDirect(ctx, em, dom)
	}

	// Server selection:
	// 1. Try the workspace or user's own per-account SMTP server first.
	// 2. Fall back to a shared server whose allowed_domains covers the sender domain.
	var smtpServer *models.SMTPServer
	var sharedServerID uint // non-zero when a shared server is used

	var userServer *models.SMTPServer
	if em.WorkspaceID != nil {
		userServer, err = h.smtpRepo.FindFirstByWorkspaceID(*em.WorkspaceID)
	} else {
		userServer, err = h.smtpRepo.FindFirstByUserID(em.UserID)
	}
	if err == nil {
		// Validate the sender against the per-user allowed emails list
		if len(userServer.AllowedEmails) > 0 {
			allowed := false
			for _, e := range userServer.AllowedEmails {
				if e == senderAddr {
					allowed = true
					break
				}
			}
			if !allowed {
				h.markFailed(em, fmt.Sprintf("sender %q is not in the allowed emails list", em.Sender))
				return nil
			}
		}
		smtpServer = userServer
	} else {
		// No per-user server – look for a shared server by sender domain
		if h.serverRepo != nil {
			domain := senderDomain(senderAddr)
			if domain != "" {
				shared, serr := h.serverRepo.FindEnabledByDomain(domain)
				if serr == nil {
					// In strict mode the sender's domain must be ownership-verified.
					if shared.SecurityMode == models.ServerSecurityModeStrict {
						if h.domainRepo == nil || !h.domainRepo.IsOwnershipVerified(em.UserID, domain) {
							h.markFailed(em, fmt.Sprintf("shared server %q requires verified domain ownership for %q", shared.Name, domain))
							return nil
						}
					}
					smtpServer = shared.ToSMTPServer()
					sharedServerID = shared.ID
				}
			}
		}
	}

	if smtpServer == nil {
		h.markFailed(em, "no SMTP server configured for this account or domain")
		// Don't retry – adding a server won't happen automatically.
		return nil
	}

	em.SMTPHostname = smtpServer.Host
	_ = h.emailRepo.Update(em)

	// Shared pre-delivery steps for both delivery modes: plain-text
	// autogeneration, attachments, headers, suppression filter, campaign
	// message and header stamping. ok=false means the email was finalized
	// (suppressed or an attachment problem) — nothing to deliver.
	prep, ok := h.prepareOutgoing(ctx, em)
	if !ok {
		return nil
	}

	// SF-02 (RFC 8689 §5.2): a REQUIRETLS-marked message must never cross a
	// plaintext hop — an operator relay configured without TLS
	// (encryption "none") cannot take it. The refusal is a permanent
	// non-RCPT SendError: no auto-suppression (not a recipient property), the
	// message defers through the existing failure bookkeeping and eventually
	// terminates with the SF-10 notification, the same shape as a DKIM
	// signing failure. System rows never carry the requirement.
	if em.RequireTLS && smtpServer.Encryption == models.EncryptionNone {
		return h.handleSendFailure(em, smtpServer, sharedServerID, prep.campMsg, &email.SendError{
			Stage: "REQUIRETLS", Code: 554,
			Msg: "5.7.0 REQUIRETLS requires TLS but the relay hop is configured without TLS",
			Err: fmt.Errorf("mta: REQUIRETLS: relay hop %s has TLS disabled", smtpServer.Host),
		}, nil)
	}

	if models.IsSystemNotification(em.Provenance) && em.TextBody != "" {
		// SF-10: the DSN's TextBody IS the complete multipart/report message;
		// relay it verbatim with a null reverse path, DKIM-signed for the
		// MAILER-DAEMON domain when a key exists.
		return h.sendRawRelay(em, smtpServer, sharedServerID, prep.campMsg)
	}

	if err := h.sender.Send(smtpServer, em.Sender, prep.recipients, em.Subject, em.HTMLBody, em.TextBody, prep.attachments, prep.headers, em.ListUnsubscribeURL, em.ListUnsubscribeMailto, em.ListUnsubscribePost); err != nil {
		// Increment the shared server's failure counter regardless of outcome.
		if sharedServerID != 0 && h.serverRepo != nil {
			go h.serverRepo.IncrementFailedCount(sharedServerID)
		}
		return h.handleSendFailure(em, smtpServer, sharedServerID, prep.campMsg, err, nil)
	}

	// Success
	h.handleSendSuccess(em, smtpServer, sharedServerID, prep.campMsg, prep.recipients, nil)
	return nil
}

// sendRawRelay delivers a system_dsn row through the relay path (SF-10): the
// stored TextBody crosses verbatim; suppression/unsubscribe layers were never
// consulted (system traffic, like system_forward copies).
func (h *EmailSendHandler) sendRawRelay(em *models.Email, smtpServer *models.SMTPServer, sharedServerID uint, campMsg *models.CampaignMessage) error {
	raw := []byte(em.TextBody)
	// DKIM (R-02): sign for the MAILER-DAEMON domain (em.Sender), mirroring
	// the direct path's signing step. A signing error fails the send (asynq
	// retries); a missing key keeps the DSN unsigned.
	signer := email.CurrentDkimSigner()
	if signer != nil {
		if domain := senderDomain(em.Sender); domain != "" {
			signed, serr := signer.SignForDomain(raw, domain)
			if serr != nil {
				return h.handleSendFailure(em, smtpServer, sharedServerID, campMsg, fmt.Errorf("DKIM signing failed: %w", serr), nil)
			}
			raw = signed
		}
	}
	if err := h.sender.SendRaw(smtpServer, "", prepRecipients(em), raw); err != nil {
		if sharedServerID != 0 && h.serverRepo != nil {
			go h.serverRepo.IncrementFailedCount(sharedServerID)
		}
		return h.handleSendFailure(em, smtpServer, sharedServerID, campMsg, err, nil)
	}
	h.handleSendSuccess(em, smtpServer, sharedServerID, campMsg, prepRecipients(em), map[string]any{"delivery_mode": "dsn"})
	return nil
}

// prepRecipients lists the envelope recipients of the row verbatim.
func prepRecipients(em *models.Email) []string {
	return append([]string(nil), em.Recipients...)
}

// outgoingPrep carries the delivery payload prepared by prepareOutgoing,
// shared verbatim by the relay and direct-MTA paths.
type outgoingPrep struct {
	recipients  []string
	attachments []models.Attachment
	headers     map[string]string
	campMsg     *models.CampaignMessage
}

// prepareOutgoing runs the pre-delivery steps common to both delivery modes:
// plain-text autogeneration, attachment loading, header parsing, suppression
// filtering, campaign-message resolution, and Posta header stamping.
// ok=false means the email has been finalized already (all recipients
// suppressed, or an attachment problem marked failed) and no delivery may
// happen. The steps and their order are exactly the ones the relay path has
// always run.
func (h *EmailSendHandler) prepareOutgoing(ctx context.Context, em *models.Email) (*outgoingPrep, bool) {
	// Auto-generate plain text from HTML if not provided
	if em.TextBody == "" && em.HTMLBody != "" {
		em.TextBody = email.HTMLToText(em.HTMLBody)
	}

	// Rebuild the attachments from the record, pulling blob-stored content if needed.
	attachments, err := email.LoadAttachments(ctx, em, h.blobStore)
	if err != nil {
		h.markFailed(em, fmt.Sprintf("failed to load attachments: %v", err))
		return nil, false
	}
	// An attachment with no payload would go out as a zero-byte file; fail loudly instead.
	for _, att := range attachments {
		if att.Content == "" {
			h.markFailed(em, fmt.Sprintf("attachment %q has no content", att.Filename))
			return nil, false
		}
	}

	// Parse custom headers from stored JSON
	var headers map[string]string
	if em.HeadersJSON != "" {
		_ = json.Unmarshal([]byte(em.HeadersJSON), &headers)
	}
	if headers == nil {
		headers = make(map[string]string)
	}

	// Drop recipients that became suppressed since this email was enqueued
	recipients := []string(em.Recipients)
	if h.suppressionRepo != nil {
		scope := repositories.ResourceScope{UserID: em.UserID, WorkspaceID: em.WorkspaceID}
		if filtered, fErr := h.suppressionRepo.FilterSuppressedForList(scope, recipients, em.UnsubscribeListID); fErr == nil {
			if len(filtered) == 0 {
				em.Status = models.EmailStatusSuppressed
				em.ErrorMessage = "all recipients are suppressed"
				_ = h.emailRepo.Update(em)
				if h.messageRepo != nil {
					if msg, mErr := h.messageRepo.FindByEmailID(em.ID); mErr == nil {
						_ = h.messageRepo.UpdateStatus(msg.ID, models.CampaignMsgSkipped, "recipient suppressed")
					}
				}
				logger.Info("worker: skipping email, all recipients suppressed", "id", em.ID)
				return nil, false
			}
			recipients = filtered
		}
	}

	// Resolve the campaign message (if any) once: it drives campaign-aware
	// header stamping and the campaign_id metadata on history events.
	var campMsg *models.CampaignMessage
	if h.messageRepo != nil {
		if m, err := h.messageRepo.FindByEmailID(em.ID); err == nil {
			campMsg = m
		}
	}

	// Stamp Posta headers. Campaign mail gets campaign-aware headers; everything
	// else gets transactional headers. A final HMAC signs the message identity.
	if h.stamper != nil {
		if campMsg != nil {
			// Opens and clicks are independent since the global click-tracking
			// toggle: the pixel is always injected for campaign mail, but the
			// /t/c/ rewrite only happened when the setting was enabled at batch
			// time. Report each flag from what the body actually contains.
			tracked := em.HTMLBody != "" && em.ListUnsubscribeURL != ""
			clickTracked := tracked && strings.Contains(em.HTMLBody, "/t/c/")
			h.stamper.StampCampaign(
				headers, em,
				campMsg.CampaignID, campMsg.ID,
				tracked, clickTracked,
			)
		} else {
			h.stamper.StampTransactional(headers, em)
		}
		h.stamper.Sign(headers, em, recipients, em.Subject)
	}

	return &outgoingPrep{
		recipients:  recipients,
		attachments: attachments,
		headers:     headers,
		campMsg:     campMsg,
	}, true
}

// handleSendFailure applies the R-05 classification chain to a send failure —
// auto-suppression for permanent recipient rejections (550 at RCPT TO with a
// permanent class), otherwise the retry bookkeeping — and returns the error
// asynq should see (nil when the message was finalized as suppressed). Both
// delivery modes route their failures through here so classification and
// bounce handling stay identical. extraMeta merges delivery-mode-specific
// trace fields (mx_host, mta_attempts) into the history metadata.
func (h *EmailSendHandler) handleSendFailure(em *models.Email, smtpServer *models.SMTPServer, sharedServerID uint, campMsg *models.CampaignMessage, err error, extraMeta map[string]any) error {
	// R-05: classify the failure instead of the binary 5xx-vs-retry split.
	// A permanent class (hard_bounce, invalid_recipient — e.g. 550 5.1.1
	// user unknown) keeps the existing auto-suppress; soft/deferred
	// classes (reputation blocks, auth failures, transient policy
	// rejections) increment RetryCount without suppression and come back
	// through the retry path below.
	var rejection *email.SendError
	var cls provider_events.Classification
	isRejection := false
	if se, ok := permanentRejection(err); ok {
		rejection, isRejection = se, true
		cls = provider_events.ClassifySendError(se)
	}
	if isRejection && cls.Permanent() && h.autoSuppress {
		h.handlePermanentRejection(em, rejection, cls)
		// SF-10: the suppressed rejection is terminal — the sender learns
		// through an RFC 3464 notification (system rows and the double-bounce
		// stop never notify).
		h.maybeSendDSN(em, rejection)
		logger.Info("worker: recipient permanently rejected, suppressed",
			"id", em.ID, "recipient", rejection.Recipient, "code", rejection.Code, "classification", cls)
		return nil
	}

	em.RetryCount++
	em.Status = models.EmailStatusFailed
	em.ErrorMessage = err.Error()
	_ = h.emailRepo.Update(em)
	metadata := h.eventMetadata(smtpServer, campMsg, sharedServerID, em.RetryCount)
	for k, v := range extraMeta {
		metadata[k] = v
	}
	if isRejection {
		metadata["classification"] = string(cls)
		metadata["smtp_code"] = rejection.Code
		metadata["smtp_stage"] = rejection.Stage
		if rejection.Recipient != "" {
			metadata["recipient"] = rejection.Recipient
		}
	}
	emailhistory.RecordFailed(h.recorder, em, em.ErrorMessage, metadata)
	logger.Debug("worker: email send failed, will retry",
		"id", em.ID, "attempt", em.RetryCount, "classification", cls, "error", err)

	// SF-08: advance the per-recipient schedule ledger. A RCPT TO-stage
	// rejection names its recipient — only that row advances; a session-level
	// failure advances every still-active row. Interval rows persist their
	// next due time (the claim-time and sweep consults honor it); a row whose
	// interval list ran out terminates as exhausted and fires its notify
	// emission. When every row is terminal the message stops here — returning
	// nil instead of the error ends the task, and the retry sweep honors the
	// exhausted schedule by skipping the row.
	if h.queue != nil {
		rcpt := ""
		if isRejection && rejection.Recipient != "" && rejection.Stage == "RCPT TO" {
			rcpt = rejection.Recipient
		}
		outcome := h.queue.RecordFailure(em, rcpt, err.Error())
		if outcome.AnyRows && outcome.AllExhausted {
			logger.Info("worker: per-recipient retry schedules exhausted, stopping queue retries",
				"id", em.ID, "attempt", em.RetryCount)
			return nil
		}
	}

	// Return error so Asynq retries the task
	return fmt.Errorf("SMTP send failed: %w", err)
}

// maybeSendDSN emits the delivery-status notification for a terminal
// permanent failure. Best-effort: a notification failure is logged, never
// fails the task (the original failure handling already ran).
func (h *EmailSendHandler) maybeSendDSN(em *models.Email, rejection *email.SendError) {
	emitDSNFor(h.dsnMailer, h.dsnEnabled, h.dsnReportingMTA, em, rejection)
}

// derefWorkspace converts the row's nullable workspace to the request field.
func derefWorkspace(id *uint) uint {
	if id == nil {
		return 0
	}
	return *id
}

// enhancedStatusFrom extracts an enhanced status code token from the reply
// text, falling back to the bare SMTP code mapped onto the general class
// (e.g. 550 → 5.5.0). Empty when neither is usable.
func enhancedStatusFrom(msg string, code int) string {
	if m := enhancedCodeRe.FindStringSubmatch(msg); m != nil {
		return m[1]
	}
	if code >= 500 && code < 600 {
		return "5.5.0"
	}
	if code >= 400 && code < 500 {
		return "4.4.0"
	}
	return ""
}

var enhancedCodeRe = regexp.MustCompile(`\b([245]\.\d{1,3}\.\d{1,3})\b`)

// originalMessageID extracts the Message-ID the failed message carried (used
// to thread References/In-Reply-To on the notification). Headers live on the
// row as JSON; a missing or unparsable header set yields "".
func originalMessageID(em *models.Email) string {
	if em.HeadersJSON == "" {
		return ""
	}
	var headers map[string]string
	if err := json.Unmarshal([]byte(em.HeadersJSON), &headers); err != nil {
		return ""
	}
	return headers["Message-ID"]
}

// outboundMessage builds the wire message for one email row. system_dsn
// rows (SF-10) carry the complete RFC 5322 multipart/report in TextBody -
// it crosses verbatim; everything else goes through the standard builder.
func (h *EmailSendHandler) outboundMessage(em *models.Email, prep *outgoingPrep) []byte {
	if models.IsSystemNotification(em.Provenance) && em.TextBody != "" {
		return []byte(em.TextBody)
	}
	return email.BuildMessage(em.Sender, prep.recipients, em.Subject, em.HTMLBody, em.TextBody, prep.attachments, prep.headers, em.ListUnsubscribeURL, em.ListUnsubscribeMailto, em.ListUnsubscribePost)
}

// handleSendSuccess finalizes a delivered email for either delivery mode:
// status sent, history event, webhook dispatch, contact stats, campaign
// message status. extraMeta merges delivery-mode-specific trace fields into
// the history metadata.
func (h *EmailSendHandler) handleSendSuccess(em *models.Email, smtpServer *models.SMTPServer, sharedServerID uint, campMsg *models.CampaignMessage, recipients []string, extraMeta map[string]any) {
	now := time.Now()
	em.Status = models.EmailStatusSent
	em.SentAt = &now
	em.ErrorMessage = ""
	_ = h.emailRepo.Update(em)
	// SF-08: close the per-recipient schedules as delivered (silent — the
	// sent event above is the delivery notification).
	h.queue.MarkDelivered(em.ID)
	metadata := h.eventMetadata(smtpServer, campMsg, sharedServerID, 0)
	for k, v := range extraMeta {
		metadata[k] = v
	}
	emailhistory.RecordSent(h.recorder, em, metadata)
	// Increment the shared server's success counter
	if sharedServerID != 0 && h.serverRepo != nil {
		go h.serverRepo.IncrementSentCount(sharedServerID)
	}
	if h.dispatcher != nil {
		h.dispatcher.Dispatch(em.UserID, em.WorkspaceID, "email.sent", em.UUID, em.Sender)
	}
	if h.onSent != nil {
		h.onSent()
	}
	if h.contactRepo != nil {
		go h.contactRepo.RecordSent(em.UserID, em.WorkspaceID, recipients)
	}
	if h.messageRepo != nil {
		if msg, err := h.messageRepo.FindByEmailID(em.ID); err == nil {
			_ = h.messageRepo.UpdateStatus(msg.ID, models.CampaignMsgSent, "")
		}
	}
	logger.Info("worker: email sent successfully", "id", em.ID)
}

// lookupDeliveryDomain resolves the sender domain's configuration row for the
// delivery-mode branch (OB-1): the workspace's row first, then the user's
// own. nil means no domain row — relay mode, the default.
func (h *EmailSendHandler) lookupDeliveryDomain(em *models.Email, senderAddr string) *models.Domain {
	if h.domainRepo == nil {
		return nil
	}
	d := senderDomain(senderAddr)
	if d == "" {
		return nil
	}
	if em.WorkspaceID != nil {
		if row, err := h.domainRepo.FindByWorkspaceAndDomain(*em.WorkspaceID, d); err == nil {
			return row
		}
	}
	if row, err := h.domainRepo.FindByUserIDAndDomain(em.UserID, d); err == nil {
		return row
	}
	return nil
}

// processDirect delivers a claimed email through the outbound MTA executor
// (ADR-001, OB-1): MX resolution, ESMTP with mandatory STARTTLS-when-offered,
// per-domain policy, durable attempt records — and a delivered status only
// from the MX 2xx. The message is built and DKIM-signed exactly like the
// relay path builds and signs it.
func (h *EmailSendHandler) processDirect(ctx context.Context, em *models.Email, domain *models.Domain) error {
	prep, ok := h.prepareOutgoing(ctx, em)
	if !ok {
		return nil
	}

	// Fail closed when the worker has no MTA executor (e.g. an older worker
	// binary): never silently fall back to the relay for a domain configured
	// direct.
	if h.mta == nil {
		h.markFailed(em, "direct delivery mode is configured for this domain but the MTA executor is not available on this worker")
		return nil
	}

	// SF-10: a system_dsn row's TextBody IS the complete RFC 5322
	// multipart/report message — send it verbatim instead of re-building.
	msg := h.outboundMessage(em, prep)
	// OB-2 (ADR-002 decision 4): the VERP bounce address is the envelope
	// sender when the return-path feature is on — bounces to it are matched
	// back to this message by the inbound receiver's DSN processor.
	// system_dsn rows carry a null reverse path (see envelopeSender), and
	// DKIM signs for the MAILER-DAEMON domain (the header From's domain).
	envelopeFrom := h.envelopeSender(em)
	senderDom := senderDomain(envelopeFrom)
	if models.IsSystemNotification(em.Provenance) {
		senderDom = senderDomain(em.Sender)
	}

	// DKIM signing (R-02): sign the final message for the sender's domain,
	// mirroring SMTPSender.Send's signing step. A signing error fails the
	// send (asynq retries); a missing key keeps the message unsigned.
	signer := email.CurrentDkimSigner()
	if signer != nil && senderDom != "" {
		signed, serr := signer.SignForDomain(msg, senderDom)
		if serr != nil {
			return h.handleSendFailure(em, nil, 0, prep.campMsg, fmt.Errorf("DKIM signing failed: %w", serr), nil)
		}
		msg = signed
	}

	res, err := h.mta.Deliver(ctx, h.deliverySpec(ctx, domain, senderDom), mta.Envelope{
		EmailID:     em.ID,
		WorkspaceID: em.WorkspaceID,
		From:        envelopeFrom,
		Recipients:  prep.recipients,
		Msg:         msg,
		RequireTLS:  em.RequireTLS,
	})
	if err != nil {
		// A fail-closed policy refusal (unverified sender domain) is a
		// configuration error, not a transient transport failure: record the
		// refusal attempt row (the executor did), mark failed, no asynq retry.
		var refusal *mta.PolicyRefusal
		if errors.As(err, &refusal) {
			h.markFailed(em, refusal.Reason)
			return nil
		}
		return h.handleSendFailure(em, nil, 0, prep.campMsg, err, mtaMetadata(res))
	}

	// Delivered = MX 2xx only (never on enqueue). The accepting MX host lands
	// on the row for traceability, like the relay hostname does.
	if res != nil && res.MXHost != "" {
		em.SMTPHostname = res.MXHost
	}
	h.handleSendSuccess(em, nil, 0, prep.campMsg, prep.recipients, mtaMetadata(res))
	return nil
}

// deliverySpec resolves the per-domain delivery configuration for one direct
// delivery (OB-1 policy + OB-6 W3 pool/warm-up). The pool's enabled member
// IPs replace the static bind IP as the selection candidates when the domain
// is assigned to a pool; the domain's active warm-up schedule rides along and
// the executor folds its cap into the hourly budget. A pool with no enabled
// members (or any resolution error) degrades to the static bind IP — a
// configuration failure must never turn into a missing source address.
func (h *EmailSendHandler) deliverySpec(_ context.Context, domain *models.Domain, senderDom string) mta.DeliverySpec {
	spec := mta.DeliverySpec{
		SenderDomain:   senderDom,
		DomainVerified: domain.OwnershipVerified,
		BindIP:         domain.OutboundBindIP,
		Policy:         mta.PolicyFor(domain),
	}
	if h.ipPools == nil {
		return spec
	}
	if domain.PoolID != nil {
		if ips := h.ipPools.EnabledMemberIPs(*domain.PoolID); len(ips) > 0 {
			spec.PoolIPs = ips
		}
	}
	if ws, err := h.ipPools.ActiveWarmupForDomain(domain.ID); err == nil && ws != nil {
		spec.Warmup = &mta.WarmupSchedule{
			StartVolume:     ws.StartVolume,
			DailyMultiplier: ws.DailyMultiplier,
			Days:            ws.Days,
			StartedAt:       ws.StartedAt,
		}
	}
	return spec
}

// mtaMetadata adds direct-delivery trace fields to history event metadata.
func mtaMetadata(res *mta.DeliveryResult) map[string]any {
	meta := map[string]any{"delivery_mode": "direct"}
	if res != nil {
		if res.MXHost != "" {
			meta["mx_host"] = res.MXHost
		}
		if res.Attempts > 0 {
			meta["mta_attempts"] = res.Attempts
		}
	}
	return meta
}

func (h *EmailSendHandler) markFailed(em *models.Email, reason string) {
	em.Status = models.EmailStatusFailed
	em.ErrorMessage = reason
	_ = h.emailRepo.Update(em)
	emailhistory.RecordFailed(h.recorder, em, reason, nil)
	// SF-08: the message finalized terminal on a non-retry path — close the
	// per-recipient schedules as cancelled and fire their notify emissions.
	h.queue.FinalizeEmail(em, reason)
	if h.dispatcher != nil {
		if h.dispatcher != nil {
			h.dispatcher.Dispatch(em.UserID, em.WorkspaceID, "email.failed", em.UUID, em.Sender)
		}
	}
	if h.onFailed != nil {
		h.onFailed()
	}
	if h.contactRepo != nil {
		go h.contactRepo.RecordFailed(em.UserID, em.WorkspaceID, em.Recipients)
	}
	if h.messageRepo != nil {
		if msg, err := h.messageRepo.FindByEmailID(em.ID); err == nil {
			_ = h.messageRepo.UpdateStatus(msg.ID, models.CampaignMsgFailed, reason)
		}
	}
}

// eventMetadata builds the denormalized metadata carried on sent/failed
// history events: which server delivered (or rejected) the message, the
// campaign it belongs to, and the retry state at the time of the event.
func (h *EmailSendHandler) eventMetadata(smtpServer *models.SMTPServer, campMsg *models.CampaignMessage, sharedServerID uint, retryCount int) map[string]any {
	metadata := map[string]any{}
	if smtpServer != nil && smtpServer.Host != "" {
		metadata["smtp_hostname"] = smtpServer.Host
	}
	if campMsg != nil && campMsg.CampaignID != 0 {
		metadata["campaign_id"] = campMsg.CampaignID
	}
	if sharedServerID != 0 {
		metadata["shared_server_id"] = sharedServerID
	}
	if retryCount > 0 {
		metadata["retry_count"] = retryCount
	}
	return metadata
}

// permanentRejection reports whether err represents a permanent recipient
// rejection (a 5xx reply at RCPT TO, e.g. 550 user unknown) that the R-05
// classifier should look at. Transient errors (4xx), connection failures, and
// failures at other SMTP stages (MAIL FROM, DATA) return false so they keep
// retrying. Whether the rejection actually suppresses is decided by the
// classifier (see ProcessTask): only permanent classes (hard_bounce,
// invalid_recipient) suppress.
func permanentRejection(err error) (*email.SendError, bool) {
	var se *email.SendError
	if errors.As(err, &se) && se.Permanent() && se.Stage == "RCPT TO" && se.Recipient != "" {
		return se, true
	}
	return nil, false
}

// handlePermanentRejection records a hard bounce, adds the recipient to the
// suppression list (idempotently) and marks the email failed without retrying.
// Called when the receiving server permanently rejects a recipient and the
// R-05 classifier judged the class permanent (hard_bounce, invalid_recipient).
// The classification lands on the bounce record's Reason field and in both
// timeline events' metadata.
func (h *EmailSendHandler) handlePermanentRejection(em *models.Email, se *email.SendError, cls provider_events.Classification) {
	reason := se.Msg
	if reason == "" {
		reason = se.Error()
	}
	// R-05: the classifier verdict travels with the record — on the bounce
	// row (Reason) and on the timeline (metadata) — so analytics can group
	// failures by cause without re-parsing SMTP text.
	classifiedReason := string(cls) + ": " + reason
	metadata := map[string]any{
		"smtp_code":      se.Code,
		"smtp_stage":     se.Stage,
		"recipient":      se.Recipient,
		"classification": string(cls),
	}

	// Record a hard bounce for audit/metrics.
	if h.bounceRepo != nil {
		bounce := &models.Bounce{
			UserID:      em.UserID,
			WorkspaceID: em.WorkspaceID,
			EmailID:     em.ID,
			Recipient:   se.Recipient,
			Type:        models.BounceTypeHard,
			Reason:      classifiedReason,
		}
		if err := h.bounceRepo.Create(bounce); err == nil {
			metrics.IncrementBounce(string(models.BounceTypeHard))
		}
	}

	// Add to the suppression list (idempotent — ignore "already suppressed").
	if h.suppressionRepo != nil {
		suppression := &models.Suppression{
			UserID:      em.UserID,
			WorkspaceID: em.WorkspaceID,
			Email:       se.Recipient,
			Reason:      fmt.Sprintf("auto-suppressed: SMTP %d %s", se.Code, reason),
		}
		if err := h.suppressionRepo.Upsert(suppression); err == nil {
			metrics.IncrementSuppression()
		}
	}

	em.Status = models.EmailStatusFailed
	em.ErrorMessage = se.Error()
	_ = h.emailRepo.Update(em)
	emailhistory.RecordFailed(h.recorder, em, em.ErrorMessage, metadata)
	// SF-08: this recipient is permanently out — close its schedule row as
	// exhausted. Silent on purpose: the message-level events above (failure,
	// bounce, webhook, optional SF-10 DSN) already notify, and the row-level
	// notify emission would double-fire them.
	h.queue.MarkRecipientRejected(em, se.Recipient, reason)
	// A permanent-class rejection is a hard bounce: record it as such on the
	// timeline. The stable provider event id dedups replays of the same task.
	emailhistory.RecordBounced(h.recorder, em, classifiedReason,
		fmt.Sprintf("smtp:%d:%s", se.Code, se.Recipient),
		metadata)

	// email.bounced automation trigger: resolve the subscriber so the engine
	// can enroll matching automations (nil repo/engine skips silently).
	if h.automations != nil && h.subscriberRepo != nil {
		if sub, serr := h.subscriberRepo.FindByEmail(repositories.ResourceScope{
			UserID:      em.UserID,
			WorkspaceID: em.WorkspaceID,
		}, se.Recipient); serr == nil {
			automation.RecordBouncedTrigger(h.automations, sub)
		}
	}

	if h.dispatcher != nil {
		h.dispatcher.Dispatch(em.UserID, em.WorkspaceID, "email.failed", em.UUID, em.Sender)
	}
	if h.onFailed != nil {
		h.onFailed()
	}
	if h.contactRepo != nil {
		go h.contactRepo.RecordFailed(em.UserID, em.WorkspaceID, em.Recipients)
	}
	if h.messageRepo != nil {
		if msg, err := h.messageRepo.FindByEmailID(em.ID); err == nil {
			_ = h.messageRepo.UpdateStatus(msg.ID, models.CampaignMsgFailed, reason)
		}
	}
}

// senderDomain extracts the domain part of an email address.
func senderDomain(addr string) string {
	parts := strings.SplitN(addr, "@", 2)
	if len(parts) != 2 {
		return ""
	}
	return strings.ToLower(parts[1])
}

// ExhaustedErrorHandler marks emails as permanently failed when Asynq exhausts
// all retries. It implements asynq.ErrorHandler.
type ExhaustedErrorHandler struct {
	emailRepo  *repositories.EmailRepository
	dispatcher *webhook.Dispatcher
	recorder   *emailhistory.Recorder
	onFailed   func()
	// SF-10: RFC 3464 notification seam — retries exhausted is the terminal
	// bounce for locally-originated mail.
	dsnMailer       email.DSNMailer
	dsnEnabled      bool
	dsnReportingMTA string
}

func NewExhaustedErrorHandler(emailRepo *repositories.EmailRepository, dispatcher *webhook.Dispatcher, onFailed func()) *ExhaustedErrorHandler {
	return &ExhaustedErrorHandler{
		emailRepo:  emailRepo,
		dispatcher: dispatcher,
		onFailed:   onFailed,
	}
}

// SetRecorder wires the message-history event recorder. Nil (the default)
// disables recording.
func (e *ExhaustedErrorHandler) SetRecorder(r *emailhistory.Recorder) {
	e.recorder = r
}

// SetDSN wires the SF-10 notification seam (POSTA_DSN_ENABLED gates it).
func (e *ExhaustedErrorHandler) SetDSN(m email.DSNMailer, enabled bool, reportingMTA string) {
	e.dsnMailer = m
	e.dsnEnabled = enabled
	if reportingMTA != "" {
		e.dsnReportingMTA = reportingMTA
	}
}

func (e *ExhaustedErrorHandler) HandleError(_ context.Context, t *asynq.Task, err error) {
	if t.Type() != TypeEmailSend {
		return
	}
	var payload EmailSendPayload
	if jsonErr := json.Unmarshal(t.Payload(), &payload); jsonErr != nil {
		logger.Error("exhausted handler: failed to unmarshal payload", "error", jsonErr)
		return
	}
	em, findErr := e.emailRepo.FindByID(payload.EmailID)
	if findErr != nil {
		return
	}
	em.Status = models.EmailStatusFailed
	em.ErrorMessage = fmt.Sprintf("permanently failed after retries: %v", err)
	_ = e.emailRepo.Update(em)
	emailhistory.RecordFailed(e.recorder, em, em.ErrorMessage, map[string]any{"retry_count": em.RetryCount})
	e.dispatcher.Dispatch(em.UserID, em.WorkspaceID, "email.failed", em.UUID, em.Sender)
	// SF-10: retries exhausted is the terminal bounce — the sender learns
	// through an RFC 3464 notification (system rows never notify).
	emitDSNFor(e.dsnMailer, e.dsnEnabled, e.dsnReportingMTA, em, nil)
	if e.onFailed != nil {
		e.onFailed()
	}
	logger.Error("worker: email permanently failed", "id", em.ID, "error", err)
}

// emitDSNFor builds and enqueues the RFC 3464 notification for one terminally
// failed row (SF-10). Shared by the send handler and the exhausted-error
// handler; rejection may be nil (exhaustion without a live SMTP verdict).
func emitDSNFor(m email.DSNMailer, enabled bool, reportingMTA string, em *models.Email, rejection *email.SendError) {
	if m == nil || !enabled {
		return
	}
	if em.Provenance == models.EmailProvenanceSystemForward || models.IsSystemNotification(em.Provenance) {
		// The double-bounce stop: system copies and DSNs never notify.
		return
	}
	status := ""
	diagnostic := ""
	remoteMTA := ""
	if rejection != nil {
		diagnostic = rejection.Msg
		remoteMTA = em.SMTPHostname
		status = enhancedStatusFrom(rejection.Msg, rejection.Code)
	} else {
		// Exhaustion without a live verdict: carry the stored error text and
		// whatever enhanced code the remote quoted into it.
		diagnostic = em.ErrorMessage
		status = enhancedStatusFrom(em.ErrorMessage, 0)
	}
	rcpts := make([]email.DSNRecipient, 0, len(em.Recipients))
	for _, r := range em.Recipients {
		rcpts = append(rcpts, email.DSNRecipient{
			Recipient:  r,
			Action:     "failed",
			Status:     status,
			Diagnostic: diagnostic,
			RemoteMTA:  remoteMTA,
		})
	}
	req := &email.DSNRequest{
		UserID:            em.UserID,
		WorkspaceID:       derefWorkspace(em.WorkspaceID),
		ReportingMTA:      reportingMTA,
		Sender:            email.EnvelopeAddress(em.Sender),
		OriginalSubject:   em.Subject,
		OriginalMessageID: originalMessageID(em),
		Recipients:        rcpts,
	}
	if _, err := m.SendDSN(context.Background(), req); err != nil {
		logger.Error("worker: DSN generation failed", "id", em.ID, "error", err)
	} else {
		logger.Info("worker: DSN generated for permanently failed mail", "id", em.ID, "sender", req.Sender)
	}
}

// AutomationRunHandler processes automation:run tasks by advancing one journey
// through the automation engine.
type AutomationRunHandler struct {
	engine *automation.Engine
}

// NewAutomationRunHandler wraps an engine for the asynq mux.
func NewAutomationRunHandler(engine *automation.Engine) *AutomationRunHandler {
	return &AutomationRunHandler{engine: engine}
}

// ProcessTask executes the journey named in the payload. Returning an error
// lets asynq retry the task — correct here: the engine's journey-level CAS
// makes a re-run after an infra blip safe, while per-node failures and retries
// are handled inside the engine (which returns nil for them).
func (h *AutomationRunHandler) ProcessTask(ctx context.Context, t *asynq.Task) error {
	var payload AutomationRunPayload
	if err := json.Unmarshal(t.Payload(), &payload); err != nil {
		return fmt.Errorf("failed to unmarshal automation run payload: %w", err)
	}
	return h.engine.ExecuteJourney(ctx, payload.JourneyID)
}
