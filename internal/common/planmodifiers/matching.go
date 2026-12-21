// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package planmodifiers

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// UseMatchingElementStateForUnknownBool carries the prior value of an
// Optional+Computed bool attribute of a list-nested element onto the planned
// element at the same index, but only when the two elements agree on every one
// of keys.
//
// It replaces UseNonNullStateForUnknown inside positional lists whose elements
// have no identity of their own, such as smart-group criteria. The framework
// pairs a planned list element with prior state by index, so the stock modifier
// hands an omitted attribute whatever value the element that used to sit at that
// index held: prepend a criterion and every later one inherits its
// predecessor's parentheses, which changes the group's membership. Matching on
// the element's identifying fields carries only when the element is the same
// one, and otherwise leaves the value Unknown for the server to answer.
//
// Where elements carry a unique id, use UseKeyedStateForUnknownBool instead,
// which also survives a reorder.
func UseMatchingElementStateForUnknownBool(keys ...string) planmodifier.Bool {
	return matchingBool{keys: keys}
}

type matchingBool struct{ keys []string }

func (matchingBool) Description(_ context.Context) string {
	return "Carry the prior value only when the list element at the same index is the same element; otherwise leave it Unknown."
}

func (m matchingBool) MarkdownDescription(ctx context.Context) string { return m.Description(ctx) }

func (m matchingBool) PlanModifyBool(ctx context.Context, req planmodifier.BoolRequest, resp *planmodifier.BoolResponse) {
	if !req.PlanValue.IsUnknown() || req.ConfigValue.IsUnknown() {
		return
	}
	if req.StateValue.IsNull() || req.StateValue.IsUnknown() {
		return
	}
	if !priorElementMatches(ctx, req.Plan, req.State, req.Path, m.keys) {
		return
	}
	resp.PlanValue = req.StateValue
}

// priorElementMatches reports whether the list element enclosing p in the plan
// and the element at the same index in prior state agree on every key. It is
// false when there is nothing to compare: no prior state, a path that is not
// inside a list element, no keys, or a key missing from either element.
func priorElementMatches(ctx context.Context, plan tfsdk.Plan, state tfsdk.State, p path.Path, keys []string) bool {
	if len(keys) == 0 || state.Raw.IsNull() || plan.Raw.IsNull() {
		return false
	}
	elemPath := p.ParentPath()
	steps := elemPath.Steps()
	if len(steps) == 0 {
		return false
	}
	if _, isIndex := steps[len(steps)-1].(path.PathStepElementKeyInt); !isIndex {
		return false
	}

	var planned, prior types.Object
	if plan.GetAttribute(ctx, elemPath, &planned).HasError() || planned.IsNull() || planned.IsUnknown() {
		return false
	}
	if state.GetAttribute(ctx, elemPath, &prior).HasError() || prior.IsNull() || prior.IsUnknown() {
		return false
	}
	plannedAttrs, priorAttrs := planned.Attributes(), prior.Attributes()
	for _, key := range keys {
		pv, inPlan := plannedAttrs[key]
		sv, inState := priorAttrs[key]
		if !inPlan || !inState || pv.IsUnknown() || !pv.Equal(sv) {
			return false
		}
	}
	return true
}
