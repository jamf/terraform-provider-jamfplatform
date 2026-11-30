// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package advanced_volume_purchasing_content_search

import (
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// advancedVolumePurchasingContentSearchTimeoutAttributeTypes defines the timeout attribute
// types for the advanced volume purchasing content search resource operations.
var advancedVolumePurchasingContentSearchTimeoutAttributeTypes = map[string]attr.Type{
	"create": types.StringType,
	"read":   types.StringType,
	"update": types.StringType,
	"delete": types.StringType,
}

// noSiteID is the Jamf Pro sentinel for "no site assignment". The Pro /v1
// advanced-search payload returns `siteId: "-1"` when no site is set. Every
// write sends a site_id, because the PUT is a full replace; a create that
// omits site_id sends this.
const noSiteID = "-1"
