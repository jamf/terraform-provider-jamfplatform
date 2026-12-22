// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package mobile_device_app

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/files"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/filesources"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/uploadsource"
)

var (
	ipaSourcePath       = path.Root("ipa_file_source")
	ipaChecksumPath     = path.Root("ipa_file_source_checksum")
	ipaSHA256Path       = path.Root("ipa_file_sha256")
	ipaVersionPath      = path.Root("ipa_file_source_version")
	generalNamePath     = path.Root("general").AtName("name")
	generalVersionPath  = path.Root("general").AtName("version")
	generalBundleIDPath = path.Root("general").AtName("bundle_id")
	generalOsTypePath   = path.Root("general").AtName("os_type")
	selfServicePath     = path.Root("self_service")
	selfServiceIconPath = selfServicePath.AtName("self_service_icon")
)

// planIPAContent plans ipa_file_sha256, which is both the record of what was
// uploaded and the signal Create and Update read to upload again, and
// ipa_file_source_version, and leaves every value an upload rewrites Unknown
// when the plan uploads.
//
// What decides whether the file changed depends on where it is, because the
// ways of knowing differ in cost and in what they prove:
//
//   - ipa_file_source_checksum, when configured, is the planned digest whatever
//     the source. The file is not read at plan time, and the apply refuses to
//     upload bytes that do not match it.
//   - A local path is hashed here, so an unreadable file fails the plan rather
//     than the apply and replacing the file at the same path shows in the plan.
//     The apply refuses to upload bytes that no longer match what the plan
//     showed.
//   - An s3:// or azblob:// object is not downloaded. One metadata request reads
//     its ETag, the plan records it in ipa_file_source_version, and an ETag that
//     differs from the recorded one plans an upload with the digest Unknown for
//     the apply to fill from the bytes it sent. The apply reads the object
//     pinned to that ETag, so the bytes uploaded are the bytes the plan
//     described, or the apply fails before uploading. An ETag is not a checksum:
//     writing the same bytes again changes it, and the file is then uploaded
//     again.
//   - An http(s):// URL is not fetched, because hashing it would download the
//     binary on every plan. The recorded digest is kept, so a change behind an
//     unchanged URL is not detected; a different URL string, or a recorded
//     digest of nothing because the last Read found the app without an IPA,
//     plans an upload.
//
// A create always uploads. Otherwise the plan uploads when the planned digest
// differs from the recorded one, or, with no planned digest, when the source
// says the file changed.
//
// An upload overwrites more than the file. Jamf Pro rewrites general.name,
// general.version, general.bundle_id and general.os_type from the IPA and
// replaces the Self Service icon with the one inside it, so each of those that
// configuration leaves unset is planned Unknown as well. version and bundle_id
// cannot be configured beside a source, and a configured name, os_type or icon
// id is written back after the upload and keeps its planned value. A name left
// unset is carried from state by an attribute plan modifier until an upload is
// planned, so it never shows as a change of its own.
//
// No attribute plan modifier carries ipa_file_source_version. UseStateForUnknown
// would copy a null state value forward, so the value is decided here, from the
// source and the store, which only ModifyPlan sees together.
//
// Removing ipa_file_source stops managing the file and clears both recorded
// values; the IPA already in Jamf Pro stays where it is.
func (r *MobileAppResource) planIPAContent(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var source types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, ipaSourcePath, &source)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if source.IsNull() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, ipaSHA256Path, types.StringNull())...)
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, ipaVersionPath, types.StringNull())...)
		return
	}
	if source.IsUnknown() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, ipaVersionPath, types.StringUnknown())...)
		planIPAUpload(ctx, req, resp, types.StringUnknown())
		return
	}

	var checksum types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, ipaChecksumPath, &checksum)...)
	if resp.Diagnostics.HasError() {
		return
	}

	src := source.ValueString()
	facts := uploadsource.MarkerFacts{Native: filesources.Native(src), Creating: req.State.Raw.IsNull()}
	var stateSource, stateDigest, stateMarker types.String
	if !facts.Creating {
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, ipaSourcePath, &stateSource)...)
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, ipaSHA256Path, &stateDigest)...)
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, ipaVersionPath, &stateMarker)...)
		if resp.Diagnostics.HasError() {
			return
		}
		facts.SourceChanged = !stateSource.Equal(source)
		facts.StateMarker = stateMarker.ValueString()
	}

	if facts.Native && !checksum.IsUnknown() {
		var ok bool
		facts, ok = uploadsource.Examine(ctx, &resp.Diagnostics, r.sources, ipaSourcePath, src, facts, ipaSourceLabels)
		if !ok {
			return
		}
	}
	verdict := uploadsource.PlanMarkerVerdict(facts)
	if checksum.IsUnknown() && facts.Native {
		verdict = uploadsource.MarkerDefer
	}

	planned := ""
	switch {
	case checksum.IsUnknown():
	case !checksum.IsNull():
		planned = files.ContentSHA256Prefix + strings.ToLower(checksum.ValueString())
	case !facts.Native && !files.URLSource(src):
		hashed, err := files.HashLocalSource(ctx, src)
		if err != nil {
			resp.Diagnostics.AddAttributeError(ipaSourcePath, "Error reading the IPA source during plan", helpers.APIErrorDetail(err))
			return
		}
		planned = hashed
	}

	recorded := stateDigest.ValueString()
	var uploads bool
	switch {
	case facts.Creating, checksum.IsUnknown():
		uploads = true
	case planned != "":
		uploads = planned != recorded
	case facts.Native:
		uploads = recorded == "" || verdict != uploadsource.MarkerKeep
	default:
		uploads = recorded == "" || src != stateSource.ValueString()
	}

	switch verdict {
	case uploadsource.MarkerKeep:
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, ipaVersionPath, types.StringValue(facts.StateMarker))...)
	case uploadsource.MarkerReplace:
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, ipaVersionPath, types.StringValue(facts.ObjectMarker))...)
	case uploadsource.MarkerDefer:
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, ipaVersionPath, types.StringUnknown())...)
	default:
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, ipaVersionPath, types.StringNull())...)
	}

	switch {
	case uploads:
		planIPAUpload(ctx, req, resp, digestOrUnknown(planned))
	case planned != "":
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, ipaSHA256Path, types.StringValue(planned))...)
	default:
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, ipaSHA256Path, stateDigest)...)
	}
}

func digestOrUnknown(digest string) types.String {
	if digest == "" {
		return types.StringUnknown()
	}
	return types.StringValue(digest)
}

// planIPAUpload plans the digest and marks every value the upload rewrites as
// unresolved, skipping any that configuration sets.
func planIPAUpload(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse, digest types.String) {
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, ipaSHA256Path, digest)...)

	var general types.Object
	resp.Diagnostics.Append(resp.Plan.GetAttribute(ctx, path.Root("general"), &general)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !general.IsNull() && !general.IsUnknown() {
		for _, p := range []path.Path{generalVersionPath, generalBundleIDPath} {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, p, types.StringUnknown())...)
		}
		unknownUnlessConfigured(ctx, req, resp, generalNamePath)
		unknownUnlessConfigured(ctx, req, resp, generalOsTypePath)
	}

	var selfService types.Object
	resp.Diagnostics.Append(resp.Plan.GetAttribute(ctx, selfServicePath, &selfService)...)
	if resp.Diagnostics.HasError() || selfService.IsNull() || selfService.IsUnknown() {
		return
	}
	icon, ok := selfService.Attributes()["self_service_icon"].(types.Object)
	if !ok || icon.IsNull() || icon.IsUnknown() {
		return
	}
	var configuredID types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, selfServiceIconPath.AtName("id"), &configuredID)...)
	if resp.Diagnostics.HasError() || !configuredID.IsNull() {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, selfServiceIconPath.AtName("id"), types.StringUnknown())...)
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, selfServiceIconPath.AtName("uri"), types.StringUnknown())...)
}

// unknownUnlessConfigured plans p Unknown when configuration leaves it unset.
func unknownUnlessConfigured(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse, p path.Path) {
	var configured types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, p, &configured)...)
	if resp.Diagnostics.HasError() || !configured.IsNull() {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, p, types.StringUnknown())...)
}
