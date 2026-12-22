// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package mobile_device_app

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func ipaConfig(t *testing.T, values pvs) tfsdk.Config {
	t.Helper()
	s := ipaSchema(t)
	return tfsdk.Config{Schema: s, Raw: ipaRaw(t, s, values)}
}

func TestRequiredWithoutIPASource(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		own       types.String
		source    attr.Value
		wantError bool
	}{
		{"value set, no source", types.StringValue("1.0"), types.StringNull(), false},
		{"value missing, no source", types.StringNull(), types.StringNull(), true},
		{"value missing, source set", types.StringNull(), types.StringValue("/tmp/app.ipa"), false},
		{"value missing, source unknown", types.StringNull(), types.StringUnknown(), false},
		{"value unknown, no source", types.StringUnknown(), types.StringNull(), false},
		{"value unknown, source unknown", types.StringUnknown(), types.StringUnknown(), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := validator.StringRequest{
				Path:        generalVersionPath,
				ConfigValue: tc.own,
				Config:      ipaConfig(t, pvs{pv(ipaSourcePath, tc.source)}),
			}
			resp := &validator.StringResponse{}
			requiredWithoutIPASource{}.ValidateString(context.Background(), req, resp)

			errs := resp.Diagnostics.Errors()
			if tc.wantError != (len(errs) > 0) {
				t.Fatalf("errors = %v, want error: %v", errs, tc.wantError)
			}
			if tc.wantError {
				withPath, ok := errs[0].(diag.DiagnosticWithPath)
				if !ok || !withPath.Path().Equal(generalVersionPath) {
					t.Errorf("error = %v, want it on %s", errs[0], generalVersionPath)
				}
			}
		})
	}
}

func TestRequiredWithoutIPASource_Name(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		own       types.String
		source    attr.Value
		wantError bool
	}{
		{"name set, no source", types.StringValue("QA build"), types.StringNull(), false},
		{"name set, source set", types.StringValue("QA build"), types.StringValue("/tmp/app.ipa"), false},
		{"name missing, no source", types.StringNull(), types.StringNull(), true},
		{"name missing, source set", types.StringNull(), types.StringValue("/tmp/app.ipa"), false},
		{"name missing, source unknown", types.StringNull(), types.StringUnknown(), false},
		{"name unknown, source unknown", types.StringUnknown(), types.StringUnknown(), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := validator.StringRequest{
				Path:        generalNamePath,
				ConfigValue: tc.own,
				Config:      ipaConfig(t, pvs{pv(ipaSourcePath, tc.source)}),
			}
			resp := &validator.StringResponse{}
			requiredWithoutIPASource{}.ValidateString(context.Background(), req, resp)

			errs := resp.Diagnostics.Errors()
			if tc.wantError != (len(errs) > 0) {
				t.Fatalf("errors = %v, want error: %v", errs, tc.wantError)
			}
			if tc.wantError {
				withPath, ok := errs[0].(diag.DiagnosticWithPath)
				if !ok || !withPath.Path().Equal(generalNamePath) {
					t.Errorf("error = %v, want it on %s", errs[0], generalNamePath)
				}
			}
		})
	}
}

func TestHostExternallyConflictsWithIPASource(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		flag      types.Bool
		source    attr.Value
		wantError bool
	}{
		{"true with a source", types.BoolValue(true), types.StringValue("/tmp/app.ipa"), true},
		{"false with a source", types.BoolValue(false), types.StringValue("/tmp/app.ipa"), false},
		{"true without a source", types.BoolValue(true), types.StringNull(), false},
		{"true with an unknown source", types.BoolValue(true), types.StringUnknown(), false},
		{"unknown with a source", types.BoolUnknown(), types.StringValue("/tmp/app.ipa"), false},
		{"unset with a source", types.BoolNull(), types.StringValue("/tmp/app.ipa"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := validator.BoolRequest{
				Path:        path.Root("general").AtName("host_externally"),
				ConfigValue: tc.flag,
				Config:      ipaConfig(t, pvs{pv(ipaSourcePath, tc.source)}),
			}
			resp := &validator.BoolResponse{}
			hostExternallyConflictsWithIPASource{}.ValidateBool(context.Background(), req, resp)

			errs := resp.Diagnostics.Errors()
			if tc.wantError != (len(errs) > 0) {
				t.Fatalf("errors = %v, want error: %v", errs, tc.wantError)
			}
			if tc.wantError {
				withPath, ok := errs[0].(diag.DiagnosticWithPath)
				if !ok || !withPath.Path().Equal(ipaSourcePath) {
					t.Errorf("error = %v, want it on %s", errs[0], ipaSourcePath)
				}
			}
		})
	}
}
