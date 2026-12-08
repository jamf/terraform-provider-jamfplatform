// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package planmodifiers

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// CreateOnlyDefaultBool returns the plan modifier that replaces a schema
// Default on an Optional+Computed bool. It plans value for an omitted
// attribute only where the object holding the attribute is new, and keeps the
// stored value everywhere else.
//
// A schema Default plans its value whenever the configuration omits the
// attribute, on update as well as on create. Importing an object whose stored
// value differs, with the attribute left out of the configuration, therefore
// plans an overwrite, and the first apply performs it (issue #610). The carry
// modifiers cannot help, because the framework applies the Default before any
// of them runs. This modifier is the carry modifier with the Default's value
// folded into the one case a Default was needed for, so a create that omits the
// attribute sends exactly what the Default sent and nothing has to be learned
// about what the server would choose.
//
// It acts only on an Unknown plan value, which is what Terraform hands it for
// an omitted Optional+Computed attribute in a plan that changes something:
//
//   - A configured value, known or unknown, is left alone. So is a known plan
//     value, which for an omitted attribute means nothing in the plan changed.
//   - When the object holding the attribute is new, value is planned. That is
//     the resource on create and on replace (prior state is null on both), and,
//     for an attribute inside a single-nested block, a block that is null in
//     prior state, so a block added to an existing object gets value as it did
//     under the Default.
//   - Otherwise a non-null prior value is carried, as UseStateForUnknown does.
//   - A null prior inside an existing object stays Unknown, as
//     UseNonNullStateForUnknown leaves it, so apply settles it.
//
// Inside a list, set or map element the element's prior value cannot be looked
// up, so there value is planned only when the whole resource is new. Do not use
// it there: declaring an element already means owning every value in it.
//
// Planning a known value for a block that is new is what
// nullprior.AssertOptionalBlockLeavesPlanUnknown reports, because a modifier
// that does so with a value the input builder does not send fails the apply.
// The input builder must send the planned value, which every caller does.
func CreateOnlyDefaultBool(value bool) planmodifier.Bool {
	return createOnlyDefaultBool{value: value}
}

// CreateOnlyDefaultString is the string sibling of CreateOnlyDefaultBool.
func CreateOnlyDefaultString(value string) planmodifier.String {
	return createOnlyDefaultString{value: value}
}

// CreateOnlyDefaultInt64 is the int64 sibling of CreateOnlyDefaultBool.
func CreateOnlyDefaultInt64(value int64) planmodifier.Int64 {
	return createOnlyDefaultInt64{value: value}
}

// holderIsNew reports whether the object that holds the attribute at p is
// absent from prior state: the whole resource, or the single-nested block p
// sits in. A block that cannot be read, or a path through a collection
// element, counts as existing, so the caller carries or leaves Unknown rather
// than overwriting.
func holderIsNew(ctx context.Context, p path.Path, state tfsdk.State) bool {
	if state.Raw.IsNull() {
		return true
	}
	parent := p.ParentPath()
	if len(parent.Steps()) == 0 {
		return false
	}
	for _, step := range parent.Steps() {
		switch step.(type) {
		case path.PathStepElementKeyInt, path.PathStepElementKeyString, path.PathStepElementKeyValue:
			return false
		}
	}
	var block types.Object
	if diags := state.GetAttribute(ctx, parent, &block); diags.HasError() {
		return false
	}
	return block.IsNull()
}

func createOnlyDefaultDescription(value any) string {
	return fmt.Sprintf("When the configuration omits this attribute, a new object gets %v and an existing one keeps its current value.", value)
}

type createOnlyDefaultBool struct{ value bool }

func (m createOnlyDefaultBool) Description(context.Context) string {
	return createOnlyDefaultDescription(m.value)
}

func (m createOnlyDefaultBool) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m createOnlyDefaultBool) PlanModifyBool(ctx context.Context, req planmodifier.BoolRequest, resp *planmodifier.BoolResponse) {
	if !req.PlanValue.IsUnknown() || req.ConfigValue.IsUnknown() {
		return
	}
	switch {
	case holderIsNew(ctx, req.Path, req.State):
		resp.PlanValue = types.BoolValue(m.value)
	case !req.StateValue.IsNull():
		resp.PlanValue = req.StateValue
	}
}

type createOnlyDefaultString struct{ value string }

func (m createOnlyDefaultString) Description(context.Context) string {
	return createOnlyDefaultDescription(fmt.Sprintf("%q", m.value))
}

func (m createOnlyDefaultString) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m createOnlyDefaultString) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if !req.PlanValue.IsUnknown() || req.ConfigValue.IsUnknown() {
		return
	}
	switch {
	case holderIsNew(ctx, req.Path, req.State):
		resp.PlanValue = types.StringValue(m.value)
	case !req.StateValue.IsNull():
		resp.PlanValue = req.StateValue
	}
}

type createOnlyDefaultInt64 struct{ value int64 }

func (m createOnlyDefaultInt64) Description(context.Context) string {
	return createOnlyDefaultDescription(m.value)
}

func (m createOnlyDefaultInt64) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m createOnlyDefaultInt64) PlanModifyInt64(ctx context.Context, req planmodifier.Int64Request, resp *planmodifier.Int64Response) {
	if !req.PlanValue.IsUnknown() || req.ConfigValue.IsUnknown() {
		return
	}
	switch {
	case holderIsNew(ctx, req.Path, req.State):
		resp.PlanValue = types.Int64Value(m.value)
	case !req.StateValue.IsNull():
		resp.PlanValue = req.StateValue
	}
}

// BoolWhenSiblingLeaves returns a plan modifier for an Optional+Computed bool
// that applies only while a sibling discriminator holds one value, and that
// Jamf Pro sets to a fixed value under every other. When the configuration
// omits the attribute and the plan changes the sibling to a known value other
// than active, it plans value, whatever the modifiers before it planned.
//
// It exists for that transition. Carrying the stored value (CreateOnlyDefault*)
// is right while the discriminator stays put, but once it moves away from
// active the stored value no longer applies: a disabled SCRIPT extension
// attribute changed to a text field keeps enabled = false in state, Jamf Pro
// forces true, and the apply fails with "Provider produced inconsistent result
// after apply". Place it after the carry modifier, and before RequiresReplace
// where the attribute has one, so a forced change still plans the replacement
// the old schema Default planned.
//
// A plan that leaves the sibling alone keeps the carried value, so an imported
// object never plans a change it did not ask for. A configured value is left
// alone too: the resource's config validator is what rejects a value the
// discriminator does not allow. A create, and an unknown or null sibling, leave
// the plan as the earlier modifiers left it.
func BoolWhenSiblingLeaves(sibling path.Path, active string, value bool) planmodifier.Bool {
	return boolWhenSiblingLeaves{sibling: sibling, active: active, value: value}
}

type boolWhenSiblingLeaves struct {
	sibling path.Path
	active  string
	value   bool
}

func (m boolWhenSiblingLeaves) Description(context.Context) string {
	return fmt.Sprintf("When the configuration omits this attribute and the plan changes %s to a value other than %q, plans %t.", m.sibling, m.active, m.value)
}

func (m boolWhenSiblingLeaves) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m boolWhenSiblingLeaves) PlanModifyBool(ctx context.Context, req planmodifier.BoolRequest, resp *planmodifier.BoolResponse) {
	if !req.ConfigValue.IsNull() || req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var planned, prior types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, m.sibling, &planned)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, m.sibling, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if planned.IsNull() || planned.IsUnknown() || planned.ValueString() == m.active || planned.Equal(prior) {
		return
	}
	resp.PlanValue = types.BoolValue(m.value)
}
