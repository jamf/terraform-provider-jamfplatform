// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package device_group

import (
	"cmp"
	"slices"
	"strings"

	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/devicegroups"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
)

// expandDeviceGroupCriteria converts Terraform models into API representations.
//
// The result is never nil, an empty slice for empty input, because the caller
// sends it only for a known criteria list and an empty array is the clear: a nil
// slice behind the body's pointer marshals as JSON null, which the update treats
// as "leave the criteria alone". criteriaForWrite decides which of the two a
// write sends.
func expandDeviceGroupCriteria(criteria []DeviceGroupCriteriaModel) []devicegroups.DeviceGroupCriteriaRepresentationV1 {
	result := make([]devicegroups.DeviceGroupCriteriaRepresentationV1, 0, len(criteria))
	for idx, c := range criteria {
		if !helpers.IsConfiguredValue(c.AttributeName) {
			continue
		}

		operator := ""
		if helpers.IsConfiguredValue(c.Operator) {
			operator = strings.ToUpper(c.Operator.ValueString())
		}

		attributeValue := ""
		if helpers.IsConfiguredValue(c.AttributeValue) {
			attributeValue = c.AttributeValue.ValueString()
		}

		joinType := ""
		if helpers.IsConfiguredValue(c.JoinType) {
			joinType = strings.ToUpper(c.JoinType.ValueString())
		}

		crit := devicegroups.DeviceGroupCriteriaRepresentationV1{
			AttributeName:         c.AttributeName.ValueString(),
			Operator:              operator,
			AttributeValue:        attributeValue,
			JoinType:              joinType,
			HasOpeningParenthesis: helpers.OptionalBoolPointer(c.HasOpeningParenthesis),
			HasClosingParenthesis: helpers.OptionalBoolPointer(c.HasClosingParenthesis),
		}
		if helpers.IsConfiguredValue(c.Order) {
			crit.Order = int(c.Order.ValueInt64())
		} else {
			crit.Order = idx
		}
		result = append(result, crit)
	}
	slices.SortStableFunc(result, func(a, b devicegroups.DeviceGroupCriteriaRepresentationV1) int {
		return cmp.Compare(a.Order, b.Order)
	})
	return result
}
