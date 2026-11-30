// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package enrollment_customization

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/files"
)

// customizationSchema is the resource's real schema.
func customizationSchema(t *testing.T) schema.Schema {
	t.Helper()
	var resp resource.SchemaResponse
	NewEnrollmentCustomizationResource().(*EnrollmentCustomizationResource).Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	return resp.Schema
}

// customizationWithPane is iconPlanTestModel with a text pane, so a test can
// tell whether the icon step leaves the panes exactly as they were.
func customizationWithPane(iconSource, iconHash, iconURL string) EnrollmentCustomizationResourceModel {
	m := iconPlanTestModel("7", iconSource, iconHash, iconURL)
	m.TextPanes = []textPaneModel{{
		ID:                 types.StringValue("11"),
		DisplayName:        types.StringValue("Welcome"),
		Rank:               types.Int64Value(1),
		Title:              types.StringValue("Welcome"),
		Body:               types.StringValue("Hello"),
		Subtext:            types.StringNull(),
		PreviousButtonText: types.StringValue("Back"),
		NextButtonText:     types.StringValue("Next"),
	}}
	return m
}

// customizationRaw encodes a model against the schema.
func customizationRaw(t *testing.T, s schema.Schema, m *EnrollmentCustomizationResourceModel) tftypes.Value {
	t.Helper()
	state := tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)}
	if diags := state.Set(context.Background(), m); diags.HasError() {
		t.Fatalf("encoding model: %v", diags)
	}
	return state.Raw
}

// runCustomizationModifyPlan runs ModifyPlan with resp.Plan pre-populated from
// the plan, the way the framework does.
func runCustomizationModifyPlan(s schema.Schema, stateRaw, planRaw tftypes.Value) *resource.ModifyPlanResponse {
	req := resource.ModifyPlanRequest{
		Plan:  tfsdk.Plan{Schema: s, Raw: planRaw},
		State: tfsdk.State{Schema: s, Raw: stateRaw},
	}
	resp := &resource.ModifyPlanResponse{Plan: req.Plan}
	(&EnrollmentCustomizationResource{}).ModifyPlan(context.Background(), req, resp)
	return resp
}

// TestModifyPlanIconKnownValuesUnchanged pins the whole planned value on a fully
// known plan: an icon change makes exactly icon_source_hash and
// branding_settings.icon_url unknown, and no change leaves the plan as it was.
// It was written against the whole-model decode and passes unchanged on the
// targeted reads that replaced it.
func TestModifyPlanIconKnownValuesUnchanged(t *testing.T) {
	t.Parallel()
	s := customizationSchema(t)
	const iconURL = "https://tenant.example/api/v2/enrollment-customizations/images/3"
	source := writeIconFile(t, "icon.png", "new bytes")
	oldHash := files.ComputeContentSHA256([]byte("old bytes"))
	newHash := files.ComputeContentSHA256([]byte("new bytes"))

	cases := []struct {
		name       string
		state      EnrollmentCustomizationResourceModel
		plan       EnrollmentCustomizationResourceModel
		wantUpload bool
	}{
		{
			name:       "changed local bytes",
			state:      customizationWithPane(source, oldHash, iconURL),
			plan:       customizationWithPane(source, oldHash, iconURL),
			wantUpload: true,
		},
		{
			name:  "unchanged local bytes",
			state: customizationWithPane(source, newHash, iconURL),
			plan:  customizationWithPane(source, newHash, iconURL),
		},
		{
			name:       "re-pointed URL",
			state:      customizationWithPane("https://cdn.example/a.png", oldHash, iconURL),
			plan:       customizationWithPane("https://cdn.example/b.png", oldHash, iconURL),
			wantUpload: true,
		},
		{
			name:  "no icon source",
			state: customizationWithPane("", "", iconURL),
			plan:  customizationWithPane("", "", iconURL),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			want := tc.plan
			if tc.wantUpload {
				want.IconSourceHash = types.StringUnknown()
				want.BrandingSettings.IconURL = types.StringUnknown()
			}
			resp := runCustomizationModifyPlan(s, customizationRaw(t, s, &tc.state), customizationRaw(t, s, &tc.plan))
			if len(resp.Diagnostics) > 0 {
				t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
			}
			if wantRaw := customizationRaw(t, s, &want); !resp.Plan.Raw.Equal(wantRaw) {
				t.Fatalf("planned value changed:\n got: %s\nwant: %s", resp.Plan.Raw, wantRaw)
			}
		})
	}
}

// TestModifyPlanUnknownBlocks pins that a wholly unknown block or pane list
// never fails the plan, that an icon change beside one still plans the upload,
// and that an unknown branding_settings is left wholly unknown rather than
// rebuilt around icon_url.
func TestModifyPlanUnknownBlocks(t *testing.T) {
	t.Parallel()
	s := customizationSchema(t)
	const iconURL = "https://tenant.example/api/v2/enrollment-customizations/images/3"
	source := writeIconFile(t, "icon.png", "new bytes")
	oldHash := files.ComputeContentSHA256([]byte("old bytes"))
	brandingPath := path.Root("branding_settings")

	for _, unknown := range []string{"branding_settings", "text_panes", "ldap_panes", "sso_panes"} {
		t.Run(unknown, func(t *testing.T) {
			t.Parallel()
			stateModel := customizationWithPane(source, oldHash, iconURL)
			planModel := customizationWithPane(source, oldHash, iconURL)
			planState := tfsdk.State{Schema: s, Raw: customizationRaw(t, s, &planModel)}
			typ, diags := s.TypeAtPath(context.Background(), path.Root(unknown))
			if diags.HasError() {
				t.Fatalf("type: %v", diags)
			}
			value, err := typ.ValueFromTerraform(context.Background(), tftypes.NewValue(typ.TerraformType(context.Background()), tftypes.UnknownValue))
			if err != nil {
				t.Fatalf("unknown value: %v", err)
			}
			if diags := planState.SetAttribute(context.Background(), path.Root(unknown), value); diags.HasError() {
				t.Fatalf("setting %s unknown: %v", unknown, diags)
			}

			resp := runCustomizationModifyPlan(s, customizationRaw(t, s, &stateModel), planState.Raw)
			if resp.Diagnostics.HasError() {
				t.Fatalf("unexpected error: %v", resp.Diagnostics)
			}
			var hash types.String
			if diags := resp.Plan.GetAttribute(context.Background(), path.Root("icon_source_hash"), &hash); diags.HasError() {
				t.Fatalf("reading hash: %v", diags)
			}
			if !hash.IsUnknown() {
				t.Errorf("icon_source_hash = %v, want unknown for a changed icon", hash)
			}
			var branding types.Object
			if diags := resp.Plan.GetAttribute(context.Background(), brandingPath, &branding); diags.HasError() {
				t.Fatalf("reading branding_settings: %v", diags)
			}
			if unknown == "branding_settings" && !branding.IsUnknown() {
				t.Errorf("branding_settings = %v, want it left wholly unknown", branding)
			}
			if unknown != "branding_settings" {
				var url types.String
				if diags := resp.Plan.GetAttribute(context.Background(), brandingPath.AtName("icon_url"), &url); diags.HasError() {
					t.Fatalf("reading icon_url: %v", diags)
				}
				if !url.IsUnknown() {
					t.Errorf("icon_url = %v, want unknown for a changed icon", url)
				}
			}
		})
	}
}
