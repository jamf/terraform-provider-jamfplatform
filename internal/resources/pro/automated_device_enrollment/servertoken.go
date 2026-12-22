// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

// Inspection of the server token file that Apple School Manager and Apple Business issue for an
// MDM server, without decrypting it.
//
// The file is an S/MIME message: four MIME headers, then a base64 body holding a CMS EnvelopedData
// structure encrypted to the certificate Jamf Pro handed to Apple. Nothing in it can be read without
// Jamf Pro's private key, which no API exports, so every check here is structural. Probing the
// service established what it accepts: the MIME wrapper is required (the body alone, and its decoded
// DER, both fail with 500 INVALID_FILE), and CRLF versus LF line endings make no difference. A token
// encrypted to another tenant's key fails with the same 500 INVALID_FILE as a malformed file, which
// is why [tokenRecipient] exists: the encrypted-to certificate is named in the clear, and comparing it
// with the tenant's own certificate is the only way to give that failure a name.
//
// Apple's files encode the CMS structure in BER with indefinite lengths, which encoding/asn1 (DER
// only) rejects, so this file walks the structure with a small BER reader and hands the
// definite-length leaves (the issuer name, the serial number) back to encoding/asn1.
//
// Error messages never quote the input. The value is a secret, and the standard library's own parse
// errors would echo the offending line.

package automated_device_enrollment

import (
	"bytes"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"mime"
	"net/mail"
	"strings"
)

const (
	maxTokenBytes = 1 << 20
	maxBERDepth   = 16
	maxHeaderName = 64
)

var oidEnvelopedData = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 3}

// tokenRecipient names the certificate a token is encrypted to, as the token states it.
type tokenRecipient struct {
	issuerCommonName string
	serial           *big.Int
}

// serverToken is a validated server token.
type serverToken struct {
	// payload is the S/MIME message to upload, exactly as Apple issued it.
	payload []byte
	// recipient is nil when the token carries no issuer-and-serial recipient to compare.
	recipient *tokenRecipient
}

// tenantCertificate is the tenant's own public-key certificate, reduced to what identifies it.
type tenantCertificate struct {
	issuerCommonName string
	serial           *big.Int
}

// decodeToken accepts either form a configuration can supply, the raw contents of the .p7m file or the
// base64 encoding of them, and checks that the result is an enveloped S/MIME message.
//
// The form is told apart by the file's own first line being a MIME header, which no base64 string can
// be because base64 has no colon, never by a failed base64 decode. A mistyped base64 string is
// therefore reported as one instead of being uploaded as if it were a raw file. Apple's files open
// with Content-Type; other tools open with MIME-Version.
func decodeToken(raw string) (*serverToken, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("the value is empty")
	}
	if len(trimmed) > maxTokenBytes {
		return nil, errors.New("the value is too large to be a server token")
	}
	var message []byte
	if startsWithMIMEHeader(trimmed) {
		message = []byte(trimmed)
	} else {
		decoded, err := base64.StdEncoding.DecodeString(trimmed)
		if err != nil {
			return nil, errors.New("the value is neither the raw contents of the .p7m file, which starts with MIME headers such as `Content-Type:`, nor valid base64 of it")
		}
		message = decoded
	}
	recipient, err := inspect(message)
	if err != nil {
		return nil, err
	}
	return &serverToken{payload: message, recipient: recipient}, nil
}

func startsWithMIMEHeader(s string) bool {
	colon := strings.IndexByte(s, ':')
	if colon < 1 || colon > maxHeaderName {
		return false
	}
	for _, r := range s[:colon] {
		if r != '-' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return false
		}
	}
	return true
}

// parseTenantCertificate reads the tenant's public-key certificate, PEM or DER.
func parseTenantCertificate(data []byte) (*tenantCertificate, error) {
	der := data
	if block, _ := pem.Decode(data); block != nil {
		der = block.Bytes
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, errors.New("the public key is not an X.509 certificate")
	}
	return &tenantCertificate{issuerCommonName: cert.Issuer.CommonName, serial: cert.SerialNumber}, nil
}

// Matches reports whether the token is encrypted to the certificate.
func (r *tokenRecipient) matches(c *tenantCertificate) bool {
	return r.serial.Cmp(c.serial) == 0 && r.issuerCommonName == c.issuerCommonName
}

// serialHex renders a certificate serial the way Jamf Pro and openssl print it.
func serialHex(serial *big.Int) string {
	return strings.ToUpper(serial.Text(16))
}

func inspect(message []byte) (*tokenRecipient, error) {
	msg, err := mail.ReadMessage(bytes.NewReader(message))
	if err != nil {
		return nil, errors.New("the contents are not an S/MIME message: the MIME headers are missing, and Jamf Pro rejects the body on its own")
	}
	mediaType, _, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || (mediaType != "application/pkcs7-mime" && mediaType != "application/x-pkcs7-mime") {
		return nil, errors.New("the Content-Type is not application/pkcs7-mime, so this is not a server token file")
	}
	if !strings.EqualFold(strings.TrimSpace(msg.Header.Get("Content-Transfer-Encoding")), "base64") {
		return nil, errors.New("the S/MIME body is not base64 encoded")
	}
	body, err := io.ReadAll(io.LimitReader(msg.Body, maxTokenBytes))
	if err != nil {
		return nil, errors.New("the S/MIME body could not be read")
	}
	der, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(string(body)), ""))
	if err != nil {
		return nil, errors.New("the S/MIME body is not valid base64")
	}
	return recipientOf(der)
}

func recipientOf(der []byte) (*tokenRecipient, error) {
	notEnveloped := errors.New("the S/MIME body is not an enveloped (encrypted) CMS message")
	root, _, err := parseElement(der, 0)
	if err != nil || !root.is(0, 16) || len(root.children) < 2 {
		return nil, notEnveloped
	}
	var oid asn1.ObjectIdentifier
	if rest, err := asn1.Unmarshal(root.children[0].raw, &oid); err != nil || len(rest) != 0 || !oid.Equal(oidEnvelopedData) {
		return nil, notEnveloped
	}
	explicit := root.children[1]
	if !explicit.is(2, 0) || len(explicit.children) != 1 {
		return nil, notEnveloped
	}
	envelope := explicit.children[0]
	if !envelope.is(0, 16) || len(envelope.children) < 3 || !envelope.children[1].is(0, 17) {
		return nil, notEnveloped
	}
	recipients := envelope.children[1].children
	if len(recipients) == 0 {
		return nil, errors.New("the enveloped message names no recipient, so no certificate could ever decrypt it")
	}
	for _, info := range recipients {
		if r := issuerAndSerial(info); r != nil {
			return r, nil
		}
	}
	return nil, nil
}

func issuerAndSerial(info element) *tokenRecipient {
	if !info.is(0, 16) || len(info.children) < 2 {
		return nil
	}
	rid := info.children[1]
	if !rid.is(0, 16) || len(rid.children) != 2 {
		return nil
	}
	var name pkix.RDNSequence
	if rest, err := asn1.Unmarshal(rid.children[0].raw, &name); err != nil || len(rest) != 0 {
		return nil
	}
	var subject pkix.Name
	subject.FillFromRDNSequence(&name)
	var serial *big.Int
	if rest, err := asn1.Unmarshal(rid.children[1].raw, &serial); err != nil || len(rest) != 0 || serial == nil {
		return nil
	}
	return &tokenRecipient{issuerCommonName: subject.CommonName, serial: serial}
}

// element is one BER tag-length-value, with its children parsed when it is constructed.
type element struct {
	class       int
	number      int
	constructed bool
	raw         []byte
	children    []element
}

func (e element) is(class, number int) bool {
	return e.class == class && e.number == number
}

var errBER = errors.New("malformed BER")

// parseElement reads one element from the front of data and returns it with the bytes after it.
// Indefinite lengths are legal only on constructed elements and end at an end-of-contents marker.
func parseElement(data []byte, depth int) (element, []byte, error) {
	if depth > maxBERDepth || len(data) < 2 {
		return element{}, nil, errBER
	}
	first := data[0]
	e := element{class: int(first >> 6), number: int(first & 0x1f), constructed: first&0x20 != 0}
	pos := 1
	if e.number == 0x1f {
		e.number = 0
		for {
			if pos >= len(data) || pos > 4 {
				return element{}, nil, errBER
			}
			b := data[pos]
			pos++
			e.number = e.number<<7 | int(b&0x7f)
			if b&0x80 == 0 {
				break
			}
		}
	}
	if pos >= len(data) {
		return element{}, nil, errBER
	}
	lengthByte := data[pos]
	pos++
	switch {
	case lengthByte == 0x80:
		if !e.constructed {
			return element{}, nil, errBER
		}
		rest := data[pos:]
		for {
			if len(rest) >= 2 && rest[0] == 0 && rest[1] == 0 {
				rest = rest[2:]
				break
			}
			child, next, err := parseElement(rest, depth+1)
			if err != nil {
				return element{}, nil, err
			}
			e.children = append(e.children, child)
			rest = next
		}
		e.raw = data[:len(data)-len(rest)]
		return e, rest, nil
	case lengthByte < 0x80:
		return finishDefinite(e, data, pos, int(lengthByte), depth)
	default:
		n := int(lengthByte & 0x7f)
		if n > 4 || pos+n > len(data) {
			return element{}, nil, errBER
		}
		length := 0
		for _, b := range data[pos : pos+n] {
			length = length<<8 | int(b)
		}
		return finishDefinite(e, data, pos+n, length, depth)
	}
}

func finishDefinite(e element, data []byte, contentStart, length, depth int) (element, []byte, error) {
	if length < 0 || contentStart+length > len(data) {
		return element{}, nil, errBER
	}
	content := data[contentStart : contentStart+length]
	if e.constructed {
		for len(content) > 0 {
			child, next, err := parseElement(content, depth+1)
			if err != nil {
				return element{}, nil, err
			}
			e.children = append(e.children, child)
			content = next
		}
	}
	e.raw = data[:contentStart+length]
	return e, data[contentStart+length:], nil
}

// describe renders a recipient for a diagnostic.
func (r *tokenRecipient) describe() string {
	return fmt.Sprintf("serial %s, issued by %q", serialHex(r.serial), r.issuerCommonName)
}

// describe renders a certificate for a diagnostic.
func (c *tenantCertificate) describe() string {
	return fmt.Sprintf("serial %s, issued by %q", serialHex(c.serial), c.issuerCommonName)
}
