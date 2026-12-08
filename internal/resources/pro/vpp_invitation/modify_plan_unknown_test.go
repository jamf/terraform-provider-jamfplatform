// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package vpp_invitation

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

// preflightSearcher is an ldapgroups.Searcher that finds no directory group and
// counts the searches made, so a test can tell the preflight ran.
type preflightSearcher struct {
	searches int
}

func (s *preflightSearcher) SearchLdapGroupsV1(context.Context, string) (*pro.LdapGroupSearchResults, error) {
	s.searches++
	return &pro.LdapGroupSearchResults{}, nil
}

// preflightRaw is an object of the resource's schema whose attributes are all
// null except values.
func preflightRaw(t *testing.T, s schema.Schema, values map[string]attr.Value, paths map[string]path.Path) tftypes.Value {
	t.Helper()
	ctx := context.Background()
	objectType := s.Type().TerraformType(ctx).(tftypes.Object)
	nulls := make(map[string]tftypes.Value, len(objectType.AttributeTypes))
	for name, typ := range objectType.AttributeTypes {
		nulls[name] = tftypes.NewValue(typ, nil)
	}
	state := tfsdk.State{Schema: s, Raw: tftypes.NewValue(objectType, nulls)}
	for key, v := range values {
		if diags := state.SetAttribute(ctx, paths[key], v); diags.HasError() {
			t.Fatalf("setting %s: %v", paths[key], diags)
		}
	}
	return state.Raw
}

// preflightUnknown is a wholly unknown value for the attribute at p.
func preflightUnknown(t *testing.T, s schema.Schema, p path.Path) attr.Value {
	t.Helper()
	ctx := context.Background()
	typ, diags := s.TypeAtPath(ctx, p)
	if diags.HasError() {
		t.Fatalf("type at %s: %v", p, diags)
	}
	v, err := typ.ValueFromTerraform(ctx, tftypes.NewValue(typ.TerraformType(ctx), tftypes.UnknownValue))
	if err != nil {
		t.Fatalf("unknown at %s: %v", p, err)
	}
	return v
}

// TestModifyPlanUnknownBlocks pins that a wholly unknown block never fails the
// plan, on a create or an update. The directory-service group preflight
// defers when `scope` or the block holding a group set is unknown, and still
// searches, and warns on, both known group sets when another block is unknown.
// The known-values case pins the diagnostics the preflight gave before it read
// the sets one at a time.
func TestModifyPlanUnknownBlocks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var schemaResp resource.SchemaResponse
	NewVPPInvitationResource().Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", schemaResp.Diagnostics)
	}
	s := schemaResp.Schema
	scopeRoot := path.Root("scope")
	limitationGroups := scopeRoot.AtName("limitations").AtName("directory_service_user_group_names")
	exclusionGroups := scopeRoot.AtName("exclusions").AtName("directory_service_user_group_names")
	paths := map[string]path.Path{
		"scope":             scopeRoot,
		"limitations":       scopeRoot.AtName("limitations"),
		"limitation_groups": limitationGroups,
		"exclusion_groups":  exclusionGroups,
		"other":             scopeRoot.AtName("targets"),
	}
	groups := types.SetValueMust(types.StringType, []attr.Value{types.StringValue("tf-acc-directory-group")})

	cases := []struct {
		name         string
		values       map[string]attr.Value
		wantSearches int
		wantWarnings []path.Path
	}{
		{
			name: "known groups",
			values: map[string]attr.Value{
				"limitation_groups": groups,
				"exclusion_groups":  groups,
			},
			wantSearches: 2,
			wantWarnings: []path.Path{limitationGroups, exclusionGroups},
		},
		{
			name:   "unknown scope",
			values: map[string]attr.Value{"scope": preflightUnknown(t, s, scopeRoot)},
		},
		{
			name:   "unknown scope limitations",
			values: map[string]attr.Value{"limitations": preflightUnknown(t, s, paths["limitations"])},
		},
		{
			name: "unknown scope.targets beside known groups",
			values: map[string]attr.Value{
				"other":             preflightUnknown(t, s, paths["other"]),
				"limitation_groups": groups,
				"exclusion_groups":  groups,
			},
			wantSearches: 2,
			wantWarnings: []path.Path{limitationGroups, exclusionGroups},
		},
	}

	for _, tc := range cases {
		for _, update := range []bool{false, true} {
			name := tc.name + " on create"
			if update {
				name = tc.name + " on update"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				raw := preflightRaw(t, s, tc.values, paths)
				stateRaw := tftypes.NewValue(s.Type().TerraformType(ctx), nil)
				if update {
					stateRaw = preflightRaw(t, s, nil, paths)
				}
				searcher := &preflightSearcher{}
				r := &VPPInvitationResource{ldapSearcher: searcher}
				req := resource.ModifyPlanRequest{
					Config: tfsdk.Config{Schema: s, Raw: raw},
					Plan:   tfsdk.Plan{Schema: s, Raw: raw},
					State:  tfsdk.State{Schema: s, Raw: stateRaw},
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
					if !ok || !withPath.Path().Equal(want) || warnings[i].Summary() != "Directory-service group not found yet" {
						t.Errorf("warning %d must be the not-found warning on %s, got %v", i, want, warnings[i])
					}
				}
			})
		}
	}
}
