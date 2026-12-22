// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package mobile_device_app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/proclassic"
)

type uploadCall struct {
	resource, idType, id, filename string
	force                          bool
	body                           string
}

type fakeUploader struct {
	calls []uploadCall
	err   error
}

func (f *fakeUploader) UploadFileByResourceIDTypeID(_ context.Context, resource, idType, id, filename string, file io.Reader, force bool) error {
	body, _ := io.ReadAll(file)
	f.calls = append(f.calls, uploadCall{resource, idType, id, filename, force, string(body)})
	return f.err
}

type fakeDistribution struct {
	point     *pro.CloudDistributionPoint
	getErr    error
	listErr   error
	responses [][]pro.CloudDistributionPointInventoryFileInfo
	gets      int
	lists     int
	refreshes []string
	filters   []string
}

func (f *fakeDistribution) RefreshCloudDistributionPointInventoryV1(_ context.Context, fileName string) error {
	f.refreshes = append(f.refreshes, fileName)
	return nil
}

func (f *fakeDistribution) GetCloudDistributionPointV1(context.Context) (*pro.CloudDistributionPoint, error) {
	f.gets++
	return f.point, f.getErr
}

func (f *fakeDistribution) ListCloudDistributionPointFilesV1(_ context.Context, _ []string, filter string) ([]pro.CloudDistributionPointInventoryFileInfo, error) {
	f.filters = append(f.filters, filter)
	i := f.lists
	f.lists++
	if f.listErr != nil {
		return nil, f.listErr
	}
	if i >= len(f.responses) {
		i = len(f.responses) - 1
	}
	if i < 0 {
		return nil, nil
	}
	return f.responses[i], nil
}

func entry(id, status string) pro.CloudDistributionPointInventoryFileInfo {
	return pro.CloudDistributionPointInventoryFileInfo{
		FileName:     "app.ipa",
		FileObjectID: id,
		Status:       status,
		Type:         pro.CloudDistributionPointInventoryFileInfoTypeMobileDeviceApp,
	}
}

func fastPublishPoll(t *testing.T) {
	t.Helper()
	previous := publishPollInterval
	publishPollInterval = time.Millisecond
	t.Cleanup(func() { publishPollInterval = previous })
}

func TestPrepareIPA(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	file, digest := writeIPA(t, "ipa bytes")

	t.Run("hashes the file and rewinds it for the upload", func(t *testing.T) {
		t.Parallel()
		ipa, diags := prepareIPA(ctx, nil, types.StringValue(file), types.StringNull(), types.StringUnknown(), "")
		if diags.HasError() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		defer ipa.cleanup()
		if ipa.digest != digest {
			t.Errorf("digest = %q, want %q", ipa.digest, digest)
		}
		if ipa.filename != "app.ipa" {
			t.Errorf("filename = %q, want the source's base name", ipa.filename)
		}
		body, err := io.ReadAll(ipa.file)
		if err != nil || string(body) != "ipa bytes" {
			t.Errorf("file after prepare = %q, %v; want it rewound to the start", body, err)
		}
	})

	t.Run("accepts a matching checksum in either case", func(t *testing.T) {
		t.Parallel()
		hex := strings.TrimPrefix(digest, "sha256:")
		for _, declared := range []string{hex, strings.ToUpper(hex)} {
			ipa, diags := prepareIPA(ctx, nil, types.StringValue(file), types.StringValue(declared), types.StringUnknown(), "")
			if diags.HasError() {
				t.Fatalf("checksum %q refused: %v", declared, diags)
			}
			ipa.cleanup()
		}
	})

	t.Run("refuses a mismatched checksum", func(t *testing.T) {
		t.Parallel()
		ipa, diags := prepareIPA(ctx, nil, types.StringValue(file), types.StringValue(strings.Repeat("a", 64)), types.StringUnknown(), "")
		if !diags.HasError() || ipa != nil {
			t.Fatalf("a mismatched checksum must fail with nothing prepared; got %v, %v", ipa, diags)
		}
		if !strings.Contains(diags[0].Detail(), "Nothing was uploaded") {
			t.Errorf("detail %q must say nothing was uploaded", diags[0].Detail())
		}
	})

	t.Run("accepts the digest the plan showed", func(t *testing.T) {
		t.Parallel()
		ipa, diags := prepareIPA(ctx, nil, types.StringValue(file), types.StringNull(), types.StringValue(digest), "")
		if diags.HasError() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		ipa.cleanup()
	})

	t.Run("refuses a file that changed since the plan", func(t *testing.T) {
		t.Parallel()
		stale := types.StringValue("sha256:" + strings.Repeat("0", 64))
		ipa, diags := prepareIPA(ctx, nil, types.StringValue(file), types.StringNull(), stale, "")
		if !diags.HasError() || ipa != nil {
			t.Fatalf("a file that no longer matches the plan must fail with nothing prepared; got %v, %v", ipa, diags)
		}
		if diags[0].Summary() != "The IPA changed after the plan was made" {
			t.Errorf("summary = %q, want the changed-since-plan error", diags[0].Summary())
		}
	})

	t.Run("refuses an unreadable source", func(t *testing.T) {
		t.Parallel()
		if _, diags := prepareIPA(ctx, nil, types.StringValue(file+".absent"), types.StringNull(), types.StringUnknown(), ""); !diags.HasError() {
			t.Fatal("an unreadable source must fail")
		}
	})
}

func TestUploadIPA(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	file, _ := writeIPA(t, "ipa bytes")

	t.Run("always asks for publication", func(t *testing.T) {
		t.Parallel()
		ipa, _ := prepareIPA(ctx, nil, types.StringValue(file), types.StringNull(), types.StringUnknown(), "")
		defer ipa.cleanup()
		uploader := &fakeUploader{}
		r := &MobileAppResource{ipaUploader: uploader}
		if diags := r.uploadIPA(ctx, "7", ipa); diags.HasError() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		want := uploadCall{"mobiledeviceapplicationsipa", "id", "7", "app.ipa", true, "ipa bytes"}
		if len(uploader.calls) != 1 || uploader.calls[0] != want {
			t.Errorf("calls = %+v, want one %+v", uploader.calls, want)
		}
	})

	t.Run("names a file name clash", func(t *testing.T) {
		t.Parallel()
		ipa, _ := prepareIPA(ctx, nil, types.StringValue(file), types.StringNull(), types.StringUnknown(), "")
		defer ipa.cleanup()
		clash := &jamfplatform.APIResponseError{StatusCode: http.StatusConflict, Body: `An app with the filename "app.ipa" already exists.`}
		r := &MobileAppResource{ipaUploader: &fakeUploader{err: clash}}
		diags := r.uploadIPA(ctx, "7", ipa)
		if !diags.HasError() || diags[0].Summary() != "IPA file name already in use" {
			t.Fatalf("diagnostics = %v, want the file name clash", diags)
		}
		if !strings.Contains(diags[0].Detail(), "distinct file name") {
			t.Errorf("detail %q must tell the user to use a distinct file name", diags[0].Detail())
		}
	})

	t.Run("reports any other failure unchanged", func(t *testing.T) {
		t.Parallel()
		ipa, _ := prepareIPA(ctx, nil, types.StringValue(file), types.StringNull(), types.StringUnknown(), "")
		defer ipa.cleanup()
		other := &jamfplatform.APIResponseError{StatusCode: http.StatusConflict, Body: "API file upload exception"}
		r := &MobileAppResource{ipaUploader: &fakeUploader{err: other}}
		diags := r.uploadIPA(ctx, "7", ipa)
		if !diags.HasError() || diags[0].Summary() != "Error uploading the IPA" {
			t.Fatalf("diagnostics = %v, want the generic upload error", diags)
		}
	})
}

func TestIsFilenameConflict(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"the tenant-wide clash", &jamfplatform.APIResponseError{StatusCode: http.StatusConflict, Body: `An app with the filename "a.ipa" already exists.`}, true},
		{"another 409", &jamfplatform.APIResponseError{StatusCode: http.StatusConflict, Body: "API file upload exception"}, false},
		{"the same words on another status", &jamfplatform.APIResponseError{StatusCode: http.StatusBadRequest, Body: `the filename "a.ipa" already exists`}, false},
		{"a transport error", errors.New("filename already exists"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := isFilenameConflict(tc.err); got != tc.want {
				t.Errorf("isFilenameConflict = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestWaitForIPAPublication(t *testing.T) {
	ctx := context.Background()
	cloud := &pro.CloudDistributionPoint{CdnType: pro.CloudDistributionPointCdnTypeJamfCloud}

	t.Run("does not wait when the tenant has no distribution point", func(t *testing.T) {
		fastPublishPoll(t)
		dist := &fakeDistribution{point: &pro.CloudDistributionPoint{CdnType: pro.CloudDistributionPointCdnTypeNone}}
		r := &MobileAppResource{distribution: dist}
		if diags := r.waitForIPAPublication(ctx, "7", "app.ipa", ""); diags.HasError() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		if dist.lists != 0 {
			t.Errorf("inventory listed %d times, want none", dist.lists)
		}
	})

	t.Run("ignores the entry a re-upload started from", func(t *testing.T) {
		fastPublishPoll(t)
		stale := entry("7", pro.CloudDistributionPointInventoryFileInfoStatusReady)
		stale.ID = "100"
		fresh := entry("7", pro.CloudDistributionPointInventoryFileInfoStatusReady)
		fresh.ID = "101"
		dist := &fakeDistribution{point: cloud, responses: [][]pro.CloudDistributionPointInventoryFileInfo{
			{stale},
			{stale},
			{fresh},
		}}
		r := &MobileAppResource{distribution: dist}
		if diags := r.waitForIPAPublication(ctx, "7", "app.ipa", "100"); diags.HasError() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		if dist.lists != 3 {
			t.Errorf("inventory listed %d times, want 3: the stale entry must not end the wait", dist.lists)
		}
	})

	t.Run("asks the inventory to refresh for the file on every poll", func(t *testing.T) {
		fastPublishPoll(t)
		dist := &fakeDistribution{point: cloud, responses: [][]pro.CloudDistributionPointInventoryFileInfo{
			nil,
			nil,
			{entry("7", pro.CloudDistributionPointInventoryFileInfoStatusReady)},
		}}
		r := &MobileAppResource{distribution: dist}
		if diags := r.waitForIPAPublication(ctx, "7", "app.ipa", ""); diags.HasError() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		if len(dist.refreshes) != dist.lists {
			t.Errorf("refreshes = %v for %d listings, want one per listing", dist.refreshes, dist.lists)
		}
		for _, name := range dist.refreshes {
			if name != "app.ipa" {
				t.Errorf("refreshed %q, want app.ipa", name)
			}
		}
	})

	t.Run("waits through pending until ready", func(t *testing.T) {
		fastPublishPoll(t)
		dist := &fakeDistribution{point: cloud, responses: [][]pro.CloudDistributionPointInventoryFileInfo{
			nil,
			{entry("7", pro.CloudDistributionPointInventoryFileInfoStatusPending)},
			{entry("7", pro.CloudDistributionPointInventoryFileInfoStatusReady)},
		}}
		r := &MobileAppResource{distribution: dist}
		if diags := r.waitForIPAPublication(ctx, "7", "app.ipa", ""); diags.HasError() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		if dist.lists != 3 {
			t.Errorf("inventory listed %d times, want 3", dist.lists)
		}
		if want := `fileName=="app.ipa"`; dist.filters[0] != want {
			t.Errorf("filter = %q, want %q", dist.filters[0], want)
		}
	})

	t.Run("ignores the entry of another app", func(t *testing.T) {
		fastPublishPoll(t)
		dist := &fakeDistribution{point: cloud, responses: [][]pro.CloudDistributionPointInventoryFileInfo{
			{entry("8", pro.CloudDistributionPointInventoryFileInfoStatusReady)},
			{entry("7", pro.CloudDistributionPointInventoryFileInfoStatusReady)},
		}}
		r := &MobileAppResource{distribution: dist}
		if diags := r.waitForIPAPublication(ctx, "7", "app.ipa", ""); diags.HasError() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		if dist.lists != 2 {
			t.Errorf("inventory listed %d times, want 2: the first entry belongs to another app", dist.lists)
		}
	})

	t.Run("ignores an entry of another type", func(t *testing.T) {
		fastPublishPoll(t)
		wrongType := entry("7", pro.CloudDistributionPointInventoryFileInfoStatusReady)
		wrongType.Type = pro.CloudDistributionPointInventoryFileInfoTypePackage
		dist := &fakeDistribution{point: cloud, responses: [][]pro.CloudDistributionPointInventoryFileInfo{
			{wrongType},
			{entry("7", pro.CloudDistributionPointInventoryFileInfoStatusReady)},
		}}
		r := &MobileAppResource{distribution: dist}
		if diags := r.waitForIPAPublication(ctx, "7", "app.ipa", ""); diags.HasError() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		if dist.lists != 2 {
			t.Errorf("inventory listed %d times, want 2: a package with the same object id is not the app", dist.lists)
		}
	})

	t.Run("fails when publication fails", func(t *testing.T) {
		fastPublishPoll(t)
		dist := &fakeDistribution{point: cloud, responses: [][]pro.CloudDistributionPointInventoryFileInfo{
			{entry("7", pro.CloudDistributionPointInventoryFileInfoStatusError)},
		}}
		r := &MobileAppResource{distribution: dist}
		diags := r.waitForIPAPublication(ctx, "7", "app.ipa", "")
		if !diags.HasError() || diags[0].Summary() != "IPA failed to publish" {
			t.Fatalf("diagnostics = %v, want the publish failure", diags)
		}
	})

	t.Run("fails when no entry ever appears", func(t *testing.T) {
		fastPublishPoll(t)
		dist := &fakeDistribution{point: cloud}
		r := &MobileAppResource{distribution: dist}
		deadline, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		diags := r.waitForIPAPublication(deadline, "7", "app.ipa", "")
		if !diags.HasError() || diags[0].Summary() != "IPA was uploaded but its publication could not be confirmed" {
			t.Fatalf("diagnostics = %v, want the unconfirmed-publication error", diags)
		}
	})

	t.Run("fails when the entry stays pending", func(t *testing.T) {
		fastPublishPoll(t)
		dist := &fakeDistribution{point: cloud, responses: [][]pro.CloudDistributionPointInventoryFileInfo{
			{entry("7", pro.CloudDistributionPointInventoryFileInfoStatusPending)},
		}}
		r := &MobileAppResource{distribution: dist}
		deadline, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		diags := r.waitForIPAPublication(deadline, "7", "app.ipa", "")
		if !diags.HasError() || diags[0].Summary() != "IPA was uploaded but did not finish publishing" {
			t.Fatalf("diagnostics = %v, want the still-pending error", diags)
		}
	})

	t.Run("reports an unreadable distribution point", func(t *testing.T) {
		fastPublishPoll(t)
		r := &MobileAppResource{distribution: &fakeDistribution{getErr: errors.New("forbidden")}}
		if diags := r.waitForIPAPublication(ctx, "7", "app.ipa", ""); !diags.HasError() {
			t.Fatal("a failed distribution point read must fail")
		}
	})

	t.Run("reports an unreadable inventory", func(t *testing.T) {
		fastPublishPoll(t)
		r := &MobileAppResource{distribution: &fakeDistribution{point: cloud, listErr: errors.New("forbidden")}}
		if diags := r.waitForIPAPublication(ctx, "7", "app.ipa", ""); !diags.HasError() {
			t.Fatal("a failed inventory read must fail")
		}
	})
}

func TestFillPlaceholderIdentity(t *testing.T) {
	t.Parallel()

	t.Run("fills all three when none is set", func(t *testing.T) {
		t.Parallel()
		app := &proclassic.MobileDeviceApplication{General: &proclassic.MobileDeviceApplicationGeneral{}}
		fillPlaceholderIdentity(app, "build.ipa")
		if *app.General.Name != "build.ipa" || *app.General.Version != placeholderVersion || *app.General.BundleID != placeholderBundleID {
			t.Errorf("name %q, version %q, bundle id %q; want the file name and both placeholders", *app.General.Name, *app.General.Version, *app.General.BundleID)
		}
	})

	t.Run("keeps what configuration set", func(t *testing.T) {
		t.Parallel()
		name, version, bundle := "QA build", "2.0", "com.example.app"
		app := &proclassic.MobileDeviceApplication{General: &proclassic.MobileDeviceApplicationGeneral{Name: &name, Version: &version, BundleID: &bundle}}
		fillPlaceholderIdentity(app, "build.ipa")
		if *app.General.Name != "QA build" || *app.General.Version != "2.0" || *app.General.BundleID != "com.example.app" {
			t.Errorf("name %q, version %q, bundle id %q; want the configured values", *app.General.Name, *app.General.Version, *app.General.BundleID)
		}
	})

	t.Run("tolerates a payload with no general block", func(t *testing.T) {
		t.Parallel()
		fillPlaceholderIdentity(&proclassic.MobileDeviceApplication{}, "build.ipa")
	})
}

func TestIPADigestAfterRead(t *testing.T) {
	t.Parallel()
	recorded := types.StringValue("sha256:abc")
	named := func(name *string) *proclassic.MobileDeviceApplication {
		return &proclassic.MobileDeviceApplication{General: &proclassic.MobileDeviceApplicationGeneral{Ipa: &proclassic.MobileDeviceApplicationGeneralIpa{Name: name}}}
	}
	file, empty := "app.ipa", ""

	cases := []struct {
		name     string
		recorded types.String
		app      *proclassic.MobileDeviceApplication
		want     types.String
	}{
		{"an app that still reports its IPA", recorded, named(&file), recorded},
		{"an app that reports an empty IPA name", recorded, named(&empty), types.StringNull()},
		{"an app that reports no IPA element", recorded, &proclassic.MobileDeviceApplication{General: &proclassic.MobileDeviceApplicationGeneral{}}, types.StringNull()},
		{"nothing recorded stays nothing", types.StringNull(), named(&empty), types.StringNull()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ipaDigestAfterRead(tc.recorded, tc.app); !got.Equal(tc.want) {
				t.Errorf("digest = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestInventoryEntryID(t *testing.T) {
	ctx := context.Background()
	cloud := &pro.CloudDistributionPoint{CdnType: pro.CloudDistributionPointCdnTypeJamfCloud}
	held := entry("7", pro.CloudDistributionPointInventoryFileInfoStatusReady)
	held.ID = "100"
	other := entry("8", pro.CloudDistributionPointInventoryFileInfoStatusReady)
	other.ID = "200"

	t.Run("returns the id of this app's entry", func(t *testing.T) {
		r := &MobileAppResource{distribution: &fakeDistribution{point: cloud, responses: [][]pro.CloudDistributionPointInventoryFileInfo{{other, held}}}}
		if got := r.inventoryEntryID(ctx, "7", "app.ipa"); got != "100" {
			t.Errorf("id = %q, want 100", got)
		}
	})
	t.Run("is empty when there is no entry", func(t *testing.T) {
		r := &MobileAppResource{distribution: &fakeDistribution{point: cloud}}
		if got := r.inventoryEntryID(ctx, "7", "app.ipa"); got != "" {
			t.Errorf("id = %q, want empty", got)
		}
	})
	t.Run("reads nothing when the tenant has no distribution point", func(t *testing.T) {
		dist := &fakeDistribution{point: &pro.CloudDistributionPoint{CdnType: pro.CloudDistributionPointCdnTypeNone}}
		r := &MobileAppResource{distribution: dist}
		if got := r.inventoryEntryID(ctx, "7", "app.ipa"); got != "" || dist.lists != 0 {
			t.Errorf("id = %q after %d listings, want empty and none", got, dist.lists)
		}
	})
}
