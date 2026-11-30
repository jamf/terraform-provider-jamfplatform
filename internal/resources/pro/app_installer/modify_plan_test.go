// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package app_installer

import (
	"context"
	"maps"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"

	"github.com/jamf/terraform-provider-jamfplatform/internal/providerdata"
)

// TestModifyPlanTitleCheckWithUnknownBlocks pins that a wholly unknown settings
// block never fails the plan, and that the catalog check on a known
// app_title_name still runs beside one with the diagnostics it gave before.
func TestModifyPlanTitleCheckWithUnknownBlocks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var schemaResp resource.SchemaResponse
	NewAppInstallerResource().Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", schemaResp.Diagnostics)
	}
	s := schemaResp.Schema
	titlePath := path.Root("app_title_name")

	cases := []struct {
		name      string
		title     attr.Value
		unknown   string
		wantError bool
	}{
		{name: "known title found", title: types.StringValue("Adobe Lightroom Classic")},
		{name: "known title missing", title: types.StringValue("No Such App"), wantError: true},
		{name: "missing title beside unknown notification_settings", title: types.StringValue("No Such App"), unknown: "notification_settings", wantError: true},
		{name: "found title beside unknown self_service_settings", title: types.StringValue("Adobe Lightroom Classic"), unknown: "self_service_settings"},
		{name: "unknown title", title: types.StringUnknown(), unknown: "self_service_settings"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			objectType := s.Type().TerraformType(ctx).(tftypes.Object)
			nulls := make(map[string]tftypes.Value, len(objectType.AttributeTypes))
			for name, typ := range objectType.AttributeTypes {
				nulls[name] = tftypes.NewValue(typ, nil)
			}
			plan := tfsdk.State{Schema: s, Raw: tftypes.NewValue(objectType, nulls)}
			if diags := plan.SetAttribute(ctx, titlePath, tc.title); diags.HasError() {
				t.Fatalf("setting title: %v", diags)
			}
			if tc.unknown != "" {
				var current map[string]tftypes.Value
				if err := plan.Raw.As(&current); err != nil {
					t.Fatalf("reading plan: %v", err)
				}
				copied := make(map[string]tftypes.Value, len(current))
				maps.Copy(copied, current)
				copied[tc.unknown] = tftypes.NewValue(objectType.AttributeTypes[tc.unknown], tftypes.UnknownValue)
				plan.Raw = tftypes.NewValue(objectType, copied)
			}

			titles := providerdata.ConfigureAppTitleCatalog(providerdata.New(jamfplatform.NewClient("https://tenant.example", "id", "secret")), func(context.Context, *pro.Client) ([]pro.AppTitle, error) {
				return []pro.AppTitle{{ID: "027", TitleName: "Adobe Lightroom Classic"}}, nil
			})
			req := resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: s, Raw: plan.Raw},
				Plan:   tfsdk.Plan{Schema: s, Raw: plan.Raw},
				State:  tfsdk.State{Schema: s, Raw: tftypes.NewValue(objectType, nil)},
			}
			resp := &resource.ModifyPlanResponse{Plan: req.Plan}
			(&AppInstallerResource{titles: titles}).ModifyPlan(ctx, req, resp)

			errs := resp.Diagnostics.Errors()
			if !tc.wantError {
				if len(resp.Diagnostics) > 0 {
					t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
				}
				return
			}
			if len(errs) != 1 || len(resp.Diagnostics) != 1 {
				t.Fatalf("diagnostics = %v, want one error on app_title_name", resp.Diagnostics)
			}
			if withPath, ok := errs[0].(diag.DiagnosticWithPath); !ok || !withPath.Path().Equal(titlePath) {
				t.Errorf("error must be on app_title_name, got %v", errs[0])
			}
		})
	}
}
