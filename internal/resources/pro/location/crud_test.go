// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package location

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"
)

// recordedCall is one request the stub server received.
type recordedCall struct {
	method, path, body string
}

// stubClient serves handler behind the token exchange and records every other
// request. It is local rather than testhelpers.NewMockClient because
// testhelpers reaches the provider package, which registers this one, so an
// in-package test importing it is a cycle under the acceptance build tag.
func stubClient(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) (*pro.Client, func() []recordedCall) {
	t.Helper()
	var mu sync.Mutex
	var calls []recordedCall
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/token" {
			respondJSON(w, http.StatusOK, map[string]any{"access_token": "test-token", "token_type": "Bearer", "expires_in": 3600})
			return
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, recordedCall{r.Method, r.URL.Path, string(body)})
		mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	client := pro.New(jamfplatform.NewClient(server.URL, "test-id", "test-secret", jamfplatform.WithRetryPolicy(0, 0, 0)))
	return client, func() []recordedCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]recordedCall(nil), calls...)
	}
}

// respondJSON writes body as a JSON response with the given status.
func respondJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if body != nil {
		_ = json.NewEncoder(w).Encode(body)
	}
}

// vppStub answers the three calls Update can make for location 1 and records
// every request, so a test can assert which of them Update sent. Every read
// reports a completed sync, so a rotation's sync poll returns on its first GET.
func vppStub(t *testing.T) (*VolumePurchasingLocationResource, func() []recordedCall) {
	t.Helper()
	location := map[string]any{"id": "1", "name": "vpp", "siteId": "-1", "lastSyncTime": "2026-11-30T12:00:00Z"}
	client, calls := stubClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/volume-purchasing-locations/1/reclaim"):
			respondJSON(w, http.StatusAccepted, nil)
		case strings.HasSuffix(r.URL.Path, "/volume-purchasing-locations/1"):
			respondJSON(w, http.StatusOK, location)
		default:
			respondJSON(w, http.StatusNotFound, nil)
		}
	})
	return &VolumePurchasingLocationResource{client: client}, calls
}

// runVppUpdate drives Update from a prior state holding stateVersion to a
// configuration holding token and planVersion, and returns the committed state.
func runVppUpdate(t *testing.T, r *VolumePurchasingLocationResource, stateVersion, token, planVersion tftypes.Value) VolumePurchasingLocationResourceModel {
	t.Helper()
	ctx := context.Background()
	s := tokenTestSchema(t)
	withID := func(v tftypes.Value) tftypes.Value {
		var attrs map[string]tftypes.Value
		if err := v.As(&attrs); err != nil {
			t.Fatalf("decoding object: %v", err)
		}
		attrs["id"] = tftypes.NewValue(tftypes.String, "1")
		return tftypes.NewValue(v.Type(), attrs)
	}
	state := withID(tokenTestObject(t, s, tokenNull, stateVersion))
	plan := withID(tokenTestObject(t, s, tokenNull, planVersion))
	config := withID(tokenTestObject(t, s, token, planVersion))

	resp := &resource.UpdateResponse{State: tfsdk.State{Schema: s, Raw: state.Copy()}}
	r.Update(ctx, resource.UpdateRequest{
		Config: tfsdk.Config{Schema: s, Raw: config},
		Plan:   tfsdk.Plan{Schema: s, Raw: plan},
		State:  tfsdk.State{Schema: s, Raw: state},
	}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}
	var got VolumePurchasingLocationResourceModel
	if diags := resp.State.Get(ctx, &got); diags.HasError() {
		t.Fatalf("reading committed state: %v", diags)
	}
	return got
}

// TestUpdate_OmittingBothTokenAttributesSendsNoToken pins that removing the
// token and its version from a configuration that once set them sends only the
// metadata PATCH: no serviceToken field and no reclaim (issue #608).
func TestUpdate_OmittingBothTokenAttributesSendsNoToken(t *testing.T) {
	r, calls := vppStub(t)
	got := runVppUpdate(t, r, tftypes.NewValue(tftypes.Number, 1), tokenNull, versionNull)

	for _, c := range calls() {
		if strings.HasSuffix(c.path, "/reclaim") {
			t.Errorf("Update sent %s %s; omitting both token attributes must not reclaim the location", c.method, c.path)
		}
		if strings.Contains(c.body, "serviceToken") {
			t.Errorf("Update sent a service token in %s %s; omitting both token attributes must send none", c.method, c.path)
		}
	}
	if !got.ServiceTokenWoVersion.IsNull() {
		t.Errorf("service_token_wo_version = %v, want null", got.ServiceTokenWoVersion)
	}
}

// TestUpdate_BumpedVersionSendsToken is the control for the test above: a
// changed version sends the configured token and reclaims the location, so the
// stub can see both when they happen.
func TestUpdate_BumpedVersionSendsToken(t *testing.T) {
	r, calls := vppStub(t)
	got := runVppUpdate(t, r, tftypes.NewValue(tftypes.Number, 1), tokenSet, versionSet)

	sent, reclaimed := false, false
	for _, c := range calls() {
		if c.method == http.MethodPatch && strings.Contains(c.body, "serviceToken") {
			sent = true
		}
		if c.method == http.MethodPost && strings.HasSuffix(c.path, "/reclaim") {
			reclaimed = true
		}
	}
	if !sent || !reclaimed {
		t.Errorf("Update sent token=%v reclaimed=%v, want both; calls: %v", sent, reclaimed, calls())
	}
	if !got.ServiceTokenWoVersion.Equal(types.Int64Value(2)) {
		t.Errorf("service_token_wo_version = %v, want 2", got.ServiceTokenWoVersion)
	}
}
