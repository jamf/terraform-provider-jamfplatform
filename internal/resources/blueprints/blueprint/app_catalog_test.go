// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package blueprint

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/blueprints"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/appcatalog"
	"github.com/jamf/terraform-provider-jamfplatform/internal/resources/blueprints/blueprint/components"
)

const hiddenTitleID = "819"

func appCatalogModel(apps ...components.AppCatalogApp) []ComponentBlockModel {
	return []ComponentBlockModel{{AppCatalog: &components.AppCatalogComponent{Apps: apps}}}
}

func idApp(id string) components.AppCatalogApp {
	return components.AppCatalogApp{AppID: types.StringValue(id)}
}

func TestAppCatalogSurvivesTheRoundTripThroughTheBlueprintModel(t *testing.T) {
	t.Parallel()

	written := appCatalogModel(idApp("0BC"), idApp("0C9"))
	written[0].Name = types.StringValue("Apps")
	written[0].AppCatalog.Apps[1].MaintenanceWindows = []components.AppCatalogMaintenanceWindow{{
		StartTime: types.StringValue("22:00:00"), EndTime: types.StringValue("06:00:00"), TimeZone: types.StringNull(),
		Recurrence: types.StringValue("daily"), RepeatEveryWeeks: types.Int64Null(),
		WeekDays: types.SetNull(types.StringType), MonthDays: types.SetNull(types.Int64Type),
		StartDate: types.StringValue("2026-12-10"), EndDate: types.StringNull(),
	}}

	r := NewBlueprintResource().(*BlueprintResource)
	model := &BlueprintResourceModel{Name: types.StringValue("bp"), ComponentBlocks: written}
	steps, diags := r.buildSteps(context.Background(), model, nil)
	if diags.HasError() {
		t.Fatalf("buildSteps: %v", diags)
	}
	if len(steps) != 1 || len(steps[0].Components) != 1 || steps[0].Components[0].Identifier != appcatalog.ComponentIdentifier {
		t.Fatalf("steps = %+v", steps)
	}

	detail := &blueprints.BlueprintDetail{ID: "bp-1", Name: "bp", Steps: steps}
	read := &BlueprintResourceModel{ComponentBlocks: written}
	if diags := updateModelFromAPIResponse(context.Background(), read, detail); diags.HasError() {
		t.Fatalf("updateModelFromAPIResponse: %v", diags)
	}

	got := read.ComponentBlocks[0].AppCatalog
	if got == nil || len(got.Apps) != 2 {
		t.Fatalf("component = %+v", got)
	}
	if got.Apps[0].AppID.ValueString() != "0BC" || got.Apps[0].MaintenanceWindows != nil {
		t.Errorf("first app = %+v", got.Apps[0])
	}
	window := got.Apps[1].MaintenanceWindows
	if len(window) != 1 || window[0].StartTime.ValueString() != "22:00:00" || window[0].Recurrence.ValueString() != "daily" {
		t.Errorf("second app = %+v", got.Apps[1])
	}
}

func TestAppCatalogIsNotAlsoKeptAsARawComponentUnlessAuthoredThere(t *testing.T) {
	t.Parallel()

	config, err := json.Marshal(map[string]any{"apps": []any{map[string]any{"appId": "0BC"}}})
	if err != nil {
		t.Fatal(err)
	}
	step := blueprints.BlueprintStep{Components: []blueprints.Component{{Identifier: appcatalog.ComponentIdentifier, Configuration: config}}}

	typed, _ := mapStepComponents(context.Background(), &diag.Diagnostics{}, step, nil, nil)
	if typed.AppCatalog == nil || len(typed.Components) != 0 {
		t.Errorf("an App Catalog component must populate app_catalog and not raw_component: %+v", typed)
	}

	raw, _ := mapStepComponents(context.Background(), &diag.Diagnostics{}, step, map[string]struct{}{appcatalog.ComponentIdentifier: {}}, nil)
	if raw.AppCatalog != nil || len(raw.Components) != 1 {
		t.Errorf("an author who chose raw_component keeps it there: %+v", raw)
	}
}

func appCatalogBlock(t *testing.T, apps ...attr.Value) types.List {
	t.Helper()

	blockType := elementType(t, path.Root("component_blocks")).(types.ObjectType)
	componentType := blockType.AttrTypes["app_catalog"].(types.ObjectType)
	appType := componentType.AttrTypes["apps"].(types.ListType).ElemType

	list, diags := types.ListValue(appType, apps)
	if diags.HasError() {
		t.Fatalf("apps: %v", diags)
	}
	component := objectOf(t, componentType, map[string]attr.Value{"apps": list})
	return blockWith(t, map[string]attr.Value{"app_catalog": component})
}

func withID(t *testing.T, id string) attr.Value {
	t.Helper()
	return appValue(t, types.StringValue(id))
}

func appValue(t *testing.T, id types.String) attr.Value {
	t.Helper()

	blockType := elementType(t, path.Root("component_blocks")).(types.ObjectType)
	componentType := blockType.AttrTypes["app_catalog"].(types.ObjectType)
	appType := componentType.AttrTypes["apps"].(types.ListType).ElemType
	return objectOf(t, appType, map[string]attr.Value{"app_id": id})
}

type probeStub struct {
	absent   map[string]bool
	requests atomic.Int32
	status   int
}

func (s *probeStub) client(t *testing.T) *blueprints.Client {
	t.Helper()
	return newStubBlueprintsClient(t, func(w http.ResponseWriter, r *http.Request) {
		s.requests.Add(1)
		if s.status != 0 {
			w.WriteHeader(s.status)
			_, _ = w.Write([]byte(`{"httpStatus":500,"errors":[]}`))
			return
		}
		var body struct {
			Steps []struct {
				Components []struct {
					Configuration struct {
						Apps []struct {
							AppID string `json:"appId"`
						} `json:"apps"`
					} `json:"configuration"`
				} `json:"components"`
			} `json:"steps"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var details []string
		for index, app := range body.Steps[0].Components[0].Configuration.Apps {
			if s.absent[app.AppID] || strings.HasPrefix(app.AppID, "ZZZ") {
				details = append(details, fmt.Sprintf(`{"code":"NOT_FOUND","field":"steps[0].components[0].configuration.apps[%d].appId","description":"x"}`, index))
			}
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"httpStatus":400,"errors":[` + strings.Join(details, ",") + `]}`))
	})
}

func planDiagnostics(t *testing.T, r *BlueprintResource, blocks types.List, stateBlocks *types.List, stateName string) diag.Diagnostics {
	t.Helper()

	plan, state, config := blueprintPlanParts(t, blocks, "bp", stateBlocks, stateName)
	resp := &resource.ModifyPlanResponse{Plan: plan}
	r.ModifyPlan(context.Background(), resource.ModifyPlanRequest{Config: config, Plan: plan, State: state}, resp)
	return resp.Diagnostics
}

func newAppCatalogResource(t *testing.T, stub *probeStub) *BlueprintResource {
	t.Helper()
	r := NewBlueprintResource().(*BlueprintResource)
	if stub != nil {
		r.appCatalog = appcatalog.NewProber(stub.client(t))
	}
	return r
}

func summaries(diags diag.Diagnostics) []string {
	var out []string
	for _, d := range diags.Errors() {
		out = append(out, d.Summary())
	}
	return out
}

func TestValidateAppCatalog_CreateReportsAnAppTheCatalogueLacks(t *testing.T) {
	t.Parallel()

	stub := &probeStub{absent: map[string]bool{"027": true}}
	r := newAppCatalogResource(t, stub)

	diags := planDiagnostics(t, r, appCatalogBlock(t, withID(t, "0BC"), withID(t, "027"), withID(t, "0C9")), nil, "")

	errs := diags.Errors()
	if len(errs) != 1 || errs[0].Summary() != "App is not in the Jamf App Catalog" {
		t.Fatalf("errors = %v", summaries(diags))
	}
	withPath, _ := errs[0].(interface{ Path() path.Path })
	if withPath == nil || withPath.Path().String() != "component_blocks[0].app_catalog.apps[1].app_id" {
		t.Errorf("the error is not on the missing app's app_id: %v", errs[0])
	}
	if stub.requests.Load() != 1 {
		t.Errorf("requests = %d, want one probe for the three apps", stub.requests.Load())
	}
}

func TestValidateAppCatalog_ATitleTheListOmitsPassesWhenTheServiceHoldsIt(t *testing.T) {
	t.Parallel()

	stub := &probeStub{}
	r := newAppCatalogResource(t, stub)

	diags := planDiagnostics(t, r, appCatalogBlock(t, withID(t, hiddenTitleID)), nil, "")
	if len(diags) != 0 {
		t.Fatalf("an id the title list does not name is valid when the service holds it: %v", diags)
	}
	if stub.requests.Load() != 1 {
		t.Errorf("requests = %d, want the service asked once", stub.requests.Load())
	}
}

func TestValidateAppCatalog_UpdateOnlyChecksABlockWhoseComponentChanged(t *testing.T) {
	t.Parallel()

	stub := &probeStub{absent: map[string]bool{"027": true}}
	r := newAppCatalogResource(t, stub)

	stored := appCatalogBlock(t, withID(t, "027"))
	unchanged := stored

	diags := planDiagnostics(t, r, unchanged, &stored, "old name")
	if diags.HasError() || stub.requests.Load() != 0 {
		t.Fatalf("a rename must not re-check apps: errors %v, requests %d", summaries(diags), stub.requests.Load())
	}

	changed := appCatalogBlock(t, withID(t, "027"), withID(t, "0C9"))
	diags = planDiagnostics(t, r, changed, &stored, "old name")
	if got := summaries(diags); len(got) != 1 || got[0] != "App is not in the Jamf App Catalog" {
		t.Errorf("a changed component is checked in full: %v", got)
	}
}

func TestValidateAppCatalog_ANoChangePlanChecksNothing(t *testing.T) {
	t.Parallel()

	stub := &probeStub{absent: map[string]bool{"027": true}}
	r := newAppCatalogResource(t, stub)

	stored := appCatalogBlock(t, withID(t, "027"))
	if diags := planDiagnostics(t, r, stored, &stored, "bp"); diags.HasError() || len(diags) != 0 || stub.requests.Load() != 0 {
		t.Errorf("a plan that changes nothing must be silent: %v, %d requests", diags, stub.requests.Load())
	}
}

func TestValidateAppCatalog_SkipsAnIDStillUnknown(t *testing.T) {
	t.Parallel()

	stub := &probeStub{}
	r := newAppCatalogResource(t, stub)

	diags := planDiagnostics(t, r, appCatalogBlock(t, appValue(t, types.StringUnknown())), nil, "")
	if len(diags) != 0 || stub.requests.Load() != 0 {
		t.Errorf("an unknown id is left to the create: %v, %d requests", diags, stub.requests.Load())
	}
}

func TestValidateAppCatalog_ASwitchedOffCheckAsksNothing(t *testing.T) {
	t.Parallel()

	r := newAppCatalogResource(t, nil)

	if diags := planDiagnostics(t, r, appCatalogBlock(t, withID(t, "027")), nil, ""); len(diags) != 0 {
		t.Errorf("with the probe off, an id the catalogue lacks passes the plan: %v", diags)
	}
}

func TestValidateAppCatalog_AnUnusableCheckIsAWarning(t *testing.T) {
	t.Parallel()

	for name, stub := range map[string]*probeStub{
		"server error": {status: http.StatusInternalServerError},
		"forbidden":    {status: http.StatusForbidden},
	} {
		r := newAppCatalogResource(t, stub)
		diags := planDiagnostics(t, r, appCatalogBlock(t, withID(t, "0C9")), nil, "")
		if diags.HasError() || len(diags.Warnings()) != 1 || diags.Warnings()[0].Summary() != "Could not check which apps the Jamf App Catalog carries" {
			t.Errorf("%s: diagnostics = %v", name, diags)
		}
	}
}

func TestValidateAppCatalog_AnUnconfiguredResourceChecksNothing(t *testing.T) {
	t.Parallel()

	r := NewBlueprintResource().(*BlueprintResource)
	if diags := planDiagnostics(t, r, appCatalogBlock(t, withID(t, "0C9")), nil, ""); len(diags) != 0 {
		t.Errorf("diagnostics = %v", diags)
	}
}

func TestChangedAppCatalogApps_UnknownBlocksAndComponentsAreSkipped(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	blockType := elementType(t, path.Root("component_blocks")).(types.ObjectType)
	componentType := blockType.AttrTypes["app_catalog"].(types.ObjectType)

	for name, blocks := range map[string]types.List{
		"unknown blocks":      types.ListUnknown(blockType),
		"null blocks":         types.ListNull(blockType),
		"unknown component":   blockWith(t, map[string]attr.Value{"app_catalog": types.ObjectUnknown(componentType.AttrTypes)}),
		"null component":      blockWith(t, map[string]attr.Value{}),
		"unknown apps":        blockWith(t, map[string]attr.Value{"app_catalog": objectOf(t, componentType, map[string]attr.Value{"apps": types.ListUnknown(componentType.AttrTypes["apps"].(types.ListType).ElemType)})}),
		"unknown app element": blockWith(t, map[string]attr.Value{"app_catalog": objectOf(t, componentType, map[string]attr.Value{"apps": listOf(t, componentType.AttrTypes["apps"].(types.ListType).ElemType, types.ObjectUnknown(componentType.AttrTypes["apps"].(types.ListType).ElemType.(types.ObjectType).AttrTypes))})}),
	} {
		plan, state, _ := blueprintPlanParts(t, blocks, "bp", nil, "")
		if got := changedAppCatalogApps(ctx, plan, state, false); len(got) != 0 {
			t.Errorf("%s: apps = %v", name, got)
		}
	}
}
