// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package advanced_mobile_device_search

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/criteria"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
)

// searchSchema is the resource's real schema.
func searchSchema(t *testing.T) schema.Schema {
	t.Helper()
	var resp resource.SchemaResponse
	NewAdvancedMobileDeviceSearchResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	return resp.Schema
}

// criterionObject is one known, non-directory criterion.
func criterionObject(t *testing.T, priority int64, value string) attr.Value {
	t.Helper()
	obj, diags := types.ObjectValue(criteria.CriterionAttrTypes(), map[string]attr.Value{
		"priority":                types.Int64Value(priority),
		"name":                    types.StringValue("Display Name"),
		"search_type":             types.StringValue("is"),
		"value":                   types.StringValue(value),
		"and_or":                  types.StringValue("and"),
		"has_opening_parenthesis": types.BoolValue(false),
		"has_closing_parenthesis": types.BoolValue(false),
	})
	if diags.HasError() {
		t.Fatalf("criterion object: %v", diags)
	}
	return obj
}

// searchRaw encodes a search holding the given criteria elements.
func searchRaw(t *testing.T, s schema.Schema, elements ...attr.Value) tftypes.Value {
	t.Helper()
	list, diags := types.ListValue(criteria.CriterionObjectType(), elements)
	if diags.HasError() {
		t.Fatalf("criteria list: %v", diags)
	}
	m := AdvancedMobileDeviceSearchResourceModel{
		ID:            types.StringValue("12"),
		Name:          types.StringValue("unknown element"),
		SiteID:        types.StringValue("-1"),
		Criteria:      list,
		DisplayFields: types.SetNull(types.StringType),
		Timeouts:      helpers.NewResourceTimeoutsNullValue(advancedMobileDeviceSearchTimeoutAttributeTypes),
	}
	plan := tfsdk.Plan{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)}
	if diags := plan.Set(context.Background(), &m); diags.HasError() {
		t.Fatalf("encoding model: %v", diags)
	}
	return plan.Raw
}

// runModifyPlan runs ModifyPlan with resp.Plan pre-populated from the plan, the
// way the framework does, on a resource with a client that is never called.
func runModifyPlan(s schema.Schema, stateRaw, planRaw tftypes.Value) *resource.ModifyPlanResponse {
	req := resource.ModifyPlanRequest{
		Config: tfsdk.Config{Schema: s, Raw: planRaw},
		Plan:   tfsdk.Plan{Schema: s, Raw: planRaw},
		State:  tfsdk.State{Schema: s, Raw: stateRaw},
	}
	resp := &resource.ModifyPlanResponse{Plan: req.Plan}
	r := &AdvancedMobileDeviceSearchResource{client: pro.New(jamfplatform.NewClient("https://example.invalid", "id", "secret"))}
	r.ModifyPlan(context.Background(), req, resp)
	return resp
}

// TestModifyPlanUnknownCriterionElement pins that one criterion unknown inside a
// known list, such as a criterion taken from another resource's output, plans
// without error and leaves the plan as the framework built it. Converting the
// elements into criterion structs failed the plan with a value conversion error.
func TestModifyPlanUnknownCriterionElement(t *testing.T) {
	t.Parallel()
	s := searchSchema(t)
	stateRaw := searchRaw(t, s, criterionObject(t, 0, "a"), criterionObject(t, 1, "b"))
	planRaw := searchRaw(t, s, criterionObject(t, 0, "a"), types.ObjectUnknown(criteria.CriterionAttrTypes()))
	resp := runModifyPlan(s, stateRaw, planRaw)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}
	if !resp.Plan.Raw.Equal(planRaw) {
		t.Fatalf("plan must be left as built:\n got: %s\nwant: %s", resp.Plan.Raw, planRaw)
	}
}

// TestModifyPlanKnownCriteriaUnchanged pins that a fully known edit is planned
// exactly as built, as it was before the unknown-element guard.
func TestModifyPlanKnownCriteriaUnchanged(t *testing.T) {
	t.Parallel()
	s := searchSchema(t)
	stateRaw := searchRaw(t, s, criterionObject(t, 0, "a"), criterionObject(t, 1, "b"))
	planRaw := searchRaw(t, s, criterionObject(t, 0, "a"), criterionObject(t, 1, "c"))
	resp := runModifyPlan(s, stateRaw, planRaw)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}
	if !resp.Plan.Raw.Equal(planRaw) {
		t.Fatalf("a known edit must be planned unchanged:\n got: %s\nwant: %s", resp.Plan.Raw, planRaw)
	}
}
