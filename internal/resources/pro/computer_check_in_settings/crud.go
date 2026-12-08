// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

// SDK endpoints used:
//   pro.GetCheckInSettingsV3
//   pro.UpdateCheckInSettingsV3
//   pro.GetPolicyPropertiesV1
//   pro.UpdatePolicyPropertiesV1
//
// allow_network_state_change_triggers lives on the policy properties object, not on
// the Client Check-In object: the admin UI shows it on the Check-in page, but
// GET /v3/check-in enableLocalConfigurationProfiles read false while the UI box was
// checked and GET /v1/policy-properties allowNetworkStateChangeTriggers read true
// (wire-probed 2026-12-08). Client Check-In is a full-replace PUT, so
// enableLocalConfigurationProfiles, which no attribute models, is round-tripped from
// a fresh GET on every write.
//
// Status: current.

package computer_check_in_settings

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
)

// Create handles initial provisioning of the Client Check-In settings singleton.
// The Jamf Pro API has no Create endpoint for this object — one record per tenant
// already exists — so this funnels into Update against the plan, then reads back
// to capture authoritative state.
func (r *ComputerCheckInSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError(helpers.ProviderNotConfiguredError())
		return
	}

	var plan ComputerCheckInSettingsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	createTimeout, timeoutDiags := helpers.ResolveTimeout(ctx, plan.Timeouts.IsNull(), plan.Timeouts.IsUnknown(), defaultCreateTimeout, plan.Timeouts.Create)
	resp.Diagnostics.Append(timeoutDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	createCtx, cancel := context.WithTimeout(ctx, createTimeout)
	defer cancel()

	// The Client Check-In settings singleton always exists on the tenant, so
	// "create" is really adoption: the live settings are the merge base, so a
	// toggle the user did not declare keeps its current value rather than being
	// reset to false by the full-replace write (wire-probed full-replace 2026-06-09).
	got, props, ok := r.writeAndRead(createCtx, plan, &resp.Diagnostics)
	if !ok {
		return
	}
	assignComputerCheckInSettingsResourceModel(&plan, got, props)
	plan.ID = types.StringValue(helpers.SingletonID)

	resp.Diagnostics.Append(helpers.SetIdentity(ctx, resp.Identity, computerCheckInSettingsIdentityModel{ID: plan.ID})...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Trace(ctx, "applied Jamf Pro Client Check-In settings")
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Read refreshes Terraform state with the latest settings from the Jamf Pro API.
func (r *ComputerCheckInSettingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError(helpers.ProviderNotConfiguredError())
		return
	}

	var state ComputerCheckInSettingsResourceModel
	isImport := helpers.IsSingletonImport(ctx, req, resp)

	if isImport {
		state.ID = types.StringValue(helpers.SingletonID)
		state.Timeouts = helpers.NewResourceTimeoutsNullValue(computerCheckInSettingsTimeoutAttributeTypes)
	} else {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	readTimeout, timeoutDiags := helpers.ResolveTimeout(ctx, state.Timeouts.IsNull(), state.Timeouts.IsUnknown(), defaultReadTimeout, state.Timeouts.Read)
	resp.Diagnostics.Append(timeoutDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	readCtx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()

	got, err := r.client.GetCheckInSettingsV3(readCtx)
	if err != nil {
		resp.Diagnostics.AddError("Error reading Jamf Pro Client Check-In settings", helpers.APIErrorDetail(err))
		return
	}

	props, err := r.client.GetPolicyPropertiesV1(readCtx)
	if err != nil {
		resp.Diagnostics.AddError("Error reading Jamf Pro policy properties", helpers.APIErrorDetail(err))
		return
	}

	assignComputerCheckInSettingsResourceModel(&state, got, props)
	state.ID = types.StringValue(helpers.SingletonID)

	resp.Diagnostics.Append(helpers.SetIdentity(ctx, resp.Identity, computerCheckInSettingsIdentityModel{ID: state.ID})...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update writes the new settings to the Jamf Pro API. Same SDK call as Create.
func (r *ComputerCheckInSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError(helpers.ProviderNotConfiguredError())
		return
	}

	var plan ComputerCheckInSettingsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	updateTimeout, timeoutDiags := helpers.ResolveTimeout(ctx, plan.Timeouts.IsNull(), plan.Timeouts.IsUnknown(), defaultUpdateTimeout, plan.Timeouts.Update)
	resp.Diagnostics.Append(timeoutDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	updateCtx, cancel := context.WithTimeout(ctx, updateTimeout)
	defer cancel()

	got, props, ok := r.writeAndRead(updateCtx, plan, &resp.Diagnostics)
	if !ok {
		return
	}
	assignComputerCheckInSettingsResourceModel(&plan, got, props)
	plan.ID = types.StringValue(helpers.SingletonID)

	resp.Diagnostics.Append(helpers.SetIdentity(ctx, resp.Identity, computerCheckInSettingsIdentityModel{ID: plan.ID})...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// writeAndRead writes the plan to both endpoints and returns the settings read back.
//
// The Client Check-In endpoint is a full-replace PUT, so the live settings are read
// first and passed as the merge base: a toggle the plan leaves unknown keeps its
// current value, and enableLocalConfigurationProfiles, which no attribute models, is
// written back unchanged. allow_network_state_change_triggers is not a Client
// Check-In field. The Jamf Pro UI shows it on this page but stores it on the policy
// properties object (wire-probed 2026-12-08: the UI box checked while check-in
// enableLocalConfigurationProfiles read false), so it is written there, and only when
// it differs from the live value.
func (r *ComputerCheckInSettingsResource) writeAndRead(ctx context.Context, plan ComputerCheckInSettingsResourceModel, diags *diag.Diagnostics) (*pro.ClientCheckInV3, *pro.PolicyPropertiesV1, bool) {
	current, err := r.client.GetCheckInSettingsV3(ctx)
	if err != nil {
		diags.AddError("Error reading existing Jamf Pro Client Check-In settings", helpers.APIErrorDetail(err))
		return nil, nil, false
	}
	liveProps, err := r.client.GetPolicyPropertiesV1(ctx)
	if err != nil {
		diags.AddError("Error reading existing Jamf Pro policy properties", helpers.APIErrorDetail(err))
		return nil, nil, false
	}

	if _, err := r.client.UpdateCheckInSettingsV3(ctx, buildComputerCheckInSettingsInput(plan, current)); err != nil {
		diags.AddError("Error setting Jamf Pro Client Check-In settings", helpers.APIErrorDetail(err))
		return nil, nil, false
	}
	if change := buildPolicyPropertiesInput(plan, liveProps); change != nil {
		if _, err := r.client.UpdatePolicyPropertiesV1(ctx, change); err != nil {
			diags.AddError("Error setting Jamf Pro policy properties", helpers.APIErrorDetail(err))
			return nil, nil, false
		}
	}

	got, err := r.client.GetCheckInSettingsV3(ctx)
	if err != nil {
		diags.AddError("Error reading Jamf Pro Client Check-In settings after write", helpers.APIErrorDetail(err))
		return nil, nil, false
	}
	props, err := r.client.GetPolicyPropertiesV1(ctx)
	if err != nil {
		diags.AddError("Error reading Jamf Pro policy properties after write", helpers.APIErrorDetail(err))
		return nil, nil, false
	}
	return got, props, true
}

// Delete is a no-op on the Jamf Pro API. Singleton objects cannot be deleted — the
// record persists on the tenant. Terraform removes the resource from state on its
// own after this handler returns. No SDK call is made and no diagnostics are emitted.
//
// Canonical singleton template: every singleton Delete should look exactly like this
// — a single tflog.Trace explaining the no-op, with `_` markers on the unused
// request/response so future maintainers immediately see the omission is intentional.
func (r *ComputerCheckInSettingsResource) Delete(ctx context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
	tflog.Trace(ctx, "removing Jamf Pro Client Check-In settings from Terraform state (singleton — no remote delete)")
}
