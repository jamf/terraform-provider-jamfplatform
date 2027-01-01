// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package device_group

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
)

// dsGroupBlob is the UI-canonical encoding of the directory group "Admins"
// (uuid E5EFCA3E-892C-4CCE-B2C1-6CA1A32E9153 on server 31).
const dsGroupBlob = "eyJ1dWlkIjoiRTVFRkNBM0UtODkyQy00Q0NFLUIyQzEtNkNBMUEzMkU5MTUzIiwic2VydmVySWQiOiIzMSJ9"

// adminsProClient is a Jamf Pro client whose directory search finds the one
// group "Admins".
func adminsProClient(t *testing.T) *pro.Client {
	t.Helper()
	return pro.New(newProIDMockClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(pro.LdapGroupSearchResults{
			Results:    []pro.LdapGroup{{Name: "Admins", ID: "37158", LdapServerID: 31, UUID: "E5EFCA3E-892C-4CCE-B2C1-6CA1A32E9153"}},
			TotalCount: 1,
		})
	})))
}

// deviceGroupSchema is the resource's real schema.
func deviceGroupSchema(t *testing.T) schema.Schema {
	t.Helper()
	var resp resource.SchemaResponse
	NewDeviceGroupResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	return resp.Schema
}

// smartGroupModel is a smart computer group with one directory-group criterion
// holding value and one plain criterion.
func criterionObject(t *testing.T, m DeviceGroupCriteriaModel) attr.Value {
	t.Helper()
	obj, diags := types.ObjectValueFrom(context.Background(), deviceGroupCriterionObjectType.AttrTypes, m)
	if diags.HasError() {
		t.Fatalf("criterion object: %v", diags)
	}
	return obj
}

func smartGroupModel(t *testing.T, value string, memberCount types.Int64) DeviceGroupResourceModel {
	criterion := func(order int64, name, value string) DeviceGroupCriteriaModel {
		return DeviceGroupCriteriaModel{
			Order:                 types.Int64Value(order),
			AttributeName:         types.StringValue(name),
			Operator:              types.StringValue("is"),
			AttributeValue:        types.StringValue(value),
			JoinType:              types.StringValue("and"),
			HasOpeningParenthesis: types.BoolValue(false),
			HasClosingParenthesis: types.BoolValue(false),
		}
	}
	return DeviceGroupResourceModel{
		ID:          types.StringValue("2c1b"),
		JamfProID:   types.StringValue("12"),
		Name:        types.StringValue("known values"),
		Description: types.StringNull(),
		DeviceType:  types.StringValue(deviceTypeComputer),
		GroupType:   types.StringValue(groupTypeSmart),
		Criteria: types.ListValueMust(deviceGroupCriterionObjectType, []attr.Value{
			criterionObject(t, criterion(0, "Username directory service group", value)),
			criterionObject(t, criterion(1, "Computer Name", "mac-01")),
		}),
		Members:     types.SetNull(types.StringType),
		MemberCount: memberCount,
		Timeouts:    helpers.NewResourceTimeoutsNullValue(deviceGroupTimeoutAttributeTypes),
	}
}

// deviceGroupRaw encodes a model against the schema.
func deviceGroupRaw(t *testing.T, s schema.Schema, m *DeviceGroupResourceModel) tftypes.Value {
	t.Helper()
	state := tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)}
	if diags := state.Set(context.Background(), m); diags.HasError() {
		t.Fatalf("encoding model: %v", diags)
	}
	return state.Raw
}

// runDeviceGroupModifyPlan runs ModifyPlan with resp.Plan pre-populated from the
// plan, the way the framework does.
func runDeviceGroupModifyPlan(t *testing.T, s schema.Schema, stateRaw, planRaw tftypes.Value) *resource.ModifyPlanResponse {
	t.Helper()
	req := resource.ModifyPlanRequest{
		Config: tfsdk.Config{Schema: s, Raw: planRaw},
		Plan:   tfsdk.Plan{Schema: s, Raw: planRaw},
		State:  tfsdk.State{Schema: s, Raw: stateRaw},
	}
	resp := &resource.ModifyPlanResponse{Plan: req.Plan}
	(&DeviceGroupResource{proClient: adminsProClient(t)}).ModifyPlan(context.Background(), req, resp)
	return resp
}

// TestModifyPlanCriteriaSuppressionKnownValuesUnchanged pins the whole planned
// value on a fully known plan: a directory group named in place of its stored
// encoding plans as the stored value with member_count restored, and a genuine
// edit is left alone. It was written against the whole-model decode and passes
// unchanged on the guarded decode that replaced it.
func TestModifyPlanCriteriaSuppressionKnownValuesUnchanged(t *testing.T) {
	t.Parallel()
	s := deviceGroupSchema(t)
	stateModel := smartGroupModel(t, dsGroupBlob, types.Int64Value(3))

	swap := smartGroupModel(t, "Admins", types.Int64Unknown())
	resp := runDeviceGroupModifyPlan(t, s, deviceGroupRaw(t, s, &stateModel), deviceGroupRaw(t, s, &swap))
	if len(resp.Diagnostics) > 0 {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}
	if want := deviceGroupRaw(t, s, &stateModel); !resp.Plan.Raw.Equal(want) {
		t.Fatalf("representation swap must plan the stored value:\n got: %s\nwant: %s", resp.Plan.Raw, want)
	}

	edit := smartGroupModel(t, dsGroupBlob, types.Int64Unknown())
	editModels, diags := deviceGroupCriteriaModels(context.Background(), edit.Criteria)
	if diags.HasError() {
		t.Fatalf("criteria: %v", diags)
	}
	editModels[1].AttributeValue = types.StringValue("mac-02")
	edit.Criteria, diags = deviceGroupCriteriaListValue(context.Background(), editModels, edit.Criteria)
	if diags.HasError() {
		t.Fatalf("criteria: %v", diags)
	}
	editRaw := deviceGroupRaw(t, s, &edit)
	resp = runDeviceGroupModifyPlan(t, s, deviceGroupRaw(t, s, &stateModel), editRaw)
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
	s := deviceGroupSchema(t)
	stateModel := smartGroupModel(t, dsGroupBlob, types.Int64Value(3))
	planModel := smartGroupModel(t, "Admins", types.Int64Unknown())
	plan := tfsdk.State{Schema: s, Raw: deviceGroupRaw(t, s, &planModel)}
	criteriaType, diags := s.TypeAtPath(context.Background(), path.Root("criteria"))
	if diags.HasError() {
		t.Fatalf("type: %v", diags)
	}
	if diags := plan.SetAttribute(context.Background(), path.Root("criteria"), types.ListUnknown(criteriaType.(types.ListType).ElemType)); diags.HasError() {
		t.Fatalf("setting criteria unknown: %v", diags)
	}

	resp := runDeviceGroupModifyPlan(t, s, deviceGroupRaw(t, s, &stateModel), plan.Raw)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected error: %v", resp.Diagnostics)
	}
	if !resp.Plan.Raw.Equal(plan.Raw) {
		t.Fatalf("an unknown criteria list must be planned unchanged:\n got: %s\nwant: %s", resp.Plan.Raw, plan.Raw)
	}
}

// planParenthesis runs the parenthesis flag's plan modifier from the resource's
// real schema at criteria[idx].<attr>, with the flag omitted from configuration
// so the framework hands it over Unknown.
func planParenthesis(t *testing.T, s schema.Schema, stateRaw, planRaw tftypes.Value, idx int, attrName string) types.Bool {
	t.Helper()
	ctx := context.Background()
	criteriaAttr, ok := s.Attributes["criteria"].(schema.ListNestedAttribute)
	if !ok {
		t.Fatal("criteria is not a list-nested attribute")
	}
	flag, ok := criteriaAttr.NestedObject.Attributes[attrName].(schema.BoolAttribute)
	if !ok || len(flag.PlanModifiers) != 1 {
		t.Fatalf("%s: want one bool plan modifier", attrName)
	}
	p := path.Root("criteria").AtListIndex(idx).AtName(attrName)
	st := tfsdk.State{Schema: s, Raw: stateRaw}
	stateValue := types.BoolNull()
	_ = st.GetAttribute(ctx, p, &stateValue)

	resp := &planmodifier.BoolResponse{PlanValue: types.BoolUnknown()}
	flag.PlanModifiers[0].PlanModifyBool(ctx, planmodifier.BoolRequest{
		Path: p, Plan: tfsdk.Plan{Schema: s, Raw: planRaw}, State: st,
		PlanValue: types.BoolUnknown(), ConfigValue: types.BoolNull(), StateValue: stateValue,
	}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("diagnostics: %v", resp.Diagnostics)
	}
	return resp.PlanValue
}

func withCriteria(t *testing.T, m DeviceGroupResourceModel, crits ...DeviceGroupCriteriaModel) DeviceGroupResourceModel {
	t.Helper()
	elems := make([]attr.Value, len(crits))
	for i, c := range crits {
		elems[i] = criterionObject(t, c)
	}
	m.Criteria = types.ListValueMust(deviceGroupCriterionObjectType, elems)
	return m
}

func serialCriterion(value string, opening, closing types.Bool) DeviceGroupCriteriaModel {
	return DeviceGroupCriteriaModel{
		Order:                 types.Int64Null(),
		AttributeName:         types.StringValue("Serial Number"),
		Operator:              types.StringValue("is"),
		AttributeValue:        types.StringValue(value),
		JoinType:              types.StringValue("and"),
		HasOpeningParenthesis: opening,
		HasClosingParenthesis: closing,
	}
}

// TestParenthesisFlagsDoNotFollowAnIndex is the plan-level case for a
// criterion prepended to a group: criteria is positional, so the criteria
// that omit the flags must not inherit the flags of whichever criterion used
// to sit at their index. Before the flags matched on the criterion, the shifted
// criterion planned `true` and the update sent a parenthesis nobody configured.
func TestParenthesisFlagsDoNotFollowAnIndex(t *testing.T) {
	t.Parallel()
	s := deviceGroupSchema(t)
	f, tr, unk := types.BoolValue(false), types.BoolValue(true), types.BoolUnknown()
	base := smartGroupModel(t, "x", types.Int64Value(1))

	state := withCriteria(t, base, serialCriterion("A", f, f), serialCriterion("B", tr, f))
	stateRaw := deviceGroupRaw(t, s, &state)

	prepended := withCriteria(t, base, serialCriterion("N", unk, unk), serialCriterion("A", unk, unk), serialCriterion("B", tr, unk))
	prependedRaw := deviceGroupRaw(t, s, &prepended)
	for _, tc := range []struct {
		idx  int
		attr string
	}{
		{0, "has_opening_parenthesis"}, {0, "has_closing_parenthesis"},
		{1, "has_opening_parenthesis"}, {1, "has_closing_parenthesis"},
		{2, "has_closing_parenthesis"},
	} {
		if got := planParenthesis(t, s, stateRaw, prependedRaw, tc.idx, tc.attr); !got.IsUnknown() {
			t.Errorf("prepend: criteria.%d.%s planned %v, want Unknown for the server to answer", tc.idx, tc.attr, got)
		}
	}

	// The same criteria in the same place keep their stored flags, so a plan
	// that changes something else does not show the flags as known after apply.
	unchanged := withCriteria(t, base, serialCriterion("A", unk, unk), serialCriterion("B", unk, unk))
	unchangedRaw := deviceGroupRaw(t, s, &unchanged)
	if got := planParenthesis(t, s, stateRaw, unchangedRaw, 1, "has_opening_parenthesis"); !got.Equal(tr) {
		t.Errorf("unchanged criterion: planned %v, want the stored true", got)
	}
	if got := planParenthesis(t, s, stateRaw, unchangedRaw, 0, "has_opening_parenthesis"); !got.Equal(f) {
		t.Errorf("unchanged criterion: planned %v, want the stored false", got)
	}
}

// TestModifyPlanSuppressionCarriesParentheses pins that a directory group
// named in place of its stored encoding still plans as a no-op when the
// parenthesis flags are omitted. The flags' plan modifier saw two different
// values and left them Unknown; once the suppression restores the stored
// value, the flags must be carried too or the plan never equals state.
func TestModifyPlanSuppressionCarriesParentheses(t *testing.T) {
	t.Parallel()
	s := deviceGroupSchema(t)
	stateModel := smartGroupModel(t, dsGroupBlob, types.Int64Value(3))

	swap := smartGroupModel(t, "Admins", types.Int64Unknown())
	models, diags := deviceGroupCriteriaModels(context.Background(), swap.Criteria)
	if diags.HasError() {
		t.Fatalf("criteria: %v", diags)
	}
	models[0].HasOpeningParenthesis = types.BoolUnknown()
	models[0].HasClosingParenthesis = types.BoolUnknown()
	swap.Criteria, diags = deviceGroupCriteriaListValue(context.Background(), models, swap.Criteria)
	if diags.HasError() {
		t.Fatalf("criteria: %v", diags)
	}

	resp := runDeviceGroupModifyPlan(t, s, deviceGroupRaw(t, s, &stateModel), deviceGroupRaw(t, s, &swap))
	if len(resp.Diagnostics) > 0 {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}
	if want := deviceGroupRaw(t, s, &stateModel); !resp.Plan.Raw.Equal(want) {
		t.Fatalf("representation swap with omitted flags must plan the stored criteria:\n got: %s\nwant: %s", resp.Plan.Raw, want)
	}
}
