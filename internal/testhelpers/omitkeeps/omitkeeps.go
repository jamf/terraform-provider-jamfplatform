// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

// Package omitkeeps asserts the omit-keeps contract on a top-level
// Optional+Computed scalar: a configuration that leaves the attribute out keeps
// the stored value on update and after import, and a create that leaves it out
// plans no value of its own, so the create gets whatever the input builder or
// Jamf Pro supplies.
//
// The failure it guards against is a schema Default (issue #610). A Default
// plans its value whenever the configuration omits the attribute, on update as
// well as on create, so importing an object whose stored value differs and
// keeping the attribute out of the configuration plans an overwrite, and the
// first apply performs it. The carry modifiers (UseStateForUnknown and its
// non-null twin) never get a say, because the Default fills the plan before
// they run.
//
// String and Bool check an attribute whose create value comes from the input
// builder or Jamf Pro. BoolCreates, StringCreates and Int64Creates check the
// other shape, planmodifiers.CreateOnlyDefault*, where a new object gets the
// fixed value the Default used to send; they also take a path into
// single-nested blocks.
//
// It is a package of its own rather than part of testhelpers because
// testhelpers imports the provider under the acceptance tag, which would make
// every in-package unit test that uses it an import cycle.
package omitkeeps

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// String checks the top-level string attribute name of sch. stored is the
// value the update case puts in prior state; pick one that differs from what a
// create would produce, so a modifier that plans a fixed value is caught.
func String(t *testing.T, sch schema.Schema, name, stored string) {
	t.Helper()
	for _, p := range stringProblems(sch, name, stored) {
		t.Error(p)
	}
}

// Bool checks the top-level bool attribute name of sch. stored is the value
// the update case puts in prior state; pass the opposite of the create value.
func Bool(t *testing.T, sch schema.Schema, name string, stored bool) {
	t.Helper()
	for _, p := range boolProblems(sch, name, stored) {
		t.Error(p)
	}
}

func stringProblems(sch schema.Schema, name, stored string) []string {
	ctx := context.Background()
	a, ok := sch.Attributes[name].(schema.StringAttribute)
	if !ok {
		return []string{fmt.Sprintf("%s: want a top-level schema.StringAttribute, got %T", name, sch.Attributes[name])}
	}
	problems := shapeProblems(name, a.Optional, a.Computed, a.Default != nil)

	run := func(state tfsdk.State, plan tfsdk.Plan, cfg tfsdk.Config, prior types.String) types.String {
		planned := types.StringUnknown()
		for _, m := range a.PlanModifiers {
			req := planmodifier.StringRequest{Path: path.Root(name), State: state, Plan: plan, Config: cfg, ConfigValue: types.StringNull(), StateValue: prior, PlanValue: planned}
			resp := &planmodifier.StringResponse{PlanValue: planned}
			m.PlanModifyString(ctx, req, resp)
			if resp.Diagnostics.HasError() {
				problems = append(problems, fmt.Sprintf("%s: %s returned %v", name, m.Description(ctx), resp.Diagnostics))
			}
			planned = resp.PlanValue
		}
		return planned
	}

	objType := sch.Type().TerraformType(ctx).(tftypes.Object)
	state, plan, cfg := updateFixture(sch, objType, name, tftypes.NewValue(tftypes.String, stored))
	if got := run(state, plan, cfg, types.StringValue(stored)); !got.Equal(types.StringValue(stored)) {
		problems = append(problems, fmt.Sprintf("%s: omitted on update with %q stored, planned %s; it must keep the stored value (UseStateForUnknown)", name, stored, got))
	}
	state, plan, cfg = createFixture(sch, objType, name)
	if got := run(state, plan, cfg, types.StringNull()); !got.IsUnknown() {
		problems = append(problems, fmt.Sprintf("%s: omitted on create, planned %s; it must stay unknown so the create value comes from the input builder or Jamf Pro", name, got))
	}
	return problems
}

func boolProblems(sch schema.Schema, name string, stored bool) []string {
	ctx := context.Background()
	a, ok := sch.Attributes[name].(schema.BoolAttribute)
	if !ok {
		return []string{fmt.Sprintf("%s: want a top-level schema.BoolAttribute, got %T", name, sch.Attributes[name])}
	}
	problems := shapeProblems(name, a.Optional, a.Computed, a.Default != nil)

	run := func(state tfsdk.State, plan tfsdk.Plan, cfg tfsdk.Config, prior types.Bool) types.Bool {
		planned := types.BoolUnknown()
		for _, m := range a.PlanModifiers {
			req := planmodifier.BoolRequest{Path: path.Root(name), State: state, Plan: plan, Config: cfg, ConfigValue: types.BoolNull(), StateValue: prior, PlanValue: planned}
			resp := &planmodifier.BoolResponse{PlanValue: planned}
			m.PlanModifyBool(ctx, req, resp)
			if resp.Diagnostics.HasError() {
				problems = append(problems, fmt.Sprintf("%s: %s returned %v", name, m.Description(ctx), resp.Diagnostics))
			}
			planned = resp.PlanValue
		}
		return planned
	}

	objType := sch.Type().TerraformType(ctx).(tftypes.Object)
	state, plan, cfg := updateFixture(sch, objType, name, tftypes.NewValue(tftypes.Bool, stored))
	if got := run(state, plan, cfg, types.BoolValue(stored)); !got.Equal(types.BoolValue(stored)) {
		problems = append(problems, fmt.Sprintf("%s: omitted on update with %t stored, planned %s; it must keep the stored value (UseStateForUnknown)", name, stored, got))
	}
	state, plan, cfg = createFixture(sch, objType, name)
	if got := run(state, plan, cfg, types.BoolNull()); !got.IsUnknown() {
		problems = append(problems, fmt.Sprintf("%s: omitted on create, planned %s; it must stay unknown so the create value comes from Jamf Pro", name, got))
	}
	return problems
}

// shapeProblems reports an attribute that is not Optional+Computed, or that
// carries a Default.
func shapeProblems(name string, optional, computed, hasDefault bool) []string {
	var out []string
	if !optional || !computed {
		out = append(out, fmt.Sprintf("%s: must be Optional+Computed, got Optional=%t Computed=%t", name, optional, computed))
	}
	if hasDefault {
		out = append(out, fmt.Sprintf("%s: must not carry a Default. A Default plans its value whenever the configuration omits the attribute, on update too, so it overwrites an imported value on the first apply (issue #610)", name))
	}
	return out
}

// updateFixture returns an existing object's state, plan and config: every
// attribute null except name, which holds stored in state and is unknown in
// the plan, the shape Terraform hands a plan modifier for an omitted
// Optional+Computed attribute on update.
func updateFixture(sch schema.Schema, objType tftypes.Object, name string, stored tftypes.Value) (tfsdk.State, tfsdk.Plan, tfsdk.Config) {
	stateVals, planVals, cfgVals := nullValues(objType), nullValues(objType), nullValues(objType)
	stateVals[name] = stored
	planVals[name] = tftypes.NewValue(objType.AttributeTypes[name], tftypes.UnknownValue)
	return tfsdk.State{Schema: sch, Raw: tftypes.NewValue(objType, stateVals)},
		tfsdk.Plan{Schema: sch, Raw: tftypes.NewValue(objType, planVals)},
		tfsdk.Config{Schema: sch, Raw: tftypes.NewValue(objType, cfgVals)}
}

// createFixture returns the create shape: null prior state, and name unknown
// in the plan.
func createFixture(sch schema.Schema, objType tftypes.Object, name string) (tfsdk.State, tfsdk.Plan, tfsdk.Config) {
	planVals, cfgVals := nullValues(objType), nullValues(objType)
	planVals[name] = tftypes.NewValue(objType.AttributeTypes[name], tftypes.UnknownValue)
	return tfsdk.State{Schema: sch, Raw: tftypes.NewValue(objType, nil)},
		tfsdk.Plan{Schema: sch, Raw: tftypes.NewValue(objType, planVals)},
		tfsdk.Config{Schema: sch, Raw: tftypes.NewValue(objType, cfgVals)}
}

func nullValues(objType tftypes.Object) map[string]tftypes.Value {
	out := make(map[string]tftypes.Value, len(objType.AttributeTypes))
	for k, typ := range objType.AttributeTypes {
		out[k] = tftypes.NewValue(typ, nil)
	}
	return out
}
