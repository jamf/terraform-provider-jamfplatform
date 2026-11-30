// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package vpp_invitation

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// emailModeRequiresFieldsValidator enforces the server-side contract that
// distribution_method = "Send emails" requires the sender / subject / message
// fields. The classic endpoint otherwise 409s at apply with "Sender name is
// required"; this surfaces every missing field at plan time in one pass.
type emailModeRequiresFieldsValidator struct{}

var _ resource.ConfigValidator = emailModeRequiresFieldsValidator{}

func (v emailModeRequiresFieldsValidator) Description(_ context.Context) string {
	return fmt.Sprintf("when distribution_method is %q, sender_name, sender_email_address, subject, and message are required", distributionMethodSendEmails)
}

func (v emailModeRequiresFieldsValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

// ValidateResource reads distribution_method and the four fields it requires,
// never the whole configuration: the model holds `scope` as a struct pointer,
// so a wholly unknown scope failed a whole-configuration decode, and with it
// the plan.
func (v emailModeRequiresFieldsValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var distributionMethod types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("distribution_method"), &distributionMethod)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Only enforce when distribution_method is known and equals "Send emails".
	if distributionMethod.IsNull() || distributionMethod.IsUnknown() {
		return
	}
	if distributionMethod.ValueString() != distributionMethodSendEmails {
		return
	}

	required := []struct {
		val  types.String
		name string
	}{
		{name: "sender_name"},
		{name: "sender_email_address"},
		{name: "subject"},
		{name: "message"},
	}
	for i := range required {
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(required[i].name), &required[i].val)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	for _, r := range required {
		// Unknown (interpolated, not-yet-known) values cannot be validated at
		// plan time — only error on a definitively absent value.
		if r.val.IsNull() {
			resp.Diagnostics.AddAttributeError(
				path.Root(r.name),
				"Missing required field for email distribution",
				fmt.Sprintf("%s must be set when distribution_method is %q.", r.name, distributionMethodSendEmails),
			)
		}
	}
}
