// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package uploadsource

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/filesources"
)

var (
	packageLabels = Labels{Noun: "package file", Attribute: "package_file_source", OpenSummary: "Error opening package binary"}
	ipaLabels     = Labels{Noun: "IPA file", Attribute: "ipa_file_source", OpenSummary: "Error reading the IPA source"}
)

func TestProblemWordsEachKindForTheConsumer(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		err         error
		wantPackage string
		wantIPA     string
	}{
		{"changed", filesources.ErrChanged, "Package file changed since the plan", "IPA file changed since the plan"},
		{"credentials", filesources.ErrCredentials, "Cannot authenticate to cloud storage", "Cannot authenticate to cloud storage"},
		{"access denied", filesources.ErrAccessDenied, "Cloud storage refused access to the package file", "Cloud storage refused access to the IPA file"},
		{"not found", filesources.ErrNotFound, "Package file not found in cloud storage", "IPA file not found in cloud storage"},
		{"unauthorized", filesources.ErrUnauthorized, "Server refused the package file download", "Server refused the IPA file download"},
		{"too large", filesources.ErrTooLarge, "Package file is over the upload size limit", "IPA file is over the upload size limit"},
		{"not configured", filesources.ErrNotConfigured, "Cloud storage source cannot be read", "Cloud storage source cannot be read"},
		{"no driver", filesources.ErrNoDriver, "Cloud storage source cannot be read", "Cloud storage source cannot be read"},
		{"no size", filesources.ErrNoSize, "Cloud storage source cannot be read", "Cloud storage source cannot be read"},
		{"anything else", errors.New("boom"), "Error opening package binary", "Error reading the IPA source"},
		{"wrapped", fmt.Errorf("reading: %w", filesources.ErrNotFound), "Package file not found in cloud storage", "IPA file not found in cloud storage"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got, _ := Problem(tc.err, packageLabels); got != tc.wantPackage {
				t.Errorf("package summary = %q, want %q", got, tc.wantPackage)
			}
			if got, _ := Problem(tc.err, ipaLabels); got != tc.wantIPA {
				t.Errorf("IPA summary = %q, want %q", got, tc.wantIPA)
			}
		})
	}
}

func TestProblemChangedDetailNamesTheAttribute(t *testing.T) {
	t.Parallel()
	_, detail := Problem(filesources.ErrChanged, ipaLabels)
	if want := "The object behind ipa_file_source was replaced"; len(detail) < len(want) || detail[:len(want)] != want {
		t.Errorf("detail = %q, want it to open with %q", detail, want)
	}
}

func TestOpenReadsALocalPathWithoutAResolver(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "app.ipa")
	if err := os.WriteFile(path, []byte("bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	file, filename, marker, cleanup, err := Open(context.Background(), nil, path, "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer cleanup()
	if filename != "app.ipa" || marker != "" || file == nil {
		t.Errorf("got file %v, name %q, marker %q; want a file named app.ipa and no marker", file, filename, marker)
	}
}

func TestOpenRefusesACloudSourceWithoutAResolver(t *testing.T) {
	t.Parallel()
	_, _, _, cleanup, err := Open(context.Background(), nil, "s3://bucket/app.ipa", "")
	cleanup()
	if !errors.Is(err, filesources.ErrNotConfigured) {
		t.Fatalf("err = %v, want ErrNotConfigured, not a missing local file", err)
	}
}

func TestPreflightLeavesLocalSourcesAlone(t *testing.T) {
	t.Parallel()
	for _, src := range []string{"/no/such/file.ipa", "https://example.invalid/app.ipa"} {
		if err := Preflight(context.Background(), nil, src, ""); err != nil {
			t.Errorf("Preflight(%q) = %v, want nil", src, err)
		}
	}
}

func TestPreflightRefusesACloudSourceWithoutAResolver(t *testing.T) {
	t.Parallel()
	if err := Preflight(context.Background(), nil, "s3://bucket/app.ipa", ""); !errors.Is(err, filesources.ErrNotConfigured) {
		t.Fatalf("err = %v, want ErrNotConfigured", err)
	}
}
