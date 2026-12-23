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

package webauthn

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/crypto"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// The credential store (R-19) writes the passkey public key through the
// crypto service: what lands in web_authn_credentials must be AES-256-GCM
// ciphertext ("enc:"-prefixed), never the plaintext base64 COSE key, and the
// read path must hand the service back the decodable plaintext. The fake
// database/sql driver captures the exact bind values gorm writes and serves
// the stored value back to SELECT, so the model's BeforeSave/AfterFind hooks
// are pinned end-to-end through GormCredentialStore.

const waEncTestPlaintext = "cHVibGljLWtleS1ieXRlcw==" // base64 of "public-key-bytes"

type waEncState struct {
	mu sync.Mutex
	// insertPublicKey is the public_key bind value of the last INSERT.
	insertPublicKey string
	// updatePublicKey is the public_key bind value of the last UPDATE.
	updatePublicKey string
	// storedPublicKey is what SELECT returns (what "the database" holds).
	storedPublicKey string
	// savedIDs collects the ids of UPDATE statements (the Save path).
	savedIDs []string
}

func newWaEncState() *waEncState { return &waEncState{} }

var waEncColumns = []string{"id", "user_id", "name", "public_key", "attestation_type",
	"transport", "sign_count", "last_used_at", "created_at"}

type waEncConn struct{ s *waEncState }

func (c *waEncConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("no prepare") }
func (c *waEncConn) Close() error                        { return nil }
func (c *waEncConn) Begin() (driver.Tx, error)           { return waEncTx{}, nil }

type waEncTx struct{}

func (waEncTx) Commit() error   { return nil }
func (waEncTx) Rollback() error { return nil }

type waEncResult struct{ rows int64 }

func (r waEncResult) LastInsertId() (int64, error) { return 0, nil }
func (r waEncResult) RowsAffected() (int64, error) { return r.rows, nil }

type waEncRows struct {
	cols []string
	rows [][]driver.Value
	i    int
}

func (r *waEncRows) Columns() []string { return r.cols }
func (r *waEncRows) Close() error      { return nil }
func (r *waEncRows) Next(dest []driver.Value) error {
	if r.i >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.i])
	r.i++
	return nil
}

type waEncConnector struct{ state *waEncState }

func (c waEncConnector) Connect(context.Context) (driver.Conn, error) {
	return &waEncConn{s: c.state}, nil
}
func (c waEncConnector) Driver() driver.Driver { return waEncDrv{} }

type waEncDrv struct{}

func (waEncDrv) Open(string) (driver.Conn, error) { return nil, errors.New("use sql.OpenDB") }

func waEncGorm(t *testing.T, state *waEncState) *gorm.DB {
	t.Helper()
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: sql.OpenDB(waEncConnector{state})}), &gorm.Config{
		DisableAutomaticPing:   true,
		SkipDefaultTransaction: true,
		Logger:                 gormlogger.Discard,
	})
	if err != nil {
		t.Fatalf("open webauthn encryption fake gorm: %v", err)
	}
	return gdb
}

func waEncArg(args []driver.NamedValue, n int) driver.Value {
	for _, a := range args {
		if a.Ordinal == n {
			return a.Value
		}
	}
	panic(fmt.Sprintf("waEncState: no arg with ordinal %d", n))
}

// waEncColumnIndex parses the INSERT column list and reports the 0-based
// position of the named column.
func waEncColumnIndex(lower string, column string) int {
	start := strings.Index(lower, `"web_authn_credentials" (`)
	if start < 0 {
		return -1
	}
	end := strings.Index(lower[start:], ") values")
	if end < 0 {
		return -1
	}
	cols := strings.Split(strings.ReplaceAll(strings.TrimSpace(lower[start+len(`"web_authn_credentials" (`):start+end]), `"`, ""), ",")
	for i, col := range cols {
		if strings.TrimSpace(col) == column {
			return i
		}
	}
	return -1
}

func (c *waEncConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	lower := strings.Join(strings.Fields(strings.ToLower(query)), " ")
	s := c.s
	switch {
	case strings.Contains(lower, `insert into "web_authn_credentials"`):
		return c.insertCredential(lower, query, args)
	case strings.Contains(lower, `from "web_authn_credentials"`):
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.storedPublicKey == "" {
			return &waEncRows{cols: waEncColumns}, nil
		}
		row := []driver.Value{"cred-1", int64(7), "", s.storedPublicKey, "none",
			[]byte(`["internal"]`), int64(3), nil, time.Now()}
		return &waEncRows{cols: waEncColumns, rows: [][]driver.Value{row}}, nil
	}
	return nil, fmt.Errorf("waEncState: cannot route query: %s", query)
}

// insertCredential captures the public_key bind gorm writes — the value the
// model hook left in the statement is exactly what would reach the database.
func (c *waEncConn) insertCredential(lower, query string, args []driver.NamedValue) (driver.Rows, error) {
	idx := waEncColumnIndex(lower, "public_key")
	if idx < 0 {
		return nil, fmt.Errorf("waEncState: insert without public_key column: %s", query)
	}
	s := c.s
	s.mu.Lock()
	if v, ok := waEncArg(args, idx+1).(string); ok {
		s.insertPublicKey = v
		s.storedPublicKey = v
	}
	s.mu.Unlock()
	if strings.Contains(lower, "returning") {
		// The id bind follows the column order; return it for the scan.
		idIdx := waEncColumnIndex(lower, "id")
		return &waEncRows{cols: []string{"id"}, rows: [][]driver.Value{{waEncArg(args, idIdx+1)}}}, nil
	}
	return &waEncRows{cols: []string{}}, nil
}

func (c *waEncConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	lower := strings.Join(strings.Fields(strings.ToLower(query)), " ")
	s := c.s
	if strings.Contains(lower, `insert into "web_authn_credentials"`) {
		// A plain INSERT without RETURNING rides ExecContext; capture it the
		// same way the QueryContext path does.
		if _, err := c.insertCredential(lower, query, args); err != nil {
			return nil, err
		}
		return waEncResult{rows: 1}, nil
	}
	if strings.Contains(lower, `update "web_authn_credentials"`) {
		// SET "public_key"=$n ... WHERE "id"=$m — parse the assignments out of
		// the SET clause and the WHERE clause separately.
		setStart := strings.Index(lower, " set ")
		whereStart := strings.Index(lower, " where ")
		if setStart < 0 || whereStart < 0 {
			return nil, fmt.Errorf("waEncState: cannot parse update: %s", query)
		}
		var pkOrdinal, idOrdinal int
		for _, assignment := range strings.Split(lower[setStart+len(" set "):whereStart], ",") {
			assignment = strings.TrimSpace(assignment)
			at := strings.Index(assignment, "=$")
			if at < 0 {
				return nil, fmt.Errorf("waEncState: unsupported set %q in: %s", assignment, query)
			}
			col := strings.ReplaceAll(assignment[:at], `"`, "")
			ordinal := 0
			if _, err := fmt.Sscanf(assignment[at+2:], "%d", &ordinal); err != nil {
				return nil, fmt.Errorf("waEncState: bad set bind in %q", assignment)
			}
			switch col {
			case "public_key":
				pkOrdinal = ordinal
			case "id":
				idOrdinal = ordinal
			}
		}
		if pkOrdinal == 0 {
			return nil, fmt.Errorf("waEncState: update without public_key column: %s", query)
		}
		s.mu.Lock()
		if v, ok := waEncArg(args, pkOrdinal).(string); ok {
			s.updatePublicKey = v
			s.storedPublicKey = v
		}
		if idOrdinal > 0 {
			if v, ok := waEncArg(args, idOrdinal).(string); ok {
				s.savedIDs = append(s.savedIDs, v)
			}
		}
		s.mu.Unlock()
		return waEncResult{rows: 1}, nil
	}
	return nil, fmt.Errorf("waEncState: unsupported exec: %s", query)
}

// newWaEncStore builds the store with encryption enabled, restoring the global
// crypto state when the test finishes.
func newWaEncStore(t *testing.T) (*GormCredentialStore, *waEncState) {
	t.Helper()
	crypto.Init("webauthn-encryption-test-key")
	t.Cleanup(func() { crypto.Init("") })
	state := newWaEncState()
	return NewGormCredentialStore(waEncGorm(t, state)), state
}

func waEncCred() *models.WebAuthnCredential {
	return &models.WebAuthnCredential{
		ID:              "cred-1",
		UserID:          7,
		Name:            "Test key",
		PublicKey:       waEncTestPlaintext,
		AttestationType: "none",
		Transport:       []string{"internal"},
		SignCount:       3,
	}
}

// The stored public key is ciphertext produced by the crypto service — never
// the plaintext — and the read path decrypts it back for the ceremonies.
func TestCredentialPublicKeyEncryptedAtRest(t *testing.T) {
	store, state := newWaEncStore(t)

	cred := waEncCred()
	if err := store.Create(cred); err != nil {
		t.Fatalf("Create: %v", err)
	}

	state.mu.Lock()
	stored := state.insertPublicKey
	state.mu.Unlock()
	if !crypto.IsEncrypted(stored) {
		t.Fatalf("stored public key %q is not crypto-service ciphertext", stored)
	}
	if stored == waEncTestPlaintext {
		t.Fatal("the public key was stored in plaintext")
	}
	decrypted, err := crypto.Decrypt(stored)
	if err != nil {
		t.Fatalf("stored value does not decrypt through the crypto service: %v", err)
	}
	if decrypted != waEncTestPlaintext {
		t.Fatalf("decrypted public key = %q, want %q", decrypted, waEncTestPlaintext)
	}

	// The read path hands the service back the decodable plaintext.
	rows, err := store.ListByUser(7)
	if err != nil {
		t.Fatalf("ListByUser: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("ListByUser returned %d rows, want 1", len(rows))
	}
	if rows[0].PublicKey != waEncTestPlaintext {
		t.Fatalf("read public key = %q, want the decrypted plaintext", rows[0].PublicKey)
	}

	// The Save path (sign-count advance after a login) re-encrypts: the
	// decrypted row is written back as fresh ciphertext, never double-wrapped
	// and never plaintext.
	rows[0].SignCount = 9
	if err := store.Save(&rows[0]); err != nil {
		t.Fatalf("Save: %v", err)
	}
	state.mu.Lock()
	updated := state.updatePublicKey
	state.mu.Unlock()
	if !crypto.IsEncrypted(updated) || updated == stored {
		t.Fatalf("Save stored %q, want fresh ciphertext distinct from the insert", updated)
	}
	if dec, err := crypto.Decrypt(updated); err != nil || dec != waEncTestPlaintext {
		t.Fatalf("updated value does not decrypt to the plaintext: %q (%v)", updated, err)
	}
}

// Without a configured encryption key the store degrades to the historical
// behavior instead of failing enrollment: the value is stored as-is (it is a
// PUBLIC key) and reads back unchanged.
func TestCredentialPublicKeyWithoutEncryptionKey(t *testing.T) {
	crypto.Init("") // encryption disabled
	t.Cleanup(func() { crypto.Init("") })
	state := newWaEncState()
	store := NewGormCredentialStore(waEncGorm(t, state))

	if err := store.Create(waEncCred()); err != nil {
		t.Fatalf("Create: %v", err)
	}
	state.mu.Lock()
	stored := state.insertPublicKey
	state.mu.Unlock()
	if stored != waEncTestPlaintext {
		t.Fatalf("with encryption disabled the key should be stored as-is, got %q", stored)
	}

	rows, err := store.ListByUser(7)
	if err != nil {
		t.Fatalf("ListByUser: %v", err)
	}
	if len(rows) != 1 || rows[0].PublicKey != waEncTestPlaintext {
		t.Fatalf("read public key = %+v, want the stored value unchanged", rows)
	}
}
