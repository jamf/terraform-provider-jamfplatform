// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package mac_app_store_app

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	commonvalidators "github.com/jamf/terraform-provider-jamfplatform/internal/common/validators"
)

// validateVppDeviceLicenseLocation refuses vpp.assign_vpp_device_based_licenses
// = true when the write would carry no volume purchasing location (issue #609).
//
// Jamf Pro assigns device-based licenses from the location vpp_admin_account_id
// names, and refuses the write with a 409 when there is none. A create that omits
// the id gets the server default of -1 and answers `409 Invalid VPP Account id`
// (#609, provider 1.10.0); any write that sends -1 with the flag true is refused
// the same way (#573, wire-probed 2026-11-12).
//
// The check reads the PLAN, not only the configuration, because
// vpp_admin_account_id is Optional+Computed with UseNonNullStateForUnknown: an
// update that leaves it out sends the stored location, so an "also requires" rule
// on configuration (STYLE_GUIDE.md §Cross-field validation) would refuse a legal
// update. The planned value is what the write sends:
//
//   - "-1" with the flag true is refused on a create or an update.
//   - Null or unknown is refused on a create only, where nothing is carried and
//     Jamf Pro applies -1. On an update the write omits the id and Jamf Pro keeps
//     the stored one, which the plan cannot see.
//   - A configured id that is unknown, such as a reference to an object not yet
//     created, defers (STYLE_GUIDE.md §Config-time validators MUST defer on
//     unknown values).
//
// An update whose prior state already holds the flag true with "-1" is skipped.
// It introduces nothing Jamf Pro has not reported, and refusing it would fail
// every later plan on the app, the plan `terraform destroy` runs first included.
//
// Each value is read with GetAttribute as a typed scalar, so unknown-ness
// survives and no other block's unknown value can fail a whole-model decode. A
// wholly unknown vpp block reads as null children, so it defers too.
func validateVppDeviceLicenseLocation(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	vpp := path.Root("vpp")
	assignPath := vpp.AtName("assign_vpp_device_based_licenses")
	idPath := vpp.AtName("vpp_admin_account_id")

	var assign types.Bool
	var planned, configured types.String
	if req.Plan.GetAttribute(ctx, assignPath, &assign).HasError() ||
		req.Plan.GetAttribute(ctx, idPath, &planned).HasError() ||
		req.Config.GetAttribute(ctx, idPath, &configured).HasError() ||
		!assign.ValueBool() || configured.IsUnknown() {
		return
	}

	noLocation := planned.ValueString() == commonvalidators.ReferenceIDClearValue
	if req.State.Raw.IsNull() {
		noLocation = noLocation || planned.IsNull() || planned.IsUnknown()
	}
	if !noLocation {
		return
	}
	if !req.State.Raw.IsNull() {
		var priorAssign types.Bool
		var priorID types.String
		if req.State.GetAttribute(ctx, assignPath, &priorAssign).HasError() ||
			req.State.GetAttribute(ctx, idPath, &priorID).HasError() ||
			(priorAssign.ValueBool() && priorID.Equal(planned)) {
			return
		}
	}

	resp.Diagnostics.AddAttributeError(
		idPath,
		"Volume purchasing location required",
		"Jamf Pro assigns device-based licenses only from a volume purchasing location. "+
			"Set `vpp_admin_account_id` to the ID of the location that holds this app, "+
			"or set `assign_vpp_device_based_licenses = false`.",
	)
}
