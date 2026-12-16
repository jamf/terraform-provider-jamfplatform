// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

//go:build acceptance

package testhelpers

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// EnvClassicIPAPath names an in-house app archive the acceptance tests upload.
// It is the variable the Jamf Platform Go SDK's own upload test reads, so one
// value serves both repositories. The file is read, never modified, and never
// committed: every test copies it into its own temporary directory under a name
// that no other run uses, because Jamf Pro holds an IPA's file name unique
// across the tenant.
const EnvClassicIPAPath = "JAMFPLATFORM_ACC_CLASSIC_IPA_PATH"

// ClassicIPA is a copy of the fixture archive in a temporary directory.
type ClassicIPA struct {
	// Path is the copy's location. Its base name is unique to the run.
	Path string
	// Name is that base name, which Jamf Pro stores as the app's IPA file name.
	Name string

	content []byte
}

// RequireClassicIPA copies the archive EnvClassicIPAPath names into a temporary
// directory under a name unique to this run, or skips the test when the variable
// is unset.
//
// It is a skip everywhere, in a pipeline too, and the helper is deliberately not
// named AccPreCheck*, so internal/conformance/acc_lanes_test.go does not demand
// a require token that would promote the skip to a lane failure: the archive is a
// signed in-house build that cannot live in the repository, and CI does not
// carry one. A set variable that names a file that cannot be read fails.
func RequireClassicIPA(t *testing.T) *ClassicIPA {
	t.Helper()
	source := AccEnv(EnvClassicIPAPath)
	if source == "" {
		t.Skipf("skipping: %s names no in-house app archive to upload", EnvClassicIPAPath)
	}
	content, err := os.ReadFile(source)
	if err != nil {
		t.Fatalf("reading %s=%q: %v", EnvClassicIPAPath, source, err)
	}
	ipa := &ClassicIPA{Name: fmt.Sprintf("tf-acc-%s.ipa", runSuffix()), content: content}
	ipa.Path = filepath.Join(t.TempDir(), ipa.Name)
	ipa.write(t, content)
	return ipa
}

func (c *ClassicIPA) write(t *testing.T, content []byte) {
	t.Helper()
	if err := os.WriteFile(c.Path, content, 0o600); err != nil {
		t.Fatalf("writing %s: %v", c.Path, err)
	}
}

// Bytes returns the archive as it was copied.
func (c *ClassicIPA) Bytes() []byte { return c.content }

// Rewrite replaces the file at the same path with Variant(tag).
func (c *ClassicIPA) Rewrite(t *testing.T, tag string) {
	t.Helper()
	c.write(t, c.Variant(t, tag))
}

// Variant returns an archive whose bytes differ from the original and whose
// contents do not: it sets the archive comment, which ZIP readers ignore, so
// Jamf Pro still reads the same Info.plist. Each distinct tag gives a distinct
// digest.
func (c *ClassicIPA) Variant(t *testing.T, tag string) []byte {
	t.Helper()
	const eocdSignature = 0x06054b50
	const eocdFixedSize = 22

	end := bytes.LastIndex(c.content, binary.LittleEndian.AppendUint32(nil, eocdSignature))
	if end < 0 || len(c.content)-end < eocdFixedSize {
		t.Fatalf("%s has no ZIP end-of-central-directory record to attach a comment to", c.Name)
	}
	variant := append([]byte(nil), c.content[:end+eocdFixedSize]...)
	binary.LittleEndian.PutUint16(variant[end+eocdFixedSize-2:], uint16(len(tag)))
	return append(variant, tag...)
}
