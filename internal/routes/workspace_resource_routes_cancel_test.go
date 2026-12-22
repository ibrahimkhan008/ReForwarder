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
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program. If not, see <https://www.gnu.org/licenses/>.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package routes

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/goposta/posta/internal/config"
	"github.com/jkaninda/okapi"
)

// The scheduled-send cancel surface (GAP-01) is pinned at the definition
// level, the same wiring-test shape as workspace_rbac_test.go: the real
// workspaceResourceRoutes() with a bare handler set (registration only
// captures handler references, nothing is dispatched) asserts that the
// cancel endpoint is registered exactly once, workspace-scoped like the
// retry endpoint it sits beside, and serves the same response contract.

// TestWorkspaceResourceRoutesRegisterEmailCancel pins the route wiring.
func TestWorkspaceResourceRoutesRegisterEmailCancel(t *testing.T) {
	o := okapi.NewTestServer(t)
	r := &Router{
		app: o.Okapi,
		cfg: &config.Config{},
		v1:  o.Group("/api/v1"),
	}
	defs := r.workspaceResourceRoutes()

	count := func(method, path string) (int, okapi.RouteDefinition) {
		n := 0
		var def okapi.RouteDefinition
		for i := range defs {
			if defs[i].Method == method && defs[i].Path == path {
				n++
				def = defs[i]
			}
		}
		return n, def
	}

	cancelN, cancel := count(http.MethodPost, "/emails/{id}/cancel")
	if cancelN != 1 {
		t.Fatalf("POST /emails/{id}/cancel registered %d times, want exactly 1", cancelN)
	}
	retryN, retry := count(http.MethodPost, "/emails/{id}/retry")
	if retryN != 1 {
		t.Fatalf("POST /emails/{id}/retry registered %d times, want exactly 1 (cancel must not displace it)", retryN)
	}

	if cancel.Summary != "Cancel scheduled email" {
		t.Errorf("cancel Summary = %q, want %q", cancel.Summary, "Cancel scheduled email")
	}
	// The description documents the semantics that make the endpoint safe:
	// owner-only, scheduled-only, and the delayed task's no-op.
	for _, want := range []string{"send_at", "scheduled"} {
		if !strings.Contains(cancel.Description, want) {
			t.Errorf("cancel Description must mention %q, got %q", want, cancel.Description)
		}
	}

	// Same workspace-scoped group and response contract as the retry entry.
	if cancel.Group != retry.Group {
		t.Errorf("cancel route is not in the retry route's group — both must be workspace-scoped")
	}
	if !reflect.DeepEqual(cancel.Response, retry.Response) {
		t.Errorf("cancel Response = %#v, want the retry entry's contract %#v", cancel.Response, retry.Response)
	}
}
