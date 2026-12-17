// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package mobile_device_app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/files"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/filesources"
)

const ipaObjectSource = "s3://bucket/releases/app.ipa"

type ipaObjectStore struct {
	mu      sync.Mutex
	body    string
	etag    string
	missing bool
	heads   int
	gets    int
}

func (o *ipaObjectStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if r.Method == http.MethodHead {
		o.heads++
	} else {
		o.gets++
	}
	if o.missing || r.URL.Path != "/bucket/releases/app.ipa" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if want := r.Header.Get("If-Match"); want != "" && want != o.etag {
		w.WriteHeader(http.StatusPreconditionFailed)
		return
	}
	w.Header().Set("ETag", o.etag)
	w.Header().Set("Content-Length", strconv.Itoa(len(o.body)))
	if r.Method == http.MethodGet {
		_, _ = io.WriteString(w, o.body)
	}
}

func (o *ipaObjectStore) replace(body, etag string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.body, o.etag = body, etag
}

func (o *ipaObjectStore) requests() (heads, gets int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.heads, o.gets
}

func ipaStoreResolver(t *testing.T, body string) (*filesources.Resolver, *ipaObjectStore) {
	t.Helper()
	store := &ipaObjectStore{body: body, etag: `"abc"`}
	server := httptest.NewServer(store)
	t.Cleanup(server.Close)

	missing := filepath.Join(t.TempDir(), "missing")
	t.Setenv("AWS_CONFIG_FILE", missing)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", missing)
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	for _, name := range []string{"AWS_PROFILE", "AWS_REGION", "AWS_DEFAULT_REGION", "AWS_ENDPOINT_URL", "AWS_ENDPOINT_URL_S3"} {
		t.Setenv(name, "")
	}
	return filesources.New(filesources.Config{S3: filesources.S3Config{
		Region: "eu-west-1", AccessKey: "AKIAEXAMPLE", SecretKey: "secret", EndpointS3: server.URL, UsePathStyle: true,
	}}, nil), store
}

func runCloudPlan(t *testing.T, r *MobileAppResource, tc ipaPlanCase) (*resource.ModifyPlanResponse, tfsdk.Plan) {
	t.Helper()
	ctx := context.Background()
	s := ipaSchema(t)
	stateRaw := tftypes.NewValue(s.Type().TerraformType(ctx), nil)
	if !tc.create {
		stateRaw = ipaRaw(t, s, tc.state)
	}
	req := resource.ModifyPlanRequest{
		Config: tfsdk.Config{Schema: s, Raw: ipaRaw(t, s, tc.config)},
		Plan:   tfsdk.Plan{Schema: s, Raw: ipaRaw(t, s, tc.plan)},
		State:  tfsdk.State{Schema: s, Raw: stateRaw},
	}
	resp := &resource.ModifyPlanResponse{Plan: req.Plan}
	r.planIPAContent(ctx, req, resp)
	return resp, resp.Plan
}

func TestPlanIPAContent_CloudSource(t *testing.T) {
	recordedDigest := "sha256:" + strings.Repeat("a", 64)
	existing := func(marker string) pvs {
		return pvs{
			pv(ipaSourcePath, str(ipaObjectSource)),
			pv(ipaSHA256Path, str(recordedDigest)),
			pv(ipaVersionPath, str(marker)),
			pv(generalVersionPath, str("1.0.6")),
			pv(generalBundleIDPath, str("com.kngroup.GoProjects")),
			pv(generalOsTypePath, str("iOS")),
		}
	}
	configured := pvs{pv(ipaSourcePath, str(ipaObjectSource))}
	version := func(t *testing.T, plan tfsdk.Plan) types.String {
		t.Helper()
		var v types.String
		if diags := plan.GetAttribute(context.Background(), ipaVersionPath, &v); diags.HasError() {
			t.Fatalf("reading the marker: %v", diags)
		}
		return v
	}
	digest := func(t *testing.T, plan tfsdk.Plan) types.String {
		t.Helper()
		var v types.String
		if diags := plan.GetAttribute(context.Background(), ipaSHA256Path, &v); diags.HasError() {
			t.Fatalf("reading the digest: %v", diags)
		}
		return v
	}

	t.Run("a create plans the object's ETag and leaves the digest unknown", func(t *testing.T) {
		sources, store := ipaStoreResolver(t, "ipa bytes")
		resp, plan := runCloudPlan(t, &MobileAppResource{sources: sources}, ipaPlanCase{create: true, config: configured, plan: configured})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if got := version(t, plan); got.ValueString() != `etag:"abc"` {
			t.Errorf("ipa_file_source_version = %v, want the object's ETag", got)
		}
		if !digest(t, plan).IsUnknown() {
			t.Error("ipa_file_sha256 must be unknown: the object is not downloaded at plan time")
		}
		if _, gets := store.requests(); gets != 0 {
			t.Errorf("the plan made %d reads of the object, want only a metadata request", gets)
		}
	})

	t.Run("an unchanged object plans nothing", func(t *testing.T) {
		sources, _ := ipaStoreResolver(t, "ipa bytes")
		state := existing(`etag:"abc"`)
		resp, plan := runCloudPlan(t, &MobileAppResource{sources: sources}, ipaPlanCase{config: configured, plan: state, state: state})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if got := digest(t, plan); got.ValueString() != recordedDigest {
			t.Errorf("ipa_file_sha256 = %v, want the recorded digest kept", got)
		}
		if got := version(t, plan); got.ValueString() != `etag:"abc"` {
			t.Errorf("ipa_file_source_version = %v, want the recorded marker kept", got)
		}
	})

	t.Run("a replaced object plans an upload pinned to its new ETag", func(t *testing.T) {
		sources, store := ipaStoreResolver(t, "ipa bytes")
		store.replace("new ipa bytes", `"def"`)
		state := existing(`etag:"abc"`)
		resp, plan := runCloudPlan(t, &MobileAppResource{sources: sources}, ipaPlanCase{config: configured, plan: state, state: state})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if got := version(t, plan); got.ValueString() != `etag:"def"` {
			t.Errorf("ipa_file_source_version = %v, want the new ETag", got)
		}
		if !digest(t, plan).IsUnknown() {
			t.Error("ipa_file_sha256 must be unknown once the object changed")
		}
		var plannedVersion types.String
		if diags := plan.GetAttribute(context.Background(), generalVersionPath, &plannedVersion); diags.HasError() || !plannedVersion.IsUnknown() {
			t.Errorf("general.version = %v (%v), want unknown after an upload", plannedVersion, diags)
		}
	})

	t.Run("a cleared marker plans an upload", func(t *testing.T) {
		sources, _ := ipaStoreResolver(t, "ipa bytes")
		state := existing("").with(ipaVersionPath, types.StringNull()).with(ipaSHA256Path, types.StringNull())
		resp, plan := runCloudPlan(t, &MobileAppResource{sources: sources}, ipaPlanCase{config: configured, plan: state, state: state})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if !digest(t, plan).IsUnknown() {
			t.Error("a cleared digest and marker must plan an upload")
		}
	})

	t.Run("an unchanged checksum keeps the digest even when the ETag moved", func(t *testing.T) {
		sources, store := ipaStoreResolver(t, "ipa bytes")
		store.replace("ipa bytes", `"def"`)
		state := existing(`etag:"abc"`)
		config := configured.with(ipaChecksumPath, str(strings.Repeat("a", 64)))
		resp, plan := runCloudPlan(t, &MobileAppResource{sources: sources}, ipaPlanCase{config: config, plan: state, state: state})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if got := digest(t, plan); got.ValueString() != recordedDigest {
			t.Errorf("ipa_file_sha256 = %v, want the checksum's digest", got)
		}
		if got := version(t, plan); got.ValueString() != `etag:"def"` {
			t.Errorf("ipa_file_source_version = %v, want the new ETag recorded without an upload", got)
		}
	})

	t.Run("a missing object defers with a warning", func(t *testing.T) {
		sources, store := ipaStoreResolver(t, "ipa bytes")
		store.mu.Lock()
		store.missing = true
		store.mu.Unlock()
		resp, plan := runCloudPlan(t, &MobileAppResource{sources: sources}, ipaPlanCase{create: true, config: configured, plan: configured})
		if resp.Diagnostics.HasError() || len(resp.Diagnostics.Warnings()) != 1 {
			t.Fatalf("diagnostics = %v, want one warning", resp.Diagnostics)
		}
		if !version(t, plan).IsUnknown() {
			t.Error("the marker must be unknown when the object cannot be examined")
		}
	})

	t.Run("an unconfigured provider is a named error", func(t *testing.T) {
		resp, _ := runCloudPlan(t, &MobileAppResource{}, ipaPlanCase{create: true, config: configured, plan: configured})
		if !resp.Diagnostics.HasError() || resp.Diagnostics.Errors()[0].Summary() != "Cloud storage source cannot be read" {
			t.Fatalf("diagnostics = %v, want the unconfigured-provider error", resp.Diagnostics)
		}
	})

	t.Run("leaving cloud storage clears the marker", func(t *testing.T) {
		file, _ := writeIPA(t, "ipa bytes")
		state := existing(`etag:"abc"`)
		config := pvs{pv(ipaSourcePath, str(file))}
		plan := state.with(ipaSourcePath, str(file))
		resp, got := runCloudPlan(t, &MobileAppResource{}, ipaPlanCase{config: config, plan: plan, state: state})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if v := version(t, got); !v.IsNull() {
			t.Errorf("ipa_file_source_version = %v, want null for a local source", v)
		}
	})

	t.Run("removing the source clears the marker", func(t *testing.T) {
		state := existing(`etag:"abc"`)
		resp, got := runCloudPlan(t, &MobileAppResource{}, ipaPlanCase{config: pvs{}, plan: state.with(ipaSourcePath, types.StringNull()), state: state})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if v := version(t, got); !v.IsNull() {
			t.Errorf("ipa_file_source_version = %v, want null", v)
		}
	})
}

func TestPrepareIPA_CloudSource(t *testing.T) {
	ctx := context.Background()

	t.Run("reads the object pinned and names the file after the key", func(t *testing.T) {
		sources, _ := ipaStoreResolver(t, "ipa bytes")
		ipa, diags := prepareIPA(ctx, sources, types.StringValue(ipaObjectSource), types.StringNull(), types.StringUnknown(), `etag:"abc"`)
		if diags.HasError() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		defer ipa.cleanup()
		if ipa.filename != "app.ipa" {
			t.Errorf("filename = %q, want the object key's base name", ipa.filename)
		}
		if ipa.marker != `etag:"abc"` {
			t.Errorf("marker = %q, want the pin", ipa.marker)
		}
		body, _ := io.ReadAll(ipa.file)
		if string(body) != "ipa bytes" {
			t.Errorf("file = %q, want the object's bytes rewound", body)
		}
		want, _ := files.HashStreamSHA256(strings.NewReader("ipa bytes"))
		if ipa.digest != want {
			t.Errorf("digest = %q, want %q", ipa.digest, want)
		}
	})

	t.Run("refuses an object replaced since the plan", func(t *testing.T) {
		sources, store := ipaStoreResolver(t, "ipa bytes")
		store.replace("other bytes", `"def"`)
		ipa, diags := prepareIPA(ctx, sources, types.StringValue(ipaObjectSource), types.StringNull(), types.StringUnknown(), `etag:"abc"`)
		if !diags.HasError() || ipa != nil {
			t.Fatalf("a replaced object must fail with nothing prepared; got %v, %v", ipa, diags)
		}
		if diags[0].Summary() != "IPA file changed since the plan" {
			t.Errorf("summary = %q, want the changed-since-plan error", diags[0].Summary())
		}
	})

	t.Run("names a missing object", func(t *testing.T) {
		sources, _ := ipaStoreResolver(t, "ipa bytes")
		_, diags := prepareIPA(ctx, sources, types.StringValue("s3://bucket/releases/other.ipa"), types.StringNull(), types.StringUnknown(), "")
		if !diags.HasError() || diags[0].Summary() != "IPA file not found in cloud storage" {
			t.Fatalf("diagnostics = %v, want the not-found error", diags)
		}
	})
}

func TestCreate_CloudSourcePreflightCreatesNothing(t *testing.T) {
	sources, _ := ipaStoreResolver(t, "ipa bytes")
	server := &flowServer{cdnType: pro.CloudDistributionPointCdnTypeNone}
	r := newFlowResource(t, server)
	r.sources = sources

	plan := pvs{
		pv(path.Root("general").AtName("name"), str("QA build")),
		pv(ipaSourcePath, str("s3://bucket/releases/other.ipa")),
		pv(ipaSHA256Path, types.StringUnknown()),
		pv(ipaVersionPath, types.StringUnknown()),
		pv(generalVersionPath, types.StringUnknown()),
		pv(generalBundleIDPath, types.StringUnknown()),
		pv(generalOsTypePath, types.StringUnknown()),
	}
	resp, _ := flowCreate(t, r, plan)
	if !resp.Diagnostics.HasError() || resp.Diagnostics.Errors()[0].Summary() != "IPA file not found in cloud storage" {
		t.Fatalf("diagnostics = %v, want the not-found error", resp.Diagnostics)
	}
	if got := server.sequence(); len(got) != 0 {
		t.Errorf("a missing object must fail before any request to Jamf Pro; got %v", got)
	}
}

func TestCreate_CloudSourceRecordsTheMarker(t *testing.T) {
	fastPublishPoll(t)
	sources, _ := ipaStoreResolver(t, "ipa bytes")
	server := &flowServer{cdnType: pro.CloudDistributionPointCdnTypeNone}
	r := newFlowResource(t, server)
	r.sources = sources

	plan := pvs{
		pv(path.Root("general").AtName("name"), str("QA build")),
		pv(ipaSourcePath, str(ipaObjectSource)),
		pv(ipaSHA256Path, types.StringUnknown()),
		pv(ipaVersionPath, str(`etag:"abc"`)),
		pv(generalVersionPath, types.StringUnknown()),
		pv(generalBundleIDPath, types.StringUnknown()),
		pv(generalOsTypePath, types.StringUnknown()),
	}
	resp, state := flowCreate(t, r, plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}
	var version types.String
	if diags := state.GetAttribute(context.Background(), ipaVersionPath, &version); diags.HasError() || version.ValueString() != `etag:"abc"` {
		t.Errorf("ipa_file_source_version = %v (%v), want the planned ETag", version, diags)
	}
	upload, _ := server.find(http.MethodPost, "/fileuploads/mobiledeviceapplicationsipa/id/"+flowAppID)
	if !strings.Contains(upload.body, `filename="app.ipa"`) || !strings.Contains(upload.body, "ipa bytes") {
		t.Errorf("the upload must carry the object's bytes under its key's base name:\n%s", upload.body)
	}
}

func TestRead_ClearsTheRecordedIPAWhenTheAppHasNone(t *testing.T) {
	server := &flowServer{cdnType: pro.CloudDistributionPointCdnTypeNone, noIPA: true}
	r := newFlowResource(t, server)
	ctx := context.Background()
	s := ipaSchema(t)
	var identity resource.IdentitySchemaResponse
	r.IdentitySchema(ctx, resource.IdentitySchemaRequest{}, &identity)

	recorded := pvs{
		pv(path.Root("id"), str(flowAppID)),
		pv(path.Root("general").AtName("name"), str("QA build")),
		pv(ipaSourcePath, str(ipaObjectSource)),
		pv(ipaSHA256Path, str("sha256:"+strings.Repeat("a", 64))),
		pv(ipaVersionPath, str(`etag:"abc"`)),
	}
	state := tfsdk.State{Schema: s, Raw: ipaRaw(t, s, recorded)}
	resp := &resource.ReadResponse{State: tfsdk.State{Schema: s, Raw: state.Raw.Copy()}, Identity: &tfsdk.ResourceIdentity{Schema: identity.IdentitySchema}}
	r.Read(ctx, resource.ReadRequest{State: state}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}
	for _, p := range []path.Path{ipaSHA256Path, ipaVersionPath} {
		var v types.String
		if diags := resp.State.GetAttribute(ctx, p, &v); diags.HasError() || !v.IsNull() {
			t.Errorf("%s = %v (%v), want null once the app reports no IPA", p, v, diags)
		}
	}
}

func TestSettleIPAVersion(t *testing.T) {
	cases := []struct {
		name     string
		planned  types.String
		recorded string
		prior    types.String
		want     types.String
	}{
		{"a marker that was read replaces the plan", types.StringUnknown(), `etag:"a"`, types.StringNull(), types.StringValue(`etag:"a"`)},
		{"a planned marker stands when nothing was read", types.StringValue(`etag:"b"`), "", types.StringValue(`etag:"a"`), types.StringValue(`etag:"b"`)},
		{"an unknown plan with nothing read keeps what state held", types.StringUnknown(), "", types.StringValue(`etag:"a"`), types.StringValue(`etag:"a"`)},
		{"an unknown plan with nothing held is null", types.StringUnknown(), "", types.StringNull(), types.StringNull()},
		{"a null plan stays null", types.StringNull(), "", types.StringValue(`etag:"a"`), types.StringNull()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := settleIPAVersion(tc.planned, tc.recorded, tc.prior); !got.Equal(tc.want) {
				t.Errorf("settleIPAVersion = %v, want %v", got, tc.want)
			}
		})
	}
}
