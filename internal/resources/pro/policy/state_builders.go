// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package policy

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/proclassic"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/scope"
)

// assignPolicyResourceModel populates a resource model from the SDK Policy
// response. Server is authoritative for every Optional+Computed field — the
// helper reconciles against the current state so unmanaged fields stay null.
//
// includeUnmanaged inverts the section gates for the list resource's
// config-generation path (terraform query -generate-config-out): there is no
// plan to stay consistent with, so every wire-present optional section is
// allocated and hydrated from the server, yielding a complete exported config
// rather than a general-only one. CRUD callers pass false. Because the policy
// flatteners read wire-authoritatively (helpers.ReconcileOptionalStringPointer
// / helpers.BoolPointerValueOrNull), adopting the wire value whatever state
// holds, allocating an empty section is sufficient for it to fully hydrate.
//
// A minority of fields keep a sticky read instead — one that returns the value
// already in state and so never reports server-side drift on it. Each is a
// field Jamf Pro does not echo, does not persist, or normalises; the evidence
// is named in the doc comment of the flattener that holds it. See issue
// #387.
func assignPolicyResourceModel(ctx context.Context, state *PolicyResourceModel, p *proclassic.Policy, includeUnmanaged bool) diag.Diagnostics {
	var diags diag.Diagnostics
	if p == nil {
		return diags
	}

	if p.ID != nil {
		state.ID = helpers.StringValueFromIntPtr(p.ID)
	} else if p.General != nil && p.General.ID != nil {
		state.ID = helpers.StringValueFromIntPtr(p.General.ID)
	}

	if state.General == nil {
		state.General = &PolicyGeneralModel{}
	}
	flattenPolicyGeneral(ctx, p.General, state.General)
	if p.General != nil && p.General.DateTimeLimitations != nil {
		flattenPolicyLimitationSides(ctx, p.General.DateTimeLimitations, state, includeUnmanaged)
	}

	// Optional sections are only refreshed when the caller (plan or current
	// state) already manages them. Server returns every section in GET with
	// default values — populating an unmanaged section would violate the
	// framework's "produced inconsistent result after apply" check, because
	// plan said null and we'd return a populated object. includeUnmanaged
	// allocates each wire-present section first so config generation hydrates
	// the whole policy.
	if includeUnmanaged && state.Scope == nil && p.Scope != nil {
		state.Scope = &scope.ComputerScopeModel{}
	}
	if state.Scope != nil && p.Scope != nil {
		diags.Append(flattenPolicyScope(ctx, p.Scope, state.Scope, includeUnmanaged)...)
	}
	if includeUnmanaged && state.SelfService == nil && p.SelfService != nil {
		state.SelfService = &PolicySelfServiceModel{}
	}
	if state.SelfService != nil && p.SelfService != nil {
		flattenPolicySelfService(p.SelfService, state.SelfService, includeUnmanaged)
	}
	if includeUnmanaged && state.Packages == nil && p.PackageConfiguration != nil {
		state.Packages = &PolicyPackagesModel{}
	}
	if state.Packages != nil && p.PackageConfiguration != nil {
		flattenPolicyPackageConfiguration(p.PackageConfiguration, state.Packages)
	}
	if includeUnmanaged && state.Scripts == nil && state.ScriptAssignments == nil && p.Scripts != nil {
		state.ScriptAssignments = []PolicyScriptItemModel{}
	}
	if state.Scripts != nil && p.Scripts != nil {
		state.Scripts.Scripts = flattenPolicyScripts(p.Scripts, state.Scripts.Scripts)
	}
	if state.ScriptAssignments != nil && p.Scripts != nil {
		state.ScriptAssignments = flattenPolicyScripts(p.Scripts, state.ScriptAssignments)
	}
	if includeUnmanaged && state.Printers == nil && state.PrinterAssignments == nil && p.Printers != nil {
		state.PrinterAssignments = []PolicyPrinterItemModel{}
	}
	if state.Printers != nil && p.Printers != nil {
		state.Printers.Printers = flattenPolicyPrinters(p.Printers)
	}
	if state.PrinterAssignments != nil && p.Printers != nil {
		state.PrinterAssignments = flattenPolicyPrinters(p.Printers)
	}
	if includeUnmanaged && state.DockItems == nil && state.DockItemAssignments == nil && p.DockItems != nil {
		state.DockItemAssignments = []PolicyDockItemModel{}
	}
	if state.DockItems != nil && p.DockItems != nil {
		state.DockItems.DockItems = flattenPolicyDockItems(p.DockItems)
	}
	if state.DockItemAssignments != nil && p.DockItems != nil {
		state.DockItemAssignments = flattenPolicyDockItems(p.DockItems)
	}
	// The four flattened account-maintenance blocks all read from the single
	// wire <account_maintenance> object. Each is refreshed only when the
	// caller already manages it (per-section gate), mirroring the optional
	// section discipline above.
	if p.AccountMaintenance != nil {
		flattenPolicyAccountMaintenance(p.AccountMaintenance, state, includeUnmanaged)
	}
	if includeUnmanaged && state.RestartOptions == nil && p.Reboot != nil {
		state.RestartOptions = &PolicyRestartOptionsModel{}
	}
	if state.RestartOptions != nil && p.Reboot != nil {
		flattenPolicyReboot(p.Reboot, state.RestartOptions)
	}
	if includeUnmanaged && state.Maintenance == nil && p.Maintenance != nil {
		state.Maintenance = &PolicyMaintenanceModel{}
	}
	if state.Maintenance != nil && p.Maintenance != nil {
		flattenPolicyMaintenance(p.Maintenance, state.Maintenance)
	}
	if includeUnmanaged && state.FilesAndProcesses == nil && p.FilesProcesses != nil {
		state.FilesAndProcesses = &PolicyFilesAndProcessesModel{}
	}
	if state.FilesAndProcesses != nil && p.FilesProcesses != nil {
		flattenPolicyFilesProcesses(p.FilesProcesses, state.FilesAndProcesses)
	}
	if includeUnmanaged && state.UserInteraction == nil && p.UserInteraction != nil {
		state.UserInteraction = &PolicyUserInteractionModel{}
	}
	if state.UserInteraction != nil && p.UserInteraction != nil {
		flattenPolicyUserInteraction(p.UserInteraction, state.UserInteraction)
	}
	if includeUnmanaged && state.DiskEncryption == nil && p.DiskEncryption != nil {
		state.DiskEncryption = &PolicyDiskEncryptionModel{}
	}
	if state.DiskEncryption != nil && p.DiskEncryption != nil {
		flattenPolicyDiskEncryption(p.DiskEncryption, state.DiskEncryption)
	}

	return diags
}

// flattenPolicyGeneral maps the wire <general> section onto the model.
//
// override_default_settings reads wire-first with no stickiness: every child is
// Computed-only and a projection of a setting that lives elsewhere, so the wire
// is the only thing that can be right about it. target_drive follows
// general.target_drive, distribution_point follows packages.distribution_point,
// and force_afp_smb and sus follow admin UI settings no route can write. See
// the schema descriptions in resource.go.
func flattenPolicyGeneral(ctx context.Context, g *proclassic.PolicyGeneral, state *PolicyGeneralModel) {
	if g == nil {
		return
	}

	state.ID = helpers.StringValueFromIntPtr(g.ID)
	state.Name = helpers.StringPointerValueOrNullTrimmed(g.Name, state.Name)
	state.Enabled = helpers.BoolPointerValueOrNull(g.Enabled)
	state.Trigger = helpers.StringPointerValueOrNull(g.Trigger)
	state.TriggerCheckin = helpers.BoolPointerValueOrNull(g.TriggerCheckin)
	state.TriggerEnrollmentComplete = helpers.BoolPointerValueOrNull(g.TriggerEnrollmentComplete)
	state.TriggerLogin = helpers.BoolPointerValueOrNull(g.TriggerLogin)
	state.TriggerNetworkStateChanged = helpers.BoolPointerValueOrNull(g.TriggerNetworkStateChanged)
	state.TriggerStartup = helpers.BoolPointerValueOrNull(g.TriggerStartup)
	state.TriggerOther = helpers.ReconcileOptionalStringPointerTrimmed(g.TriggerOther, state.TriggerOther)
	state.Frequency = helpers.ReconcileOptionalStringPointerTrimmed(g.Frequency, state.Frequency)
	state.RetryEvent = helpers.ReconcileOptionalStringPointerTrimmed(g.RetryEvent, state.RetryEvent)
	if g.RetryAttempts != nil {
		state.RetryAttempts = helpers.Int64FromIntPtr(g.RetryAttempts)
	} else {
		state.RetryAttempts = types.Int64Null()
	}
	state.NotifyOnEachFailedRetry = helpers.BoolPointerValueOrNull(g.NotifyOnEachFailedRetry)
	state.LimitToJamfProAssignedUser = helpers.BoolPointerValueOrNull(g.LocationUserOnly)
	state.TargetDrive = helpers.ReconcileOptionalStringPointerTrimmed(g.TargetDrive, state.TargetDrive)
	state.Offline = helpers.BoolPointerValueOrNull(g.Offline)
	state.NetworkRequirements = helpers.ReconcileOptionalStringPointerTrimmed(g.NetworkRequirements, state.NetworkRequirements)

	if g.Category != nil {
		state.CategoryID = helpers.ReconcileOptionalStringPointerTrimmed(helpers.StringFromIntPtr(g.Category.ID), state.CategoryID)
		state.CategoryName = helpers.DerivedRefName(g.Category.ID, g.Category.Name)
	} else {
		state.CategoryID = helpers.ReconcileOptionalStringPointerTrimmed(nil, state.CategoryID)
		state.CategoryName = types.StringNull()
	}

	if g.Site != nil {
		state.SiteID = helpers.ReconcileOptionalStringPointerTrimmed(helpers.StringFromIntPtr(g.Site.ID), state.SiteID)
		state.SiteName = helpers.DerivedRefName(g.Site.ID, g.Site.Name)
	} else {
		state.SiteID = helpers.ReconcileOptionalStringPointerTrimmed(nil, state.SiteID)
		state.SiteName = types.StringNull()
	}

	// Sub-sections gated on caller management. Same rule as the top-level
	// sections in assignPolicyResourceModel.
	if state.DateTimeLimitations != nil && g.DateTimeLimitations != nil {
		flattenPolicyDateTimeLimitations(ctx, g.DateTimeLimitations, state.DateTimeLimitations)
	}
	if state.NetworkLimitations != nil && g.NetworkLimitations != nil {
		flattenPolicyNetworkLimitations(ctx, g.NetworkLimitations, state.NetworkLimitations)
	}
	if state.OverrideDefaultSettings != nil && g.OverrideDefaultSettings != nil {
		state.OverrideDefaultSettings.TargetDrive = helpers.StringPointerValueOrNull(g.OverrideDefaultSettings.TargetDrive)
		state.OverrideDefaultSettings.DistributionPoint = helpers.StringPointerValueOrNull(g.OverrideDefaultSettings.DistributionPoint)
		state.OverrideDefaultSettings.ForceAfpSmb = helpers.BoolPointerValueOrNull(g.OverrideDefaultSettings.ForceAfpSmb)
		state.OverrideDefaultSettings.Sus = helpers.StringPointerValueOrNull(g.OverrideDefaultSettings.Sus)
	}
}

// flattenPolicyDateTimeLimitations maps the wire <date_time_limitations>
// sub-block onto the model.
//
// Everything here is wire-authoritative, no_execute_start and no_execute_end
// included — which is a reversal. An earlier reading had those two sticky on
// the theory that "Jamf Pro stores them but echoes empty". They do round-trip;
// what they do not do is round-trip the value that was sent. The write side
// offsets the time 48 hours forward, because that is the only form Jamf Pro
// stores, and the server wraps it back to the intended time of day — so the
// GET returns exactly what the practitioner asked for and this read can simply
// take it. See no_execute.go for the arithmetic and issue #387.
func flattenPolicyDateTimeLimitations(ctx context.Context, dtl *proclassic.PolicyGeneralDateTimeLimitations, state *PolicyGeneralDateTimeLimitationsModel) {
	state.ActivationDate = helpers.ReconcileOptionalStringPointerTrimmed(dtl.ActivationDate, state.ActivationDate)
	state.ExpirationDate = helpers.ReconcileOptionalStringPointerTrimmed(dtl.ExpirationDate, state.ExpirationDate)
	state.NoExecuteStart = helpers.StringPointerValueOrNull(dtl.NoExecuteStart)
	state.NoExecuteEnd = helpers.StringPointerValueOrNull(dtl.NoExecuteEnd)

	if dtl.NoExecuteOn != nil && dtl.NoExecuteOn.Day != nil && len(*dtl.NoExecuteOn.Day) > 0 {
		set, diagsLocal := types.SetValueFrom(ctx, types.StringType, *dtl.NoExecuteOn.Day)
		if !diagsLocal.HasError() {
			state.NoExecuteOn = set
		}
	} else {
		state.NoExecuteOn = types.SetNull(types.StringType)
	}
}

// flattenPolicyLimitationSides reads the wire <date_time_limitations> object
// into whichever of the two UI-aligned blocks the caller manages. With
// includeUnmanaged and neither successor nor the deprecated block in play, both
// are allocated so config generation emits the successors.
func flattenPolicyLimitationSides(ctx context.Context, dtl *proclassic.PolicyGeneralDateTimeLimitations, state *PolicyResourceModel, includeUnmanaged bool) {
	if includeUnmanaged && state.General.DateTimeLimitations == nil && state.ServerSideLimitations == nil && state.ClientSideLimitations == nil {
		state.ServerSideLimitations = &PolicyServerSideLimitationsModel{}
		state.ClientSideLimitations = &PolicyClientSideLimitationsModel{}
	}
	if state.ServerSideLimitations == nil && state.ClientSideLimitations == nil {
		return
	}
	joined := joinDateTimeLimitations(state.ServerSideLimitations, state.ClientSideLimitations)
	flattenPolicyDateTimeLimitations(ctx, dtl, joined)
	if state.ServerSideLimitations != nil {
		state.ServerSideLimitations.ActivationDate = joined.ActivationDate
		state.ServerSideLimitations.ExpirationDate = joined.ExpirationDate
	}
	if state.ClientSideLimitations != nil {
		state.ClientSideLimitations.NoExecuteOn = joined.NoExecuteOn
		state.ClientSideLimitations.NoExecuteStart = joined.NoExecuteStart
		state.ClientSideLimitations.NoExecuteEnd = joined.NoExecuteEnd
	}
}

// flattenPolicyNetworkLimitations maps the wire <network_limitations>
// sub-block onto the model. Wire-first with no stickiness: all three children
// are Computed-only, and none of them is writable.
//
// The block is a read-only projection of three other places, wire-proven in
// both directions against Jamf Pro 11.31.1 on 2026-09-07:
//
//   - minimum_network_connection follows general.network_requirements —
//     writing `Ethernet` there made this echo `Ethernet`, writing `Any` made it
//     echo `No Minimum`. The two enums are the same two states under different
//     labels ({Any, Ethernet} against {No Minimum, Ethernet}).
//   - network_segments is scope.limitations.network_segments, not a second
//     list — writing one segment there made this echo that segment.
//   - any_ip_address is derived from whether that list is empty: true while it
//     is, false once it names a segment.
//
// A direct write to any of the three is either ignored (HTTP 201, value
// unchanged) or refused with a bare 409 "Problem with general", including on a
// policy that already held non-default values, and identically through raw XML
// and the SDK. An earlier reading of this block had minimum_network_connection
// down as create-only and any_ip_address as forced-true; both were artefacts of
// probing without the writable counterpart in hand. See issue #387.
func flattenPolicyNetworkLimitations(ctx context.Context, nl *proclassic.PolicyGeneralNetworkLimitations, state *PolicyGeneralNetworkLimitationsModel) {
	state.MinimumNetworkConnection = helpers.StringPointerValueOrNull(nl.MinimumNetworkConnection)
	state.AnyIPAddress = helpers.BoolPointerValueOrNull(nl.AnyIPAddress)
	if nl.NetworkSegments != nil {
		set, _ := scope.FlattenIDSlice(ctx, nl.NetworkSegments.NetworkSegment, func(i proclassic.IDName) *int { return i.ID })
		state.NetworkSegmentIDs = set
	} else {
		state.NetworkSegmentIDs = types.SetNull(types.StringType)
	}
}

// flattenPolicyScope refreshes the scope sub-blocks the caller already manages,
// gating each category independently (see the in-body comment). When
// includeUnmanaged is set (import / config generation / the Update merge base)
// every wire-present sub-block is first allocated so the from-scratch read
// hydrates the full scope rather than leaving unmanaged
// targets/limitations/exclusions null.
func flattenPolicyScope(ctx context.Context, s *proclassic.PolicyScope, state *scope.ComputerScopeModel, includeUnmanaged bool) diag.Diagnostics {
	var diags diag.Diagnostics

	if includeUnmanaged {
		if state.Targets == nil {
			state.Targets = &scope.ComputerScopeTargetsModel{}
		}
		if state.Limitations == nil && s.Limitations != nil {
			state.Limitations = &scope.ComputerScopeLimitationsModel{}
		}
		if state.Exclusions == nil && s.Exclusions != nil {
			state.Exclusions = &scope.ComputerScopeExclusionsModel{}
		}
	}

	// Sub-blocks are gated on caller management (typed-pointer models cannot
	// hold categories without the block struct); within a managed sub-block
	// each category refreshes independently via RefreshManagedSet — a category
	// the caller did not declare (null) stays null, so members maintained in
	// the admin UI never enter state. includeUnmanaged bypasses both gates for
	// import / config-generation hydration and for building the server-side
	// merge base in Update.
	if state.Targets != nil {
		t := state.Targets
		t.AllComputers = scope.RefreshManagedBool(t.AllComputers, s.AllComputers, includeUnmanaged)
		t.AllJssUsers = scope.RefreshManagedBool(t.AllJssUsers, s.AllJssUsers, includeUnmanaged)

		t.ComputerIDs = scope.RefreshManagedSet(t.ComputerIDs, flattenComputerItemSet(ctx, s.Computers), includeUnmanaged)
		t.ComputerGroupIDs = scope.RefreshManagedSet(t.ComputerGroupIDs, scope.FlattenIDNameSet(ctx, idNameSliceFromGroups(s.ComputerGroups)), includeUnmanaged)
		t.BuildingIDs = scope.RefreshManagedSet(t.BuildingIDs, scope.FlattenIDNameSet(ctx, idNameSliceFromBuildings(s.Buildings)), includeUnmanaged)
		t.DepartmentIDs = scope.RefreshManagedSet(t.DepartmentIDs, scope.FlattenIDNameSet(ctx, idNameSliceFromDepartments(s.Departments)), includeUnmanaged)
		t.UserIDs = scope.RefreshManagedSet(t.UserIDs, scope.FlattenIDNameSet(ctx, idNameSliceFromJssUsers(s.JssUsers)), includeUnmanaged)
		t.UserGroupIDs = scope.RefreshManagedSet(t.UserGroupIDs, scope.FlattenIDNameSet(ctx, idNameSliceFromJssUserGroups(s.JssUserGroups)), includeUnmanaged)
	}

	if state.Limitations != nil && s.Limitations != nil {
		l, sl := state.Limitations, s.Limitations
		l.NetworkSegmentIDs = scope.RefreshManagedSet(l.NetworkSegmentIDs, scope.FlattenIDNameSet(ctx, idNameSliceFromLimitationsSegments(sl.NetworkSegments)), includeUnmanaged)
		l.IbeaconIDs = scope.RefreshManagedSet(l.IbeaconIDs, scope.FlattenIDNameSet(ctx, idNameSliceFromLimitationsIbeacons(sl.Ibeacons)), includeUnmanaged)
		l.DirectoryServiceOrLocalUserNames = scope.RefreshManagedSet(l.DirectoryServiceOrLocalUserNames, scope.FlattenNameSet(ctx, idNameSliceFromLimitationsUsers(sl.Users)), includeUnmanaged)
		l.DirectoryServiceUserGroupNames = scope.RefreshManagedSet(l.DirectoryServiceUserGroupNames, scope.FlattenNameSet(ctx, idNameSliceFromLimitationsUserGroups(sl.UserGroups)), includeUnmanaged)
	}

	if state.Exclusions != nil && s.Exclusions != nil {
		x, se := state.Exclusions, s.Exclusions
		x.ComputerIDs = scope.RefreshManagedSet(x.ComputerIDs, flattenExclComputerItemSet(ctx, se.Computers), includeUnmanaged)
		x.ComputerGroupIDs = scope.RefreshManagedSet(x.ComputerGroupIDs, scope.FlattenIDNameSet(ctx, idNameSliceFromExclComputerGroups(se.ComputerGroups)), includeUnmanaged)
		x.BuildingIDs = scope.RefreshManagedSet(x.BuildingIDs, scope.FlattenIDNameSet(ctx, idNameSliceFromExclBuildings(se.Buildings)), includeUnmanaged)
		x.DepartmentIDs = scope.RefreshManagedSet(x.DepartmentIDs, scope.FlattenIDNameSet(ctx, idNameSliceFromExclDepartments(se.Departments)), includeUnmanaged)
		x.UserIDs = scope.RefreshManagedSet(x.UserIDs, scope.FlattenIDNameSet(ctx, idNameSliceFromExclJssUsers(se.JssUsers)), includeUnmanaged)
		x.UserGroupIDs = scope.RefreshManagedSet(x.UserGroupIDs, scope.FlattenIDNameSet(ctx, idNameSliceFromExclJssUserGroups(se.JssUserGroups)), includeUnmanaged)
		x.NetworkSegmentIDs = scope.RefreshManagedSet(x.NetworkSegmentIDs, flattenExclNetworkSegmentSet(ctx, se.NetworkSegments), includeUnmanaged)
		x.IbeaconIDs = scope.RefreshManagedSet(x.IbeaconIDs, scope.FlattenIDNameSet(ctx, idNameSliceFromExclIbeacons(se.Ibeacons)), includeUnmanaged)
		x.DirectoryServiceOrLocalUserNames = scope.RefreshManagedSet(x.DirectoryServiceOrLocalUserNames, flattenExclUsersNameSet(ctx, se.Users), includeUnmanaged)
		x.DirectoryServiceUserGroupNames = scope.RefreshManagedSet(x.DirectoryServiceUserGroupNames, scope.FlattenNameSet(ctx, idNameSliceFromExclUserGroups(se.UserGroups)), includeUnmanaged)
	}

	return diags
}

// ---- scope sub-slice accessors -------------------------------------------------

func idNameSliceFromGroups(g *proclassic.PolicyScopeComputerGroups) *[]proclassic.IDName {
	if g == nil {
		return nil
	}
	return g.ComputerGroup
}

func idNameSliceFromBuildings(b *proclassic.PolicyScopeBuildings) *[]proclassic.IDName {
	if b == nil {
		return nil
	}
	return b.Building
}

func idNameSliceFromDepartments(d *proclassic.PolicyScopeDepartments) *[]proclassic.IDName {
	if d == nil {
		return nil
	}
	return d.Department
}

func idNameSliceFromJssUsers(u *proclassic.PolicyScopeJssUsers) *[]proclassic.IDName {
	if u == nil {
		return nil
	}
	return u.User
}

func idNameSliceFromJssUserGroups(u *proclassic.PolicyScopeJssUserGroups) *[]proclassic.IDName {
	if u == nil {
		return nil
	}
	return u.UserGroup
}

func idNameSliceFromLimitationsSegments(s *proclassic.PolicyScopeLimitationsNetworkSegments) *[]proclassic.IDName {
	if s == nil {
		return nil
	}
	return s.NetworkSegment
}

func idNameSliceFromLimitationsIbeacons(i *proclassic.PolicyScopeLimitationsIbeacons) *[]proclassic.IDName {
	if i == nil {
		return nil
	}
	return i.Ibeacon
}

func idNameSliceFromLimitationsUsers(u *proclassic.PolicyScopeLimitationsUsers) *[]proclassic.IDName {
	if u == nil {
		return nil
	}
	return u.User
}

func idNameSliceFromLimitationsUserGroups(u *proclassic.PolicyScopeLimitationsUserGroups) *[]proclassic.IDName {
	if u == nil {
		return nil
	}
	return u.UserGroup
}

func idNameSliceFromExclComputerGroups(g *proclassic.PolicyScopeExclusionsComputerGroups) *[]proclassic.IDName {
	if g == nil {
		return nil
	}
	return g.ComputerGroup
}

func idNameSliceFromExclBuildings(b *proclassic.PolicyScopeExclusionsBuildings) *[]proclassic.IDName {
	if b == nil {
		return nil
	}
	return b.Building
}

func idNameSliceFromExclDepartments(d *proclassic.PolicyScopeExclusionsDepartments) *[]proclassic.IDName {
	if d == nil {
		return nil
	}
	return d.Department
}

func idNameSliceFromExclJssUsers(u *proclassic.PolicyScopeExclusionsJssUsers) *[]proclassic.IDName {
	if u == nil {
		return nil
	}
	return u.User
}

func idNameSliceFromExclJssUserGroups(u *proclassic.PolicyScopeExclusionsJssUserGroups) *[]proclassic.IDName {
	if u == nil {
		return nil
	}
	return u.UserGroup
}

func idNameSliceFromExclIbeacons(i *proclassic.PolicyScopeExclusionsIbeacons) *[]proclassic.IDName {
	if i == nil {
		return nil
	}
	return i.Ibeacon
}

func idNameSliceFromExclUserGroups(u *proclassic.PolicyScopeExclusionsUserGroups) *[]proclassic.IDName {
	if u == nil {
		return nil
	}
	return u.UserGroup
}

// ---- set flatteners ------------------------------------------------------------

// The wire flatteners below return EmptyStringSet (never null) for an absent
// element: a null return would flow through RefreshManagedSet and null out a
// managed category, tripping the post-apply consistency check. Empty is the
// canonical "no members" value for a managed category; unmanaged categories
// are kept null by the RefreshManagedSet gate itself.

func flattenComputerItemSet(ctx context.Context, c *proclassic.PolicyScopeComputers) types.Set {
	if c == nil {
		return scope.EmptyStringSet()
	}
	out, _ := scope.FlattenIDSlice(ctx, c.Computer, func(i proclassic.PolicyScopeComputersComputerItem) *int { return i.ID })
	return out
}

func flattenExclComputerItemSet(ctx context.Context, c *proclassic.PolicyScopeExclusionsComputers) types.Set {
	if c == nil {
		return scope.EmptyStringSet()
	}
	out, _ := scope.FlattenIDSlice(ctx, c.Computer, func(i proclassic.PolicyScopeExclusionsComputersComputerItem) *int { return i.ID })
	return out
}

func flattenExclNetworkSegmentSet(ctx context.Context, n *proclassic.PolicyScopeExclusionsNetworkSegments) types.Set {
	if n == nil {
		return scope.EmptyStringSet()
	}
	out, _ := scope.FlattenIDSlice(ctx, n.NetworkSegment, func(i proclassic.PolicyScopeExclusionsNetworkSegmentsNetworkSegmentItem) *int { return i.ID })
	return out
}

func flattenExclUsersNameSet(ctx context.Context, u *proclassic.PolicyScopeExclusionsUsers) types.Set {
	if u == nil {
		return scope.EmptyStringSet()
	}
	out, _ := scope.FlattenNameSlice(ctx, u.User, func(i proclassic.PolicyScopeExclusionsUsersUserItem) *string { return i.Name })
	return out
}

// ---- self_service / packages / scripts / printers / dock_items / etc. ----------

// flattenPolicySelfService maps the wire <self_service> block onto the model.
//
// The Self Service notification fields are echoed only while the tenant-level
// Settings -> Self Service -> macOS -> "Enable Self Service notifications"
// toggle is on. With it off the write is accepted and the GET omits the whole
// <notification> family, so they read through helpers.WireWhenPresent*: the
// wire wins whenever it carries a value (drift reported), and state is kept
// when it does not (no "inconsistent result after apply" on a tenant that has
// notifications disabled). That gate is a tenant setting this resource does not
// own, which is why neither a plain wire read nor a sticky read is right.
//
// Every other field here, the self_service_icon triple included, is echoed
// unconditionally and reads from the wire. Wire-probed against Jamf Pro
// 11.31.1 on 2026-09-06; see issue #387. Of the triple only id is an input:
// uri and filename are Computed-only and always the wire's answer, never a
// reconcile against the prior value (issue #468).
func flattenPolicySelfService(ss *proclassic.PolicySelfService, state *PolicySelfServiceModel, includeUnmanaged bool) {
	if includeUnmanaged {
		if state.SelfServiceIcon == nil && ss.SelfServiceIcon != nil {
			state.SelfServiceIcon = &PolicySelfServiceIconModel{}
		}
		if state.Categories == nil {
			state.Categories = []PolicySelfServiceCategoryItemModel{}
		}
	}
	state.UseForSelfService = helpers.BoolPointerValueOrNull(ss.UseForSelfService)
	state.SelfServiceDisplayName = helpers.ReconcileOptionalStringPointerTrimmed(ss.SelfServiceDisplayName, state.SelfServiceDisplayName)
	state.InstallButtonText = helpers.ReconcileOptionalStringPointerTrimmed(ss.InstallButtonText, state.InstallButtonText)
	state.ReinstallButtonText = helpers.ReconcileOptionalStringPointerTrimmed(ss.ReinstallButtonText, state.ReinstallButtonText)
	state.SelfServiceDescription = helpers.PreserveStringWhenWireEmptyTrimmed(ss.SelfServiceDescription, state.SelfServiceDescription)
	state.EnsureUsersViewDescription = helpers.BoolPointerValueOrNull(ss.ForceUsersToViewDescription)
	state.IncludeInFeaturedCategory = helpers.BoolPointerValueOrNull(ss.FeatureOnMainPage)
	state.DisplayNotifications = flattenNotificationEnabled(ss.Notification, state.DisplayNotifications)
	state.NotificationLocation = helpers.WireWhenPresentString(ss.NotificationType, state.NotificationLocation)
	state.NotificationSubject = helpers.WireWhenPresentStringTrimmed(ss.NotificationSubject, state.NotificationSubject)
	state.NotificationMessage = helpers.WireWhenPresentStringTrimmed(ss.NotificationMessage, state.NotificationMessage)

	if state.SelfServiceIcon != nil && ss.SelfServiceIcon != nil {
		state.SelfServiceIcon.ID = helpers.ReconcileOptionalStringPointerTrimmed(helpers.StringFromIntPtr(ss.SelfServiceIcon.ID), state.SelfServiceIcon.ID)
		state.SelfServiceIcon.URI = helpers.StringPointerValueOrNull(ss.SelfServiceIcon.URI)
		state.SelfServiceIcon.Filename = helpers.StringPointerValueOrNull(ss.SelfServiceIcon.Filename)
	}

	// Self Service categories are an unordered Set; rebuild the slice
	// directly from the wire. The classic /policies endpoint always echoes
	// id/name/display_in/feature_in for each surviving category, so the
	// Optional+Computed flags never come back null (no sticky read
	// needed). Refresh only when the caller manages the block.
	if state.Categories != nil {
		if ss.SelfServiceCategories != nil && ss.SelfServiceCategories.Category != nil {
			items := *ss.SelfServiceCategories.Category
			out := make([]PolicySelfServiceCategoryItemModel, 0, len(items))
			for _, c := range items {
				out = append(out, PolicySelfServiceCategoryItemModel{
					ID:        helpers.StringValueFromIntPtr(c.ID),
					Name:      helpers.StringPointerValueOrNull(c.Name),
					DisplayIn: helpers.BoolPointerValueOrNull(c.DisplayIn),
					FeatureIn: helpers.BoolPointerValueOrNull(c.FeatureIn),
				})
			}
			state.Categories = out
		} else {
			state.Categories = []PolicySelfServiceCategoryItemModel{}
		}
	}
}

// flattenPolicyPackageConfiguration maps the wire <package_configuration>
// block onto the model.
//
// Jamf Pro returns the packages sorted by package name whatever order they were
// written in, keeps every repeat, and keeps the written order among entries for
// one package (wire-probed 2026-11-11, issue #568). The wire list is therefore
// aligned to the prior list (the plan on Create/Update, prior state on Read) by
// package id, so a configuration written in any order reads back in that order.
// Order across packages carries no meaning on the server: rewriting the same
// entries in another order left the policy byte-identical.
func flattenPolicyPackageConfiguration(pc *proclassic.PolicyPackageConfiguration, state *PolicyPackagesModel) {
	state.DistributionPoint = helpers.ReconcileOptionalStringPointerTrimmed(pc.DistributionPoint, state.DistributionPoint)

	if pc.Packages == nil || pc.Packages.Package == nil {
		state.Packages = nil
		return
	}
	items := *pc.Packages.Package
	order, _ := helpers.AlignToPriorFunc(items, state.Packages, wirePackageKey, priorPackageKey, packageFitsPrior)
	out := make([]PolicyPackageItemModel, 0, len(items))
	for _, n := range order {
		p := items[n]
		out = append(out, PolicyPackageItemModel{
			ID:            helpers.StringValueFromIntPtr(p.ID),
			Name:          helpers.StringPointerValueOrNull(p.Name),
			Action:        helpers.StringPointerValueOrNull(p.Action),
			Fut:           helpers.BoolPointerValueOrNull(p.Fut),
			Feu:           helpers.BoolPointerValueOrNull(p.Feu),
			UpdateAutorun: helpers.BoolPointerValueOrNull(p.UpdateAutorun),
		})
	}
	state.Packages = out
}

// wirePackageKey is the alignment key of a wire package: its id, the only
// thing that ties two entries on the server's name sort.
func wirePackageKey(p proclassic.PolicyPackageConfigurationPackagesPackageItem) string {
	return helpers.StringValueFromIntPtr(p.ID).ValueString()
}

// priorPackageKey is wirePackageKey for a prior element; an unknown id has no
// key yet.
func priorPackageKey(p PolicyPackageItemModel) (string, bool) {
	if !helpers.IsConfiguredValue(p.ID) {
		return "", false
	}
	return p.ID.ValueString(), true
}

// packageFitsPrior reports whether a wire package can be the prior element
// whose id is not yet known: every setting the prior element already knows
// must agree.
func packageFitsPrior(w proclassic.PolicyPackageConfigurationPackagesPackageItem, p PolicyPackageItemModel) bool {
	return knownIDAgrees(p.ID, w.ID) &&
		knownStringAgrees(p.Action, w.Action) &&
		knownBoolAgrees(p.Fut, w.Fut) &&
		knownBoolAgrees(p.Feu, w.Feu) &&
		knownBoolAgrees(p.UpdateAutorun, w.UpdateAutorun)
}

// flattenPolicyScripts maps the wire <scripts> block onto the model.
//
// Jamf Pro returns the scripts sorted by script name and then by priority, After
// ahead of Before, keeps every repeat, and keeps the written order among
// entries sharing both, parameters included (wire-probed 2026-11-11, issue
// #568: C A C A A is stored A A A C C; name rather than id since 2026-11-30,
// issue #600). The wire list is aligned to the prior
// list (the plan on Create/Update, prior state on Read) on that id and
// priority, so a configuration written in any order reads back in that order,
// and each wire entry is paired with the prior element it was written as.
// Order across those groups carries no meaning on the server: rewriting the
// same entries in three other orders left the policy byte-identical.
//
// Jamf Pro echoes an unset parameter and one written as "" identically, as an
// empty element, so each parameter is reconciled against the paired prior
// element: an authored "" survives the read rather than collapsing to null,
// which the post-apply consistency check rejects.
func flattenPolicyScripts(sc *proclassic.PolicyScripts, prior []PolicyScriptItemModel) []PolicyScriptItemModel {
	if sc.Script == nil {
		return nil
	}
	items := *sc.Script
	order, priorIdx := helpers.AlignToPriorFunc(items, prior, wireScriptKey, priorScriptKey, scriptFitsPrior)
	out := make([]PolicyScriptItemModel, 0, len(items))
	for n, i := range order {
		s := items[i]
		id := helpers.StringValueFromIntPtr(s.ID)
		var prev PolicyScriptItemModel
		if j := priorIdx[n]; j >= 0 {
			prev = prior[j]
		}
		out = append(out, PolicyScriptItemModel{
			ID:          id,
			Name:        helpers.StringPointerValueOrNull(s.Name),
			Priority:    helpers.StringPointerValueOrNull(s.Priority),
			Parameter4:  helpers.ReconcileOptionalStringPointerTrimmed(s.Parameter4, prev.Parameter4),
			Parameter5:  helpers.ReconcileOptionalStringPointerTrimmed(s.Parameter5, prev.Parameter5),
			Parameter6:  helpers.ReconcileOptionalStringPointerTrimmed(s.Parameter6, prev.Parameter6),
			Parameter7:  helpers.ReconcileOptionalStringPointerTrimmed(s.Parameter7, prev.Parameter7),
			Parameter8:  helpers.ReconcileOptionalStringPointerTrimmed(s.Parameter8, prev.Parameter8),
			Parameter9:  helpers.ReconcileOptionalStringPointerTrimmed(s.Parameter9, prev.Parameter9),
			Parameter10: helpers.ReconcileOptionalStringPointerTrimmed(s.Parameter10, prev.Parameter10),
			Parameter11: helpers.ReconcileOptionalStringPointerTrimmed(s.Parameter11, prev.Parameter11),
		})
	}
	return out
}

// scriptKey joins a script id and priority into the alignment key: entries
// sharing both are the ones whose written order Jamf Pro keeps. Jamf Pro
// echoes priority in the case it was sent (wire-probed 2026-11-11), so the
// plan's value and the wire's compare exactly.
func scriptKey(id, priority string) string {
	return id + "\x00" + priority
}

// wireScriptKey is scriptKey for a wire script.
func wireScriptKey(s proclassic.PolicyScriptsScriptItem) string {
	return scriptKey(helpers.StringValueFromIntPtr(s.ID).ValueString(), helpers.DerefString(s.Priority))
}

// priorScriptKey is scriptKey for a prior element; an unknown id or priority
// has no key yet.
func priorScriptKey(s PolicyScriptItemModel) (string, bool) {
	if !helpers.IsConfiguredValue(s.ID) || !helpers.IsConfiguredValue(s.Priority) {
		return "", false
	}
	return scriptKey(s.ID.ValueString(), s.Priority.ValueString()), true
}

// scriptFitsPrior reports whether a wire script can be the prior element whose
// key is not yet known: the id, priority and every parameter the prior element
// already knows must agree, so two new scripts that differ only in their
// parameters are not handed each other's values.
func scriptFitsPrior(w proclassic.PolicyScriptsScriptItem, p PolicyScriptItemModel) bool {
	return knownIDAgrees(p.ID, w.ID) &&
		knownStringAgrees(p.Priority, w.Priority) &&
		knownTrimmedStringAgrees(p.Parameter4, w.Parameter4) &&
		knownTrimmedStringAgrees(p.Parameter5, w.Parameter5) &&
		knownTrimmedStringAgrees(p.Parameter6, w.Parameter6) &&
		knownTrimmedStringAgrees(p.Parameter7, w.Parameter7) &&
		knownTrimmedStringAgrees(p.Parameter8, w.Parameter8) &&
		knownTrimmedStringAgrees(p.Parameter9, w.Parameter9) &&
		knownTrimmedStringAgrees(p.Parameter10, w.Parameter10) &&
		knownTrimmedStringAgrees(p.Parameter11, w.Parameter11)
}

// knownStringAgrees reports whether a wire string matches a prior value,
// treating a null or unknown prior as matching anything.
func knownStringAgrees(prior types.String, wire *string) bool {
	return !helpers.IsConfiguredValue(prior) || prior.ValueString() == helpers.DerefString(wire)
}

// knownTrimmedStringAgrees is knownStringAgrees for a field Jamf Pro stores
// trimmed.
func knownTrimmedStringAgrees(prior types.String, wire *string) bool {
	return !helpers.IsConfiguredValue(prior) || strings.TrimSpace(prior.ValueString()) == strings.TrimSpace(helpers.DerefString(wire))
}

// knownIDAgrees is knownStringAgrees for a numeric wire id.
func knownIDAgrees(prior types.String, wire *int) bool {
	return !helpers.IsConfiguredValue(prior) || prior.ValueString() == helpers.StringValueFromIntPtr(wire).ValueString()
}

// knownBoolAgrees is knownStringAgrees for a bool.
func knownBoolAgrees(prior types.Bool, wire *bool) bool {
	return !helpers.IsConfiguredValue(prior) || (wire != nil && *wire == prior.ValueBool())
}

// flattenPolicyPrinters maps the wire <printers> block onto the model.
//
// The wire's <leave_existing_default> is not modelled. It is a dead element:
// the GET answers <leave_existing_default/> however it was written, and it
// answers the same on a policy whose printers were configured through the admin
// UI with the default-printer choice toggled both ways — so the emptiness is
// the element's nature, not a write that failed. The choice the admin UI
// persists is per printer, as printers[].make_default, which does round-trip.
// The attribute was removed in schema v2; see UpgradeState. Wire-probed against
// 11.31.1 on 2026-09-07; see issue #387.
//
// Printers are mapped in wire order. Jamf Pro stores them in the order written,
// repeats included (wire-probed 2026-11-11, issue #568), so a reorder made in
// the admin UI surfaces as drift rather than being aligned away.
func flattenPolicyPrinters(pr *proclassic.PolicyPrinters) []PolicyPrinterItemModel {
	if pr.Printer == nil {
		return nil
	}
	items := *pr.Printer
	out := make([]PolicyPrinterItemModel, 0, len(items))
	for _, p := range items {
		out = append(out, PolicyPrinterItemModel{
			ID:          helpers.StringValueFromIntPtr(p.ID),
			Name:        helpers.StringPointerValueOrNull(p.Name),
			Action:      printerActionFromWire(p.Action),
			MakeDefault: helpers.BoolPointerValueOrNull(p.MakeDefault),
		})
	}
	return out
}

// printerActionFromWire is the inbound half of the UI/wire translation for
// `printers[].action`. Wire-visible `install` / `uninstall` become the
// UI-canonical `Map` / `Unmap` in Terraform state. Unrecognized values pass
// through unchanged so any future wire-side enum additions surface as drift
// rather than silently mapping to the wrong UI label.
func printerActionFromWire(action *string) types.String {
	if action == nil {
		return types.StringNull()
	}
	switch *action {
	case proclassic.PolicyPrintersPrinterItemActionInstall:
		return types.StringValue("Map")
	case proclassic.PolicyPrintersPrinterItemActionUninstall:
		return types.StringValue("Unmap")
	default:
		return types.StringValue(*action)
	}
}

// flattenPolicyDockItems maps the wire <dock_items> block onto the model in
// wire order. Jamf Pro stores dock items in the order written, repeats
// included (wire-probed 2026-11-11, issue #568), so the order is meaningful
// and is not aligned to the prior list: a reorder made in the admin UI
// surfaces as drift.
func flattenPolicyDockItems(d *proclassic.PolicyDockItems) []PolicyDockItemModel {
	if d.DockItem == nil {
		return nil
	}
	items := *d.DockItem
	out := make([]PolicyDockItemModel, 0, len(items))
	for _, di := range items {
		out = append(out, PolicyDockItemModel{
			ID:     helpers.StringValueFromIntPtr(di.ID),
			Name:   helpers.StringPointerValueOrNull(di.Name),
			Action: helpers.StringPointerValueOrNull(di.Action),
		})
	}
	return out
}

// flattenPolicyAccountMaintenance splits the single wire <account_maintenance>
// object across the four flattened top-level state blocks. Each block is
// refreshed only when the caller already manages it (state.LocalAccounts /
// DirectoryBindings non-nil, ManagementAccount / EfiPassword non-nil) —
// populating an unmanaged section would violate the framework's "produced
// inconsistent result after apply" check.
//
// Jamf Pro echoes an empty account string field (hint, picture and the like)
// as an empty element whether it was written as "" or never sent, so those
// fields are reconciled against the prior element for the same username: an
// authored "" survives the read. Collapsing it to null tripped the post-apply
// consistency check, which Terraform reports against the whole local_accounts
// list as a sensitive attribute because each element carries a password (#445).
//
// Directory bindings are mapped in wire order: Jamf Pro stores them in the
// order written, repeats included (wire-probed 2026-11-11, issue #568).
func flattenPolicyAccountMaintenance(am *proclassic.PolicyAccountMaintenance, state *PolicyResourceModel, includeUnmanaged bool) {
	if includeUnmanaged {
		if state.LocalAccounts == nil && am.Accounts != nil && am.Accounts.Account != nil {
			state.LocalAccounts = []PolicyAccountItemModel{}
		}
		if state.DirectoryBindings == nil && am.DirectoryBindings != nil && am.DirectoryBindings.Binding != nil {
			state.DirectoryBindings = []PolicyDirectoryBindingItemModel{}
		}
		if state.ManagementAccount == nil && am.ManagementAccount != nil {
			state.ManagementAccount = &PolicyManagementAccountModel{}
		}
		if state.EfiPassword == nil && am.OpenFirmwareEfiPassword != nil {
			state.EfiPassword = &PolicyOpenFirmwareEfiPasswordModel{}
		}
	}
	if state.LocalAccounts != nil && am.Accounts != nil && am.Accounts.Account != nil {
		// Reorder wire accounts to match the plan's declared username
		// order. The Jamf classic /policies endpoint does not preserve
		// account order on round-trip — entries can come back in
		// arbitrary order. Without this reordering, the framework's
		// post-apply consistency check trips on Sensitive attribute drift
		// (the new state's accounts[i].password is null at a different
		// index than the plan's accounts[i].password).
		//
		// `state` here is actually the plan model (CRUD passes &plan to
		// assignPolicyResourceModel), so state.LocalAccounts holds the plan
		// order at this point. We build a wire-keyed-by-username map and
		// emit in plan order. Any wire-only entries (server echoed a
		// username not in plan) append at the end so they remain visible.
		//
		// Username is the natural key — Probe 9 confirmed the classic API
		// accepts duplicate usernames across Create/Reset/Delete/
		// DisableFileVault actions, but the multi-action acceptance
		// coverage uses distinct usernames per entry so the
		// username-keyed lookup is unambiguous here.
		wireItems := *am.Accounts.Account
		wireByUsername := make(map[string]proclassic.PolicyAccountMaintenanceAccountsAccountItem, len(wireItems))
		wireUsernameOrder := make([]string, 0, len(wireItems))
		for _, a := range wireItems {
			if a.Username == nil {
				continue
			}
			wireByUsername[*a.Username] = a
			wireUsernameOrder = append(wireUsernameOrder, *a.Username)
		}
		priorByUsername := make(map[string]PolicyAccountItemModel, len(state.LocalAccounts))
		for _, prev := range state.LocalAccounts {
			if helpers.IsConfiguredValue(prev.Username) {
				priorByUsername[prev.Username.ValueString()] = prev
			}
		}
		emit := func(a proclassic.PolicyAccountMaintenanceAccountsAccountItem) PolicyAccountItemModel {
			prev := PolicyAccountItemModel{PasswordWoVersion: types.Int64Null()}
			if a.Username != nil {
				if p, ok := priorByUsername[*a.Username]; ok {
					prev = p
				}
			}
			return PolicyAccountItemModel{
				Action:                         helpers.StringPointerValueOrNull(a.Action),
				Username:                       helpers.StringPointerValueOrNull(a.Username),
				Realname:                       helpers.ReconcileOptionalStringPointerTrimmed(a.Realname, prev.Realname),
				Password:                       types.StringNull(),     // WriteOnly — framework strips from state
				PasswordWoVersion:              prev.PasswordWoVersion, // round-trip from prior state
				PermanentlyDeleteHomeDirectory: invertBoolPointerValueOrNull(a.ArchiveHomeDirectory),
				ArchiveHomeDirectoryTo:         helpers.ReconcileOptionalStringPointerTrimmed(a.ArchiveHomeDirectoryTo, prev.ArchiveHomeDirectoryTo),
				Home:                           helpers.ReconcileOptionalStringPointerTrimmed(a.Home, prev.Home),
				Hint:                           helpers.ReconcileOptionalStringPointerTrimmed(a.Hint, prev.Hint),
				Picture:                        helpers.ReconcileOptionalStringPointerTrimmed(a.Picture, prev.Picture),
				Admin:                          helpers.BoolPointerValueOrNull(a.Admin),
				FilevaultEnabled:               helpers.BoolPointerValueOrNull(a.FilevaultEnabled),
				SecureTokenAllowed:             helpers.BoolPointerValueOrNull(a.SecureTokenAllowed),
			}
		}
		consumed := make(map[string]bool, len(wireItems))
		out := make([]PolicyAccountItemModel, 0, len(wireItems))
		for _, prev := range state.LocalAccounts {
			if prev.Username.IsNull() || prev.Username.IsUnknown() {
				continue
			}
			u := prev.Username.ValueString()
			if a, ok := wireByUsername[u]; ok && !consumed[u] {
				out = append(out, emit(a))
				consumed[u] = true
			}
		}
		// Append wire-only entries (not in plan) at the end in wire order.
		for _, u := range wireUsernameOrder {
			if consumed[u] {
				continue
			}
			out = append(out, emit(wireByUsername[u]))
			consumed[u] = true
		}
		state.LocalAccounts = out
	} else {
		state.LocalAccounts = nil
	}

	if state.DirectoryBindings != nil && am.DirectoryBindings != nil && am.DirectoryBindings.Binding != nil {
		items := *am.DirectoryBindings.Binding
		out := make([]PolicyDirectoryBindingItemModel, 0, len(items))
		for _, b := range items {
			out = append(out, PolicyDirectoryBindingItemModel{
				ID:   helpers.StringValueFromIntPtr(b.ID),
				Name: helpers.StringPointerValueOrNull(b.Name),
			})
		}
		state.DirectoryBindings = out
	} else {
		state.DirectoryBindings = nil
	}

	// management_account + open_firmware_efi_password are Optional sibling
	// blocks. The classic API returns default-shaped objects for both even
	// when the caller did not set them, so unconditionally populating state
	// would violate the framework's "produced inconsistent result after
	// apply" check: plan said null, we would return a populated object.
	// Mirror the assignPolicyResourceModel section-level gate — only refresh
	// when the caller already manages the sub-block.
	if state.ManagementAccount != nil && am.ManagementAccount != nil {
		state.ManagementAccount.Action = helpers.ReconcileOptionalStringPointerTrimmed(am.ManagementAccount.Action, state.ManagementAccount.Action)
	}

	if state.EfiPassword != nil && am.OpenFirmwareEfiPassword != nil {
		state.EfiPassword.OfMode = helpers.ReconcileOptionalStringPointerTrimmed(am.OpenFirmwareEfiPassword.OfMode, state.EfiPassword.OfMode)
		// of_password is WriteOnly — framework strips from state.
		// of_password_wo_version round-trips as a regular Optional Int64;
		// the API never echoes it, so the prior state value passes through
		// unchanged.
	}
}

func flattenPolicyReboot(r *proclassic.PolicyReboot, state *PolicyRestartOptionsModel) {
	state.Message = helpers.ReconcileOptionalStringPointerTrimmed(r.Message, state.Message)
	state.StartupDisk = helpers.ReconcileOptionalStringPointerTrimmed(r.StartupDisk, state.StartupDisk)
	state.SpecifyStartup = helpers.ReconcileOptionalStringPointerTrimmed(r.SpecifyStartup, state.SpecifyStartup)
	state.NoUserLoggedIn = helpers.ReconcileOptionalStringPointerTrimmed(r.NoUserLoggedIn, state.NoUserLoggedIn)
	state.UserLoggedIn = helpers.ReconcileOptionalStringPointerTrimmed(r.UserLoggedIn, state.UserLoggedIn)
	state.DelayMinutes = helpers.Int64FromIntPtr(r.MinutesUntilReboot)
	state.StartRebootTimerImmediately = helpers.BoolPointerValueOrNull(r.StartRebootTimerImmediately)
	state.FileVault2Reboot = helpers.BoolPointerValueOrNull(r.FileVault2Reboot)
}

func flattenPolicyMaintenance(m *proclassic.PolicyMaintenance, state *PolicyMaintenanceModel) {
	state.UpdateInventory = helpers.BoolPointerValueOrNull(m.Recon)
	state.ResetComputerNames = helpers.BoolPointerValueOrNull(m.ResetName)
	state.InstallCachedPackages = helpers.BoolPointerValueOrNull(m.InstallAllCachedPackages)
	state.FixDiskPermissions = helpers.BoolPointerValueOrNull(m.Permissions)
	state.FixByhostFiles = helpers.BoolPointerValueOrNull(m.Byhost)
	state.FlushSystemCaches = helpers.BoolPointerValueOrNull(m.SystemCache)
	state.FlushUserCaches = helpers.BoolPointerValueOrNull(m.UserCache)
	state.VerifyStartupDisk = helpers.BoolPointerValueOrNull(m.Verify)
}

func flattenPolicyFilesProcesses(fp *proclassic.PolicyFilesProcesses, state *PolicyFilesAndProcessesModel) {
	state.SearchByPath = helpers.ReconcileOptionalStringPointerTrimmed(fp.SearchByPath, state.SearchByPath)
	state.DeleteFileIfFound = helpers.BoolPointerValueOrNull(fp.DeleteFile)
	state.SearchByFilename = helpers.ReconcileOptionalStringPointerTrimmed(fp.LocateFile, state.SearchByFilename)
	state.UpdateLocateDatabase = helpers.BoolPointerValueOrNull(fp.UpdateLocateDatabase)
	state.SearchBySpotlight = helpers.ReconcileOptionalStringPointerTrimmed(fp.SpotlightSearch, state.SearchBySpotlight)
	state.SearchForProcess = helpers.ReconcileOptionalStringPointerTrimmed(fp.SearchForProcess, state.SearchForProcess)
	state.KillProcessIfFound = helpers.BoolPointerValueOrNull(fp.KillProcess)
	state.ExecuteCommand = helpers.ReconcileOptionalStringPointerTrimmed(fp.RunCommand, state.ExecuteCommand)
}

// flattenPolicyUserInteraction collapses the wire's three-field deferral
// representation back into the synthetic `deferral_type` enum the schema
// exposes. The trio is treated as a unit — the wire is always authoritative
// here (server enforces the cross-field invariants on every PUT, so the
// stored values are always self-consistent).
func flattenPolicyUserInteraction(u *proclassic.PolicyUserInteraction, state *PolicyUserInteractionModel) {
	state.StartMessage = helpers.ReconcileOptionalStringPointerTrimmed(u.MessageStart, state.StartMessage)
	state.CompleteMessage = helpers.ReconcileOptionalStringPointerTrimmed(u.MessageFinish, state.CompleteMessage)

	defer_ := false
	if u.AllowUsersToDefer != nil {
		defer_ = *u.AllowUsersToDefer
	}
	until := ""
	if u.AllowDeferralUntilUtc != nil {
		until = *u.AllowDeferralUntilUtc
	}
	mins := 0
	if u.AllowDeferralMinutes != nil {
		mins = *u.AllowDeferralMinutes
	}

	switch {
	case defer_ && until != "":
		state.DeferralType = types.StringValue("date")
		state.DeferralUntilUtc = types.StringValue(until)
		state.DeferralDays = types.Int64Null()
	case defer_ && mins > 0:
		state.DeferralType = types.StringValue("duration")
		state.DeferralUntilUtc = types.StringNull()
		state.DeferralDays = types.Int64Value(int64(mins / minutesPerDay))
	default:
		// !defer OR (defer && until=="" && mins==0). The latter is a wire-
		// inconsistent shape the server should never persist; normalise to
		// "none" so state still satisfies the schema's enum constraint.
		state.DeferralType = types.StringValue("none")
		state.DeferralUntilUtc = types.StringNull()
		state.DeferralDays = types.Int64Null()
	}
}

// flattenPolicyDiskEncryption maps the wire <disk_encryption> block onto the
// model. The whole block keeps a sticky read because it is discriminator-gated
// and the echoed element set depends on `action`: with action=apply the GET
// carries action, disk_encryption_configuration_id and auth_restart and omits
// both remediate_* elements; with action=remediate it carries action and
// remediate_key_type and omits the other three;
// remediate_disk_encryption_configuration_id is omitted in both modes. A
// wire-authoritative read would therefore null whichever configured leaf the
// active mode does not echo. Wire-probed against Jamf Pro 11.31.1 on
// 2026-09-06; see issue #387.
func flattenPolicyDiskEncryption(d *proclassic.PolicyDiskEncryption, state *PolicyDiskEncryptionModel) {
	state.Action = helpers.StickyIgnoringDriftString(d.Action, state.Action)
	state.DiskEncryptionConfigurationID = stickyIgnoringDriftInt64(d.DiskEncryptionConfigurationID, state.DiskEncryptionConfigurationID)
	state.AuthRestart = helpers.StickyIgnoringDriftBool(d.AuthRestart, state.AuthRestart)
	state.RemediateKeyType = helpers.StickyIgnoringDriftString(d.RemediateKeyType, state.RemediateKeyType)
	state.RemediateDiskEncryptionConfigurationID = stickyIgnoringDriftInt64(d.RemediateDiskEncryptionConfigurationID, state.RemediateDiskEncryptionConfigurationID)
}

// ---- small helpers -------------------------------------------------------------
