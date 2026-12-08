// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

// Package mac_app_store_app implements the jamfplatform_pro_mac_app_store_app
// resource, data source, and list resource backed by the Jamf ProClassic
// /macapplications API. The construct name mirrors the Jamf Pro admin UI
// ("App Store App" under the "Mac Apps" sidebar) and disambiguates from the
// mobile App Store App equivalent. Scope is computer-only and omits iBeacon
// targets (the endpoint silently drops them) via the shared computer-scope
// helper with IncludeIbeacons=false.
package mac_app_store_app

import (
	"context"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/proclassic"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/collision"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/impact"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/ldapgroups"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/planmodifiers"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/scope"
	commonvalidators "github.com/jamf/terraform-provider-jamfplatform/internal/common/validators"
	"github.com/jamf/terraform-provider-jamfplatform/internal/providerdata"
)

// minJamfProVersion is the minimum Jamf Pro tenant version required by this
// resource. Empty: classic /macapplications predates the provider's overall
// floor. The provider-level advisory still fires through
// providerdata.ConfigureProClassic when the tenant is below the floor.
const minJamfProVersion = ""

// MacAppResource implements the Terraform resource for Jamf Pro App Store Mac apps.
type MacAppResource struct {
	collisions *collision.Checker
	// impact backs the plan-time impact alert on scope changes. nil when the
	// provider's impact_alerts attribute is off, which is the default.
	impact *impact.Cache
	client *proclassic.Client
	// ldapSearcher backs the plan-time directory-service user-group preflight in
	// ModifyPlan. The LDAP group search is a Pro (v1) endpoint, so it is a
	// separate client from the ProClassic CRUD client. nil until Configure runs.
	ldapSearcher ldapgroups.Searcher
}

var _ resource.Resource = &MacAppResource{}
var _ resource.ResourceWithImportState = &MacAppResource{}
var _ resource.ResourceWithIdentity = &MacAppResource{}
var _ resource.ResourceWithModifyPlan = &MacAppResource{}

const (
	defaultCreateTimeout = 60 * time.Second
	defaultReadTimeout   = 90 * time.Second
	defaultUpdateTimeout = 60 * time.Second
	defaultDeleteTimeout = 60 * time.Second
)

// NewMacAppResource returns a new instance of MacAppResource.
func NewMacAppResource() resource.Resource {
	return &MacAppResource{}
}

// Metadata sets the resource type name for the Terraform provider.
func (r *MacAppResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_pro_mac_app_store_app"
}

// IdentitySchema defines the identifier used for import and list results.
func (r *MacAppResource) IdentitySchema(ctx context.Context, req resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"id": identityschema.StringAttribute{
				Description:       "Jamf Pro Mac App Store app ID used to uniquely reference the app.",
				RequiredForImport: true,
			},
		},
	}
}

// Schema returns the Terraform schema for the resource. Attribute names mirror
// the Jamf Pro admin UI labels; differing wire element names are noted in the
// attribute descriptions.
func (r *MacAppResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a Jamf Pro App Store Mac app, the \"App Store App\" entry under the \"Mac Apps\" sidebar. `general.name`, `general.version`, `general.bundle_id` and `general.url` are required on create and stored verbatim: no App Store metadata is resolved from the URL. Scope targets are flat sets of Jamf Pro IDs; interpolate `jamfplatform_device_group.<x>.jamf_pro_id` to bridge from Platform Services. Scope omits iBeacon limitations and exclusions because Jamf Pro silently drops them.\n\nUpdates are merged rather than replaced. Removing a whole optional block (`self_service` or `vpp`) from your configuration does not clear it: Jamf Pro keeps the values you set previously. To clear a block, null its individual fields instead of deleting the block." + resourcePrivileges,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "App ID assigned by Jamf Pro.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"general": schema.SingleNestedAttribute{
				MarkdownDescription: "General settings. `name`, `version`, `bundle_id`, and `url` are required on create. Read-only fields (`category_name`, `site_name`, `id`) are returned by Jamf Pro.",
				Required:            true,
				Attributes: map[string]schema.Attribute{
					"id": schema.StringAttribute{
						MarkdownDescription: "App ID under `general`. Matches the top-level `id`. Returned by Jamf Pro.",
						Computed:            true,
						PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
					},
					"name": schema.StringAttribute{
						MarkdownDescription: "App display name. Must be unique within the tenant.",
						Required:            true,
						Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
					},
					"version": schema.StringAttribute{
						MarkdownDescription: "App version string. Stored verbatim; Jamf Pro does not resolve it from the App Store.",
						Required:            true,
						Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
					},
					"bundle_id": schema.StringAttribute{
						MarkdownDescription: "App bundle identifier (e.g. `com.apple.iMovieApp`). Stored verbatim; Jamf Pro does not resolve it from the App Store.",
						Required:            true,
						Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
					},
					"url": schema.StringAttribute{
						MarkdownDescription: "App Store (iTunes) URL. Required on create: Jamf Pro rejects a create without it. Stored verbatim, and does not auto-populate `name`, `version` or `bundle_id`.",
						Required:            true,
						Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
					},
					"is_free": optComputedBool("Whether the app is free. Server-defaults to false on create. Omit to leave the current value untouched; set `true`/`false` to change it."),
					"deployment_type": schema.StringAttribute{
						// Optional+Computed and the server always echoes a value
						// (defaults to "Make Available in Self Service"), so an
						// unset deployment_type must stay Unknown on create rather
						// than copying the null prior state — otherwise the
						// server's default trips the post-apply consistency check.
						// UseNonNullStateForUnknown behaves like UseStateForUnknown
						// once a value is present.
						MarkdownDescription: "Install method. One of `Make Available in Self Service` or `Install Automatically/Prompt Users to Install`. Server-defaults to `Make Available in Self Service` on create. Omit to leave the current value untouched; an enum has no blank-clear, so set a concrete value to change it.",
						Optional:            true,
						Computed:            true,
						PlanModifiers:       []planmodifier.String{stringplanmodifier.UseNonNullStateForUnknown()},
						Validators: []validator.String{
							stringvalidator.OneOf(deploymentTypeSelfService, deploymentTypeAutomatic),
						},
					},
					"category_id": optComputedString("Jamf Pro category ID. Set `-1` to clear the category. Removing the attribute from the configuration leaves the current value untouched; it does not clear the category.", commonvalidators.ClearableReferenceID("category")),
					"category_name": schema.StringAttribute{
						// No UseStateForUnknown: category_name is derived from
						// category_id, so it must go Unknown (not pin the stale
						// value) when category_id changes, or the post-apply
						// consistency check trips.
						MarkdownDescription: "Category display name. Returned by Jamf Pro; not user-settable.",
						Computed:            true,
					},
					"site_id": optComputedString("Jamf Pro site ID scoping the app. Set `-1` to clear the site. Removing the attribute from the configuration leaves the current value untouched; it does not clear the site.", commonvalidators.ClearableReferenceID("site")),
					"site_name": schema.StringAttribute{
						// No UseStateForUnknown: site_name is derived from site_id
						// (same rationale as category_name above).
						MarkdownDescription: "Site display name. Returned by Jamf Pro; not user-settable.",
						Computed:            true,
					},
				},
			},
			"scope": schema.SingleNestedAttribute{
				MarkdownDescription: "App scope. Each category is independently owned: declare it (including `[]`, which clears it) and Terraform manages its members; omit it and it stays as configured outside Terraform, preserved across updates. Targets are flat sets of Jamf Pro IDs; interpolate `jamfplatform_device_group.<x>.jamf_pro_id` to bridge from Platform Services. Setting `all_computers = true` forbids `computer_ids`, `computer_group_ids`, `building_ids` and `department_ids`. Setting `all_jss_users = true` forbids `user_ids` and `user_group_ids`. iBeacon limitations and exclusions are deliberately absent, because Jamf Pro silently drops them.",
				Optional:            true,
				Attributes:          scope.ComputerScopeAttributes(scope.ComputerScopeOptions{IncludeIbeacons: false}),
			},
			"self_service": schema.SingleNestedAttribute{
				MarkdownDescription: "Self Service integration. Relevant when `general.deployment_type` is `Make Available in Self Service`. Omit the block to leave any existing values untouched (they are not cleared on update).",
				Optional:            true,
				Attributes: map[string]schema.Attribute{
					"install_button_text":             optComputedString("Install-button label shown on the app's Self Service page. Omit to leave the current value untouched."),
					"self_service_description":        optComputedString("Self Service description. Markdown supported. Omit to leave the current value untouched."),
					"force_users_to_view_description": optComputedBool("Force users to view the description before installing. Omit to leave the current value untouched; set `true`/`false` to change it."),
					"feature_on_main_page":            optComputedBool("Feature the app on the Self Service main page. Omit to leave the current value untouched; set `true`/`false` to change it."),
					"notification_enabled":            optComputedBool("Whether Self Service surfaces a notification when the app becomes available. Pair with `notification_method`. Omit to leave the current value untouched; set `true`/`false` to change it."),
					"notification_method": func() schema.StringAttribute {
						a := optComputedString("Notification delivery method. The only value is `Self Service`. Jamf Pro saves `Self Service` for a Mac App Store app whenever notifications are on, whatever method you set. Omit to leave the current value untouched.")
						a.Validators = []validator.String{stringvalidator.OneOf(macAppNotificationMethodSelfService)}
						return a
					}(),
					"notification_subject": optComputedString("Notification subject line. Omit to leave the current value untouched."),
					"notification_message": optComputedString("Notification body text. Omit to leave the current value untouched."),
					"self_service_icon": schema.SingleNestedAttribute{
						MarkdownDescription: "Self Service icon. Set `id` to reference an already-uploaded icon; `uri` is returned by Jamf Pro. Uploading icon bytes inline is not supported, because Jamf Pro re-encodes PNGs and the result would diff forever. Open an issue if you need it.",
						Optional:            true,
						Attributes: map[string]schema.Attribute{
							"id":  optComputedString("Icon ID assigned by Jamf Pro. Jamf Pro cannot remove an icon once set, so the icon can be replaced but not cleared: omit the attribute to leave the current icon untouched, and `\"\"`, `-1` and `0` are refused at plan time.", commonvalidators.PositiveReferenceID("icon", "Jamf Pro cannot remove an icon once set; omit the attribute to leave it untouched.")),
							"uri": iconMirrorString("Icon URI. Jamf Pro sets it from the icon `id`."),
						},
					},
					"self_service_categories": schema.SetNestedAttribute{
						MarkdownDescription: "Set of Self Service categories the app appears under. Each item identifies the category by `id`; `name` is returned by Jamf Pro. List each category once, and leave `display_in` unset or `true`: Jamf Pro merges repeated entries and drops a category that is not displayed, so both are rejected at plan time. A repeated id that refers to a category created in the same apply is caught only by a later plan.",
						Optional:            true,
						Validators:          selfServiceCategoryValidators(),
						NestedObject: schema.NestedAttributeObject{
							Attributes: map[string]schema.Attribute{
								"id":         schema.StringAttribute{MarkdownDescription: "Category ID.", Required: true},
								"name":       categoryName("Category display name. Returned by Jamf Pro."),
								"display_in": optComputedBoolKeyed("Display the app in this category."),
								"feature_in": optComputedBoolKeyed("Feature the app in this category."),
							},
						},
					},
				},
			},
			"vpp": schema.SingleNestedAttribute{
				MarkdownDescription: "Volume Purchasing (VPP) assignment. `assign_vpp_device_based_licenses` and `vpp_admin_account_id` are writable only for a genuinely VPP-backed title. Setting `assign_vpp_device_based_licenses = true` on a non-VPP app is rejected with error 409, \"App is not available for device assignment\". The license counts are calculated by Jamf Pro. Omit the block to leave any existing values untouched (they are not cleared on update).",
				Optional:            true,
				Attributes: map[string]schema.Attribute{
					"assign_vpp_device_based_licenses": optComputedBool("Assign VPP device-based licenses. Omit to leave the current value untouched; set `true`/`false` to change it."),
					"vpp_admin_account_id":             optComputedString("VPP admin account ID: the volume purchasing location that holds the app. `-1` when the app is not VPP-backed. Required when `assign_vpp_device_based_licenses` is `true`, and `-1` is accepted only while it is `false`, so set both to stop using volume purchasing. The provider rejects `\"\"` and `0` at plan time. Omit to leave the current value untouched.", commonvalidators.ClearableReferenceID("volume purchasing location")),
					"total_vpp_licenses":               computedInt64("Total VPP licenses. Returned by Jamf Pro."),
					"remaining_vpp_licenses":           computedInt64("Remaining VPP licenses. Returned by Jamf Pro."),
					"used_vpp_licenses":                computedInt64("Used VPP licenses. Returned by Jamf Pro."),
				},
			},
			"timeouts": timeouts.Attributes(ctx, timeouts.Opts{
				Create: true,
				Read:   true,
				Update: true,
				Delete: true,
			}),
		},
	}
	resp.Schema.Attributes = commonvalidators.RejectAstralCharacters(resp.Schema.Attributes)
}

// Configure wires the Jamf ProClassic client into the resource via the shared
// providerdata.ConfigureProClassic helper.
func (r *MacAppResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	client, diags := providerdata.ConfigureProClassic(ctx, req.ProviderData, minJamfProVersion, "jamfplatform_pro_mac_app_store_app")
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.impact = providerdata.ConfigureImpact(req.ProviderData)
	r.client = client
	r.collisions = providerdata.ConfigureCollision(req.ProviderData)

	// Also obtain a Pro (v1) client for the scope directory-service group
	// preflight. Same provider data and version contract; ConfigurePro returns
	// (nil, nil) during early lifecycle, leaving the preflight a no-op until the
	// provider is fully configured.
	proClient, proDiags := providerdata.ConfigurePro(ctx, req.ProviderData, minJamfProVersion, "jamfplatform_pro_mac_app_store_app")
	resp.Diagnostics.Append(proDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if proClient != nil {
		r.ldapSearcher = proClient
	}
}

// ImportState handles import by the Jamf Pro app ID.
func (r *MacAppResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// ModifyPlan runs the plan-time directory-service user-group preflight on the
// scope limitations/exclusions: each directory_service_user_group_names entry
// is matched against the tenant's configured LDAP / cloud-IdP, surfacing an
// unknown group as a clear plan error instead of the opaque apply-time 409
// ("Problem matching limitation user group"). Best-effort: a search transport
// error or an unconfigured directory downgrades to a warning. No-op on destroy
// (null plan) and when no scope groups are declared.
//
// It also refuses device-based VPP licensing with no volume purchasing location
// (validateVppDeviceLicenseLocation), which needs the planned value and so
// cannot be a config validator.
//
// Each group set is read with GetAttribute as a typed set, never by decoding the
// whole plan. The model holds its blocks as struct pointers, which cannot carry
// an unknown value, so a whole-plan decode fails the plan with an error blaming
// the provider whenever any block is wholly unknown, such as `vpp` set from
// another resource's attribute before that resource exists. A set under an
// unknown scope reads as null and the preflight defers (STYLE_GUIDE §Config-time
// validators MUST defer on unknown values).
func (r *MacAppResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	// Runs ahead of any guard below: an object entering or leaving management
	// changes what its scope receives, so creates and destroys are reported too.
	r.reportScopeImpact(ctx, req, resp)
	r.reportNameCollision(ctx, req, resp)
	validateVppDeviceLicenseLocation(ctx, req, resp)

	if r.ldapSearcher == nil || req.Plan.Raw.IsNull() {
		return
	}

	for _, block := range []string{"limitations", "exclusions"} {
		groupsPath := path.Root("scope").AtName(block).AtName("directory_service_user_group_names")
		var groups types.Set
		diags := req.Plan.GetAttribute(ctx, groupsPath, &groups)
		resp.Diagnostics.Append(diags...)
		if diags.HasError() {
			continue
		}
		resp.Diagnostics.Append(scope.ValidateDirectoryServiceUserGroupNames(ctx, r.ldapSearcher, groups, groupsPath)...)
	}
}

// macAppNotificationMethodSelfService is the only notification method Jamf Pro
// keeps for a Mac App Store app. The classic API reads the method and the
// enabled flag from two sibling <notification> elements into one field, last
// element winning: a flag resets the method to "Self Service", and a method
// turns notifications off. Wire-probed 2026-10-01 against 11.32.0.
const macAppNotificationMethodSelfService = "Self Service"

// iconMirrorString is a Computed-only string Jamf Pro derives from the Self
// Service icon's id: the CDN uri of whichever icon the id names.
//
// An authored uri is ignored on the wire (wire-probed 2026-10-14 against the
// policy's identical icon block), so it cannot be Optional, and
// UseNonNullStateForUnknown carries the previous icon's uri into a plan that
// repoints id, which the apply then contradicts: "Provider produced
// inconsistent result after apply". planmodifiers.MirrorOfString watches id and
// carries the prior value only while it is unchanged. See issue #468.
func iconMirrorString(desc string) schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: desc,
		Computed:            true,
		PlanModifiers: []planmodifier.String{
			planmodifiers.MirrorOfString(planmodifiers.NestedStringSource(path.MatchRoot("self_service").AtName("self_service_icon"), "id")),
		},
	}
}

// optComputedString returns an Optional+Computed StringAttribute with the
// UseNonNullStateForUnknown plan modifier for server-augmented fields. It is
// used at top level and in the self_service and vpp blocks, all of which can
// have a null prior that UseStateForUnknown would wrongly plan; see the
// policy's optComputedString.
// Leaving a null prior Unknown is safe only while nothing in the resource can
// collapse a configured change back to prior state, which
// TestMacAppResource_NothingCollapsesAPlan enforces (STYLE_GUIDE rule 1a).
func optComputedString(desc string, v ...validator.String) schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: desc,
		Optional:            true,
		Computed:            true,
		PlanModifiers:       []planmodifier.String{stringplanmodifier.UseNonNullStateForUnknown()},
		Validators:          v,
	}
}

// optComputedBool is the bool sibling of optComputedString.
func optComputedBool(desc string) schema.BoolAttribute {
	return schema.BoolAttribute{
		MarkdownDescription: desc,
		Optional:            true,
		Computed:            true,
		PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseNonNullStateForUnknown()},
	}
}

// categoryName is the `name` of a self_service_categories element:
// Computed-only and never sent, carried from prior state only by the element
// with the same id.
//
// Jamf Pro resolves a Mac app's Self Service category by id and ignores an
// authored name, wire-probed 2026-10-14: id B sent with category A's name
// stored B, and id A sent with a name no category has stored A. So the name is
// a pure echo. It used to be Optional+Computed with UseNonNullStateForUnknown,
// and the framework pairs set elements with prior state by position, so
// re-pointing an element at another category planned the old category's name
// on it and the apply failed with "planned set element ... does not correlate
// with any element in actual". The keyed carry leaves a re-pointed element
// Unknown for Jamf Pro to answer and keeps an unchanged element's name.
func categoryName(desc string) schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: desc,
		Computed:            true,
		PlanModifiers:       []planmodifier.String{planmodifiers.UseKeyedStateForUnknownString("id")},
	}
}

// optComputedBoolKeyed is optComputedBool for a self_service_categories
// element. It carries prior state only from the element with the same id,
// where optComputedBool's positional carry handed a re-keyed element another
// category's display_in and feature_in. A new element plans Unknown:
// display_in is then sent as true (helpers.SelfServiceCategoryDisplayIn) and
// feature_in is omitted, which Jamf Pro stores as false. See
// planmodifiers.UseKeyedStateForUnknownBool.
func optComputedBoolKeyed(desc string) schema.BoolAttribute {
	a := optComputedBool(desc)
	a.PlanModifiers = []planmodifier.Bool{planmodifiers.UseKeyedStateForUnknownBool("id")}
	return a
}

// computedInt64 returns a Computed-only Int64Attribute for server-derived
// values (VPP license counts), with no plan modifier.
//
// The counts come from the location vpp_admin_account_id names, and Jamf Pro
// returns none while it is -1. Carrying the prior value forward is wrong in
// both directions, wire-probed 2026-10-14 against a VPP-backed Slack for
// Desktop: UseStateForUnknown planned null when vpp went from omitted to
// declared and apply returned 10/10/0, and it planned 10/10/0 when
// vpp_admin_account_id moved to -1 and apply returned null. Both failed with
// "Provider produced inconsistent result after apply", as did moving back. Left
// plain Computed, the counts are Unknown in a plan that changes anything else
// and settle on what Jamf Pro returns; an idle plan stays empty.
func computedInt64(desc string) schema.Int64Attribute {
	return schema.Int64Attribute{
		MarkdownDescription: desc,
		Computed:            true,
	}
}
