// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package automated_device_enrollment

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
)

const serverTokenSupplyHint = "Supply the contents of the `.p7m` file downloaded from Apple School Manager or Apple Business, " +
	"for example `file(\"ade.p7m\")`, or its base64 encoding from `filebase64(\"ade.p7m\")`."

// serverTokenValidator checks that server_token is a token file rather than
// any string. It reads only the value, so it defers on null and unknown, which
// is how a token from a variable or another resource reaches the apply.
//
// Jamf Pro answers a malformed token and a token encrypted to another tenant
// with the same bare 500 INVALID_FILE, and a failed upload is not retried
// into anything better, so the structural check is the only place a malformed
// file gets a reason. The tenant check is separate (checkServerTokenRecipient)
// because it needs a live read.
type serverTokenValidator struct{}

func (serverTokenValidator) Description(context.Context) string {
	return "Value must be the contents of a `.p7m` server token file, raw or base64 encoded."
}

func (v serverTokenValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (serverTokenValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if _, err := decodeToken(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid server token",
			fmt.Sprintf("`server_token` is not a valid Automated Device Enrollment server token: %s. %s", helpers.APIErrorDetail(err), serverTokenSupplyHint))
	}
}

// publicKeyReader is the one SDK call checkServerTokenRecipient makes.
type publicKeyReader interface {
	GetDeviceEnrollmentPublicKeyV1(ctx context.Context) ([]byte, error)
}

// checkServerTokenRecipient refuses a token that Apple encrypted to a
// different certificate from this tenant's current ADE public key.
//
// A token is encrypted to the certificate Jamf Pro gave Apple, and the file
// names that certificate in the clear. Uploading one made for another tenant,
// or one downloaded before the key was regenerated, fails at apply with a bare
// 500 INVALID_FILE; comparing the named certificate with the tenant's own turns
// that into a plan error that says which one the token is for.
//
// It runs only when the plan will upload the token: a create, or a changed
// server_token_wo_version. Checking on every plan would turn a later key
// regeneration into an error on a resource that uploads nothing. Everything
// that can go wrong short of a proven mismatch is a warning, because the check
// is advisory: a lookup the integration is not permitted to make, an
// unreadable certificate, or a token with no recipient to compare must not
// block an upload Jamf Pro would accept. A token that fails the structural
// check is left to serverTokenValidator, and an unknown token or version
// defers to the apply.
func checkServerTokenRecipient(ctx context.Context, client publicKeyReader, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var token types.String
	if req.Config.GetAttribute(ctx, path.Root("server_token"), &token).HasError() || token.IsNull() || token.IsUnknown() {
		return
	}
	var planned, prior types.Int64
	if req.Plan.GetAttribute(ctx, path.Root("server_token_wo_version"), &planned).HasError() || planned.IsUnknown() {
		return
	}
	creating := req.State.Raw.IsNull()
	if !creating {
		if req.State.GetAttribute(ctx, path.Root("server_token_wo_version"), &prior).HasError() || !serverTokenRotated(planned, prior) {
			return
		}
	}
	decoded, err := decodeToken(token.ValueString())
	if err != nil || decoded.recipient == nil {
		return
	}

	keyBytes, err := client.GetDeviceEnrollmentPublicKeyV1(ctx)
	if err != nil {
		resp.Diagnostics.AddAttributeWarning(path.Root("server_token"), "Server token not checked against this tenant",
			"The provider could not read this tenant's Automated Device Enrollment public key, so it skipped the tenant check: "+helpers.APIErrorDetail(err))
		return
	}
	cert, err := parseTenantCertificate(keyBytes)
	if err != nil {
		resp.Diagnostics.AddAttributeWarning(path.Root("server_token"), "Server token not checked against this tenant",
			"The provider could not read this tenant's Automated Device Enrollment public key as a certificate, so it skipped the tenant check.")
		return
	}
	if decoded.recipient.matches(cert) {
		return
	}
	resp.Diagnostics.AddAttributeError(path.Root("server_token"), "Server token is for a different Jamf Pro tenant",
		fmt.Sprintf("The token is encrypted to a certificate with %s, but this tenant's Automated Device Enrollment public key has %s. "+
			"Jamf Pro would refuse the upload. Download the token again from Apple School Manager or Apple Business "+
			"for the MDM server you added with this tenant's public key; if you regenerated the key in Jamf Pro, use the new one.",
			decoded.recipient.describe(), cert.describe()))
}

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
			"contents of the `.p7m` file from Apple School Manager or "+
			"Apple Business, and set `server_token_wo_version`, for example to `1`.")
}
