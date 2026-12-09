// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package components

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/blueprints"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/appcatalog"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
	commonvalidators "github.com/jamf/terraform-provider-jamfplatform/internal/common/validators"
)

// AppCatalogComponent installs and keeps up to date the Jamf App Catalog apps a blueprint names.
//
// The attribute abstracts two things the wire exposes raw. An app is named by its display name, and
// the provider resolves the id: the component is keyed on an App Installers title id, which is not
// a name an administrator knows, and the catalogue is only a subset of those titles (see the
// appcatalog package). And a schedule is a list of maintenance windows, which is the label the
// blueprint editor gives it.
//
// The wire shape is the SDK's JamfAppCatalogConfiguration, carried by a spec overlay because the
// published spec does not declare the component yet. Wire-verified against the EU sandbox on
// 2026-12-09, SDK v1.13.0:
//
//	{"apps": [{"appId": "0BC", "deploymentConfiguration": {"schedule": [{
//	    "startDate": "2026-12-10", "startTime": "22:00:00", "endTime": "06:00:00",
//	    "repeat": "weekly", "repeatFrequency": 1, "weekDays": ["saturday", "sunday"],
//	    "endDate": "2027-06-30", "timeZone": "Europe/London"}]}}]}
//
// Attribute mapping:
//
//	UI label                      attribute             wire field
//	App                           app_name              (resolved) appId
//	Maintenance windows           maintenance_windows   deploymentConfiguration.schedule
//	Immediate                     maintenance_windows omitted
//	Start time / End time         start_time / end_time startTime / endTime, HH:mm:ss as sent
//	Time zone                     time_zone             timeZone, omitted for Local computer time
//	Recurrence                    recurrence            repeat
//	Frequency                     repeat_every_weeks    repeatFrequency
//	On days                       week_days             weekDays
//	Month days                    month_days            monthDays
//	Schedule start / Schedule end start_date / end_date startDate / endDate
//
// What the service does, all probed on the same date:
//
//   - Order is kept for apps, windows, week days and month days, so the apps and windows are lists.
//     The two day collections are sets because the editor presents them as toggles.
//   - The same id twice is refused (ITEM_ALREADY_EXISTS), and so is a repeated week day. Two identical
//     windows, overlapping windows and a window whose end equals its start are all accepted.
//   - Times must be HH:mm:ss. A start date in the past is accepted, an end date before the start is
//     refused, and an impossible date such as 2026-02-31 is refused.
//   - The fields a recurrence does not use are refused rather than ignored: repeatFrequency and
//     weekDays unless weekly, monthDays unless monthly. The three it needs are refused when absent.
//   - A time zone must be a case-sensitive IANA name; legacy aliases such as US/Pacific, and GMT and
//     UTC, are accepted. An empty string is refused. The plan checks it with the shared
//     validators.IANATimeZone, which reads Go's embedded tz database and accepts every alias probed.
//   - The editor writes an app with no window as `"schedule": null` and the API accepts an absent
//     deploymentConfiguration, `{}`, `"schedule": []` and `null` alike. All five read back as the
//     same thing here: no maintenance windows.
//
// App ids are case-sensitive on the wire (09C is found, 09c and 0bc are not), which is another
// reason the author supplies a name and the provider the id.
type AppCatalogComponent struct {
	Apps []AppCatalogApp `tfsdk:"apps"`
}

// AppCatalogApp is one app of the component.
type AppCatalogApp struct {
	AppName            types.String                  `tfsdk:"app_name"`
	AppID              types.String                  `tfsdk:"app_id"`
	MaintenanceWindows []AppCatalogMaintenanceWindow `tfsdk:"maintenance_windows"`
}

// AppCatalogMaintenanceWindow is one recurring window during which a computer may install or update
// an app.
type AppCatalogMaintenanceWindow struct {
	StartTime        types.String `tfsdk:"start_time"`
	EndTime          types.String `tfsdk:"end_time"`
	TimeZone         types.String `tfsdk:"time_zone"`
	Recurrence       types.String `tfsdk:"recurrence"`
	RepeatEveryWeeks types.Int64  `tfsdk:"repeat_every_weeks"`
	WeekDays         types.Set    `tfsdk:"week_days"`
	MonthDays        types.Set    `tfsdk:"month_days"`
	StartDate        types.String `tfsdk:"start_date"`
	EndDate          types.String `tfsdk:"end_date"`
}

const (
	appCatalogMinApps    = 1
	appCatalogMaxWindows = 10
	appCatalogMinWeeks   = 1
	appCatalogMaxWeeks   = 4
	appCatalogMinDay     = 1
	appCatalogMaxDay     = 31
	appCatalogDateLayout = "2006-01-02"
)

var appCatalogRecurrences = blueprints.JamfAppCatalogScheduleWindowRepeatValues()

var appCatalogWeekDays = blueprints.JamfAppCatalogScheduleWindowWeekDaysValues()

// appCatalogValueList renders an enum's values as a Markdown list of code spans, from the SDK's own
// helper so the description cannot drift from the validator beside it.
func appCatalogValueList(values []string) string {
	rendered := make([]string, 0, len(values))
	for _, value := range values {
		rendered = append(rendered, "`"+value+"`")
	}
	return strings.Join(rendered, ", ")
}

// GetIdentifier returns the component identifier for the Jamf App Catalog.
func (c *AppCatalogComponent) GetIdentifier() string {
	return appcatalog.ComponentIdentifier
}

// AppCatalogComponentSchema returns the Terraform schema for the Jamf App Catalog component.
func AppCatalogComponentSchema() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"apps": schema.ListNestedAttribute{
			MarkdownDescription: "The apps to install and keep up to date, one to " + fmt.Sprint(appcatalog.MaxApps) + ". " +
				"An app appears at most once. Computers need macOS 14 or later. When the blueprint's scope includes a computer " +
				"on macOS 26.1 or earlier, list only one app per blueprint.",
			Required: true,
			NestedObject: schema.NestedAttributeObject{
				Attributes: map[string]schema.Attribute{
					"app_name": schema.StringAttribute{
						MarkdownDescription: "Name of the app as the Jamf App Catalog lists it, for example `Google Chrome`. " +
							"The match is exact, including case. Not every title Jamf Pro offers for App Installers is in the " +
							"Jamf App Catalog, and a plan reports one that is not.",
						Required: true,
						Validators: []validator.String{
							commonvalidators.NotEmptyString("An empty app_name matches no App Catalog title. Name the app as the catalog lists it."),
						},
					},
					"app_id": schema.StringAttribute{
						MarkdownDescription: "ID of the app in the Jamf App Catalog. Resolved from `app_name`.",
						Computed:            true,
						PlanModifiers: []planmodifier.String{
							useStateForUnknownWhileSiblingUnchanged("app_name"),
						},
					},
					"maintenance_windows": schema.ListNestedAttribute{
						MarkdownDescription: "**\"Maintenance windows\"**. When a computer may install or update the app. Omit it for **Immediate**: the computer " +
							"starts downloading as soon as a new version is available. Declare windows for **Scheduled**: downloads start only " +
							"while a window is open, after a random delay of up to 15 minutes per computer. A window gates the start of a download, " +
							"not the install: an app that is open installs once the user quits it, even after the window closes. " +
							"Up to " + fmt.Sprint(appCatalogMaxWindows) + " windows.",
						Optional: true,
						NestedObject: schema.NestedAttributeObject{
							Validators: []validator.Object{maintenanceWindowValidator{}},
							Attributes: appCatalogWindowAttributes(),
						},
						Validators: []validator.List{
							listvalidator.SizeBetween(1, appCatalogMaxWindows),
						},
					},
				},
			},
			Validators: []validator.List{
				listvalidator.SizeBetween(appCatalogMinApps, appcatalog.MaxApps),
				commonvalidators.UniqueStringFieldList("app_name"),
			},
		},
	}
}

// appCatalogWindowAttributes returns the attributes of one maintenance window.
func appCatalogWindowAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"start_time": schema.StringAttribute{
			MarkdownDescription: "**\"Start time\"**. Time the window opens, as `HH:mm:ss` on a 24-hour clock, for example `22:00:00`.",
			Required:            true,
			Validators: []validator.String{
				commonvalidators.TimeOfDayHHMMSS(false),
			},
		},
		"end_time": schema.StringAttribute{
			MarkdownDescription: "**\"End time\"**. Time the window closes, as `HH:mm:ss`. An end time earlier than `start_time` closes the " +
				"window the next day, which is how an overnight window is written.",
			Required: true,
			Validators: []validator.String{
				commonvalidators.TimeOfDayHHMMSS(false),
			},
		},
		"time_zone": schema.StringAttribute{
			MarkdownDescription: "**\"Time zone\"**. IANA time zone name for `start_time` and `end_time`, for example `Europe/London`. " +
				"Every computer then opens the window at the same moment, worked out from its own clock and time zone setting. " +
				"Omit it for **Local computer time**, where each computer uses its own clock, which suits computers spread across regions.",
			Optional: true,
			Validators: []validator.String{
				commonvalidators.NotEmptyString("Jamf refuses an empty time zone. Omit time_zone for Local computer time, or name an IANA zone such as Europe/London."),
				commonvalidators.IANATimeZone(),
			},
		},
		"recurrence": schema.StringAttribute{
			MarkdownDescription: "**\"Recurrence\"**. How often the window reopens: " + appCatalogValueList(appCatalogRecurrences) + ". " +
				"`weekly` needs `repeat_every_weeks` and `week_days`. `monthly` needs `month_days`. `daily` takes neither.",
			Required: true,
			Validators: []validator.String{
				stringvalidator.OneOf(appCatalogRecurrences...),
			},
		},
		"repeat_every_weeks": schema.Int64Attribute{
			MarkdownDescription: "**\"Frequency\"**. Weeks between occurrences, from " + fmt.Sprint(appCatalogMinWeeks) + " to " + fmt.Sprint(appCatalogMaxWeeks) +
				". `1` is every week and `2` every other week. Required when `recurrence` is `weekly`, and not allowed otherwise.",
			Optional: true,
			Validators: []validator.Int64{
				int64validator.Between(appCatalogMinWeeks, appCatalogMaxWeeks),
			},
		},
		"week_days": schema.SetAttribute{
			MarkdownDescription: "**\"On days\"**. Days of the week the window opens: " + appCatalogValueList(appCatalogWeekDays) + ". " +
				"Required when `recurrence` is `weekly`, and not allowed otherwise.",
			Optional:    true,
			ElementType: types.StringType,
			Validators: []validator.Set{
				setvalidator.SizeAtLeast(1),
				setvalidator.ValueStringsAre(stringvalidator.OneOf(appCatalogWeekDays...)),
			},
		},
		"month_days": schema.SetAttribute{
			MarkdownDescription: "**\"Month days\"**. Days of the month the window opens, from " + fmt.Sprint(appCatalogMinDay) + " to " + fmt.Sprint(appCatalogMaxDay) +
				". Required when `recurrence` is `monthly`, and not allowed otherwise.",
			Optional:    true,
			ElementType: types.Int64Type,
			Validators: []validator.Set{
				setvalidator.SizeAtLeast(1),
				setvalidator.ValueInt64sAre(int64validator.Between(appCatalogMinDay, appCatalogMaxDay)),
			},
		},
		"start_date": schema.StringAttribute{
			MarkdownDescription: "**\"Schedule start\"**. First date the window is active, as `YYYY-MM-DD`.",
			Required:            true,
			Validators:          []validator.String{calendarDateValidator{}},
		},
		"end_date": schema.StringAttribute{
			MarkdownDescription: "**\"Schedule end\"**. Last date the window is active, as `YYYY-MM-DD`, on or after `start_date`. " +
				"Omit it for a window with no end. After the end date the app receives no updates until the schedule changes.",
			Optional:   true,
			Validators: []validator.String{calendarDateValidator{}},
		},
	}
}

// ToRawConfiguration converts the typed component to the wire configuration. Every app needs its id,
// which the caller resolves from the name before this runs.
func (c *AppCatalogComponent) ToRawConfiguration() (json.RawMessage, error) {
	apps := make([]blueprints.JamfAppCatalogApp, 0, len(c.Apps))
	for index, app := range c.Apps {
		if !helpers.IsConfiguredValue(app.AppID) || app.AppID.ValueString() == "" {
			return nil, fmt.Errorf("app %d (%q) has no resolved App Catalog id", index, app.AppName.ValueString())
		}
		wire := blueprints.JamfAppCatalogApp{AppID: app.AppID.ValueString()}
		if len(app.MaintenanceWindows) > 0 {
			windows := make([]blueprints.JamfAppCatalogScheduleWindow, 0, len(app.MaintenanceWindows))
			for _, window := range app.MaintenanceWindows {
				converted, err := window.toWire()
				if err != nil {
					return nil, fmt.Errorf("app %q: %w", app.AppName.ValueString(), err)
				}
				windows = append(windows, converted)
			}
			wire.DeploymentConfiguration = &blueprints.JamfAppCatalogDeploymentConfiguration{Schedule: &windows}
		}
		apps = append(apps, wire)
	}
	return json.Marshal(blueprints.JamfAppCatalogConfiguration{Apps: apps})
}

// toWire converts a window to its wire form.
func (w AppCatalogMaintenanceWindow) toWire() (blueprints.JamfAppCatalogScheduleWindow, error) {
	wire := blueprints.JamfAppCatalogScheduleWindow{
		StartDate: w.StartDate.ValueString(),
		StartTime: w.StartTime.ValueString(),
		EndTime:   w.EndTime.ValueString(),
		Repeat:    w.Recurrence.ValueString(),
	}
	if helpers.IsConfiguredValue(w.EndDate) {
		wire.EndDate = w.EndDate.ValueStringPointer()
	}
	if helpers.IsConfiguredValue(w.TimeZone) {
		wire.TimeZone = w.TimeZone.ValueStringPointer()
	}
	if helpers.IsConfiguredValue(w.RepeatEveryWeeks) {
		weeks := int(w.RepeatEveryWeeks.ValueInt64())
		wire.RepeatFrequency = &weeks
	}
	if helpers.IsConfiguredValue(w.WeekDays) {
		var days []string
		if diags := w.WeekDays.ElementsAs(context.Background(), &days, false); diags.HasError() {
			return wire, errors.New("could not read week_days")
		}
		wire.WeekDays = &days
	}
	if helpers.IsConfiguredValue(w.MonthDays) {
		var days []int64
		if diags := w.MonthDays.ElementsAs(context.Background(), &days, false); diags.HasError() {
			return wire, errors.New("could not read month_days")
		}
		converted := make([]int, len(days))
		for index, day := range days {
			converted[index] = int(day)
		}
		wire.MonthDays = &converted
	}
	return wire, nil
}

// FromRawConfiguration populates the typed component from the wire configuration. The app name is
// not on the wire, so it is left null for the caller to reverse-resolve from the id.
func (c *AppCatalogComponent) FromRawConfiguration(raw json.RawMessage) error {
	var configuration blueprints.JamfAppCatalogConfiguration
	if err := json.Unmarshal(raw, &configuration); err != nil {
		return err
	}
	c.Apps = make([]AppCatalogApp, 0, len(configuration.Apps))
	for _, wire := range configuration.Apps {
		app := AppCatalogApp{
			AppName: types.StringNull(),
			AppID:   types.StringValue(wire.AppID),
		}
		if wire.DeploymentConfiguration != nil && wire.DeploymentConfiguration.Schedule != nil {
			for _, window := range *wire.DeploymentConfiguration.Schedule {
				app.MaintenanceWindows = append(app.MaintenanceWindows, windowFromWire(window))
			}
		}
		c.Apps = append(c.Apps, app)
	}
	return nil
}

// windowFromWire converts a wire window to its typed form. Absent optional fields stay null. Times
// are carried as the service holds them, which is the form the schema takes.
func windowFromWire(wire blueprints.JamfAppCatalogScheduleWindow) AppCatalogMaintenanceWindow {
	window := AppCatalogMaintenanceWindow{
		StartTime:        types.StringValue(wire.StartTime),
		EndTime:          types.StringValue(wire.EndTime),
		TimeZone:         types.StringPointerValue(wire.TimeZone),
		Recurrence:       types.StringValue(wire.Repeat),
		RepeatEveryWeeks: types.Int64Null(),
		WeekDays:         types.SetNull(types.StringType),
		MonthDays:        types.SetNull(types.Int64Type),
		StartDate:        types.StringValue(wire.StartDate),
		EndDate:          types.StringPointerValue(wire.EndDate),
	}
	if wire.RepeatFrequency != nil {
		window.RepeatEveryWeeks = types.Int64Value(int64(*wire.RepeatFrequency))
	}
	if wire.WeekDays != nil && len(*wire.WeekDays) > 0 {
		elements := make([]attr.Value, 0, len(*wire.WeekDays))
		for _, day := range *wire.WeekDays {
			elements = append(elements, types.StringValue(day))
		}
		window.WeekDays = types.SetValueMust(types.StringType, elements)
	}
	if wire.MonthDays != nil && len(*wire.MonthDays) > 0 {
		elements := make([]attr.Value, 0, len(*wire.MonthDays))
		for _, day := range *wire.MonthDays {
			elements = append(elements, types.Int64Value(int64(day)))
		}
		window.MonthDays = types.SetValueMust(types.Int64Type, elements)
	}
	return window
}

// ToClientComponent converts the typed component to an SDK component.
func (c *AppCatalogComponent) ToClientComponent() (*blueprints.Component, error) {
	cfg, err := c.ToRawConfiguration()
	if err != nil {
		return nil, fmt.Errorf("marshal Jamf App Catalog configuration: %w", err)
	}
	return &blueprints.Component{
		Identifier:    c.GetIdentifier(),
		Configuration: cfg,
	}, nil
}

// maintenanceWindowValidator enforces which fields a recurrence uses, and that a window does not end
// before it starts. The service refuses the same combinations with a bare 400 at apply, so the plan
// reports them against the attribute instead.
//
// Every value it reads may be unknown during validation, so each check returns on unknown and only an
// absent value counts as missing. The object and every sibling are read from the validated value, not
// decoded as a model, for the reason STYLE_GUIDE §Config-time validators MUST defer on unknown values
// gives.
type maintenanceWindowValidator struct{}

func (maintenanceWindowValidator) Description(context.Context) string {
	return "a weekly window needs repeat_every_weeks and week_days, a monthly window needs month_days, a daily window takes none of them, and end_date is not before start_date"
}

func (v maintenanceWindowValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

// ValidateObject checks one maintenance window.
func (maintenanceWindowValidator) ValidateObject(_ context.Context, req validator.ObjectRequest, resp *validator.ObjectResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	attrs := req.ConfigValue.Attributes()
	recurrence, ok := attrs["recurrence"].(types.String)
	if ok && helpers.IsConfiguredValue(recurrence) {
		needs := map[string]bool{
			"repeat_every_weeks": recurrence.ValueString() == blueprints.JamfAppCatalogScheduleWindowRepeatWeekly,
			"week_days":          recurrence.ValueString() == blueprints.JamfAppCatalogScheduleWindowRepeatWeekly,
			"month_days":         recurrence.ValueString() == blueprints.JamfAppCatalogScheduleWindowRepeatMonthly,
		}
		for _, name := range []string{"repeat_every_weeks", "week_days", "month_days"} {
			value := attrs[name]
			if value == nil || value.IsUnknown() {
				continue
			}
			switch {
			case needs[name] && value.IsNull():
				resp.Diagnostics.AddAttributeError(req.Path.AtName(name), "Missing maintenance window setting",
					fmt.Sprintf("%s is required when recurrence is %q.", name, recurrence.ValueString()))
			case !needs[name] && !value.IsNull():
				resp.Diagnostics.AddAttributeError(req.Path.AtName(name), "Unexpected maintenance window setting",
					fmt.Sprintf("%s is not allowed when recurrence is %q.", name, recurrence.ValueString()))
			}
		}
	}

	start, startOK := attrs["start_date"].(types.String)
	end, endOK := attrs["end_date"].(types.String)
	if !startOK || !endOK || !helpers.IsConfiguredValue(start) || !helpers.IsConfiguredValue(end) {
		return
	}
	startDate, startErr := time.Parse(appCatalogDateLayout, start.ValueString())
	endDate, endErr := time.Parse(appCatalogDateLayout, end.ValueString())
	if startErr == nil && endErr == nil && endDate.Before(startDate) {
		resp.Diagnostics.AddAttributeError(req.Path.AtName("end_date"), "End date is before the start date",
			fmt.Sprintf("end_date %s is before start_date %s.", end.ValueString(), start.ValueString()))
	}
}

// calendarDateValidator accepts a YYYY-MM-DD date that exists on the calendar. The service refuses
// 2026-02-31 with a bare 400 at apply.
type calendarDateValidator struct{}

func (calendarDateValidator) Description(context.Context) string {
	return "must be a calendar date as YYYY-MM-DD"
}

func (v calendarDateValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

// ValidateString checks one date.
func (calendarDateValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if !helpers.IsConfiguredValue(req.ConfigValue) {
		return
	}
	if _, err := time.Parse(appCatalogDateLayout, req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid date",
			fmt.Sprintf("%q is not a calendar date as YYYY-MM-DD.", req.ConfigValue.ValueString()))
	}
}

// useStateForUnknownWhileSiblingUnchanged keeps a derived value across plans that do not touch what
// it derives from. app_id follows app_name: while the name at the same position is unchanged the id
// is the one already in state, and the moment the name changes it goes unknown so apply resolves it
// again. Without it every plan that changes anything in the blueprint shows each app id as known
// after apply.
//
// It acts only on an unknown planned value and only when a prior value exists, so it can never turn a
// create into a known value or carry null.
func useStateForUnknownWhileSiblingUnchanged(sibling string) planmodifier.String {
	return siblingUnchangedModifier{sibling: sibling}
}

var _ planmodifier.String = siblingUnchangedModifier{}

type siblingUnchangedModifier struct{ sibling string }

func (siblingUnchangedModifier) Description(context.Context) string {
	return "Keeps the prior value while the sibling it derives from is unchanged."
}

func (m siblingUnchangedModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m siblingUnchangedModifier) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if !req.PlanValue.IsUnknown() || req.StateValue.IsNull() || req.StateValue.IsUnknown() || req.State.Raw.IsNull() {
		return
	}
	siblingPath := req.Path.ParentPath().AtName(m.sibling)
	var planned, prior types.String
	if diags := req.Plan.GetAttribute(ctx, siblingPath, &planned); diags.HasError() {
		return
	}
	if diags := req.State.GetAttribute(ctx, siblingPath, &prior); diags.HasError() {
		return
	}
	if !planned.IsNull() && !planned.IsUnknown() && !prior.IsNull() && planned.Equal(prior) {
		resp.PlanValue = req.StateValue
	}
}
