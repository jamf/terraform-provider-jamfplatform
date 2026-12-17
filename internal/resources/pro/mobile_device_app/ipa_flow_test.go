// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package mobile_device_app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/proclassic"
)

const flowAppID = "7"

type recordedRequest struct {
	method, path, query, body string
}

type flowServer struct {
	mu          sync.Mutex
	requests    []recordedRequest
	cdnType     string
	uploadReply int
	uploadBody  string
	inventory   string
	noIPA       bool

	staleNameReads int
}

func (f *flowServer) record(r *http.Request) recordedRequest {
	body, _ := io.ReadAll(r.Body)
	req := recordedRequest{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, body: string(body)}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	return req
}

func (f *flowServer) appName() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.staleNameReads > 0 {
		f.staleNameReads--
		return "app.ipa"
	}
	return "QA build"
}

func (f *flowServer) sequence() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.requests))
	for _, r := range f.requests {
		out = append(out, r.method+" "+r.path)
	}
	return out
}

func (f *flowServer) find(method, pathSuffix string) (recordedRequest, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.requests {
		if r.method == method && strings.HasSuffix(r.path, pathSuffix) {
			return r, true
		}
	}
	return recordedRequest{}, false
}

func (f *flowServer) handler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/auth/token" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "test-token", "token_type": "Bearer", "expires_in": 3600})
		return
	}
	rec := f.record(r)
	switch {
	case rec.method == http.MethodPost && strings.HasSuffix(rec.path, "/mobiledeviceapplications/id/0"):
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, "<mobile_device_application><id>"+flowAppID+"</id></mobile_device_application>")
	case rec.method == http.MethodPost && strings.Contains(rec.path, "/fileuploads/"):
		status := f.uploadReply
		if status == 0 {
			status = http.StatusCreated
		}
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, f.uploadBody)
	case rec.method == http.MethodPut:
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, "<mobile_device_application><id>"+flowAppID+"</id></mobile_device_application>")
	case rec.method == http.MethodDelete:
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, "<mobile_device_application><id>"+flowAppID+"</id></mobile_device_application>")
	case rec.method == http.MethodGet && strings.HasSuffix(rec.path, "/cloud-distribution-point"):
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"cdnType": f.cdnType})
	case rec.method == http.MethodPost && strings.HasSuffix(rec.path, "/cloud-distribution-point/refresh-inventory"):
		w.WriteHeader(http.StatusNoContent)
	case rec.method == http.MethodGet && strings.HasSuffix(rec.path, "/cloud-distribution-point/files"):
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, f.inventory)
	case rec.method == http.MethodGet && strings.Contains(rec.path, "/mobiledeviceapplications/id/"):
		w.Header().Set("Content-Type", "application/xml")
		ipaName := "app.ipa"
		if f.noIPA {
			ipaName = ""
		}
		_, _ = io.WriteString(w, `<mobile_device_application><general><id>`+flowAppID+`</id><name>`+f.appName()+`</name><bundle_id>com.kngroup.GoProjects</bundle_id><version>1.0.6</version><os_type>iOS</os_type><ipa><name>`+ipaName+`</name></ipa></general></mobile_device_application>`)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func newFlowResource(t *testing.T, server *flowServer) *MobileAppResource {
	t.Helper()
	previousSettle := ipaSettleInterval
	ipaSettleInterval = time.Millisecond
	t.Cleanup(func() { ipaSettleInterval = previousSettle })
	httpServer := httptest.NewServer(http.HandlerFunc(server.handler))
	t.Cleanup(httpServer.Close)
	base := jamfplatform.NewClient(httpServer.URL, "test-id", "test-secret", jamfplatform.WithRetryPolicy(0, 0, 0))
	classic := proclassic.New(base)
	return &MobileAppResource{client: classic, ipaUploader: classic, distribution: pro.New(base)}
}

func readyInventory() string {
	return `{"totalCount":1,"results":[{"fileName":"app.ipa","fileObjectId":"` + flowAppID + `","type":"MOBILE_DEVICE_APP","status":"READY"}]}`
}

func flowCreate(t *testing.T, r *MobileAppResource, values pvs) (*resource.CreateResponse, tfsdk.State) {
	t.Helper()
	ctx := context.Background()
	s := ipaSchema(t)
	var identity resource.IdentitySchemaResponse
	r.IdentitySchema(ctx, resource.IdentitySchemaRequest{}, &identity)

	plan := tfsdk.Plan{Schema: s, Raw: ipaRaw(t, s, values)}
	resp := &resource.CreateResponse{
		State:    tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)},
		Identity: &tfsdk.ResourceIdentity{Schema: identity.IdentitySchema},
	}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	return resp, resp.State
}

func createPlan(file string, extra ...pathValue) pvs {
	values := pvs{
		pv(path.Root("general").AtName("name"), str("QA build")),
		pv(ipaSourcePath, str(file)),
		pv(ipaSHA256Path, types.StringUnknown()),
		pv(generalVersionPath, types.StringUnknown()),
		pv(generalBundleIDPath, types.StringUnknown()),
		pv(generalOsTypePath, types.StringUnknown()),
	}
	for _, e := range extra {
		values = values.with(e.path, e.value)
	}
	return values
}

func TestCreate_IPAUploadSequence(t *testing.T) {
	fastPublishPoll(t)
	file, digest := writeIPA(t, "ipa bytes")
	server := &flowServer{cdnType: pro.CloudDistributionPointCdnTypeJamfCloud, inventory: readyInventory()}
	r := newFlowResource(t, server)

	resp, state := flowCreate(t, r, createPlan(file))
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}

	want := []string{
		"POST /proclassic/mobiledeviceapplications/id/0",
		"POST /proclassic/fileuploads/mobiledeviceapplicationsipa/id/" + flowAppID,
		"GET /pro/v1/cloud-distribution-point",
		"POST /pro/v1/cloud-distribution-point/refresh-inventory",
		"GET /pro/v1/cloud-distribution-point/files",
		"PUT /proclassic/mobiledeviceapplications/id/" + flowAppID,
		"GET /pro/v1/cloud-distribution-point",
		"GET /proclassic/mobiledeviceapplications/id/" + flowAppID,
		"GET /proclassic/mobiledeviceapplications/id/" + flowAppID,
		"GET /proclassic/mobiledeviceapplications/id/" + flowAppID,
	}
	if got := server.sequence(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("requests:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	post, _ := server.find(http.MethodPost, "/mobiledeviceapplications/id/0")
	if !strings.Contains(post.body, "<version>"+placeholderVersion+"</version>") || !strings.Contains(post.body, "<bundle_id>"+placeholderBundleID+"</bundle_id>") {
		t.Errorf("create body must carry the placeholders the POST requires:\n%s", post.body)
	}
	put, _ := server.find(http.MethodPut, "/mobiledeviceapplications/id/"+flowAppID)
	if strings.Contains(put.body, "<version>") || strings.Contains(put.body, "<bundle_id>") {
		t.Errorf("the write-back must not send a version or bundle id configuration left unset:\n%s", put.body)
	}
	if !strings.Contains(put.body, "<name>QA build</name>") {
		t.Errorf("the write-back must restore the configured name:\n%s", put.body)
	}
	upload, _ := server.find(http.MethodPost, "/fileuploads/mobiledeviceapplicationsipa/id/"+flowAppID)
	if upload.query != "FORCE_IPA_UPLOAD=true" {
		t.Errorf("upload query = %q, want FORCE_IPA_UPLOAD=true", upload.query)
	}
	if !strings.Contains(upload.body, `filename="app.ipa"`) || !strings.Contains(upload.body, "ipa bytes") {
		t.Errorf("upload body must carry the file under its own name:\n%s", upload.body)
	}

	var got types.String
	if diags := state.GetAttribute(context.Background(), ipaSHA256Path, &got); diags.HasError() || got.ValueString() != digest {
		t.Errorf("ipa_file_sha256 = %v (%v), want %s", got, diags, digest)
	}
	var version types.String
	if diags := state.GetAttribute(context.Background(), generalVersionPath, &version); diags.HasError() || version.ValueString() != "1.0.6" {
		t.Errorf("general.version = %v (%v), want the version the server read from the IPA", version, diags)
	}
}

func TestCreate_IPAConfiguredOsTypeIsWrittenBack(t *testing.T) {
	fastPublishPoll(t)
	file, _ := writeIPA(t, "ipa bytes")
	server := &flowServer{cdnType: pro.CloudDistributionPointCdnTypeJamfCloud, inventory: readyInventory()}
	r := newFlowResource(t, server)

	if resp, _ := flowCreate(t, r, createPlan(file, pv(generalOsTypePath, str("tvOS")))); resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}
	put, _ := server.find(http.MethodPut, "/mobiledeviceapplications/id/"+flowAppID)
	if !strings.Contains(put.body, "<os_type>tvOS</os_type>") {
		t.Errorf("the write-back must send the configured os_type:\n%s", put.body)
	}
}

func TestCreate_IPAChangedSinceThePlanCreatesNothing(t *testing.T) {
	file, _ := writeIPA(t, "ipa bytes")
	server := &flowServer{cdnType: pro.CloudDistributionPointCdnTypeNone}
	r := newFlowResource(t, server)

	resp, _ := flowCreate(t, r, createPlan(file, pv(ipaSHA256Path, str("sha256:"+strings.Repeat("0", 64)))))
	if !resp.Diagnostics.HasError() {
		t.Fatal("a file that no longer matches the plan must fail the apply")
	}
	if got := server.sequence(); len(got) != 0 {
		t.Errorf("a changed file must fail before any request; got %v", got)
	}
}

func TestCreate_IPANoDistributionPointDoesNotWait(t *testing.T) {
	fastPublishPoll(t)
	file, _ := writeIPA(t, "ipa bytes")
	server := &flowServer{cdnType: pro.CloudDistributionPointCdnTypeNone}
	r := newFlowResource(t, server)

	if resp, _ := flowCreate(t, r, createPlan(file)); resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}
	if _, listed := server.find(http.MethodGet, "/cloud-distribution-point/files"); listed {
		t.Error("the inventory must not be read when there is no distribution point")
	}
}

func TestCreate_IPAChecksumMismatchCreatesNothing(t *testing.T) {
	file, _ := writeIPA(t, "ipa bytes")
	server := &flowServer{cdnType: pro.CloudDistributionPointCdnTypeNone}
	r := newFlowResource(t, server)

	resp, _ := flowCreate(t, r, createPlan(file, pv(ipaChecksumPath, str(strings.Repeat("0", 64)))))
	if !resp.Diagnostics.HasError() {
		t.Fatal("a checksum mismatch must fail the apply")
	}
	if got := server.sequence(); len(got) != 0 {
		t.Errorf("a checksum mismatch must fail before any request; got %v", got)
	}
}

func TestCreate_IPAUploadFailureRollsTheAppBack(t *testing.T) {
	file, _ := writeIPA(t, "ipa bytes")
	server := &flowServer{
		cdnType:     pro.CloudDistributionPointCdnTypeNone,
		uploadReply: http.StatusConflict,
		uploadBody:  `<html><body><p>An app with the filename &quot;app.ipa&quot; already exists.</p></body></html>`,
	}
	r := newFlowResource(t, server)

	resp, _ := flowCreate(t, r, createPlan(file))
	if !resp.Diagnostics.HasError() || resp.Diagnostics[0].Summary() != "IPA file name already in use" {
		t.Fatalf("diagnostics = %v, want the file name clash", resp.Diagnostics)
	}
	if _, deleted := server.find(http.MethodDelete, "/mobiledeviceapplications/id/"+flowAppID); !deleted {
		t.Errorf("the app created for the failed upload must be deleted; requests %v", server.sequence())
	}
	if _, put := server.find(http.MethodPut, "/mobiledeviceapplications/id/"+flowAppID); put {
		t.Error("nothing may be written to an app whose upload failed")
	}
}

func TestCreate_WithoutAnIPAIsUnchanged(t *testing.T) {
	server := &flowServer{cdnType: pro.CloudDistributionPointCdnTypeJamfCloud}
	r := newFlowResource(t, server)

	values := pvs{
		pv(path.Root("general").AtName("name"), str("QA build")),
		pv(generalVersionPath, str("1.0")),
		pv(generalBundleIDPath, str("com.example.app")),
		pv(generalOsTypePath, str("iOS")),
		pv(ipaSHA256Path, types.StringUnknown()),
	}
	resp, state := flowCreate(t, r, values)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}
	want := []string{
		"POST /proclassic/mobiledeviceapplications/id/0",
		"PUT /proclassic/mobiledeviceapplications/id/" + flowAppID,
		"GET /proclassic/mobiledeviceapplications/id/" + flowAppID,
	}
	if got := server.sequence(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	post, _ := server.find(http.MethodPost, "/mobiledeviceapplications/id/0")
	if !strings.Contains(post.body, "<version>1.0</version>") {
		t.Errorf("a create without an IPA must send the configured version:\n%s", post.body)
	}
	var digest types.String
	if diags := state.GetAttribute(context.Background(), ipaSHA256Path, &digest); diags.HasError() || !digest.IsNull() {
		t.Errorf("ipa_file_sha256 = %v (%v), want null when no file is uploaded", digest, diags)
	}
}

func flowUpdate(t *testing.T, r *MobileAppResource, plan, state pvs) (*resource.UpdateResponse, tfsdk.State) {
	t.Helper()
	ctx := context.Background()
	s := ipaSchema(t)
	var identity resource.IdentitySchemaResponse
	r.IdentitySchema(ctx, resource.IdentitySchemaRequest{}, &identity)

	priorState := tfsdk.State{Schema: s, Raw: ipaRaw(t, s, state)}
	resp := &resource.UpdateResponse{
		State:    tfsdk.State{Schema: s, Raw: priorState.Raw.Copy()},
		Identity: &tfsdk.ResourceIdentity{Schema: identity.IdentitySchema},
	}
	r.Update(ctx, resource.UpdateRequest{Plan: tfsdk.Plan{Schema: s, Raw: ipaRaw(t, s, plan)}, State: priorState}, resp)
	return resp, resp.State
}

func updateValues(file string, digest attr.Value) pvs {
	return pvs{
		pv(path.Root("id"), str(flowAppID)),
		pv(path.Root("general").AtName("id"), str(flowAppID)),
		pv(path.Root("general").AtName("name"), str("QA build")),
		pv(ipaSourcePath, str(file)),
		pv(ipaSHA256Path, digest),
		pv(generalVersionPath, str("1.0.6")),
		pv(generalBundleIDPath, str("com.kngroup.GoProjects")),
		pv(generalOsTypePath, str("iOS")),
	}
}

func TestUpdate_UploadsOnlyWhenTheDigestIsUnknown(t *testing.T) {
	fastPublishPoll(t)
	file, digest := writeIPA(t, "ipa bytes")

	t.Run("a metadata-only change does not upload", func(t *testing.T) {
		server := &flowServer{cdnType: pro.CloudDistributionPointCdnTypeJamfCloud, inventory: readyInventory()}
		r := newFlowResource(t, server)
		plan := updateValues(file, str(digest))
		resp, state := flowUpdate(t, r, plan, plan)
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		want := []string{
			"PUT /proclassic/mobiledeviceapplications/id/" + flowAppID,
			"GET /proclassic/mobiledeviceapplications/id/" + flowAppID,
		}
		if got := server.sequence(); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("requests:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		var got types.String
		if diags := state.GetAttribute(context.Background(), ipaSHA256Path, &got); diags.HasError() || got.ValueString() != digest {
			t.Errorf("ipa_file_sha256 = %v (%v), want the recorded digest kept", got, diags)
		}
	})

	t.Run("an unknown digest uploads, waits, then writes back", func(t *testing.T) {
		server := &flowServer{cdnType: pro.CloudDistributionPointCdnTypeJamfCloud, inventory: readyInventory()}
		r := newFlowResource(t, server)
		stale := str("sha256:" + strings.Repeat("0", 64))
		plan := updateValues(file, types.StringUnknown()).
			with(generalVersionPath, types.StringUnknown()).
			with(generalBundleIDPath, types.StringUnknown()).
			with(generalOsTypePath, types.StringUnknown())
		resp, state := flowUpdate(t, r, plan, updateValues(file, stale))
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		want := []string{
			"GET /pro/v1/cloud-distribution-point",
			"GET /pro/v1/cloud-distribution-point/files",
			"POST /proclassic/fileuploads/mobiledeviceapplicationsipa/id/" + flowAppID,
			"GET /pro/v1/cloud-distribution-point",
			"POST /pro/v1/cloud-distribution-point/refresh-inventory",
			"GET /pro/v1/cloud-distribution-point/files",
			"PUT /proclassic/mobiledeviceapplications/id/" + flowAppID,
			"GET /pro/v1/cloud-distribution-point",
			"GET /proclassic/mobiledeviceapplications/id/" + flowAppID,
			"GET /proclassic/mobiledeviceapplications/id/" + flowAppID,
			"GET /proclassic/mobiledeviceapplications/id/" + flowAppID,
		}
		if got := server.sequence(); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("requests:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		var got types.String
		if diags := state.GetAttribute(context.Background(), ipaSHA256Path, &got); diags.HasError() || got.ValueString() != digest {
			t.Errorf("ipa_file_sha256 = %v (%v), want %s", got, diags, digest)
		}
	})

	t.Run("a planned digest that differs from the recorded one uploads", func(t *testing.T) {
		server := &flowServer{cdnType: pro.CloudDistributionPointCdnTypeNone}
		r := newFlowResource(t, server)
		stale := str("sha256:" + strings.Repeat("0", 64))
		resp, _ := flowUpdate(t, r, updateValues(file, str(digest)), updateValues(file, stale))
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if _, uploaded := server.find(http.MethodPost, "/fileuploads/mobiledeviceapplicationsipa/id/"+flowAppID); !uploaded {
			t.Errorf("a new planned digest must upload; requests %v", server.sequence())
		}
	})

	t.Run("a failed upload leaves the app unwritten", func(t *testing.T) {
		server := &flowServer{cdnType: pro.CloudDistributionPointCdnTypeNone, uploadReply: http.StatusInternalServerError}
		r := newFlowResource(t, server)
		stale := str("sha256:" + strings.Repeat("0", 64))
		plan := updateValues(file, types.StringUnknown())
		resp, _ := flowUpdate(t, r, plan, updateValues(file, stale))
		if !resp.Diagnostics.HasError() {
			t.Fatal("a failed upload must fail the update")
		}
		if _, put := server.find(http.MethodPut, "/mobiledeviceapplications/id/"+flowAppID); put {
			t.Error("a failed upload must not be followed by a write")
		}
	})
}

func TestSettleIPAName(t *testing.T) {
	name := "QA build"
	payload := &proclassic.MobileDeviceApplication{General: &proclassic.MobileDeviceApplicationGeneral{Name: &name}}

	t.Run("writes the name again when the server overwrites it", func(t *testing.T) {
		server := &flowServer{cdnType: pro.CloudDistributionPointCdnTypeJamfCloud, staleNameReads: 2}
		r := newFlowResource(t, server)
		if diags := r.settleIPAName(context.Background(), flowAppID, payload); diags.HasError() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		puts := 0
		for _, line := range server.sequence() {
			if strings.HasPrefix(line, "PUT ") {
				puts++
			}
		}
		if puts != 2 {
			t.Errorf("writes = %d, want 2 after two overwritten reads", puts)
		}
	})

	t.Run("gives up when the name never holds", func(t *testing.T) {
		server := &flowServer{cdnType: pro.CloudDistributionPointCdnTypeJamfCloud, staleNameReads: 1000}
		r := newFlowResource(t, server)
		diags := r.settleIPAName(context.Background(), flowAppID, payload)
		if !diags.HasError() {
			t.Fatal("want an error after the name is overwritten past the bound")
		}
		if got := diags.Errors()[0].Summary(); !strings.Contains(got, "keeps being overwritten") {
			t.Errorf("summary = %q", got)
		}
	})

	t.Run("does nothing with no distribution point", func(t *testing.T) {
		server := &flowServer{cdnType: pro.CloudDistributionPointCdnTypeNone, staleNameReads: 1000}
		r := newFlowResource(t, server)
		if diags := r.settleIPAName(context.Background(), flowAppID, payload); diags.HasError() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		for _, line := range server.sequence() {
			if strings.Contains(line, "/mobiledeviceapplications/") {
				t.Errorf("unexpected app request %q", line)
			}
		}
	})
}

func TestCreate_IPAUnsetNameIsLeftToTheIPA(t *testing.T) {
	fastPublishPoll(t)
	file, _ := writeIPA(t, "ipa bytes")
	server := &flowServer{cdnType: pro.CloudDistributionPointCdnTypeJamfCloud, inventory: readyInventory()}
	r := newFlowResource(t, server)

	resp, state := flowCreate(t, r, createPlan(file, pv(generalNamePath, types.StringUnknown())))
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}

	want := []string{
		"POST /proclassic/mobiledeviceapplications/id/0",
		"POST /proclassic/fileuploads/mobiledeviceapplicationsipa/id/" + flowAppID,
		"GET /pro/v1/cloud-distribution-point",
		"POST /pro/v1/cloud-distribution-point/refresh-inventory",
		"GET /pro/v1/cloud-distribution-point/files",
		"PUT /proclassic/mobiledeviceapplications/id/" + flowAppID,
		"GET /proclassic/mobiledeviceapplications/id/" + flowAppID,
	}
	if got := server.sequence(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("requests:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	post, _ := server.find(http.MethodPost, "/mobiledeviceapplications/id/0")
	if !strings.Contains(post.body, "<name>app.ipa</name>") {
		t.Errorf("the POST must carry the file name as the placeholder name:\n%s", post.body)
	}
	put, _ := server.find(http.MethodPut, "/mobiledeviceapplications/id/"+flowAppID)
	if strings.Contains(put.body, "<name>") {
		t.Errorf("the write after the upload must not send a name the configuration left out:\n%s", put.body)
	}
	var name types.String
	if diags := state.GetAttribute(context.Background(), generalNamePath, &name); diags.HasError() || name.IsUnknown() || name.ValueString() != "QA build" {
		t.Errorf("general.name = %v (%v), want the name the server holds", name, diags)
	}
}

func TestUpdate_IPAUnsetNameIsNotWrittenBackAfterAReupload(t *testing.T) {
	fastPublishPoll(t)
	file, _ := writeIPA(t, "ipa bytes")
	server := &flowServer{cdnType: pro.CloudDistributionPointCdnTypeJamfCloud, inventory: readyInventory()}
	r := newFlowResource(t, server)
	stale := str("sha256:" + strings.Repeat("0", 64))

	plan := updateValues(file, types.StringUnknown()).with(generalNamePath, types.StringUnknown())
	resp, _ := flowUpdate(t, r, plan, updateValues(file, stale))
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}
	put, _ := server.find(http.MethodPut, "/mobiledeviceapplications/id/"+flowAppID)
	if strings.Contains(put.body, "<name>") {
		t.Errorf("the write after the upload must not send a name the configuration left out:\n%s", put.body)
	}
	reads := 0
	for _, line := range server.sequence() {
		if line == "GET /proclassic/mobiledeviceapplications/id/"+flowAppID {
			reads++
		}
	}
	if reads != 1 {
		t.Errorf("app reads = %d, want only the final one: no name was written, so none is settled", reads)
	}
}
