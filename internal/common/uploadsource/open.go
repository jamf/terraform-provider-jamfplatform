// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package uploadsource

import (
	"context"
	"errors"
	"fmt"
	"os"
	"unicode"
	"unicode/utf8"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/files"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/filesources"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
)

// Open resolves src into a seekable file for the disk-staging upload path. It
// returns the file, the file name to fall back to, the store's marker for the
// bytes in the file, and a cleanup the caller must run.
//
// A local path and an http(s) URL go to files.OpenUploadSource, as they always
// have, and have no marker. The one URL that does not is an https URL whose
// host has a credential in the provider's file_sources.https list: the
// resolver downloads it, sending the credential to that host alone. It has no
// marker either. An s3:// or azblob:// source is copied to a temporary file by
// the provider's cloud storage resolver, with the credentials the file_sources
// block resolves to. A nil resolver refuses such a source with a named error,
// so it never falls through to the local-path branch and fails as a missing
// file.
//
// pin is the marker the plan recorded for a cloud storage object, or empty
// when the plan could not examine it. A pinned read fails with
// filesources.ErrChanged when the object has been replaced since. After a
// pinned read the marker returned is the pin itself, not the store's echo of
// it: the read succeeding is the store's word that they name the same bytes,
// and a store that spells an ETag differently on its two responses must not
// make state disagree with a marker the plan showed as known.
func Open(ctx context.Context, sources *filesources.Resolver, src, pin string) (*os.File, string, string, func(), error) {
	if sources.Authenticated(src) {
		staged, cleanup, err := sources.StageURL(ctx, src, files.DefaultMaxBytes)
		if err != nil {
			return nil, "", "", cleanup, err
		}
		return staged.File, staged.Filename, "", cleanup, nil
	}
	if !filesources.Native(src) {
		file, filename, cleanup, err := files.OpenUploadSource(ctx, src, files.DefaultMaxBytes)
		return file, filename, "", cleanup, err
	}
	staged, cleanup, err := sources.Stage(ctx, src, pin, files.DefaultMaxBytes)
	if err != nil {
		return nil, "", "", cleanup, err
	}
	if pin != "" {
		return staged.File, staged.Filename, pin, cleanup, nil
	}
	return staged.File, staged.Filename, staged.Marker, cleanup, nil
}

// Preflight examines a cloud storage source before a resource makes its
// record, and refuses what the read that follows would refuse: an object that
// is missing, out of reach, over the size limit, or no longer the one the plan
// recorded.
//
// A create makes the record first, because an upload needs its ID, and a source
// that then fails to open leaves a record with no state behind it. The next
// apply collides with that record's name. A plan that could not examine the
// object defers to the apply, so a mistyped object name arrives here; one
// metadata request before the record exists turns it into a clean failure. A
// local path or a URL is not examined.
func Preflight(ctx context.Context, sources *filesources.Resolver, src, pin string) error {
	if !filesources.Native(src) {
		return nil
	}
	attributes, err := sources.Stat(ctx, src)
	if err != nil {
		return err
	}
	if pin != "" && attributes.Marker != pin {
		return fmt.Errorf("%w: %s", filesources.ErrChanged, files.RedactSource(src))
	}
	if attributes.Size > files.DefaultMaxBytes {
		return fmt.Errorf("%w: %d bytes, over the %d byte limit", filesources.ErrTooLarge, attributes.Size, files.DefaultMaxBytes)
	}
	return nil
}

// Labels words a diagnostic for the resource that reads the source.
type Labels struct {
	// Noun names the file in running text: "package file", "IPA file".
	Noun string
	// Attribute is the configuration attribute holding the source.
	Attribute string
	// OpenSummary is the summary for a read failure with no name of its own.
	OpenSummary string
}

// capitalised returns the noun with its first letter in upper case, for the
// start of a summary. An acronym already in capitals is left as it is.
func (l Labels) capitalised() string {
	r, size := utf8.DecodeRuneInString(l.Noun)
	if r == utf8.RuneError {
		return l.Noun
	}
	return string(unicode.ToUpper(r)) + l.Noun[size:]
}

// Problem names a failure to read a source, for a diagnostic. The kinds a user
// can act on each get their own summary; the rest keep l.OpenSummary.
func Problem(err error, l Labels) (summary, detail string) {
	detail = helpers.APIErrorDetail(err)
	switch {
	case errors.Is(err, filesources.ErrChanged):
		return l.capitalised() + " changed since the plan",
			"The object behind " + l.Attribute + " was replaced after Terraform planned this change, so the plan no longer describes it, and the apply stopped without sending the replacement. Run the plan again."
	case errors.Is(err, filesources.ErrCredentials):
		return "Cannot authenticate to cloud storage", detail
	case errors.Is(err, filesources.ErrAccessDenied):
		return "Cloud storage refused access to the " + l.Noun, detail
	case errors.Is(err, filesources.ErrNotFound):
		return l.capitalised() + " not found in cloud storage", detail
	case errors.Is(err, filesources.ErrUnauthorized):
		return "Server refused the " + l.Noun + " download", detail
	case errors.Is(err, filesources.ErrTooLarge):
		return l.capitalised() + " is over the upload size limit", detail
	case errors.Is(err, filesources.ErrNotConfigured), errors.Is(err, filesources.ErrNoDriver), errors.Is(err, filesources.ErrNoSize):
		return "Cloud storage source cannot be read", detail
	}
	return l.OpenSummary, detail
}
