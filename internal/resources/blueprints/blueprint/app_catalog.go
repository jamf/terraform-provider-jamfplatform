// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package blueprint

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/appcatalog"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
	"github.com/jamf/terraform-provider-jamfplatform/internal/providerdata"
)

// This file holds everything the app_catalog attribute needs beyond the wire conversion in
// components/app_catalog.go: turning an app name into the id the component is keyed on, naming an
// app from its id on the way back, and the plan-time checks.
//
// The component is keyed on a title id of the App Installers catalogue, which nothing in a
// configuration should have to know, so the author names the app. Three moments use the mapping:
//
//   - Plan reads the title list once per run (the provider-instance cache) and refuses a name that
//     no title carries. A name that does resolve may still be a title the Jamf App Catalog lacks,
//     which only the blueprints service can say, so the plan also asks it, behind the
//     validate_app_catalog setting. See appcatalog.Prober.
//   - Create and Update resolve every name to its id before the steps are built, and refuse a name
//     that does not resolve. Steps are only built when component_blocks changes, so an update that
//     touches nothing else never needs the list.
//   - Every read maps each id back to the title's canonical name. The stored component carries ids
//     only, and the configured name is never echoed from state: on import there is none, and a name
//     that differed from the title's would plan a diff for ever.
//

// appCatalogAppNamePath is the path of app_name for app index of block blockIndex.
func appCatalogAppNamePath(blockIndex, appIndex int) path.Path {
	return path.Root("component_blocks").AtListIndex(blockIndex).AtName("app_catalog").AtName("apps").AtListIndex(appIndex).AtName("app_name")
}

// titleCatalog narrows the provider-instance cache to the interface the resolvers read. A cache that
// was never configured comes back as a nil interface rather than a non-nil one holding a nil
// pointer, so callers can test for it: only a plan or a unit test reaches that state.
func titleCatalog(cache *providerdata.AppTitleCatalogCache) appcatalog.Catalog {
	if cache == nil {
		return nil
	}
	return cache
}

// resolveAppCatalogIDs sets the id of every app from its name, in place, for a Create or an Update
// that is about to write steps. A name no title carries, or one two titles share, is an error on that
// app's app_name. It stops at the first failed read of the title list, since every later app would
// fail for the same reason.
func resolveAppCatalogIDs(ctx context.Context, catalog appcatalog.Catalog, blocks []ComponentBlockModel) diag.Diagnostics {
	var diags diag.Diagnostics

	for blockIndex, block := range blocks {
		if block.AppCatalog == nil {
			continue
		}
		for appIndex := range block.AppCatalog.Apps {
			app := &block.AppCatalog.Apps[appIndex]
			at := appCatalogAppNamePath(blockIndex, appIndex)

			if known(app.AppID) && app.AppID.ValueString() != "" {
				continue
			}

			id, err := appcatalog.ResolveTitleID(ctx, catalog, app.AppName.ValueString())
			switch {
			case err == nil:
				app.AppID = types.StringValue(id)
			case errors.Is(err, appcatalog.ErrTitleNotInCatalog):
				diags.AddAttributeError(at, "App not found", notFoundDetail(app.AppName.ValueString()))
			case isAmbiguity(err):
				diags.AddAttributeError(at, "Could not resolve the app", ambiguityDetail(err))
			default:
				diags.AddAttributeError(at, "Could not resolve the app", fmt.Sprintf("Could not find %q in the App Catalog: %s", app.AppName.ValueString(), helpers.APIErrorDetail(err)))
				return diags
			}
		}
	}
	return diags
}

// isAmbiguity reports whether err is the resolver naming two titles that share a name, as opposed to
// a failure to read the title list at all.
func isAmbiguity(err error) bool {
	var ambiguous *appcatalog.AmbiguousNameError
	return errors.As(err, &ambiguous)
}

// ambiguityDetail explains a name two titles share. There is no way to pick by id in app_catalog, so
// the way out is to write the component by hand.
func ambiguityDetail(err error) string {
	var ambiguous *appcatalog.AmbiguousNameError
	if !errors.As(err, &ambiguous) {
		return err.Error()
	}
	return fmt.Sprintf("%d App Catalog titles are named %q (IDs %s), so the name does not pick one. "+
		"Declare this component as a raw_component to name the title by ID.", len(ambiguous.IDs), ambiguous.Name, strings.Join(ambiguous.IDs, ", "))
}

// notFoundDetail explains a name that matches no title.
func notFoundDetail(name string) string {
	return fmt.Sprintf("Jamf Pro lists no App Catalog title named %q. The name must match exactly, including case. "+
		"Use the jamfplatform_pro_app_installer_titles data source to list the names.", name)
}

// appCatalogNamesByID collects the name each app id was given, so a hydrate that cannot reach the
// title list can keep the name an object already carries.
func appCatalogNamesByID(blocks []ComponentBlockModel) map[string]string {
	names := map[string]string{}
	for _, block := range blocks {
		if block.AppCatalog == nil {
			continue
		}
		for _, app := range block.AppCatalog.Apps {
			if known(app.AppID) && known(app.AppName) && app.AppName.ValueString() != "" {
				names[app.AppID.ValueString()] = app.AppName.ValueString()
			}
		}
	}
	return names
}

// known reports whether a value is neither null nor unknown.
func known(value attr.Value) bool {
	return !value.IsNull() && !value.IsUnknown()
}

// hydrateAppCatalogNames sets app_name on every app a read produced, from the title list, in place.
//
// The title list is the authority. prior is the fallback, for a list that cannot be read or a title
// that has left it, and keeps a configured object stable through a transient failure. An import has
// no prior, so an app whose title cannot be named is reported and its name left null: the next plan
// then proposes the configured name, which is correct, and an error here would make the blueprint
// impossible to import at all.
func hydrateAppCatalogNames(ctx context.Context, catalog appcatalog.Catalog, blocks []ComponentBlockModel, prior map[string]string) diag.Diagnostics {
	var diags diag.Diagnostics

	var titles []pro.AppTitle
	var listErr error
	if catalog != nil {
		titles, listErr = catalog.Titles(ctx)
	}
	namesByID := make(map[string]string, len(titles))
	for _, title := range titles {
		namesByID[title.ID] = title.TitleName
	}

	var unnamed []string
	for blockIndex, block := range blocks {
		if block.AppCatalog == nil {
			continue
		}
		for appIndex := range block.AppCatalog.Apps {
			app := &block.AppCatalog.Apps[appIndex]
			id := app.AppID.ValueString()

			if name, ok := namesByID[id]; ok {
				app.AppName = types.StringValue(name)
				continue
			}
			if name, ok := prior[id]; ok {
				app.AppName = types.StringValue(name)
				continue
			}
			app.AppName = types.StringNull()
			unnamed = append(unnamed, id)
			if listErr == nil {
				diags.AddAttributeWarning(appCatalogAppNamePath(blockIndex, appIndex), "Could not name an App Catalog app",
					fmt.Sprintf("The blueprint carries the App Catalog app with id %q, and Jamf Pro's list of titles does not name it, "+
						"so app_name is empty. Set app_name to the app's name. Until then the plan proposes the change.", id))
			}
		}
	}
	if listErr != nil && len(unnamed) > 0 {
		diags.AddWarning("Could not read the App Catalog titles",
			fmt.Sprintf("Reading Jamf Pro's list of App Catalog titles failed: %s. "+
				"app_name is empty for the apps with ids %s. Run the command again once the read works, or set app_name to each app's name.",
				helpers.APIErrorDetail(listErr), strings.Join(unnamed, ", ")))
	}
	return diags
}

// attributeReader is the part of tfsdk.Plan and tfsdk.State the plan-time check reads through.
type attributeReader interface {
	GetAttribute(ctx context.Context, p path.Path, target any) diag.Diagnostics
}

// plannedAppCatalogApp is one app the plan adds or changes, with where it sits.
type plannedAppCatalogApp struct {
	name string
	at   path.Path
}

// changedAppCatalogApps returns the apps in every app_catalog the plan creates or changes, in plan
// order. A block whose app_catalog equals the one at the same position in state is left out, so a
// plan that touches only a name or a device group never asks about an app. A name still unknown is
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
			name, ok := app.Attributes()["app_name"].(types.String)
			if !ok || !known(name) || name.ValueString() == "" {
				continue
			}
			apps = append(apps, plannedAppCatalogApp{name: name.ValueString(), at: appCatalogAppNamePath(blockIndex, appIndex)})
		}
	}
	return apps
}

// validateAppCatalog is the plan-time check on every app a plan adds or changes. It runs from
// ModifyPlan and nowhere else: a validator runs on every plan and refresh, and a title that has since
// left the catalogue must not fail a plan that changes nothing.
//
// Names are checked against the title list first, which is free once the list is cached. Only names
// that resolve are then put to the blueprints service, and only when the validate_app_catalog setting
// is on. A confirmed absence is an error on that app's app_name. A check that cannot be read, a list
// that cannot be fetched, or a missing privilege is one warning: the create is the authority and
// reports the same errors, so a plan must not be blocked on a convenience.
func (r *BlueprintResource) validateAppCatalog(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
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
	catalog := titleCatalog(r.titles)
	if catalog == nil {
		return
	}

	type resolved struct {
		id  string
		app plannedAppCatalogApp
	}
	var found []resolved
	failed := false
	for _, app := range apps {
		id, err := appcatalog.ResolveTitleID(ctx, catalog, app.name)
		switch {
		case err == nil:
			found = append(found, resolved{id: id, app: app})
		case errors.Is(err, appcatalog.ErrTitleNotInCatalog):
			failed = true
			resp.Diagnostics.AddAttributeError(app.at, "App not found", notFoundDetail(app.name))
		case isAmbiguity(err):
			failed = true
			resp.Diagnostics.AddAttributeError(app.at, "Could not resolve the app", ambiguityDetail(err))
		default:
			resp.Diagnostics.AddWarning("Could not check the App Catalog apps",
				"The plan could not read Jamf Pro's list of App Catalog titles, so the apps in this blueprint were not checked: "+helpers.APIErrorDetail(err)+
					". The apply resolves each name again and reports any that are wrong. Reading the list needs read access to App Installers.")
			return
		}
	}
	if failed || r.appCatalog == nil || len(found) == 0 {
		return
	}

	ids := make([]string, 0, len(found))
	for _, entry := range found {
		ids = append(ids, entry.id)
	}
	missing, err := r.appCatalog.Missing(ctx, ids)
	if err != nil {
		resp.Diagnostics.AddWarning("Could not check which apps the Jamf App Catalog carries",
			helpers.APIErrorDetail(err)+". The apply reports any app the Jamf App Catalog does not carry. Set validate_app_catalog to false in the provider block to stop the plan asking.")
	}

	sort.SliceStable(found, func(i, j int) bool { return found[i].app.at.String() < found[j].app.at.String() })
	for _, entry := range found {
		if _, absent := missing[entry.id]; !absent {
			continue
		}
		resp.Diagnostics.AddAttributeError(entry.app.at, "App is not in the Jamf App Catalog",
			fmt.Sprintf("%q is a title Jamf Pro lists for App Installers, but the Jamf App Catalog does not carry it, so a blueprint cannot install it. "+
				"Pick a different app, or deploy it with a jamfplatform_pro_app_installer.", entry.app.name))
	}
}
