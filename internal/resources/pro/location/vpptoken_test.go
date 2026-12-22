// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package location

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const fixtureSecret = "synthetic-secret-value"

func vppFixture(json string) string {
	return base64.StdEncoding.EncodeToString([]byte(json))
}

func TestDecodeVPPToken(t *testing.T) {
	good := `{"expDate":"2099-01-01T00:00:00+0000","token":"` + fixtureSecret + `","orgName":"Example Org"}`
	for _, tc := range []struct {
		name    string
		value   string
		wantErr string
	}{
		{"valid", vppFixture(good), ""},
		{"valid with surrounding newline", vppFixture(good) + "\n", ""},
		{"valid RFC 3339 date", vppFixture(`{"expDate":"2099-01-01T00:00:00Z","token":"x"}`), ""},
		{"valid without a date", vppFixture(`{"token":"x"}`), ""},
		{"raw JSON", good, "decoded JSON"},
		{"double encoded", vppFixture(vppFixture(good)), "twice"},
		{"not base64", "not a token!", "not base64"},
		{"base64 of text", vppFixture("hello"), "JSON object"},
		{"base64 of a JSON array", vppFixture(`["a"]`), "JSON object"},
		{"base64 of JSON null", vppFixture(`null`), "JSON object"},
		{"no token entry", vppFixture(`{"expDate":"2099-01-01T00:00:00+0000"}`), "no `token`"},
		{"empty token", vppFixture(`{"token":"  "}`), "no `token`"},
		{"token not a string", vppFixture(`{"token":5}`), "no `token`"},
		{"date not a string", vppFixture(`{"token":"x","expDate":5}`), "not a date string"},
		{"unparseable date", vppFixture(`{"token":"x","expDate":"tomorrow"}`), "not a date"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeVPPToken(tc.value)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("want no error, got %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
			}
			if strings.Contains(err.Error(), fixtureSecret) {
				t.Fatalf("error quotes the token: %v", err)
			}
		})
	}
}

func TestServiceTokenValidator(t *testing.T) {
	for _, tc := range []struct {
		name    string
		token   tftypes.Value
		wantErr bool
	}{
		{"valid", tokenSet, false},
		{"null defers", tokenNull, false},
		{"unknown defers", tokenUnknown, false},
		{"malformed", tftypes.NewValue(tftypes.String, "not a token!"), true},
		{"expired is left to ModifyPlan", tftypes.NewValue(tftypes.String, vppFixture(`{"expDate":"2001-01-01T00:00:00+0000","token":"x"}`)), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			version := versionSet
			if tc.token.IsNull() {
				version = versionNull
			}
			diags := runTokenAttributeValidators(t, tc.token, version)
			got := errorPaths(diags)
			if !tc.wantErr {
				if len(got) != 0 {
					t.Fatalf("want no error, got %v", diags)
				}
				return
			}
			if len(got) != 1 || got[0] != "service_token" {
				t.Fatalf("want one error at service_token, got %v", diags)
			}
			for _, d := range diags {
				if strings.Contains(d.Summary()+d.Detail(), "not a token!") {
					t.Fatalf("diagnostic quotes the token: %v", d)
				}
			}
		})
	}
}

func TestCheckServiceTokenExpiry(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	expired := tftypes.NewValue(tftypes.String, vppFixture(`{"expDate":"2026-01-01T00:00:00+0000","token":"`+fixtureSecret+`"}`))
	for _, tc := range []struct {
		name     string
		token    tftypes.Value
		planVer  tftypes.Value
		stateVer tftypes.Value
		create   bool
		wantErr  bool
	}{
		{"create with an expired token", expired, versionSet, versionNull, true, true},
		{"create with a current token", tokenSet, versionSet, versionNull, true, false},
		{"rotation to an expired token", expired, versionSet, tftypes.NewValue(tftypes.Number, 1), false, true},
		{"rotation to a current token", tokenSet, versionSet, tftypes.NewValue(tftypes.Number, 1), false, false},
		{"unchanged version uploads nothing", expired, versionSet, versionSet, false, false},
		{"omitted token keeps the stored one", tokenNull, versionNull, versionSet, false, false},
		{"unknown token defers", tokenUnknown, versionSet, versionNull, true, false},
		{"unknown version defers", expired, versionUnknown, versionNull, true, false},
		{"malformed token is left to the validator", tftypes.NewValue(tftypes.String, "not a token!"), versionSet, versionNull, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := tokenTestSchema(t)
			cfg := tokenTestObject(t, s, tc.token, tc.planVer)
			plan := tokenTestObject(t, s, tc.token, tc.planVer)
			state := tokenTestObject(t, s, tftypes.NewValue(tftypes.String, nil), tc.stateVer)
			if tc.create {
				state = tftypes.NewValue(s.Type().TerraformType(ctx), nil)
			}
			req := resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: s, Raw: cfg},
				Plan:   tfsdk.Plan{Schema: s, Raw: plan},
				State:  tfsdk.State{Schema: s, Raw: state},
			}
			resp := &resource.ModifyPlanResponse{Plan: req.Plan}
			checkServiceTokenExpiry(ctx, now, req, resp)

			got := errorPaths(resp.Diagnostics)
			if !tc.wantErr {
				if len(got) != 0 {
					t.Fatalf("want no error, got %v", resp.Diagnostics)
				}
				return
			}
			if len(got) != 1 || got[0] != "service_token" {
				t.Fatalf("want one error at service_token, got %v", resp.Diagnostics)
			}
			for _, d := range resp.Diagnostics {
				if strings.Contains(d.Summary()+d.Detail(), fixtureSecret) {
					t.Fatalf("diagnostic quotes the token: %v", d)
				}
			}
		})
	}
}
