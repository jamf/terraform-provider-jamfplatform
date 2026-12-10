// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package blueprint

import (
	"context"
	"fmt"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
)

// This file holds the plan-time check for the app_catalog attribute, which sits beside the wire
// conversion in components/app_catalog.go.
//
// The component is keyed on a title id, and the author supplies it. Plan asks the blueprints service
// which of the planned ids the catalogue lacks, behind the validate_app_catalog setting. See
// appcatalog.Prober.
//

// appCatalogAppIDPath is the path of app_id for app index of block blockIndex.
func appCatalogAppIDPath(blockIndex, appIndex int) path.Path {
	return path.Root("component_blocks").AtListIndex(blockIndex).AtName("app_catalog").AtName("apps").AtListIndex(appIndex).AtName("app_id")
}

// known reports whether a value is neither null nor unknown.
func known(value attr.Value) bool {
	return !value.IsNull() && !value.IsUnknown()
}

// attributeReader is the part of tfsdk.Plan and tfsdk.State the plan-time check reads through.
type attributeReader interface {
	GetAttribute(ctx context.Context, p path.Path, target any) diag.Diagnostics
}

// plannedAppCatalogApp is one app the plan adds or changes, with where it sits.
type plannedAppCatalogApp struct {
	id string
	at path.Path
}

// changedAppCatalogApps returns the apps in every app_catalog the plan creates or changes, in plan
// order. A block whose app_catalog equals the one at the same position in state is left out, so a
// plan that touches only a name or a device group never asks about an app. An id still unknown is
// left out too: it is known only at apply, and the create reports it then.
//
// Values are read one attribute at a time with GetAttribute, never by decoding the whole plan,
// because the framework refuses to decode a collection that is wholly unknown and an unknown is
// exactly what this has to step over.
func changedAppCatalogApps(ctx context.Context, plan, state attributeReader, hasState bool) []plannedAppCatalogApp {
	blocksPath := path.Root("component_blocks")

	var planned types.List
	if d := plan.GetAttribute(ctx, blocksPath, &planned); d.HasError() || planned.IsNull() || planned.IsUnknown() {
		return nil
	}
	var stored types.List
	if hasState {
		if d := state.GetAttribute(ctx, blocksPath, &stored); d.HasError() {
			stored = types.ListNull(planned.ElementType(ctx))
		}
	}

	var apps []plannedAppCatalogApp
	for blockIndex, element := range planned.Elements() {
		block, ok := element.(types.Object)
		if !ok || block.IsNull() || block.IsUnknown() {
			continue
		}
		component, ok := block.Attributes()["app_catalog"].(types.Object)
		if !ok || component.IsNull() || component.IsUnknown() {
			continue
		}
		if blockIndex < len(stored.Elements()) {
			if prior, ok := stored.Elements()[blockIndex].(types.Object); ok && !prior.IsNull() && !prior.IsUnknown() {
				if priorComponent, ok := prior.Attributes()["app_catalog"].(types.Object); ok && priorComponent.Equal(component) {
					continue
				}
			}
		}

		list, ok := component.Attributes()["apps"].(types.List)
		if !ok || list.IsNull() || list.IsUnknown() {
			continue
		}
		for appIndex, appElement := range list.Elements() {
			app, ok := appElement.(types.Object)
			if !ok || app.IsNull() || app.IsUnknown() {
				continue
			}
			id, ok := app.Attributes()["app_id"].(types.String)
			if !ok || !known(id) || id.ValueString() == "" {
				continue
			}
			apps = append(apps, plannedAppCatalogApp{id: id.ValueString(), at: appCatalogAppIDPath(blockIndex, appIndex)})
		}
	}
	return apps
}

// validateAppCatalog is the plan-time check on every app a plan adds or changes. It runs from
// ModifyPlan and nowhere else: a validator runs on every plan and refresh, and a title that has since
// left the catalogue must not fail a plan that changes nothing.
//
// Only the blueprints service can say whether the catalogue carries an id, so every planned id is put
// to it, and only when the validate_app_catalog setting is on. A confirmed absence is an error on that
// app's app_id. A check that cannot be read is one warning: the create is the authority and reports
// the same errors, so a plan must not be blocked on a convenience.
func (r *BlueprintResource) validateAppCatalog(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || r.appCatalog == nil {
		return
	}
	hasState := !req.State.Raw.IsNull()
	if hasState && req.Plan.Raw.Equal(req.State.Raw) {
		return
	}

	apps := changedAppCatalogApps(ctx, req.Plan, req.State, hasState)
	if len(apps) == 0 {
		return
	}

	ids := make([]string, 0, len(apps))
	for _, app := range apps {
		ids = append(ids, app.id)
	}
	missing, err := r.appCatalog.Missing(ctx, ids)
	if err != nil {
		resp.Diagnostics.AddWarning("Could not check which apps the Jamf App Catalog carries",
			helpers.APIErrorDetail(err)+". The apply reports any app the Jamf App Catalog does not carry. Set validate_app_catalog to false in the provider block to stop the plan asking.")
	}

	sort.SliceStable(apps, func(i, j int) bool { return apps[i].at.String() < apps[j].at.String() })
	for _, app := range apps {
		if _, absent := missing[app.id]; !absent {
			continue
		}
		resp.Diagnostics.AddAttributeError(app.at, "App is not in the Jamf App Catalog",
			fmt.Sprintf("The Jamf App Catalog carries no app with ID %q, so a blueprint cannot install it. IDs are case-sensitive. "+
				"See the App Catalog guide for how to find an app's ID.", app.id))
	}
}
