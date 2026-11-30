// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package macos_configuration_profile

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

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/scope"
)

// profileSchema is the resource's real schema.
func profileSchema(t *testing.T) schema.Schema {
	t.Helper()
	var resp resource.SchemaResponse
	NewResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	return resp.Schema
}

// fullProfileModel is a profile with every block populated, so a test can tell
// whether a step that rewrites one block leaves the others exactly as they
// were.
func fullProfileModel(payload string) ResourceModel {
	m := impactTestModel(payload)
	m.General.Description = types.StringValue("known values")
	m.General.Level = types.StringValue("Computer Level")
	m.General.DistributionMethod = types.StringValue("Install Automatically")
	m.General.UserRemovable = types.BoolValue(false)
	m.General.RedeployOnUpdate = types.StringValue("Newly Assigned")
	m.General.UUID = types.StringValue("AAAABBBB-1111-2222-3333-444455556666")
	m.General.CategoryID = types.StringValue("4")
	m.General.CategoryName = types.StringValue("Security")
	m.General.SiteID = types.StringValue("-1")
	m.General.SiteName = types.StringValue("None")
	ids := types.SetValueMust(types.StringType, []attr.Value{types.StringValue("7")})
	m.Scope.Limitations = &scope.ComputerScopeLimitationsModel{
		NetworkSegmentIDs:                ids,
		IbeaconIDs:                       types.SetNull(types.StringType),
		DirectoryServiceOrLocalUserNames: types.SetNull(types.StringType),
		DirectoryServiceUserGroupNames:   types.SetValueMust(types.StringType, []attr.Value{types.StringValue("tf-acc-directory-group")}),
	}
	m.SelfService = &SelfServiceModel{
		SelfServiceDisplayName:     types.StringValue("Known Values"),
		InstallButtonText:          types.StringValue("Install"),
		SelfServiceDescription:     types.StringValue("description"),
		EnsureUsersViewDescription: types.BoolValue(true),
		FeatureOnMainPage:          types.BoolValue(false),
		DisplayNotifications:       types.BoolValue(false),
		NotificationLocation:       types.StringValue("Self Service"),
		NotificationSubject:        types.StringNull(),
		NotificationMessage:        types.StringNull(),
		RemovalDisallowed:          types.StringValue("Never"),
		Categories: []SelfServiceCategoryItem{{
			ID:        types.StringValue("4"),
			Name:      types.StringValue("Security"),
			DisplayIn: types.BoolValue(true),
			FeatureIn: types.BoolValue(false),
		}},
	}
	return m
}

// profileRaw encodes a model against the schema.
func profileRaw(t *testing.T, s schema.Schema, m *ResourceModel) tftypes.Value {
	t.Helper()
	state := tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)}
	if diags := state.Set(context.Background(), m); diags.HasError() {
		t.Fatalf("encoding model: %v", diags)
	}
	return state.Raw
}

// runProfileModifyPlan runs ModifyPlan the way the framework does for an update,
// with configuration equal to the plan and resp.Plan pre-populated from it.
func runProfileModifyPlan(t *testing.T, r *Resource, s schema.Schema, stateRaw, planRaw tftypes.Value) *resource.ModifyPlanResponse {
	t.Helper()
	req := resource.ModifyPlanRequest{
		Config: tfsdk.Config{Schema: s, Raw: planRaw},
		Plan:   tfsdk.Plan{Schema: s, Raw: planRaw},
		State:  tfsdk.State{Schema: s, Raw: stateRaw},
	}
	resp := &resource.ModifyPlanResponse{Plan: req.Plan}
	r.ModifyPlan(context.Background(), req, resp)
	return resp
}

// TestHealPayloadPlanKnownValuesUnchanged pins healPayloadPlan's result on a
// fully known plan: the planned payload, category_name and site_name are
// rewritten exactly as before, and nothing outside `general` moves. It was
// written against the whole-model decode and passes unchanged on the targeted
// read that replaced it.
func TestHealPayloadPlanKnownValuesUnchanged(t *testing.T) {
	t.Parallel()
	s := profileSchema(t)

	cases := []struct {
		name         string
		plan         func() ResourceModel
		wantCategory types.String
		wantSite     types.String
		healed       bool
	}{
		{
			name: "equal payload restores both derived names",
			plan: func() ResourceModel {
				m := fullProfileModel(impactPayloadB)
				m.General.CategoryName = types.StringUnknown()
				m.General.SiteName = types.StringUnknown()
				return m
			},
			wantCategory: types.StringValue("Security"),
			wantSite:     types.StringValue("None"),
			healed:       true,
		},
		{
			name: "equal payload with a category change leaves its name unknown",
			plan: func() ResourceModel {
				m := fullProfileModel(impactPayloadB)
				m.General.CategoryID = types.StringValue("5")
				m.General.CategoryName = types.StringUnknown()
				m.General.SiteName = types.StringUnknown()
				return m
			},
			wantCategory: types.StringUnknown(),
			wantSite:     types.StringValue("None"),
			healed:       true,
		},
		{
			name: "changed payload is left alone",
			plan: func() ResourceModel {
				m := fullProfileModel(impactPayloadChanged)
				m.General.CategoryName = types.StringUnknown()
				m.General.SiteName = types.StringUnknown()
				return m
			},
			wantCategory: types.StringUnknown(),
			wantSite:     types.StringUnknown(),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stateModel := fullProfileModel(impactPayloadA)
			planModel := tc.plan()
			want := tc.plan()
			if tc.healed {
				want.General.Payloads = stateModel.General.Payloads
			}
			want.General.CategoryName = tc.wantCategory
			want.General.SiteName = tc.wantSite

			resp := runProfileModifyPlan(t, &Resource{}, s, profileRaw(t, s, &stateModel), profileRaw(t, s, &planModel))
			if len(resp.Diagnostics) > 0 {
				t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
			}
			if wantRaw := profileRaw(t, s, &want); !resp.Plan.Raw.Equal(wantRaw) {
				t.Fatalf("planned value changed:\n got: %s\nwant: %s", resp.Plan.Raw, wantRaw)
			}
		})
	}
}

// profileSearcher is an ldapgroups.Searcher that finds no directory group and
// counts the searches made.
type profileSearcher struct {
	searches int
}

func (s *profileSearcher) SearchLdapGroupsV1(context.Context, string) (*pro.LdapGroupSearchResults, error) {
	s.searches++
	return &pro.LdapGroupSearchResults{}, nil
}

// withUnknown returns raw with the attribute at p replaced by an unknown value.
func withUnknown(t *testing.T, s schema.Schema, raw tftypes.Value, p path.Path) tftypes.Value {
	t.Helper()
	ctx := context.Background()
	typ, diags := s.TypeAtPath(ctx, p)
	if diags.HasError() {
		t.Fatalf("type at %s: %v", p, diags)
	}
	unknown, err := typ.ValueFromTerraform(ctx, tftypes.NewValue(typ.TerraformType(ctx), tftypes.UnknownValue))
	if err != nil {
		t.Fatalf("unknown at %s: %v", p, err)
	}
	state := tfsdk.State{Schema: s, Raw: raw.Copy()}
	if diags := state.SetAttribute(ctx, p, unknown); diags.HasError() {
		t.Fatalf("setting %s unknown: %v", p, diags)
	}
	return state.Raw
}

// TestModifyPlanUnknownBlocks pins that a wholly unknown block never fails the
// plan, on a create and on an update. With `scope` or one of its blocks
// unknown the group preflight defers; with another block unknown it still
// searches the known scope's groups, and the payload self-heal still runs on a
// known `general`.
func TestModifyPlanUnknownBlocks(t *testing.T) {
	t.Parallel()
	s := profileSchema(t)
	limitationGroups := path.Root("scope").AtName("limitations").AtName("directory_service_user_group_names")

	cases := []struct {
		name         string
		unknown      path.Path
		wantSearches int
	}{
		{"general", path.Root("general"), 1},
		{"scope", path.Root("scope"), 0},
		{"scope.limitations", path.Root("scope").AtName("limitations"), 0},
		{"scope.targets", path.Root("scope").AtName("targets"), 1},
		{"self_service", path.Root("self_service"), 1},
		{"self_service.categories", path.Root("self_service").AtName("categories"), 1},
	}

	for _, tc := range cases {
		for _, update := range []bool{false, true} {
			name := tc.name + " on create"
			if update {
				name = tc.name + " on update"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				stateModel := fullProfileModel(impactPayloadA)
				planModel := fullProfileModel(impactPayloadB)
				planRaw := withUnknown(t, s, profileRaw(t, s, &planModel), tc.unknown)
				stateRaw := tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)
				if update {
					stateRaw = profileRaw(t, s, &stateModel)
				}
				searcher := &profileSearcher{}
				resp := runProfileModifyPlan(t, &Resource{ldapSearcher: searcher}, s, stateRaw, planRaw)
				if resp.Diagnostics.HasError() {
					t.Fatalf("unexpected error: %v", resp.Diagnostics)
				}
				if searcher.searches != tc.wantSearches {
					t.Errorf("directory searches = %d, want %d", searcher.searches, tc.wantSearches)
				}
				for _, d := range resp.Diagnostics.Warnings() {
					withPath, ok := d.(diag.DiagnosticWithPath)
					if !ok || !withPath.Path().Equal(limitationGroups) {
						t.Errorf("unexpected warning %v", d)
					}
				}
				if !update || tc.name == "general" {
					return
				}
				var payload types.String
				if diags := resp.Plan.GetAttribute(context.Background(), path.Root("general").AtName("payloads"), &payload); diags.HasError() {
					t.Fatalf("reading planned payload: %v", diags)
				}
				if payload.ValueString() != impactPayloadA {
					t.Errorf("a known general beside an unknown %s must still self-heal the payload", tc.name)
				}
			})
		}
	}
}
