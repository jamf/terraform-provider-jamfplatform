// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package criteria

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

// TestCriteriaSettledAtPlanTime pins the guard's rule against
// CriteriaAtPlanTime's: the two agree on every shape, so a ModifyPlan guarded
// by one decodes exactly when the other would.
func TestCriteriaSettledAtPlanTime(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := schema.Schema{Attributes: map[string]schema.Attribute{
		"criteria": schema.ListNestedAttribute{
			Optional:     true,
			NestedObject: schema.NestedAttributeObject{Attributes: CriterionAttributes([]string{"is"})},
		},
	}}
	objectType := CriterionObjectType()
	known := types.ObjectValueMust(objectType.AttrTypes, map[string]attr.Value{
		"priority":                types.Int64Unknown(),
		"name":                    types.StringValue("Computer Name"),
		"search_type":             types.StringValue("is"),
		"value":                   types.StringValue("mac-01"),
		"and_or":                  types.StringValue("and"),
		"has_opening_parenthesis": types.BoolValue(false),
		"has_closing_parenthesis": types.BoolValue(false),
	})

	cases := []struct {
		name string
		list types.List
		want bool
	}{
		{"null list", types.ListNull(objectType), true},
		{"known list with an unknown leaf", types.ListValueMust(objectType, []attr.Value{known}), true},
		{"unknown list", types.ListUnknown(objectType), false},
		{"unknown element", types.ListValueMust(objectType, []attr.Value{known, types.ObjectUnknown(objectType.AttrTypes)}), false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			state := tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}
			if diags := state.SetAttribute(ctx, path.Root("criteria"), tc.list); diags.HasError() {
				t.Fatalf("setting criteria: %v", diags)
			}
			plan := tfsdk.Plan{Schema: s, Raw: state.Raw}
			got, diags := CriteriaSettledAtPlanTime(ctx, plan, path.Root("criteria"))
			if diags.HasError() {
				t.Fatalf("unexpected diagnostics: %v", diags)
			}
			if got != tc.want {
				t.Errorf("settled = %v, want %v", got, tc.want)
			}
			if _, agrees, _ := CriteriaAtPlanTime(ctx, plan, path.Root("criteria")); agrees != got {
				t.Errorf("CriteriaAtPlanTime settled = %v, CriteriaSettledAtPlanTime = %v", agrees, got)
			}
		})
	}
}
