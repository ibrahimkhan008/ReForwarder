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
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/goposta/posta/internal/models"
)

// The RF-F029 battery: per-workspace custom tracking domains. The critical
// invariant is that the per-message HMAC tokens stay byte-identical while
// only the base URL varies; these tests pin that, the verified-only gating,
// the workspace scoping, and the verification state machine.

const (
	instanceBase  = "https://mail.example.com"
	customBase    = "https://track.brand.example"
	testEmailUUID = "e11e7f40-6d3d-4a5e-9f3e-0a1b2c3d4e5f"
)

// newDomainTestService returns a service with stubbed link persistence and no
// workspace resolvers — the instance base URL everywhere — so tests can wire
// resolvers selectively.
func newDomainTestService(t *testing.T) *Service {
	t.Helper()
	s := NewService(nil, instanceBase, []byte("domain-test-hmac-key"))
	s.findOrCreateLink = func(campaignID uint, originalURL, hash string) (*models.TrackedLink, error) {
		return &models.TrackedLink{CampaignID: campaignID, OriginalURL: originalURL, Hash: hash}, nil
	}
	return s
}

// wireResolutions replaces the repository-backed resolvers with in-memory
// maps: resourceWorkspaces keys look like "campaign:7" / "email-uuid:<uuid>";
// domainBases maps a workspace to its resolved tracking-domain base URL
// ("" = none verified, i.e. pending or unset).
func wireResolutions(s *Service, resourceWorkspaces map[string]uint, domainBases map[uint]string) {
	s.workspaceIDOf = func(kind scopeKind, id uint) uint {
		return resourceWorkspaces[string(kind)+":"+strconv.FormatUint(uint64(id), 10)]
	}
	s.workspaceIDOfMail = func(emailUUID string) uint {
		return resourceWorkspaces[string(scopeEmailUUID)+":"+emailUUID]
	}
	s.trackingDomain = func(workspaceID uint) string {
		return domainBases[workspaceID]
	}
}

// tokenOf returns the signed token segment of a /t/ URL (path after the host,
// query stripped).
func tokenOf(url string) string {
	rest := url[strings.Index(url, "/t/"):]
	if i := strings.Index(rest, "?"); i >= 0 {
		rest = rest[:i]
	}
	return rest
}

// sigOf returns the raw sig= query parameter of a tracking URL.
func sigOf(url string) string {
	i := strings.Index(url, "sig=")
	if i < 0 {
		return ""
	}
	rest := url[i+len("sig="):]
	if j := strings.IndexAny(rest, "&"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

// hostOf returns the scheme://host portion of a URL.
func hostOf(url string) string {
	rest := strings.TrimPrefix(url, "https://")
	if i := strings.Index(rest, "/"); i >= 0 {
		rest = rest[:i]
	}
	return "https://" + rest
}

// TestTokenSchemeUnchangedAcrossBaseURLs is the RF-F029 regression pin: with a
// verified custom tracking domain, every /t/* URL keeps its byte-identical
// per-message HMAC token and signature — only the base URL changes.
func TestTokenSchemeUnchangedAcrossBaseURLs(t *testing.T) {
	legacy := newDomainTestService(t)
	custom := newDomainTestService(t)
	wireResolutions(custom, map[string]uint{
		"message:42":                  9,
		"email-id:5":                  9,
		"email-uuid:" + testEmailUUID: 9,
		"list:3":                      9,
	}, map[uint]string{9: customBase})

	// check builds the URL pair until both land in the same wall-clock second
	// (the web-view and DOI tokens embed a second-granular expiry) and then
	// asserts: identical token bytes, identical signature, distinct hosts.
	check := func(name string, legacyBuild, customBuild func() string) {
		t.Helper()
		for i := 0; i < 40; i++ {
			legacyURL, customURL := legacyBuild(), customBuild()
			legacyTok, customTok := tokenOf(legacyURL), tokenOf(customURL)
			if legacyTok != customTok {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			if sigOf(legacyURL) != sigOf(customURL) {
				t.Fatalf("%s: signature must be byte-identical across base URLs", name)
			}
			if hostOf(legacyURL) != instanceBase {
				t.Fatalf("%s: legacy URL must carry the instance host, got %q", name, hostOf(legacyURL))
			}
			if !strings.HasPrefix(customURL, customBase+"/t/") {
				t.Fatalf("%s: custom URL must carry the verified tracking domain, got %q", name, customURL)
			}
			return
		}
		t.Fatalf("%s: token segments never matched within a shared second", name)
	}

	mustURL := func(url string, err error) func() string {
		if err != nil {
			t.Fatalf("URL build failed: %v", err)
		}
		return func() string { return url }
	}

	check("open", func() string { return legacy.OpenURL(42) }, func() string { return custom.OpenURL(42) })
	check("click", func() string { return legacy.ClickURL(42, "hashval") }, func() string { return custom.ClickURL(42, "hashval") })
	check("unsubscribe", func() string { return legacy.UnsubscribeURL(42) }, func() string { return custom.UnsubscribeURL(42) })
	check("tx-unsubscribe", func() string { return legacy.TxUnsubscribeURL(5) }, func() string { return custom.TxUnsubscribeURL(5) })
	check("webview", func() string { return legacy.WebViewURL(testEmailUUID) }, func() string { return custom.WebViewURL(testEmailUUID) })
	check("doi", func() string { return legacy.DOIConfirmURL(3, 11) }, func() string { return custom.DOIConfirmURL(3, 11) })
	check("open-email", mustURL(legacy.OpenURLEmail(testEmailUUID)), mustURL(custom.OpenURLEmail(testEmailUUID)))
	check("click-email", mustURL(legacy.ClickURLEmail(testEmailUUID, "https://destination.example/page?x=1")),
		mustURL(custom.ClickURLEmail(testEmailUUID, "https://destination.example/page?x=1")))

	// Signatures minted under one base must verify under the other.
	if !custom.VerifyOpenSig(42, sigOf(legacy.OpenURL(42))) {
		t.Fatalf("open signature minted on the instance base must verify with a tracking domain configured")
	}
	customOpenURL, err := custom.OpenURLEmail(testEmailUUID)
	if err != nil {
		t.Fatalf("open-email URL: %v", err)
	}
	if !legacy.VerifyOpenEmailSig(testEmailUUID, sigOf(customOpenURL)) {
		t.Fatalf("open-email signature minted on the tracking domain must verify on the instance base")
	}
}

// TestProcessHTMLSwapsOnlyTheBaseURL pins the same invariant at the rewrite
// level: campaign HTML tracked under a verified custom domain differs from
// instance-domain output ONLY in the base URL, byte for byte.
func TestProcessHTMLSwapsOnlyTheBaseURL(t *testing.T) {
	legacy := newDomainTestService(t)
	custom := newDomainTestService(t)
	wireResolutions(custom, map[string]uint{"campaign:7": 9, "message:42": 9}, map[uint]string{9: customBase})

	out := legacy.ProcessHTML(sampleHTML, 7, 42)
	customOut := custom.ProcessHTML(sampleHTML, 7, 42)
	if out == customOut {
		t.Fatalf("custom-domain tracking must differ from instance tracking")
	}
	if swapped := strings.ReplaceAll(customOut, customBase, instanceBase); swapped != out {
		t.Fatalf("only the base URL may vary between instance and custom-domain tracking:\n%q\nvs\n%q", swapped, out)
	}
}

// TestUnverifiedTrackingDomainNeverUsed: a hostname that is configured but not
// TXT-verified (the repository resolves it as "") must never appear in URLs.
func TestUnverifiedTrackingDomainNeverUsed(t *testing.T) {
	s := newDomainTestService(t)
	wireResolutions(s, map[string]uint{
		"campaign:7":                  9,
		"message:42":                  9,
		"email-uuid:" + testEmailUUID: 9,
	}, map[uint]string{9: ""}) // pending verification

	for name, url := range map[string]string{
		"open":        s.OpenURL(42),
		"unsubscribe": s.UnsubscribeURL(42),
		"webview":     s.WebViewURL(testEmailUUID),
	} {
		if !strings.HasPrefix(url, instanceBase+"/t/") {
			t.Fatalf("%s: unverified domain must never be used, got %q", name, url)
		}
	}
	if out := s.ProcessHTML(sampleHTML, 7, 42); strings.Contains(out, "track.brand.example") {
		t.Fatalf("unverified domain leaked into rewritten links: %q", out)
	}
}

// TestTrackingDomainPendingThenVerified walks the verification flow: pending
// → instance URLs; verified → custom URLs, with signatures unchanged; and an
// un-verification switches back.
func TestTrackingDomainPendingThenVerified(t *testing.T) {
	s := newDomainTestService(t)
	s.cacheTTL = 0 // resolve fresh on every URL: the state flip must be immediate
	bases := map[uint]string{9: ""}
	wireResolutions(s, map[string]uint{"campaign:7": 9, "message:42": 9}, bases)

	pendingSig := sigOf(s.OpenURL(42))
	if got := s.OpenURL(42); !strings.HasPrefix(got, instanceBase+"/t/") {
		t.Fatalf("pending domain must keep the instance base, got %q", got)
	}

	bases[9] = customBase // the verify action flips the row; the resolver follows
	verified := s.OpenURL(42)
	if !strings.HasPrefix(verified, customBase+"/t/") {
		t.Fatalf("verified domain must become the base, got %q", verified)
	}
	if sigOf(verified) != pendingSig {
		t.Fatalf("verification must not change the token signature: %q vs %q", sigOf(verified), pendingSig)
	}

	bases[9] = "" // the operator changes the hostname; verification resets
	if got := s.OpenURL(42); !strings.HasPrefix(got, instanceBase+"/t/") {
		t.Fatalf("un-verified domain must fall back to the instance base, got %q", got)
	}
}

// TestWorkspaceScoping: the tracking domain is per workspace — one
// workspace's verified domain must not leak into another's URLs.
func TestWorkspaceScoping(t *testing.T) {
	s := newDomainTestService(t)
	wireResolutions(s, map[string]uint{
		"campaign:100":   7,
		"campaign:200":   8,
		"message:300":    7,
		"message:301":    8,
		"email-uuid:ws7": 7,
		"email-uuid:ws8": 8,
		"list:40":        7,
		"list:41":        8,
	}, map[uint]string{7: customBase}) // workspace 8 has none

	if got := s.ProcessHTML(sampleHTML, 100, 300); !strings.Contains(got, customBase+"/t/") {
		t.Fatalf("workspace 7 mail must use its verified tracking domain: %q", got)
	}
	if got := s.ProcessHTML(sampleHTML, 200, 301); strings.Contains(got, customBase) {
		t.Fatalf("workspace 8 mail must stay on the instance base: %q", got)
	}
	if got := s.UnsubscribeURL(300); !strings.HasPrefix(got, customBase+"/t/u/") {
		t.Fatalf("workspace 7 unsubscribe must use the custom domain, got %q", got)
	}
	if got := s.UnsubscribeURL(301); !strings.HasPrefix(got, instanceBase+"/t/u/") {
		t.Fatalf("workspace 8 unsubscribe must use the instance base, got %q", got)
	}
	if got := s.WebViewURL("ws7"); !strings.HasPrefix(got, customBase+"/t/v/") {
		t.Fatalf("workspace 7 web view must use the custom domain, got %q", got)
	}
	if got := s.WebViewURL("ws8"); !strings.HasPrefix(got, instanceBase+"/t/v/") {
		t.Fatalf("workspace 8 web view must use the instance base, got %q", got)
	}
	if got := s.DOIConfirmURL(40, 1); !strings.HasPrefix(got, customBase+"/t/confirm/") {
		t.Fatalf("workspace 7 DOI link must use the custom domain, got %q", got)
	}
	if got := s.DOIConfirmURL(41, 1); !strings.HasPrefix(got, instanceBase+"/t/confirm/") {
		t.Fatalf("workspace 8 DOI link must use the instance base, got %q", got)
	}
}

// TestResolutionFailureFallsBackToInstance: unknown identifiers and missing
// resolvers must fall back to the instance base, never break a send.
func TestResolutionFailureFallsBackToInstance(t *testing.T) {
	s := newDomainTestService(t) // no resolvers wired at all (nil repository)
	for name, url := range map[string]string{
		"open":        s.OpenURL(42),
		"click":       s.ClickURL(42, "h"),
		"unsubscribe": s.UnsubscribeURL(42),
		"tx":          s.TxUnsubscribeURL(5),
		"webview":     s.WebViewURL("any-uuid"),
		"doi":         s.DOIConfirmURL(9, 9),
	} {
		if !strings.HasPrefix(url, instanceBase+"/t/") {
			t.Fatalf("%s: unresolved workspace must fall back to the instance base, got %q", name, url)
		}
	}

	// Resolvers present but the resource unknown → same fallback.
	wireResolutions(s, map[string]uint{}, map[uint]string{})
	if got := s.OpenURL(999); !strings.HasPrefix(got, instanceBase+"/t/") {
		t.Fatalf("unknown message must fall back to the instance base, got %q", got)
	}
}

// TestRewriteSkipsTrackingLinksOnBothBases: system links pointing at either
// the workspace's tracking domain or the instance domain must never be
// double-wrapped by the click rewriter.
func TestRewriteSkipsTrackingLinksOnBothBases(t *testing.T) {
	s := newDomainTestService(t)
	wireResolutions(s, map[string]uint{"campaign:7": 9, "message:42": 9}, map[uint]string{9: customBase})

	html := `<!doctype html><html><body>` +
		`<p><a href="https://example.com/page">Page</a></p>` +
		`<p><a href="https://track.brand.example/t/u/tok.sig">Custom-domain system link</a></p>` +
		`<p><a href="https://mail.example.com/t/u/tok.sig">Instance system link</a></p>` +
		`</body></html>`

	out := s.ProcessHTML(html, 7, 42)
	if !strings.Contains(out, `href="https://track.brand.example/t/u/tok.sig"`) ||
		!strings.Contains(out, `href="https://mail.example.com/t/u/tok.sig"`) {
		t.Fatalf("existing /t/ links must survive verbatim on both bases: %q", out)
	}
	if strings.Count(out, "/t/c/") != 1 {
		t.Fatalf("only the plain link may be click-rewritten: %q", out)
	}
}

// TestNormalizeTrackingDomain covers the accepted hostnames and the rejects.
func TestNormalizeTrackingDomain(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"track.brand.example", "track.brand.example"},
		{"  Track.Brand.Example  ", "track.brand.example"},
		{"https://track.brand.example", "track.brand.example"},
		{"http://track.brand.example/", "track.brand.example"},
		{"https://track.brand.example/path", "track.brand.example"},
		{"track.brand.example.", "track.brand.example"},
		{"track.brand.example/pixel", "track.brand.example"},
		{"", ""},
		{"   ", ""},
		{"track.brand.example:8443", ""},
		{"https://track.brand.example:8443", ""},
		{"not a hostname", ""},
		{"-label.brand.example", ""},
		{"a..b.example", ""},
		{"localhost", ""},
		{strings.Repeat("a", 64) + ".example", ""},
	}
	for _, c := range cases {
		if got := NormalizeTrackingDomain(c.raw); got != c.want {
			t.Fatalf("NormalizeTrackingDomain(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}

// TestTrackingDomainTXTRecordShape: the published record and the token.
func TestTrackingDomainTXTRecordShape(t *testing.T) {
	token := GenerateTrackingDomainToken()
	if len(token) != 32 {
		t.Fatalf("token must be 32 hex chars, got %d", len(token))
	}
	for _, c := range token {
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
		if !isHex {
			t.Fatalf("token must be lowercase hex, got %q in %q", c, token)
		}
	}
	if GenerateTrackingDomainToken() == token {
		t.Fatalf("tokens must be random")
	}
	if got := TrackingDomainTXTRecord(token); got != "posta-tracking="+token {
		t.Fatalf("unexpected TXT record value: %q", got)
	}
}

// TestVerifyTrackingDomain checks the TXT comparison: exact match after
// trimming, tolerance of sibling records, rejection of wrong tokens and of
// DNS errors.
func TestVerifyTrackingDomain(t *testing.T) {
	prev := TestLookupTXT
	t.Cleanup(func() { TestLookupTXT = prev })

	TestLookupTXT = func(string) ([]string, error) {
		return []string{"\"v=spf1 -all\"", "posta-tracking=abc123", "  "}, nil
	}
	if !VerifyTrackingDomain("track.brand.example", "abc123") {
		t.Fatalf("matching record must verify (siblings and whitespace tolerated)")
	}
	if VerifyTrackingDomain("track.brand.example", "other") {
		t.Fatalf("wrong token must not verify")
	}
	TestLookupTXT = func(string) ([]string, error) { return nil, errors.New("NXDOMAIN") }
	if VerifyTrackingDomain("track.brand.example", "abc123") {
		t.Fatalf("DNS failure must not verify")
	}
	if VerifyTrackingDomain("", "abc123") || VerifyTrackingDomain("track.brand.example", "") {
		t.Fatalf("empty host or token must not verify")
	}
}

// TestApplyTrackingDomainSetting walks the settings state machine: mint on
// set, keep on unchanged re-save, reset on change, clear on empty, reject
// invalid input without mutating the row.
func TestApplyTrackingDomainSetting(t *testing.T) {
	setting := &models.WorkspaceSetting{}

	// Set: hostname stored, token minted, verification pending.
	if err := ApplyTrackingDomainSetting(setting, "Track.Brand.Example"); err != nil {
		t.Fatalf("set: %v", err)
	}
	if setting.TrackingDomain != "track.brand.example" || setting.TrackingDomainToken == "" ||
		setting.TrackingDomainVerified || setting.TrackingDomainVerifiedAt != nil {
		t.Fatalf("unexpected pending state: %+v", setting)
	}
	token := setting.TrackingDomainToken

	// Unchanged re-save (a settings save that merely repeats the value) must
	// not reset verification or rotate the token.
	setting.TrackingDomainVerified = true
	now := time.Now()
	setting.TrackingDomainVerifiedAt = &now
	if err := ApplyTrackingDomainSetting(setting, "  https://track.brand.example/ "); err != nil {
		t.Fatalf("re-save: %v", err)
	}
	if setting.TrackingDomainToken != token || !setting.TrackingDomainVerified || setting.TrackingDomainVerifiedAt != &now {
		t.Fatalf("unchanged hostname must keep token and verification: %+v", setting)
	}

	// Change: fresh token, verification reset.
	if err := ApplyTrackingDomainSetting(setting, "links.other.example"); err != nil {
		t.Fatalf("change: %v", err)
	}
	if setting.TrackingDomain != "links.other.example" || setting.TrackingDomainToken == token ||
		setting.TrackingDomainVerified || setting.TrackingDomainVerifiedAt != nil {
		t.Fatalf("changed hostname must reset verification: %+v", setting)
	}

	// Invalid input: rejected, row untouched.
	before := *setting
	if err := ApplyTrackingDomainSetting(setting, "not a hostname"); err == nil {
		t.Fatalf("invalid hostname must be rejected")
	}
	if *setting != before {
		t.Fatalf("rejected input must not mutate the row: %+v", setting)
	}

	// Clear: everything reset.
	if err := ApplyTrackingDomainSetting(setting, ""); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if setting.TrackingDomain != "" || setting.TrackingDomainToken != "" ||
		setting.TrackingDomainVerified || setting.TrackingDomainVerifiedAt != nil {
		t.Fatalf("cleared row must carry no state: %+v", setting)
	}
}

// TestVerifyTrackingDomainSetting: the verify action flips the row only on a
// DNS match, and stamps the time.
func TestVerifyTrackingDomainSetting(t *testing.T) {
	prev := TestLookupTXT
	t.Cleanup(func() { TestLookupTXT = prev })

	setting := &models.WorkspaceSetting{TrackingDomain: "track.brand.example", TrackingDomainToken: "tok123"}

	TestLookupTXT = func(string) ([]string, error) { return []string{"posta-tracking=tok123"}, nil }
	if !VerifyTrackingDomainSetting(setting) {
		t.Fatalf("matching TXT must verify the row")
	}
	if !setting.TrackingDomainVerified || setting.TrackingDomainVerifiedAt == nil {
		t.Fatalf("verified row must carry state: %+v", setting)
	}

	// A failed check leaves the row pending.
	setting2 := &models.WorkspaceSetting{TrackingDomain: "track.brand.example", TrackingDomainToken: "tok123"}
	TestLookupTXT = func(string) ([]string, error) { return nil, errors.New("NXDOMAIN") }
	if VerifyTrackingDomainSetting(setting2) {
		t.Fatalf("failed DNS check must not verify the row")
	}
	if setting2.TrackingDomainVerified || setting2.TrackingDomainVerifiedAt != nil {
		t.Fatalf("failed check must leave the row pending: %+v", setting2)
	}

	// Nothing configured: nothing to verify.
	if VerifyTrackingDomainSetting(&models.WorkspaceSetting{}) {
		t.Fatalf("empty row must not verify")
	}
}
