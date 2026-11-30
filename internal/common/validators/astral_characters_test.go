// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package validators

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	astralSample     = "deploy 😀 now"
	astralSampleCode = "U+1F600"
)

func TestNoAstralCharacters(t *testing.T) {
	cases := []struct {
		name     string
		value    types.String
		wantCode string
	}{
		{"ascii", types.StringValue("#!/bin/sh\necho hi\n"), ""},
		{"two-byte latin", types.StringValue("Café Préférences"), ""},
		{"three-byte CJK", types.StringValue("中文部门"), ""},
		{"replacement character itself", types.StringValue("x�"), ""},
		{"last BMP code point", types.StringValue("x￿"), ""},
		{"empty", types.StringValue(""), ""},
		{"emoji", types.StringValue(astralSample), astralSampleCode},
		{"supplementary CJK", types.StringValue("名前𠀀"), "U+20000"},
		{"first of several is named", types.StringValue("a😀b𠀀"), astralSampleCode},
		{"null defers to server", types.StringNull(), ""},
		{"unknown defers to apply", types.StringUnknown(), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diags := validateString(NoAstralCharacters(), tc.value)
			if got, want := diags.HasError(), tc.wantCode != ""; got != want {
				t.Fatalf("error = %v, want %v: %v", got, want, diags)
			}
			if tc.wantCode == "" {
				return
			}
			if !strings.Contains(diags[0].Detail(), tc.wantCode) {
				t.Errorf("detail %q does not name %s", diags[0].Detail(), tc.wantCode)
			}
			if !strings.Contains(diags[0].Detail(), "�") {
				t.Errorf("detail %q does not say what Jamf Pro stores instead", diags[0].Detail())
			}
		})
	}
}

func TestNoAstralCharacters_RedactedLeavesCharacterOut(t *testing.T) {
	diags := validateString(astralCharactersValidator{redact: true}, types.StringValue(astralSample))
	if !diags.HasError() {
		t.Fatal("redacted validator accepted an emoji")
	}
	if d := diags[0].Detail(); strings.Contains(d, astralSampleCode) || strings.Contains(d, "😀") {
		t.Errorf("redacted detail discloses the character: %q", d)
	}
	if got, want := diags[0].Summary(), validateString(NoAstralCharacters(), types.StringValue(astralSample))[0].Summary(); got != want {
		t.Errorf("summary = %q, want the unredacted summary %q", got, want)
	}
}

func TestRejectAstralCharacters_StringAttributes(t *testing.T) {
	in := map[string]schema.Attribute{
		"name":        schema.StringAttribute{Required: true, Validators: []validator.String{stringvalidator.LengthAtLeast(1)}},
		"notes":       schema.StringAttribute{Optional: true, Computed: true},
		"id":          schema.StringAttribute{Computed: true},
		"password":    schema.StringAttribute{Optional: true, Sensitive: true},
		"password_wo": schema.StringAttribute{Optional: true, WriteOnly: true},
		"file_source": schema.StringAttribute{Optional: true, Validators: []validator.String{NoCloudStorageSource()}},
		"pkg_source":  schema.StringAttribute{Optional: true, Validators: []validator.String{PackageFileSource()}},
	}
	out := RejectAstralCharacters(in)
	cases := []struct {
		attr         string
		wantReject   bool
		wantRedacted bool
	}{
		{"name", true, false},
		{"notes", true, false},
		{"id", false, false},
		{"password", true, true},
		{"password_wo", true, true},
		{"file_source", false, false},
		{"pkg_source", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.attr, func(t *testing.T) {
			diags := validateStrings(out[tc.attr].(schema.StringAttribute).Validators, astralSample)
			assertAstralOutcome(t, diags, tc.wantReject, tc.wantRedacted)
		})
	}
	name := out["name"].(schema.StringAttribute)
	if len(name.Validators) != 2 || !validateStrings(name.Validators[:1], "").HasError() {
		t.Errorf("existing validator not kept first: %v", name.Validators)
	}
	if len(in["name"].(schema.StringAttribute).Validators) != 1 {
		t.Error("input attribute was modified")
	}
}

func TestRejectAstralCharacters_TimeoutsOnlyAtRoot(t *testing.T) {
	timeouts := schema.SingleNestedAttribute{Optional: true, Attributes: map[string]schema.Attribute{
		"create": schema.StringAttribute{Optional: true},
	}}
	out := RejectAstralCharacters(map[string]schema.Attribute{
		"timeouts": timeouts,
		"general":  schema.SingleNestedAttribute{Optional: true, Attributes: map[string]schema.Attribute{"timeouts": timeouts}},
	})
	root := out["timeouts"].(schema.SingleNestedAttribute).Attributes["create"].(schema.StringAttribute)
	if len(root.Validators) != 0 {
		t.Errorf("root timeouts got validators: %v", root.Validators)
	}
	nested := out["general"].(schema.SingleNestedAttribute).Attributes["timeouts"].(schema.SingleNestedAttribute).Attributes["create"].(schema.StringAttribute)
	assertAstralOutcome(t, validateStrings(nested.Validators, astralSample), true, false)
}

func TestRejectAstralCharacters_Collections(t *testing.T) {
	out := RejectAstralCharacters(map[string]schema.Attribute{
		"names":    schema.ListAttribute{Optional: true, ElementType: types.StringType},
		"tags":     schema.SetAttribute{Required: true, ElementType: types.StringType},
		"ids":      schema.SetAttribute{Optional: true, ElementType: types.Int64Type},
		"labels":   schema.MapAttribute{Optional: true, ElementType: types.StringType},
		"counts":   schema.MapAttribute{Optional: true, ElementType: types.Int64Type},
		"computed": schema.ListAttribute{Computed: true, ElementType: types.StringType},
	})
	ctx := context.Background()
	t.Run("list elements", func(t *testing.T) {
		resp := &validator.ListResponse{}
		for _, v := range out["names"].(schema.ListAttribute).Validators {
			v.ValidateList(ctx, validator.ListRequest{Path: path.Root("names"), ConfigValue: types.ListValueMust(types.StringType, []attr.Value{types.StringValue("ok"), types.StringValue(astralSample)})}, resp)
		}
		assertAstralOutcome(t, resp.Diagnostics, true, false)
	})
	t.Run("set elements", func(t *testing.T) {
		resp := &validator.SetResponse{}
		for _, v := range out["tags"].(schema.SetAttribute).Validators {
			v.ValidateSet(ctx, validator.SetRequest{Path: path.Root("tags"), ConfigValue: types.SetValueMust(types.StringType, []attr.Value{types.StringValue(astralSample)})}, resp)
		}
		assertAstralOutcome(t, resp.Diagnostics, true, false)
	})
	t.Run("set of int64 untouched", func(t *testing.T) {
		if n := len(out["ids"].(schema.SetAttribute).Validators); n != 0 {
			t.Errorf("got %d validators", n)
		}
	})
	t.Run("computed-only list untouched", func(t *testing.T) {
		if n := len(out["computed"].(schema.ListAttribute).Validators); n != 0 {
			t.Errorf("got %d validators", n)
		}
	})
	t.Run("map values", func(t *testing.T) {
		resp := &validator.MapResponse{}
		for _, v := range out["labels"].(schema.MapAttribute).Validators {
			v.ValidateMap(ctx, validator.MapRequest{Path: path.Root("labels"), ConfigValue: types.MapValueMust(types.StringType, map[string]attr.Value{"k": types.StringValue(astralSample)})}, resp)
		}
		assertAstralOutcome(t, resp.Diagnostics, true, false)
	})
	t.Run("map keys", func(t *testing.T) {
		resp := &validator.MapResponse{}
		for _, v := range out["counts"].(schema.MapAttribute).Validators {
			v.ValidateMap(ctx, validator.MapRequest{Path: path.Root("counts"), ConfigValue: types.MapValueMust(types.Int64Type, map[string]attr.Value{astralSample: types.Int64Value(1)})}, resp)
		}
		assertAstralOutcome(t, resp.Diagnostics, true, false)
	})
	t.Run("unknown list defers", func(t *testing.T) {
		resp := &validator.ListResponse{}
		for _, v := range out["names"].(schema.ListAttribute).Validators {
			v.ValidateList(ctx, validator.ListRequest{Path: path.Root("names"), ConfigValue: types.ListUnknown(types.StringType)}, resp)
		}
		if resp.Diagnostics.HasError() {
			t.Errorf("unknown list rejected: %v", resp.Diagnostics)
		}
	})
}

func TestRejectAstralCharacters_NestedAttributes(t *testing.T) {
	shared := map[string]schema.Attribute{"value": schema.StringAttribute{Optional: true}}
	in := map[string]schema.Attribute{
		"general": schema.SingleNestedAttribute{Optional: true, Attributes: shared},
		"rows":    schema.ListNestedAttribute{Optional: true, NestedObject: schema.NestedAttributeObject{Attributes: shared}},
		"members": schema.SetNestedAttribute{Optional: true, NestedObject: schema.NestedAttributeObject{Attributes: shared}},
		"times":   schema.MapNestedAttribute{Optional: true, NestedObject: schema.NestedAttributeObject{Attributes: shared}},
		"creds":   schema.SingleNestedAttribute{Optional: true, Sensitive: true, Attributes: shared},
		"echo":    schema.SingleNestedAttribute{Computed: true, Attributes: shared},
	}
	out := RejectAstralCharacters(in)
	nestedValue := func(name string) schema.StringAttribute {
		switch x := out[name].(type) {
		case schema.SingleNestedAttribute:
			return x.Attributes["value"].(schema.StringAttribute)
		case schema.ListNestedAttribute:
			return x.NestedObject.Attributes["value"].(schema.StringAttribute)
		case schema.SetNestedAttribute:
			return x.NestedObject.Attributes["value"].(schema.StringAttribute)
		case schema.MapNestedAttribute:
			return x.NestedObject.Attributes["value"].(schema.StringAttribute)
		}
		t.Fatalf("%s: unexpected type %T", name, out[name])
		return schema.StringAttribute{}
	}
	cases := []struct {
		attr         string
		wantReject   bool
		wantRedacted bool
	}{
		{"general", true, false},
		{"rows", true, false},
		{"members", true, false},
		{"times", true, false},
		{"creds", true, true},
		{"echo", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.attr, func(t *testing.T) {
			assertAstralOutcome(t, validateStrings(nestedValue(tc.attr).Validators, astralSample), tc.wantReject, tc.wantRedacted)
		})
	}
	t.Run("map nested keys", func(t *testing.T) {
		resp := &validator.MapResponse{}
		elem := types.ObjectValueMust(map[string]attr.Type{"value": types.StringType}, map[string]attr.Value{"value": types.StringValue("ok")})
		for _, v := range out["times"].(schema.MapNestedAttribute).Validators {
			v.ValidateMap(context.Background(), validator.MapRequest{Path: path.Root("times"), ConfigValue: types.MapValueMust(elem.Type(context.Background()), map[string]attr.Value{astralSample: elem})}, resp)
		}
		assertAstralOutcome(t, resp.Diagnostics, true, false)
	})
	t.Run("shared nested map not modified", func(t *testing.T) {
		if n := len(shared["value"].(schema.StringAttribute).Validators); n != 0 {
			t.Errorf("shared attribute map gained %d validators", n)
		}
	})
}

func validateString(v validator.String, value types.String) diag.Diagnostics {
	resp := &validator.StringResponse{}
	v.ValidateString(context.Background(), validator.StringRequest{Path: path.Root("x"), ConfigValue: value}, resp)
	return resp.Diagnostics
}

func validateStrings(vs []validator.String, value string) diag.Diagnostics {
	var diags diag.Diagnostics
	for _, v := range vs {
		diags.Append(validateString(v, types.StringValue(value))...)
	}
	return diags
}

// assertAstralOutcome checks that diags hold the astral rejection when one is
// wanted, and that its detail names the character only when not redacted.
func assertAstralOutcome(t *testing.T, diags diag.Diagnostics, wantReject, wantRedacted bool) {
	t.Helper()
	if !wantReject {
		if diags.HasError() {
			t.Errorf("rejected: %v", diags)
		}
		return
	}
	if len(diags) != 1 || !diags.HasError() {
		t.Fatalf("want one astral error, got %v", diags)
	}
	if named := strings.Contains(diags[0].Detail(), astralSampleCode); named == wantRedacted {
		t.Errorf("redacted = %v, but detail is %q", wantRedacted, diags[0].Detail())
	}
}
