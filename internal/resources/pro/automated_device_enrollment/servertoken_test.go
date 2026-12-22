// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package automated_device_enrollment

import (
	"encoding/base64"
	"strings"
	"testing"
)

func appleStyle(t *testing.T) string {
	t.Helper()
	return strings.ReplaceAll(fixture("token.p7m"), "\n", "\r\n")
}

func TestServerTokenDecode_acceptsBothForms(t *testing.T) {
	raw := fixture("token.p7m")
	for name, input := range map[string]string{
		"raw LF":                raw,
		"raw CRLF":              appleStyle(t),
		"raw with trailing eol": raw + "\n\n",
		"base64":                base64.StdEncoding.EncodeToString([]byte(raw)),
		"base64 CRLF":           base64.StdEncoding.EncodeToString([]byte(appleStyle(t))),
		"base64 wrapped":        wrap(base64.StdEncoding.EncodeToString([]byte(raw)), 76),
		"base64 padded by eol":  base64.StdEncoding.EncodeToString([]byte(raw)) + "\n",
		"raw, header in caps":   strings.Replace(raw, "Content-Type:", "CONTENT-TYPE:", 1),
	} {
		t.Run(name, func(t *testing.T) {
			tok, err := decodeToken(input)
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if tok.recipient == nil {
				t.Fatal("no recipient read from an issuer-and-serial token")
			}
			if got := serialHex(tok.recipient.serial); got != "A1B2C3D4" {
				t.Errorf("serial = %s, want A1B2C3D4", got)
			}
			if got := tok.recipient.issuerCommonName; got != "Example a JSS Built-in Certificate Authority" {
				t.Errorf("issuer = %q", got)
			}
			if !strings.HasPrefix(strings.ToLower(string(tok.payload)), "mime-version") && !strings.HasPrefix(strings.ToLower(string(tok.payload)), "content-type") {
				t.Errorf("payload does not start at the MIME headers: %.20q", tok.payload)
			}
		})
	}
}

func TestServerTokenDecode_sendsTheSameBytesEitherWay(t *testing.T) {
	raw := strings.TrimSpace(appleStyle(t))
	fromRaw, err := decodeToken(raw)
	if err != nil {
		t.Fatal(err)
	}
	fromBase64, err := decodeToken(base64.StdEncoding.EncodeToString([]byte(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if string(fromRaw.payload) != string(fromBase64.payload) || string(fromRaw.payload) != raw {
		t.Error("the raw and base64 forms of one file must upload identical bytes")
	}
}

func TestServerTokenDecode_rejects(t *testing.T) {
	raw := fixture("token.p7m")
	header, body, _ := strings.Cut(raw, "\n\n")
	der, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(body), ""))
	if err != nil {
		t.Fatal(err)
	}
	notEnveloped := base64.StdEncoding.EncodeToString([]byte("0\x03\x02\x01\x01"))
	signed := "Content-Type: application/pkcs7-mime\nContent-Transfer-Encoding: base64\n\n" + base64.StdEncoding.EncodeToString([]byte("0\x0b\x06\x09\x2a\x86\x48\x86\xf7\x0d\x01\x07\x02"))
	for name, tc := range map[string]struct{ input, want string }{
		"empty":                  {"", "empty"},
		"blank":                  {" \n\t", "empty"},
		"not base64, not MIME":   {"this is not a token!", "neither the raw contents"},
		"truncated base64":       {base64.StdEncoding.EncodeToString([]byte(raw))[:101], "neither the raw contents"},
		"body without headers":   {strings.Join(strings.Fields(body), ""), "MIME headers are missing"},
		"bare DER, base64":       {base64.StdEncoding.EncodeToString(der), "MIME headers are missing"},
		"wrong media type":       {strings.Replace(raw, "application/x-pkcs7-mime", "text/plain", 1), "not application/pkcs7-mime"},
		"no content type":        {"Content-Transfer-Encoding: base64\n\n" + body, "not application/pkcs7-mime"},
		"not base64 transfer":    {strings.Replace(raw, "Content-Transfer-Encoding: base64", "Content-Transfer-Encoding: 7bit", 1), "not base64 encoded"},
		"body not base64":        {header + "\n\n!!!!", "not valid base64"},
		"body is not CMS":        {header + "\n\n" + notEnveloped, "not an enveloped"},
		"signed, not enveloped":  {signed, "not an enveloped"},
		"truncated CMS":          {header + "\n\n" + body[:60], "not an enveloped"},
		"garbage after the type": {header + "\n\n" + base64.StdEncoding.EncodeToString([]byte("not asn1 at all")), "not an enveloped"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := decodeToken(tc.input)
			if err == nil {
				t.Fatal("want an error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

func TestServerTokenDecode_errorsNeverQuoteTheInput(t *testing.T) {
	const secret = "SUPERSECRETVALUE"
	for _, input := range []string{
		secret,
		"Content-Type: application/pkcs7-mime\n" + secret + "\n\n" + secret,
		"Content-Type: " + secret + "\nContent-Transfer-Encoding: base64\n\n" + secret,
		"Content-Type: application/pkcs7-mime\nContent-Transfer-Encoding: base64\n\n" + secret,
	} {
		_, err := decodeToken(input)
		if err == nil {
			t.Fatalf("want an error for %.30q", input)
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error quotes the input: %v", err)
		}
	}
}

func TestServerTokenMatches(t *testing.T) {
	tok, err := decodeToken(fixture("token.p7m"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := parseTenantCertificate([]byte(fixture("cert.pem")))
	if err != nil {
		t.Fatal(err)
	}
	b, err := parseTenantCertificate([]byte(fixture("other_cert.pem")))
	if err != nil {
		t.Fatal(err)
	}
	if !tok.recipient.matches(a) {
		t.Errorf("token for %s should match %s", tok.recipient.describe(), a.describe())
	}
	if tok.recipient.matches(b) {
		t.Errorf("token for %s must not match %s", tok.recipient.describe(), b.describe())
	}
	sameSerialOtherIssuer := &tenantCertificate{issuerCommonName: "Another CA", serial: a.serial}
	if tok.recipient.matches(sameSerialOtherIssuer) {
		t.Error("a serial alone must not match; the issuer decides which tenant minted it")
	}
}

func TestServerTokenParseCertificate(t *testing.T) {
	pemText := fixture("cert.pem")
	if _, err := parseTenantCertificate([]byte(pemText)); err != nil {
		t.Errorf("PEM: %v", err)
	}
	if _, err := parseTenantCertificate([]byte("not a certificate")); err == nil {
		t.Error("want an error for a non-certificate")
	}
}

func TestServerTokenParseElement_boundsDepth(t *testing.T) {
	nested := []byte{}
	for range 40 {
		nested = append(nested, 0x30, 0x80)
	}
	if _, _, err := parseElement(nested, 0); err == nil {
		t.Error("want an error for pathological nesting")
	}
	if _, _, err := parseElement([]byte{0x04, 0x80, 0x00, 0x00}, 0); err == nil {
		t.Error("an indefinite length is legal only on a constructed element")
	}
}

func wrap(s string, width int) string {
	var b strings.Builder
	for len(s) > width {
		b.WriteString(s[:width])
		b.WriteString("\n")
		s = s[width:]
	}
	b.WriteString(s)
	return b.String()
}
