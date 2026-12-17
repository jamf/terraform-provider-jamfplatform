// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

// Package mobile_device_app implements the jamfplatform_pro_mobile_device_app
// resource, data source, and list resource backed by the Jamf ProClassic
// /mobiledeviceapplications API. The construct name mirrors the Jamf Pro admin
// UI ("App Store App" / in-house app under the "Mobile Device Apps" sidebar)
// and disambiguates from the Mac App Store App equivalent. The resource models
// the app's metadata for whatever the app is (App Store, manually added, or
// in-house), and uploads an in-house binary (IPA) from ipa_file_source through
// the Classic file-uploads endpoint. Scope is mobile-device-only and omits
// iBeacon targets (the endpoint drops them) via the shared mobile-scope helper
// with IncludeIbeacons=false.
package mobile_device_app

import (
	"context"
	"regexp"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/proclassic"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/collision"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/filesources"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/impact"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/ldapgroups"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/planmodifiers"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/scope"
	commonvalidators "github.com/jamf/terraform-provider-jamfplatform/internal/common/validators"
	"github.com/jamf/terraform-provider-jamfplatform/internal/providerdata"
)

var sha256HexPattern = regexp.MustCompile(`^[A-Fa-f0-9]{64}$`)

// minJamfProVersion is the minimum Jamf Pro tenant version required by this
// resource. Empty: classic /mobiledeviceapplications predates the provider's
// overall floor. The provider-level advisory still fires through
// providerdata.ConfigureProClassic when the tenant is below the floor.
const minJamfProVersion = ""

// MobileAppResource implements the Terraform resource for Jamf Pro mobile device apps.
type MobileAppResource struct {
	// impact backs the plan-time impact alert on scope changes. nil when the
	// provider's impact_alerts attribute is off, which is the default.
	impact     *impact.Cache
	client     *proclassic.Client
	collisions *collision.Checker
	// ldapSearcher backs the plan-time directory-service user-group preflight in
	// ModifyPlan. The LDAP group search is a Pro (v1) endpoint, so it is a
	// separate client from the ProClassic CRUD client. nil until Configure runs.
	ldapSearcher ldapgroups.Searcher
	// ipaUploader and distribution back the IPA upload and its readiness wait.
	// They are separate fields so the flow can run against a fake in unit tests.
	ipaUploader  ipaUploader
	distribution distributionPoint
	// sources reads an s3:// or azblob:// ipa_file_source with the credentials
	// the provider's file_sources block resolves to. A nil resolver refuses
	// those sources with a named error.
	sources *filesources.Resolver
}

var _ resource.Resource = &MobileAppResource{}
var _ resource.ResourceWithImportState = &MobileAppResource{}
var _ resource.ResourceWithIdentity = &MobileAppResource{}
var _ resource.ResourceWithModifyPlan = &MobileAppResource{}

const (
	defaultCreateTimeout = 60 * time.Second
	defaultReadTimeout   = 90 * time.Second
	defaultUpdateTimeout = 60 * time.Second
	// defaultDeleteTimeout bounds the whole Delete: the classic
	// /mobiledeviceapplications DELETE returns a misleading HTTP 400 on an
	// accepted, asynchronous removal, so Delete issues it once then polls
	// GET-by-id until not-found. 2 minutes is comfortable headroom before a
	// still-present app is reported as a failure.
	defaultDeleteTimeout = 2 * time.Minute
	// defaultIPACreateTimeout and defaultIPAUpdateTimeout replace the Create
	// and Update defaults when ipa_file_source is set, because the apply then
	// downloads or reads a binary, uploads it and waits for it to publish.
	defaultIPACreateTimeout = 30 * time.Minute
	defaultIPAUpdateTimeout = 30 * time.Minute
	// deletePollInterval is how often Delete re-checks GET-by-id while confirming
	// the async removal.
	deletePollInterval = 10 * time.Second
)

// NewMobileAppResource returns a new instance of MobileAppResource.
func NewMobileAppResource() resource.Resource {
	return &MobileAppResource{}
}

// Metadata sets the resource type name for the Terraform provider.
func (r *MobileAppResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_pro_mobile_device_app"
}

// IdentitySchema defines the identifier used for import and list results.
func (r *MobileAppResource) IdentitySchema(ctx context.Context, req resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"id": identityschema.StringAttribute{
				Description:       "Jamf Pro mobile device app ID used to uniquely reference the app.",
				RequiredForImport: true,
			},
		},
	}
}

// Schema returns the Terraform schema for the resource. Attribute names mirror
// the Jamf Pro admin UI labels; differing wire element names are noted in the
// attribute descriptions.
func (r *MobileAppResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a Jamf Pro mobile device app: the \"App Store App\" and in-house app entries under the \"Mobile Device Apps\" sidebar. The resource manages the app's metadata and, when `ipa_file_source` is set, uploads an in-house binary (IPA). `general.name`, `general.version` and `general.bundle_id` are required without `ipa_file_source`. `general.os_type` is required only for in-house apps, and an App Store app carrying an `itunes_store_url` does not need it. Scope targets are flat sets of Jamf Pro IDs; interpolate `jamfplatform_device_group.<x>.jamf_pro_id` to bridge from Platform Services. iBeacon scope limitations and exclusions are not supported for mobile device apps.\n\nUpdates are merged rather than replaced. Removing a whole optional block (`scope`, `self_service`, `vpp` or `app_configuration`) from your configuration does not clear it: Jamf Pro keeps the values you set previously. To clear a block, null its individual fields instead of deleting the block.\n\n### IPA upload\n\n- `ipa_file_source` is a local path, an `http(s)://` URL, or an `s3://` or `azblob://` source. The provider creates the app, uploads the file, and waits for Jamf Pro to publish it to the cloud distribution point.\n- Jamf Pro reads `general.version` and `general.bundle_id` from the IPA, so you cannot set them with `ipa_file_source`. It names the app after the IPA's display name, or the file name when the IPA has none, unless you set `general.name`. It also sets `general.os_type`. A value you set for `general.name` or `general.os_type` is written back after the upload.\n- IPA file names are unique across the tenant. Give each app's IPA a different file name.\n- The file uploads again only when its contents change. For a local path, replacing the file shows `ipa_file_sha256` changing in the plan. Changing `ipa_file_source_checksum` plans a new upload without reading the file. For an `s3://` or `azblob://` source, the provider compares the object's ETag on each plan. A change behind an unchanged URL goes unnoticed until another change to the app runs an update. The [Package files from cloud storage guide](../guides/package-cloud-storage) covers setup, permissions and change detection.\n- An app that Jamf Pro reports without an IPA is uploaded again on the next apply." + resourcePrivileges,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "App ID assigned by Jamf Pro.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"general": schema.SingleNestedAttribute{
				MarkdownDescription: "General settings. `name`, `version` and `bundle_id` are required without `ipa_file_source`, and Jamf Pro supplies them from the IPA with one; `os_type` is required only for in-house apps. Read-only fields (`description`, `category_name`, `site_name`, `id`) are returned by Jamf Pro. The app's display name always equals `name`, so it is not modeled separately.",
				Required:            true,
				Attributes: map[string]schema.Attribute{
					"id": schema.StringAttribute{
						MarkdownDescription: "App ID under `general`. Matches the top-level `id`. Returned by Jamf Pro.",
						Computed:            true,
						PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
					},
					"name": schema.StringAttribute{
						MarkdownDescription: "App name, shown in Self Service. Must be unique within the tenant. Required without `ipa_file_source`. With one, Jamf Pro takes the name from the IPA unless you set it.",
						Optional:            true,
						Computed:            true,
						PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
						Validators: []validator.String{
							stringvalidator.LengthAtLeast(1),
							requiredWithoutIPASource{},
						},
					},
					"version": schema.StringAttribute{
						MarkdownDescription: "App version string. Required without `ipa_file_source`. With one, Jamf Pro reads the version from the IPA and you cannot set it.",
						Optional:            true,
						Computed:            true,
						PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
						Validators: []validator.String{
							stringvalidator.LengthAtLeast(1),
							stringvalidator.ConflictsWith(path.MatchRoot("ipa_file_source")),
							requiredWithoutIPASource{},
						},
					},
					"bundle_id": schema.StringAttribute{
						MarkdownDescription: "App bundle identifier (e.g. `com.apple.Maps`). Required without `ipa_file_source`. With one, Jamf Pro reads the bundle identifier from the IPA and you cannot set it.",
						Optional:            true,
						Computed:            true,
						PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
						Validators: []validator.String{
							stringvalidator.LengthAtLeast(1),
							stringvalidator.ConflictsWith(path.MatchRoot("ipa_file_source")),
							requiredWithoutIPASource{},
						},
					},
					"os_type": schema.StringAttribute{
						MarkdownDescription: "Operating system the app targets. One of `iOS` or `tvOS`. Required for in-house apps; App Store apps (those with an `itunes_store_url`) do not need it. With `ipa_file_source`, Jamf Pro sets it from the IPA unless you set it.",
						Optional:            true,
						Computed:            true,
						PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
						Validators: []validator.String{
							stringvalidator.OneOf(osTypeIOS, osTypeTVOS),
						},
					},
					"description": mirrorString(
						"App description, which Jamf Pro keeps in step with `self_service.self_service_description`, and syncs from the App Store while `keep_description_and_icon_up_to_date = true`. Set `self_service.self_service_description` to change it.",
						planmodifiers.NestedStringSource(path.MatchRoot("self_service"), "self_service_description"),
					),
					"is_free": optComputedBool("Whether the app is free. Omit to leave the current value untouched; set `true`/`false` to change it."),
					"deployment_type": mirrorString(
						"Install method, shown in the admin UI as \"Distribution Method\": `Make Available in Self Service` while `deploy_automatically` is `false`, and `Install Automatically/Prompt Users to Install` while it is `true`. Set `deploy_automatically` to choose the install method.",
						planmodifiers.BoolSource(path.MatchRoot("general").AtName("deploy_automatically")),
					),
					"external_url":                           optComputedString("External / in-house hosting URL. Independent of the App Store URL; setting it flips `host_externally` to true server-side. Cannot be combined with `ipa_file_source`. Omit to leave the current value untouched."),
					"itunes_store_url":                       optComputedString("Canonical App Store (iTunes) URL. Setting it also populates the deprecated `url` mirror server-side. Omit to leave the current value untouched."),
					"itunes_country_region":                  optComputedString("Two-letter App Store country/region code used to resolve store metadata. Omit to leave the current value untouched."),
					"itunes_sync_time":                       optComputedInt64("App Store sync time as a Unix epoch. Maintained by Jamf Pro."),
					"category_id":                            optComputedString("Jamf Pro category ID. Set `-1` to clear the category. Removing the attribute from the configuration leaves the current value untouched; it does not clear the category.", commonvalidators.ClearableReferenceID("category")),
					"category_name":                          mirrorString("Category display name. Returned by Jamf Pro; not user-settable.", planmodifiers.StringSource(path.MatchRoot("general").AtName("category_id"))),
					"site_id":                                optComputedString("Jamf Pro site ID scoping the app. Set `-1` to clear the site. Removing the attribute from the configuration leaves the current value untouched; it does not clear the site.", commonvalidators.ClearableReferenceID("site")),
					"site_name":                              mirrorString("Site display name. Returned by Jamf Pro; not user-settable.", planmodifiers.StringSource(path.MatchRoot("general").AtName("site_id"))),
					"make_available_after_install":           optComputedBool("Make the app available in Self Service after it is installed automatically. Omit to leave the current value untouched; set `true`/`false` to change it."),
					"keep_description_and_icon_up_to_date":   optComputedBool("Keep the app description and icon in sync with the App Store listing. Omit to leave the current value untouched; set `true`/`false` to change it."),
					"keep_app_updated_on_devices":            optComputedBool("Automatically update the app on managed devices when a new version ships. Omit to leave the current value untouched; set `true`/`false` to change it."),
					"deploy_as_managed_app":                  optComputedBool("Deploy as a managed app (enables managed-app capabilities such as app configuration). Omit to leave the current value untouched; set `true`/`false` to change it."),
					"take_over_management":                   optComputedBool("Take over management of the app if it is already installed unmanaged. Omit to leave the current value untouched; set `true`/`false` to change it."),
					"deploy_automatically":                   optComputedBool("Automatically push the app to in-scope devices. Omit to leave the current value untouched; set `true`/`false` to change it."),
					"remove_app_when_mdm_profile_is_removed": optComputedBool("Remove the app from a device when its MDM profile is removed. Omit to leave the current value untouched; set `true`/`false` to change it."),
					"prevent_backup_of_app_data":             optComputedBool("Prevent the app's data from being backed up to iCloud / iTunes. Omit to leave the current value untouched; set `true`/`false` to change it."),
					"allow_user_to_delete":                   optComputedBool("Allow the user to delete the managed app. Omit to leave the current value untouched; set `true`/`false` to change it."),
					"require_network_tethered":               optComputedBool("Require a network-tethered connection to install. Relevant for automatically-deployed apps. Omit to leave the current value untouched; set `true`/`false` to change it."),
					"host_externally": schema.BoolAttribute{
						MarkdownDescription: "Host the app externally (in-house hosting). Flips to true automatically when an `external_url` or App Store URL is set. Cannot be `true` with `ipa_file_source`. Omit to leave the current value untouched; set `true`/`false` to change it.",
						Optional:            true,
						Computed:            true,
						PlanModifiers:       []planmodifier.Bool{planmodifiers.UseStateForUnknownInExistingBlockBool()},
						Validators:          []validator.Bool{hostExternallyConflictsWithIPASource{}},
					},
				},
			},
			"scope": schema.SingleNestedAttribute{
				MarkdownDescription: "App scope. Each category is independently owned: declare it (including `[]`, which clears it) and Terraform manages its members; omit it and it stays as configured outside Terraform, preserved across updates. Targets are flat sets of Jamf Pro IDs; interpolate `jamfplatform_device_group.<x>.jamf_pro_id` to bridge from Platform Services. Setting `all_mobile_devices = true` forbids `mobile_device_ids`, `mobile_device_group_ids`, `building_ids` and `department_ids`. Setting `all_jss_users = true` forbids `user_ids` and `user_group_ids`. iBeacon limitations and exclusions are not supported for mobile device apps.",
				Optional:            true,
				Attributes:          scope.MobileScopeAttributes(scope.MobileScopeOptions{IncludeIbeacons: false}),
			},
			"self_service": schema.SingleNestedAttribute{
				MarkdownDescription: "Self Service integration. Relevant when `general.deployment_type` is `Make Available in Self Service`.",
				Optional:            true,
				Attributes: map[string]schema.Attribute{
					"install_button_text": optComputedString("Install-button label shown on the app's Self Service page. Omit to leave the current value untouched."),
					"after_install_button_text": schema.StringAttribute{
						MarkdownDescription: "Button label shown after the app is installed. Requires `general.make_available_after_install = true`; Jamf Pro discards the label otherwise and never returns it. Omit to leave the current value untouched.",
						Optional:            true,
						Computed:            true,
						PlanModifiers:       []planmodifier.String{planmodifiers.UseStateForUnknownInExistingBlockString()},
						Validators:          []validator.String{requiresMakeAvailableAfterInstall{}},
					},
					"self_service_description": optComputedString("Self Service description. Markdown supported. Omit to leave the current value untouched."),
					"feature_on_main_page":     optComputedBool("Feature the app on the Self Service main page. Omit to leave the current value untouched; set `true`/`false` to change it."),
					"notification_enabled":     optComputedBool("Whether Self Service surfaces a notification when the app becomes available. Omit to leave the current value untouched; set `true`/`false` to change it."),
					"notification_subject":     optComputedString("Notification subject line. Omit to leave the current value untouched."),
					"notification_message":     optComputedString("Notification body text. Omit to leave the current value untouched."),
					"self_service_icon": schema.SingleNestedAttribute{
						MarkdownDescription: "Self Service icon. Set `id` to reference an already-uploaded icon (e.g. `jamfplatform_pro_icon`); `uri` is returned by Jamf Pro. Uploading icon bytes inline is not supported.",
						Optional:            true,
						Attributes: map[string]schema.Attribute{
							"id":  optComputedString("Icon ID assigned by Jamf Pro. Jamf Pro cannot remove an icon once set, so the icon can be replaced but not cleared: omit the attribute to leave the current icon untouched, and `\"\"`, `-1` and `0` are refused at plan time.", commonvalidators.PositiveReferenceID("icon", "Jamf Pro cannot remove an icon once set; omit the attribute to leave it untouched.")),
							"uri": mirrorString("Icon URI. Jamf Pro sets it from the icon `id`.", planmodifiers.NestedStringSource(path.MatchRoot("self_service").AtName("self_service_icon"), "id")),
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
							},
						},
					},
				},
			},
			"vpp": schema.SingleNestedAttribute{
				MarkdownDescription: "Volume Purchasing (VPP) assignment. `assign_vpp_device_based_licenses` and `vpp_admin_account_id` are writable only for a genuinely VPP-backed title; setting `assign_vpp_device_based_licenses = true` on an app that is not VPP-backed is rejected.",
				Optional:            true,
				Attributes: map[string]schema.Attribute{
					"assign_vpp_device_based_licenses": optComputedBool("Assign VPP device-based licenses. Omit to leave the current value untouched; set `true`/`false` to change it."),
					"vpp_admin_account_id":             optComputedString("VPP admin account ID. `-1` when the app is not VPP-backed. Jamf Pro accepts `-1` only while `assign_vpp_device_based_licenses` is `false`, so set both to stop using volume purchasing. The provider rejects `\"\"` and `0` at plan time. Omit to leave the current value untouched.", commonvalidators.ClearableReferenceID("volume purchasing location")),
				},
			},
			"app_configuration": schema.SingleNestedAttribute{
				MarkdownDescription: "Managed-app configuration. `preferences` carries the app-configuration plist; CRLF and LF newlines are treated as equivalent so an import or admin-UI edit does not permadiff against an LF-authored config.",
				Optional:            true,
				Attributes: map[string]schema.Attribute{
					"preferences": schema.StringAttribute{
						MarkdownDescription: "App-configuration property list content. Whitespace, indentation, and newline-style differences are ignored when comparing, so reformatting the same configuration does not show as a change. Omit to leave the current value untouched.",
						Optional:            true,
						Computed:            true,
						PlanModifiers:       []planmodifier.String{preferencesNewlineSemanticEquality{}},
					},
				},
			},
			"ipa_file_source": schema.StringAttribute{
				MarkdownDescription: "Source of the in-house app's `.ipa` file: a local path, an `http(s)://` URL, `s3://bucket/key` or `azblob://account/container/blob`. The provider reads `s3://` and `azblob://` sources with the credentials in the provider's `file_sources` block, or with the machine's own AWS or Azure credentials when there is none. Setting it uploads the file on create and again when its contents change. Conflicts with `general.version`, `general.bundle_id`, `general.external_url` and `general.host_externally = true`. The file name must be unique across the tenant.",
				Optional:            true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
					commonvalidators.UploadSource(),
					stringvalidator.ConflictsWith(path.MatchRoot("general").AtName("external_url")),
				},
			},
			"ipa_file_source_checksum": schema.StringAttribute{
				MarkdownDescription: "SHA-256 hex digest of the file. The provider checks the file against it before uploading. A mismatch fails the apply and creates or changes nothing. Changing the value plans a new upload without reading the file. Requires `ipa_file_source`.",
				Optional:            true,
				Validators: []validator.String{
					stringvalidator.RegexMatches(sha256HexPattern, "must be a 64-character SHA-256 hex digest"),
					stringvalidator.AlsoRequires(path.MatchRoot("ipa_file_source")),
				},
			},
			"ipa_file_source_version": schema.StringAttribute{
				MarkdownDescription: "ETag of the cloud storage object the IPA was last read from, prefixed `etag:`. Set for `s3://` and `azblob://` sources and empty for any other. The provider compares it with the object on each plan to detect a change, and clears it when Jamf Pro reports the app without an IPA. It is not a checksum: writing the same bytes again changes it and uploads the file again. Read-only.",
				Computed:            true,
			},
			"ipa_file_sha256": schema.StringAttribute{
				MarkdownDescription: "Digest of the file last uploaded from `ipa_file_source`, as `sha256:` plus the hex digest. It is `ipa_file_source_checksum` when set, and the digest of the local file otherwise. Read-only.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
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
// providerdata.ConfigureProClassic helper, plus a Pro (v1) client for the scope
// directory-service group preflight.
func (r *MobileAppResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	client, diags := providerdata.ConfigureProClassic(ctx, req.ProviderData, minJamfProVersion, "jamfplatform_pro_mobile_device_app")
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.impact = providerdata.ConfigureImpact(req.ProviderData)
	r.client = client
	r.collisions = providerdata.ConfigureCollision(req.ProviderData)

	r.ipaUploader = client
	r.sources = providerdata.ConfigureFileSources(req.ProviderData)

	proClient, proDiags := providerdata.ConfigurePro(ctx, req.ProviderData, minJamfProVersion, "jamfplatform_pro_mobile_device_app")
	resp.Diagnostics.Append(proDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if proClient != nil {
		r.ldapSearcher = proClient
		r.distribution = proClient
	}
}

// ImportState handles import by the Jamf Pro app ID.
func (r *MobileAppResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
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
// The group sets are read one at a time rather than by decoding the whole plan,
// so a wholly unknown block cannot fail the plan
// (scope.ValidatePlannedDirectoryServiceUserGroupNames).
func (r *MobileAppResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	// Runs ahead of any guard below: an object entering or leaving management
	// changes what its scope receives, so creates and destroys are reported too.
	r.reportScopeImpact(ctx, req, resp)
	r.reportNameCollision(ctx, req, resp)
	r.planIPAContent(ctx, req, resp)

	if r.ldapSearcher == nil || req.Plan.Raw.IsNull() {
		return
	}

	resp.Diagnostics.Append(scope.ValidatePlannedDirectoryServiceUserGroupNames(ctx, r.ldapSearcher, req.Plan, path.Root("scope"))...)
}

// optComputedString returns an Optional+Computed StringAttribute carried by
// planmodifiers.UseStateForUnknownInExistingBlockString.
//
// Neither stock modifier is right. UseStateForUnknown copies a null prior into
// the plan when the block holding the leaf is new (self_service going from
// omitted to declared), so apply returns the server's default and Terraform
// rejects it with "Provider produced inconsistent result after apply".
// UseNonNullStateForUnknown fixes that but leaves every leaf Jamf Pro never
// returns (general.external_url, general.itunes_store_url) Unknown in any plan
// that differs from state at all. The preferences equality collapses its own
// CRLF-only change to a no-op and restores nothing else, so
// `plan -refresh=false` was never empty. This modifier carries a null prior
// while the block exists and leaves it Unknown only when the block is new.
func optComputedString(desc string, v ...validator.String) schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: desc,
		Optional:            true,
		Computed:            true,
		PlanModifiers:       []planmodifier.String{planmodifiers.UseStateForUnknownInExistingBlockString()},
		Validators:          v,
	}
}

// optComputedBool is the bool sibling of optComputedString.
func optComputedBool(desc string) schema.BoolAttribute {
	return schema.BoolAttribute{
		MarkdownDescription: desc,
		Optional:            true,
		Computed:            true,
		PlanModifiers:       []planmodifier.Bool{planmodifiers.UseStateForUnknownInExistingBlockBool()},
	}
}

// optComputedInt64 is the Int64 sibling of optComputedString.
func optComputedInt64(desc string) schema.Int64Attribute {
	return schema.Int64Attribute{
		MarkdownDescription: desc,
		Optional:            true,
		Computed:            true,
		PlanModifiers:       []planmodifier.Int64{planmodifiers.UseStateForUnknownInExistingBlockInt64()},
	}
}

// mirrorString is a Computed string for an attribute Jamf Pro derives from a
// SIBLING this resource manages, rather than assigns independently.
//
// UseStateForUnknown is wrong for a mirror: it promises the value cannot change
// unless the practitioner changes this attribute, but it changes when the
// sibling changes, so the plan carries the stale one into an apply that returns
// the new one — "Provider produced inconsistent result after apply". Dropping
// the modifier is also wrong: the attribute then goes Unknown on every plan and
// `terraform plan -refresh=false` is permanently dirty for a value nobody
// touched. planmodifiers.MirrorOfString does the only correct thing, which is
// to watch the source.
//
// general.description mirrors self_service.self_service_description and
// general.deployment_type mirrors general.deploy_automatically, both wire-proven
// against Jamf Pro 11.31.1 on 2026-09-07 — see flattenMobileAppGeneral.
//
// category_name and site_name mirror category_id and site_id. STYLE_GUIDE.md asks
// for plain Computed on a derived name, but that leaves the plan non-empty
// whenever another attribute differs only textually, such as CRLF against LF in
// app_configuration.preferences: the framework marks every unset Computed value
// Unknown and nothing restores it. Watching the id avoids both failures.
//
// self_service.self_service_icon.uri mirrors the icon id. An authored uri is
// ignored on the wire (wire-probed 2026-10-14 on the policy's identical icon
// block), and UseNonNullStateForUnknown carried the previous icon's uri into a
// plan that repointed id, so the apply contradicted it. See issue #468.
//
// description watches self_service.self_service_description through
// planmodifiers.NestedStringSource. Watching the whole self_service block fails:
// the block holds Optional+Computed leaves that are null in config and populated
// in state, so it never compares equal and description goes Unknown in every
// plan that changes anything else. self_service is Optional, and the watcher
// reads it as a block, so a null one counts as unchanged.
func mirrorString(desc string, sources ...planmodifiers.SourceComparer) schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: desc,
		Computed:            true,
		PlanModifiers:       []planmodifier.String{planmodifiers.MirrorOfString(sources...)},
	}
}

// categoryName is the `name` of a Self Service category element: Computed-only
// and never sent, carried from prior state only by the element with the same
// id.
//
// Jamf Pro resolves the category by id and ignores an authored name,
// wire-probed 2026-10-14 for a mobile device app: id B sent with category A's name
// stored B, and id A sent with a name no category has stored A. So the name is
// a pure echo. It used to carry prior state by position, because the framework
// pairs set elements with prior state by index, so re-pointing an element at
// another category planned the old category's name on it and the apply failed
// with "Provider produced inconsistent result after apply". The keyed carry
// leaves a re-pointed element Unknown for Jamf Pro to answer and keeps an
// unchanged element's name, including in a plan another modifier collapses.
func categoryName(desc string) schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: desc,
		Computed:            true,
		PlanModifiers:       []planmodifier.String{planmodifiers.UseKeyedStateForUnknownString("id")},
	}
}

// optComputedBoolKeyed is an Optional+Computed flag of a Self Service category
// element, carried from prior state only by the element with the same id
// rather than by position, which handed a re-pointed element another
// category's flag. A new element plans Unknown; display_in is then sent as true
// (helpers.SelfServiceCategoryDisplayIn). See
// planmodifiers.UseKeyedStateForUnknownBool.
func optComputedBoolKeyed(desc string) schema.BoolAttribute {
	return schema.BoolAttribute{
		MarkdownDescription: desc,
		Optional:            true,
		Computed:            true,
		PlanModifiers:       []planmodifier.Bool{planmodifiers.UseKeyedStateForUnknownBool("id")},
	}
}
