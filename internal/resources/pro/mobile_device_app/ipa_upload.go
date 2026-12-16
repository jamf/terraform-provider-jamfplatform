// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package mobile_device_app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/proclassic"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/files"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/filesources"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/uploadsource"
)

// ipaUploadResource and ipaUploadIDType address the Classic file-uploads
// endpoint at an in-house app's IPA, by the app's numeric id.
const (
	ipaUploadResource = "mobiledeviceapplicationsipa"
	ipaUploadIDType   = "id"
)

// placeholderVersion and placeholderBundleID stand in for the two values the
// Classic POST refuses to create an app without ("App version is required",
// "App bundle ID is required", wire-probed 2026-12-16). The upload that follows
// replaces both from the IPA's Info.plist, and the follow-up PUT never sends
// them unless configuration does, so neither survives an apply.
const (
	placeholderVersion  = "0"
	placeholderBundleID = "pending.ipa.upload"
)

// rollbackTimeout bounds the delete that undoes a failed Create.
const rollbackTimeout = time.Minute

// publishPollInterval is how often the inventory is re-read while an uploaded
// IPA is still publishing. A variable so a test can shorten it.
var publishPollInterval = 5 * time.Second

// ipaSettleInterval is the gap between reads while the app's name is checked
// after the write, and ipaSettleReads how many consecutive reads must agree
// with the configured name before the apply moves on. ipaSettleRepairs bounds
// the writes it makes. A variable so a test can shorten the gap.
var ipaSettleInterval = 3 * time.Second

const (
	ipaSettleReads   = 2
	ipaSettleRepairs = 6
)

// ipaUploader is the part of the Classic client that uploads the file.
type ipaUploader interface {
	UploadFileByResourceIDTypeID(ctx context.Context, resource string, idType string, id string, fileFilename string, file io.Reader, forceIPAUpload bool) error
}

// distributionPoint is the part of the Pro client that reports where an
// uploaded IPA is published and whether it has been.
type distributionPoint interface {
	GetCloudDistributionPointV1(ctx context.Context) (*pro.CloudDistributionPoint, error)
	ListCloudDistributionPointFilesV1(ctx context.Context, sort []string, filter string) ([]pro.CloudDistributionPointInventoryFileInfo, error)
	RefreshCloudDistributionPointInventoryV1(ctx context.Context, fileName string) error
}

// ipaSourceLabels words the shared source diagnostics for ipa_file_source.
var ipaSourceLabels = uploadsource.Labels{
	Noun:        "IPA file",
	Attribute:   "ipa_file_source",
	OpenSummary: "Error reading the IPA source",
}

// preparedIPA is an IPA source that has been opened, hashed and checked, and is
// ready to upload. The caller must run cleanup.
type preparedIPA struct {
	file     *os.File
	filename string
	digest   string
	marker   string
	cleanup  func()
}

// prepareIPA opens ipa_file_source, hashes it, and verifies the optional
// checksum and the digest the plan showed, before Create has made the app
// record: an unreadable file, a checksum mismatch or a file that changed since
// the plan then fails the apply with nothing to roll back. The digest is of the
// bytes in the opened file, which are the bytes uploaded, and the file is
// rewound for the upload.
//
// planned is the plan's ipa_file_sha256. It is Unknown for an http(s):// source
// with no checksum, which is fetched here for the first time, and then there is
// nothing to compare.
//
// pin is the ETag marker the plan recorded for an s3:// or azblob:// object, or
// empty. The read is pinned to it, so the bytes hashed and uploaded are the
// bytes the plan described, and the marker it returns is the one for state.
func prepareIPA(ctx context.Context, sources *filesources.Resolver, source, checksum, planned types.String, pin string) (*preparedIPA, diag.Diagnostics) {
	var diags diag.Diagnostics

	file, filename, marker, cleanup, err := uploadsource.Open(ctx, sources, source.ValueString(), pin)
	if err != nil {
		cleanup()
		summary, detail := uploadsource.Problem(err, ipaSourceLabels)
		diags.AddAttributeError(ipaSourcePath, summary, detail)
		return nil, diags
	}

	digest, err := files.HashStreamSHA256(file)
	if err != nil {
		cleanup()
		diags.AddAttributeError(ipaSourcePath, "Error hashing the IPA source", helpers.APIErrorDetail(err))
		return nil, diags
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		cleanup()
		diags.AddAttributeError(ipaSourcePath, "Error rewinding the IPA source", helpers.APIErrorDetail(err))
		return nil, diags
	}

	if helpers.IsConfiguredValue(checksum) {
		declared := strings.ToLower(checksum.ValueString())
		if computed := strings.TrimPrefix(digest, files.ContentSHA256Prefix); declared != computed {
			cleanup()
			diags.AddAttributeError(ipaChecksumPath, "ipa_file_source_checksum did not match the file",
				fmt.Sprintf("Expected %s, computed %s. Nothing was uploaded.", declared, computed))
			return nil, diags
		}
	}

	if helpers.IsConfiguredValue(planned) && planned.ValueString() != "" && planned.ValueString() != digest {
		cleanup()
		diags.AddAttributeError(ipaSourcePath, "The IPA changed after the plan was made",
			fmt.Sprintf("The plan was made for %s and the file now hashes to %s. Nothing was uploaded; run the plan again.", planned.ValueString(), digest))
		return nil, diags
	}

	return &preparedIPA{file: file, filename: filename, digest: digest, marker: marker, cleanup: cleanup}, diags
}

// uploadIPA sends the prepared file to the app. It does not wait for the file
// to publish; Create and Update call waitForIPAPublication next, before they
// write the plan payload, because the server overwrites name once it has
// processed the upload.
func (r *MobileAppResource) uploadIPA(ctx context.Context, id string, ipa *preparedIPA) diag.Diagnostics {
	var diags diag.Diagnostics

	err := r.ipaUploader.UploadFileByResourceIDTypeID(ctx, ipaUploadResource, ipaUploadIDType, id, ipa.filename, ipa.file, true)
	if err != nil {
		if isFilenameConflict(err) {
			diags.AddError("IPA file name already in use",
				fmt.Sprintf("Another app already has an IPA named %q. File names are unique across the tenant. Give this app's IPA a distinct file name: %s", ipa.filename, helpers.APIErrorDetail(err)))
			return diags
		}
		diags.AddError("Error uploading the IPA", helpers.APIErrorDetail(err))
		return diags
	}
	return diags
}

// rollbackCreate deletes an app whose Create failed after the POST, on a
// context that outlives the Create deadline, which the failure may be the
// expiry of.
func (r *MobileAppResource) rollbackCreate(ctx context.Context, id string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
	defer cancel()
	if err := r.client.DeleteMobileDeviceApplicationByID(ctx, id); err != nil {
		tflog.Warn(ctx, "failed to roll back partially-created Jamf Pro mobile device app; it may be orphaned in the tenant", map[string]any{"id": id, "delete_error": err.Error()})
	}
}

// waitForIPAPublication polls the cloud distribution point inventory until the
// app's entry is READY. With no distribution point configured there is no entry
// to wait for and the upload's own answer is final.
//
// Each poll first asks the inventory to refresh for the file name, the call the
// console's Refresh action makes. Without it the inventory can go on reporting
// no entry for an uploaded file indefinitely (wire-probed 2026-12-16: an app
// stayed unpublished for 17 minutes and appeared READY a moment after a
// refresh). The refresh is best effort; a failure is left to the listing.
//
// previousEntryID is the id of the app's entry for this file name before the
// upload, or empty when there was none. A re-upload of the same file name finds
// that entry already READY, and the server writes the file's name into the app
// only once it has processed the upload, which gives the entry a new id. The
// wait therefore ignores the old entry, so the caller's PUT of the configured
// name lands after the server's own write and not before it.
//
// The entry is found by file name and then matched to the app by its object id
// and type, because the inventory keeps one entry per file name. The type is
// matched here and not in the request filter: the filter's type field is an
// integer, and a type name is refused with 400.
func (r *MobileAppResource) waitForIPAPublication(ctx context.Context, id, filename, previousEntryID string) diag.Diagnostics {
	var diags diag.Diagnostics

	point, err := r.distribution.GetCloudDistributionPointV1(ctx)
	if err != nil {
		diags.AddError("Error reading the cloud distribution point", helpers.APIErrorDetail(err))
		return diags
	}
	if point.CdnType == pro.CloudDistributionPointCdnTypeNone {
		return diags
	}

	filter := fmt.Sprintf("fileName==%q", filename)
	var status string
	pollErr := jamfplatform.PollUntil(ctx, publishPollInterval, func(pollCtx context.Context) (bool, error) {
		_ = r.distribution.RefreshCloudDistributionPointInventoryV1(pollCtx, filename)
		entries, err := r.distribution.ListCloudDistributionPointFilesV1(pollCtx, nil, filter)
		if err != nil {
			return false, err
		}
		for _, entry := range entries {
			if entry.Type == pro.CloudDistributionPointInventoryFileInfoTypeMobileDeviceApp && entry.FileObjectID == id {
				if previousEntryID != "" && entry.ID == previousEntryID {
					return false, nil
				}
				status = entry.Status
				return status != pro.CloudDistributionPointInventoryFileInfoStatusPending, nil
			}
		}
		return false, nil
	})
	switch {
	case pollErr != nil && status == "":
		diags.AddError("IPA was uploaded but its publication could not be confirmed",
			fmt.Sprintf("App %s accepted the upload, but %q never appeared in the cloud distribution point inventory: %s", id, filename, helpers.APIErrorDetail(pollErr)))
	case pollErr != nil:
		diags.AddError("IPA was uploaded but did not finish publishing",
			fmt.Sprintf("App %s accepted the upload, but %q was still %s when the wait ended: %s", id, filename, status, helpers.APIErrorDetail(pollErr)))
	case status != pro.CloudDistributionPointInventoryFileInfoStatusReady:
		diags.AddError("IPA failed to publish",
			fmt.Sprintf("App %s accepted the upload, but the cloud distribution point reports %q as %s.", id, filename, status))
	}
	return diags
}

// isFilenameConflict reports whether err is the 409 Jamf Pro answers when
// another app already holds an IPA with the same file name.
func isFilenameConflict(err error) bool {
	apiErr, ok := errors.AsType[*jamfplatform.APIResponseError](err)
	if !ok || !apiErr.HasStatus(http.StatusConflict) {
		return false
	}
	detail := strings.ToLower(helpers.APIErrorDetail(err))
	return strings.Contains(detail, "filename") && strings.Contains(detail, "already exists")
}

// fillPlaceholderIdentity gives the Classic POST the name, version and bundle id
// it requires when configuration leaves them for the IPA to supply. The name
// placeholder is the upload's file name, which the upload then replaces.
func fillPlaceholderIdentity(app *proclassic.MobileDeviceApplication, filename string) {
	if app.General == nil {
		return
	}
	if app.General.Name == nil {
		app.General.Name = &filename
	}
	if app.General.Version == nil {
		app.General.Version = new(placeholderVersion)
	}
	if app.General.BundleID == nil {
		app.General.BundleID = new(placeholderBundleID)
	}
}

// plannedIPAPin returns the marker the plan recorded for the object, to pin the
// apply's read to. Empty when the plan held none: the source is not in cloud
// storage, or the plan deferred to the apply.
func plannedIPAPin(version types.String) string {
	if version.IsNull() || version.IsUnknown() {
		return ""
	}
	return version.ValueString()
}

// settleIPAVersion gives ipa_file_source_version its value for state once an
// apply has dealt with the source. recorded is the marker of the bytes the apply
// read, and replaces whatever was planned. With nothing read, a planned value
// stands and an Unknown one becomes prior, the marker state already held, or null
// when it held none.
func settleIPAVersion(planned types.String, recorded string, prior types.String) types.String {
	switch {
	case recorded != "":
		return types.StringValue(recorded)
	case planned.IsUnknown() && !prior.IsUnknown():
		return prior
	case planned.IsUnknown():
		return types.StringNull()
	}
	return planned
}

// ipaDigestAfterRead keeps the recorded digest while Jamf Pro still reports an
// IPA on the app, and clears it when it does not. A cleared digest makes the
// next plan upload the file again. An app with no recorded digest is left alone:
// it was never uploaded from a source, and an imported or externally hosted app
// legitimately reports none.
func ipaDigestAfterRead(recorded types.String, app *proclassic.MobileDeviceApplication) types.String {
	if recorded.IsNull() || recorded.IsUnknown() || recorded.ValueString() == "" {
		return recorded
	}
	if app != nil && app.General != nil && app.General.Ipa != nil && helpers.DerefString(app.General.Ipa.Name) != "" {
		return recorded
	}
	return types.StringNull()
}

// inventoryEntryID returns the id of the app's inventory entry for filename,
// or empty when there is none, no distribution point is configured, or the
// read fails. An empty answer makes waitForIPAPublication accept any entry,
// which is right for a first upload.
func (r *MobileAppResource) inventoryEntryID(ctx context.Context, id, filename string) string {
	point, err := r.distribution.GetCloudDistributionPointV1(ctx)
	if err != nil || point.CdnType == pro.CloudDistributionPointCdnTypeNone {
		return ""
	}
	entries, err := r.distribution.ListCloudDistributionPointFilesV1(ctx, nil, fmt.Sprintf("fileName==%q", filename))
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if entry.Type == pro.CloudDistributionPointInventoryFileInfoTypeMobileDeviceApp && entry.FileObjectID == id {
			return entry.ID
		}
	}
	return ""
}

// settleIPAName confirms the app keeps the configured name after the write that
// follows an upload, and writes it again when it does not. With a distribution
// point the server processes an upload in the background and writes the file's
// name into name and display name when it finishes, and no read of the
// inventory or the app says when that is: a write made before it is overwritten
// (wire-probed 2026-12-16, Jamf Cloud, on a re-upload of an existing file name).
// It returns once ipaSettleReads consecutive reads match, or with an error when
// the name is overwritten ipaSettleRepairs times. With no distribution point
// the server writes the name before the upload returns, so there is nothing to
// settle.
func (r *MobileAppResource) settleIPAName(ctx context.Context, id string, payload *proclassic.MobileDeviceApplication) diag.Diagnostics {
	var diags diag.Diagnostics
	if payload == nil || payload.General == nil || payload.General.Name == nil {
		return diags
	}
	want := *payload.General.Name

	point, err := r.distribution.GetCloudDistributionPointV1(ctx)
	if err != nil {
		diags.AddError("Error reading the cloud distribution point", helpers.APIErrorDetail(err))
		return diags
	}
	if point.CdnType == pro.CloudDistributionPointCdnTypeNone {
		return diags
	}

	agreed, repairs := 0, 0
	for agreed < ipaSettleReads {
		select {
		case <-ctx.Done():
			diags.AddError("The app's name was not confirmed after the IPA upload", helpers.APIErrorDetail(ctx.Err()))
			return diags
		case <-time.After(ipaSettleInterval):
		}
		app, err := r.client.GetMobileDeviceApplicationByID(ctx, id)
		if err != nil {
			diags.AddError("Error reading the app after the IPA upload", helpers.APIErrorDetail(err))
			return diags
		}
		if app.General != nil && app.General.Name != nil && *app.General.Name == want {
			agreed++
			continue
		}
		agreed = 0
		repairs++
		if repairs > ipaSettleRepairs {
			diags.AddError("The app's name keeps being overwritten after the IPA upload",
				fmt.Sprintf("Jamf Pro overwrote the name of app %s with the IPA's name %d times after the provider set it to %q.", id, repairs-1, want))
			return diags
		}
		if err := r.client.UpdateMobileDeviceApplicationByID(ctx, id, payload); err != nil {
			diags.AddError("Error restoring the app's name after the IPA upload", helpers.APIErrorDetail(err))
			return diags
		}
	}
	return diags
}
