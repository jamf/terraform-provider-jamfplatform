// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package validators_test

import (
	"context"
	"encoding/asn1"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/validators"
)

// payloadBody is the settings dict from issue #326, shared by the wrapped and
// unwrapped cases so the wrapper is the only difference between them.
const payloadBody = `<dict>
	<key>PayloadContent</key>
	<array>
		<dict>
			<key>PayloadType</key>
			<string>com.apple.ManagedClient.preferences</string>
		</dict>
	</array>
</dict>`

func validatePlistDocument(t *testing.T, value types.String) validator.StringResponse {
	t.Helper()
	req := validator.StringRequest{
		Path:        path.Root("general").AtName("payloads"),
		ConfigValue: value,
	}
	resp := validator.StringResponse{}
	validators.PlistDocument().ValidateString(context.Background(), req, &resp)
	return resp
}

func TestPlistDocument_AcceptsCompleteDocuments(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		// Wire-probed 2026-08-24: Jamf Pro accepts all three forms.
		"root element only":             "<plist version=\"1.0\">\n" + payloadBody + "\n</plist>",
		"declaration and root":          "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<plist version=\"1.0\">\n" + payloadBody + "\n</plist>",
		"declaration, doctype and root": "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n<plist version=\"1\">\n" + payloadBody + "\n</plist>",
		"leading whitespace":            "\n\t<plist version=\"1.0\">" + payloadBody + "</plist>",
		"comment before root":           "<!-- built by templatefile -->\n<plist version=\"1.0\">" + payloadBody + "</plist>",
		"byte-order mark before root":   "\ufeff<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<plist version=\"1.0\">" + payloadBody + "</plist>",
	}

	for name, payload := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if resp := validatePlistDocument(t, types.StringValue(payload)); resp.Diagnostics.HasError() {
				t.Fatalf("expected no error, got: %v", resp.Diagnostics.Errors())
			}
		})
	}
}

func TestPlistDocument_RejectsFragment(t *testing.T) {
	t.Parallel()

	resp := validatePlistDocument(t, types.StringValue(payloadBody))
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected an error for a bare <dict> fragment, got none")
	}
	detail := resp.Diagnostics.Errors()[0].Detail()
	for _, want := range []string{"<dict>", "<plist version=\"1.0\">"} {
		if !strings.Contains(detail, want) {
			t.Errorf("detail should mention %q, got:\n%s", want, detail)
		}
	}
	withPath, ok := resp.Diagnostics.Errors()[0].(diag.DiagnosticWithPath)
	if !ok {
		t.Fatal("expected an attribute-scoped diagnostic")
	}
	if got := withPath.Path().String(); got != "general.payloads" {
		t.Errorf("expected the error on general.payloads, got %s", got)
	}
}

func TestPlistDocument_RejectsEmpty(t *testing.T) {
	t.Parallel()

	for name, payload := range map[string]string{"empty": "", "whitespace": " \n\t "} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			resp := validatePlistDocument(t, types.StringValue(payload))
			if !resp.Diagnostics.HasError() {
				t.Fatal("expected an error for an empty payload, got none")
			}
			if summary := resp.Diagnostics.Errors()[0].Summary(); summary != "Empty payload" {
				t.Errorf("unexpected summary: %s", summary)
			}
		})
	}
}

// TestPlistDocument_DefersWhenUnresolvable covers everything the validator must
// hand to Jamf Pro rather than reject itself: values not yet known at validate
// time, a binary plist, and markup it cannot tokenise. False-rejecting a payload
// Jamf Pro would accept is worse than letting a malformed one reach Jamf Pro.
func TestPlistDocument_DefersWhenUnresolvable(t *testing.T) {
	t.Parallel()

	cases := map[string]types.String{
		"null":                         types.StringNull(),
		"unknown":                      types.StringUnknown(),
		"binary plist":                 types.StringValue("bplist00\xd1\x01\x02"),
		"declaration only":             types.StringValue("<?xml version=\"1.0\" encoding=\"UTF-8\"?>"),
		"byte-order mark, then markup": types.StringValue("\ufeff<?xml version=\"1.0\" encoding=\"UTF-8\"?>"),
		"non-utf8 declaration":         types.StringValue("<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><plist version=\"1.0\">" + payloadBody + "</plist>"),
		"unterminated fragment":        types.StringValue("<plist version=\"1.0\"><dict>"),
	}

	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if resp := validatePlistDocument(t, value); resp.Diagnostics.HasError() {
				t.Fatalf("expected no error, got: %v", resp.Diagnostics.Errors())
			}
		})
	}
}

// signedDataContentInfo returns the DER of a CMS ContentInfo of type signedData
// (1.2.840.113549.1.7.2) wrapping content, marshalled by encoding/asn1 so the
// length encoding is real DER: short form under 128 bytes, long form above.
func signedDataContentInfo(t *testing.T, content []byte) []byte {
	t.Helper()
	der, err := asn1.Marshal(struct {
		ContentType asn1.ObjectIdentifier
		Content     asn1.RawValue `asn1:"explicit,tag:0"`
	}{
		ContentType: asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 2},
		Content:     asn1.RawValue{Tag: asn1.TagOctetString, Bytes: content},
	})
	if err != nil {
		t.Fatalf("marshalling the ContentInfo: %v", err)
	}
	return der
}

// wrapLines breaks s every width characters, the way `openssl base64` and PEM
// encoders do.
func wrapLines(s string, width int) string {
	var b strings.Builder
	for len(s) > width {
		b.WriteString(s[:width] + "\n")
		s = s[width:]
	}
	b.WriteString(s)
	return b.String()
}

// TestPlistDocument_RejectsSignedProfile pins issue #607: a signed profile is
// refused at plan time in every encoding it can reach the attribute in, with a
// message naming the cause and linking issue #545, instead of reaching Jamf Pro
// and its bare 409.
func TestPlistDocument_RejectsSignedProfile(t *testing.T) {
	t.Parallel()

	long := signedDataContentInfo(t, []byte(strings.Repeat("signed profile body ", 200)))
	short := signedDataContentInfo(t, []byte("tiny"))
	indefinite := append([]byte{0x30, 0x80, 0x06, 0x09, 0x2a, 0x86, 0x48, 0x86, 0xf7, 0x0d, 0x01, 0x07, 0x02, 0xa0, 0x80}, append([]byte(payloadBody), 0, 0, 0, 0)...)
	b64 := base64.StdEncoding.EncodeToString(long)

	cases := map[string]string{
		"base64, as filebase64 reads it":          b64,
		"base64 wrapped at 64 columns":            wrapLines(b64, 64) + "\n",
		"base64 of an indefinite-length envelope": base64.StdEncoding.EncodeToString(indefinite),
		"PEM PKCS7":              "-----BEGIN PKCS7-----\n" + wrapLines(b64, 64) + "\n-----END PKCS7-----\n",
		"PEM CMS":                "\n-----BEGIN CMS-----\n" + wrapLines(b64, 64) + "\n-----END CMS-----",
		"DER, long-form length":  string(long),
		"DER, short-form length": string(short),
		"DER, indefinite length": string(indefinite),
	}

	for name, payload := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			resp := validatePlistDocument(t, types.StringValue(payload))
			if !resp.Diagnostics.HasError() {
				t.Fatal("expected an error for a signed profile, got none")
			}
			d := resp.Diagnostics.Errors()[0]
			if got := d.Summary(); got != "Signed configuration profiles are not supported" {
				t.Errorf("unexpected summary: %s", got)
			}
			if !strings.Contains(d.Detail(), "https://github.com/jamf/terraform-provider-jamfplatform/issues/545") {
				t.Errorf("detail should link issue #545, got:\n%s", d.Detail())
			}
		})
	}
}

// TestPlistDocument_RejectsNonPlist pins the other half of issue #607: input
// that is neither markup nor a binary plist is refused at plan time. The
// base64 of an UNSIGNED profile lands here, not in the signed refusal.
func TestPlistDocument_RejectsNonPlist(t *testing.T) {
	t.Parallel()

	wrapped := "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<plist version=\"1.0\">\n" + payloadBody + "\n</plist>"
	cases := map[string]string{
		"plain text":                  "not a plist at all",
		"base64 of an unsigned plist": base64.StdEncoding.EncodeToString([]byte(wrapped)),
		"JSON":                        `{"PayloadType": "Configuration"}`,
		"a PEM certificate":           "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----",
	}

	for name, payload := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			resp := validatePlistDocument(t, types.StringValue(payload))
			if !resp.Diagnostics.HasError() {
				t.Fatal("expected an error for a non-plist payload, got none")
			}
			if got := resp.Diagnostics.Errors()[0].Summary(); got != "Payload is not a plist document" {
				t.Errorf("unexpected summary: %s", got)
			}
		})
	}
}
