// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package automated_device_enrollment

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

// adeStub answers the four calls Update can make for instance 1 and records
// every request, so a test can assert which of them Update sent.
func adeStub(t *testing.T) (*AutomatedDeviceEnrollmentResource, func() []recordedCall) {
	t.Helper()
	client, calls := stubClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/device-enrollments/1/syncs/latest"):
			respondJSON(w, http.StatusOK, map[string]any{"instanceId": "1", "syncState": adeSyncStateSuccessful})
		case strings.HasSuffix(r.URL.Path, "/device-enrollments/1/upload-token"),
			strings.HasSuffix(r.URL.Path, "/device-enrollments/1"):
			respondJSON(w, http.StatusOK, map[string]any{"id": "1", "name": "ade"})
		default:
			respondJSON(w, http.StatusNotFound, nil)
		}
	})
	return &AutomatedDeviceEnrollmentResource{client: client}, calls
}

// runAdeUpdate drives Update from a prior state holding stateVersion to a
// configuration holding token and planVersion, and returns the committed state.
func runAdeUpdate(t *testing.T, r *AutomatedDeviceEnrollmentResource, stateVersion, token, planVersion tftypes.Value) AutomatedDeviceEnrollmentResourceModel {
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
	var got AutomatedDeviceEnrollmentResourceModel
	if diags := resp.State.Get(ctx, &got); diags.HasError() {
		t.Fatalf("reading committed state: %v", diags)
	}
	return got
}

// TestUpdate_OmittingBothTokenAttributesSendsNoToken pins that removing the
// token and its version from a configuration that once set them sends only the
// metadata update: no token upload and no sync wait (issue #608).
func TestUpdate_OmittingBothTokenAttributesSendsNoToken(t *testing.T) {
	r, calls := adeStub(t)
	got := runAdeUpdate(t, r, tftypes.NewValue(tftypes.Number, 1), tokenNull, versionNull)

	for _, c := range calls() {
		if strings.Contains(c.path, "upload-token") || strings.Contains(c.path, "syncs") {
			t.Errorf("Update sent %s %s; omitting both token attributes must send no token", c.method, c.path)
		}
	}
	if !got.ServerTokenWoVersion.IsNull() {
		t.Errorf("server_token_wo_version = %v, want null", got.ServerTokenWoVersion)
	}
}

// TestUpdate_BumpedVersionUploadsToken is the control for the test above: a
// changed version uploads the configured token, so the stub can see a token
// upload when one is sent.
func TestUpdate_BumpedVersionUploadsToken(t *testing.T) {
	r, calls := adeStub(t)
	got := runAdeUpdate(t, r, tftypes.NewValue(tftypes.Number, 1), tokenSet, versionSet)

	uploaded := false
	for _, c := range calls() {
		if c.method == http.MethodPut && strings.HasSuffix(c.path, "/upload-token") && strings.Contains(c.body, "encodedToken") {
			uploaded = true
		}
	}
	if !uploaded {
		t.Errorf("Update did not upload the token; calls: %v", calls())
	}
	if !got.ServerTokenWoVersion.Equal(types.Int64Value(2)) {
		t.Errorf("server_token_wo_version = %v, want 2", got.ServerTokenWoVersion)
	}
}
