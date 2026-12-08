// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package criteria

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/proclassic"
)

func TestBuildCriterionSlice_PrioritiesDefaultsAndSort(t *testing.T) {
	models := []CriterionModel{
		{
			Name:       types.StringValue("Computer Name"),
			SearchType: types.StringValue("like"),
			Value:      types.StringValue("lab"),
			// priority/and_or/parens omitted → index + defaults.
			Priority:              types.Int64Null(),
			AndOr:                 types.StringNull(),
			HasOpeningParenthesis: types.BoolNull(),
			HasClosingParenthesis: types.BoolNull(),
		},
		{
			Name:       types.StringValue("Serial Number"),
			SearchType: types.StringValue("is"),
			Value:      types.StringValue("X"),
			Priority:   types.Int64Value(1),
			AndOr:      types.StringValue("or"),
		},
	}

	out := BuildCriterionSlice(models)
	if len(out) != 2 {
		t.Fatalf("expected 2 criteria, got %d", len(out))
	}
	// priority[0] from index, priority[1] explicit.
	if out[0].Priority == nil || *out[0].Priority != 0 {
		t.Errorf("priority[0] expected 0 (index), got %v", out[0].Priority)
	}
	if out[1].Priority == nil || *out[1].Priority != 1 {
		t.Errorf("priority[1] expected 1, got %v", out[1].Priority)
	}
	// and_or default "and" when null; explicit "or" preserved.
	if out[0].AndOr == nil || *out[0].AndOr != "and" {
		t.Errorf("and_or[0] expected default 'and', got %v", out[0].AndOr)
	}
	if out[1].AndOr == nil || *out[1].AndOr != "or" {
		t.Errorf("and_or[1] expected 'or', got %v", out[1].AndOr)
	}
	// Parens default to false (non-nil) when null.
	if out[0].OpeningParen == nil || *out[0].OpeningParen {
		t.Errorf("opening_paren[0] expected false, got %v", out[0].OpeningParen)
	}
	if out[0].ClosingParen == nil || *out[0].ClosingParen {
		t.Errorf("closing_paren[0] expected false, got %v", out[0].ClosingParen)
	}
}

func TestBuildCriterionSlice_SortsByPriority(t *testing.T) {
	models := []CriterionModel{
		{Name: types.StringValue("b"), SearchType: types.StringValue("is"), Value: types.StringValue("y"), Priority: types.Int64Value(2)},
		{Name: types.StringValue("a"), SearchType: types.StringValue("is"), Value: types.StringValue("x"), Priority: types.Int64Value(0)},
		{Name: types.StringValue("c"), SearchType: types.StringValue("is"), Value: types.StringValue("z"), Priority: types.Int64Value(1)},
	}
	out := BuildCriterionSlice(models)
	for i := 1; i < len(out); i++ {
		if *out[i-1].Priority > *out[i].Priority {
			t.Fatalf("not sorted by priority: %d then %d", *out[i-1].Priority, *out[i].Priority)
		}
	}
}

func TestBuildCriterionSlice_EmptyInputReturnsNonNilEmptySlice(t *testing.T) {
	// Always-emit contract: an empty input must produce a non-nil (empty) slice
	// so callers can wrap it in an always-emitted <criteria> element to clear
	// criteria server-side.
	out := BuildCriterionSlice(nil)
	if out == nil {
		t.Fatal("expected non-nil empty slice for empty input")
	}
	if len(out) != 0 {
		t.Fatalf("expected length 0, got %d", len(out))
	}
}

func TestFlattenCriterionSlice_NilAndEmptyReturnNil(t *testing.T) {
	if got := FlattenCriterionSlice(nil, nil); got != nil {
		t.Errorf("nil wrapper should flatten to nil, got %v", got)
	}
	empty := []proclassic.Criterion{}
	if got := FlattenCriterionSlice(&empty, nil); got != nil {
		t.Errorf("empty slice should flatten to nil, got %v", got)
	}
}

func TestFlattenCriterionSlice_CopiesFields(t *testing.T) {
	name := "Computer Name"
	st := "like"
	val := "lab"
	andOr := "and"
	pri := 3
	open := true
	closeP := false
	src := []proclassic.Criterion{{
		Name:         &name,
		SearchType:   &st,
		Value:        &val,
		AndOr:        &andOr,
		Priority:     &pri,
		OpeningParen: &open,
		ClosingParen: &closeP,
	}}

	out := FlattenCriterionSlice(&src, nil)
	if len(out) != 1 {
		t.Fatalf("expected 1 criterion, got %d", len(out))
	}
	c := out[0]
	if c.Name.ValueString() != name {
		t.Errorf("name mismatch: %q", c.Name.ValueString())
	}
	if c.SearchType.ValueString() != st {
		t.Errorf("search_type mismatch: %q", c.SearchType.ValueString())
	}
	if c.Priority.ValueInt64() != int64(pri) {
		t.Errorf("priority mismatch: %d", c.Priority.ValueInt64())
	}
	if !c.HasOpeningParenthesis.ValueBool() {
		t.Errorf("opening paren should be true")
	}
	if c.HasClosingParenthesis.ValueBool() {
		t.Errorf("closing paren should be false")
	}
}

func TestFlattenCriterionSlice_EmptyValueReadsAsEmptyString(t *testing.T) {
	name := "Computer Name"
	empty := ""
	src := []proclassic.Criterion{
		{Name: &name, Value: &empty},
		{Name: &name},
	}

	out := FlattenCriterionSlice(&src, nil)
	for i, c := range out {
		if c.Value.IsNull() || c.Value.ValueString() != "" {
			t.Errorf("criterion %d: expected value \"\", got %s", i, c.Value)
		}
	}
}

// TestFlattenCriterionSlice_KeepsNameAndValueTheServerTrims covers issue #517:
// classic saves a criterion's name and value without their outer whitespace
// (probed 2026-10-20). Prior criteria are matched by position; a different
// server value wins, and a criterion with no prior takes the wire value.
func TestFlattenCriterionSlice_KeepsNameAndValueTheServerTrims(t *testing.T) {
	src := []proclassic.Criterion{
		{Name: new("Computer Name"), SearchType: new("like"), Value: new("lab")},
		{Name: new("Username"), SearchType: new("is"), Value: new("renamed")},
		{Name: new("Full Name"), SearchType: new("is"), Value: new("x")},
	}
	prior := []CriterionModel{
		{Name: types.StringValue("Computer Name "), Value: types.StringValue(" lab\n")},
		{Name: types.StringValue("Username"), Value: types.StringValue("x ")},
	}
	out := FlattenCriterionSlice(&src, prior)
	if len(out) != 3 {
		t.Fatalf("expected 3 criteria, got %d", len(out))
	}
	if out[0].Name.ValueString() != "Computer Name " || out[0].Value.ValueString() != " lab\n" {
		t.Errorf("trimmed name/value must keep the planned ones, got %q / %q", out[0].Name.ValueString(), out[0].Value.ValueString())
	}
	if out[1].Value.ValueString() != "renamed" {
		t.Errorf("a different server value must win, got %q", out[1].Value.ValueString())
	}
	if out[2].Name.ValueString() != "Full Name" || out[2].Value.ValueString() != "x" {
		t.Errorf("a criterion with no prior must take the wire value, got %q / %q", out[2].Name.ValueString(), out[2].Value.ValueString())
	}
}

// TestCriteriaStateValue_KeepsTheTargetsSpellingOfNoCriteria pins the
// empty-versus-absent rule an Optional+Computed criteria list depends on. Jamf
// Pro reports no criteria the same way after `criteria = []` and after an
// omitted attribute, so a known target must keep the empty list, or `[]` never
// converges, and a null or unknown target must stay null, or every state written
// before the attribute became Computed changes on its next refresh.
func TestCriteriaStateValue_KeepsTheTargetsSpellingOfNoCriteria(t *testing.T) {
	empty, diags := CriteriaListValue(t.Context(), nil)
	if diags.HasError() {
		t.Fatalf("building the empty target: %v", diags)
	}
	cases := map[string]struct {
		target   types.List
		wantNull bool
	}{
		"an authored empty list":      {empty, false},
		"an omitted attribute":        {types.ListNull(CriterionObjectType()), true},
		"a create with no criteria":   {types.ListUnknown(CriterionObjectType()), true},
		"a zero value from an import": {types.List{}, true},
	}
	for label, tc := range cases {
		t.Run(label, func(t *testing.T) {
			got, diags := CriteriaStateValue(t.Context(), nil, tc.target)
			if diags.HasError() {
				t.Fatalf("unexpected diagnostics: %v", diags)
			}
			if got.IsUnknown() {
				t.Fatal("state must never hold an unknown criteria list")
			}
			if got.IsNull() != tc.wantNull {
				t.Errorf("null = %v, want %v", got.IsNull(), tc.wantNull)
			}
			if !got.IsNull() && len(got.Elements()) != 0 {
				t.Errorf("expected no elements, got %d", len(got.Elements()))
			}
			if !got.ElementType(t.Context()).Equal(CriterionObjectType()) {
				t.Errorf("element type must be the criterion object, got %s", got.ElementType(t.Context()))
			}
		})
	}
}

// TestCriteriaStateValue_StoredCriteriaWinOverAnyTarget pins that the target
// only decides how to spell an empty read. Criteria Jamf Pro holds always reach
// state, including on an import, which is how a group imported with a minimal
// configuration keeps its criteria in the plan.
func TestCriteriaStateValue_StoredCriteriaWinOverAnyTarget(t *testing.T) {
	stored := []CriterionModel{{
		Priority:              types.Int64Value(0),
		Name:                  types.StringValue("Model"),
		SearchType:            types.StringValue("like"),
		Value:                 types.StringValue("MacBook"),
		AndOr:                 types.StringValue("and"),
		HasOpeningParenthesis: types.BoolValue(false),
		HasClosingParenthesis: types.BoolValue(false),
	}}
	for label, target := range map[string]types.List{
		"null":    types.ListNull(CriterionObjectType()),
		"unknown": types.ListUnknown(CriterionObjectType()),
	} {
		t.Run(label, func(t *testing.T) {
			got, diags := CriteriaStateValue(t.Context(), stored, target)
			if diags.HasError() {
				t.Fatalf("unexpected diagnostics: %v", diags)
			}
			models, diags := CriteriaModelsFromList(t.Context(), got)
			if diags.HasError() {
				t.Fatalf("decoding: %v", diags)
			}
			if len(models) != 1 || models[0].Name.ValueString() != "Model" {
				t.Errorf("expected the stored criterion, got %+v", models)
			}
		})
	}
}
