// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package user_extension_attribute

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// popupChoicesPlanModifier is an input_type-aware UseStateForUnknown for
// popup_menu_choices, the list twin of the computer extension attribute's set
// modifier (STYLE_GUIDE §Discriminator-gated field clearing, "Optional-when-
// active").
//
// The choices travel inside <input_type>, and a classic PUT replaces a provided
// nested element as a whole subtree (STYLE_GUIDE §Classic XML PUT merge where
// empty clears), so a write that leaves the choices out clears them (issue
// #597). An omitted attribute must therefore carry the stored choices into the
// plan, for buildUserExtensionAttributeInput to send back. A plain
// UseStateForUnknown would also carry them across a change of input_type away
// from Pop-up Menu, where the builder drops them, Jamf Pro clears them, and the
// apply fails with "Provider produced inconsistent result after apply".
//
// It acts only on an omitted attribute (an Unknown plan value); a configured
// value, `[]` included, is planned as written:
//   - input_type is Pop-up Menu: carry the prior value. A null prior (a create,
//     or a change from Text Field) stays Unknown, and the read after the write
//     resolves it.
//   - input_type is anything else: plan null, the result of the transition.
//   - input_type is unknown (interpolated): leave Unknown for apply to resolve.
type popupChoicesPlanModifier struct{}

func (popupChoicesPlanModifier) Description(context.Context) string {
	return "Preserves popup_menu_choices when omitted on a Pop-up Menu extension attribute; plans null once input_type moves away from Pop-up Menu."
}

func (m popupChoicesPlanModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (popupChoicesPlanModifier) PlanModifyList(ctx context.Context, req planmodifier.ListRequest, resp *planmodifier.ListResponse) {
	if !req.PlanValue.IsUnknown() {
		return
	}

	var inputType types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("input_type"), &inputType)...)
	if resp.Diagnostics.HasError() || inputType.IsNull() || inputType.IsUnknown() {
		return
	}

	if inputType.ValueString() != inputTypePopupMenu {
		resp.PlanValue = types.ListNull(types.StringType)
		return
	}

	if !req.StateValue.IsNull() && !req.StateValue.IsUnknown() {
		resp.PlanValue = req.StateValue
	}
}

var _ planmodifier.List = popupChoicesPlanModifier{}
