// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package device_group

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/devicegroups"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
)

// assignDeviceGroupModel maps API representation to Terraform model, respecting managed fields.
//
// The criteria the read reports always reach state, so an import hydrates them
// and the plan modifier can carry them into the plan of a configuration that
// omits the attribute (issue #603). model's own criteria list, before this
// call, decides two things: each element's reconcile, and whether an empty read
// is recorded as `[]` or null (deviceGroupCriteriaListValue).
func assignDeviceGroupModel(ctx context.Context, model *DeviceGroupResourceModel, grp *devicegroups.DeviceGroupReadRepresentationV1, members []string, manageMembers bool, manageDescription bool) diag.Diagnostics {
	var diags diag.Diagnostics

	prevDescription := model.Description
	prevCriteriaList := model.Criteria
	prevCriteria, prevDiags := deviceGroupCriteriaModels(ctx, prevCriteriaList)
	diags.Append(prevDiags...)
	if diags.HasError() {
		return diags
	}
	model.ID = types.StringValue(grp.ID)
	if grp.Name == "" {
		model.Name = types.StringNull()
	} else {
		model.Name = types.StringValue(grp.Name)
	}
	if manageDescription {
		model.Description = helpers.ReconcileOptionalString(grp.Description, prevDescription)
	} else {
		model.Description = types.StringNull()
	}
	if grp.DeviceType == "" {
		model.DeviceType = types.StringNull()
	} else {
		model.DeviceType = types.StringValue(strings.ToLower(grp.DeviceType))
	}

	if grp.GroupType == "" {
		model.GroupType = types.StringNull()
	} else {
		model.GroupType = types.StringValue(strings.ToLower(grp.GroupType))
	}
	model.MemberCount = types.Int64Value(int64(grp.MemberCount))
	var criteria []devicegroups.DeviceGroupCriteriaRepresentationV1
	if grp.Criteria != nil {
		criteria = *grp.Criteria
	}
	criteriaList, criteriaDiags := deviceGroupCriteriaListValue(ctx, flattenDeviceGroupCriteria(criteria, prevCriteria), prevCriteriaList)
	diags.Append(criteriaDiags...)
	if diags.HasError() {
		return diags
	}
	model.Criteria = criteriaList

	if strings.EqualFold(grp.GroupType, devicegroups.GroupTypeV1Static) {
		if manageMembers {
			memberValues := members
			if memberValues == nil {
				memberValues = []string{}
			}
			set, setDiags := types.SetValueFrom(ctx, types.StringType, memberValues)
			diags.Append(setDiags...)
			if !diags.HasError() {
				model.Members = set
			}
		} else {
			model.Members = types.SetNull(types.StringType)
		}
	} else {
		model.Members = types.SetNull(types.StringType)
	}

	return diags
}

// flattenDeviceGroupCriteria converts API criteria into Terraform models.
func flattenDeviceGroupCriteria(criteria []devicegroups.DeviceGroupCriteriaRepresentationV1, current []DeviceGroupCriteriaModel) []DeviceGroupCriteriaModel {
	if len(criteria) == 0 {
		if current == nil {
			return nil
		}
		return []DeviceGroupCriteriaModel{}
	}
	result := make([]DeviceGroupCriteriaModel, len(criteria))
	stateAware := current != nil
	for i, c := range criteria {
		var prev DeviceGroupCriteriaModel
		if i < len(current) {
			prev = current[i]
		}

		attributeName := types.StringNull()
		if c.AttributeName != "" {
			attributeName = types.StringValue(c.AttributeName)
		}

		operator := types.StringNull()
		if c.Operator != "" {
			operator = types.StringValue(strings.ToLower(c.Operator))
		}

		joinType := types.StringNull()
		if c.JoinType != "" {
			joinType = types.StringValue(strings.ToLower(c.JoinType))
		}

		var order types.Int64
		if stateAware {
			order = helpers.ReconcileOptionalInt(c.Order, prev.Order)
		} else {
			order = types.Int64Value(int64(c.Order))
		}

		var attributeValue types.String
		if stateAware {
			attributeValue = helpers.ReconcileOptionalString(c.AttributeValue, prev.AttributeValue)
		} else {
			attributeValue = types.StringValue(c.AttributeValue)
		}

		result[i] = DeviceGroupCriteriaModel{
			Order:                 order,
			AttributeName:         attributeName,
			Operator:              operator,
			AttributeValue:        attributeValue,
			JoinType:              joinType,
			HasOpeningParenthesis: helpers.ReconcileOrAdoptBoolPointer(c.HasOpeningParenthesis, prev.HasOpeningParenthesis, !stateAware),
			HasClosingParenthesis: helpers.ReconcileOrAdoptBoolPointer(c.HasClosingParenthesis, prev.HasClosingParenthesis, !stateAware),
		}
	}
	return result
}
