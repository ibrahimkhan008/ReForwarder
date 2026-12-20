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
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/lib/pq"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// SMTPUsernamePrefix identifies a generated SMTP Relay username.
const SMTPUsernamePrefix = "smtp_"

// Per-credential domain scope (RF-F033): "multiple" keeps the pre-existing
// unrestricted behavior (any tenant-verified sender domain), "single" pins
// the credential to exactly one domain, and "limited" restricts the credential
// to its explicit AllowedDomains allowlist — no workspace ownership
// verification required (the creator allowlisted the domains; a dedicated
// sending domain that is not verified in the workspace must still work
// through the credential). All scopes are enforced at SMTP time on both
// listeners (MSA + relay), fail-closed. "single" is legacy: new rows take
// "limited", and the upgrade backfill migrates existing single rows to
// limited (allowed_domains = [domain]).
const (
	DomainScopeMultiple = "multiple"
	DomainScopeSingle   = "single"
	DomainScopeLimited  = "limited"
)

// Per-credential connection type: which SMTP hostname the dashboard displays
// for the credential. "internal" (default) shows the server's internal relay
// hostname, "public" the public endpoint. Display metadata only — the same
// credential authenticates on either hostname, so no auth behavior depends
// on it.
const (
	ConnectionTypeInternal = "internal"
	ConnectionTypePublic   = "public"
)

// Sentinel errors the HTTP handler maps to status codes: ErrUsernameTaken →
// 409; the remaining ones → 400.
var (
	ErrUsernameTaken         = errors.New("username already taken")
	ErrCredentialRevoked     = errors.New("revoked credentials cannot be edited")
	ErrInvalidUsername       = errors.New("invalid username")
	ErrInvalidName           = errors.New("invalid name")
	ErrInvalidDomainScope    = errors.New("invalid domain_scope")
	ErrDomainRequired        = errors.New("a domain is required when domain_scope is single")
	ErrDomainsRequired       = errors.New("at least one domain is required when domain_scope is limited")
	ErrInvalidDomains        = errors.New("invalid allowed_domains entry")
	ErrInvalidConnectionType = errors.New("invalid connection_type")
	ErrInvalidHostname       = errors.New("invalid hostname")
)

// usernameRegexp pins the custom-username shape: 3-64 characters of
// [a-z0-9._-], starting with a letter or digit.
var usernameRegexp = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,63}$`)

// hostnameRegexp pins the display-hostname override shape: lowercase letters,
// digits, dots, hyphens and underscores, starting and ending with a letter or
// digit, with no empty labels and no adjacent separators (each separator sits
// between two letters/digits). Single-label names ("reforwarder") and FQDNs
// ("smtp.example.com") both match; callers pass the normalized value.
var hostnameRegexp = regexp.MustCompile(`^[a-z0-9]+(?:[-_.][a-z0-9]+)*$`)

type CredentialService struct {
	repo *repositories.SMTPCredentialRepository
}

func NewCredentialService(repo *repositories.SMTPCredentialRepository) *CredentialService {
	return &CredentialService{repo: repo}
}

// normalizeUsername trims and lowercases a candidate username.
func normalizeUsername(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// validUsername reports whether s is a valid SMTP Relay username: 3-64
// characters of [a-z0-9._-] starting with a letter or digit (the generated
// "smtp_<16 hex>" usernames satisfy it by construction).
func validUsername(s string) bool {
	return usernameRegexp.MatchString(s)
}

// normalizeHostname trims and lowercases a candidate display-hostname
// override; empty stays empty (the server then derives the host from the
// credential's connection type).
func normalizeHostname(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// validHostname reports whether s (already normalized) is a syntactically
// valid display-hostname override: 1-253 characters of [a-z0-9._-], starting
// and ending with a letter or digit, with no empty labels and no adjacent
// separators. It accepts single-label names ("reforwarder") as well as FQDNs
// ("smtp.example.com").
func validHostname(s string) bool {
	return len(s) <= 253 && hostnameRegexp.MatchString(s)
}

// NormalizeHostname normalizes a candidate display-hostname override and
// validates its shape. An empty result means "server-derived host" (the
// connection type picks cfg.SMTPRelayHostname or
// cfg.SMTPRelayPublicHostname); a non-empty value outside the pinned shape is
// refused with ErrInvalidHostname.
func NormalizeHostname(s string) (string, error) {
	h := normalizeHostname(s)
	if h != "" && !validHostname(h) {
		return "", fmt.Errorf("%w: must be 1-253 characters of [a-z0-9._-] starting and ending with a letter or digit, with no empty labels", ErrInvalidHostname)
	}
	return h, nil
}

// normalizeDomain trims and lowercases a candidate scope domain.
func normalizeDomain(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// normalizeDomainScope validates a create-time domain scope: "" defaults to
// "multiple" (unrestricted); "single" requires a non-empty normalized domain;
// "multiple" forces the domain and the allowlist empty (neither carries any
// meaning there); "limited" requires a non-empty normalized allowlist, forces
// the single domain empty, and returns the cleaned list (each entry
// trim+lowercased, shape-validated, deduplicated preserving order). Any other
// scope value is refused.
func normalizeDomainScope(domainScope, domain string, allowedDomains []string) (string, string, []string, error) {
	switch domainScope {
	case "", DomainScopeMultiple:
		return DomainScopeMultiple, "", []string{}, nil
	case DomainScopeSingle:
		d := normalizeDomain(domain)
		if d == "" {
			return "", "", nil, ErrDomainRequired
		}
		return DomainScopeSingle, d, []string{}, nil
	case DomainScopeLimited:
		domains, err := normalizeAllowedDomains(allowedDomains)
		if err != nil {
			return "", "", nil, err
		}
		return DomainScopeLimited, "", domains, nil
	default:
		return "", "", nil, fmt.Errorf("%w: %q (use \"\", \"multiple\", \"limited\" or \"single\")", ErrInvalidDomainScope, domainScope)
	}
}

// normalizeAllowedDomains cleans a limited-scope allowlist: each entry is
// trimmed and lowercased, empty entries are dropped, the survivors are
// deduplicated preserving first-occurrence order, and each is shape-validated
// with validHostname (the same shape as the display-hostname override —
// 1-253 characters of [a-z0-9._-] starting and ending with a letter or digit,
// no empty labels). An invalid entry is refused with ErrInvalidDomains naming
// it; a list empty after cleanup is refused with ErrDomainsRequired (a
// limited credential that allows nothing would be a dead end — fail closed at
// create time instead).
func normalizeAllowedDomains(entries []string) ([]string, error) {
	domains := make([]string, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		d := normalizeDomain(e)
		if d == "" {
			continue
		}
		if !validHostname(d) {
			return nil, fmt.Errorf("%w: %q is not a valid domain (use 1-253 characters of [a-z0-9._-] starting and ending with a letter or digit, with no empty labels)", ErrInvalidDomains, e)
		}
		if !seen[d] {
			seen[d] = true
			domains = append(domains, d)
		}
	}
	if len(domains) == 0 {
		return nil, ErrDomainsRequired
	}
	return domains, nil
}

// normalizeConnectionType validates a create-time connection type: "" defaults
// to "internal" (today's displayed-host behavior); "internal"/"public" pass
// through after trimming and lowercasing; anything else is refused with
// ErrInvalidConnectionType.
func normalizeConnectionType(s string) (string, error) {
	switch t := strings.ToLower(strings.TrimSpace(s)); t {
	case "":
		return ConnectionTypeInternal, nil
	case ConnectionTypeInternal, ConnectionTypePublic:
		return t, nil
	default:
		return "", fmt.Errorf("%w: %q (use \"\", \"internal\" or \"public\")", ErrInvalidConnectionType, s)
	}
}

// GenerateCredential keeps the pre-scope signature: the username is generated
// ("smtp_" + 16 hex chars), the credential is unrestricted ("multiple"),
// carries the default internal connection type, no hostname override (the
// displayed host is the server-derived one) and no allowlist.
func (s *CredentialService) GenerateCredential(userID, workspaceID uint, name string, allowedIPs []string) (username, password string, cred *models.SMTPCredential, err error) {
	return s.GenerateCredentialWithOpts(userID, workspaceID, name, allowedIPs, "", "", "", "", "", nil)
}

// GenerateCredentialWithOpts creates a credential with an optional custom
// username, an optional per-credential domain scope, an optional connection
// type ("" → internal), an optional display-hostname override ("" → the
// server-derived host for the connection type) and an optional limited-scope
// allowlist. An empty username falls back to the generated "smtp_<16 hex>"
// path; a custom one is normalized, validated and pre-checked for uniqueness
// (the uniqueIndex on the column stays the last line of defense, mapped to
// ErrUsernameTaken). A non-empty hostname is normalized (trim + lowercase)
// and shape-validated; the normalized value is what gets stored. The
// allowlist is consulted only for the limited scope (each entry normalized,
// validated and deduplicated, ≥1 required); every other scope stores an
// empty list.
func (s *CredentialService) GenerateCredentialWithOpts(userID, workspaceID uint, name string, allowedIPs []string, username, domainScope, domain, connectionType, hostname string, allowedDomains []string) (string, string, *models.SMTPCredential, error) {
	scope, scopedDomain, domains, err := normalizeDomainScope(domainScope, domain, allowedDomains)
	if err != nil {
		return "", "", nil, err
	}
	connType, err := normalizeConnectionType(connectionType)
	if err != nil {
		return "", "", nil, err
	}
	hostname, err = NormalizeHostname(hostname)
	if err != nil {
		return "", "", nil, err
	}

	username = normalizeUsername(username)
	if username == "" {
		userBytes := make([]byte, 8)
		if _, err = rand.Read(userBytes); err != nil {
			return "", "", nil, fmt.Errorf("failed to generate username: %w", err)
		}
		username = SMTPUsernamePrefix + hex.EncodeToString(userBytes)
	} else {
		if !validUsername(username) {
			return "", "", nil, fmt.Errorf("%w: must be 3-64 characters of [a-z0-9._-] starting with a letter or digit", ErrInvalidUsername)
		}
		if existing, lookupErr := s.repo.FindByUsername(username); lookupErr == nil && existing != nil {
			return "", "", nil, ErrUsernameTaken
		} else if lookupErr != nil && !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
			return "", "", nil, lookupErr
		}
	}

	passBytes := make([]byte, 32)
	if _, err = rand.Read(passBytes); err != nil {
		return "", "", nil, fmt.Errorf("failed to generate password: %w", err)
	}
	password := hex.EncodeToString(passBytes)

	hash, err := hashPassword(password)
	if err != nil {
		return "", "", nil, fmt.Errorf("failed to hash password: %w", err)
	}

	cred := &models.SMTPCredential{
		WorkspaceID:    workspaceID,
		UserID:         userID,
		Name:           name,
		Username:       username,
		PasswordHash:   hash,
		AllowedIPs:     allowedIPs,
		DomainScope:    scope,
		Domain:         scopedDomain,
		AllowedDomains: pq.StringArray(domains),
		ConnectionType: connType,
		Hostname:       hostname,
	}

	if err = s.repo.Create(cred); err != nil {
		if isDuplicateKeyError(err) {
			return "", "", nil, ErrUsernameTaken
		}
		return "", "", nil, err
	}

	return username, password, cred, nil
}

// UpdateIdentity normalizes and validates the credential's editable identity
// (display name, username and the optional display-hostname override), refuses
// revoked credentials, enforces username uniqueness excluding the credential's
// own row, and persists the change. A nil hostname leaves the stored override
// unchanged (backward compatibility); a non-nil one replaces it — an empty
// string resets to the server-derived host. On success cred carries the
// updated values (the caller returns it directly).
func (s *CredentialService) UpdateIdentity(cred *models.SMTPCredential, name, username string, hostname *string) error {
	if cred.Revoked {
		return ErrCredentialRevoked
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("%w: name is required", ErrInvalidName)
	}
	username = normalizeUsername(username)
	if !validUsername(username) {
		return fmt.Errorf("%w: must be 3-64 characters of [a-z0-9._-] starting with a letter or digit", ErrInvalidUsername)
	}
	updates := map[string]any{"name": name, "username": username}
	newHostname := ""
	hostnameChanged := false
	if hostname != nil {
		h, err := NormalizeHostname(*hostname)
		if err != nil {
			return err
		}
		updates["hostname"] = h
		newHostname = h
		hostnameChanged = true
	}
	if existing, lookupErr := s.repo.FindByUsernameExcludingID(username, cred.ID); lookupErr == nil && existing != nil {
		return ErrUsernameTaken
	} else if lookupErr != nil && !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
		return lookupErr
	}
	if err := s.repo.Updates(cred.ID, updates); err != nil {
		if isDuplicateKeyError(err) {
			return ErrUsernameTaken
		}
		return err
	}
	cred.Name = name
	cred.Username = username
	if hostnameChanged {
		cred.Hostname = newHostname
	}
	return nil
}

// DisplayHost returns the SMTP host the dashboard displays for cred: the
// credential's per-credential hostname override when one was set, otherwise
// the server-derived host for its connection type (internalHost for the
// internal type, publicHost for the public one). Display metadata only — the
// same credential authenticates on either hostname. Exported so the HTTP
// handler stays thin.
func DisplayHost(cred *models.SMTPCredential, internalHost, publicHost string) string {
	if cred.Hostname != "" {
		return cred.Hostname
	}
	if cred.ConnectionType == ConnectionTypePublic {
		return publicHost
	}
	return internalHost
}

// isDuplicateKeyError reports whether err is a unique-constraint violation.
// gorm is opened without TranslateError (storage/postgres.go,
// storage/sqlite.go), so violations surface as raw driver errors; the message
// match covers both the PostgreSQL ("duplicate key value violates unique
// constraint") and SQLite ("UNIQUE constraint failed") wordings, and
// gorm.ErrDuplicatedKey is honoured in case error translation is enabled
// later.
func isDuplicateKeyError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "duplicate key value violates unique constraint") ||
		strings.Contains(msg, "UNIQUE constraint failed")
}

// VerifyPassword reports whether password matches cred's stored hash, and
// transparently migrates pre-R-25 rows: a successful login against a legacy
// unsalted SHA-256 digest re-hashes the credential with bcrypt (R-25). repo may
// be nil, in which case a legacy row verifies without being upgraded.
func VerifyPassword(repo *repositories.SMTPCredentialRepository, cred *models.SMTPCredential, password string) bool {
	ok, legacy := verifyPasswordHash(cred.PasswordHash, password)
	if !ok || !legacy || repo == nil {
		return ok
	}
	// Re-hash only when the row still carries the digest that was just
	// verified, so a concurrent upgrade (or revoke/reset) is never clobbered.
	hash, err := hashPassword(password)
	if err != nil {
		return true
	}
	_ = repo.UpdatePasswordHashIfUnchanged(cred.ID, cred.PasswordHash, hash)
	return true
}

// verifyPasswordHash reports whether password matches hash and whether hash is
// a legacy digest that should be upgraded. Bcrypt digests go through
// bcrypt.CompareHashAndPassword (constant-time by construction); legacy
// hex(sha256(password)) rows from before R-25 are compared with
// subtle.ConstantTimeCompare so a wrong password costs the same as a right one.
func verifyPasswordHash(hash, password string) (ok, legacy bool) {
	if isBcryptHash(hash) {
		return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil, false
	}
	expected := legacyHashPassword(password)
	return subtle.ConstantTimeCompare([]byte(hash), []byte(expected)) == 1, true
}

// hashPassword returns the bcrypt digest used for new credentials (R-25):
// salted, with a real KDF, unlike the pre-R-25 bare SHA-256.
func hashPassword(password string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(h), nil
}

// legacyHashPassword is the pre-R-25 storage form, kept only to verify and
// migrate existing rows. Do not use for new credentials.
func legacyHashPassword(password string) string {
	h := sha256.Sum256([]byte(password))
	return hex.EncodeToString(h[:])
}

// isBcryptHash reports whether hash looks like a bcrypt digest ($2a/$2b/$2y).
func isBcryptHash(hash string) bool {
	return len(hash) > 4 && hash[0] == '$' && strings.HasPrefix(hash, "$2")
}
