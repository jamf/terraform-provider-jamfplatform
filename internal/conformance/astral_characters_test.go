// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package conformance

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/validators"
)

// astralExemptAttributes are the upload sources among the in-scope
// resources: a local path or URL the provider reads, uploading the file it
// names, so the string itself never reaches Jamf Pro.
// validators.RejectAstralCharacters skips them by their upload-source
// validator; listing them here makes a new one a reviewed decision, and the
// test fails if a listed attribute starts carrying the check or disappears.
var astralExemptAttributes = []string{
	"jamfplatform_pro_enrollment_customization.icon_source",
	"jamfplatform_pro_icon.icon_file_source",
	"jamfplatform_pro_mobile_device_app.ipa_file_source",
	"jamfplatform_pro_package.manifest_file_source",
	"jamfplatform_pro_package.package_file_source",
	"jamfplatform_pro_self_service_branding_image.image_file_source",
}

// astralWant holds the description of validators.NoAstralCharacters as it
// appears on each attribute shape, which identifies the check without
// running validators that need a full configuration.
type astralWant struct {
	str, list, set, mapKeys, mapValues string
}

// TestAstralCharactersRejectedOnJamfProResources pins
// validators.RejectAstralCharacters on every jamfplatform_pro_ resource and
// jamfplatform_device_group (#594). Jamf Pro stores each character above
// U+FFFF as U+FFFD on the Jamf Pro API, the Classic API and the device groups
// API it backs (wire-probed 2026-11-30, Jamf Pro 11.34), so every string a
// configuration can set must carry validators.NoAstralCharacters: a string
// attribute, the elements of a list, set or map of strings, and every map
// key, at any depth. Computed-only attributes, the root timeouts attribute
// and astralExemptAttributes are the exceptions. An attribute shape the
// walker has no rule for fails the test, so the walker is extended rather
// than silently skipping it.
func TestAstralCharactersRejectedOnJamfProResources(t *testing.T) {
	ctx := context.Background()
	v := validators.NoAstralCharacters()
	want := astralWant{
		str:       v.Description(ctx),
		list:      listvalidator.ValueStringsAre(v).Description(ctx),
		set:       setvalidator.ValueStringsAre(v).Description(ctx),
		mapKeys:   mapvalidator.KeysAre(v).Description(ctx),
		mapValues: mapvalidator.ValueStringsAre(v).Description(ctx),
	}
	if want.mapKeys == want.mapValues {
		t.Fatalf("map key and value checks share the description %q, so neither can be told apart", want.mapKeys)
	}
	exempt := map[string]bool{}
	for _, k := range astralExemptAttributes {
		exempt[k] = false
	}
	inScope := 0
	for name, s := range resourceSchemas(t) {
		if !strings.HasPrefix(name, "jamfplatform_pro_") && name != "jamfplatform_device_group" {
			continue
		}
		inScope++
		for attrName, a := range s.Attributes {
			if attrName == "timeouts" {
				continue
			}
			checkAstral(t, want, exempt, name+"."+attrName, a)
		}
	}
	if inScope == 0 {
		t.Fatal("no in-scope resources registered")
	}
	for k, seen := range exempt {
		if !seen {
			t.Errorf("%s: exempt attribute is not a configurable string attribute of a registered resource; remove it from astralExemptAttributes", k)
		}
	}
}

// checkAstral reports every string under one configurable attribute that
// does not carry the check, recursing into nested attributes.
func checkAstral(t *testing.T, want astralWant, exempt map[string]bool, key string, a rschema.Attribute) {
	t.Helper()
	if !a.IsRequired() && !a.IsOptional() {
		return
	}
	const fix = "call validators.RejectAstralCharacters as the last statement of Schema"
	switch x := a.(type) {
	case rschema.StringAttribute:
		got := carriesDescription(x.Validators, want.str)
		if _, ok := exempt[key]; ok {
			exempt[key] = true
			if got {
				t.Errorf("%s: upload source carries the astral character check; it should be skipped", key)
			}
			return
		}
		if !got {
			t.Errorf("%s: string does not reject characters above U+FFFF; %s", key, fix)
		}
	case rschema.ListAttribute:
		if astralElementIsString(t, key, x.ElementType) && !carriesDescription(x.Validators, want.list) {
			t.Errorf("%s: list elements do not reject characters above U+FFFF; %s", key, fix)
		}
	case rschema.SetAttribute:
		if astralElementIsString(t, key, x.ElementType) && !carriesDescription(x.Validators, want.set) {
			t.Errorf("%s: set elements do not reject characters above U+FFFF; %s", key, fix)
		}
	case rschema.MapAttribute:
		if !carriesDescription(x.Validators, want.mapKeys) {
			t.Errorf("%s: map keys do not reject characters above U+FFFF; %s", key, fix)
		}
		if astralElementIsString(t, key, x.ElementType) && !carriesDescription(x.Validators, want.mapValues) {
			t.Errorf("%s: map values do not reject characters above U+FFFF; %s", key, fix)
		}
	case rschema.SingleNestedAttribute:
		checkAstralNested(t, want, exempt, key, x.Attributes)
	case rschema.ListNestedAttribute:
		checkAstralNested(t, want, exempt, key, x.NestedObject.Attributes)
	case rschema.SetNestedAttribute:
		checkAstralNested(t, want, exempt, key, x.NestedObject.Attributes)
	case rschema.MapNestedAttribute:
		if !carriesDescription(x.Validators, want.mapKeys) {
			t.Errorf("%s: map keys do not reject characters above U+FFFF; %s", key, fix)
		}
		checkAstralNested(t, want, exempt, key, x.NestedObject.Attributes)
	case rschema.BoolAttribute, rschema.Int64Attribute, rschema.Int32Attribute, rschema.Float64Attribute, rschema.Float32Attribute, rschema.NumberAttribute:
	default:
		t.Errorf("%s: %T has no astral character rule; extend validators.RejectAstralCharacters and this test", key, a)
	}
}

func checkAstralNested(t *testing.T, want astralWant, exempt map[string]bool, key string, attrs map[string]rschema.Attribute) {
	t.Helper()
	for name, a := range attrs {
		checkAstral(t, want, exempt, key+"."+name, a)
	}
}

// astralElementIsString reports whether a collection holds strings, and fails
// the test for an element type that could hold a string the walker misses.
func astralElementIsString(t *testing.T, key string, et attr.Type) bool {
	t.Helper()
	if _, ok := et.(basetypes.StringTypable); ok {
		return true
	}
	switch et.(type) {
	case basetypes.Int64Type, basetypes.Int32Type, basetypes.BoolType, basetypes.Float64Type, basetypes.Float32Type, basetypes.NumberType:
		return false
	}
	t.Errorf("%s: element type %s has no astral character rule; extend validators.RejectAstralCharacters and this test", key, et)
	return false
}

func carriesDescription[V interface{ Description(context.Context) string }](vs []V, want string) bool {
	for _, v := range vs {
		if v.Description(context.Background()) == want {
			return true
		}
	}
	return false
}
