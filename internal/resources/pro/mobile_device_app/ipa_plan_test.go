// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package mobile_device_app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/files"
)

func ipaSchema(t *testing.T) schema.Schema {
	t.Helper()
	var resp resource.SchemaResponse
	NewMobileAppResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	return resp.Schema
}

type pathValue struct {
	path  path.Path
	value attr.Value
}

type pvs []pathValue

func pv(p path.Path, v attr.Value) pathValue { return pathValue{p, v} }

func (v pvs) with(p path.Path, value attr.Value) pvs {
	out := make(pvs, 0, len(v)+1)
	replaced := false
	for _, e := range v {
		if e.path.Equal(p) {
			out = append(out, pathValue{p, value})
			replaced = true
			continue
		}
		out = append(out, e)
	}
	if !replaced {
		out = append(out, pathValue{p, value})
	}
	return out
}

func ipaRaw(t *testing.T, s schema.Schema, values pvs) tftypes.Value {
	t.Helper()
	ctx := context.Background()
	objectType := s.Type().TerraformType(ctx).(tftypes.Object)
	nulls := make(map[string]tftypes.Value, len(objectType.AttributeTypes))
	for name, typ := range objectType.AttributeTypes {
		nulls[name] = tftypes.NewValue(typ, nil)
	}
	state := tfsdk.State{Schema: s, Raw: tftypes.NewValue(objectType, nulls)}
	for _, e := range values {
		if diags := state.SetAttribute(ctx, e.path, e.value); diags.HasError() {
			t.Fatalf("setting %s: %v", e.path, diags)
		}
	}
	return state.Raw
}

func writeIPA(t *testing.T, content string) (string, string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "app.ipa")
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	digest, err := files.HashLocalSource(context.Background(), file)
	if err != nil {
		t.Fatal(err)
	}
	return file, digest
}

func str(v string) attr.Value { return types.StringValue(v) }

type ipaPlanCase struct {
	config pvs
	plan   pvs
	state  pvs
	create bool
}

func runPlanIPAContent(t *testing.T, tc ipaPlanCase) (*resource.ModifyPlanResponse, schema.Schema) {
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
	(&MobileAppResource{}).planIPAContent(ctx, req, resp)
	return resp, s
}

func planString(t *testing.T, resp *resource.ModifyPlanResponse, p path.Path) types.String {
	t.Helper()
	var v types.String
	if diags := resp.Plan.GetAttribute(context.Background(), p, &v); diags.HasError() {
		t.Fatalf("reading %s: %v", p, diags)
	}
	return v
}

func TestPlanIPAContent_Create(t *testing.T) {
	t.Parallel()
	file, digest := writeIPA(t, "ipa bytes")
	name := pv(generalNamePath, str("app"))
	derived := pvs{pv(generalVersionPath, types.StringUnknown()), pv(generalBundleIDPath, types.StringUnknown()), pv(generalOsTypePath, types.StringUnknown())}

	t.Run("plans the local file's digest and leaves the derived values unknown", func(t *testing.T) {
		t.Parallel()
		config := pvs{name, pv(ipaSourcePath, str(file))}
		resp, _ := runPlanIPAContent(t, ipaPlanCase{create: true, config: config, plan: append(config, derived...)})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if got := planString(t, resp, ipaSHA256Path); got.ValueString() != digest {
			t.Errorf("ipa_file_sha256 = %v, want %s", got, digest)
		}
		for _, p := range []path.Path{generalVersionPath, generalBundleIDPath, generalOsTypePath} {
			if !planString(t, resp, p).IsUnknown() {
				t.Errorf("%s = %v, want unknown", p, planString(t, resp, p))
			}
		}
	})

	t.Run("leaves an unset name unknown for the IPA to supply", func(t *testing.T) {
		t.Parallel()
		config := pvs{pv(ipaSourcePath, str(file))}
		resp, _ := runPlanIPAContent(t, ipaPlanCase{create: true, config: config, plan: append(config, derived...)})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if !planString(t, resp, generalNamePath).IsUnknown() {
			t.Errorf("name = %v, want unknown", planString(t, resp, generalNamePath))
		}
	})

	t.Run("keeps a configured name", func(t *testing.T) {
		t.Parallel()
		config := pvs{name, pv(ipaSourcePath, str(file))}
		resp, _ := runPlanIPAContent(t, ipaPlanCase{create: true, config: config, plan: append(config, derived...)})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if got := planString(t, resp, generalNamePath); got.IsUnknown() || got.ValueString() != "app" {
			t.Errorf("name = %v, want the configured app", got)
		}
	})

	t.Run("plans the checksum without reading the file", func(t *testing.T) {
		t.Parallel()
		absent := filepath.Join(t.TempDir(), "absent.ipa")
		config := pvs{pv(ipaSourcePath, str(absent)), pv(ipaChecksumPath, str(strings.Repeat("AB", 32)))}
		resp, _ := runPlanIPAContent(t, ipaPlanCase{create: true, config: config, plan: config})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if got, want := planString(t, resp, ipaSHA256Path).ValueString(), "sha256:"+strings.Repeat("ab", 32); got != want {
			t.Errorf("ipa_file_sha256 = %q, want %q", got, want)
		}
	})

	t.Run("keeps a configured os_type", func(t *testing.T) {
		t.Parallel()
		config := pvs{pv(ipaSourcePath, str(file)), pv(generalOsTypePath, str("tvOS"))}
		resp, _ := runPlanIPAContent(t, ipaPlanCase{create: true, config: config, plan: config})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if got := planString(t, resp, generalOsTypePath); got.IsUnknown() || got.ValueString() != "tvOS" {
			t.Errorf("os_type = %v, want the configured tvOS", got)
		}
	})

	t.Run("fails the plan for an unreadable local file", func(t *testing.T) {
		t.Parallel()
		values := pvs{pv(ipaSourcePath, str(filepath.Join(t.TempDir(), "absent.ipa")))}
		resp, _ := runPlanIPAContent(t, ipaPlanCase{create: true, config: values, plan: values})
		if !resp.Diagnostics.HasError() {
			t.Fatal("expected a plan error for a source that cannot be read")
		}
	})

	t.Run("leaves the digest of an http source unknown without fetching it", func(t *testing.T) {
		t.Parallel()
		values := pvs{pv(ipaSourcePath, str("https://example.invalid/app.ipa"))}
		resp, _ := runPlanIPAContent(t, ipaPlanCase{create: true, config: values, plan: values})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if !planString(t, resp, ipaSHA256Path).IsUnknown() {
			t.Error("ipa_file_sha256 must be unknown for an unfetched source")
		}
	})

	t.Run("an unknown source plans an upload", func(t *testing.T) {
		t.Parallel()
		values := pvs{pv(ipaSourcePath, types.StringUnknown())}
		resp, _ := runPlanIPAContent(t, ipaPlanCase{create: true, config: values, plan: values})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if !planString(t, resp, ipaSHA256Path).IsUnknown() {
			t.Error("ipa_file_sha256 must be unknown")
		}
	})

	t.Run("an unknown checksum plans an upload", func(t *testing.T) {
		t.Parallel()
		values := pvs{pv(ipaSourcePath, str(file)), pv(ipaChecksumPath, types.StringUnknown())}
		resp, _ := runPlanIPAContent(t, ipaPlanCase{create: true, config: values, plan: values})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if !planString(t, resp, ipaSHA256Path).IsUnknown() {
			t.Error("ipa_file_sha256 must be unknown")
		}
	})
}

func TestPlanIPAContent_Update(t *testing.T) {
	t.Parallel()
	file, digest := writeIPA(t, "ipa bytes")
	const url = "https://example.invalid/app.ipa"
	stale := "sha256:" + strings.Repeat("0", 64)

	existing := func(source string, recorded attr.Value) pvs {
		return pvs{
			pv(ipaSourcePath, str(source)),
			pv(ipaSHA256Path, recorded),
			pv(generalNamePath, str("GoProjects.ipa")),
			pv(generalVersionPath, str("1.0.6")),
			pv(generalBundleIDPath, str("com.kngroup.GoProjects")),
			pv(generalOsTypePath, str("iOS")),
		}
	}
	configured := func(source string, extra ...pathValue) pvs {
		return append(pvs{pv(ipaSourcePath, str(source))}, extra...)
	}
	derivedAreUnknown := func(t *testing.T, resp *resource.ModifyPlanResponse, want bool) {
		t.Helper()
		for _, p := range []path.Path{generalNamePath, generalVersionPath, generalBundleIDPath, generalOsTypePath} {
			if got := planString(t, resp, p).IsUnknown(); got != want {
				t.Errorf("%s unknown = %v, want %v", p, got, want)
			}
		}
	}

	t.Run("leaves everything alone when the file is unchanged", func(t *testing.T) {
		t.Parallel()
		state := existing(file, str(digest))
		resp, _ := runPlanIPAContent(t, ipaPlanCase{config: configured(file), plan: state, state: state})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if got := planString(t, resp, ipaSHA256Path); got.ValueString() != digest {
			t.Errorf("ipa_file_sha256 = %v, want the recorded digest", got)
		}
		derivedAreUnknown(t, resp, false)
	})

	t.Run("plans the new digest when the file at the same path changed", func(t *testing.T) {
		t.Parallel()
		state := existing(file, str(stale))
		resp, _ := runPlanIPAContent(t, ipaPlanCase{config: configured(file), plan: state, state: state})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if got := planString(t, resp, ipaSHA256Path); got.ValueString() != digest {
			t.Errorf("ipa_file_sha256 = %v, want the file's digest %s", got, digest)
		}
		derivedAreUnknown(t, resp, true)
	})

	t.Run("a configured os_type survives a re-upload", func(t *testing.T) {
		t.Parallel()
		state := existing(file, str(stale))
		resp, _ := runPlanIPAContent(t, ipaPlanCase{config: configured(file, pv(generalOsTypePath, str("iOS"))), plan: state, state: state})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if got := planString(t, resp, generalOsTypePath); got.IsUnknown() {
			t.Error("a configured os_type must keep its planned value")
		}
		if !planString(t, resp, generalVersionPath).IsUnknown() {
			t.Error("version must be unknown after an upload")
		}
	})

	t.Run("a configured name survives a re-upload", func(t *testing.T) {
		t.Parallel()
		state := existing(file, str(stale)).with(generalNamePath, str("QA build"))
		resp, _ := runPlanIPAContent(t, ipaPlanCase{config: configured(file, pv(generalNamePath, str("QA build"))), plan: state, state: state})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if got := planString(t, resp, generalNamePath); got.IsUnknown() || got.ValueString() != "QA build" {
			t.Errorf("name = %v, want the configured QA build", got)
		}
		if !planString(t, resp, generalVersionPath).IsUnknown() {
			t.Error("version must be unknown after an upload")
		}
	})

	t.Run("an unset name keeps its recorded value while nothing uploads", func(t *testing.T) {
		t.Parallel()
		state := existing(file, str(digest))
		resp, _ := runPlanIPAContent(t, ipaPlanCase{config: configured(file), plan: state, state: state})
		if got := planString(t, resp, generalNamePath); got.IsUnknown() || got.ValueString() != "GoProjects.ipa" {
			t.Errorf("name = %v, want the recorded GoProjects.ipa", got)
		}
	})

	t.Run("uploads again when Read cleared the digest", func(t *testing.T) {
		t.Parallel()
		state := existing(file, types.StringNull())
		resp, _ := runPlanIPAContent(t, ipaPlanCase{config: configured(file), plan: state, state: state})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if got := planString(t, resp, ipaSHA256Path); got.ValueString() != digest {
			t.Errorf("ipa_file_sha256 = %v, want %s", got, digest)
		}
		derivedAreUnknown(t, resp, true)
	})

	t.Run("an unchanged checksum plans nothing", func(t *testing.T) {
		t.Parallel()
		hex := strings.TrimPrefix(digest, files.ContentSHA256Prefix)
		state := existing(file, str(digest))
		resp, _ := runPlanIPAContent(t, ipaPlanCase{config: configured(file, pv(ipaChecksumPath, str(hex))), plan: state, state: state})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		derivedAreUnknown(t, resp, false)
	})

	t.Run("a new checksum plans an upload without reading the file", func(t *testing.T) {
		t.Parallel()
		absent := filepath.Join(t.TempDir(), "absent.ipa")
		state := existing(absent, str(digest))
		next := strings.Repeat("1", 64)
		resp, _ := runPlanIPAContent(t, ipaPlanCase{config: configured(absent, pv(ipaChecksumPath, str(next))), plan: state, state: state})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if got := planString(t, resp, ipaSHA256Path); got.ValueString() != "sha256:"+next {
			t.Errorf("ipa_file_sha256 = %v, want the checksum", got)
		}
		derivedAreUnknown(t, resp, true)
	})

	t.Run("an unchanged URL keeps the recorded digest", func(t *testing.T) {
		t.Parallel()
		state := existing(url, str(digest))
		resp, _ := runPlanIPAContent(t, ipaPlanCase{config: configured(url), plan: state, state: state})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if got := planString(t, resp, ipaSHA256Path); got.ValueString() != digest {
			t.Errorf("ipa_file_sha256 = %v, want the recorded digest", got)
		}
		derivedAreUnknown(t, resp, false)
	})

	t.Run("a different URL plans an upload", func(t *testing.T) {
		t.Parallel()
		next := "https://example.invalid/v2/app.ipa"
		resp, _ := runPlanIPAContent(t, ipaPlanCase{config: configured(next), plan: existing(next, str(digest)), state: existing(url, str(digest))})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if !planString(t, resp, ipaSHA256Path).IsUnknown() {
			t.Error("ipa_file_sha256 must be unknown for a URL that has not been fetched")
		}
		derivedAreUnknown(t, resp, true)
	})

	t.Run("a URL whose digest Read cleared plans an upload", func(t *testing.T) {
		t.Parallel()
		state := existing(url, types.StringNull())
		resp, _ := runPlanIPAContent(t, ipaPlanCase{config: configured(url), plan: state, state: state})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if !planString(t, resp, ipaSHA256Path).IsUnknown() {
			t.Error("ipa_file_sha256 must be unknown")
		}
	})

	t.Run("removing the source clears the digest", func(t *testing.T) {
		t.Parallel()
		state := existing(file, str(digest))
		resp, _ := runPlanIPAContent(t, ipaPlanCase{config: pvs{}, plan: state.with(ipaSourcePath, types.StringNull()), state: state})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if got := planString(t, resp, ipaSHA256Path); !got.IsNull() {
			t.Errorf("ipa_file_sha256 = %v, want null once the source is gone", got)
		}
	})
}

func TestPlanIPAContent_SelfServiceIcon(t *testing.T) {
	t.Parallel()
	file, _ := writeIPA(t, "ipa bytes")
	iconID := selfServiceIconPath.AtName("id")
	iconURI := selfServiceIconPath.AtName("uri")

	plan := pvs{
		pv(ipaSourcePath, str(file)),
		pv(iconID, str("5443")),
		pv(iconURI, str("https://example.invalid/icon/old")),
	}

	t.Run("an unset icon id is replanned unknown with its uri", func(t *testing.T) {
		t.Parallel()
		resp, _ := runPlanIPAContent(t, ipaPlanCase{
			create: true,
			config: pvs{pv(ipaSourcePath, str(file)), pv(selfServicePath.AtName("install_button_text"), str("Get"))},
			plan:   plan,
		})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		for _, p := range []path.Path{iconID, iconURI} {
			if !planString(t, resp, p).IsUnknown() {
				t.Errorf("%s must be unknown after an upload replaces the icon", p)
			}
		}
	})

	t.Run("a configured icon id is written back", func(t *testing.T) {
		t.Parallel()
		resp, _ := runPlanIPAContent(t, ipaPlanCase{
			create: true,
			config: pvs{pv(ipaSourcePath, str(file)), pv(iconID, str("5443"))},
			plan:   plan,
		})
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if got := planString(t, resp, iconID); got.IsUnknown() || got.ValueString() != "5443" {
			t.Errorf("icon id = %v, want the configured value", got)
		}
	})
}
