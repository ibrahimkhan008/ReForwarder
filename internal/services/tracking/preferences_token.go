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
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// defaultPreferencesTTL bounds how long a hosted preference-center link stays
// valid (RF-F073). Unlike unsubscribe tokens the preference token can grant
// consent (opting back in restores a membership), so it carries an expiry
// like the web-view token; the same 90-day window keeps the two long-lived
// recipient links aligned. A fresh link is minted by every campaign send and
// by the unsubscribe page, so expiry costs nothing.
const defaultPreferencesTTL = 90 * 24 * time.Hour

// SignPreferencesToken creates an HMAC-signed token naming exactly one
// recipient's preference center (RF-F073). The "prefs:" prefix separates the
// token kind from the unsubscribe, transactional-unsubscribe, web-view and
// DOI-confirm tokens so none can be replayed against another handler, and the
// expiry rides the signed payload — no server-side state. The token scope is
// the recipient: every toggle served under it acts on this subscriber only.
func (s *Service) SignPreferencesToken(subscriberID uint, ttl time.Duration) string {
	exp := time.Now().Add(ttl).Unix()
	payload := fmt.Sprintf("prefs:%d:%d", subscriberID, exp)
	mac := hmac.New(sha256.New, s.hmacKey)
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + sig
}

// VerifyPreferencesToken verifies the HMAC signature, the token kind, and the
// expiry, returning the single recipient the token grants access to.
func (s *Service) VerifyPreferencesToken(token string) (subscriberID uint, err error) {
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
	if !strings.HasPrefix(payload, "prefs:") {
		return 0, errors.New("wrong token kind")
	}
	fields := strings.Split(payload[len("prefs:"):], ":")
	if len(fields) != 2 {
		return 0, errors.New("invalid token payload")
	}
	sid, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil {
		return 0, errors.New("invalid subscriber ID in token")
	}
	exp, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return 0, errors.New("invalid token expiry")
	}
	if time.Now().Unix() > exp {
		return 0, errors.New("token expired")
	}
	return uint(sid), nil
}

// PreferencesURL returns the public hosted preference-center URL for one
// recipient (RF-F073). The path is /t/prefs/, distinct from the unsubscribe
// /t/u/ and confirm /t/confirm/ prefixes.
func (s *Service) PreferencesURL(subscriberID uint) string {
	return fmt.Sprintf("%s/t/prefs/%s", s.baseURL, s.SignPreferencesToken(subscriberID, defaultPreferencesTTL))
}
