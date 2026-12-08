// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package cloud_identity_provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"
)

// TestModifyPlanKeystoreCheckWithUnknownBlocks pins that a wholly unknown block
// never fails the plan, that the keystore check still runs beside an unknown
// sibling block with the diagnostics it gave before, and that it is skipped
// when the block holding the keystore is unknown.
func TestModifyPlanKeystoreCheckWithUnknownBlocks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var schemaResp resource.SchemaResponse
	NewCloudIdentityProviderResource().Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", schemaResp.Diagnostics)
	}
	s := schemaResp.Schema
	keystore := path.Root("google").AtName("server").AtName("keystore")
	known := map[string]attr.Value{
		"provider_name": types.StringValue(providerGoogle),
		"file":          types.StringValue("cDEyIGJ5dGVz"),
		"password":      types.StringValue("secret"),
	}
	paths := map[string]path.Path{
		"provider_name": path.Root("provider_name"),
		"file":          keystore.AtName("file"),
		"password":      keystore.AtName("password"),
	}

	cases := []struct {
		name       string
		unknown    []path.Path
		verifyFail bool
		wantCalls  int64
		wantWarn   bool
	}{
		{name: "known keystore verified", wantCalls: 1},
		{name: "known keystore refused", verifyFail: true, wantCalls: 1, wantWarn: true},
		{name: "unknown entra_id beside a known keystore", unknown: []path.Path{path.Root("entra_id")}, verifyFail: true, wantCalls: 1, wantWarn: true},
		{name: "unknown google.mappings beside a known keystore", unknown: []path.Path{path.Root("google").AtName("mappings")}, wantCalls: 1},
		{name: "unknown google", unknown: []path.Path{path.Root("google")}},
		{name: "unknown google.server", unknown: []path.Path{path.Root("google").AtName("server")}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/auth/token" {
					_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "test-token", "token_type": "Bearer", "expires_in": 3600})
					return
				}
				calls.Add(1)
				if tc.verifyFail {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{"httpStatus": 400, "errors": []any{}})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"type": "PKCS12"})
			}))
			t.Cleanup(server.Close)
			client := pro.New(jamfplatform.NewClient(server.URL, "test-id", "test-secret", jamfplatform.WithRetryPolicy(0, 0, 0)))

			objectType := s.Type().TerraformType(ctx).(tftypes.Object)
			nulls := make(map[string]tftypes.Value, len(objectType.AttributeTypes))
			for name, typ := range objectType.AttributeTypes {
				nulls[name] = tftypes.NewValue(typ, nil)
			}
			config := tfsdk.State{Schema: s, Raw: tftypes.NewValue(objectType, nulls)}
			for key, v := range known {
				if diags := config.SetAttribute(ctx, paths[key], v); diags.HasError() {
					t.Fatalf("setting %s: %v", key, diags)
				}
			}
			for _, p := range tc.unknown {
				typ, diags := s.TypeAtPath(ctx, p)
				if diags.HasError() {
					t.Fatalf("type at %s: %v", p, diags)
				}
				v, err := typ.ValueFromTerraform(ctx, tftypes.NewValue(typ.TerraformType(ctx), tftypes.UnknownValue))
				if err != nil {
					t.Fatalf("unknown at %s: %v", p, err)
				}
				if diags := config.SetAttribute(ctx, p, v); diags.HasError() {
					t.Fatalf("setting %s unknown: %v", p, diags)
				}
			}

			req := resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: s, Raw: config.Raw},
				Plan:   tfsdk.Plan{Schema: s, Raw: config.Raw},
				State:  tfsdk.State{Schema: s, Raw: tftypes.NewValue(objectType, nil)},
			}
			resp := &resource.ModifyPlanResponse{Plan: req.Plan}
			(&CloudIdentityProviderResource{client: client}).ModifyPlan(ctx, req, resp)

			if resp.Diagnostics.HasError() {
				t.Fatalf("unexpected error: %v", resp.Diagnostics)
			}
			if got := calls.Load(); got != tc.wantCalls {
				t.Errorf("verify calls = %d, want %d", got, tc.wantCalls)
			}
			warnings := resp.Diagnostics.Warnings()
			if tc.wantWarn != (len(warnings) == 1) || len(resp.Diagnostics) != len(warnings) {
				t.Fatalf("diagnostics = %v, want warning %v", resp.Diagnostics, tc.wantWarn)
			}
			if tc.wantWarn && warnings[0].Summary() != "Could not verify Google keystore" {
				t.Errorf("warning = %q, want the keystore warning", warnings[0].Summary())
			}
		})
	}
}
