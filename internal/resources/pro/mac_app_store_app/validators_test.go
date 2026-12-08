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

var (
	vppAssignPath = path.Root("vpp").AtName("assign_vpp_device_based_licenses")
	vppIDPath     = path.Root("vpp").AtName("vpp_admin_account_id")
)

// vppSide describes one of config, plan or state for the VPP check. A nil side
// is a null object (no prior state, or a destroy plan). block, when set, replaces
// the whole vpp block, so a wholly unknown block can be expressed.
type vppSide struct {
	assign types.Bool
	id     types.String
	block  attr.Value
}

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

// vppRaw builds the raw object for one side: everything null except the vpp
// block, which is built from side.
func vppRaw(ctx context.Context, t *testing.T, s schema.Schema, side *vppSide) tftypes.Value {
	t.Helper()
	if side == nil {
		return tftypes.NewValue(s.Type().TerraformType(ctx), nil)
	}
	state := tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}
	var diags diag.Diagnostics
	if side.block != nil {
		diags = state.SetAttribute(ctx, path.Root("vpp"), side.block)
	} else {
		diags.Append(state.SetAttribute(ctx, vppAssignPath, side.assign)...)
		diags.Append(state.SetAttribute(ctx, vppIDPath, side.id)...)
	}
	if diags.HasError() {
		t.Fatalf("building the vpp block: %v", diags)
	}
	return state.Raw
}

// runVppCheck runs validateVppDeviceLicenseLocation over the three sides.
func runVppCheck(t *testing.T, config, plan, state *vppSide) diag.Diagnostics {
	t.Helper()
	ctx := context.Background()
	s := macAppSchema(t)
	req := resource.ModifyPlanRequest{
		Config: tfsdk.Config{Schema: s, Raw: vppRaw(ctx, t, s, config)},
		Plan:   tfsdk.Plan{Schema: s, Raw: vppRaw(ctx, t, s, plan)},
		State:  tfsdk.State{Schema: s, Raw: vppRaw(ctx, t, s, state)},
	}
	resp := &resource.ModifyPlanResponse{Plan: req.Plan}
	validateVppDeviceLicenseLocation(ctx, req, resp)
	return resp.Diagnostics
}

// TestValidateVppDeviceLicenseLocation pins issue #609: device-based licensing
// with no volume purchasing location is refused at plan time on a create, and on
// an update only when the planned id is the -1 sentinel the plan introduces. An
// id the plan carries from state, or one that is unknown because it references
// another object, is never refused.
func TestValidateVppDeviceLicenseLocation(t *testing.T) {
	t.Parallel()
	on := types.BoolValue(true)
	off := types.BoolValue(false)
	location := types.StringValue("199")
	none := types.StringValue("-1")
	vppType := map[string]attr.Type{}
	for name, a := range macAppSchema(t).Attributes["vpp"].(schema.SingleNestedAttribute).Attributes {
		vppType[name] = a.GetType()
	}
	unknownBlock := types.ObjectUnknown(vppType)

	cases := []struct {
		name                string
		config, plan, state *vppSide
		wantError           bool
	}{
		{
			name:      "create with the flag and no id is refused",
			config:    &vppSide{assign: on, id: types.StringNull()},
			plan:      &vppSide{assign: on, id: types.StringUnknown()},
			wantError: true,
		},
		{
			name:      "create with the flag and -1 is refused",
			config:    &vppSide{assign: on, id: none},
			plan:      &vppSide{assign: on, id: none},
			wantError: true,
		},
		{
			name:   "create with the flag and a location passes",
			config: &vppSide{assign: on, id: location},
			plan:   &vppSide{assign: on, id: location},
		},
		{
			name:   "create with an id that references another object defers",
			config: &vppSide{assign: on, id: types.StringUnknown()},
			plan:   &vppSide{assign: on, id: types.StringUnknown()},
		},
		{
			name:   "create with the flag off needs no id",
			config: &vppSide{assign: off, id: types.StringNull()},
			plan:   &vppSide{assign: off, id: types.StringUnknown()},
		},
		{
			name:   "create with an unknown flag defers",
			config: &vppSide{assign: types.BoolUnknown(), id: types.StringNull()},
			plan:   &vppSide{assign: types.BoolUnknown(), id: types.StringUnknown()},
		},
		{
			name:   "create with no vpp block passes",
			config: &vppSide{block: types.ObjectNull(vppType)},
			plan:   &vppSide{block: types.ObjectNull(vppType)},
		},
		{
			name:   "create with a wholly unknown vpp block defers",
			config: &vppSide{block: unknownBlock},
			plan:   &vppSide{block: unknownBlock},
		},
		{
			name:   "update carrying the stored location passes",
			config: &vppSide{assign: on, id: types.StringNull()},
			plan:   &vppSide{assign: on, id: location},
			state:  &vppSide{assign: off, id: location},
		},
		{
			name:   "update with no stored vpp block leaves the id to Jamf Pro",
			config: &vppSide{assign: on, id: types.StringNull()},
			plan:   &vppSide{assign: on, id: types.StringUnknown()},
			state:  &vppSide{block: types.ObjectNull(vppType)},
		},
		{
			name:      "update turning the flag on over a stored -1 is refused",
			config:    &vppSide{assign: on, id: types.StringNull()},
			plan:      &vppSide{assign: on, id: none},
			state:     &vppSide{assign: off, id: none},
			wantError: true,
		},
		{
			name:      "update setting -1 under the flag is refused",
			config:    &vppSide{assign: types.BoolNull(), id: none},
			plan:      &vppSide{assign: on, id: none},
			state:     &vppSide{assign: on, id: location},
			wantError: true,
		},
		{
			name:   "update over a state that already holds the flag with -1 passes",
			config: &vppSide{assign: on, id: types.StringNull()},
			plan:   &vppSide{assign: on, id: none},
			state:  &vppSide{assign: on, id: none},
		},
		{
			name:  "destroy passes",
			state: &vppSide{assign: on, id: none},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			diags := runVppCheck(t, tc.config, tc.plan, tc.state)
			if got := diags.HasError(); got != tc.wantError {
				t.Fatalf("HasError() = %v, want %v (diags: %v)", got, tc.wantError, diags)
			}
			if !tc.wantError {
				return
			}
			d := diags.Errors()[0]
			if got := d.Summary(); got != "Volume purchasing location required" {
				t.Errorf("summary = %q", got)
			}
			withPath, ok := d.(diag.DiagnosticWithPath)
			if !ok || !withPath.Path().Equal(vppIDPath) {
				t.Errorf("diagnostic must be on %s, got %v", vppIDPath, d)
			}
		})
	}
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
