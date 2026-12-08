// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package mobile_device_prestage_enrollment

import (
	"context"
	"maps"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// prestageSchema is the resource's real schema.
func prestageSchema(t *testing.T) schema.Schema {
	t.Helper()
	var resp resource.SchemaResponse
	NewMobileDevicePrestageEnrollmentResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	return resp.Schema
}

// prestageRaw is an object whose attributes are all null except values.
func prestageRaw(t *testing.T, s schema.Schema, values map[string]attr.Value) tftypes.Value {
	t.Helper()
	ctx := context.Background()
	objectType := s.Type().TerraformType(ctx).(tftypes.Object)
	nulls := make(map[string]tftypes.Value, len(objectType.AttributeTypes))
	for name, typ := range objectType.AttributeTypes {
		nulls[name] = tftypes.NewValue(typ, nil)
	}
	state := tfsdk.State{Schema: s, Raw: tftypes.NewValue(objectType, nulls)}
	for name, v := range values {
		if diags := state.SetAttribute(ctx, path.Root(name), v); diags.HasError() {
			t.Fatalf("setting %s: %v", name, diags)
		}
	}
	return state.Raw
}

// unknownAt is a wholly unknown value for the attribute name.
func unknownAt(t *testing.T, s schema.Schema, name string) attr.Value {
	t.Helper()
	ctx := context.Background()
	typ, diags := s.TypeAtPath(ctx, path.Root(name))
	if diags.HasError() {
		t.Fatalf("type at %s: %v", name, diags)
	}
	v, err := typ.ValueFromTerraform(ctx, tftypes.NewValue(typ.TerraformType(ctx), tftypes.UnknownValue))
	if err != nil {
		t.Fatalf("unknown at %s: %v", name, err)
	}
	return v
}

// runPrestageModifyPlan runs ModifyPlan with resp.Plan pre-populated from the
// plan, the way the framework does.
func runPrestageModifyPlan(s schema.Schema, stateRaw, planRaw tftypes.Value) *resource.ModifyPlanResponse {
	req := resource.ModifyPlanRequest{
		Config: tfsdk.Config{Schema: s, Raw: planRaw},
		Plan:   tfsdk.Plan{Schema: s, Raw: planRaw},
		State:  tfsdk.State{Schema: s, Raw: stateRaw},
	}
	resp := &resource.ModifyPlanResponse{Plan: req.Plan}
	(&MobileDevicePrestageEnrollmentResource{}).ModifyPlan(context.Background(), req, resp)
	return resp
}

// TestModifyPlanServerArbitratedKnownValuesUnchanged pins the whole planned
// value on fully known plans: both shared-iPad storage modes true plans both
// unknown, an update against a sub-floor storage quota plans the quota unknown,
// and an unchanged update is left alone. It was written against the
// whole-model decode and passes unchanged on the targeted reads that replaced
// it.
func TestModifyPlanServerArbitratedKnownValuesUnchanged(t *testing.T) {
	t.Parallel()
	s := prestageSchema(t)
	null := tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)
	base := map[string]attr.Value{
		"id":                           types.StringValue("3"),
		"display_name":                 types.StringValue("known values"),
		"use_storage_quota_size":       types.BoolValue(false),
		"temporary_session_only":       types.BoolValue(false),
		"storage_quota_size_megabytes": types.Int64Value(0),
	}
	with := func(changes map[string]attr.Value) map[string]attr.Value {
		out := map[string]attr.Value{}
		maps.Copy(out, base)
		maps.Copy(out, changes)
		return out
	}

	cases := []struct {
		name  string
		state tftypes.Value
		plan  map[string]attr.Value
		want  map[string]attr.Value
	}{
		{
			name:  "create with both storage modes true",
			state: null,
			plan:  with(map[string]attr.Value{"use_storage_quota_size": types.BoolValue(true), "temporary_session_only": types.BoolValue(true)}),
			want:  with(map[string]attr.Value{"use_storage_quota_size": types.BoolUnknown(), "temporary_session_only": types.BoolUnknown()}),
		},
		{
			name:  "update against a sub-floor quota",
			state: prestageRaw(t, s, base),
			plan:  with(map[string]attr.Value{"display_name": types.StringValue("renamed")}),
			want:  with(map[string]attr.Value{"display_name": types.StringValue("renamed"), "storage_quota_size_megabytes": types.Int64Unknown()}),
		},
		{
			name:  "unchanged update",
			state: prestageRaw(t, s, base),
			plan:  base,
			want:  base,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			resp := runPrestageModifyPlan(s, tc.state, prestageRaw(t, s, tc.plan))
			if len(resp.Diagnostics) > 0 {
				t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
			}
			if want := prestageRaw(t, s, tc.want); !resp.Plan.Raw.Equal(want) {
				t.Fatalf("planned value changed:\n got: %s\nwant: %s", resp.Plan.Raw, want)
			}
		})
	}
}

// TestModifyPlanUnknownBlocks pins that a wholly unknown block never fails the
// plan, and that the storage-mode rule still applies beside one.
func TestModifyPlanUnknownBlocks(t *testing.T) {
	t.Parallel()
	s := prestageSchema(t)
	null := tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)

	for _, block := range []string{"location_information", "purchasing_information", "names", "skip_setup_items"} {
		t.Run(block, func(t *testing.T) {
			t.Parallel()
			plan := map[string]attr.Value{
				"display_name":           types.StringValue("unknown block"),
				"use_storage_quota_size": types.BoolValue(true),
				"temporary_session_only": types.BoolValue(true),
				block:                    unknownAt(t, s, block),
			}
			resp := runPrestageModifyPlan(s, null, prestageRaw(t, s, plan))
			if resp.Diagnostics.HasError() {
				t.Fatalf("unexpected error: %v", resp.Diagnostics)
			}
			var quota types.Bool
			if diags := resp.Plan.GetAttribute(context.Background(), path.Root("use_storage_quota_size"), &quota); diags.HasError() {
				t.Fatalf("reading use_storage_quota_size: %v", diags)
			}
			if !quota.IsUnknown() {
				t.Errorf("use_storage_quota_size = %v, want unknown beside an unknown %s", quota, block)
			}
		})
	}
}
