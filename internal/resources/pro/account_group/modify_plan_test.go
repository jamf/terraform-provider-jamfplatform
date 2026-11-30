// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package account_group

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/proclassic"
)

// TestModifyPlanPrivilegeCheckWithUnknownBlocks pins that a wholly unknown
// privileges block defers the catalog check rather than failing the plan, and
// that a known Custom grid is still checked, with the warning it gave before
// when the catalog cannot be read.
func TestModifyPlanPrivilegeCheckWithUnknownBlocks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var schemaResp resource.SchemaResponse
	NewAccountGroupResource().Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", schemaResp.Diagnostics)
	}
	s := schemaResp.Schema
	privileges := path.Root("privileges")
	objects := privileges.AtName("jamf_pro_server_objects")
	grid := types.SetValueMust(types.StringType, []attr.Value{types.StringValue("Read Computers")})
	unknown := func(p path.Path) attr.Value {
		typ, diags := s.TypeAtPath(ctx, p)
		if diags.HasError() {
			t.Fatalf("type at %s: %v", p, diags)
		}
		v, err := typ.ValueFromTerraform(ctx, tftypes.NewValue(typ.TerraformType(ctx), tftypes.UnknownValue))
		if err != nil {
			t.Fatalf("unknown at %s: %v", p, err)
		}
		return v
	}

	cases := []struct {
		name      string
		set       types.String
		at        path.Path
		value     attr.Value
		wantCheck bool
	}{
		{name: "known custom grid", set: types.StringValue("Custom"), at: objects, value: grid, wantCheck: true},
		{name: "known preset grid", set: types.StringValue("Administrator"), at: objects, value: grid},
		{name: "unknown privileges", set: types.StringValue("Custom"), at: privileges, value: unknown(privileges)},
		{name: "unknown privilege set", set: types.StringUnknown(), at: objects, value: grid},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/auth/token" {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "test-token", "token_type": "Bearer", "expires_in": 3600})
					return
				}
				calls.Add(1)
				w.WriteHeader(http.StatusNotFound)
			}))
			t.Cleanup(server.Close)
			client := proclassic.New(jamfplatform.NewClient(server.URL, "test-id", "test-secret", jamfplatform.WithRetryPolicy(0, 0, 0)))

			objectType := s.Type().TerraformType(ctx).(tftypes.Object)
			nulls := make(map[string]tftypes.Value, len(objectType.AttributeTypes))
			for name, typ := range objectType.AttributeTypes {
				nulls[name] = tftypes.NewValue(typ, nil)
			}
			plan := tfsdk.State{Schema: s, Raw: tftypes.NewValue(objectType, nulls)}
			if diags := plan.SetAttribute(ctx, path.Root("privilege_set"), tc.set); diags.HasError() {
				t.Fatalf("setting privilege_set: %v", diags)
			}
			if diags := plan.SetAttribute(ctx, tc.at, tc.value); diags.HasError() {
				t.Fatalf("setting %s: %v", tc.at, diags)
			}

			req := resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: s, Raw: plan.Raw},
				Plan:   tfsdk.Plan{Schema: s, Raw: plan.Raw},
				State:  tfsdk.State{Schema: s, Raw: tftypes.NewValue(objectType, nil)},
			}
			resp := &resource.ModifyPlanResponse{Plan: req.Plan}
			(&AccountGroupResource{client: client}).ModifyPlan(ctx, req, resp)

			if resp.Diagnostics.HasError() {
				t.Fatalf("unexpected error: %v", resp.Diagnostics)
			}
			if got := calls.Load() > 0; got != tc.wantCheck {
				t.Errorf("catalog read = %v, want %v", got, tc.wantCheck)
			}
			warnings := resp.Diagnostics.Warnings()
			if !tc.wantCheck {
				if len(resp.Diagnostics) > 0 {
					t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
				}
				return
			}
			if len(warnings) != 1 || len(resp.Diagnostics) != 1 || warnings[0].Summary() != "Could not validate Jamf Pro privileges" {
				t.Fatalf("diagnostics = %v, want the one discovery warning", resp.Diagnostics)
			}
			if withPath, ok := warnings[0].(diag.DiagnosticWithPath); !ok || !withPath.Path().Equal(privileges) {
				t.Errorf("warning must be on privileges, got %v", warnings[0])
			}
		})
	}
}
