// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package user_extension_attribute

import (
	"context"
	"testing"

	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/proclassic"
)

// TestAssignResourceModel_PopupWithoutChoicesIsEmpty pins the read half of the
// `[]` clear: a Pop-up Menu attribute with no choices reads as an empty list, so
// a configured `[]` reads back as written. The data source still reads it as
// null.
func TestAssignResourceModel_PopupWithoutChoicesIsEmpty(t *testing.T) {
	ea := &proclassic.UserExtensionAttribute{
		ID:        new(82),
		Name:      new("zz-popup-empty"),
		DataType:  new("String"),
		InputType: &proclassic.UserExtensionAttributeInputType{Type: new(inputTypePopupMenu)},
	}

	state := &UserExtensionAttributeResourceModel{}
	if diags := assignUserExtensionAttributeResourceModel(context.Background(), state, ea); diags.HasError() {
		t.Fatalf("diags: %v", diags)
	}
	if state.PopupMenuChoices.IsNull() || state.PopupMenuChoices.IsUnknown() || len(state.PopupMenuChoices.Elements()) != 0 {
		t.Errorf("resource popup_menu_choices: want an empty list, got %s", state.PopupMenuChoices)
	}

	ds := &UserExtensionAttributeDataSourceModel{}
	if diags := assignUserExtensionAttributeDataSourceModel(context.Background(), ds, ea); diags.HasError() {
		t.Fatalf("diags: %v", diags)
	}
	if !ds.PopupMenuChoices.IsNull() {
		t.Errorf("data source popup_menu_choices: want null, got %s", ds.PopupMenuChoices)
	}
}
