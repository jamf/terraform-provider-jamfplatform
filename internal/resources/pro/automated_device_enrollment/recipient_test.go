// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package automated_device_enrollment

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

type fakePublicKey struct {
	key   string
	err   error
	calls int
}

func (f *fakePublicKey) GetDeviceEnrollmentPublicKeyV1(context.Context) ([]byte, error) {
	f.calls++
	return []byte(f.key), f.err
}

func TestServerTokenAttribute_acceptsEitherForm(t *testing.T) {
	raw := fixture("token.p7m")
	for name, token := range map[string]string{
		"raw":    raw,
		"base64": base64.StdEncoding.EncodeToString([]byte(raw)),
	} {
		t.Run(name, func(t *testing.T) {
			if diags := runTokenAttributeValidators(t, tftypes.NewValue(tftypes.String, token), versionSet); diags.HasError() {
				t.Fatalf("want no error, got %v", diags)
			}
		})
	}
}

func TestServerTokenAttribute_rejectsWhatIsNotAToken(t *testing.T) {
	const secret = "c3VwZXItc2VjcmV0"
	for name, token := range map[string]string{
		"base64 of arbitrary text": base64.StdEncoding.EncodeToString([]byte("token")),
		"plain text":               "not a token",
		"body without headers":     strings.Join(strings.Fields(strings.SplitN(fixture("token.p7m"), "\n\n", 2)[1]), ""),
		"a secret-looking string":  secret,
	} {
		t.Run(name, func(t *testing.T) {
			diags := runTokenAttributeValidators(t, tftypes.NewValue(tftypes.String, token), versionSet)
			got := errorPaths(diags)
			if len(got) != 1 || got[0] != "server_token" {
				t.Fatalf("want one error at server_token, got %v", diags)
			}
			if strings.Contains(diags.Errors()[0].Detail(), token) {
				t.Error("the diagnostic quotes the token")
			}
		})
	}
}

// TestCheckServerTokenRecipient pins when the tenant check runs and what it
// says. The unknown rows are the ones config validators get wrong: an unknown
// token or version must defer, not fail.
func TestCheckServerTokenRecipient(t *testing.T) {
	ctx := context.Background()
	own, other := fixture("cert.pem"), fixture("other_cert.pem")
	priorVersion := tftypes.NewValue(tftypes.Number, 1)
	for _, tc := range []struct {
		name         string
		token        tftypes.Value
		version      tftypes.Value
		priorVersion *tftypes.Value
		key          string
		lookupErr    error
		destroy      bool
		wantCalls    int
		wantError    bool
		wantWarning  bool
	}{
		{name: "create for this tenant", token: tokenSet, version: versionSet, key: own, wantCalls: 1},
		{name: "create for another tenant", token: tokenSet, version: versionSet, key: other, wantCalls: 1, wantError: true},
		{name: "rotation for another tenant", token: tokenSet, version: versionSet, priorVersion: &priorVersion, key: other, wantCalls: 1, wantError: true},
		{name: "update without rotation does not look", token: tokenSet, version: priorVersion, priorVersion: &priorVersion, key: other},
		{name: "update omitting the token does not look", token: tokenNull, version: versionNull, priorVersion: &priorVersion, key: other},
		{name: "unknown token defers", token: tokenUnknown, version: versionSet, key: other},
		{name: "unknown version defers", token: tokenSet, version: versionUnknown, key: other},
		{name: "destroy is left alone", token: tokenSet, version: versionSet, key: other, destroy: true},
		{name: "a malformed token is the validator's to report", token: tftypes.NewValue(tftypes.String, "garbage"), version: versionSet, key: other},
		{name: "lookup failure warns", token: tokenSet, version: versionSet, lookupErr: errors.New("403 forbidden"), wantCalls: 1, wantWarning: true},
		{name: "unreadable certificate warns", token: tokenSet, version: versionSet, key: "not a certificate", wantCalls: 1, wantWarning: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := tokenTestSchema(t)
			planObj := tokenTestObject(t, s, tc.token, tc.version)
			root := s.Type().TerraformType(ctx)
			req := resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: s, Raw: planObj},
				Plan:   tfsdk.Plan{Schema: s, Raw: planObj},
				State:  tfsdk.State{Schema: s, Raw: tftypes.NewValue(root, nil)},
			}
			if tc.priorVersion != nil {
				req.State.Raw = tokenTestObject(t, s, tokenNull, *tc.priorVersion)
			}
			if tc.destroy {
				req.Plan.Raw = tftypes.NewValue(root, nil)
			}
			fake := &fakePublicKey{key: tc.key, err: tc.lookupErr}
			resp := &resource.ModifyPlanResponse{Plan: req.Plan}
			checkServerTokenRecipient(ctx, fake, req, resp)

			if fake.calls != tc.wantCalls {
				t.Errorf("public key lookups = %d, want %d", fake.calls, tc.wantCalls)
			}
			if got := resp.Diagnostics.HasError(); got != tc.wantError {
				t.Errorf("error = %v, want %v: %v", got, tc.wantError, resp.Diagnostics)
			}
			if got := warnings(resp.Diagnostics) > 0; got != tc.wantWarning {
				t.Errorf("warning = %v, want %v: %v", got, tc.wantWarning, resp.Diagnostics)
			}
			if tc.wantError {
				paths := errorPaths(resp.Diagnostics)
				if len(paths) != 1 || paths[0] != "server_token" {
					t.Errorf("want one error at server_token, got %v", paths)
				}
				detail := resp.Diagnostics.Errors()[0].Detail()
				if !strings.Contains(detail, "A1B2C3D4") || !strings.Contains(detail, "B27D880E") {
					t.Errorf("the error should name both certificate serials: %s", detail)
				}
			}
		})
	}
}

func warnings(diags diag.Diagnostics) int {
	n := 0
	for _, d := range diags {
		if d.Severity() == diag.SeverityWarning {
			n++
		}
	}
	return n
}
