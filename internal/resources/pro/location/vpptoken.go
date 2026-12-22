// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package location

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
)

// serviceTokenSupplyHint closes every structural diagnostic.
const serviceTokenSupplyHint = "Set `service_token` to `file(\"/path/to/vpp.vpptoken\")`, the file exactly as downloaded " +
	"from Apple School Manager or Apple Business."

// vppExpiryLayout is the form `expDate` takes in a downloaded file, for
// example 2027-09-10T15:20:46+0000. RFC 3339 is accepted as well.
const vppExpiryLayout = "2006-01-02T15:04:05Z0700"

// vppToken is what a .vpptoken file says about itself. The file is the base64
// of a JSON object, readable without a key. The secret is never held here.
type vppToken struct {
	expiry    time.Time
	hasExpiry bool
}

// decodeVPPToken checks that value has the shape Jamf Pro accepts: the base64
// of a JSON object with a non-empty string `token` and, when present, a
// parseable `expDate`. Errors name the shape that is wrong and never quote the
// value.
//
// Wire evidence (EU sandbox, 2026-12-11): a value that is not base64 of a JSON
// object, including the raw JSON and a double-encoded file, is refused
// `400 INVALID_FIELD`. A well-formed envelope with a missing, empty or invalid
// `token` and an unparseable `expDate` all fail with an opaque 500
// (`ERROR_COMMUNICATING_WITH_APPLE`, or an empty body), so the plan is the only
// place a reason can be given. Jamf Pro does not check `expDate` itself: a file
// carrying a past date with a real token was accepted. Apple does, when it
// receives the token, so a file that really has expired fails at apply.
func decodeVPPToken(value string) (vppToken, error) {
	value = strings.TrimSpace(value)
	obj, err := decodeVPPEnvelope(value)
	if err != nil {
		return vppToken{}, err
	}
	token, ok := obj["token"].(string)
	if !ok || strings.TrimSpace(token) == "" {
		return vppToken{}, errors.New("the file has no `token` entry")
	}
	out := vppToken{}
	if raw, present := obj["expDate"]; present {
		s, isString := raw.(string)
		if !isString {
			return vppToken{}, errors.New("the `expDate` entry is not a date string")
		}
		expiry, err := parseVPPExpiry(s)
		if err != nil {
			return vppToken{}, errors.New("the `expDate` entry is not a date")
		}
		out.expiry, out.hasExpiry = expiry, true
	}
	return out, nil
}

func decodeVPPEnvelope(value string) (map[string]any, error) {
	if strings.HasPrefix(value, "{") {
		return nil, errors.New("the value is the decoded JSON of the file, not the file itself; " +
			"pass `file(...)` without decoding it")
	}
	raw, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return nil, errors.New("the value is not base64 text")
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		if inner, innerErr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw))); innerErr == nil && json.Valid(inner) {
			return nil, errors.New("the value is base64-encoded twice; the file is already base64, " +
				"so pass `file(...)` and do not wrap it in `filebase64(...)` or `base64encode(...)`")
		}
		return nil, errors.New("the value does not decode to a JSON object")
	}
	if obj == nil {
		return nil, errors.New("the value does not decode to a JSON object")
	}
	return obj, nil
}

func parseVPPExpiry(s string) (time.Time, error) {
	if t, err := time.Parse(vppExpiryLayout, s); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, s)
}

// serviceTokenValidator rejects a service_token with the wrong shape. It defers
// on null and unknown. Expiry is not checked here: config validation runs on
// every plan, and a token uploaded long ago, left in configuration while its
// service_token_wo_version stays put, must not start failing the day it expires.
type serviceTokenValidator struct{}

var _ validator.String = serviceTokenValidator{}

func (serviceTokenValidator) Description(context.Context) string {
	return "value must be the contents of a .vpptoken file"
}

func (v serviceTokenValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (serviceTokenValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if strings.TrimSpace(req.ConfigValue.ValueString()) == "" {
		return
	}
	if _, err := decodeVPPToken(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid service token",
			fmt.Sprintf("`service_token` is not a valid Volume Purchasing service token: %s. %s", helpers.APIErrorDetail(err), serviceTokenSupplyHint))
	}
}

// checkServiceTokenExpiry refuses a token whose file says it has expired.
//
// It runs only when the plan will upload the token: a create, or a changed
// service_token_wo_version. Checking every plan would fail a location that
// uploads nothing, the day its token lapses. An expired token cannot be
// replaced by itself, and a replacement token is a rotation that carries a new
// date, so refusing the upload loses nothing. Apple, not Jamf Pro, enforces the
// date, and reports it only as an opaque 500 after the sync wait, which is why
// the plan says it. A token that fails the structural check is left to
// serviceTokenValidator, and an unknown token or version defers to the apply.
func checkServiceTokenExpiry(ctx context.Context, now time.Time, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var token types.String
	if req.Config.GetAttribute(ctx, path.Root("service_token"), &token).HasError() || token.IsNull() || token.IsUnknown() {
		return
	}
	var planned, prior types.Int64
	if req.Plan.GetAttribute(ctx, path.Root("service_token_wo_version"), &planned).HasError() || planned.IsUnknown() {
		return
	}
	if !req.State.Raw.IsNull() {
		if req.State.GetAttribute(ctx, path.Root("service_token_wo_version"), &prior).HasError() || !serviceTokenRotated(planned, prior) {
			return
		}
	}
	decoded, err := decodeVPPToken(token.ValueString())
	if err != nil || !decoded.hasExpiry || decoded.expiry.After(now) {
		return
	}
	resp.Diagnostics.AddAttributeError(path.Root("service_token"), "Service token has expired",
		fmt.Sprintf("The token file expired on %s. Apple would refuse it. Download a current token from Apple School Manager or Apple Business.",
			decoded.expiry.UTC().Format("2006-01-02")))
}
