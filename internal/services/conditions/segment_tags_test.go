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

package conditions

import (
	"strings"
	"testing"

	"github.com/goposta/posta/internal/models"
)

// The tags criterion (RF-F076): in_tags / not_in_tags compile to a
// correlated EXISTS over the tag join whose labels travel as bind vars. The
// tests pin the guarded-whitelist behavior — validation rejects everything
// but the two operators on the "tags" field, the SQL text never contains a
// label (injection stays bound), and the workspace correlation keeps
// same-named tags of other workspaces out.

func tagsCondition(op string, value any) models.SegmentCondition {
	return models.SegmentCondition{
		Logic: models.SegmentLogicAnd,
		Groups: []models.SegmentConditionGroup{{
			Logic: models.SegmentLogicAnd,
			Rules: []models.SegmentConditionRule{{Field: "tags", Operator: op, Value: value}},
		}},
	}
}

func TestInTagsValidation(t *testing.T) {
	valid := []string{"in_tags", "not_in_tags"}
	for _, op := range valid {
		cond := tagsCondition(op, []any{"vip"})
		if errs := ValidateSegmentCondition(cond); len(errs) != 0 {
			t.Errorf("operator %q with a tag array should validate, got %v", op, errs)
		}
	}

	cases := []struct {
		name string
		cond models.SegmentCondition
		want string
	}{
		{
			name: "unknown operator on tags",
			cond: tagsCondition("equals", []any{"vip"}),
			want: `operator "equals" is not allowed for field "tags"`,
		},
		{
			name: "non-array value",
			cond: tagsCondition("in_tags", "vip"),
			want: `operator "in_tags" requires a non-empty array of tag names`,
		},
		{
			name: "empty array",
			cond: tagsCondition("in_tags", []any{}),
			want: `operator "in_tags" requires a non-empty array of tag names`,
		},
		{
			name: "non-string element",
			cond: tagsCondition("in_tags", []any{"vip", 3.0}),
			want: `operator "in_tags" requires non-empty string tag names`,
		},
		{
			name: "blank label",
			cond: tagsCondition("not_in_tags", []any{"   "}),
			want: `operator "not_in_tags" requires non-empty string tag names`,
		},
	}
	for _, tc := range cases {
		errs := ValidateSegmentCondition(tc.cond)
		if len(errs) != 1 || !strings.Contains(errs[0], tc.want) {
			t.Errorf("%s: problems = %v, want one containing %q", tc.name, errs, tc.want)
		}
	}

	// The field name is exact: "tag" (singular) is not whitelisted.
	singular := tagsCondition("in_tags", []any{"vip"})
	singular.Groups[0].Rules[0].Field = "tag"
	if errs := ValidateSegmentCondition(singular); len(errs) != 1 || !strings.Contains(errs[0], `unknown field "tag"`) {
		t.Errorf("singular field: problems = %v, want unknown field", errs)
	}
}

func TestInTagsBuildsCorrelatedExistsWithBoundLabels(t *testing.T) {
	sql, args, err := BuildSegmentConditionSQL(tagsCondition("in_tags", []any{"vip", "lead"}))
	if err != nil {
		t.Fatalf("build: %v", err)
	}

	// The membership subquery correlates the tag's workspace with the
	// subscriber row's workspace, so a same-named tag of another workspace
	// can never match.
	if !strings.Contains(sql, "tags.workspace_id = subscribers.workspace_id") {
		t.Errorf("workspace correlation missing from %s", sql)
	}
	if !strings.Contains(sql, "subscriber_tags.subscriber_id = subscribers.id") {
		t.Errorf("join correlation missing from %s", sql)
	}
	if !strings.Contains(sql, "EXISTS (SELECT 1 FROM subscriber_tags") {
		t.Errorf("EXISTS shape missing from %s", sql)
	}

	// Labels are bound, not interpolated: the SQL text carries exactly two
	// placeholders inside the IN list and the labels ride the args verbatim.
	if got := strings.Count(sql, "?"); got != 2 {
		t.Errorf("expected 2 bind placeholders, got %d in %s", got, sql)
	}
	for _, label := range []string{"vip", "lead"} {
		if strings.Contains(sql, label) {
			t.Errorf("label %q leaked into the SQL text: %s", label, sql)
		}
	}
	if len(args) != 2 || args[0] != "vip" || args[1] != "lead" {
		t.Fatalf("args = %v, want [vip lead]", args)
	}
}

func TestNotInTagsNegatesTheMembership(t *testing.T) {
	sql, args, err := BuildSegmentConditionSQL(tagsCondition("not_in_tags", []any{"bounced"}))
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	// The builder paren-wraps its fragment (gorm re-wraps when composing), so
	// the negation is asserted by containment, not as a prefix.
	if !strings.Contains(sql, "NOT EXISTS") {
		t.Errorf("not_in_tags should negate the EXISTS, got %s", sql)
	}
	if len(args) != 1 || args[0] != "bounced" {
		t.Fatalf("args = %v, want [bounced]", args)
	}
	if strings.Contains(sql, "bounced") {
		t.Errorf("label %q leaked into the SQL text: %s", "bounced", sql)
	}
}

func TestInTagsEscapesNothingBecauseItBindsEverything(t *testing.T) {
	// An injection-shaped label must arrive as a value, not as SQL: quotes,
	// semicolons, LIKE wildcards and comment markers all stay inside the
	// bound argument.
	hostile := []any{"'; DROP TABLE subscribers;--", "100%_vip"}
	sql, args, err := BuildSegmentConditionSQL(tagsCondition("in_tags", hostile))
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if strings.Count(sql, "?") != 2 {
		t.Errorf("expected 2 bind placeholders, got %d in %s", strings.Count(sql, "?"), sql)
	}
	for _, needle := range []string{"DROP TABLE", "--", "%_", "'"} {
		if strings.Contains(sql, needle) {
			t.Errorf("hostile fragment %q leaked into the SQL text: %s", needle, sql)
		}
	}
	if len(args) != 2 || args[0] != hostile[0] || args[1] != hostile[1] {
		t.Fatalf("args = %v, want the hostile labels verbatim", args)
	}
}

func TestInTagsComposesUnderDryRun(t *testing.T) {
	// End-to-end through gorm: the fragment binds correctly as a WHERE
	// argument next to the workspace scope (DryRun, no database).
	frag, args, err := BuildSegmentConditionSQL(tagsCondition("in_tags", []any{"vip"}))
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	build := dryQuery(t)
	q := build().Where("workspace_id = ?", 42).Where(frag, args...)
	sql, vars := sqlOf(t, q)

	// DryRun renders the postgres dialect's $N binds, not bare ?s.
	if !strings.Contains(sql, "workspace_id = $1") || !strings.Contains(sql, "EXISTS") {
		t.Errorf("composed query lost the scope or the tag subquery: %s", sql)
	}
	if len(vars) != 2 || vars[0] != 42 || vars[1] != "vip" {
		t.Fatalf("bind vars = %v, want [42 vip]", vars)
	}
}
