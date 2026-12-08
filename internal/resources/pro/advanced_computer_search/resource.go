// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

// Package advanced_computer_search implements the
// jamfplatform_pro_advanced_computer_search resource, data source, and list
// resource backed by the Jamf ProClassic advancedcomputersearches API.
package advanced_computer_search

import (
	"context"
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
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/proclassic"
	commonvalidators "github.com/jamf/terraform-provider-jamfplatform/internal/common/validators"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/collision"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/criteria"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/ldapgroups"
	"github.com/jamf/terraform-provider-jamfplatform/internal/providerdata"
)

// minJamfProVersion is the minimum Jamf Pro tenant version required by this
// resource. Empty: classic /advancedcomputersearches predates the provider's
// overall floor.
const minJamfProVersion = ""

// AdvancedComputerSearchResource implements the Terraform resource for Jamf Pro
// advanced computer searches.
type AdvancedComputerSearchResource struct {
	client *proclassic.Client
	// ldap resolves directory-service group criterion names to/from the base64
	// {uuid,serverId} wire value. Built from the shared Pro client because the
	// classic API has no LDAP-group search of its own.
	ldap ldapgroups.Searcher
	// collisions backs the plan-time name collision check. nil when the provider's
	// name_collision_check mode is off.
	collisions *collision.Checker
}

var _ resource.Resource = &AdvancedComputerSearchResource{}
var _ resource.ResourceWithImportState = &AdvancedComputerSearchResource{}
var _ resource.ResourceWithIdentity = &AdvancedComputerSearchResource{}
var _ resource.ResourceWithModifyPlan = &AdvancedComputerSearchResource{}

const (
	defaultCreateTimeout = 60 * time.Second
	defaultReadTimeout   = 60 * time.Second
	defaultUpdateTimeout = 60 * time.Second
	defaultDeleteTimeout = 60 * time.Second
)

// NewAdvancedComputerSearchResource returns a new instance of the resource.
func NewAdvancedComputerSearchResource() resource.Resource {
	return &AdvancedComputerSearchResource{}
}

// Metadata sets the resource type name for the Terraform provider.
func (r *AdvancedComputerSearchResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_pro_advanced_computer_search"
}

// IdentitySchema defines the identifier used for import and list results.
func (r *AdvancedComputerSearchResource) IdentitySchema(ctx context.Context, req resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"id": identityschema.StringAttribute{
				Description:       "Jamf Pro advanced computer search ID used to uniquely reference the search.",
				RequiredForImport: true,
			},
		},
	}
}

// Schema returns the Terraform schema for the advanced computer search resource.
func (r *AdvancedComputerSearchResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a Jamf Pro advanced computer search: a saved, criteria-driven inventory query with a configurable set of display columns. The matched-computer result set is report data Jamf Pro computes, and is intentionally not modelled. Mirrors the Computers → Search Inventory → Advanced Computer Search UI.\n\n" +
			"~> **Updating a search through Terraform deletes its email report.** Jamf Pro clears the " +
			"recipients, subject, body and schedule from Reports → Email, including on an update that " +
			"changes nothing. Terraform cannot read or set these settings, so `terraform plan` won't show " +
			"you the loss. After an apply that changes a search, set up its email report again in the " +
			"Jamf Pro admin UI." + resourcePrivileges,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Advanced computer search ID assigned by Jamf Pro.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Advanced computer search display name.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"site_id": schema.StringAttribute{
				MarkdownDescription: "Optional Jamf Pro site ID to scope the search. `-1` means no site (Jamf Pro reports the `NONE` site), which a new search gets when this is omitted. Omit to leave the current value untouched; set `-1` to clear the site. An empty value and `0` are refused at plan time.",
				Optional:            true,
				Computed:            true,
				Validators:          []validator.String{commonvalidators.ClearableReferenceID("site")},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"site_name": schema.StringAttribute{
				MarkdownDescription: "Site name reported by Jamf Pro for the assigned `site_id`. Returned by Jamf Pro; not user-settable.",
				Computed:            true,
			},
			"criteria": schema.ListNestedAttribute{
				MarkdownDescription: "Ordered list of criteria Jamf Pro evaluates to populate the search. Order matters: Jamf Pro reads left to right, applying the supplied `and_or` joins and parentheses. Omit the attribute, or supply an empty list, for a search with no criteria.",
				Optional:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: criteria.CriterionAttributes(ValidOperators),
				},
			},
			"display_fields": schema.SetAttribute{
				MarkdownDescription: "Set of inventory column names shown in the search results, for example `Computer Name`, `Serial Number`, `Username`. Order is not significant, because Jamf Pro returns the columns in its own canonical order. Omit for no display columns.",
				Optional:            true,
				ElementType:         types.StringType,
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
func (r *AdvancedComputerSearchResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	client, diags := providerdata.ConfigureProClassic(ctx, req.ProviderData, minJamfProVersion, "jamfplatform_pro_advanced_computer_search")
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.client = client
	r.collisions = providerdata.ConfigureCollision(req.ProviderData)
	if pd, ok := req.ProviderData.(*providerdata.Data); ok {
		r.ldap = pro.New(pd.Client)
	}
}

// ImportState imports an advanced computer search by ID.
func (r *AdvancedComputerSearchResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
