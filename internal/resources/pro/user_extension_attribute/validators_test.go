// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package user_extension_attribute

import (
	"context"
	"maps"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// validateUserEA runs inputTypeConfigValidator over a config built from the real
// resource schema, every attribute null except those in attrs.
func validateUserEA(t *testing.T, attrs map[string]tftypes.Value) resource.ValidateConfigResponse {
	t.Helper()
	var sr resource.SchemaResponse
	NewUserExtensionAttributeResource().Schema(context.Background(), resource.SchemaRequest{}, &sr)
	if sr.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", sr.Diagnostics)
	}
	objType := sr.Schema.Type().TerraformType(context.Background()).(tftypes.Object)
	values := map[string]tftypes.Value{}
	for name, typ := range objType.AttributeTypes {
		values[name] = tftypes.NewValue(typ, nil)
	}
	maps.Copy(values, attrs)
	req := resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: sr.Schema, Raw: tftypes.NewValue(objType, values)}}
	var resp resource.ValidateConfigResponse
	inputTypeConfigValidator{}.ValidateResource(context.Background(), req, &resp)
	return resp
}

// TestInputTypeValidator_PopupChoicesOffPopupMenu pins that popup_menu_choices is
// refused at plan time whenever input_type is known and not Pop-up Menu, the
// empty list included: Jamf Pro reads choices back as null for a Text Field, so a
// configured [] there failed the apply with an inconsistent result. Unknown values
// defer.
func TestInputTypeValidator_PopupChoicesOffPopupMenu(t *testing.T) {
	str := func(v any) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
	choices := func(vs ...string) tftypes.Value {
		elems := make([]tftypes.Value, len(vs))
		for i, v := range vs {
			elems[i] = tftypes.NewValue(tftypes.String, v)
		}
		return tftypes.NewValue(tftypes.List{ElementType: tftypes.String}, elems)
	}
	unknownChoices := tftypes.NewValue(tftypes.List{ElementType: tftypes.String}, tftypes.UnknownValue)

	for _, tc := range []struct {
		name    string
		attrs   map[string]tftypes.Value
		wantErr bool
	}{
		{"text field with choices", map[string]tftypes.Value{"input_type": str(inputTypeTextField), "popup_menu_choices": choices("a")}, true},
		{"text field with an empty list", map[string]tftypes.Value{"input_type": str(inputTypeTextField), "popup_menu_choices": choices()}, true},
		{"text field without choices", map[string]tftypes.Value{"input_type": str(inputTypeTextField)}, false},
		{"text field with unknown choices defers", map[string]tftypes.Value{"input_type": str(inputTypeTextField), "popup_menu_choices": unknownChoices}, false},
		{"pop-up menu with choices", map[string]tftypes.Value{"input_type": str(inputTypePopupMenu), "popup_menu_choices": choices("a", "b")}, false},
		{"pop-up menu with an empty list", map[string]tftypes.Value{"input_type": str(inputTypePopupMenu), "popup_menu_choices": choices()}, false},
		{"unknown input type defers", map[string]tftypes.Value{"input_type": str(tftypes.UnknownValue), "popup_menu_choices": choices()}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := validateUserEA(t, tc.attrs)
			if got := resp.Diagnostics.HasError(); got != tc.wantErr {
				t.Fatalf("error = %t, want %t; diagnostics: %v", got, tc.wantErr, resp.Diagnostics)
			}
			if tc.wantErr {
				for _, d := range resp.Diagnostics.Errors() {
					if wd, ok := d.(interface{ Path() path.Path }); !ok || !wd.Path().Equal(path.Root("popup_menu_choices")) {
						t.Errorf("error not attached to popup_menu_choices: %v", d)
					}
				}
			}
		})
	}
}
