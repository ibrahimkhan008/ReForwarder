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
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

// prefsTestService builds a service over a nil repository: the preference
// token functions are pure HMAC math and never touch storage (RF-F073).
func prefsTestService(t *testing.T) *Service {
	t.Helper()
	return NewService(nil, "https://prefs.example.com/", []byte("prefs-test-hmac-key"))
}

func TestPreferencesTokenRoundTrip(t *testing.T) {
	s := prefsTestService(t)
	token := s.SignPreferencesToken(42, time.Hour)
	subscriberID, err := s.VerifyPreferencesToken(token)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if subscriberID != 42 {
		t.Fatalf("round trip = %d, want 42", subscriberID)
	}
}

func TestPreferencesURLShape(t *testing.T) {
	s := prefsTestService(t)
	url := s.PreferencesURL(9)
	// The trailing slash of the base URL must be normalized away.
	if !strings.HasPrefix(url, "https://prefs.example.com/t/prefs/") {
		t.Fatalf("url = %q, want the /t/prefs/ prefix on the trimmed base", url)
	}
	token := strings.TrimPrefix(url, "https://prefs.example.com/t/prefs/")
	subscriberID, err := s.VerifyPreferencesToken(token)
	if err != nil || subscriberID != 9 {
		t.Fatalf("token from URL: (%d,%v), want (9,nil)", subscriberID, err)
	}
}

func TestPreferencesTokenExpired(t *testing.T) {
	s := prefsTestService(t)
	token := s.SignPreferencesToken(1, -time.Minute)
	if _, err := s.VerifyPreferencesToken(token); err == nil {
		t.Fatal("a negatively-TTL token must not verify")
	}
}

func TestPreferencesTokenTamper(t *testing.T) {
	s := prefsTestService(t)
	token := s.SignPreferencesToken(5, time.Hour)
	// Flip the payload to another recipient without re-signing: a forged
	// token must not hand over subscriber 6's preference center.
	parts := strings.SplitN(token, ".", 2)
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	fields := strings.Split(string(payload), ":")
	if len(fields) != 3 {
		t.Fatalf("payload %q: want prefs:<id>:<exp>", payload)
	}
	fields[1] = "6"
	forgedPayload := base64.RawURLEncoding.EncodeToString([]byte(strings.Join(fields, ":")))
	if _, err := s.VerifyPreferencesToken(forgedPayload + "." + parts[1]); err == nil {
		t.Fatal("a re-signed payload must not verify")
	}
	// A valid signature over a DIFFERENT payload must not verify against the
	// original payload either (extend the payload, keep the signature).
	tampered := base64.RawURLEncoding.EncodeToString(append(payload, 'x')) + "." + parts[1]
	if _, err := s.VerifyPreferencesToken(tampered); err == nil {
		t.Fatal("an extended payload with the original signature must not verify")
	}
}

func TestPreferencesTokenForgeryAcrossKeys(t *testing.T) {
	// A token minted under one deployment's HMAC key must not verify on
	// another: the signature is the only thing standing between a guessed
	// subscriber id and that recipient's preferences.
	alice := NewService(nil, "https://prefs.example.com/", []byte("alice-deployment-key"))
	bob := NewService(nil, "https://prefs.example.com/", []byte("bob-deployment-key"))
	if _, err := bob.VerifyPreferencesToken(alice.SignPreferencesToken(42, time.Hour)); err == nil {
		t.Fatal("a token signed under a different HMAC key must not verify")
	}
}

func TestPreferencesTokenScopeNamesOneRecipient(t *testing.T) {
	// The token payload is the entire scope: a token minted for recipient 7
	// must decode to recipient 7 and never to any other id, so toggles under
	// it can only ever touch recipient 7's memberships.
	s := prefsTestService(t)
	for _, subscriberID := range []uint{1, 7, 42, 1 << 20} {
		got, err := s.VerifyPreferencesToken(s.SignPreferencesToken(subscriberID, time.Hour))
		if err != nil {
			t.Fatalf("verify(%d): %v", subscriberID, err)
		}
		if got != subscriberID {
			t.Fatalf("token scope = %d, want %d", got, subscriberID)
		}
	}
}

func TestPreferencesTokenWrongKindRejected(t *testing.T) {
	s := prefsTestService(t)
	// Unsubscribe, transactional-unsubscribe, web-view and DOI-confirm
	// tokens must not open the preference center...
	if _, err := s.VerifyPreferencesToken(s.SignUnsubscribeToken(7)); err == nil {
		t.Fatal("an unsubscribe token must not verify as a preferences token")
	}
	if _, err := s.VerifyPreferencesToken(s.SignTxUnsubscribeToken(7)); err == nil {
		t.Fatal("a transactional unsubscribe token must not verify as a preferences token")
	}
	if _, err := s.VerifyPreferencesToken(s.SignWebViewToken("some-uuid", time.Hour)); err == nil {
		t.Fatal("a web-view token must not verify as a preferences token")
	}
	if _, err := s.VerifyPreferencesToken(s.SignDOIConfirmToken(1, 2, time.Hour)); err == nil {
		t.Fatal("a DOI token must not verify as a preferences token")
	}
	// ...and a preferences token must not verify as any of those.
	token := s.SignPreferencesToken(3, time.Hour)
	if _, err := s.VerifyUnsubscribeToken(token); err == nil {
		t.Fatal("a preferences token must not verify as an unsubscribe token")
	}
	if _, err := s.VerifyTxUnsubscribeToken(token); err == nil {
		t.Fatal("a preferences token must not verify as a transactional unsubscribe token")
	}
	if _, err := s.VerifyWebViewToken(token); err == nil {
		t.Fatal("a preferences token must not verify as a web-view token")
	}
	if _, _, err := s.VerifyDOIConfirmToken(token); err == nil {
		t.Fatal("a preferences token must not verify as a DOI token")
	}
}

func TestPreferencesTokenGarbage(t *testing.T) {
	s := prefsTestService(t)
	for _, token := range []string{"", "noseparator", "!!!.$$$", "a.b.c"} {
		if _, err := s.VerifyPreferencesToken(token); err == nil {
			t.Fatalf("token %q must not verify", token)
		}
	}
}
