// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package sso_connection

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// connectionSchema is the resource's real schema.
func connectionSchema(t *testing.T) resourceschema.Schema {
	t.Helper()
	var resp resource.SchemaResponse
	(&ConnectionResource{}).Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	return resp.Schema
}

// replacementsFor runs ModifyPlan on an update from recorded to planned and
// returns the paths it planned to replace, failing on any diagnostic.
func replacementsFor(t *testing.T, s resourceschema.Schema, recorded, planned tftypes.Value) []string {
	t.Helper()
	var resp resource.ModifyPlanResponse
	(&ConnectionResource{}).ModifyPlan(context.Background(), resource.ModifyPlanRequest{
		State: tfsdk.State{Schema: s, Raw: recorded},
		Plan:  tfsdk.Plan{Schema: s, Raw: planned},
	}, &resp)
	if len(resp.Diagnostics) > 0 {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}
	out := make([]string, 0, len(resp.RequiresReplace))
	for _, p := range resp.RequiresReplace {
		out = append(out, p.String())
	}
	return out
}

// equalPaths reports whether got lists exactly want, in order.
func equalPaths(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// TestModifyPlan_KnownValuesReplaceExactlyTheChangedAttribute pins the
// replacement decision on fully known plans, at the top level and inside a
// block. It was written against the whole-model decode and passes unchanged on
// the decode that nulls unknown attributes first.
func TestModifyPlan_KnownValuesReplaceExactlyTheChangedAttribute(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := connectionSchema(t)
	recorded := connectionValue(ctx, t, s, withOIDCConfiguration(), withID(unitConnectionID), withGroupNameFilter())

	cases := []struct {
		name   string
		change connectionSetter
		want   []string
	}{
		{"no change", func(context.Context, *testing.T, *tfsdk.State) {}, []string{}},
		{"name", setAttributeValue(path.Root("name"), "tf-unit-renamed"), []string{"name"}},
		{"inside generic_oidc", setAttributeValue(path.Root("generic_oidc").AtName("issuer_url"), "other.example"), []string{"generic_oidc"}},
		{"domains", setAttributeValue(path.Root("domains"), []string{"other.example"}), []string{"domains"}},
		{"group_name_filter removed", setAttributeValue(path.Root("group_name_filter"), types.ObjectNull(groupNameFilterAttrTypes(ctx, t, s))), []string{"group_name_filter"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			planned := connectionValue(ctx, t, s, withOIDCConfiguration(), withID(unitConnectionID), withGroupNameFilter(), tc.change)
			if got := replacementsFor(t, s, recorded, planned); !equalPaths(got, tc.want) {
				t.Fatalf("RequiresReplace = %v, want %v", got, tc.want)
			}
		})
	}
}

// groupNameFilterAttrTypes is the object type of group_name_filter.
func groupNameFilterAttrTypes(ctx context.Context, t *testing.T, s resourceschema.Schema) map[string]attr.Type {
	t.Helper()
	typ, diags := s.TypeAtPath(ctx, path.Root("group_name_filter"))
	if diags.HasError() {
		t.Fatalf("type: %v", diags)
	}
	return typ.(types.ObjectType).AttrTypes
}

// TestModifyPlan_AWhollyUnknownBlockReplacesNothing pins that a block or
// collection whose whole value is unknown, such as one taken from another
// resource's attribute before it exists, neither fails the plan nor plans a
// replacement, and that a known change beside it still replaces.
func TestModifyPlan_AWhollyUnknownBlockReplacesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := connectionSchema(t)
	recorded := connectionValue(ctx, t, s, withOIDCConfiguration(), withID(unitConnectionID))

	for _, name := range []string{"generic_oidc", "entra", "okta", "google_workspace", "group_name_filter", "enabled_products", "enabled_environments"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			unknown := func(ctx context.Context, t *testing.T, state *tfsdk.State) {
				t.Helper()
				typ, diags := s.TypeAtPath(ctx, path.Root(name))
				if diags.HasError() {
					t.Fatalf("type: %v", diags)
				}
				value, err := typ.ValueFromTerraform(ctx, tftypes.NewValue(typ.TerraformType(ctx), tftypes.UnknownValue))
				if err != nil {
					t.Fatalf("unknown value: %v", err)
				}
				setAttribute(ctx, t, state, path.Root(name), value)
			}
			planned := connectionValue(ctx, t, s, withOIDCConfiguration(), withID(unitConnectionID), unknown)
			if got := replacementsFor(t, s, recorded, planned); len(got) != 0 {
				t.Fatalf("RequiresReplace = %v, want none for an unknown %s", got, name)
			}
			renamed := connectionValue(ctx, t, s, withOIDCConfiguration(), withID(unitConnectionID), unknown, setAttributeValue(path.Root("name"), "tf-unit-renamed"))
			if got := replacementsFor(t, s, recorded, renamed); !equalPaths(got, []string{"name"}) {
				t.Fatalf("RequiresReplace = %v, want [name] beside an unknown %s", got, name)
			}
		})
	}
}
