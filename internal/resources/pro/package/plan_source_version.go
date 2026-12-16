// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package pkg

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/filesources"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/uploadsource"
)

// uploadDerivedAttributes are the attributes Jamf Pro derives from the uploaded
// bytes. A plan that expects the file to change leaves each of them Unknown.
var uploadDerivedAttributes = []string{"sha3_512", "sha256", "md5", "hash_value", "size"}

// markUploadDerivedUnknown leaves every attribute Jamf Pro derives from the
// uploaded bytes Unknown in the plan.
func markUploadDerivedUnknown(ctx context.Context, resp *resource.ModifyPlanResponse) {
	for _, name := range uploadDerivedAttributes {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(name), types.StringUnknown())...)
	}
}

// planSourceVersion owns the planned value of package_file_source_version and
// decides, for an s3:// or azblob:// source, whether the plan expects the
// package file to change.
//
// No attribute plan modifier carries the value. UseStateForUnknown would copy
// a null state value forward, and for a package with a local source that reads
// as "(known after apply)" on every update; the value has to be decided from
// the source and the store, which only ModifyPlan can see together.
//
// For a cloud storage source it asks the store for the object's marker, one
// metadata request, and compares it with the one in state (planMarkerVerdict).
// When the object has changed, the new marker is planned as a known value. The
// apply then reads the object pinned to that marker, so the bytes uploaded are
// the ones this plan described, or the apply fails before uploading anything.
//
// An ETag that changed under an unchanged source string adds a warning, because
// the Unknown size and hashes read as a certain re-upload when the apply may
// find the bytes unchanged.
//
// Three cases make no request or cannot use the answer:
//
//   - A source carrying ?versionId= names one immutable version. Once state
//     holds its marker for the same source string, nothing can have changed.
//   - A file_sources value the source's store needs is unknown, because it
//     derives from a resource Terraform has not created. The plan defers with a
//     warning naming the value.
//   - The object does not exist. It may be created earlier in the same apply,
//     by a resource this one depends on, so the plan defers with a warning
//     in place of failing. A mistyped name surfaces during apply.
//
// Every other failure is an error on package_file_source. A credential that
// does not work is not something an apply would fix, and skipping the check
// silently, as the local-file check does for an unreadable file, would let a
// changed object go unnoticed.
//
// Terraform runs ModifyPlan again when it applies. An object replaced between
// a saved plan and its apply therefore changes the marker this function plans,
// and Terraform reports the provider's final plan as inconsistent. A provider
// cannot intercept that; running the plan again is the remedy.
func (r *PackageResource) planSourceVersion(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	marker := path.Root("package_file_source_version")

	var source types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("package_file_source"), &source)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if source.IsUnknown() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, marker, types.StringUnknown())...)
		return
	}

	facts := uploadsource.MarkerFacts{
		Native:   isConfiguredString(source) && filesources.Native(source.ValueString()),
		Creating: req.State.Raw.IsNull(),
	}
	if !facts.Native {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, marker, types.StringNull())...)
		return
	}
	if !facts.Creating {
		var stateSource, stateMarker types.String
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("package_file_source"), &stateSource)...)
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, marker, &stateMarker)...)
		if resp.Diagnostics.HasError() {
			return
		}
		facts.SourceChanged = !stateSource.Equal(source)
		facts.StateMarker = stateMarker.ValueString()
	}

	facts, ok := uploadsource.Examine(ctx, &resp.Diagnostics, r.sources, path.Root("package_file_source"), source.ValueString(), facts, packageSourceLabels)
	if !ok {
		return
	}

	switch uploadsource.PlanMarkerVerdict(facts) {
	case uploadsource.MarkerKeep:
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, marker, types.StringValue(facts.StateMarker))...)
	case uploadsource.MarkerReplace:
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, marker, types.StringValue(facts.ObjectMarker))...)
		if !facts.Creating {
			markUploadDerivedUnknown(ctx, resp)
		}
		if !facts.Creating && !facts.SourceChanged && facts.StateMarker != "" {
			resp.Diagnostics.AddAttributeWarning(path.Root("package_file_source"), "Package file ETag changed",
				"Size and hashes show as known after apply. "+
					"The apply uploads the file only if its contents differ from what Jamf Pro holds.")
		}
	case uploadsource.MarkerDefer:
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, marker, types.StringUnknown())...)
		if !facts.Creating {
			markUploadDerivedUnknown(ctx, resp)
		}
	}
}
