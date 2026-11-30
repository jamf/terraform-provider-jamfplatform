// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package user_extension_attribute

import (
	"context"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestBuildInput_PopupChoicesGatedOnInputType pins the write half of issue
// #597. Jamf Pro replaces <input_type> as a whole, so choices the plan holds
// (configured, or carried by popupChoicesPlanModifier) must be sent while the
// attribute is a Pop-up Menu, a configured `[]` must reach the wire as an empty
// element, and nothing is sent for any other input type.
func TestBuildInput_PopupChoicesGatedOnInputType(t *testing.T) {
	tests := []struct {
		name      string
		inputType string
		choices   types.List
		wantSent  bool
		want      []string
	}{
		{name: "pop-up menu sends its choices", inputType: inputTypePopupMenu, choices: choicesList(t, "Red", "Green"), wantSent: true, want: []string{"Red", "Green"}},
		{name: "pop-up menu sends the clear", inputType: inputTypePopupMenu, choices: choicesList(t), wantSent: true, want: []string{}},
		{name: "a new pop-up menu with choices omitted sends none", inputType: inputTypePopupMenu, choices: types.ListUnknown(types.StringType)},
		{name: "text field never sends choices", inputType: inputTypeTextField, choices: choicesList(t, "Red")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plan := UserExtensionAttributeResourceModel{
				Name:             types.StringValue("zz-ea"),
				Description:      types.StringNull(),
				DataType:         types.StringValue("String"),
				InputType:        types.StringValue(tc.inputType),
				PopupMenuChoices: tc.choices,
			}
			in, diags := buildUserExtensionAttributeInput(context.Background(), plan)
			if diags.HasError() {
				t.Fatalf("diagnostics: %v", diags)
			}
			popup := in.InputType.PopupChoices
			if !tc.wantSent {
				if popup != nil {
					t.Fatalf("choices sent for this plan: %v", popup.Choice)
				}
				return
			}
			if popup == nil || popup.Choice == nil {
				t.Fatal("choices not sent; Jamf Pro would clear them")
			}
			if !slices.Equal(*popup.Choice, tc.want) {
				t.Fatalf("sent %v, want %v", *popup.Choice, tc.want)
			}
		})
	}
}
