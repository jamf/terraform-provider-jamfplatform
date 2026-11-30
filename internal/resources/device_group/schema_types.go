// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package device_group

import (
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// deviceGroupTimeoutAttributeTypes defines the timeout attribute types for device group resource operations.
var deviceGroupTimeoutAttributeTypes = map[string]attr.Type{
	"create": types.StringType,
	"read":   types.StringType,
	"update": types.StringType,
	"delete": types.StringType,
}

// deviceGroupCriterionAttributeTypes is the attribute type map of one element of
// the resource's criteria list, matching DeviceGroupCriteriaModel.
var deviceGroupCriterionAttributeTypes = map[string]attr.Type{
	"order":                   types.Int64Type,
	"criteria":                types.StringType,
	"operator":                types.StringType,
	"value":                   types.StringType,
	"and_or":                  types.StringType,
	"has_opening_parenthesis": types.BoolType,
	"has_closing_parenthesis": types.BoolType,
}

// deviceGroupCriterionObjectType is the element type of the resource's criteria
// list.
var deviceGroupCriterionObjectType = types.ObjectType{AttrTypes: deviceGroupCriterionAttributeTypes}
