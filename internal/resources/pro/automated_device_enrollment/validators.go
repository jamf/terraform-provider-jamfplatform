// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package automated_device_enrollment

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// requireServerTokenOnCreate refuses a create plan whose configuration supplies
// no server_token.
//
// server_token and server_token_wo_version are Optional so that a
// configuration omitting both keeps the token Jamf Pro already stores. That is
// the shape an import leaves behind, and the shape `-generate-config-out`
// writes, since Terraform cannot read a write-only value back and emits null
// for both (issue #608). Omission means "keep" only when there is a stored
// token to keep. A create has none, and the token upload is what allocates the
// instance, so a create without one cannot succeed; this moves that failure
// from the apply to the plan.
//
// It runs whenever prior state is null: a fresh create, a replace, a taint, or
// an instance Read found deleted out of band. Each of them uploads a token.
// The pairing of the token with its version is a config-time rule
// (AlsoRequires on both attributes, STYLE_GUIDE §Cross-field validation), so
// checking the token alone is enough here. An unknown token defers to the
// apply, where Create refuses an empty one.
func requireServerTokenOnCreate(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if !req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var token types.String
	if req.Config.GetAttribute(ctx, path.Root("server_token"), &token).HasError() || !token.IsNull() {
		return
	}
	resp.Diagnostics.AddAttributeError(path.Root("server_token"),
		"Missing server token",
		"A new Automated Device Enrollment instance needs a server token. Set `server_token` to the "+
			"base64-encoded contents of the `.p7m` file from Apple Business Manager or Apple School "+
			"Manager, and set `server_token_wo_version`, for example to `1`.")
}
