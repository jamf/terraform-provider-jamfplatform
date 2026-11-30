// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package macos_configuration_profile

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/payloadhelpers"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/plisthelpers"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/scope"
)

// privatePayloadWriter is the subset of *resource.PrivateState used in
// Create/Update for stashing the two payload references the three-way
// compare consumes on the next plan. Decoupled from the concrete
// framework type so the helper is testable and callable from any of the
// CreateResponse/UpdateResponse private surfaces uniformly.
type privatePayloadWriter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

// Terraform's private-state API requires every stashed value to be valid
// JSON. Mobileconfig XML is not, so wrap the bytes in a JSON string at
// write time and decode at read time. json.Marshal of a Go string emits
// a single JSON string literal that round-trips losslessly through
// json.Unmarshal back into the same bytes.
func encodePrivatePayload(b []byte) ([]byte, error) {
	encoded, err := json.Marshal(string(b))
	if err != nil {
		return nil, fmt.Errorf("JSON-encoding payload for private state: %w", err)
	}
	return encoded, nil
}

func decodePrivatePayload(jsonValue []byte) ([]byte, error) {
	if len(jsonValue) == 0 {
		return nil, nil
	}
	var s string
	if err := json.Unmarshal(jsonValue, &s); err != nil {
		return nil, fmt.Errorf("JSON-decoding payload from private state: %w", err)
	}
	return []byte(s), nil
}

// privatePayloadReader is the subset of *resource.PrivateState used in
// Read for fetching the three-way references stashed at the last Apply.
type privatePayloadReader interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

// reconcileReadDrift overwrites state.Payloads with the server-canonical
// form when an out-of-band admin UI edit is detected. assignResourceModel
// runs first with its lenient self-healing (keeps state aligned to the
// user-authored bytes when the server response is only Jamf
// normalisation), but lenient compare absorbs admin-side service
// add/remove/edit. The strict compare against the last-applied
// canonical (private state) distinguishes:
//
//   - server equals lastCanonical → no drift since last Apply →
//     keep the self-healed (user-authored) state.Payloads bytes.
//   - server differs from lastCanonical → admin edited via UI →
//     overwrite state.Payloads with the canonicalised server bytes so
//     ModifyPlan's three-way decision surfaces a non-empty plan.
//
// When private state is empty (first Read post-import, pre-tracking
// resources) the function is a no-op and the existing lenient
// self-healing carries the day.
func reconcileReadDrift(ctx context.Context, priv privatePayloadReader, state *ResourceModel, rawServerCanonical []byte) diag.Diagnostics {
	var diags diag.Diagnostics
	if priv == nil || state == nil || state.General == nil || len(rawServerCanonical) == 0 {
		return diags
	}
	lastCanonicalRaw, d := priv.GetKey(ctx, privateKeyLastCanonical)
	diags.Append(d...)
	if diags.HasError() {
		return diags
	}
	lastCanonical, err := decodePrivatePayload(lastCanonicalRaw)
	if err != nil || len(lastCanonical) == 0 {
		// No baseline to compare against — preserve existing
		// (lenient) self-healing behaviour.
		return diags
	}
	canonicalisedServer := plisthelpers.CanonicalisePlistXML(rawServerCanonical)
	equal, err := payloadhelpers.PayloadsStructurallyEqual(lastCanonical, canonicalisedServer)
	if err != nil {
		diags.AddWarning("Read-side drift compare failed; leaving lenient self-healing in place", err.Error())
		return diags
	}
	if equal {
		// No drift — keep the lenient self-heal that assignResourceModel
		// already applied.
		return diags
	}
	// Drift detected: state.Payloads currently mirrors the user's HCL
	// (from lenient self-heal). Overwrite with the server-canonical
	// bytes so ModifyPlan's three-way decision and Terraform's diff
	// engine see the admin's edit.
	tflog.Info(ctx, "payload Read-side drift: server diverged from last-applied canonical; overwriting state.payloads with server canonical", map[string]any{
		"server_bytes":         len(canonicalisedServer),
		"last_canonical_bytes": len(lastCanonical),
	})
	state.General.Payloads = types.StringValue(string(canonicalisedServer))
	return diags
}

// writePrivatePayloadRefs stashes the user-authored input bytes and the
// raw server-canonical bytes captured immediately after the just-completed
// Create or Update. Empty inputs are skipped — the three-way compare
// falls back to the legacy two-way path when either reference is empty.
//
// IMPORTANT: rawServerCanonical must be the bytes returned by the SDK
// GET (before any self-healing in assignResourceModel mutates
// plan.General.Payloads). Self-healed bytes equal the user's HCL
// authoring form, not the server-canonical form — using them here would
// turn every Jamf-side strip (e.g. PPPC Location sanitisation) into a
// perpetual false-positive drift on subsequent plans, because the
// Read-side drift detector strict-compares this reference against the
// next GET response.
func writePrivatePayloadRefs(ctx context.Context, w privatePayloadWriter, userAuthoredInput string, rawServerCanonical []byte) diag.Diagnostics {
	var diags diag.Diagnostics
	if w == nil {
		return diags
	}
	if userAuthoredInput != "" {
		encoded, err := encodePrivatePayload([]byte(userAuthoredInput))
		if err != nil {
			diags.AddError("Failed to encode last-applied input for private state", helpers.APIErrorDetail(err))
			return diags
		}
		diags.Append(w.SetKey(ctx, privateKeyLastInput, encoded)...)
	}
	if len(rawServerCanonical) > 0 {
		// Re-emit through CanonicalisePlistXML so the bytes share the
		// same tab-indented format used elsewhere, keeping the strict
		// compare in PayloadsStructurallyEqual formatting-insensitive.
		canonicalised := plisthelpers.CanonicalisePlistXML(rawServerCanonical)
		encoded, err := encodePrivatePayload(canonicalised)
		if err != nil {
			diags.AddError("Failed to encode last-applied canonical for private state", helpers.APIErrorDetail(err))
			return diags
		}
		// At Apply time, lastCanonical and serverNow share the same
		// value — the next Read may diverge serverNow on admin drift.
		diags.Append(w.SetKey(ctx, privateKeyLastCanonical, encoded)...)
		diags.Append(w.SetKey(ctx, privateKeyServerNow, encoded)...)
	}
	return diags
}

// writePrivateServerNow refreshes the serverNow reference from the
// current Read's server response. Does not touch lastCanonical, which
// must stay frozen at the value captured by the most recent Create or
// Update — that's the baseline the three-way drift detection compares
// against.
func writePrivateServerNow(ctx context.Context, w privatePayloadWriter, rawServerCanonical []byte) diag.Diagnostics {
	var diags diag.Diagnostics
	if w == nil || len(rawServerCanonical) == 0 {
		return diags
	}
	canonicalised := plisthelpers.CanonicalisePlistXML(rawServerCanonical)
	encoded, err := encodePrivatePayload(canonicalised)
	if err != nil {
		diags.AddError("Failed to encode server-now canonical for private state", helpers.APIErrorDetail(err))
		return diags
	}
	diags.Append(w.SetKey(ctx, privateKeyServerNow, encoded)...)
	return diags
}

// privateKeyLastInput stashes the user-authored mobileconfig payload from
// the most recent successful Apply. Compared against the current plan's
// payload to decide whether the user has changed their HCL.
const privateKeyLastInput = "payload_last_input"

// privateKeyLastCanonical stashes the server-canonical mobileconfig
// payload returned immediately after the most recent successful Apply.
// Frozen at apply time — never overwritten on Read. Compared against
// privateKeyServerNow to detect admin UI edits since the last Apply.
const privateKeyLastCanonical = "payload_last_canonical"

// privateKeyServerNow stashes the server-canonical mobileconfig payload
// observed at the most recent Read (refresh). Updated on every Read.
// Used by ModifyPlan as the "serverNow" arm of ThreeWayCompare —
// state.General.Payloads cannot be used for that purpose because
// assignResourceModel's lenient self-healing rewrites it back to the
// user-authored HCL form whenever the server response is only Jamf
// normalisation.
const privateKeyServerNow = "payload_server_now"

// preflightScopeGroups runs the plan-time directory-service user-group
// preflight on the scope limitations/exclusions, surfacing an unknown group as
// a clear plan error instead of the apply-time 409 ("Problem matching
// limitation user group"). No-op on destroy (null plan), when LDAP is not yet
// configured, and when no scope groups are declared.
//
// The group sets are read one at a time rather than by decoding the whole plan,
// so a wholly unknown block cannot fail the plan
// (scope.ValidatePlannedDirectoryServiceUserGroupNames).
func (r *Resource) preflightScopeGroups(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r.ldapSearcher == nil || req.Plan.Raw.IsNull() {
		return
	}
	resp.Diagnostics.Append(scope.ValidatePlannedDirectoryServiceUserGroupNames(ctx, r.ldapSearcher, req.Plan, path.Root("scope"))...)
}

// ModifyPlan sequences the plan-time hooks so each one sees what it needs:
// the profile name collision check and the scope directory-service user-group
// preflight first (both must cover create plans too), then the payload-diff
// decision, then the impact alert.
//
// The impact alert's position is a correctness constraint, not taste:
// healPayloadPlan can rewrite a byte-different but semantically-equal payload
// back to state, self-healing the plan to a no-op, and a diagnostic once
// appended cannot be retracted. Creates and destroys are reported immediately
// (the payload compare does not apply to them, and an object entering or
// leaving management changes what its scope receives); updates are reported
// only after the self-heal, and skipped when the healed plan equals state —
// otherwise `terraform plan` would print an impact alert directly above
// "No changes".
func (r *Resource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	r.reportNameCollision(ctx, req, resp)
	if resp.Diagnostics.HasError() {
		return
	}

	// Scope directory-service user-group preflight runs first so it covers
	// create-plans too (the payload compare below early-returns on create). It
	// is skipped only on destroy (null plan).
	r.preflightScopeGroups(ctx, req, resp)
	if resp.Diagnostics.HasError() {
		return
	}

	// Create has no state; Delete has no plan. Either way the payload
	// compare does not apply, so the impact alert is emitted right away.
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		r.reportScopeImpact(ctx, req, resp)
		return
	}

	r.healPayloadPlan(ctx, req, resp)
	if resp.Diagnostics.HasError() {
		return
	}

	// The shared impact hook derives its change flag from req.Plan — the
	// pre-heal plan — so a plan healed to a no-op must be skipped here, where
	// the healed resp.Plan is visible.
	if resp.Plan.Raw.Equal(req.State.Raw) {
		return
	}
	planSelfServiceDisplayNameUnknown(ctx, req.Config, req.State, &resp.Plan, &resp.Diagnostics)
	r.reportScopeImpact(ctx, req, resp)
}

// planSelfServiceDisplayNameUnknown plans self_service.self_service_display_name
// as Unknown when the apply will write a self_service block whose stored name
// is null and whose configuration omits it.
//
// Jamf Pro returns no display name for a profile that was never in Self
// Service, so an imported profile holds null there while its block exists in
// state. UseStateForUnknownInExistingBlock carries that null into the plan, the
// PUT sends the block, Jamf Pro defaults the name to the profile name, and
// Terraform fails with "Provider produced inconsistent result after apply"
// (issue 560). The modifier cannot tell a real write from a plan that
// ModifyPlan is about to collapse to a no-op, and an Unknown left in a
// collapsed plan is a permanent diff (STYLE_GUIDE rule 1a), so the decision
// lives here, after the collapse, and runs only when the final plan differs
// from state. A read failure leaves the plan untouched.
func planSelfServiceDisplayNameUnknown(ctx context.Context, config tfsdk.Config, state tfsdk.State, plan *tfsdk.Plan, diags *diag.Diagnostics) {
	if config.Schema == nil {
		return
	}
	block := path.Root("self_service")
	leaf := block.AtName("self_service_display_name")

	var planBlock types.Object
	var cfgName, planName, stateName types.String
	if config.GetAttribute(ctx, leaf, &cfgName).HasError() ||
		state.GetAttribute(ctx, leaf, &stateName).HasError() ||
		plan.GetAttribute(ctx, leaf, &planName).HasError() ||
		plan.GetAttribute(ctx, block, &planBlock).HasError() {
		return
	}
	if planBlock.IsNull() || planBlock.IsUnknown() {
		return
	}
	if !cfgName.IsNull() || !stateName.IsNull() || !planName.IsNull() {
		return
	}
	diags.Append(plan.SetAttribute(ctx, leaf, types.StringUnknown())...)
}

// healPayloadPlan runs the payload-diff decision for an update plan. When
// both private-state references are present (post-first-Apply, non-imported),
// it runs the three-way compare to distinguish three cases:
//
//   - NoOp     — plan rewritten to state so Terraform reports no change.
//   - Apply    — diff propagates naturally so Update runs.
//   - Drift    — diff propagates so Terraform surfaces server-side change.
//
// When either reference is empty (freshly imported, pre-tracking resources)
// it falls back to the legacy two-way intersection compare via
// PayloadsSemanticallyEqual. Same behaviour as the attribute-level
// suppressor that previously lived in plan_modifiers.go.
//
// It reads and rewrites only the `general` block. Decoding the whole plan into
// ResourceModel would fail the plan whenever `scope` or `self_service` is
// wholly unknown, because the model holds them as struct pointers
// (helpers.KnownObjectAt). A wholly unknown `general` skips the heal, which is
// safe to repeat during apply: every value the heal can write sits inside
// `general`, so all of them were unknown in the first plan.
func (r *Resource) healPayloadPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	generalPath := path.Root("general")
	planGeneral, diags := helpers.KnownObjectAt[GeneralModel](ctx, req.Plan, generalPath)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	stateGeneral, diags := helpers.KnownObjectAt[GeneralModel](ctx, req.State, generalPath)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if planGeneral == nil || stateGeneral == nil {
		return
	}
	if planGeneral.Payloads.IsNull() || planGeneral.Payloads.IsUnknown() {
		return
	}
	if stateGeneral.Payloads.IsNull() {
		return
	}

	planBytes := []byte(planGeneral.Payloads.ValueString())
	stateBytes := []byte(stateGeneral.Payloads.ValueString())
	if string(planBytes) == string(stateBytes) {
		return
	}

	lastInputRaw, diags := req.Private.GetKey(ctx, privateKeyLastInput)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	lastCanonicalRaw, diags := req.Private.GetKey(ctx, privateKeyLastCanonical)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	serverNowRaw, diags := req.Private.GetKey(ctx, privateKeyServerNow)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	lastInput, err := decodePrivatePayload(lastInputRaw)
	if err != nil {
		resp.Diagnostics.AddWarning("Could not decode payload_last_input from private state; falling back to two-way compare", err.Error())
		lastInput = nil
	}
	lastCanonical, err := decodePrivatePayload(lastCanonicalRaw)
	if err != nil {
		resp.Diagnostics.AddWarning("Could not decode payload_last_canonical from private state; falling back to two-way compare", err.Error())
		lastCanonical = nil
	}
	serverNow, err := decodePrivatePayload(serverNowRaw)
	if err != nil {
		resp.Diagnostics.AddWarning("Could not decode payload_server_now from private state; falling back to two-way compare", err.Error())
		serverNow = nil
	}
	// Three-way's serverNow arm must compare against the actual current
	// server canonical, not stateGeneral.Payloads — assignResourceModel's
	// lenient self-healing keeps state aligned to the user-authored HCL
	// even when Jamf-side normalisations are present, which would
	// produce structural false-positive drift here. Fall back to
	// stateBytes only when private state has not yet been populated.
	threeWayServerNow := serverNow
	if len(threeWayServerNow) == 0 {
		threeWayServerNow = stateBytes
	}

	if len(lastInput) > 0 && len(lastCanonical) > 0 {
		decision, err := payloadhelpers.ThreeWayCompare(planBytes, lastInput, lastCanonical, threeWayServerNow)
		if err != nil {
			resp.Diagnostics.AddWarning(
				"Payload three-way compare failed; falling back to two-way compare",
				err.Error(),
			)
		} else {
			switch decision {
			case payloadhelpers.DecisionNoOp:
				tflog.Info(ctx, "payload three-way: NoOp", map[string]any{
					"plan_bytes":  len(planBytes),
					"state_bytes": len(stateBytes),
				})
				planGeneral.Payloads = stateGeneral.Payloads
				// The byte-only payload change made the framework propose an
				// update on `general`, which marked every Computed-null-config
				// sibling Unknown. UseStateForUnknown restores most of them, but
				// category_name / site_name intentionally lack it (STYLE_GUIDE §Server-derived computed fields: they must
				// go Unknown when their backing id changes). A payload-only NoOp
				// cannot have changed either id, so restore each derived name from
				// state when its id is unchanged — otherwise the spurious Unknown
				// keeps the plan a non-empty update. When an id *is* changing in the
				// same plan, leave the name Unknown so STYLE_GUIDE §Server-derived computed fields still holds.
				if planGeneral.CategoryID.Equal(stateGeneral.CategoryID) {
					planGeneral.CategoryName = stateGeneral.CategoryName
				}
				if planGeneral.SiteID.Equal(stateGeneral.SiteID) {
					planGeneral.SiteName = stateGeneral.SiteName
				}
				resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, generalPath, planGeneral)...)
				return
			case payloadhelpers.DecisionApply:
				tflog.Info(ctx, "payload three-way: Apply (user HCL changed since last apply)", map[string]any{
					"plan_bytes":       len(planBytes),
					"last_input_bytes": len(lastInput),
					"state_bytes":      len(stateBytes),
				})
				return
			case payloadhelpers.DecisionDrift:
				tflog.Info(ctx, "payload three-way: Drift (server diverged from last-applied canonical)", map[string]any{
					"last_canonical_bytes": len(lastCanonical),
					"state_bytes":          len(stateBytes),
				})
				return
			}
		}
	}

	// Fallback: legacy two-way intersection compare. Used on the first
	// plan post-Create, post-import, and any resource pre-dating the
	// three-way private-state tracking.
	equal, err := payloadhelpers.PayloadsSemanticallyEqual(planBytes, stateBytes)
	if err != nil {
		resp.Diagnostics.AddAttributeWarning(
			path.Root("general").AtName("payloads"),
			"Payload diff comparison failed; falling through to byte-level diff",
			err.Error(),
		)
		return
	}
	if equal {
		tflog.Info(ctx, "payload two-way fallback: semantically equal, suppressing diff",
			map[string]any{
				"plan_bytes":  len(planBytes),
				"state_bytes": len(stateBytes),
			})
		planGeneral.Payloads = stateGeneral.Payloads
		// Same collateral-Unknown restore as the three-way NoOp branch above.
		// The byte-only payload change made the framework propose an update on
		// `general`, marking category_name / site_name Unknown (they lack
		// UseStateForUnknown per STYLE_GUIDE §Server-derived computed fields). This fallback path runs on the first
		// plan post-import — when private state has no last_input/last_canonical
		// baseline — so without this restore the spurious Unknown keeps the plan
		// a non-empty update and forces a PUT that re-issues the profile to every
		// scoped device. A payload-only NoOp cannot have changed either id, so
		// restore each derived name from state when its id is unchanged; when an
		// id is genuinely changing, leave the name Unknown so STYLE_GUIDE §Server-derived computed fields still holds.
		if planGeneral.CategoryID.Equal(stateGeneral.CategoryID) {
			planGeneral.CategoryName = stateGeneral.CategoryName
		}
		if planGeneral.SiteID.Equal(stateGeneral.SiteID) {
			planGeneral.SiteName = stateGeneral.SiteName
		}
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, generalPath, planGeneral)...)
	}
}
