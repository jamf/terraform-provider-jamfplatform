// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package smart_computer_group

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/criteria"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/progroups"
)

// assignSmartComputerGroupScalars folds a group response's name, description and
// site into the resource model.
//
// Neither identifier is touched. The response carries no id at all, so id and
// platform_id are the caller's to set: the create takes them from the create
// response and the bridge, and a refresh carries the values already in state.
//
// The name goes through StringValueTrimmed because the fallback write
// lands on /JSSResource/computergroups, which saves a name with its outer
// whitespace removed (issue #510); v3 stores it verbatim, so the primary path is
// unaffected. Description is written through PATCH /pro/v2/groups, which also
// stores verbatim, and is assigned from the wire as before.
func assignSmartComputerGroupScalars(state *SmartComputerGroupResourceModel, got *pro.SmartComputerGroupV3) {
	if got == nil {
		return
	}
	state.Name = helpers.StringValueTrimmed(got.Name, state.Name)
	state.Description = types.StringValue(helpers.DerefString(got.Description))
	state.SiteID = progroups.SiteIDForState(got.SiteID)
}

// assignSmartComputerGroupResourceModel folds a group response into the resource
// model: the scalars as assignSmartComputerGroupScalars maps them, and stored as
// the criteria.
//
// stored is the response's criteria after whatever the caller does to them
// (restoring an authored directory-service group name, say), which is why it is
// a parameter rather than flattened here. The criteria list keeps the model's
// own spelling of "no criteria" through criteria.CriteriaStateValue, so an
// authored `criteria = []` settles as an empty list and an omitted attribute on
// a group with none settles as null.
func assignSmartComputerGroupResourceModel(ctx context.Context, state *SmartComputerGroupResourceModel, got *pro.SmartComputerGroupV3, stored []criteria.CriterionModel) diag.Diagnostics {
	if got == nil {
		return nil
	}
	assignSmartComputerGroupScalars(state, got)
	list, diags := criteria.CriteriaStateValue(ctx, stored, state.Criteria)
	state.Criteria = list
	return diags
}

// writtenSmartComputerGroupState is the state to record for a group that was
// created and then could not be read back.
//
// It has to hold no unknown value anywhere, because an unknown cannot be
// written to state, and the plan carries one for every Computed attribute
// nothing has filled in yet. Three can reach here, and all resolve to what the
// write itself sent: an unset description is the empty string Jamf Pro stores
// for a group without one, an unset criterion priority is the criterion's
// position in the list, which is what the shared builder emitted, and an unset
// criteria list is the empty one the write sent, recorded as null. The
// identifiers are already known — a create that got this far has both — and
// every other attribute is either configured or carries a schema default.
//
// recorded is the criteria the write sent, back in the form they were
// authored. A null or unknown criteria list stays null, and an authored empty
// list stays empty, because state disagreeing with the plan fails the apply a
// second time.
func writtenSmartComputerGroupState(ctx context.Context, plan SmartComputerGroupResourceModel, recorded []criteria.CriterionModel) (SmartComputerGroupResourceModel, diag.Diagnostics) {
	plan.Description = types.StringValue(descriptionForWrite(plan.Description))
	filled := make([]criteria.CriterionModel, len(recorded))
	copy(filled, recorded)
	for i := range filled {
		if filled[i].Priority.IsNull() || filled[i].Priority.IsUnknown() {
			filled[i].Priority = types.Int64Value(int64(i))
		}
	}
	list, diags := criteria.CriteriaStateValue(ctx, filled, plan.Criteria)
	plan.Criteria = list
	return plan, diags
}

// assignSmartComputerGroupDataSourceModel folds a group response into the
// singular data source model. The identifiers are the caller's, as above.
func assignSmartComputerGroupDataSourceModel(state *SmartComputerGroupDataSourceModel, got *pro.SmartComputerGroupV3) {
	if got == nil {
		return
	}
	state.Name = types.StringValue(got.Name)
	state.Description = types.StringValue(helpers.DerefString(got.Description))
	state.SiteID = progroups.SiteIDForState(got.SiteID)
	state.Criteria = criteria.FlattenComputerSmartGroupCriteria(got.Criteria)
}

// searchResultModel maps one search entry onto a plural data source result,
// taking the platform identifier from the map the caller resolved for the whole
// page. A group missing from that map reports a null platform_id, which costs
// nothing else and resolves on a later read.
func searchResultModel(item pro.SmartComputerGroupSearch, platformIDs map[string]string) SmartComputerGroupsDataSourceResultModel {
	siteID := item.SiteID
	return SmartComputerGroupsDataSourceResultModel{
		ID:          types.StringValue(item.ID),
		PlatformID:  progroups.PlatformIDValue(platformIDs, item.ID),
		Name:        types.StringValue(item.Name),
		Description: types.StringValue(item.Description),
		SiteID:      progroups.SiteIDForState(&siteID),
		MemberCount: types.Int64Value(int64(item.MembershipCount)),
	}
}

// smartComputerGroupReflectsPlan reports whether a group read back after an
// update carries the planned name, description, site and criteria, the settled
// test progroups.ReadBackAfterWrite needs to outlast Jamf Pro 11.32.0's
// one-write-behind read. It flattens into a copy of plan, so it compares
// exactly what Terraform will. written is the criteria the write sent, in wire
// form.
//
// A read holding fewer criteria than written never settles here, so the loop
// runs to its bound before missingCriteria reports the shortfall. It cannot
// settle early on a short count: on 11.32.0 the stale first read after an
// update that adds criteria is short in exactly the same way, and settling on
// it would report criteria Jamf Pro is about to store.
func smartComputerGroupReflectsPlan(plan SmartComputerGroupResourceModel, written []criteria.CriterionModel, got *pro.SmartComputerGroupV3) bool {
	if got == nil {
		return false
	}
	read := plan
	assignSmartComputerGroupScalars(&read, got)
	return progroups.PlannedValueReflected(plan.Name, read.Name) &&
		progroups.PlannedValueReflected(plan.Description, read.Description) &&
		progroups.PlannedValueReflected(plan.SiteID, read.SiteID) &&
		criteriaReflectPlan(written, criteria.FlattenComputerSmartGroupCriteria(got.Criteria))
}

// fallbackWriteReflectsPlan is smartComputerGroupReflectsPlan without the
// description, which the classic fallback write cannot carry: it reports
// whether that write is readable, so the description patch that follows it
// does not write back the group as it was before.
func fallbackWriteReflectsPlan(plan SmartComputerGroupResourceModel, written []criteria.CriterionModel, got *pro.SmartComputerGroupV3) bool {
	if got == nil {
		return false
	}
	read := plan
	assignSmartComputerGroupScalars(&read, got)
	return progroups.PlannedValueReflected(plan.Name, read.Name) &&
		progroups.PlannedValueReflected(plan.SiteID, read.SiteID) &&
		criteriaReflectPlan(written, criteria.FlattenComputerSmartGroupCriteria(got.Criteria))
}

// criteriaReflectPlan is PlannedValueReflected over every field of every
// criterion, so a planned Computed field that is still unknown, such as a
// priority Jamf Pro assigns, does not hold the read-back open.
func criteriaReflectPlan(planned, read []criteria.CriterionModel) bool {
	if len(planned) != len(read) {
		return false
	}
	for i := range planned {
		p, r := planned[i], read[i]
		if !progroups.PlannedValueReflected(p.Priority, r.Priority) ||
			!progroups.PlannedValueReflected(p.Name, r.Name) ||
			!progroups.PlannedValueReflected(p.SearchType, r.SearchType) ||
			!progroups.PlannedValueReflected(p.Value, r.Value) ||
			!progroups.PlannedValueReflected(p.AndOr, r.AndOr) ||
			!progroups.PlannedValueReflected(p.HasOpeningParenthesis, r.HasOpeningParenthesis) ||
			!progroups.PlannedValueReflected(p.HasClosingParenthesis, r.HasClosingParenthesis) {
			return false
		}
	}
	return true
}
