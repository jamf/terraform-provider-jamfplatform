// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package omitkeeps

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// BoolCreates checks the omit-keeps contract on an Optional+Computed bool that
// a new object gets a fixed value for: the shape
// planmodifiers.CreateOnlyDefaultBool gives an attribute that used to carry a
// schema Default. p is a top-level attribute or one inside single-nested
// blocks.
//
// It fails unless the attribute has no Default, an omitted update with stored
// in prior state plans stored and no replacement, and an omitted create plans
// created. For an attribute inside a block it also fails unless a block added
// to an existing object plans created, which is what the Default used to send.
// Pick stored different from created, so a modifier that plans a fixed value
// on update is caught.
func BoolCreates(t *testing.T, sch schema.Schema, p path.Path, stored, created bool) {
	t.Helper()
	for _, problem := range boolCreatesProblems(sch, p, stored, created) {
		t.Error(problem)
	}
}

// StringCreates is BoolCreates for a string.
func StringCreates(t *testing.T, sch schema.Schema, p path.Path, stored, created string) {
	t.Helper()
	for _, problem := range stringCreatesProblems(sch, p, stored, created) {
		t.Error(problem)
	}
}

// Int64Creates is BoolCreates for an int64.
func Int64Creates(t *testing.T, sch schema.Schema, p path.Path, stored, created int64) {
	t.Helper()
	for _, problem := range int64CreatesProblems(sch, p, stored, created) {
		t.Error(problem)
	}
}

// outcome is what a run of an attribute's plan modifiers planned.
type outcome struct {
	planned  attr.Value
	replace  bool
	problems []string
}

type fixture struct {
	state  tfsdk.State
	plan   tfsdk.Plan
	config tfsdk.Config
}

func boolCreatesProblems(sch schema.Schema, p path.Path, stored, created bool) []string {
	a, ok := attributeAt(sch, p).(schema.BoolAttribute)
	if !ok {
		return []string{fmt.Sprintf("%s: want a schema.BoolAttribute, got %T", p, attributeAt(sch, p))}
	}
	run := func(f fixture, prior any) outcome {
		var out outcome
		planned := types.BoolUnknown()
		priorValue := types.BoolNull()
		if prior != nil {
			priorValue = types.BoolValue(prior.(bool))
		}
		for _, m := range a.PlanModifiers {
			req := planmodifier.BoolRequest{Path: p, State: f.state, Plan: f.plan, Config: f.config, ConfigValue: types.BoolNull(), StateValue: priorValue, PlanValue: planned}
			resp := &planmodifier.BoolResponse{PlanValue: planned}
			m.PlanModifyBool(context.Background(), req, resp)
			if resp.Diagnostics.HasError() {
				out.problems = append(out.problems, fmt.Sprintf("%s: %s returned %v", p, m.Description(context.Background()), resp.Diagnostics))
			}
			planned, out.replace = resp.PlanValue, out.replace || resp.RequiresReplace
		}
		out.planned = planned
		return out
	}
	return createsProblems(sch, p, a.Optional, a.Computed, a.Default != nil, tftypes.Bool, stored, created, run,
		func(v any) attr.Value { return types.BoolValue(v.(bool)) })
}

func stringCreatesProblems(sch schema.Schema, p path.Path, stored, created string) []string {
	a, ok := attributeAt(sch, p).(schema.StringAttribute)
	if !ok {
		return []string{fmt.Sprintf("%s: want a schema.StringAttribute, got %T", p, attributeAt(sch, p))}
	}
	run := func(f fixture, prior any) outcome {
		var out outcome
		planned := types.StringUnknown()
		priorValue := types.StringNull()
		if prior != nil {
			priorValue = types.StringValue(prior.(string))
		}
		for _, m := range a.PlanModifiers {
			req := planmodifier.StringRequest{Path: p, State: f.state, Plan: f.plan, Config: f.config, ConfigValue: types.StringNull(), StateValue: priorValue, PlanValue: planned}
			resp := &planmodifier.StringResponse{PlanValue: planned}
			m.PlanModifyString(context.Background(), req, resp)
			if resp.Diagnostics.HasError() {
				out.problems = append(out.problems, fmt.Sprintf("%s: %s returned %v", p, m.Description(context.Background()), resp.Diagnostics))
			}
			planned, out.replace = resp.PlanValue, out.replace || resp.RequiresReplace
		}
		out.planned = planned
		return out
	}
	return createsProblems(sch, p, a.Optional, a.Computed, a.Default != nil, tftypes.String, stored, created, run,
		func(v any) attr.Value { return types.StringValue(v.(string)) })
}

func int64CreatesProblems(sch schema.Schema, p path.Path, stored, created int64) []string {
	a, ok := attributeAt(sch, p).(schema.Int64Attribute)
	if !ok {
		return []string{fmt.Sprintf("%s: want a schema.Int64Attribute, got %T", p, attributeAt(sch, p))}
	}
	run := func(f fixture, prior any) outcome {
		var out outcome
		planned := types.Int64Unknown()
		priorValue := types.Int64Null()
		if prior != nil {
			priorValue = types.Int64Value(prior.(int64))
		}
		for _, m := range a.PlanModifiers {
			req := planmodifier.Int64Request{Path: p, State: f.state, Plan: f.plan, Config: f.config, ConfigValue: types.Int64Null(), StateValue: priorValue, PlanValue: planned}
			resp := &planmodifier.Int64Response{PlanValue: planned}
			m.PlanModifyInt64(context.Background(), req, resp)
			if resp.Diagnostics.HasError() {
				out.problems = append(out.problems, fmt.Sprintf("%s: %s returned %v", p, m.Description(context.Background()), resp.Diagnostics))
			}
			planned, out.replace = resp.PlanValue, out.replace || resp.RequiresReplace
		}
		out.planned = planned
		return out
	}
	return createsProblems(sch, p, a.Optional, a.Computed, a.Default != nil, tftypes.Number, stored, created, run,
		func(v any) attr.Value { return types.Int64Value(v.(int64)) })
}

// createsProblems runs the update, create and (for a nested attribute)
// new-block fixtures through run and reports every breach of the contract
// BoolCreates describes. wrap turns stored or created into the framework value
// the plan is compared with.
func createsProblems(sch schema.Schema, p path.Path, optional, computed, hasDefault bool, leafType tftypes.Type, stored, created any,
	run func(fixture, any) outcome, wrap func(any) attr.Value) []string {
	problems := shapeProblems(p.String(), optional, computed, hasDefault)
	root := sch.Type().TerraformType(context.Background()).(tftypes.Object)
	names := attributeNames(p)
	unknown := tftypes.NewValue(leafType, tftypes.UnknownValue)
	null := tftypes.NewValue(leafType, nil)
	plan := tfsdk.Plan{Schema: sch, Raw: along(root, names, unknown)}
	config := tfsdk.Config{Schema: sch, Raw: along(root, names, null)}

	update := run(fixture{state: tfsdk.State{Schema: sch, Raw: along(root, names, tftypes.NewValue(leafType, stored))}, plan: plan, config: config}, stored)
	problems = append(problems, update.problems...)
	if !update.planned.Equal(wrap(stored)) {
		problems = append(problems, fmt.Sprintf("%s: omitted on update with %v stored, planned %s; it must keep the stored value (issue #610)", p, stored, update.planned))
	}
	if update.replace {
		problems = append(problems, fmt.Sprintf("%s: omitted on update with %v stored, a plan modifier required replacement; an import that leaves it out must not replace the object", p, stored))
	}

	create := run(fixture{state: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(root, nil)}, plan: plan, config: config}, nil)
	problems = append(problems, create.problems...)
	if !create.planned.Equal(wrap(created)) {
		problems = append(problems, fmt.Sprintf("%s: omitted on create, planned %s; a new object must get %v, what the removed schema Default sent", p, create.planned, created))
	}

	if len(names) > 1 {
		newBlock := run(fixture{state: tfsdk.State{Schema: sch, Raw: along(root, nil, null)}, plan: plan, config: config}, nil)
		problems = append(problems, newBlock.problems...)
		if !newBlock.planned.Equal(wrap(created)) {
			problems = append(problems, fmt.Sprintf("%s: omitted in a block added to an existing object, planned %s; the new block must get %v, what the removed schema Default sent", p, newBlock.planned, created))
		}
	}
	return problems
}

// attributeAt returns the attribute at p, walking single-nested attributes, or
// nil when p names nothing.
func attributeAt(sch schema.Schema, p path.Path) schema.Attribute {
	attrs := sch.Attributes
	names := attributeNames(p)
	for i, name := range names {
		a, ok := attrs[name]
		if !ok {
			return nil
		}
		if i == len(names)-1 {
			return a
		}
		n, ok := a.(schema.SingleNestedAttribute)
		if !ok {
			return nil
		}
		attrs = n.Attributes
	}
	return nil
}

func attributeNames(p path.Path) []string {
	var out []string
	for _, step := range p.Steps() {
		if name, ok := step.(path.PathStepAttributeName); ok {
			out = append(out, string(name))
		}
	}
	return out
}

// along returns an object of type typ whose attributes are all null except the
// chain named by names, which ends in leaf. An empty names gives an object with
// every attribute null.
func along(typ tftypes.Object, names []string, leaf tftypes.Value) tftypes.Value {
	vals := nullValues(typ)
	switch {
	case len(names) == 1:
		vals[names[0]] = leaf
	case len(names) > 1:
		vals[names[0]] = along(typ.AttributeTypes[names[0]].(tftypes.Object), names[1:], leaf)
	}
	return tftypes.NewValue(typ, vals)
}
