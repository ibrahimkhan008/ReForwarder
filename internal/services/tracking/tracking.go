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

package tracking

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/storage/repositories"
)

// defaultWebViewTTL bounds how long a hosted "view in browser" link stays valid.
// A web-view link exposes full message content, so unlike unsubscribe tokens it
// carries an expiry.
const defaultWebViewTTL = 90 * 24 * time.Hour

// Service handles link rewriting and pixel injection for campaign emails.
type Service struct {
	repo    *repositories.TrackingRepository
	baseURL string // e.g. "https://posta.example.com"
	hmacKey []byte

	// findOrCreateLink persists the hash→URL mapping behind a click-tracking
	// redirect. It defaults to repo.FindOrCreateLink and is a field only so
	// tests can stub persistence without a database.
	findOrCreateLink func(campaignID uint, originalURL, hash string) (*models.TrackedLink, error)

	// RF-F029 per-workspace custom tracking domains. The URL builders below
	// receive message/campaign/email identifiers, not workspaces, so the
	// owning workspace is resolved first (workspaceIDOf / workspaceIDOfMail)
	// and then the workspace's verified tracking-domain base URL, if any
	// (trackingDomain). All three are wired to the tracking repository in
	// NewService and are nil when there is no repository — every nil or failed
	// resolution falls back to the instance base URL, so a lookup problem can
	// never break a send and the historic behavior is exactly preserved.
	workspaceIDOf     func(kind scopeKind, id uint) uint
	workspaceIDOfMail func(emailUUID string) uint
	trackingDomain    func(workspaceID uint) string

	// baseCache memoizes "kind:id" → resolved base URL for cacheTTL so a batch
	// send resolves the workspace (and its tracking domain) once per message,
	// not once per URL. cacheTTL <= 0 (tests) disables the cache.
	mu        sync.Mutex
	baseCache map[string]baseCacheEntry
	cacheTTL  time.Duration
}

// scopeKind classifies which table a URL builder's identifier addresses, so
// the workspace behind it can be resolved for the per-workspace tracking
// domain (RF-F029).
type scopeKind string

const (
	scopeCampaign  scopeKind = "campaign"   // campaigns.id
	scopeMessage   scopeKind = "message"    // campaign_messages.id
	scopeEmailID   scopeKind = "email-id"   // emails.id
	scopeEmailUUID scopeKind = "email-uuid" // emails.uuid
	scopeList      scopeKind = "list"       // subscriber_lists.id
)

const (
	// baseURLCacheTTL bounds how long a resolved workspace base URL is reused.
	// Verifying (or un-verifying) a tracking domain therefore takes up to this
	// long to affect newly generated URLs — documented in
	// docs/docs/operations/tracking-domains.md.
	baseURLCacheTTL = 2 * time.Minute
	// baseURLCacheMaxKeys bounds the cache; one batch send contributes a
	// handful of keys per message. On overflow the map is dropped wholesale —
	// correctness is unaffected, the next lookups just re-query.
	baseURLCacheMaxKeys = 10000
)

type baseCacheEntry struct {
	base    string
	expires time.Time
}

func NewService(repo *repositories.TrackingRepository, baseURL string, hmacKey []byte) *Service {
	s := &Service{
		repo:             repo,
		baseURL:          strings.TrimRight(baseURL, "/"),
		hmacKey:          hmacKey,
		findOrCreateLink: repo.FindOrCreateLink,
		baseCache:        make(map[string]baseCacheEntry),
		cacheTTL:         baseURLCacheTTL,
	}
	if repo != nil {
		s.workspaceIDOf = func(kind scopeKind, id uint) uint {
			switch kind {
			case scopeCampaign:
				return repo.WorkspaceIDByCampaignID(id)
			case scopeMessage:
				return repo.WorkspaceIDByMessageID(id)
			case scopeEmailID:
				return repo.WorkspaceIDByEmailID(id)
			case scopeList:
				return repo.WorkspaceIDByListID(id)
			}
			return 0
		}
		s.workspaceIDOfMail = repo.WorkspaceIDByEmailUUID
		s.trackingDomain = repo.TrackingDomainBaseURL
	}
	return s
}

// baseURLForResource resolves the base URL for the workspace owning the given
// resource: the workspace's verified custom tracking domain when it has one,
// the instance base URL otherwise (RF-F029). The resolution result is cached.
func (s *Service) baseURLForResource(kind scopeKind, id uint) string {
	key := string(kind) + ":" + strconv.FormatUint(uint64(id), 10)
	if base, ok := s.cachedBase(key); ok {
		return base
	}
	wsID := uint(0)
	if s.workspaceIDOf != nil {
		wsID = s.workspaceIDOf(kind, id)
	}
	base := s.baseURLForWorkspace(wsID)
	s.storeBase(key, base)
	return base
}

// baseURLForEmailUUID is baseURLForResource for identifiers that are opaque
// email UUIDs rather than numeric ids.
func (s *Service) baseURLForEmailUUID(emailUUID string) string {
	key := string(scopeEmailUUID) + ":" + emailUUID
	if base, ok := s.cachedBase(key); ok {
		return base
	}
	wsID := uint(0)
	if s.workspaceIDOfMail != nil {
		wsID = s.workspaceIDOfMail(emailUUID)
	}
	base := s.baseURLForWorkspace(wsID)
	s.storeBase(key, base)
	return base
}

// baseURLForWorkspace maps a workspace to its URL base: the verified custom
// tracking domain (https is assumed — the reverse proxy terminates TLS for the
// tracking hostname) or the instance base URL. workspaceID 0 means "unknown"
// and always falls back.
func (s *Service) baseURLForWorkspace(workspaceID uint) string {
	if workspaceID == 0 || s.trackingDomain == nil {
		return s.baseURL
	}
	if custom := s.trackingDomain(workspaceID); custom != "" {
		return custom
	}
	return s.baseURL
}

func (s *Service) cachedBase(key string) (string, bool) {
	if s.cacheTTL <= 0 {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.baseCache[key]
	if !ok || time.Now().After(entry.expires) {
		return "", false
	}
	return entry.base, true
}

func (s *Service) storeBase(key, base string) {
	if s.cacheTTL <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.baseCache) >= baseURLCacheMaxKeys {
		s.baseCache = make(map[string]baseCacheEntry)
	}
	s.baseCache[key] = baseCacheEntry{base: base, expires: time.Now().Add(s.cacheTTL)}
}

// (?i) makes the href match case-insensitive so HREF="…" still matches.
var linkRegex = regexp.MustCompile(`(?i)href\s*=\s*["'](https?://[^"']+)["']`)

// ProcessHTML rewrites links for click tracking and injects the open tracking pixel.
func (s *Service) ProcessHTML(html string, campaignID uint, messageID uint) string {
	html = s.RewriteLinksForClicks(html, campaignID, messageID)
	return s.InjectOpenPixel(html, messageID)
}

// ContainsTracking reports whether html already carries Posta's signed
// tracking (an open pixel or a click redirect), so callers can skip
// re-processing content that was tracked earlier — campaign mail, for
// instance, is tracked once at batch time with campaign-message URLs.
func ContainsTracking(html string) bool {
	if html == "" {
		return false
	}
	return strings.Contains(html, "/t/o/") && strings.Contains(html, "?sig=")
}

// RewriteLinksForClicks rewrites http(s) links in campaign HTML to signed
// click-tracking redirect URLs keyed on the campaign message id. Campaigns
// sent with click tracking disabled never call this, so their original URLs
// are preserved byte-for-byte.
func (s *Service) RewriteLinksForClicks(html string, campaignID uint, messageID uint) string {
	// The base URL varies per workspace (RF-F029); the signed tokens do not.
	base := s.baseURLForResource(scopeCampaign, campaignID)
	return s.rewriteLinks(html, base, func(originalURL string) (string, bool) {
		hash := hashLink(campaignID, originalURL)
		if _, err := s.findOrCreateLink(campaignID, originalURL, hash); err != nil {
			return "", false
		}
		return s.clickURLWithBase(base, messageID, hash), true
	})
}

// ProcessHTMLEmail is ProcessHTML for a transactional (non-campaign) email:
// links are rewritten and the pixel injected with URLs keyed on the email
// UUID instead of a campaign message id.
func (s *Service) ProcessHTMLEmail(html, emailUUID string) string {
	html = s.RewriteLinksForClicksEmail(html, emailUUID)
	return s.InjectOpenPixelEmail(html, emailUUID)
}

// RewriteLinksForClicksEmail rewrites http(s) links to signed click-tracking
// redirect URLs keyed on the email UUID. Our own /t/ system links and
// non-http schemes are left untouched.
func (s *Service) RewriteLinksForClicksEmail(html, emailUUID string) string {
	base := s.baseURLForEmailUUID(emailUUID)
	return s.rewriteLinks(html, base, func(originalURL string) (string, bool) {
		trackedURL, err := s.clickURLEmailWithBase(base, emailUUID, originalURL)
		if err != nil {
			return "", false
		}
		return trackedURL, true
	})
}

// rewriteLinks applies build to every http(s) href in html and swaps it for
// the returned tracked URL. URLs that already point at our own tracking
// endpoints and non-http schemes are skipped; when build reports failure the
// original URL is preserved byte-for-byte. baseURL is the resolved base of
// the workspace the content belongs to (RF-F029) — its /t/ prefix and the
// instance one are both treated as "already tracked".
func (s *Service) rewriteLinks(html, baseURL string, build func(originalURL string) (string, bool)) string {
	if html == "" {
		return html
	}

	instancePrefix := s.baseURL + "/t/"
	trackingPrefix := baseURL + "/t/"

	return linkRegex.ReplaceAllStringFunc(html, func(match string) string {
		sub := linkRegex.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		originalURL := sub[1]

		// Skip URLs that are already our own tracking endpoints. The previous
		// `Contains("/t/")` check accidentally skipped any legitimate link
		// whose path segment contained "/t/" (e.g. blog posts). Both the
		// workspace's base and the instance base count, so content tracked
		// before a tracking-domain switch is never double-wrapped.
		if strings.HasPrefix(originalURL, trackingPrefix) ||
			strings.HasPrefix(originalURL, instancePrefix) {
			return match
		}
		// Skip non-http schemes that slipped through the regex bound (defense-in-depth).
		lower := strings.ToLower(originalURL)
		if strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "tel:") {
			return match
		}

		trackedURL, ok := build(originalURL)
		if !ok {
			return match
		}
		return strings.Replace(match, originalURL, trackedURL, 1)
	})
}

// InjectOpenPixel injects the open tracking pixel before </body>. The URL is
// HMAC-signed so metrics can't be inflated by a third party hitting the
// predictable /t/o/<msg_id> path. Open tracking is independent of click
// tracking: campaigns sent with click tracking disabled still get the pixel.
func (s *Service) InjectOpenPixel(html string, messageID uint) string {
	if html == "" {
		return html
	}

	pixel := fmt.Sprintf(`<img src="%s" width="1" height="1" alt="" style="display:none" />`, s.OpenURL(messageID))
	if strings.Contains(html, "</body>") {
		return strings.Replace(html, "</body>", pixel+"</body>", 1)
	}
	return html + pixel
}

// OpenURL builds a signed open-tracking pixel URL. The base URL is the
// workspace's (RF-F029); the signature covers the message id only, never the
// base, so tokens are identical regardless of which domain serves them.
func (s *Service) OpenURL(messageID uint) string {
	return s.openURLWithBase(s.baseURLForResource(scopeMessage, messageID), messageID)
}

// ClickURL builds a signed click-tracking redirect URL.
func (s *Service) ClickURL(messageID uint, hash string) string {
	return s.clickURLWithBase(s.baseURLForResource(scopeMessage, messageID), messageID, hash)
}

// OpenURLEmail builds a signed open-tracking pixel URL keyed on the email
// UUID — the transactional counterpart of OpenURL, whose URLs key on a
// campaign message id. The "open-email:" payload prefix distinguishes the two
// signature kinds so a token of one kind verifies only against its own.
func (s *Service) OpenURLEmail(emailUUID string) (string, error) {
	if emailUUID == "" {
		return "", errors.New("email UUID is required")
	}
	return s.openURLEmailWithBase(s.baseURLForEmailUUID(emailUUID), emailUUID)
}

// ClickURLEmail builds a signed click-tracking redirect URL keyed on the email
// UUID. The destination URL is persisted in the shared link table (hash → URL)
// so the redirect handler resolves it the same way it resolves campaign links.
func (s *Service) ClickURLEmail(emailUUID, originalURL string) (string, error) {
	if emailUUID == "" {
		return "", errors.New("email UUID is required")
	}
	if originalURL == "" {
		return "", errors.New("destination URL is required")
	}
	return s.clickURLEmailWithBase(s.baseURLForEmailUUID(emailUUID), emailUUID, originalURL)
}

// InjectOpenPixelEmail injects the open-tracking pixel before </body> with a
// URL keyed on the email UUID. Open tracking is independent of click tracking.
func (s *Service) InjectOpenPixelEmail(html, emailUUID string) string {
	if html == "" || emailUUID == "" {
		return html
	}

	pixelURL, err := s.openURLEmailWithBase(s.baseURLForEmailUUID(emailUUID), emailUUID)
	if err != nil {
		return html
	}
	pixel := fmt.Sprintf(`<img src="%s" width="1" height="1" alt="" style="display:none" />`, pixelURL)
	if strings.Contains(html, "</body>") {
		return strings.Replace(html, "</body>", pixel+"</body>", 1)
	}
	return html + pixel
}

// openURLWithBase / clickURLWithBase / openURLEmailWithBase /
// clickURLEmailWithBase build the /t/* URLs against an explicit base URL —
// the instance domain or the workspace's verified tracking domain (RF-F029).
// The signed token in each URL is computed exactly as before, so it is
// byte-identical no matter which base the URL carries.

func (s *Service) openURLWithBase(baseURL string, messageID uint) string {
	return fmt.Sprintf("%s/t/o/%d.gif?sig=%s", baseURL, messageID, s.signOpen(messageID))
}

func (s *Service) clickURLWithBase(baseURL string, messageID uint, hash string) string {
	return fmt.Sprintf("%s/t/c/%d/%s?sig=%s", baseURL, messageID, hash, s.signClick(messageID, hash))
}

func (s *Service) openURLEmailWithBase(baseURL, emailUUID string) (string, error) {
	if emailUUID == "" {
		return "", errors.New("email UUID is required")
	}
	return fmt.Sprintf("%s/t/o/%s.gif?sig=%s", baseURL, emailUUID, s.signOpenEmail(emailUUID)), nil
}

func (s *Service) clickURLEmailWithBase(baseURL, emailUUID, originalURL string) (string, error) {
	if emailUUID == "" {
		return "", errors.New("email UUID is required")
	}
	if originalURL == "" {
		return "", errors.New("destination URL is required")
	}
	hash := hashLink(0, originalURL)
	if _, err := s.findOrCreateLink(0, originalURL, hash); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s/t/c/%s/%s?sig=%s", baseURL, emailUUID, hash, s.signClickEmail(emailUUID, hash)), nil
}

// VerifyOpenEmailSig checks an email-keyed open-tracking signature.
func (s *Service) VerifyOpenEmailSig(emailUUID, sig string) bool {
	return hmac.Equal([]byte(sig), []byte(s.signOpenEmail(emailUUID)))
}

// VerifyClickEmailSig checks an email-keyed click-tracking signature.
func (s *Service) VerifyClickEmailSig(emailUUID, hash, sig string) bool {
	return hmac.Equal([]byte(sig), []byte(s.signClickEmail(emailUUID, hash)))
}

func (s *Service) signOpenEmail(emailUUID string) string {
	mac := hmac.New(sha256.New, s.hmacKey)
	_, _ = fmt.Fprintf(mac, "open-email:%s", emailUUID)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:16])
}

func (s *Service) signClickEmail(emailUUID, hash string) string {
	mac := hmac.New(sha256.New, s.hmacKey)
	_, _ = fmt.Fprintf(mac, "click-email:%s:%s", emailUUID, hash)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:16])
}

// VerifyOpenSig checks an open-tracking signature.
func (s *Service) VerifyOpenSig(messageID uint, sig string) bool {
	return hmac.Equal([]byte(sig), []byte(s.signOpen(messageID)))
}

// VerifyClickSig checks a click-tracking signature.
func (s *Service) VerifyClickSig(messageID uint, hash, sig string) bool {
	return hmac.Equal([]byte(sig), []byte(s.signClick(messageID, hash)))
}

func (s *Service) signOpen(messageID uint) string {
	mac := hmac.New(sha256.New, s.hmacKey)
	_, _ = fmt.Fprintf(mac, "open:%d", messageID)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:16])
}

func (s *Service) signClick(messageID uint, hash string) string {
	mac := hmac.New(sha256.New, s.hmacKey)
	_, _ = fmt.Fprintf(mac, "click:%d:%s", messageID, hash)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:16])
}

// SignUnsubscribeToken creates an HMAC-signed token encoding the message ID.
func (s *Service) SignUnsubscribeToken(messageID uint) string {
	payload := strconv.FormatUint(uint64(messageID), 10)
	mac := hmac.New(sha256.New, s.hmacKey)
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + sig
}

// VerifyUnsubscribeToken verifies the HMAC token and returns the message ID.
func (s *Service) VerifyUnsubscribeToken(token string) (uint, error) {
	parts := strings.SplitN(token, ".", 2)
	if len(parts) != 2 {
		return 0, errors.New("invalid token format")
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return 0, errors.New("invalid token encoding")
	}
	payload := string(payloadBytes)

	mac := hmac.New(sha256.New, s.hmacKey)
	mac.Write(payloadBytes)
	expectedSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(parts[1]), []byte(expectedSig)) {
		return 0, errors.New("invalid token signature")
	}

	id, err := strconv.ParseUint(payload, 10, 64)
	if err != nil {
		return 0, errors.New("invalid message ID in token")
	}
	return uint(id), nil
}

// UnsubscribeURL generates the unsubscribe URL for a campaign message.
func (s *Service) UnsubscribeURL(messageID uint) string {
	return fmt.Sprintf("%s/t/u/%s", s.baseURLForResource(scopeMessage, messageID), s.SignUnsubscribeToken(messageID))
}

// SignTxUnsubscribeToken creates an HMAC-signed token encoding a transactional
// email ID. The "tx:" prefix distinguishes it from campaign-message tokens so
// the two token kinds can't be confused or replayed against the wrong handler.
func (s *Service) SignTxUnsubscribeToken(emailID uint) string {
	payload := "tx:" + strconv.FormatUint(uint64(emailID), 10)
	mac := hmac.New(sha256.New, s.hmacKey)
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + sig
}

// VerifyTxUnsubscribeToken verifies a transactional unsubscribe
func (s *Service) VerifyTxUnsubscribeToken(token string) (uint, error) {
	parts := strings.SplitN(token, ".", 2)
	if len(parts) != 2 {
		return 0, errors.New("invalid token format")
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return 0, errors.New("invalid token encoding")
	}
	mac := hmac.New(sha256.New, s.hmacKey)
	mac.Write(payloadBytes)
	expectedSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(parts[1]), []byte(expectedSig)) {
		return 0, errors.New("invalid token signature")
	}
	payload := string(payloadBytes)
	if !strings.HasPrefix(payload, "tx:") {
		return 0, errors.New("wrong token kind")
	}
	id, err := strconv.ParseUint(payload[3:], 10, 64)
	if err != nil {
		return 0, errors.New("invalid email ID in token")
	}
	return uint(id), nil
}

// TxUnsubscribeURL returns the public one-click unsubscribe URL for a
// transactional email. Suitable for RFC 8058 List-Unsubscribe-Post headers.
func (s *Service) TxUnsubscribeURL(emailID uint) string {
	return fmt.Sprintf("%s/t/u/tx/%s", s.baseURLForResource(scopeEmailID, emailID), s.SignTxUnsubscribeToken(emailID))
}

// SignWebViewToken creates an HMAC-signed token for the hosted "view in browser"
// page. The payload encodes the opaque Email UUID (non-enumerable) plus an expiry,
// and a "view:" prefix binds the token kind so it can't be replayed against the
// unsubscribe handlers.
func (s *Service) SignWebViewToken(emailUUID string, ttl time.Duration) string {
	exp := time.Now().Add(ttl).Unix()
	payload := fmt.Sprintf("view:%s:%d", emailUUID, exp)
	mac := hmac.New(sha256.New, s.hmacKey)
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + sig
}

// VerifyWebViewToken verifies the HMAC token, checks the expiry, and returns the
// Email UUID it encodes.
func (s *Service) VerifyWebViewToken(token string) (string, error) {
	parts := strings.SplitN(token, ".", 2)
	if len(parts) != 2 {
		return "", errors.New("invalid token format")
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", errors.New("invalid token encoding")
	}
	mac := hmac.New(sha256.New, s.hmacKey)
	mac.Write(payloadBytes)
	expectedSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(parts[1]), []byte(expectedSig)) {
		return "", errors.New("invalid token signature")
	}
	payload := string(payloadBytes)
	if !strings.HasPrefix(payload, "view:") {
		return "", errors.New("wrong token kind")
	}
	rest := payload[len("view:"):]
	sep := strings.LastIndex(rest, ":")
	if sep <= 0 {
		return "", errors.New("invalid token payload")
	}
	emailUUID := rest[:sep]
	exp, err := strconv.ParseInt(rest[sep+1:], 10, 64)
	if err != nil {
		return "", errors.New("invalid token expiry")
	}
	if time.Now().Unix() > exp {
		return "", errors.New("token expired")
	}
	return emailUUID, nil
}

// WebViewURL returns the public "view in browser" URL for a transactional or
// campaign email, keyed by its opaque UUID. Returns "" for an empty UUID.
func (s *Service) WebViewURL(emailUUID string) string {
	if emailUUID == "" {
		return ""
	}
	return fmt.Sprintf("%s/t/v/%s", s.baseURLForEmailUUID(emailUUID), s.SignWebViewToken(emailUUID, defaultWebViewTTL))
}

// defaultDOIConfirmTTL bounds how long a double-opt-in confirmation link
// stays redeemable (RF-F075). Resending mints a fresh token, so a bounded
// window costs nothing; 72 hours matches common transactional confirm links.
const defaultDOIConfirmTTL = 72 * time.Hour

// SignDOIConfirmToken creates an HMAC-signed token binding one (list,
// subscriber) pair to a double-opt-in confirmation window (RF-F075). The
// "doi:" prefix separates the token kind from the unsubscribe and web-view
// tokens so none can be replayed against another handler, and the expiry
// rides the signed payload — no server-side state.
func (s *Service) SignDOIConfirmToken(listID, subscriberID uint, ttl time.Duration) string {
	exp := time.Now().Add(ttl).Unix()
	payload := fmt.Sprintf("doi:%d:%d:%d", listID, subscriberID, exp)
	mac := hmac.New(sha256.New, s.hmacKey)
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + sig
}

// VerifyDOIConfirmToken verifies the HMAC signature, the token kind, and the
// expiry, returning the (list, subscriber) pair the token confirms.
func (s *Service) VerifyDOIConfirmToken(token string) (listID, subscriberID uint, err error) {
	parts := strings.SplitN(token, ".", 2)
	if len(parts) != 2 {
		return 0, 0, errors.New("invalid token format")
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return 0, 0, errors.New("invalid token encoding")
	}
	mac := hmac.New(sha256.New, s.hmacKey)
	mac.Write(payloadBytes)
	expectedSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(parts[1]), []byte(expectedSig)) {
		return 0, 0, errors.New("invalid token signature")
	}
	payload := string(payloadBytes)
	if !strings.HasPrefix(payload, "doi:") {
		return 0, 0, errors.New("wrong token kind")
	}
	fields := strings.Split(payload[len("doi:"):], ":")
	if len(fields) != 3 {
		return 0, 0, errors.New("invalid token payload")
	}
	lid, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil {
		return 0, 0, errors.New("invalid list ID in token")
	}
	sid, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil {
		return 0, 0, errors.New("invalid subscriber ID in token")
	}
	exp, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil {
		return 0, 0, errors.New("invalid token expiry")
	}
	if time.Now().Unix() > exp {
		return 0, 0, errors.New("token expired")
	}
	return uint(lid), uint(sid), nil
}

// DOIConfirmURL returns the public hosted confirmation URL for one pending
// (list, subscriber) membership (RF-F075). The path is /t/confirm/, distinct
// from the click-tracking /t/c/ prefix.
func (s *Service) DOIConfirmURL(listID, subscriberID uint) string {
	return fmt.Sprintf("%s/t/confirm/%s", s.baseURLForResource(scopeList, listID), s.SignDOIConfirmToken(listID, subscriberID, defaultDOIConfirmTTL))
}

// hashLink generates a deterministic hash for a campaign + URL combination.
func hashLink(campaignID uint, url string) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d:%s", campaignID, url)
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// RF-F029 per-workspace custom tracking domains: hostname normalization, the
// TXT ownership record, and the verification state machine that the workspace
// settings handler drives. The scheme mirrors sender-domain ownership
// verification (internal/services/domain/verifier.go checks a
// "posta-verification=" TXT record); a tracking hostname carries its own
// "posta-tracking=" record so the two purposes stay distinguishable.

// trackingDomainTXTPrefix is the TXT record value prefix proving control of a
// custom tracking hostname.
const trackingDomainTXTPrefix = "posta-tracking="

// trackingDomainRe matches a plain hostname (RFC 1123 labels) with at least
// one dot — the shape a CNAME-able tracking hostname must have.
var trackingDomainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// TrackingDomainTXTRecord returns the DNS TXT record value the workspace must
// publish on the tracking hostname for verification to succeed.
func TrackingDomainTXTRecord(token string) string {
	return trackingDomainTXTPrefix + token
}

// GenerateTrackingDomainToken mints the random per-workspace token published
// in the tracking-domain TXT record. 128 bits of entropy rendered as 32 hex
// characters, the same shape as the sender-domain verification tokens.
func GenerateTrackingDomainToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// The caller stores the returned token; an empty token would make the
		// record impossible to satisfy, so a failure must surface as an error
		// at the settings boundary instead. In practice crypto/rand never
		// fails on a healthy system; panic rather than persist a dead record.
		panic("tracking: generating domain token: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// TestLookupTXT, when non-nil, replaces the DNS TXT lookup used to confirm
// tracking-domain ownership (seam for tests; mirrors email.TestLookupTXT).
var TestLookupTXT func(host string) ([]string, error)

// lookupTXTRecords resolves through TestLookupTXT when installed.
func lookupTXTRecords(host string) ([]string, error) {
	if TestLookupTXT != nil {
		return TestLookupTXT(host)
	}
	return net.LookupTXT(host)
}

// VerifyTrackingDomain reports whether the hostname's DNS TXT records carry
// the expected token. Matching is exact after trimming surrounding whitespace,
// the same tolerance the sender-domain verifier applies.
func VerifyTrackingDomain(host, token string) bool {
	if host == "" || token == "" {
		return false
	}
	records, err := lookupTXTRecords(host)
	if err != nil {
		return false
	}
	expected := TrackingDomainTXTRecord(token)
	for _, txt := range records {
		if strings.TrimSpace(txt) == expected {
			return true
		}
	}
	return false
}

// NormalizeTrackingDomain canonicalizes a user-supplied tracking hostname:
// surrounding space, an optional scheme, a trailing dot or slash, and any
// path are stripped, and the result is lowercased. Ports and anything else
// that cannot be a CNAME target are rejected. Returns "" for invalid input.
func NormalizeTrackingDomain(raw string) string {
	host := strings.ToLower(strings.TrimSpace(raw))
	host = strings.TrimPrefix(host, "http://")
	host = strings.TrimPrefix(host, "https://")
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	host = strings.TrimSuffix(host, ".")
	if strings.Contains(host, ":") { // port or junk — tracking hosts are https-only
		return ""
	}
	if !trackingDomainRe.MatchString(host) {
		return ""
	}
	return host
}

// ApplyTrackingDomainSetting stores a workspace's custom tracking domain on
// the settings row (RF-F029). The hostname is normalized; setting a new or
// changed hostname mints a fresh verification token and resets verification —
// the hostname is stored but stays unused for /t/* URLs until the verify
// action succeeds. Re-saving the already-stored hostname is a no-op so an
// unrelated settings save cannot reset a verified domain. Clearing the
// hostname clears the token and the verification state. An invalid hostname
// is rejected without mutating the row.
func ApplyTrackingDomainSetting(setting *models.WorkspaceSetting, raw string) error {
	if setting == nil {
		return errors.New("settings row is required")
	}
	host := NormalizeTrackingDomain(raw)
	if raw != "" && host == "" {
		return errors.New("invalid tracking domain hostname")
	}
	if host == setting.TrackingDomain {
		// Unchanged (including clearing an already-empty domain) — keep the
		// existing token and verification state untouched.
		return nil
	}
	setting.TrackingDomain = host
	if host == "" {
		setting.TrackingDomainToken = ""
		setting.TrackingDomainVerified = false
		setting.TrackingDomainVerifiedAt = nil
		return nil
	}
	setting.TrackingDomainToken = GenerateTrackingDomainToken()
	setting.TrackingDomainVerified = false
	setting.TrackingDomainVerifiedAt = nil
	return nil
}

// VerifyTrackingDomainSetting re-checks the stored hostname's TXT records
// against the stored token (the settings UI "Verify" action) and flips the
// row to verified on success. It reports whether the row is verified after
// the check; the caller persists the row.
func VerifyTrackingDomainSetting(setting *models.WorkspaceSetting) bool {
	if setting == nil || setting.TrackingDomain == "" || setting.TrackingDomainToken == "" {
		return false
	}
	if !VerifyTrackingDomain(setting.TrackingDomain, setting.TrackingDomainToken) {
		return false
	}
	now := time.Now()
	setting.TrackingDomainVerified = true
	setting.TrackingDomainVerifiedAt = &now
	return true
}
