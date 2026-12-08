// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package user_group

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
)

// dsGroupBlob is the UI-canonical encoding of the directory group "Admins"
// (uuid E5EFCA3E-892C-4CCE-B2C1-6CA1A32E9153 on server 31).
const dsGroupBlob = "eyJ1dWlkIjoiRTVFRkNBM0UtODkyQy00Q0NFLUIyQzEtNkNBMUEzMkU5MTUzIiwic2VydmVySWQiOiIzMSJ9"

// adminsSearcher resolves every search to the one directory group "Admins".
type adminsSearcher struct{}

func (adminsSearcher) SearchLdapGroupsV1(context.Context, string) (*pro.LdapGroupSearchResults, error) {
	return &pro.LdapGroupSearchResults{
		Results:    []pro.LdapGroup{{Name: "Admins", ID: "37158", LdapServerID: 31, UUID: "E5EFCA3E-892C-4CCE-B2C1-6CA1A32E9153"}},
		TotalCount: 1,
	}, nil
}

// searchSchema is the resource's real schema.
func searchSchema(t *testing.T) schema.Schema {
	t.Helper()
	var resp resource.SchemaResponse
	NewUserGroupResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	return resp.Schema
}

// searchModel is a smart group with one directory-group criterion holding value and
// one plain criterion.
func searchModel(value string, siteName types.String, memberCount types.Int64) UserGroupResourceModel {
	criterion := func(priority int64, name, value string) UserGroupCriterionModel {
		return UserGroupCriterionModel{
			Priority:              types.Int64Value(priority),
			Name:                  types.StringValue(name),
			SearchType:            types.StringValue("is"),
			Value:                 types.StringValue(value),
			AndOr:                 types.StringValue("and"),
			HasOpeningParenthesis: types.BoolValue(false),
			HasClosingParenthesis: types.BoolValue(false),
		}
	}
	return UserGroupResourceModel{
		ID:       types.StringValue("12"),
		Name:     types.StringValue("known values"),
		SiteID:   types.StringValue("-1"),
		SiteName: siteName,
		Criteria: []UserGroupCriterionModel{
			criterion(0, "Username directory service group", value),
			criterion(1, "Username", "user-01"),
		},
		GroupType:                types.StringValue("smart"),
		NotifyOnMembershipChange: types.BoolValue(false),
		Members:                  types.SetNull(types.StringType),
		MemberCount:              memberCount,
		Timeouts:                 helpers.NewResourceTimeoutsNullValue(userGroupTimeoutAttributeTypes),
	}
}

// searchRaw encodes a model against the schema.
func searchRaw(t *testing.T, s schema.Schema, m *UserGroupResourceModel) tftypes.Value {
	t.Helper()
	state := tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)}
	if diags := state.Set(context.Background(), m); diags.HasError() {
		t.Fatalf("encoding model: %v", diags)
	}
	return state.Raw
}

// runSearchModifyPlan runs ModifyPlan with resp.Plan pre-populated from the
// plan, the way the framework does.
func runSearchModifyPlan(s schema.Schema, stateRaw, planRaw tftypes.Value) *resource.ModifyPlanResponse {
	req := resource.ModifyPlanRequest{
		Config: tfsdk.Config{Schema: s, Raw: planRaw},
		Plan:   tfsdk.Plan{Schema: s, Raw: planRaw},
		State:  tfsdk.State{Schema: s, Raw: stateRaw},
	}
	resp := &resource.ModifyPlanResponse{Plan: req.Plan}
	(&UserGroupResource{ldap: adminsSearcher{}}).ModifyPlan(context.Background(), req, resp)
	return resp
}

// TestModifyPlanCriteriaSuppressionKnownValuesUnchanged pins the whole planned
// value on a fully known plan: a directory group named in place of its stored
// encoding plans as the stored value with site_name restored, and a genuine
// edit is left alone. It was written against the whole-model decode and passes
// unchanged on the guarded decode that replaced it.
func TestModifyPlanCriteriaSuppressionKnownValuesUnchanged(t *testing.T) {
	t.Parallel()
	s := searchSchema(t)
	stateModel := searchModel(dsGroupBlob, types.StringValue("None"), types.Int64Value(3))

	swap := searchModel("Admins", types.StringUnknown(), types.Int64Unknown())
	resp := runSearchModifyPlan(s, searchRaw(t, s, &stateModel), searchRaw(t, s, &swap))
	if len(resp.Diagnostics) > 0 {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}
	if want := searchRaw(t, s, &stateModel); !resp.Plan.Raw.Equal(want) {
		t.Fatalf("representation swap must plan the stored value:\n got: %s\nwant: %s", resp.Plan.Raw, want)
	}

	edit := searchModel(dsGroupBlob, types.StringUnknown(), types.Int64Unknown())
	edit.Criteria[1].Value = types.StringValue("user-02")
	editRaw := searchRaw(t, s, &edit)
	resp = runSearchModifyPlan(s, searchRaw(t, s, &stateModel), editRaw)
	if len(resp.Diagnostics) > 0 {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}
	if !resp.Plan.Raw.Equal(editRaw) {
		t.Fatalf("a genuine edit must be planned unchanged:\n got: %s\nwant: %s", resp.Plan.Raw, editRaw)
	}
}

// TestModifyPlanUnknownCriteria pins that a wholly unknown criteria list, such
// as one built with a for expression over a data source read during apply,
// plans without error and is left unknown.
func TestModifyPlanUnknownCriteria(t *testing.T) {
	t.Parallel()
	s := searchSchema(t)
	stateModel := searchModel(dsGroupBlob, types.StringValue("None"), types.Int64Value(3))
	planModel := searchModel("Admins", types.StringUnknown(), types.Int64Unknown())
	plan := tfsdk.State{Schema: s, Raw: searchRaw(t, s, &planModel)}
	criteriaType, diags := s.TypeAtPath(context.Background(), path.Root("criteria"))
	if diags.HasError() {
		t.Fatalf("type: %v", diags)
	}
	if diags := plan.SetAttribute(context.Background(), path.Root("criteria"), types.ListUnknown(criteriaType.(types.ListType).ElemType)); diags.HasError() {
		t.Fatalf("setting criteria unknown: %v", diags)
	}

	resp := runSearchModifyPlan(s, searchRaw(t, s, &stateModel), plan.Raw)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected error: %v", resp.Diagnostics)
	}
	if !resp.Plan.Raw.Equal(plan.Raw) {
		t.Fatalf("an unknown criteria list must be planned unchanged:\n got: %s\nwant: %s", resp.Plan.Raw, plan.Raw)
	}
}
