// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package blueprint

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// redactedBlocks builds a component_blocks value whose one legacy payload carries the given Wi-Fi
// password, so a test can drive the plan-time redaction gate with a placeholder or a real value.
func redactedBlocks(t *testing.T, password string) types.List {
	t.Helper()
	return blockWith(t, map[string]attr.Value{
		"legacy_payloads": legacyPayloadListValue(t, [2]string{"com.apple.wifi.managed", wifiSettings(t, password, "svc-wifi", "not-a-real-password-abc123")}),
	})
}

// blueprintPlanParts returns the plan, state and configuration of a blueprint whose configuration
// and plan hold blocks and name, and whose state holds stateBlocks and stateName. A nil stateBlocks
// is a create: the state is null.
func blueprintPlanParts(t *testing.T, blocks types.List, name string, stateBlocks *types.List, stateName string) (tfsdk.Plan, tfsdk.State, tfsdk.Config) {
	t.Helper()
	ctx := context.Background()

	config := uncheckedPayloadConfig(t, map[string]attr.Value{"component_blocks": blocks, "name": types.StringValue(name)})
	plan := tfsdk.Plan(config)

	state := tfsdk.State{Schema: config.Schema, Raw: tftypes.NewValue(config.Schema.Type().TerraformType(ctx), nil)}
	if stateBlocks != nil {
		stored := uncheckedPayloadConfig(t, map[string]attr.Value{"component_blocks": *stateBlocks, "name": types.StringValue(stateName)})
		state.Raw = stored.Raw
	}
	return plan, state, config
}

func modifyPlanErrors(t *testing.T, plan tfsdk.Plan, state tfsdk.State, config tfsdk.Config) []string {
	t.Helper()

	resp := &resource.ModifyPlanResponse{Plan: plan}
	NewBlueprintResource().(*BlueprintResource).ModifyPlan(context.Background(), resource.ModifyPlanRequest{Config: config, Plan: plan, State: state}, resp)

	var summaries []string
	for _, d := range resp.Diagnostics.Errors() {
		summaries = append(summaries, d.Summary())
	}
	return summaries
}

// TestModifyPlan_RedactedValueGate pins issue #645. A redacted credential is refused whenever
// component_blocks is being written, which is on create and on an update that changes the blocks,
// and accepted when the update leaves the blocks equal to state, because that update sends no steps.
func TestModifyPlan_RedactedValueGate(t *testing.T) {
	t.Parallel()

	const redacted = "**********"
	masked := redactedBlocks(t, redacted)
	other := redactedBlocks(t, "not-a-real-psk-abc123")

	for _, tc := range []struct {
		name       string
		blocks     types.List
		stateBlock *types.List
		wantError  bool
	}{
		{name: "create with a mask is refused", blocks: masked, wantError: true},
		{name: "create with a real value passes", blocks: other},
		{name: "rename keeping the stored mask passes", blocks: masked, stateBlock: &masked},
		{name: "changing the blocks while keeping a mask is refused", blocks: masked, stateBlock: &other, wantError: true},
		{name: "replacing a mask with a real value passes", blocks: other, stateBlock: &masked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			plan, state, config := blueprintPlanParts(t, tc.blocks, "renamed", tc.stateBlock, "original")
			errs := modifyPlanErrors(t, plan, state, config)
			if tc.wantError {
				if len(errs) == 0 || errs[0] != redactedValueSummary {
					t.Fatalf("errors = %q, want %q", errs, redactedValueSummary)
				}
				return
			}
			if len(errs) != 0 {
				t.Fatalf("unexpected errors: %q", errs)
			}
		})
	}
}

// TestComponentBlocksChanged pins the comparison Update uses to leave steps out of the request.
func TestComponentBlocksChanged(t *testing.T) {
	t.Parallel()

	a := redactedBlocks(t, "one")
	b := redactedBlocks(t, "two")

	for _, tc := range []struct {
		name         string
		plan, stored types.List
		want         bool
	}{
		{name: "equal", plan: a, stored: a, want: false},
		{name: "different", plan: a, stored: b, want: true},
		{name: "unknown plan", plan: types.ListUnknown(a.ElementType(context.Background())), stored: a, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			plan, state, _ := blueprintPlanParts(t, tc.plan, "n", &tc.stored, "n")
			if got := componentBlocksChanged(context.Background(), plan, state); got != tc.want {
				t.Errorf("componentBlocksChanged = %v, want %v", got, tc.want)
			}
		})
	}
}
