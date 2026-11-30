// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package helpers

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// knownObjectLeaf is the flat model KnownObjectAt decodes in these tests.
type knownObjectLeaf struct {
	Name types.String `tfsdk:"name"`
}

// knownObjectSchema has an outer block holding an inner block holding a name.
func knownObjectSchema() schema.Schema {
	return schema.Schema{Attributes: map[string]schema.Attribute{
		"outer": schema.SingleNestedAttribute{
			Optional: true,
			Attributes: map[string]schema.Attribute{
				"inner": schema.SingleNestedAttribute{
					Optional:   true,
					Attributes: map[string]schema.Attribute{"name": schema.StringAttribute{Optional: true}},
				},
			},
		},
	}}
}

// TestKnownObjectAt pins the three outcomes: a known block decodes, and a null
// or unknown block reads as nil without a diagnostic, including a block beneath
// an unknown parent, which the framework reads as null.
func TestKnownObjectAt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := knownObjectSchema()
	outer := path.Root("outer")
	inner := outer.AtName("inner")
	innerType := types.ObjectType{AttrTypes: map[string]attr.Type{"name": types.StringType}}

	cases := []struct {
		name  string
		at    path.Path
		value attr.Value
		want  *knownObjectLeaf
	}{
		{
			name:  "known block",
			at:    inner,
			value: types.ObjectValueMust(innerType.AttrTypes, map[string]attr.Value{"name": types.StringValue("a")}),
			want:  &knownObjectLeaf{Name: types.StringValue("a")},
		},
		{
			name:  "known block with an unknown leaf",
			at:    inner,
			value: types.ObjectValueMust(innerType.AttrTypes, map[string]attr.Value{"name": types.StringUnknown()}),
			want:  &knownObjectLeaf{Name: types.StringUnknown()},
		},
		{name: "null block", at: inner, value: types.ObjectNull(innerType.AttrTypes)},
		{name: "unknown block", at: inner, value: types.ObjectUnknown(innerType.AttrTypes)},
		{
			name:  "block beneath an unknown parent",
			at:    outer,
			value: types.ObjectUnknown(map[string]attr.Type{"inner": innerType}),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			plan := tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}
			if diags := plan.SetAttribute(ctx, tc.at, tc.value); diags.HasError() {
				t.Fatalf("setting %s: %v", tc.at, diags)
			}
			got, diags := KnownObjectAt[knownObjectLeaf](ctx, tfsdk.Plan{Schema: s, Raw: plan.Raw}, inner)
			if len(diags) > 0 {
				t.Fatalf("unexpected diagnostics: %v", diags)
			}
			if (got == nil) != (tc.want == nil) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			if got != nil && !got.Name.Equal(tc.want.Name) {
				t.Errorf("name = %v, want %v", got.Name, tc.want.Name)
			}
		})
	}
}
