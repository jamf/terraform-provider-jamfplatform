// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package user_extension_attribute

import (
	"context"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// TestPopupChoicesPlanModifier pins issue #597: an omitted popup_menu_choices
// carries the stored choices while the attribute stays a Pop-up Menu, so the
// write sends them back instead of clearing them, and plans null once
// input_type moves away, the value Jamf Pro then stores. A configured value,
// `[]` included, is never touched.
func TestPopupChoicesPlanModifier(t *testing.T) {
	stored := choicesList(t, "Red", "Green")
	tests := []struct {
		name      string
		inputType tftypes.Value
		prior     types.List
		planned   types.List
		want      types.List
	}{
		{name: "omitted on a pop-up menu keeps the stored choices", inputType: tfString(inputTypePopupMenu), prior: stored, planned: types.ListUnknown(types.StringType), want: stored},
		{name: "omitted on a new pop-up menu stays unknown", inputType: tfString(inputTypePopupMenu), prior: types.ListNull(types.StringType), planned: types.ListUnknown(types.StringType), want: types.ListUnknown(types.StringType)},
		{name: "omitted after a change to text field plans null", inputType: tfString(inputTypeTextField), prior: stored, planned: types.ListUnknown(types.StringType), want: types.ListNull(types.StringType)},
		{name: "omitted with an unknown input type stays unknown", inputType: tftypes.NewValue(tftypes.String, tftypes.UnknownValue), prior: stored, planned: types.ListUnknown(types.StringType), want: types.ListUnknown(types.StringType)},
		{name: "configured empty list is the clear", inputType: tfString(inputTypePopupMenu), prior: stored, planned: choicesList(t), want: choicesList(t)},
		{name: "configured choices are planned as written", inputType: tfString(inputTypePopupMenu), prior: stored, planned: choicesList(t, "Blue"), want: choicesList(t, "Blue")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := configFromAttrs(t, map[string]tftypes.Value{"input_type": tc.inputType})
			req := planmodifier.ListRequest{
				Path:       path.Root("popup_menu_choices"),
				Plan:       tfsdk.Plan(cfg),
				PlanValue:  tc.planned,
				StateValue: tc.prior,
			}
			resp := &planmodifier.ListResponse{PlanValue: req.PlanValue}
			popupChoicesPlanModifier{}.PlanModifyList(context.Background(), req, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("diagnostics: %v", resp.Diagnostics)
			}
			if !resp.PlanValue.Equal(tc.want) {
				t.Fatalf("planned %s, want %s", resp.PlanValue, tc.want)
			}
		})
	}
}

// TestPopupChoicesSchemaWiresTheModifier keeps the modifier attached: without
// it, or without Computed, an omitted popup_menu_choices plans null and the
// write clears the stored choices (issue #597).
func TestPopupChoicesSchemaWiresTheModifier(t *testing.T) {
	var resp resource.SchemaResponse
	NewUserExtensionAttributeResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	a, ok := resp.Schema.Attributes["popup_menu_choices"].(schema.ListAttribute)
	if !ok {
		t.Fatalf("popup_menu_choices: want schema.ListAttribute, got %T", resp.Schema.Attributes["popup_menu_choices"])
	}
	if !a.Optional || !a.Computed {
		t.Errorf("popup_menu_choices must be Optional+Computed, got Optional=%t Computed=%t", a.Optional, a.Computed)
	}
	if a.Default != nil {
		t.Error("popup_menu_choices must not carry a Default")
	}
	if !slices.ContainsFunc(a.PlanModifiers, func(m planmodifier.List) bool {
		_, isPopup := m.(popupChoicesPlanModifier)
		return isPopup
	}) {
		t.Error("popup_menu_choices must carry popupChoicesPlanModifier")
	}
}

func tfString(s string) tftypes.Value { return tftypes.NewValue(tftypes.String, s) }

func choicesList(t *testing.T, choices ...string) types.List {
	t.Helper()
	elems := make([]attr.Value, len(choices))
	for i, c := range choices {
		elems[i] = types.StringValue(c)
	}
	l, diags := types.ListValue(types.StringType, elems)
	if diags.HasError() {
		t.Fatalf("building list: %v", diags)
	}
	return l
}
