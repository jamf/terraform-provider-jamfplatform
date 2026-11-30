// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package omitkeeps

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
)

// TestStringProblems proves the guard tells the shapes apart: both carry
// modifiers pass, and a Default, a missing modifier or a plain Optional
// attribute each fail.
func TestStringProblems(t *testing.T) {
	t.Parallel()
	usfu := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	tests := []struct {
		name     string
		attr     schema.StringAttribute
		wantPass bool
	}{
		{"use state for unknown", schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: usfu}, true},
		{"non-null twin", schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseNonNullStateForUnknown()}}, true},
		{"default", schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("-1"), PlanModifiers: usfu}, false},
		{"no modifier", schema.StringAttribute{Optional: true, Computed: true}, false},
		{"optional only", schema.StringAttribute{Optional: true, PlanModifiers: usfu}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sch := schema.Schema{Attributes: map[string]schema.Attribute{
				"id":      schema.StringAttribute{Computed: true},
				"site_id": tc.attr,
			}}
			got := stringProblems(sch, "site_id", "7")
			if pass := len(got) == 0; pass != tc.wantPass {
				t.Fatalf("pass = %t, want %t; problems: %v", pass, tc.wantPass, got)
			}
		})
	}
}

// TestBoolProblems is TestStringProblems for a bool.
func TestBoolProblems(t *testing.T) {
	t.Parallel()
	usfu := []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}
	tests := []struct {
		name     string
		attr     schema.BoolAttribute
		wantPass bool
	}{
		{"use state for unknown", schema.BoolAttribute{Optional: true, Computed: true, PlanModifiers: usfu}, true},
		{"default", schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true), PlanModifiers: usfu}, false},
		{"no modifier", schema.BoolAttribute{Optional: true, Computed: true}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sch := schema.Schema{Attributes: map[string]schema.Attribute{
				"id":   schema.StringAttribute{Computed: true},
				"flag": tc.attr,
			}}
			got := boolProblems(sch, "flag", false)
			if pass := len(got) == 0; pass != tc.wantPass {
				t.Fatalf("pass = %t, want %t; problems: %v", pass, tc.wantPass, got)
			}
		})
	}
}
