// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package omitkeeps

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/planmodifiers"
)

// TestBoolCreatesProblems proves the create-value guard passes the create-only
// modifier, top-level and nested, with or without a RequiresReplace after it,
// and fails a Default, a plain carry modifier (a create stays unknown), a lone
// RequiresReplace (an omitted update replaces) and a plain Optional attribute.
func TestBoolCreatesProblems(t *testing.T) {
	t.Parallel()
	createOnly := []planmodifier.Bool{planmodifiers.CreateOnlyDefaultBool(true)}
	tests := []struct {
		name     string
		attr     schema.BoolAttribute
		wantPass bool
	}{
		{"create-only default", schema.BoolAttribute{Optional: true, Computed: true, PlanModifiers: createOnly}, true},
		{"create-only default before requires replace", schema.BoolAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.Bool{planmodifiers.CreateOnlyDefaultBool(true), boolplanmodifier.RequiresReplace()}}, true},
		{"schema default", schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true), PlanModifiers: createOnly}, false},
		{"carry only", schema.BoolAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}}, false},
		{"requires replace alone", schema.BoolAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()}}, false},
		{"optional only", schema.BoolAttribute{Optional: true, PlanModifiers: createOnly}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			top := schema.Schema{Attributes: map[string]schema.Attribute{"id": schema.StringAttribute{Computed: true}, "flag": tc.attr}}
			got := boolCreatesProblems(top, path.Root("flag"), false, true)
			if pass := len(got) == 0; pass != tc.wantPass {
				t.Errorf("top-level: pass = %t, want %t; problems: %v", pass, tc.wantPass, got)
			}
			nested := schema.Schema{Attributes: map[string]schema.Attribute{
				"id":  schema.StringAttribute{Computed: true},
				"blk": schema.SingleNestedAttribute{Optional: true, Attributes: map[string]schema.Attribute{"flag": tc.attr, "other": schema.StringAttribute{Optional: true}}},
			}}
			got = boolCreatesProblems(nested, path.Root("blk").AtName("flag"), false, true)
			if pass := len(got) == 0; pass != tc.wantPass {
				t.Errorf("nested: pass = %t, want %t; problems: %v", pass, tc.wantPass, got)
			}
		})
	}
}

// TestStringAndInt64CreatesProblems covers the two siblings: the create-only
// modifier passes and a Default fails.
func TestStringAndInt64CreatesProblems(t *testing.T) {
	t.Parallel()
	sch := schema.Schema{Attributes: map[string]schema.Attribute{
		"s":  schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.String{planmodifiers.CreateOnlyDefaultString("Any")}},
		"sd": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("Any")},
		"n":  schema.Int64Attribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.Int64{planmodifiers.CreateOnlyDefaultInt64(30)}},
		"nd": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(30)},
	}}
	if got := stringCreatesProblems(sch, path.Root("s"), "Mac", "Any"); len(got) != 0 {
		t.Errorf("string create-only: %v", got)
	}
	if got := stringCreatesProblems(sch, path.Root("sd"), "Mac", "Any"); len(got) == 0 {
		t.Error("string Default passed")
	}
	if got := int64CreatesProblems(sch, path.Root("n"), 90, 30); len(got) != 0 {
		t.Errorf("int64 create-only: %v", got)
	}
	if got := int64CreatesProblems(sch, path.Root("nd"), 90, 30); len(got) == 0 {
		t.Error("int64 Default passed")
	}
}
