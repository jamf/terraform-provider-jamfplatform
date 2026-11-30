// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package mac_app_store_app

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"
)

// macAppSchema is the resource's real schema, so the check is exercised against
// the attribute paths it will meet in a plan.
func macAppSchema(t *testing.T) schema.Schema {
	t.Helper()
	resp := &resource.SchemaResponse{}
	NewMacAppResource().Schema(context.Background(), resource.SchemaRequest{}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	return resp.Schema
}

// countingSearcher is an ldapgroups.Searcher that finds no directory group and
// counts the searches made, so a test can tell the preflight ran.
type countingSearcher struct {
	searches int
}

func (s *countingSearcher) SearchLdapGroupsV1(context.Context, string) (*pro.LdapGroupSearchResults, error) {
	s.searches++
	return &pro.LdapGroupSearchResults{}, nil
}

// unknownObject returns a wholly unknown value for the object attribute at p.
func unknownObject(ctx context.Context, t *testing.T, s schema.Schema, p path.Path) types.Object {
	t.Helper()
	typ, diags := s.TypeAtPath(ctx, p)
	if diags.HasError() {
		t.Fatalf("type at %s: %v", p, diags)
	}
	return types.ObjectUnknown(typ.(types.ObjectType).AttrTypes)
}

// planRawWith builds a raw object, null everywhere except the given values.
func planRawWith(ctx context.Context, t *testing.T, s schema.Schema, values map[string]attr.Value, paths map[string]path.Path) tftypes.Value {
	t.Helper()
	state := tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}
	for key, v := range values {
		if diags := state.SetAttribute(ctx, paths[key], v); diags.HasError() {
			t.Fatalf("setting %s: %v", paths[key], diags)
		}
	}
	return state.Raw
}

// TestMacAppResource_ModifyPlanUnknownBlocks pins that a wholly unknown block,
// such as vpp or scope set from another resource's not-yet-known attribute, never
// fails the plan, and that the directory-service group preflight still runs over
// a known scope when another block is unknown (issue #609 follow-up).
func TestMacAppResource_ModifyPlanUnknownBlocks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := macAppSchema(t)
	vpp := path.Root("vpp")
	scopeRoot := path.Root("scope")
	limitationGroups := scopeRoot.AtName("limitations").AtName("directory_service_user_group_names")
	exclusionGroups := scopeRoot.AtName("exclusions").AtName("directory_service_user_group_names")
	paths := map[string]path.Path{
		"vpp":               vpp,
		"scope":             scopeRoot,
		"limitations":       scopeRoot.AtName("limitations"),
		"limitation_groups": limitationGroups,
		"exclusion_groups":  exclusionGroups,
		"self_service":      path.Root("self_service"),
	}
	groups := types.SetValueMust(types.StringType, []attr.Value{types.StringValue("tf-acc-directory-group")})

	cases := []struct {
		name         string
		values       map[string]attr.Value
		wantSearches int
		wantWarnings []path.Path
	}{
		{
			name:   "unknown vpp block",
			values: map[string]attr.Value{"vpp": unknownObject(ctx, t, s, vpp)},
		},
		{
			name:   "unknown scope block",
			values: map[string]attr.Value{"scope": unknownObject(ctx, t, s, scopeRoot)},
		},
		{
			name:   "unknown scope limitations",
			values: map[string]attr.Value{"limitations": unknownObject(ctx, t, s, paths["limitations"])},
		},
		{
			name:   "unknown self_service block",
			values: map[string]attr.Value{"self_service": unknownObject(ctx, t, s, paths["self_service"])},
		},
		{
			name: "unknown vpp block beside known scope groups",
			values: map[string]attr.Value{
				"vpp":               unknownObject(ctx, t, s, vpp),
				"limitation_groups": groups,
				"exclusion_groups":  groups,
			},
			wantSearches: 2,
			wantWarnings: []path.Path{limitationGroups, exclusionGroups},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw := planRawWith(ctx, t, s, tc.values, paths)
			searcher := &countingSearcher{}
			r := &MacAppResource{ldapSearcher: searcher}
			req := resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: s, Raw: raw},
				Plan:   tfsdk.Plan{Schema: s, Raw: raw},
				State:  tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)},
			}
			resp := &resource.ModifyPlanResponse{Plan: req.Plan}
			r.ModifyPlan(ctx, req, resp)

			if resp.Diagnostics.HasError() {
				t.Fatalf("unexpected error: %v", resp.Diagnostics)
			}
			if searcher.searches != tc.wantSearches {
				t.Errorf("directory searches = %d, want %d", searcher.searches, tc.wantSearches)
			}
			warnings := resp.Diagnostics.Warnings()
			if len(warnings) != len(tc.wantWarnings) {
				t.Fatalf("warnings = %v, want one on each of %v", warnings, tc.wantWarnings)
			}
			for i, want := range tc.wantWarnings {
				withPath, ok := warnings[i].(diag.DiagnosticWithPath)
				if !ok || !withPath.Path().Equal(want) {
					t.Errorf("warning %d must be on %s, got %v", i, want, warnings[i])
				}
			}
		})
	}
}
