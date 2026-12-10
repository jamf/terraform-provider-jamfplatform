// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestAppCatalogValidationEnabled(t *testing.T) {
	tests := []struct {
		name     string
		attr     types.Bool
		env      *string
		want     bool
		wantWarn bool
	}{
		{name: "on by default", attr: types.BoolNull(), want: true},
		{name: "attribute true", attr: types.BoolValue(true), want: true},
		{name: "attribute false", attr: types.BoolValue(false), want: false},
		{name: "unknown attribute falls through to the environment", attr: types.BoolUnknown(), env: new("false"), want: false},
		{name: "environment false", attr: types.BoolNull(), env: new("false"), want: false},
		{name: "environment 0", attr: types.BoolNull(), env: new("0"), want: false},
		{name: "environment true", attr: types.BoolNull(), env: new("true"), want: true},
		{name: "environment whitespace tolerated", attr: types.BoolNull(), env: new("  false  "), want: false},
		{name: "unparseable environment value turns the check off with a warning", attr: types.BoolNull(), env: new("no thanks"), want: false, wantWarn: true},
		{name: "environment off is unparseable and turns the check off", attr: types.BoolNull(), env: new("off"), want: false, wantWarn: true},
		{name: "empty environment value is the default", attr: types.BoolNull(), env: new(""), want: true},
		{name: "blank environment value is the default", attr: types.BoolNull(), env: new("   "), want: true},
		{name: "attribute true overrides environment false", attr: types.BoolValue(true), env: new("false"), want: true},
		{name: "attribute false overrides environment true", attr: types.BoolValue(false), env: new("true"), want: false},
		{name: "attribute set suppresses the environment warning", attr: types.BoolValue(false), env: new("no thanks"), want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envValidateAppCatalog, "")
			if tc.env != nil {
				t.Setenv(envValidateAppCatalog, *tc.env)
			} else {
				_ = os.Unsetenv(envValidateAppCatalog)
			}
			got, warn := appCatalogValidationEnabled(tc.attr)
			if got != tc.want {
				t.Fatalf("appCatalogValidationEnabled() = %v, want %v", got, tc.want)
			}
			if (warn != "") != tc.wantWarn {
				t.Fatalf("warning = %q, want warning: %v", warn, tc.wantWarn)
			}
			if tc.wantWarn && (!strings.Contains(warn, *tc.env) || !strings.Contains(warn, envValidateAppCatalog)) {
				t.Fatalf("warning %q must name the variable and the offending value", warn)
			}
		})
	}
}
