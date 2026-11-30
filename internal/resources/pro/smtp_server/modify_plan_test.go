// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package smtp_server

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// smtpPlanRaw is an object of the resource's schema whose attributes are all
// null except values, keyed by attribute path.
func smtpPlanRaw(t *testing.T, s schema.Schema, values map[string]attr.Value) tftypes.Value {
	t.Helper()
	ctx := context.Background()
	objectType := s.Type().TerraformType(ctx).(tftypes.Object)
	nulls := make(map[string]tftypes.Value, len(objectType.AttributeTypes))
	for name, typ := range objectType.AttributeTypes {
		nulls[name] = tftypes.NewValue(typ, nil)
	}
	state := tfsdk.State{Schema: s, Raw: tftypes.NewValue(objectType, nulls)}
	for at, v := range values {
		p := path.Root(at)
		if block, leaf, nested := strings.Cut(at, "."); nested {
			p = path.Root(block).AtName(leaf)
		}
		if diags := state.SetAttribute(ctx, p, v); diags.HasError() {
			t.Fatalf("setting %s: %v", at, diags)
		}
	}
	return state.Raw
}

// TestModifyPlanEnabledPreflightWithUnknownBlocks pins the enable-time preflight
// on the plan: the known-values case gives the three errors it gave before it
// read the blocks one at a time, and a wholly unknown block defers only its own
// checks instead of failing the plan.
func TestModifyPlanEnabledPreflightWithUnknownBlocks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var schemaResp resource.SchemaResponse
	NewSmtpServerResource().Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", schemaResp.Diagnostics)
	}
	s := schemaResp.Schema
	unknown := func(name string) attr.Value {
		typ, diags := s.TypeAtPath(ctx, path.Root(name))
		if diags.HasError() {
			t.Fatalf("type: %v", diags)
		}
		v, err := typ.ValueFromTerraform(ctx, tftypes.NewValue(typ.TerraformType(ctx), tftypes.UnknownValue))
		if err != nil {
			t.Fatalf("unknown: %v", err)
		}
		return v
	}
	host := path.Root("connection_settings").AtName("host")
	email := path.Root("sender_settings").AtName("email_address")
	display := path.Root("sender_settings").AtName("display_name")
	empty := map[string]attr.Value{
		"enabled":                       types.BoolValue(true),
		"connection_settings.host":      types.StringValue(""),
		"sender_settings.email_address": types.StringValue(""),
		"sender_settings.display_name":  types.StringValue(""),
	}

	cases := []struct {
		name   string
		values map[string]attr.Value
		want   []path.Path
	}{
		{name: "known empty values", values: empty, want: []path.Path{host, email, display}},
		{
			name: "unknown sender_settings",
			values: map[string]attr.Value{
				"enabled":                  types.BoolValue(true),
				"connection_settings.host": types.StringValue(""),
				"sender_settings":          unknown("sender_settings"),
			},
			want: []path.Path{host},
		},
		{
			name: "unknown connection_settings",
			values: map[string]attr.Value{
				"enabled":                       types.BoolValue(true),
				"connection_settings":           unknown("connection_settings"),
				"sender_settings.email_address": types.StringValue(""),
				"sender_settings.display_name":  types.StringValue(""),
			},
			want: []path.Path{email, display},
		},
		{
			name: "unknown credentials block",
			values: map[string]attr.Value{
				"enabled":                       types.BoolValue(true),
				"basic_auth_credentials":        unknown("basic_auth_credentials"),
				"connection_settings.host":      types.StringValue(""),
				"sender_settings.email_address": types.StringValue(""),
				"sender_settings.display_name":  types.StringValue(""),
			},
			want: []path.Path{host, email, display},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw := smtpPlanRaw(t, s, tc.values)
			req := resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: s, Raw: raw},
				Plan:   tfsdk.Plan{Schema: s, Raw: raw},
				State:  tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)},
			}
			resp := &resource.ModifyPlanResponse{Plan: req.Plan}
			(&SmtpServerResource{}).ModifyPlan(ctx, req, resp)

			errs := resp.Diagnostics.Errors()
			if len(errs) != len(tc.want) || len(resp.Diagnostics) != len(errs) {
				t.Fatalf("diagnostics = %v, want one error on each of %v", resp.Diagnostics, tc.want)
			}
			for i, want := range tc.want {
				withPath, ok := errs[i].(diag.DiagnosticWithPath)
				if !ok || !withPath.Path().Equal(want) {
					t.Errorf("error %d must be on %s, got %v", i, want, errs[i])
				}
			}
		})
	}
}
