// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package device_group

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/devicegroups"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
)

// importHydration reports whether this Read is the one Terraform issues after an
// import, with state holding the group identifier and nothing else. A null state
// value cannot answer that: the plugin framework writes the passthrough id into
// state before calling Read, so on the import path Read receives a populated
// object and `Raw.IsNull()` returns false. A null `name` does answer it, because
// the attribute is Required and every other path into Read sets it. Reading the
// wrong signal left `description` and `members` null after an import, unmanaged
// with no later plan to surface the gap, because the reconcile they pass through
// treats an unset prior value as a configuration that does not own the attribute
// (issue #372).
//
// The name Read passes here comes off the immutable request state, never off the
// model Read is assembling. `assignDeviceGroupModel` nulls `name` when the wire
// value is empty, so a signal taken from the model would answer differently
// depending on where in Read it was sampled, and the request state is the only
// source no later assignment can reach.
func importHydration(stateAbsent bool, name types.String) bool {
	return stateAbsent || name.IsNull()
}

// manageMembersOnRead reports whether a Read writes the group's membership to
// state. A configuration that declared `members` owns it. An import owns it only
// when the group has members: adopting an empty group would store `members = []`
// where creating the same group without the attribute stores null, so the import
// round-trip would report a difference over nothing. The criteria flatten holds
// to the same rule for a collection the group does not have.
func manageMembersOnRead(hydrating bool, prior types.Set, members []string) bool {
	if helpers.IsConfiguredValue(prior) {
		return true
	}
	return hydrating && len(members) > 0
}

// deviceGroupCriteriaModels decodes the resource's criteria list, returning nil
// for a null or unknown list: an omitted attribute on a create, or a group that
// has never had criteria.
func deviceGroupCriteriaModels(ctx context.Context, list types.List) ([]DeviceGroupCriteriaModel, diag.Diagnostics) {
	if list.IsNull() || list.IsUnknown() {
		return nil, nil
	}
	out := make([]DeviceGroupCriteriaModel, 0, len(list.Elements()))
	diags := list.ElementsAs(ctx, &out, false)
	return out, diags
}

// deviceGroupCriteriaListValue is the state value for criteria, keeping the
// spelling of "no criteria" target already holds.
//
// The read reports a group with no criteria the same way whether the
// configuration wrote `criteria = []` or omitted the attribute. A known target,
// empty or not, keeps an empty read as an empty list, so `criteria = []`
// converges; a null or unknown target keeps it null, so a static group and a
// smart group created without criteria read as they always have.
func deviceGroupCriteriaListValue(ctx context.Context, models []DeviceGroupCriteriaModel, target types.List) (types.List, diag.Diagnostics) {
	if len(models) == 0 {
		if target.IsNull() || target.IsUnknown() {
			return types.ListNull(deviceGroupCriterionObjectType), nil
		}
		return types.ListValueMust(deviceGroupCriterionObjectType, []attr.Value{}), nil
	}
	return types.ListValueFrom(ctx, deviceGroupCriterionObjectType, models)
}

// rewriteCriteria applies rewrite to the criteria in list and stores the result
// back, keeping the list's own spelling of "no criteria". It is how the restore
// and read-back passes, which work on slices, reach the list in the model.
func rewriteCriteria(ctx context.Context, list *types.List, rewrite func([]DeviceGroupCriteriaModel) []DeviceGroupCriteriaModel) diag.Diagnostics {
	models, diags := deviceGroupCriteriaModels(ctx, *list)
	if diags.HasError() {
		return diags
	}
	rewritten, listDiags := deviceGroupCriteriaListValue(ctx, rewrite(models), *list)
	diags.Append(listDiags...)
	if !diags.HasError() {
		*list = rewritten
	}
	return diags
}

// criteriaForWrite is the criteria a smart group write sends, as the pointer
// the request bodies take. wire is the planned criteria already resolved to the
// form Jamf stores.
//
// A null or unknown plan sends JSON null, which an update leaves alone and a
// create treats as no criteria (wire probe, 2026-11-30). The plan modifier
// carries stored criteria into the plan of a configuration that omits them, so
// a null plan reaches an update only for a group whose state holds none, and
// sending null there is the "omit keeps what Jamf holds" contract on the wire.
// A known list, `[]` included, sends exactly that list; `[]` is the clear, and
// before this the empty list was sent as null and cleared nothing.
func criteriaForWrite(planned types.List, wire []DeviceGroupCriteriaModel) *[]devicegroups.DeviceGroupCriteriaRepresentationV1 {
	if planned.IsNull() || planned.IsUnknown() {
		var none []devicegroups.DeviceGroupCriteriaRepresentationV1
		return &none
	}
	built := expandDeviceGroupCriteria(wire)
	return &built
}

// resolvePlannedCriteria turns a smart group's planned criteria into the body a
// create or an update sends, and returns the maps that restore the authored
// form after the read.
//
// The directory-service group values it resolves are written back into the
// plan's own list, as before the list became a types.List, so the read that
// follows reconciles against the resolved values. The list keeps its own
// spelling of "no criteria": null or unknown stays null, `[]` stays empty.
func (r *DeviceGroupResource) resolvePlannedCriteria(ctx context.Context, plan *DeviceGroupResourceModel) (*[]devicegroups.DeviceGroupCriteriaRepresentationV1, map[string]string, map[string]string, diag.Diagnostics) {
	planned, diags := deviceGroupCriteriaModels(ctx, plan.Criteria)
	if diags.HasError() {
		return nil, nil, nil, diags
	}
	ot := dsObjectType(plan.DeviceType.ValueString())
	resolved, authoredDSGroups, dsDiags := resolveDSGroupCriteria(ctx, r.proClient, ot, planned)
	diags.Append(dsDiags...)
	if diags.HasError() {
		return nil, nil, nil, diags
	}
	wire := criteriaForWrite(plan.Criteria, nil)
	var authoredGroupRefs map[string]string
	if !plan.Criteria.IsNull() && !plan.Criteria.IsUnknown() {
		resolvedList, listDiags := deviceGroupCriteriaListValue(ctx, resolved, plan.Criteria)
		diags.Append(listDiags...)
		if diags.HasError() {
			return nil, nil, nil, diags
		}
		plan.Criteria = resolvedList
		var wireCriteria []DeviceGroupCriteriaModel
		wireCriteria, authoredGroupRefs = resolveGroupRefWireIDs(ctx, r.groupRef, ot, resolved, r.groupRefWriteSendsID(ctx))
		wire = criteriaForWrite(plan.Criteria, wireCriteria)
	}
	return wire, authoredDSGroups, authoredGroupRefs, diags
}

// restoreAuthoredCriteria puts each resolved criterion value in model back in
// the form the configuration wrote, after the read that follows a write.
func restoreAuthoredCriteria(ctx context.Context, model *DeviceGroupResourceModel, authoredDSGroups, authoredGroupRefs map[string]string) diag.Diagnostics {
	return rewriteCriteria(ctx, &model.Criteria, func(read []DeviceGroupCriteriaModel) []DeviceGroupCriteriaModel {
		read = restoreAuthoredDSGroupCriteria(read, authoredDSGroups)
		return restoreAuthoredGroupRefCriteria(read, authoredGroupRefs, dsObjectType(model.DeviceType.ValueString()))
	})
}

// refreshDeviceGroupState retrieves the device group from the API and updates the Terraform state.
func (r *DeviceGroupResource) refreshDeviceGroupState(ctx context.Context, id string, model *DeviceGroupResourceModel, manageMembers bool, manageDescription bool, diags *diag.Diagnostics) bool {
	var grp *devicegroups.DeviceGroupReadRepresentationV1
	err := jamfplatform.PollUntil(ctx, deviceGroupCreateRetryDelay, func(pollCtx context.Context) (bool, error) {
		var err error
		grp, err = r.client.GetDeviceGroup(pollCtx, id)
		if err == nil {
			return true, nil
		}
		if !helpers.IsNotFoundError(err) {
			return false, err
		}

		tflog.Debug(pollCtx, "device group not yet available, retrying", map[string]any{
			"id": id,
		})
		return false, nil
	})
	if err != nil {
		diags.AddError("Error reading device group", helpers.APIErrorDetail(err))
		return false
	}

	var members []string
	if strings.EqualFold(grp.GroupType, devicegroups.GroupTypeV1Static) && manageMembers {
		var err error
		members, err = r.client.ListDeviceGroupMembers(ctx, grp.ID)
		if err != nil {
			diags.AddError("Error reading device group members", helpers.APIErrorDetail(err))
			return false
		}
	}

	diags.Append(assignDeviceGroupModel(ctx, model, grp, members, manageMembers, manageDescription)...)
	return !diags.HasError()
}

// validateDeviceGroupPlan checks that the plan is valid based on group type.
func validateDeviceGroupPlan(plan *DeviceGroupResourceModel) error {
	groupType := strings.ToLower(plan.GroupType.ValueString())

	switch groupType {
	case "smart":
		if helpers.IsConfiguredValue(plan.Members) {
			return fmt.Errorf("members cannot be set for smart groups")
		}
	case "static":
		if len(plan.Criteria.Elements()) > 0 {
			return fmt.Errorf("criteria cannot be set for static groups")
		}
		if plan.Members.IsUnknown() {
			return fmt.Errorf("members cannot be unknown when provided")
		}
	default:
		if groupType == "" {
			return fmt.Errorf("group_type must be provided")
		}
		return fmt.Errorf("unsupported group_type %q", groupType)
	}

	return nil
}

// diffStringSlices returns added/removed values between current and desired sets.
func diffStringSlices(current, desired []string) (added, removed []string) {
	currentSet := make(map[string]struct{}, len(current))
	for _, v := range current {
		currentSet[v] = struct{}{}
	}
	desiredSet := make(map[string]struct{}, len(desired))
	for _, v := range desired {
		desiredSet[v] = struct{}{}
		if _, ok := currentSet[v]; !ok {
			added = append(added, v)
		}
	}
	for _, v := range current {
		if _, ok := desiredSet[v]; !ok {
			removed = append(removed, v)
		}
	}
	slices.Sort(added)
	slices.Sort(removed)
	return
}
