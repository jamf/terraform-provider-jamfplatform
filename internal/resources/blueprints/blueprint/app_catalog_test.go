// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package blueprint

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/blueprints"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/appcatalog"
	"github.com/jamf/terraform-provider-jamfplatform/internal/providerdata"
	"github.com/jamf/terraform-provider-jamfplatform/internal/resources/blueprints/blueprint/components"
)

type fakeTitleCatalog struct {
	titles []pro.AppTitle
	err    error
}

func (f fakeTitleCatalog) Titles(context.Context) ([]pro.AppTitle, error) { return f.titles, f.err }

func standardTitles() []pro.AppTitle {
	return []pro.AppTitle{
		{ID: "0BC", TitleName: "Google Chrome"},
		{ID: "0C9", TitleName: "Slack"},
		{ID: "0B3", TitleName: "Mozilla Firefox"},
		{ID: "027", TitleName: "Not In The Catalogue"},
		{ID: "00A", TitleName: "ExpressVPN"},
		{ID: "00B", TitleName: "ExpressVPN"},
	}
}

func titleCache(t *testing.T, titles []pro.AppTitle, readErr error) *providerdata.AppTitleCatalogCache {
	t.Helper()
	data := providerdata.New(jamfplatform.NewClient("http://127.0.0.1:1", "id", "secret"))
	return providerdata.ConfigureAppTitleCatalog(data, func(context.Context, *pro.Client) ([]pro.AppTitle, error) {
		return titles, readErr
	})
}

func appCatalogModel(apps ...components.AppCatalogApp) []ComponentBlockModel {
	return []ComponentBlockModel{{AppCatalog: &components.AppCatalogComponent{Apps: apps}}}
}

func namedApp(name string) components.AppCatalogApp {
	return components.AppCatalogApp{AppName: types.StringValue(name), AppID: types.StringUnknown()}
}

func TestResolveAppCatalogIDs_SetsEveryIDFromItsName(t *testing.T) {
	t.Parallel()

	blocks := appCatalogModel(namedApp("Google Chrome"), namedApp("Slack"))
	diags := resolveAppCatalogIDs(context.Background(), fakeTitleCatalog{titles: standardTitles()}, blocks)
	if diags.HasError() {
		t.Fatalf("unexpected errors: %v", diags)
	}
	apps := blocks[0].AppCatalog.Apps
	if apps[0].AppID.ValueString() != "0BC" || apps[1].AppID.ValueString() != "0C9" {
		t.Errorf("ids = %s, %s", apps[0].AppID, apps[1].AppID)
	}
}

func TestResolveAppCatalogIDs_ReportsOnTheAppNameAttribute(t *testing.T) {
	t.Parallel()

	blocks := appCatalogModel(namedApp("Slack"), namedApp("google chrome"), namedApp("ExpressVPN"))
	diags := resolveAppCatalogIDs(context.Background(), fakeTitleCatalog{titles: standardTitles()}, blocks)

	errs := diags.Errors()
	if len(errs) != 2 {
		t.Fatalf("errors = %v, want one for the miscased name and one for the shared name", errs)
	}
	wantPaths := []string{
		"component_blocks[0].app_catalog.apps[1].app_name",
		"component_blocks[0].app_catalog.apps[2].app_name",
	}
	for index, e := range errs {
		withPath, ok := e.(interface{ Path() path.Path })
		if !ok || withPath.Path().String() != wantPaths[index] {
			t.Errorf("error %d is not attached to %s: %v", index, wantPaths[index], e)
		}
	}
	if !strings.Contains(errs[1].Detail(), "00A") || !strings.Contains(errs[1].Detail(), "00B") || !strings.Contains(errs[1].Detail(), "raw_component") {
		t.Errorf("an ambiguous name must name both ids and the way out: %s", errs[1].Detail())
	}
	if blocks[0].AppCatalog.Apps[0].AppID.ValueString() != "0C9" {
		t.Error("an app that resolves is still given its id when a later one fails")
	}
}

func TestResolveAppCatalogIDs_KeepsAnIDThePlanAlreadyHolds(t *testing.T) {
	t.Parallel()

	kept := components.AppCatalogApp{AppName: types.StringValue("Google Chrome"), AppID: types.StringValue("planned-id")}
	blocks := appCatalogModel(kept, namedApp("Slack"))
	diags := resolveAppCatalogIDs(context.Background(), fakeTitleCatalog{titles: standardTitles()}, blocks)
	if diags.HasError() {
		t.Fatalf("unexpected errors: %v", diags)
	}
	apps := blocks[0].AppCatalog.Apps
	if apps[0].AppID.ValueString() != "planned-id" || apps[1].AppID.ValueString() != "0C9" {
		t.Errorf("ids = %s, %s, want the planned id kept and the unknown one resolved", apps[0].AppID, apps[1].AppID)
	}
}

func TestResolveAppCatalogIDs_StopsOnAnUnreadableList(t *testing.T) {
	t.Parallel()

	blocks := appCatalogModel(namedApp("Slack"), namedApp("Google Chrome"), namedApp("Mozilla Firefox"))
	diags := resolveAppCatalogIDs(context.Background(), fakeTitleCatalog{err: errors.New("403 forbidden")}, blocks)
	if len(diags.Errors()) != 1 || !strings.Contains(diags.Errors()[0].Detail(), "403 forbidden") {
		t.Errorf("want one error carrying the read failure, got %v", diags)
	}
}

func TestResolveAppCatalogIDs_IgnoresBlocksWithoutTheComponent(t *testing.T) {
	t.Parallel()

	if diags := resolveAppCatalogIDs(context.Background(), nil, []ComponentBlockModel{{}, {}}); len(diags) != 0 {
		t.Errorf("unexpected diagnostics: %v", diags)
	}
}

func TestHydrateAppCatalogNames(t *testing.T) {
	t.Parallel()

	read := func(id string) components.AppCatalogApp {
		return components.AppCatalogApp{AppName: types.StringNull(), AppID: types.StringValue(id)}
	}

	t.Run("the catalogue's canonical name wins over a prior one", func(t *testing.T) {
		t.Parallel()
		blocks := appCatalogModel(read("0BC"))
		diags := hydrateAppCatalogNames(context.Background(), fakeTitleCatalog{titles: standardTitles()}, blocks, map[string]string{"0BC": "chrome"})
		if diags.HasError() || len(diags) != 0 || blocks[0].AppCatalog.Apps[0].AppName.ValueString() != "Google Chrome" {
			t.Errorf("name = %s, diagnostics = %v", blocks[0].AppCatalog.Apps[0].AppName, diags)
		}
	})

	t.Run("a prior name stands in when the list cannot be read", func(t *testing.T) {
		t.Parallel()
		blocks := appCatalogModel(read("0BC"))
		diags := hydrateAppCatalogNames(context.Background(), fakeTitleCatalog{err: errors.New("down")}, blocks, map[string]string{"0BC": "Google Chrome"})
		if len(diags) != 0 || blocks[0].AppCatalog.Apps[0].AppName.ValueString() != "Google Chrome" {
			t.Errorf("name = %s, diagnostics = %v", blocks[0].AppCatalog.Apps[0].AppName, diags)
		}
	})

	t.Run("an app nothing can name is a warning and a null name, never an error", func(t *testing.T) {
		t.Parallel()
		blocks := appCatalogModel(read("0BC"), read("ZZZ"))
		diags := hydrateAppCatalogNames(context.Background(), fakeTitleCatalog{titles: standardTitles()}, blocks, nil)
		if diags.HasError() || len(diags.Warnings()) != 1 {
			t.Fatalf("diagnostics = %v", diags)
		}
		if !blocks[0].AppCatalog.Apps[1].AppName.IsNull() {
			t.Errorf("name = %s, want null", blocks[0].AppCatalog.Apps[1].AppName)
		}
		withPath, _ := diags.Warnings()[0].(interface{ Path() path.Path })
		if withPath == nil || withPath.Path().String() != "component_blocks[0].app_catalog.apps[1].app_name" {
			t.Errorf("warning is not on the app's app_name: %v", diags.Warnings()[0])
		}
	})

	t.Run("a failed list read is one warning that carries the error", func(t *testing.T) {
		t.Parallel()
		blocks := appCatalogModel(read("0BC"), read("0C9"))
		diags := hydrateAppCatalogNames(context.Background(), fakeTitleCatalog{err: errors.New("503 unavailable")}, blocks, nil)
		if diags.HasError() || len(diags.Warnings()) != 1 {
			t.Fatalf("diagnostics = %v", diags)
		}
		detail := diags.Warnings()[0].Detail()
		if !strings.Contains(detail, "503 unavailable") || !strings.Contains(detail, "0BC") || !strings.Contains(detail, "0C9") {
			t.Errorf("the warning must carry the read error and the ids it could not name: %s", detail)
		}
	})

	t.Run("a nil catalogue falls back and does not panic", func(t *testing.T) {
		t.Parallel()
		blocks := appCatalogModel(read("0BC"))
		hydrateAppCatalogNames(context.Background(), nil, blocks, map[string]string{"0BC": "Google Chrome"})
		if blocks[0].AppCatalog.Apps[0].AppName.ValueString() != "Google Chrome" {
			t.Error("the prior name was not used")
		}
	})
}

func TestAppCatalogNamesByID_KeepsOnlyResolvedPairs(t *testing.T) {
	t.Parallel()

	blocks := appCatalogModel(
		components.AppCatalogApp{AppName: types.StringValue("Slack"), AppID: types.StringValue("0C9")},
		components.AppCatalogApp{AppName: types.StringValue("Zoom"), AppID: types.StringUnknown()},
		components.AppCatalogApp{AppName: types.StringNull(), AppID: types.StringValue("0BC")},
	)
	got := appCatalogNamesByID(blocks)
	if len(got) != 1 || got["0C9"] != "Slack" {
		t.Errorf("names = %v", got)
	}
}

func TestTitleCatalog_ANilCacheIsANilInterface(t *testing.T) {
	t.Parallel()

	if titleCatalog(nil) != nil {
		t.Error("an unconfigured cache must read as no catalogue, not as a non-nil interface holding nil")
	}
}

func TestAppCatalogSurvivesTheRoundTripThroughTheBlueprintModel(t *testing.T) {
	t.Parallel()

	written := appCatalogModel(namedApp("Google Chrome"), namedApp("Slack"))
	written[0].Name = types.StringValue("Apps")
	written[0].AppCatalog.Apps[1].MaintenanceWindows = []components.AppCatalogMaintenanceWindow{{
		StartTime: types.StringValue("22:00:00"), EndTime: types.StringValue("06:00:00"), TimeZone: types.StringNull(),
		Recurrence: types.StringValue("daily"), RepeatEveryWeeks: types.Int64Null(),
		WeekDays: types.SetNull(types.StringType), MonthDays: types.SetNull(types.Int64Type),
		StartDate: types.StringValue("2026-12-10"), EndDate: types.StringNull(),
	}}
	catalog := fakeTitleCatalog{titles: standardTitles()}
	if diags := resolveAppCatalogIDs(context.Background(), catalog, written); diags.HasError() {
		t.Fatalf("resolve: %v", diags)
	}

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
	prior := appCatalogNamesByID(read.ComponentBlocks)
	if diags := updateModelFromAPIResponse(context.Background(), read, detail); diags.HasError() {
		t.Fatalf("updateModelFromAPIResponse: %v", diags)
	}
	if diags := hydrateAppCatalogNames(context.Background(), catalog, read.ComponentBlocks, prior); len(diags) != 0 {
		t.Fatalf("hydrate: %v", diags)
	}

	got := read.ComponentBlocks[0].AppCatalog
	if got == nil || len(got.Apps) != 2 {
		t.Fatalf("component = %+v", got)
	}
	if got.Apps[0].AppName.ValueString() != "Google Chrome" || got.Apps[0].AppID.ValueString() != "0BC" || got.Apps[0].MaintenanceWindows != nil {
		t.Errorf("first app = %+v", got.Apps[0])
	}
	window := got.Apps[1].MaintenanceWindows
	if got.Apps[1].AppName.ValueString() != "Slack" || len(window) != 1 || window[0].StartTime.ValueString() != "22:00:00" || window[0].Recurrence.ValueString() != "daily" {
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

func appValue(t *testing.T, name, id types.String) attr.Value {
	t.Helper()

	blockType := elementType(t, path.Root("component_blocks")).(types.ObjectType)
	componentType := blockType.AttrTypes["app_catalog"].(types.ObjectType)
	appType := componentType.AttrTypes["apps"].(types.ListType).ElemType
	return objectOf(t, appType, map[string]attr.Value{"app_name": name, "app_id": id})
}

func named(t *testing.T, name string) attr.Value {
	t.Helper()
	return appValue(t, types.StringValue(name), types.StringUnknown())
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

func newAppCatalogResource(t *testing.T, stub *probeStub, titles []pro.AppTitle, readErr error) *BlueprintResource {
	t.Helper()
	r := NewBlueprintResource().(*BlueprintResource)
	r.titles = titleCache(t, titles, readErr)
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
	r := newAppCatalogResource(t, stub, standardTitles(), nil)

	diags := planDiagnostics(t, r, appCatalogBlock(t, named(t, "Google Chrome"), named(t, "Not In The Catalogue"), named(t, "Slack")), nil, "")

	errs := diags.Errors()
	if len(errs) != 1 || errs[0].Summary() != "App is not in the Jamf App Catalog" {
		t.Fatalf("errors = %v", summaries(diags))
	}
	withPath, _ := errs[0].(interface{ Path() path.Path })
	if withPath == nil || withPath.Path().String() != "component_blocks[0].app_catalog.apps[1].app_name" {
		t.Errorf("the error is not on the missing app's app_name: %v", errs[0])
	}
	if stub.requests.Load() != 1 {
		t.Errorf("requests = %d, want one probe for the three apps", stub.requests.Load())
	}
}

func TestValidateAppCatalog_ANameNoTitleCarriesIsRefusedWithoutAskingTheService(t *testing.T) {
	t.Parallel()

	stub := &probeStub{}
	r := newAppCatalogResource(t, stub, standardTitles(), nil)

	diags := planDiagnostics(t, r, appCatalogBlock(t, named(t, "Slack"), named(t, "Google Crome")), nil, "")
	if got := summaries(diags); len(got) != 1 || got[0] != "App not found" {
		t.Fatalf("errors = %v", got)
	}
	if stub.requests.Load() != 0 {
		t.Errorf("requests = %d; the service is only asked once every name has resolved", stub.requests.Load())
	}
}

func TestValidateAppCatalog_UpdateOnlyChecksABlockWhoseComponentChanged(t *testing.T) {
	t.Parallel()

	stub := &probeStub{absent: map[string]bool{"027": true}}
	r := newAppCatalogResource(t, stub, standardTitles(), nil)

	stored := appCatalogBlock(t, appValue(t, types.StringValue("Not In The Catalogue"), types.StringValue("027")))
	unchanged := stored

	diags := planDiagnostics(t, r, unchanged, &stored, "old name")
	if diags.HasError() || stub.requests.Load() != 0 {
		t.Fatalf("a rename must not re-check apps: errors %v, requests %d", summaries(diags), stub.requests.Load())
	}

	changed := appCatalogBlock(t, appValue(t, types.StringValue("Not In The Catalogue"), types.StringValue("027")), named(t, "Slack"))
	diags = planDiagnostics(t, r, changed, &stored, "old name")
	if got := summaries(diags); len(got) != 1 || got[0] != "App is not in the Jamf App Catalog" {
		t.Errorf("a changed component is checked in full: %v", got)
	}
}

func TestValidateAppCatalog_ANoChangePlanChecksNothing(t *testing.T) {
	t.Parallel()

	stub := &probeStub{absent: map[string]bool{"027": true}}
	r := newAppCatalogResource(t, stub, standardTitles(), nil)

	stored := appCatalogBlock(t, appValue(t, types.StringValue("Not In The Catalogue"), types.StringValue("027")))
	if diags := planDiagnostics(t, r, stored, &stored, "bp"); diags.HasError() || len(diags) != 0 || stub.requests.Load() != 0 {
		t.Errorf("a plan that changes nothing must be silent: %v, %d requests", diags, stub.requests.Load())
	}
}

func TestValidateAppCatalog_SkipsANameStillUnknown(t *testing.T) {
	t.Parallel()

	stub := &probeStub{}
	r := newAppCatalogResource(t, stub, standardTitles(), nil)

	diags := planDiagnostics(t, r, appCatalogBlock(t, appValue(t, types.StringUnknown(), types.StringUnknown())), nil, "")
	if len(diags) != 0 || stub.requests.Load() != 0 {
		t.Errorf("an unknown name is left to the create: %v, %d requests", diags, stub.requests.Load())
	}
}

func TestValidateAppCatalog_ASwitchedOffCheckStillResolvesNames(t *testing.T) {
	t.Parallel()

	r := newAppCatalogResource(t, nil, standardTitles(), nil)

	if diags := planDiagnostics(t, r, appCatalogBlock(t, named(t, "Not In The Catalogue")), nil, ""); len(diags) != 0 {
		t.Errorf("with the probe off, a title the catalogue lacks passes the plan: %v", diags)
	}
	if got := summaries(planDiagnostics(t, r, appCatalogBlock(t, named(t, "Nonexistent")), nil, "")); len(got) != 1 || got[0] != "App not found" {
		t.Errorf("errors = %v", got)
	}
}

func TestValidateAppCatalog_AnUnusableCheckIsAWarning(t *testing.T) {
	t.Parallel()

	for name, stub := range map[string]*probeStub{
		"server error": {status: http.StatusInternalServerError},
		"forbidden":    {status: http.StatusForbidden},
	} {
		r := newAppCatalogResource(t, stub, standardTitles(), nil)
		diags := planDiagnostics(t, r, appCatalogBlock(t, named(t, "Slack")), nil, "")
		if diags.HasError() || len(diags.Warnings()) != 1 || diags.Warnings()[0].Summary() != "Could not check which apps the Jamf App Catalog carries" {
			t.Errorf("%s: diagnostics = %v", name, diags)
		}
	}
}

func TestValidateAppCatalog_AnUnreadableTitleListIsOneWarning(t *testing.T) {
	t.Parallel()

	stub := &probeStub{}
	r := newAppCatalogResource(t, stub, nil, errors.New("403 forbidden"))

	diags := planDiagnostics(t, r, appCatalogBlock(t, named(t, "Slack"), named(t, "Google Chrome")), nil, "")
	if diags.HasError() || len(diags.Warnings()) != 1 || diags.Warnings()[0].Summary() != "Could not check the App Catalog apps" {
		t.Fatalf("diagnostics = %v", diags)
	}
	if stub.requests.Load() != 0 {
		t.Error("nothing resolved, so nothing can be sent")
	}
}

func TestValidateAppCatalog_AnUnconfiguredResourceChecksNothing(t *testing.T) {
	t.Parallel()

	r := NewBlueprintResource().(*BlueprintResource)
	if diags := planDiagnostics(t, r, appCatalogBlock(t, named(t, "Slack")), nil, ""); len(diags) != 0 {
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
