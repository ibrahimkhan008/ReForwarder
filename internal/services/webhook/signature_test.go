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
// along with this program. If not, see <https://www.gnu.org/licenses/>.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package webhook

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

// GAP-14 tests: the signed-timestamp replay protection on outbound webhook
// signatures — the material format, the receiver-side verdicts (valid /
// expired / bad signature), and the headers post() actually sends.

var sigTestBody = []byte(`{"event":"email.sent","email_id":"abc","timestamp":"2026-01-01T00:00:00Z"}`)

// TestSignedMaterialFormat pins the concatenated material: unix-seconds
// timestamp, a literal dot, then the raw body — nothing else.
func TestSignedMaterialFormat(t *testing.T) {
	got := SignedMaterial(1700000000, sigTestBody)
	want := append([]byte("1700000000."), sigTestBody...)
	if string(got) != string(want) {
		t.Fatalf("SignedMaterial = %q, want %q", got, want)
	}
}

// TestVerifySignatureValid: a freshly signed delivery verifies, with or
// without the "sha256=" scheme prefix on the header value.
func TestVerifySignatureValid(t *testing.T) {
	ts := time.Now().Add(-30 * time.Second).Unix()
	sig := SignDelivery("endpoint-secret", ts, sigTestBody)

	if got := VerifySignature("endpoint-secret", ts, sigTestBody, "sha256="+sig, SignatureTolerance); got != SignatureValid {
		t.Errorf("VerifySignature(prefixed) = %d, want SignatureValid", got)
	}
	if got := VerifySignature("endpoint-secret", ts, sigTestBody, sig, SignatureTolerance); got != SignatureValid {
		t.Errorf("VerifySignature(bare hex) = %d, want SignatureValid", got)
	}
}

// TestVerifySignatureExpired is the replay scenario: a captured (valid)
// signature replayed more than the tolerance after signing must be rejected
// as expired, not accepted.
func TestVerifySignatureExpired(t *testing.T) {
	ts := time.Now().Add(-10 * time.Minute).Unix()
	sig := SignDelivery("endpoint-secret", ts, sigTestBody)

	if got := VerifySignature("endpoint-secret", ts, sigTestBody, "sha256="+sig, SignatureTolerance); got != SignatureExpired {
		t.Errorf("VerifySignature(replayed) = %d, want SignatureExpired", got)
	}
	// The same delivery checked with a tighter tolerance expires even sooner;
	// with a generous tolerance it would still be valid — the tolerance is
	// the caller's policy knob.
	if got := VerifySignature("endpoint-secret", ts, sigTestBody, "sha256="+sig, time.Hour); got != SignatureValid {
		t.Errorf("VerifySignature(1h tolerance) = %d, want SignatureValid", got)
	}
}

// TestVerifySignatureTamperedBody: flipping a byte of the body changes the
// signed material, so the verdict is a bad signature — the attacker cannot
// combine an old signature with new content.
func TestVerifySignatureTamperedBody(t *testing.T) {
	ts := time.Now().Add(-30 * time.Second).Unix()
	sig := SignDelivery("endpoint-secret", ts, sigTestBody)

	tampered := append([]byte(nil), sigTestBody...)
	tampered[len(tampered)-3] = '}'

	if got := VerifySignature("endpoint-secret", ts, tampered, "sha256="+sig, SignatureTolerance); got != SignatureBad {
		t.Errorf("VerifySignature(tampered body) = %d, want SignatureBad", got)
	}
}

// TestVerifySignatureBadSignature covers the remaining rejection shapes: a
// signature made with a different secret, a truncated digest, non-hex junk,
// an empty value, and a non-positive timestamp.
func TestVerifySignatureBadSignature(t *testing.T) {
	ts := time.Now().Add(-30 * time.Second).Unix()
	otherSecret := SignDelivery("other-secret", ts, sigTestBody)

	cases := map[string]string{
		"wrong secret":  otherSecret,
		"truncated":     SignDelivery("endpoint-secret", ts, sigTestBody)[:40],
		"not hex":       "zz-not-a-digest",
		"empty":         "",
		"scheme only":   "sha256=",
		"unknown value": "deadbeef",
	}
	for name, sig := range cases {
		if got := VerifySignature("endpoint-secret", ts, sigTestBody, sig, SignatureTolerance); got != SignatureBad {
			t.Errorf("VerifySignature(%s) = %d, want SignatureBad", name, got)
		}
	}
	if got := VerifySignature("endpoint-secret", 0, sigTestBody, "sha256=ab", SignatureTolerance); got != SignatureBad {
		t.Errorf("VerifySignature(zero timestamp) = %d, want SignatureBad", got)
	}
}

// TestPostSendsTimestampHeader pins the wire format end to end over an
// httptest endpoint: post() sends X-Posta-Timestamp next to X-Posta-Signature,
// the signature verifies against the received body through the exported
// verification helper with the advised tolerance, and a tampered body fails.
func TestPostSendsTimestampHeader(t *testing.T) {
	var gotTS, gotSig string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTS = r.Header.Get(TimestampHeader)
		gotSig = r.Header.Get(SignatureHeader)
		buf := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(buf)
		gotBody = buf
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	d := newPermissiveDispatcher()
	if _, _, err := d.post(srv.URL, "endpoint-secret", sigTestBody); err != nil {
		t.Fatalf("post error: %v", err)
	}

	ts, err := strconv.ParseInt(gotTS, 10, 64)
	if err != nil {
		t.Fatalf("%s header = %q, want unix seconds", TimestampHeader, gotTS)
	}
	if got := VerifySignature("endpoint-secret", ts, gotBody, gotSig, SignatureTolerance); got != SignatureValid {
		t.Errorf("VerifySignature on sent delivery = %d, want SignatureValid", got)
	}
	if got := VerifySignature("endpoint-secret", ts, []byte(`{"event":"tampered"}`), gotSig, SignatureTolerance); got != SignatureBad {
		t.Errorf("VerifySignature on tampered body = %d, want SignatureBad", got)
	}
}

// TestPostNoTimestampWithoutSecret pins that an unsecreted webhook sends
// neither header (the pre-GAP-14 behavior for secret-less endpoints).
func TestPostNoTimestampWithoutSecret(t *testing.T) {
	var gotSig, gotTS string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get(SignatureHeader)
		gotTS = r.Header.Get(TimestampHeader)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	d := newPermissiveDispatcher()
	if _, _, err := d.post(srv.URL, "", sigTestBody); err != nil {
		t.Fatalf("post error: %v", err)
	}
	if gotSig != "" || gotTS != "" {
		t.Errorf("secret-less post sent signature=%q timestamp=%q, want neither", gotSig, gotTS)
	}
}
