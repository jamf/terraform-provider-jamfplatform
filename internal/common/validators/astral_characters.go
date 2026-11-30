// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package validators

import (
	"context"
	"fmt"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

// maxStorableRune is the highest code point Jamf Pro stores as sent: the end
// of the Basic Multilingual Plane.
const maxStorableRune = 0xFFFF

// astralCharactersValidator rejects a string holding a character above
// U+FFFF. redact leaves the character out of the diagnostic.
type astralCharactersValidator struct {
	redact bool
}

// NoAstralCharacters returns a validator.String that rejects, at plan time, a
// value holding any character above U+FFFF: emoji, and everything else in the
// supplementary planes.
//
// Jamf Pro stores each such character as U+FFFD, on the Jamf Pro API, the
// Classic API and the Platform device groups API that Jamf Pro backs.
// Wire-probed 2026-11-30 against Jamf Pro 11.34 (#594): a category named
// "x😀" reads back as "x�" with no SDK or provider in the path. Characters up
// to U+FFFF, é and 中 among them, are stored intact. Without the validator
// the object was created and the apply then failed on the post-apply
// consistency check, tainting it. A configuration profile payload loses the
// same characters, or the dictionary holding them; payloadhelpers'
// classAstral is that finding.
//
// The diagnostic names the first such character as U+XXXX so the operator
// can find it in a long value such as a script.
//
// Null and unknown values defer, per STYLE_GUIDE §Config-time validators.
func NoAstralCharacters() validator.String {
	return astralCharactersValidator{}
}

// Description returns a plain-text description of the validator.
func (astralCharactersValidator) Description(_ context.Context) string {
	return "must not contain characters above U+FFFF"
}

// MarkdownDescription returns the markdown description of the validator.
func (v astralCharactersValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

// ValidateString implements validator.String.
func (v astralCharactersValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	r, found := firstAstralRune(req.ConfigValue.ValueString())
	if !found {
		return
	}
	const lead = "Jamf Pro cannot store characters above U+FFFF, such as emoji, and would replace each one with \"\uFFFD\". "
	detail := lead + fmt.Sprintf("The first one in this value is U+%04X (%q). Remove it and any others.", r, string(r))
	if v.redact {
		detail = lead + "This value contains at least one. Remove them."
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Character not supported by Jamf Pro", detail)
}

// firstAstralRune returns the first rune above U+FFFF in s.
func firstAstralRune(s string) (rune, bool) {
	for _, r := range s {
		if r > maxStorableRune {
			return r, true
		}
	}
	return 0, false
}

// RejectAstralCharacters returns a copy of a resource's root attributes with
// NoAstralCharacters appended to every string a configuration can set: string
// attributes, the elements of a list, set or map of strings, and map keys, at
// any depth of single, list, set and map nested attributes. Existing
// validators are kept. Every jamfplatform_pro_ resource and
// jamfplatform_device_group calls it as the last statement of Schema, and
// internal/conformance holds them to it.
//
// The copy is deep wherever it changes something, so a nested attribute map
// a package shares between resources or Schema calls is never modified.
//
// Three kinds of attribute are left alone: Computed-only attributes, which a
// configuration cannot set; the root timeouts attribute, which only the
// provider reads; and upload sources, recognised by PackageFileSource or
// NoCloudStorageSource, whose local path or URL the provider reads without
// sending it to Jamf Pro. Sensitive and WriteOnly values are checked like any
// other, since Jamf Pro would replace the character in a password too, but
// the diagnostic does not name the character, and that carries down into a
// sensitive nested attribute.
func RejectAstralCharacters(attrs map[string]schema.Attribute) map[string]schema.Attribute {
	out := make(map[string]schema.Attribute, len(attrs))
	for name, a := range attrs {
		if name == "timeouts" {
			out[name] = a
			continue
		}
		out[name] = withAstralCheck(a, false)
	}
	return out
}

// rejectAstralCharactersNested is RejectAstralCharacters below the root,
// where an attribute named timeouts is an ordinary attribute.
func rejectAstralCharactersNested(attrs map[string]schema.Attribute, redact bool) map[string]schema.Attribute {
	out := make(map[string]schema.Attribute, len(attrs))
	for name, a := range attrs {
		out[name] = withAstralCheck(a, redact)
	}
	return out
}

// withAstralCheck returns a with the check appended to whatever strings it
// holds, recursing into nested attributes. redact is inherited from a
// sensitive parent.
func withAstralCheck(a schema.Attribute, redact bool) schema.Attribute {
	if !a.IsRequired() && !a.IsOptional() {
		return a
	}
	v := astralCharactersValidator{redact: redact || a.IsSensitive() || a.IsWriteOnly()}
	switch x := a.(type) {
	case schema.StringAttribute:
		if isUploadSource(x.Validators) {
			return x
		}
		x.Validators = append(slices.Clip(x.Validators), v)
		return x
	case schema.ListAttribute:
		if isStringType(x.ElementType) {
			x.Validators = append(slices.Clip(x.Validators), listvalidator.ValueStringsAre(v))
		}
		return x
	case schema.SetAttribute:
		if isStringType(x.ElementType) {
			x.Validators = append(slices.Clip(x.Validators), setvalidator.ValueStringsAre(v))
		}
		return x
	case schema.MapAttribute:
		x.Validators = append(slices.Clip(x.Validators), mapvalidator.KeysAre(v))
		if isStringType(x.ElementType) {
			x.Validators = append(x.Validators, mapvalidator.ValueStringsAre(v))
		}
		return x
	case schema.SingleNestedAttribute:
		x.Attributes = rejectAstralCharactersNested(x.Attributes, v.redact)
		return x
	case schema.ListNestedAttribute:
		x.NestedObject.Attributes = rejectAstralCharactersNested(x.NestedObject.Attributes, v.redact)
		return x
	case schema.SetNestedAttribute:
		x.NestedObject.Attributes = rejectAstralCharactersNested(x.NestedObject.Attributes, v.redact)
		return x
	case schema.MapNestedAttribute:
		x.Validators = append(slices.Clip(x.Validators), mapvalidator.KeysAre(v))
		x.NestedObject.Attributes = rejectAstralCharactersNested(x.NestedObject.Attributes, v.redact)
		return x
	}
	return a
}

// isUploadSource reports whether a string attribute is an upload source: a
// local path or URL the provider reads, identified by the validator every
// such attribute carries.
func isUploadSource(vs []validator.String) bool {
	return slices.ContainsFunc(vs, func(v validator.String) bool {
		switch v.(type) {
		case packageFileSourceValidator, noCloudStorageSourceValidator:
			return true
		}
		return false
	})
}

// isStringType reports whether a collection element type is a string, the
// framework's own or a custom string type.
func isStringType(t attr.Type) bool {
	_, ok := t.(basetypes.StringTypable)
	return ok
}
