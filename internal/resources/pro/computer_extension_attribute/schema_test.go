// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package computer_extension_attribute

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

	"github.com/jamf/terraform-provider-jamfplatform/internal/testhelpers/omitkeeps"
)

func TestComputerEAResource_Metadata(t *testing.T) {
	r := NewComputerExtensionAttributeResource()
	var resp resource.MetadataResponse
	r.(*ComputerExtensionAttributeResource).Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "jamfplatform"}, &resp)
	if resp.TypeName != "jamfplatform_pro_computer_extension_attribute" {
		t.Errorf("unexpected type name %q", resp.TypeName)
	}
}

func TestComputerEAResource_Schema(t *testing.T) {
	r := NewComputerExtensionAttributeResource()
	var resp resource.SchemaResponse
	r.(*ComputerExtensionAttributeResource).Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
	s := resp.Schema
	for _, name := range []string{"id", "name", "description", "data_type", "input_type", "inventory_display", "enabled", "script", "popup_menu_choices", "directory_service_attribute", "allow_multiple_values", "manage_existing_data", "timeouts"} {
		if _, ok := s.Attributes[name]; !ok {
			t.Errorf("missing attribute %q", name)
		}
	}
	if id := s.Attributes["id"]; id.IsRequired() || !id.IsComputed() {
		t.Errorf("id must be computed-only")
	}
	for _, req := range []string{"name", "data_type", "input_type", "inventory_display"} {
		if !s.Attributes[req].IsRequired() {
			t.Errorf("%s must be required", req)
		}
	}
}

func TestComputerEAResource_ConfigValidatorsPresent(t *testing.T) {
	r := NewComputerExtensionAttributeResource().(*ComputerExtensionAttributeResource)
	if len(r.ConfigValidators(context.Background())) == 0 {
		t.Errorf("expected at least one config validator")
	}
}

func TestComputerEADataSource_Schema(t *testing.T) {
	d := NewComputerExtensionAttributeDataSource()
	var resp datasource.SchemaResponse
	d.(*ComputerExtensionAttributeDataSource).Schema(context.Background(), datasource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
	for _, name := range []string{"id", "name", "data_type", "input_type", "inventory_display", "script", "popup_menu_choices"} {
		if _, ok := resp.Schema.Attributes[name]; !ok {
			t.Errorf("data source missing attribute %q", name)
		}
	}
}

func TestComputerEAListResource_Schema(t *testing.T) {
	r := NewComputerExtensionAttributeListResource()
	var resp list.ListResourceSchemaResponse
	r.(*ComputerExtensionAttributeListResource).ListResourceConfigSchema(context.Background(), list.ListResourceSchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
	if _, ok := resp.Schema.Attributes["filter"]; !ok {
		t.Errorf("list schema missing filter attribute")
	}
}

// TestDefaultedAttributesKeepStoredValueWhenOmitted pins the omit-keeps
// contract (the issue #610 class) on enabled and allow_multiple_values. A new
// extension attribute that omits them gets what the removed schema Default
// sent; an update or an import that omits them keeps the stored value, and an
// import of an attribute stored with allow_multiple_values = true plans no
// replacement.
func TestDefaultedAttributesKeepStoredValueWhenOmitted(t *testing.T) {
	var resp resource.SchemaResponse
	NewComputerExtensionAttributeResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	omitkeeps.BoolCreates(t, resp.Schema, path.Root("enabled"), false, true)
	omitkeeps.BoolCreates(t, resp.Schema, path.Root("allow_multiple_values"), true, false)
}

// TestOmittedFlagsFollowAnInputTypeChange runs the schema's plan modifiers for
// an omitted enabled and allow_multiple_values when input_type moves away from
// the type each flag belongs to. Jamf Pro forces enabled to true off SCRIPT, so
// a disabled SCRIPT attribute changed to TEXT must plan true; and
// allow_multiple_values stored true on a directory-service attribute plans
// false off that type, which replaces the attribute as the removed Default did.
// An unchanged input_type keeps the stored value.
func TestOmittedFlagsFollowAnInputTypeChange(t *testing.T) {
	var sr resource.SchemaResponse
	NewComputerExtensionAttributeResource().Schema(context.Background(), resource.SchemaRequest{}, &sr)
	for _, tc := range []struct {
		name               string
		attr               string
		fromType, toType   string
		stored             bool
		want, wantReplaced bool
	}{
		{"enabled: SCRIPT to TEXT", "enabled", inputTypeScript, inputTypeText, false, true, false},
		{"enabled: SCRIPT stays SCRIPT", "enabled", inputTypeScript, inputTypeScript, false, false, false},
		{"allow_multiple_values: directory service to TEXT", "allow_multiple_values", inputTypeLDAP, inputTypeText, true, false, true},
		{"allow_multiple_values: directory service stays", "allow_multiple_values", inputTypeLDAP, inputTypeLDAP, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := sr.Schema.Attributes[tc.attr].(schema.BoolAttribute)
			state := tfsdk.State{Schema: sr.Schema, Raw: configFromAttrs(t, map[string]tftypes.Value{"input_type": str(tc.fromType), tc.attr: boolv(tc.stored)}).Raw}
			plan := tfsdk.Plan{Schema: sr.Schema, Raw: configFromAttrs(t, map[string]tftypes.Value{"input_type": str(tc.toType), tc.attr: tftypes.NewValue(tftypes.Bool, tftypes.UnknownValue)}).Raw}
			cfg := configFromAttrs(t, map[string]tftypes.Value{"input_type": str(tc.toType)})
			planned, replaced := types.BoolUnknown(), false
			for _, m := range a.PlanModifiers {
				req := planmodifier.BoolRequest{Path: path.Root(tc.attr), State: state, Plan: plan, Config: cfg, ConfigValue: types.BoolNull(), StateValue: types.BoolValue(tc.stored), PlanValue: planned}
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
