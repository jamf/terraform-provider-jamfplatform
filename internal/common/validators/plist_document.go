// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package validators

import (
	"context"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// plistWrapperExample is the wrapper the remediation text tells users to add.
// `version="1.0"` is Apple's canonical value; Jamf Pro stores it as `1` and the
// payload mask normalises the difference, so either authored form is fine.
const plistWrapperExample = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
  …your existing content…
</plist>`

// PlistDocument checks that a string attribute holds a complete plist document
// — one whose root element is `<plist>` — rather than a bare fragment such as a
// lone `<dict>…</dict>`.
//
// Why this exists: Jamf Pro's configuration-profile endpoints reject a fragment
// with HTTP 409 "Unable to update the database", which tells the user nothing
// about the actual mistake. Wire-probed against a live tenant 2026-08-24
// (issue #326): the same payload is accepted the moment a `<plist>` root is
// added, and the root element alone is sufficient — the XML declaration and the
// DOCTYPE are both optional. So the root element is the gate, and neither of the
// other two is checked.
//
// What it accepts, refuses and defers, in the order it checks:
//
//   - Null and unknown values are deferred per STYLE_GUIDE §Config-time
//     validators MUST defer on unknown values.
//   - An empty or whitespace-only payload is refused.
//   - A binary plist (`bplist00`) is accepted: it carries no XML root element to
//     inspect.
//   - A signed profile is refused (issue #607): a CMS / PKCS #7 signedData
//     envelope as PEM (`-----BEGIN PKCS7-----`, `-----BEGIN CMS-----`), as the
//     base64 text `filebase64()` produces, or as the DER bytes. Jamf Pro answers
//     a signed payload with the same bare `409 Unable to update the database` as a
//     fragment (reported in #607, provider 1.10.0), and the provider does not
//     unwrap one (issue #545). This runs ahead
//     of the XML tokenizer, which in non-strict mode can find an element in
//     arbitrary binary.
//   - A payload whose first element is `<plist>` is accepted; any other first
//     element is a fragment and refused.
//   - A payload that starts with `<` (after whitespace and a byte-order mark) but
//     holds no element the tokenizer can reach, such as a lone XML declaration,
//     is deferred to Jamf Pro: it is malformed XML, and false-rejecting a payload
//     Jamf Pro would have accepted is worse than passing a broken one through.
//   - Anything else is not a plist document at all (issue #607: plain text, or an
//     unsigned profile passed through `filebase64()`) and is refused. Jamf Pro
//     answers it with the same bare 409.
//
// Why plan time and not create time: a fragment used to fail on create yet
// succeed on update, which reads as a create/update difference in Jamf Pro but
// is not one — a raw PUT of the same fragment to an existing profile 409s
// identically (wire-probed 2026-08-24). The asymmetry was ours.
// payloadhelpers.InjectTopLevelIdentifierValues returns early on create (no
// identifiers to inject yet) and sends the authored bytes untouched — still the
// case for the macOS resource; the mobile device resource now strips the
// top-level identifiers instead, which parses too — but on update it parses
// the payload — plisthelpers.ParsePlist accepts a bare dict fragment — and
// re-encodes it, and the encoder always emits a whole document. So update
// silently repaired the payload and create could not. Gating in the
// schema closes that gap from both directions: the fragment never reaches
// either path, so neither can disagree about it again.
func PlistDocument() validator.String {
	return plistDocumentValidator{}
}

type plistDocumentValidator struct{}

// Description returns a plain-text description of the validator.
func (plistDocumentValidator) Description(_ context.Context) string {
	return "value must be a complete plist document whose root element is <plist>."
}

// MarkdownDescription returns the markdown description of the validator.
func (v plistDocumentValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

// ValidateString implements validator.String.
func (plistDocumentValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	raw := req.ConfigValue.ValueString()
	if strings.TrimSpace(raw) == "" {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Empty payload",
			"The payload is empty. Supply the plist document describing the settings this profile delivers.",
		)
		return
	}
	if strings.HasPrefix(raw, "bplist00") {
		return
	}
	if isSignedProfile(raw) {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Signed configuration profiles are not supported",
			"The payload is a signed configuration profile. Use the unsigned plist document instead. "+
				"Support for signed profiles is tracked at "+signedProfilesIssueURL+".",
		)
		return
	}

	root, ok := xmlRootElement(raw)
	if !ok {
		if startsLikeXML(raw) {
			return
		}
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Payload is not a plist document",
			"The payload must be a plist document: the XML text of a .mobileconfig file, as file() reads it.",
		)
		return
	}
	if root == "plist" {
		return
	}
	resp.Diagnostics.AddAttributeError(
		req.Path,
		"Payload is not a complete plist document",
		fmt.Sprintf(
			"The payload starts with <%s>, so it is a fragment rather than a whole plist document. "+
				"Jamf Pro refuses a fragment with \"Unable to update the database\" and reports nothing more specific.\n\n"+
				"Wrap the payload:\n\n%s",
			root, plistWrapperExample,
		),
	)
}

// signedProfilesIssueURL is the issue tracking support for signed configuration
// profiles, linked from the refusal.
const signedProfilesIssueURL = "https://github.com/jamf/terraform-provider-jamfplatform/issues/545"

// signedDataOID is the DER encoding, tag and length included, of the object
// identifier 1.2.840.113549.1.7.2: CMS / PKCS #7 signedData, the content type a
// signed configuration profile's ContentInfo carries.
const signedDataOID = "\x06\x09\x2a\x86\x48\x86\xf7\x0d\x01\x07\x02"

// base64SniffLength is how many base64 characters isSignedProfile decodes: 24
// characters are 18 bytes, enough for a SEQUENCE tag, the longest length prefix
// (five bytes) and signedDataOID.
const base64SniffLength = 24

// isSignedProfile reports whether raw is a CMS signedData envelope in any of the
// three encodings a signed .mobileconfig reaches a string attribute in: PEM, the
// base64 text of filebase64(), or the DER bytes themselves. Only the prefix of
// the base64 form is decoded, so a large payload costs nothing extra.
func isSignedProfile(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "-----BEGIN PKCS7-----") || strings.HasPrefix(trimmed, "-----BEGIN CMS-----") {
		return true
	}
	if beginsSignedData(trimmed) {
		return true
	}
	if strings.HasPrefix(trimmed, "<") {
		return false
	}
	compact := strings.Join(strings.Fields(trimmed), "")
	if len(compact) > base64SniffLength {
		compact = compact[:base64SniffLength]
	}
	decoded, err := base64.StdEncoding.DecodeString(compact)
	return err == nil && beginsSignedData(string(decoded))
}

// beginsSignedData reports whether der opens a DER or BER ContentInfo whose
// content type is signedData: a SEQUENCE (0x30) with a short, long-form or BER
// indefinite length, immediately followed by signedDataOID. The indefinite form
// is matched because a streaming CMS encoder writes it.
func beginsSignedData(der string) bool {
	if len(der) < 2 || der[0] != 0x30 {
		return false
	}
	offset := 2
	if length := der[1]; length > 0x80 {
		offset += int(length & 0x7f)
	}
	return offset <= len(der) && strings.HasPrefix(der[offset:], signedDataOID)
}

// startsLikeXML reports whether raw's first character, after whitespace and a
// UTF-8 byte-order mark, opens markup.
func startsLikeXML(raw string) bool {
	return strings.HasPrefix(strings.TrimLeftFunc(raw, func(r rune) bool {
		return unicode.IsSpace(r) || r == '\uFEFF'
	}), "<")
}

// xmlRootElement returns the local name of the first element in raw. ok is false
// when raw holds no element or cannot be tokenised, in which case the caller
// defers when raw starts like markup and refuses it otherwise — see
// PlistDocument's contract.
func xmlRootElement(raw string) (name string, ok bool) {
	dec := xml.NewDecoder(strings.NewReader(raw))
	// Accept any declared encoding. Only element names are read, and those are
	// ASCII in every plist, so decoding the bytes as-is is sufficient. Without
	// this, `encoding="ISO-8859-1"` makes Token fail and the whole payload would
	// be deferred for a reason unrelated to its structure.
	dec.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }
	// Jamf payloads reference Apple's DTD by URL; entity resolution is not
	// needed to find the root element and must never trigger a network fetch.
	dec.Strict = false
	for {
		tok, err := dec.Token()
		if err != nil {
			return "", false
		}
		if start, isStart := tok.(xml.StartElement); isStart {
			return start.Name.Local, true
		}
	}
}
