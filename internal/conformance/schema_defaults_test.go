// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package conformance

import (
	"context"
	"reflect"
	"sort"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"

	"github.com/jamf/terraform-provider-jamfplatform/internal/provider"
)

// schemaDefaultExemptions are the configurable attributes of importable
// resources that keep a schema Default, grouped by the reason it is safe. A path
// is "<resource type>.<attribute path>", with "[*]" for a collection element.
//
// Every entry must still carry a Default: an entry that no longer matches one
// fails the test, so the list cannot outlive the attributes it excuses.
var schemaDefaultExemptions = []struct {
	reason string
	paths  []string
}{
	{
		reason: "inside a list or set element: declaring the element means owning every value in it, and the element's prior value cannot be found to carry",
		paths: []string{
			"jamfplatform_blueprints_blueprint.component_blocks[*].audio_accessory_settings.unpairing_time_hour",
			"jamfplatform_blueprints_blueprint.component_blocks[*].audio_accessory_settings.unpairing_time_policy",
			"jamfplatform_device_group.criteria[*].and_or",
			"jamfplatform_pro_advanced_computer_search.criteria[*].and_or",
			"jamfplatform_pro_advanced_computer_search.criteria[*].has_closing_parenthesis",
			"jamfplatform_pro_advanced_computer_search.criteria[*].has_opening_parenthesis",
			"jamfplatform_pro_advanced_mobile_device_search.criteria[*].and_or",
			"jamfplatform_pro_advanced_mobile_device_search.criteria[*].has_closing_parenthesis",
			"jamfplatform_pro_advanced_mobile_device_search.criteria[*].has_opening_parenthesis",
			"jamfplatform_pro_advanced_user_search.criteria[*].and_or",
			"jamfplatform_pro_advanced_user_search.criteria[*].has_closing_parenthesis",
			"jamfplatform_pro_advanced_user_search.criteria[*].has_opening_parenthesis",
			"jamfplatform_pro_advanced_volume_purchasing_content_search.criteria[*].and_or",
			"jamfplatform_pro_advanced_volume_purchasing_content_search.criteria[*].has_closing_parenthesis",
			"jamfplatform_pro_advanced_volume_purchasing_content_search.criteria[*].has_opening_parenthesis",
			"jamfplatform_pro_licensed_software.licenses[*].license_count",
			"jamfplatform_pro_licensed_software.software_definitions[*].compare_type",
			"jamfplatform_pro_smart_computer_group.criteria[*].and_or",
			"jamfplatform_pro_smart_computer_group.criteria[*].has_closing_parenthesis",
			"jamfplatform_pro_smart_computer_group.criteria[*].has_opening_parenthesis",
			"jamfplatform_pro_smart_mobile_device_group.criteria[*].and_or",
			"jamfplatform_pro_smart_mobile_device_group.criteria[*].has_closing_parenthesis",
			"jamfplatform_pro_smart_mobile_device_group.criteria[*].has_opening_parenthesis",
			"jamfplatform_pro_user_group.criteria[*].and_or",
			"jamfplatform_pro_user_group.criteria[*].has_closing_parenthesis",
			"jamfplatform_pro_user_group.criteria[*].has_opening_parenthesis",
		},
	},
	{
		reason: "paired with a sibling by a plan-time validator that reads an omitted value as the Default (major and minor are required when include_any_* is omitted; version is forbidden when auto_deployment_type is omitted), so the Default is the only value a valid configuration that omits it can mean",
		paths: []string{
			"jamfplatform_pro_ibeacon.include_any_major_value",
			"jamfplatform_pro_ibeacon.include_any_minor_value",
			"jamfplatform_pro_jamf_connect.auto_deployment_type",
		},
	},
	{
		reason: "an instruction for the next apply, not a setting Jamf stores, so there is no stored value to overwrite",
		paths: []string{
			"jamfplatform_ai_governance_policy.publish",
		},
	},
	{
		reason: "the only accepted value is the Default, so there is no other stored value to overwrite",
		paths: []string{
			"jamfplatform_pro_cloud_identity_provider.google.server.connection_type",
		},
	},
}

// TestNoSchemaDefaultOnImportableResources pins STYLE_GUIDE §No schema Default
// on a user-settable attribute of an importable resource.
//
// A Default plans its value whenever the configuration omits the attribute, on
// update as well as on create. Importing an object whose stored value differs,
// with the attribute left out of the configuration, therefore plans an
// overwrite, and the first apply performs it (issue #610). The fix is
// planmodifiers.CreateOnlyDefault*, which plans the value only for a new
// object and carries the stored one otherwise.
//
// The walk covers every Optional attribute of every resource that implements
// ImportState, at any depth, including the elements of nested collections.
// Resources without import cannot be adopted with a stored value, so they are
// skipped. A schema with blocks fails, because the walk does not descend into
// them.
func TestNoSchemaDefaultOnImportableResources(t *testing.T) {
	ctx := context.Background()
	exempt := map[string]bool{}
	for _, group := range schemaDefaultExemptions {
		for _, p := range group.paths {
			exempt[p] = false
		}
	}

	var found []string
	for _, ctor := range provider.New("test")().Resources(ctx) {
		r := ctor()
		if _, ok := r.(resource.ResourceWithImportState); !ok {
			continue
		}
		meta := &resource.MetadataResponse{}
		r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "jamfplatform"}, meta)
		resp := &resource.SchemaResponse{}
		r.Schema(ctx, resource.SchemaRequest{}, resp)
		if len(resp.Schema.Blocks) > 0 {
			t.Errorf("%s: schema has blocks, which this test does not walk; extend it", meta.TypeName)
		}
		found = append(found, defaultedAttributes(meta.TypeName+".", resp.Schema.Attributes)...)
	}

	sort.Strings(found)
	for _, p := range found {
		if _, ok := exempt[p]; ok {
			exempt[p] = true
			continue
		}
		t.Errorf("%s carries a schema Default. It plans its value whenever the configuration omits the attribute, on update too, so an import that leaves it out overwrites the stored value (issue #610). Use planmodifiers.CreateOnlyDefault* instead, or add the path to schemaDefaultExemptions with the reason it is safe.", p)
	}
	for p, matched := range exempt {
		if !matched {
			t.Errorf("schemaDefaultExemptions lists %s, which carries no schema Default (or no longer exists): remove the entry", p)
		}
	}
}

// defaultedAttributes returns the path of every Optional attribute under attrs
// that carries a schema Default, descending into nested attributes.
func defaultedAttributes(prefix string, attrs map[string]rschema.Attribute) []string {
	var out []string
	for name, a := range attrs {
		p := prefix + name
		if a.IsOptional() && hasSchemaDefault(a) {
			out = append(out, p)
		}
		switch n := a.(type) {
		case rschema.SingleNestedAttribute:
			out = append(out, defaultedAttributes(p+".", n.Attributes)...)
		case rschema.ListNestedAttribute:
			out = append(out, defaultedAttributes(p+"[*].", n.NestedObject.Attributes)...)
		case rschema.SetNestedAttribute:
			out = append(out, defaultedAttributes(p+"[*].", n.NestedObject.Attributes)...)
		case rschema.MapNestedAttribute:
			out = append(out, defaultedAttributes(p+"[*].", n.NestedObject.Attributes)...)
		}
	}
	return out
}

// hasSchemaDefault reports whether a carries a non-nil Default. Every resource
// attribute type has the field, typed to its own defaults interface, so it is
// read by name.
func hasSchemaDefault(a rschema.Attribute) bool {
	f := reflect.ValueOf(a).FieldByName("Default")
	return f.IsValid() && f.Kind() == reflect.Interface && !f.IsNil()
}
