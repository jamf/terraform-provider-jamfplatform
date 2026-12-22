// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package automated_device_enrollment

import (
	"context"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func fixture(name string) string {
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		panic(err)
	}
	return string(b)
}

var (
	tokenSet       = tftypes.NewValue(tftypes.String, fixture("token.p7m"))
	tokenNull      = tftypes.NewValue(tftypes.String, nil)
	tokenUnknown   = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
	versionSet     = tftypes.NewValue(tftypes.Number, 2)
	versionNull    = tftypes.NewValue(tftypes.Number, nil)
	versionUnknown = tftypes.NewValue(tftypes.Number, tftypes.UnknownValue)
)

// tokenTestSchema returns the resource's real schema, so the tests exercise the
// validators the resource ships with.
func tokenTestSchema(t *testing.T) schema.Schema {
	t.Helper()
	var resp resource.SchemaResponse
	NewAutomatedDeviceEnrollmentResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	return resp.Schema
}

// tokenTestObject builds a whole-resource value with every attribute null
// except the server token pair.
func tokenTestObject(t *testing.T, s schema.Schema, token, version tftypes.Value) tftypes.Value {
	t.Helper()
	root := s.Type().TerraformType(context.Background()).(tftypes.Object)
	values := make(map[string]tftypes.Value, len(root.AttributeTypes))
	for name, typ := range root.AttributeTypes {
		values[name] = tftypes.NewValue(typ, nil)
	}
	values["name"] = tftypes.NewValue(tftypes.String, "ade")
	values["server_token"] = token
	values["server_token_wo_version"] = version
	return tftypes.NewValue(root, values)
}

// runTokenAttributeValidators runs the validators declared on server_token and
// server_token_wo_version against one configuration, the way config validation
// does.
func runTokenAttributeValidators(t *testing.T, token, version tftypes.Value) diag.Diagnostics {
	t.Helper()
	ctx := context.Background()
	s := tokenTestSchema(t)
	cfg := tfsdk.Config{Schema: s, Raw: tokenTestObject(t, s, token, version)}
	var diags diag.Diagnostics

	tokenPath := path.Root("server_token")
	var tokenValue types.String
	diags.Append(cfg.GetAttribute(ctx, tokenPath, &tokenValue)...)
	for _, v := range s.Attributes["server_token"].(schema.StringAttribute).Validators {
		resp := &validator.StringResponse{}
		v.ValidateString(ctx, validator.StringRequest{
			Path: tokenPath, PathExpression: tokenPath.Expression(), ConfigValue: tokenValue, Config: cfg,
		}, resp)
		diags.Append(resp.Diagnostics...)
	}

	versionPath := path.Root("server_token_wo_version")
	var versionValue types.Int64
	diags.Append(cfg.GetAttribute(ctx, versionPath, &versionValue)...)
	for _, v := range s.Attributes["server_token_wo_version"].(schema.Int64Attribute).Validators {
		resp := &validator.Int64Response{}
		v.ValidateInt64(ctx, validator.Int64Request{
			Path: versionPath, PathExpression: versionPath.Expression(), ConfigValue: versionValue, Config: cfg,
		}, resp)
		diags.Append(resp.Diagnostics...)
	}
	return diags
}

// errorPaths returns the attribute path of every error diagnostic.
func errorPaths(diags diag.Diagnostics) []string {
	var out []string
	for _, d := range diags.Errors() {
		if withPath, ok := d.(diag.DiagnosticWithPath); ok {
			out = append(out, withPath.Path().String())
			continue
		}
		out = append(out, "")
	}
	return out
}

// TestServerTokenPair_RequiredTogether pins the config-time rule: the token and
// its version are set together or not at all. The second half-pair is the
// "rotate without a token" case, a changed version with no token to send. An
// unknown companion defers, so the pair can come from a variable or another
// resource (STYLE_GUIDE §Config-time validators MUST defer on unknown values).
func TestServerTokenPair_RequiredTogether(t *testing.T) {
	for _, tc := range []struct {
		name     string
		token    tftypes.Value
		version  tftypes.Value
		wantPath string
	}{
		{"both set", tokenSet, versionSet, ""},
		{"both omitted keeps the stored token", tokenNull, versionNull, ""},
		{"token without its version", tokenSet, versionNull, "server_token"},
		{"version without a token", tokenNull, versionSet, "server_token_wo_version"},
		{"unknown token defers", tokenUnknown, versionSet, ""},
		{"unknown version defers", tokenSet, versionUnknown, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := errorPaths(runTokenAttributeValidators(t, tc.token, tc.version))
			if tc.wantPath == "" {
				if len(got) != 0 {
					t.Fatalf("want no error, got errors at %v", got)
				}
				return
			}
			if len(got) != 1 || got[0] != tc.wantPath {
				t.Fatalf("want one error at %q, got %v", tc.wantPath, got)
			}
		})
	}
}

// TestModifyPlan_RequiresServerTokenOnCreate pins that a create needs the token
// while an update, including the first plan after an import, accepts a
// configuration omitting both token attributes.
func TestModifyPlan_RequiresServerTokenOnCreate(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		token   tftypes.Value
		version tftypes.Value
		create  bool
		destroy bool
		wantErr bool
	}{
		{"create without a token is refused", tokenNull, versionNull, true, false, true},
		{"create with a token is accepted", tokenSet, versionSet, true, false, false},
		{"create with an unknown token defers", tokenUnknown, versionSet, true, false, false},
		{"update omitting both keeps the stored token", tokenNull, versionNull, false, false, false},
		{"update with a token is accepted", tokenSet, versionSet, false, false, false},
		{"destroy is left alone", tokenNull, versionNull, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := tokenTestSchema(t)
			obj := tokenTestObject(t, s, tc.token, tc.version)
			root := s.Type().TerraformType(ctx)
			req := resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: s, Raw: obj},
				Plan:   tfsdk.Plan{Schema: s, Raw: obj},
				State:  tfsdk.State{Schema: s, Raw: obj},
			}
			if tc.create {
				req.State.Raw = tftypes.NewValue(root, nil)
			}
			if tc.destroy {
				req.Plan.Raw = tftypes.NewValue(root, nil)
			}
			resp := &resource.ModifyPlanResponse{Plan: req.Plan}
			(&AutomatedDeviceEnrollmentResource{}).ModifyPlan(ctx, req, resp)

			got := errorPaths(resp.Diagnostics)
			if !tc.wantErr {
				if len(got) != 0 {
					t.Fatalf("want no error, got %v", resp.Diagnostics)
				}
				return
			}
			if len(got) != 1 || got[0] != "server_token" {
				t.Fatalf("want one error at server_token, got %v", resp.Diagnostics)
			}
		})
	}
}
