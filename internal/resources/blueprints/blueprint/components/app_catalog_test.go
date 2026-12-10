// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package components

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func stringSet(values ...string) types.Set {
	elements := make([]attr.Value, 0, len(values))
	for _, value := range values {
		elements = append(elements, types.StringValue(value))
	}
	return types.SetValueMust(types.StringType, elements)
}

func intSet(values ...int64) types.Set {
	elements := make([]attr.Value, 0, len(values))
	for _, value := range values {
		elements = append(elements, types.Int64Value(value))
	}
	return types.SetValueMust(types.Int64Type, elements)
}

func dailyWindow() AppCatalogMaintenanceWindow {
	return AppCatalogMaintenanceWindow{
		StartTime:        types.StringValue("22:00:00"),
		EndTime:          types.StringValue("06:00:00"),
		TimeZone:         types.StringNull(),
		Recurrence:       types.StringValue("daily"),
		RepeatEveryWeeks: types.Int64Null(),
		WeekDays:         types.SetNull(types.StringType),
		MonthDays:        types.SetNull(types.Int64Type),
		StartDate:        types.StringValue("2026-12-10"),
		EndDate:          types.StringNull(),
	}
}

func appWith(id string, windows ...AppCatalogMaintenanceWindow) AppCatalogApp {
	return AppCatalogApp{AppID: types.StringValue(id), MaintenanceWindows: windows}
}

func TestAppCatalogToRawConfiguration_PinsTheWireShape(t *testing.T) {
	t.Parallel()

	weekly := dailyWindow()
	weekly.Recurrence = types.StringValue("weekly")
	weekly.RepeatEveryWeeks = types.Int64Value(2)
	weekly.WeekDays = stringSet("saturday")
	weekly.TimeZone = types.StringValue("Europe/London")
	weekly.EndDate = types.StringValue("2027-06-30")

	monthly := dailyWindow()
	monthly.Recurrence = types.StringValue("monthly")
	monthly.MonthDays = intSet(15)

	component := &AppCatalogComponent{Apps: []AppCatalogApp{
		appWith("0BC"),
		appWith("0C9", weekly, monthly),
	}}

	raw, err := component.ToRawConfiguration()
	if err != nil {
		t.Fatalf("ToRawConfiguration: %v", err)
	}

	var got struct {
		Apps []struct {
			AppID                   string `json:"appId"`
			DeploymentConfiguration *struct {
				Schedule []map[string]any `json:"schedule"`
			} `json:"deploymentConfiguration"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decoding %s: %v", raw, err)
	}
	if len(got.Apps) != 2 || got.Apps[0].AppID != "0BC" || got.Apps[1].AppID != "0C9" {
		t.Fatalf("apps = %s", raw)
	}
	if got.Apps[0].DeploymentConfiguration != nil {
		t.Errorf("an app with no maintenance windows must send no deploymentConfiguration: %s", raw)
	}

	windows := got.Apps[1].DeploymentConfiguration.Schedule
	if len(windows) != 2 {
		t.Fatalf("windows = %v", windows)
	}
	first := windows[0]
	for key, want := range map[string]any{
		"startTime": "22:00:00", "endTime": "06:00:00", "repeat": "weekly", "repeatFrequency": float64(2),
		"startDate": "2026-12-10", "endDate": "2027-06-30", "timeZone": "Europe/London",
	} {
		if first[key] != want {
			t.Errorf("weekly window %s = %v, want %v", key, first[key], want)
		}
	}
	if days, _ := first["weekDays"].([]any); len(days) != 1 || days[0] != "saturday" {
		t.Errorf("weekDays = %v", first["weekDays"])
	}
	if _, present := first["monthDays"]; present {
		t.Errorf("a weekly window must send no monthDays: %v", first)
	}
	second := windows[1]
	if days, _ := second["monthDays"].([]any); len(days) != 1 || days[0] != float64(15) {
		t.Errorf("monthDays = %v", second["monthDays"])
	}
	for _, key := range []string{"weekDays", "repeatFrequency", "timeZone", "endDate"} {
		if _, present := second[key]; present {
			t.Errorf("a monthly window must not send %s: %v", key, second)
		}
	}
}

func TestAppCatalogToRawConfiguration_RefusesAnAppWithoutAnID(t *testing.T) {
	t.Parallel()

	for name, id := range map[string]types.String{"unknown": types.StringUnknown(), "null": types.StringNull(), "empty": types.StringValue("")} {
		component := &AppCatalogComponent{Apps: []AppCatalogApp{{AppID: id}}}
		if _, err := component.ToRawConfiguration(); err == nil || !strings.Contains(err.Error(), "app 0") {
			t.Errorf("%s id: want an error naming the app's position, got %v", name, err)
		}
	}
}

func TestAppCatalogFromRawConfiguration_NormalisesEveryFormOfNoSchedule(t *testing.T) {
	t.Parallel()

	for _, configuration := range []string{
		`{"apps":[{"appId":"0BC"}]}`,
		`{"apps":[{"appId":"0BC","deploymentConfiguration":null}]}`,
		`{"apps":[{"appId":"0BC","deploymentConfiguration":{}}]}`,
		`{"apps":[{"appId":"0BC","deploymentConfiguration":{"schedule":null}}]}`,
		`{"apps":[{"appId":"0BC","deploymentConfiguration":{"schedule":[]}}]}`,
	} {
		var component AppCatalogComponent
		if err := component.FromRawConfiguration(json.RawMessage(configuration)); err != nil {
			t.Fatalf("%s: %v", configuration, err)
		}
		if len(component.Apps) != 1 || component.Apps[0].AppID.ValueString() != "0BC" {
			t.Fatalf("%s: apps = %+v", configuration, component.Apps)
		}
		if component.Apps[0].MaintenanceWindows != nil {
			t.Errorf("%s: maintenance_windows = %+v, want null so the editor's Immediate does not plan a diff", configuration, component.Apps[0].MaintenanceWindows)
		}
	}
}

func TestAppCatalogFromRawConfiguration_ReadsTheEditorsScheduledForm(t *testing.T) {
	t.Parallel()

	const stored = `{"apps":[{"appId":"5E3","deploymentConfiguration":{"schedule":[{"repeat":"weekly","endTime":"06:00:00","weekDays":["saturday","sunday"],"startDate":"2026-12-10","startTime":"22:00:00","repeatFrequency":1}]}}]}`
	var component AppCatalogComponent
	if err := component.FromRawConfiguration(json.RawMessage(stored)); err != nil {
		t.Fatalf("FromRawConfiguration: %v", err)
	}

	window := component.Apps[0].MaintenanceWindows[0]
	if window.StartTime.ValueString() != "22:00:00" || window.EndTime.ValueString() != "06:00:00" {
		t.Errorf("times = %s, %s; want them as the service holds them", window.StartTime, window.EndTime)
	}
	if window.Recurrence.ValueString() != "weekly" || window.RepeatEveryWeeks.ValueInt64() != 1 {
		t.Errorf("recurrence = %s every %d", window.Recurrence, window.RepeatEveryWeeks.ValueInt64())
	}
	if !window.WeekDays.Equal(stringSet("saturday", "sunday")) {
		t.Errorf("week_days = %s", window.WeekDays)
	}
	if !window.MonthDays.IsNull() || !window.TimeZone.IsNull() || !window.EndDate.IsNull() {
		t.Errorf("absent optional fields must read as null: %+v", window)
	}
}

func TestAppCatalogFromRawConfiguration_KeepsNonZeroSeconds(t *testing.T) {
	t.Parallel()

	var component AppCatalogComponent
	raw := json.RawMessage(`{"apps":[{"appId":"0BC","deploymentConfiguration":{"schedule":[{"repeat":"daily","startDate":"2026-12-10","startTime":"22:00:30","endTime":"06:15:45"}]}}]}`)
	if err := component.FromRawConfiguration(raw); err != nil {
		t.Fatalf("FromRawConfiguration: %v", err)
	}
	window := component.Apps[0].MaintenanceWindows[0]
	if window.StartTime.ValueString() != "22:00:30" || window.EndTime.ValueString() != "06:15:45" {
		t.Errorf("a time with seconds must be shown as the service holds it, got %s and %s", window.StartTime, window.EndTime)
	}
}

func TestAppCatalogRoundTrip_PreservesOrder(t *testing.T) {
	t.Parallel()

	weekly := dailyWindow()
	weekly.Recurrence = types.StringValue("weekly")
	weekly.RepeatEveryWeeks = types.Int64Value(3)
	weekly.WeekDays = stringSet("friday", "monday")
	monthly := dailyWindow()
	monthly.Recurrence = types.StringValue("monthly")
	monthly.MonthDays = intSet(31, 1, 15)
	daily := dailyWindow()
	daily.TimeZone = types.StringValue("America/New_York")
	daily.EndDate = types.StringValue("2027-01-31")

	original := &AppCatalogComponent{Apps: []AppCatalogApp{
		appWith("0C9", monthly, daily, weekly),
		appWith("0BC"),
		appWith("0B3", weekly),
	}}
	raw, err := original.ToRawConfiguration()
	if err != nil {
		t.Fatalf("ToRawConfiguration: %v", err)
	}
	var back AppCatalogComponent
	if err := back.FromRawConfiguration(raw); err != nil {
		t.Fatalf("FromRawConfiguration: %v", err)
	}

	if len(back.Apps) != 3 || back.Apps[0].AppID.ValueString() != "0C9" || back.Apps[1].AppID.ValueString() != "0BC" || back.Apps[2].AppID.ValueString() != "0B3" {
		t.Fatalf("apps came back reordered: %+v", back.Apps)
	}
	got := back.Apps[0].MaintenanceWindows
	if len(got) != 3 || got[0].Recurrence.ValueString() != "monthly" || got[1].Recurrence.ValueString() != "daily" || got[2].Recurrence.ValueString() != "weekly" {
		t.Fatalf("windows came back reordered: %+v", got)
	}
	for index, want := range original.Apps[0].MaintenanceWindows {
		if !windowEqual(got[index], want) {
			t.Errorf("window %d = %+v, want %+v", index, got[index], want)
		}
	}
}

func windowEqual(a, b AppCatalogMaintenanceWindow) bool {
	return a.StartTime.Equal(b.StartTime) && a.EndTime.Equal(b.EndTime) && a.TimeZone.Equal(b.TimeZone) &&
		a.Recurrence.Equal(b.Recurrence) && a.RepeatEveryWeeks.Equal(b.RepeatEveryWeeks) &&
		a.WeekDays.Equal(b.WeekDays) && a.MonthDays.Equal(b.MonthDays) && a.StartDate.Equal(b.StartDate) && a.EndDate.Equal(b.EndDate)
}

func TestAppCatalogIdentifierAndClientComponent(t *testing.T) {
	t.Parallel()

	component := &AppCatalogComponent{Apps: []AppCatalogApp{appWith("0C9")}}
	if got := component.GetIdentifier(); got != "com.jamf.alme" {
		t.Errorf("identifier = %q", got)
	}
	client, err := component.ToClientComponent()
	if err != nil {
		t.Fatalf("ToClientComponent: %v", err)
	}
	if client.Identifier != "com.jamf.alme" || string(client.Configuration) != `{"apps":[{"appId":"0C9"}]}` {
		t.Errorf("client component = %s %s", client.Identifier, client.Configuration)
	}
}

func TestAppCatalogSchemaShape(t *testing.T) {
	t.Parallel()

	attributes := AppCatalogComponentSchema()
	apps, ok := attributes["apps"].(schema.ListNestedAttribute)
	if !ok || !apps.IsRequired() {
		t.Fatalf("apps must be a required nested list, got %T", attributes["apps"])
	}
	nested := apps.NestedObject.Attributes
	if !nested["app_id"].IsRequired() || nested["app_id"].IsComputed() {
		t.Error("app_id is what the author supplies")
	}
	if _, present := nested["app_name"]; present {
		t.Error("the stored component carries no app name, so the schema must not have one")
	}
	if !nested["maintenance_windows"].IsOptional() || nested["maintenance_windows"].IsComputed() {
		t.Error("maintenance_windows is optional and must not be computed, so an omitted Immediate reads back as null")
	}
	for _, name := range []string{"week_days", "month_days"} {
		window := nested["maintenance_windows"].(schema.ListNestedAttribute).NestedObject.Attributes
		if _, isSet := window[name].(schema.SetAttribute); !isSet {
			t.Errorf("%s is a set of toggles in the editor", name)
		}
	}
}

func windowObject(t *testing.T, overrides map[string]attr.Value) types.Object {
	t.Helper()

	attributeTypes := map[string]attr.Type{}
	for name, attribute := range appCatalogWindowAttributes() {
		attributeTypes[name] = attribute.GetType()
	}
	values := map[string]attr.Value{
		"start_time":         types.StringValue("22:00:00"),
		"end_time":           types.StringValue("06:00:00"),
		"time_zone":          types.StringNull(),
		"recurrence":         types.StringValue("daily"),
		"repeat_every_weeks": types.Int64Null(),
		"week_days":          types.SetNull(types.StringType),
		"month_days":         types.SetNull(types.Int64Type),
		"start_date":         types.StringValue("2026-12-10"),
		"end_date":           types.StringNull(),
	}
	maps.Copy(values, overrides)
	object, diags := types.ObjectValue(attributeTypes, values)
	if diags.HasError() {
		t.Fatalf("building a window: %v", diags)
	}
	return object
}

func validateWindow(t *testing.T, object types.Object) map[string]string {
	t.Helper()

	resp := &validator.ObjectResponse{}
	maintenanceWindowValidator{}.ValidateObject(context.Background(), validator.ObjectRequest{
		Path:        path.Root("maintenance_windows").AtListIndex(0),
		ConfigValue: object,
	}, resp)

	found := map[string]string{}
	for _, diagnostic := range resp.Diagnostics.Errors() {
		if withPath, ok := diagnostic.(interface{ Path() path.Path }); ok {
			found[withPath.Path().String()] = diagnostic.Summary()
		}
	}
	return found
}

func TestMaintenanceWindowValidator_RecurrenceRules(t *testing.T) {
	t.Parallel()

	const at = "maintenance_windows[0]."
	weekly := map[string]attr.Value{"recurrence": types.StringValue("weekly"), "repeat_every_weeks": types.Int64Value(1), "week_days": stringSet("monday")}
	monthly := map[string]attr.Value{"recurrence": types.StringValue("monthly"), "month_days": intSet(1)}

	for _, tc := range []struct {
		name      string
		overrides map[string]attr.Value
		want      []string
	}{
		{name: "daily alone", overrides: nil},
		{name: "weekly complete", overrides: weekly},
		{name: "monthly complete", overrides: monthly},
		{name: "weekly without its weeks and days", overrides: map[string]attr.Value{"recurrence": types.StringValue("weekly")}, want: []string{"repeat_every_weeks", "week_days"}},
		{name: "monthly without its days", overrides: map[string]attr.Value{"recurrence": types.StringValue("monthly")}, want: []string{"month_days"}},
		{name: "daily carrying weekly and monthly settings", overrides: map[string]attr.Value{"repeat_every_weeks": types.Int64Value(1), "week_days": stringSet("monday"), "month_days": intSet(1)}, want: []string{"repeat_every_weeks", "week_days", "month_days"}},
		{name: "weekly carrying month days", overrides: map[string]attr.Value{"recurrence": types.StringValue("weekly"), "repeat_every_weeks": types.Int64Value(1), "week_days": stringSet("monday"), "month_days": intSet(1)}, want: []string{"month_days"}},
		{name: "monthly carrying weekly settings", overrides: map[string]attr.Value{"recurrence": types.StringValue("monthly"), "month_days": intSet(1), "repeat_every_weeks": types.Int64Value(1), "week_days": stringSet("monday")}, want: []string{"repeat_every_weeks", "week_days"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			found := validateWindow(t, windowObject(t, tc.overrides))
			if len(found) != len(tc.want) {
				t.Fatalf("errors = %v, want attributes %v", found, tc.want)
			}
			for _, name := range tc.want {
				if _, ok := found[at+name]; !ok {
					t.Errorf("no error on %s: %v", name, found)
				}
			}
		})
	}
}

func TestMaintenanceWindowValidator_DefersOnUnknownValues(t *testing.T) {
	t.Parallel()

	for name, overrides := range map[string]map[string]attr.Value{
		"unknown recurrence":     {"recurrence": types.StringUnknown(), "week_days": stringSet("monday")},
		"unknown week days":      {"recurrence": types.StringValue("weekly"), "repeat_every_weeks": types.Int64Value(1), "week_days": types.SetUnknown(types.StringType)},
		"unknown weeks":          {"recurrence": types.StringValue("weekly"), "repeat_every_weeks": types.Int64Unknown(), "week_days": stringSet("monday")},
		"unknown month days":     {"recurrence": types.StringValue("monthly"), "month_days": types.SetUnknown(types.Int64Type)},
		"unknown start date":     {"start_date": types.StringUnknown(), "end_date": types.StringValue("2020-01-01")},
		"unknown end date":       {"end_date": types.StringUnknown()},
		"weekly weeks unknown":   {"recurrence": types.StringValue("weekly"), "repeat_every_weeks": types.Int64Unknown(), "week_days": types.SetUnknown(types.StringType)},
		"monthly days from vars": {"recurrence": types.StringValue("monthly"), "month_days": types.SetUnknown(types.Int64Type), "week_days": types.SetNull(types.StringType)},
	} {
		if found := validateWindow(t, windowObject(t, overrides)); len(found) != 0 {
			t.Errorf("%s: a value not yet known must not be reported, got %v", name, found)
		}
	}

	resp := &validator.ObjectResponse{}
	maintenanceWindowValidator{}.ValidateObject(context.Background(), validator.ObjectRequest{
		ConfigValue: types.ObjectUnknown(map[string]attr.Type{}),
	}, resp)
	if resp.Diagnostics.HasError() {
		t.Error("an unknown window must be skipped")
	}
}

func TestMaintenanceWindowValidator_EndDateAgainstStartDate(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		start, end string
		wantError  bool
	}{
		{"2026-12-10", "2026-12-10", false},
		{"2026-12-10", "2027-06-30", false},
		{"2026-12-10", "2026-12-09", true},
		{"2026-12-10", "2025-12-10", true},
	} {
		found := validateWindow(t, windowObject(t, map[string]attr.Value{"start_date": types.StringValue(tc.start), "end_date": types.StringValue(tc.end)}))
		if _, got := found["maintenance_windows[0].end_date"]; got != tc.wantError {
			t.Errorf("%s to %s: error on end_date = %v, want %v (%v)", tc.start, tc.end, got, tc.wantError, found)
		}
	}
}

func TestCalendarDateValidator(t *testing.T) {
	t.Parallel()

	for date, wantError := range map[string]bool{
		"2026-12-10": false, "2028-02-29": false, "2026-02-31": true, "2026-13-01": true, "2026-12-1": true, "10/12/2026": true, "": true,
	} {
		resp := &validator.StringResponse{}
		calendarDateValidator{}.ValidateString(context.Background(), validator.StringRequest{Path: path.Root("start_date"), ConfigValue: types.StringValue(date)}, resp)
		if resp.Diagnostics.HasError() != wantError {
			t.Errorf("%q: error = %v, want %v", date, resp.Diagnostics.HasError(), wantError)
		}
	}
	for _, value := range []types.String{types.StringNull(), types.StringUnknown()} {
		resp := &validator.StringResponse{}
		calendarDateValidator{}.ValidateString(context.Background(), validator.StringRequest{ConfigValue: value}, resp)
		if resp.Diagnostics.HasError() {
			t.Errorf("%s must be skipped", value)
		}
	}
}

func TestAppCatalogIDIsValidated(t *testing.T) {
	t.Parallel()

	apps := AppCatalogComponentSchema()["apps"].(schema.ListNestedAttribute)
	attribute := apps.NestedObject.Attributes["app_id"].(schema.StringAttribute)
	for id, wantError := range map[string]bool{
		"819": false, "0BC": false, "08A": false, "09c": false,
		"": true, " 819": true, "819 ": true, "8 19": true, "819\n": true,
	} {
		resp := &validator.StringResponse{}
		for _, v := range attribute.Validators {
			v.ValidateString(context.Background(), validator.StringRequest{Path: path.Root("app_id"), ConfigValue: types.StringValue(id)}, resp)
		}
		if resp.Diagnostics.HasError() != wantError {
			t.Errorf("%q: error = %v, want %v", id, resp.Diagnostics.HasError(), wantError)
		}
	}
}

func TestAppCatalogUniquenessIsOnTheID(t *testing.T) {
	t.Parallel()

	apps := AppCatalogComponentSchema()["apps"].(schema.ListNestedAttribute)
	element := types.ObjectType{AttrTypes: map[string]attr.Type{
		"app_id":              types.StringType,
		"maintenance_windows": types.ListType{ElemType: windowObject(t, nil).Type(context.Background())},
	}}
	object := func(id string) attr.Value {
		return types.ObjectValueMust(element.AttrTypes, map[string]attr.Value{
			"app_id":              types.StringValue(id),
			"maintenance_windows": types.ListNull(windowObject(t, nil).Type(context.Background())),
		})
	}
	for name, ids := range map[string][]string{"distinct": {"0BC", "819"}, "repeated": {"819", "819"}} {
		list := types.ListValueMust(element, []attr.Value{object(ids[0]), object(ids[1])})
		resp := &validator.ListResponse{}
		for _, v := range apps.Validators {
			v.ValidateList(context.Background(), validator.ListRequest{Path: path.Root("apps"), ConfigValue: list}, resp)
		}
		if got, want := resp.Diagnostics.HasError(), name == "repeated"; got != want {
			t.Errorf("%s: error = %v, want %v", name, got, want)
		}
	}
}

func TestAppCatalogTimeZoneIsValidatedAgainstTheIANADatabase(t *testing.T) {
	t.Parallel()

	window := appCatalogWindowAttributes()["time_zone"].(schema.StringAttribute)
	for zone, wantError := range map[string]bool{
		"Europe/London": false, "America/New_York": false, "UTC": false, "GMT": false, "US/Pacific": false, "Asia/Kolkata": false,
		"Mars/Phobos": true, "+01:00": true, "PST": true, "Local": true,
	} {
		resp := &validator.StringResponse{}
		for _, v := range window.Validators {
			v.ValidateString(context.Background(), validator.StringRequest{Path: path.Root("time_zone"), ConfigValue: types.StringValue(zone)}, resp)
		}
		if resp.Diagnostics.HasError() != wantError {
			t.Errorf("%q: error = %v, want %v", zone, resp.Diagnostics.HasError(), wantError)
		}
	}
}

func TestAppCatalogTimesAreHHMMSS(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"start_time", "end_time"} {
		attribute := appCatalogWindowAttributes()[name].(schema.StringAttribute)
		for clock, wantError := range map[string]bool{
			"22:00:00": false, "00:00:00": false, "23:59:59": false, "22:00:30": false,
			"22:00": true, "24:00:00": true, "7:00:00": true, "22:60:00": true, "": true,
		} {
			resp := &validator.StringResponse{}
			for _, v := range attribute.Validators {
				v.ValidateString(context.Background(), validator.StringRequest{Path: path.Root(name), ConfigValue: types.StringValue(clock)}, resp)
			}
			if resp.Diagnostics.HasError() != wantError {
				t.Errorf("%s %q: error = %v, want %v", name, clock, resp.Diagnostics.HasError(), wantError)
			}
		}
	}
}
