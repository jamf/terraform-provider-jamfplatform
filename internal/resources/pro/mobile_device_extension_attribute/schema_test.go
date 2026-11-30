// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package mobile_device_extension_attribute

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"

	"github.com/jamf/terraform-provider-jamfplatform/internal/testhelpers/omitkeeps"
)

func TestMobileEAResource_Metadata(t *testing.T) {
	r := NewMobileDeviceExtensionAttributeResource()
	var resp resource.MetadataResponse
	r.(*MobileDeviceExtensionAttributeResource).Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "jamfplatform"}, &resp)
	if resp.TypeName != "jamfplatform_pro_mobile_device_extension_attribute" {
		t.Errorf("unexpected type name %q", resp.TypeName)
	}
}

func TestMobileEAResource_Schema(t *testing.T) {
	r := NewMobileDeviceExtensionAttributeResource()
	var resp resource.SchemaResponse
	r.(*MobileDeviceExtensionAttributeResource).Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
	s := resp.Schema
	for _, name := range []string{"id", "name", "description", "data_type", "input_type", "inventory_display", "popup_menu_choices", "directory_service_attribute", "allow_multiple_values", "timeouts"} {
		if _, ok := s.Attributes[name]; !ok {
			t.Errorf("missing attribute %q", name)
		}
	}
	// Mobile must NOT carry the script-only fields.
	for _, absent := range []string{"script", "enabled", "manage_existing_data"} {
		if _, ok := s.Attributes[absent]; ok {
			t.Errorf("mobile schema must not have %q", absent)
		}
	}
}

func TestMobileEADataSource_Schema(t *testing.T) {
	d := NewMobileDeviceExtensionAttributeDataSource()
	var resp datasource.SchemaResponse
	d.(*MobileDeviceExtensionAttributeDataSource).Schema(context.Background(), datasource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
}

func TestMobileEAListResource_Schema(t *testing.T) {
	r := NewMobileDeviceExtensionAttributeListResource()
	var resp list.ListResourceSchemaResponse
	r.(*MobileDeviceExtensionAttributeListResource).ListResourceConfigSchema(context.Background(), list.ListResourceSchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
	if _, ok := resp.Schema.Attributes["filter"]; !ok {
		t.Errorf("list schema missing filter attribute")
	}
}

func TestMobileAssignResourceModel_EmptyEchoNormalization(t *testing.T) {
	ea := &pro.MobileDeviceExtensionAttributes{
		ID:                            new("153"),
		Name:                          "zz-text",
		Description:                   new(""),
		DataType:                      "STRING",
		InputType:                     "TEXT",
		InventoryDisplayType:          "GENERAL",
		PopupMenuChoices:              &[]string{},
		LdapAttributeMapping:          new(""),
		LdapExtensionAttributeAllowed: new(false),
	}
	state := &MobileDeviceExtensionAttributeResourceModel{
		Description:               types.StringNull(),
		DirectoryServiceAttribute: types.StringNull(),
	}
	if diags := assignMobileDeviceExtensionAttributeResourceModel(context.Background(), state, ea); diags.HasError() {
		t.Fatalf("diags: %v", diags)
	}
	if !state.Description.IsNull() || !state.DirectoryServiceAttribute.IsNull() || !state.PopupMenuChoices.IsNull() {
		t.Errorf("empty echoes should normalise to null")
	}
}

// TestAllowMultipleValuesKeptWhenOmitted pins the omit-keeps contract (the
// issue #610 class) on allow_multiple_values. A new extension attribute that
// omits it gets false, what the removed schema Default sent; an update or an
// import that omits it keeps the stored value and plans no replacement.
func TestAllowMultipleValuesKeptWhenOmitted(t *testing.T) {
	var resp resource.SchemaResponse
	NewMobileDeviceExtensionAttributeResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	omitkeeps.BoolCreates(t, resp.Schema, path.Root("allow_multiple_values"), true, false)
}

// TestAllowMultipleValuesFollowsAnInputTypeChange runs the schema's plan
// modifiers for an omitted allow_multiple_values stored true on a
// directory-service attribute. Moving input_type off that type plans false and
// a replacement, as the removed Default did; keeping it keeps true.
func TestAllowMultipleValuesFollowsAnInputTypeChange(t *testing.T) {
	var sr resource.SchemaResponse
	NewMobileDeviceExtensionAttributeResource().Schema(context.Background(), resource.SchemaRequest{}, &sr)
	a := sr.Schema.Attributes["allow_multiple_values"].(schema.BoolAttribute)
	for _, tc := range []struct {
		toType       string
		want         bool
		wantReplaced bool
	}{
		{inputTypeText, false, true},
		{inputTypeLDAP, true, false},
	} {
		t.Run(tc.toType, func(t *testing.T) {
			state := tfsdk.State{Schema: sr.Schema, Raw: configFromAttrs(t, map[string]tftypes.Value{"input_type": str(inputTypeLDAP), "allow_multiple_values": boolv(true)}).Raw}
			plan := tfsdk.Plan{Schema: sr.Schema, Raw: configFromAttrs(t, map[string]tftypes.Value{"input_type": str(tc.toType), "allow_multiple_values": tftypes.NewValue(tftypes.Bool, tftypes.UnknownValue)}).Raw}
			cfg := configFromAttrs(t, map[string]tftypes.Value{"input_type": str(tc.toType)})
			planned, replaced := types.BoolUnknown(), false
			for _, m := range a.PlanModifiers {
				req := planmodifier.BoolRequest{Path: path.Root("allow_multiple_values"), State: state, Plan: plan, Config: cfg, ConfigValue: types.BoolNull(), StateValue: types.BoolValue(true), PlanValue: planned}
				resp := &planmodifier.BoolResponse{PlanValue: planned}
				m.PlanModifyBool(context.Background(), req, resp)
				if resp.Diagnostics.HasError() {
					t.Fatalf("%s: %v", m.Description(context.Background()), resp.Diagnostics)
				}
				planned, replaced = resp.PlanValue, replaced || resp.RequiresReplace
			}
			if !planned.Equal(types.BoolValue(tc.want)) {
				t.Errorf("planned %s, want %t", planned, tc.want)
			}
			if replaced != tc.wantReplaced {
				t.Errorf("requires replace = %t, want %t", replaced, tc.wantReplaced)
			}
		})
	}
}
