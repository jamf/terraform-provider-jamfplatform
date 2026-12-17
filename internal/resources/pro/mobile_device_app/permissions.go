// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package mobile_device_app

import (
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/proclassic"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/ldapgroups"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/permissions"
)

// resourceRegistry merges the Pro and ProClassic privilege registries, because
// the resource's IPA upload spans both: the upload is a ProClassic endpoint and
// the wait for publication reads the Pro cloud distribution point. The two
// registries carry none of the resource's methods in common, and
// TestResourceRegistryMergeIsDisjoint pins that. Only the resource renders from
// it; the data source and the list resource stay on the ProClassic registry.
var resourceRegistry = permissions.Merge(pro.Privileges, proclassic.Privileges)

// resourceSDKMethods lists the SDK methods the mobile device app
// resource's CRUD path calls. It mirrors the "SDK endpoints used" block in
// crud.go and drives the "Required Jamf permissions" table appended to the
// resource MarkdownDescription. permissions_test.go asserts this list stays in
// sync with the actual client.<Method> calls in crud.go and with the SDK
// privilege registry.
var resourceSDKMethods = []string{
	"CreateMobileDeviceApplicationByID",
	"GetMobileDeviceApplicationByID",
	"UpdateMobileDeviceApplicationByID",
	"DeleteMobileDeviceApplicationByID",
	"ListMobileDeviceApplications",
	"UploadFileByResourceIDTypeID",
	"GetCloudDistributionPointV1",
	"ListCloudDistributionPointFilesV1",
	"RefreshCloudDistributionPointInventoryV1",
}

// resourcePrivileges is the rendered "Required Jamf permissions" Markdown
// section for the mobile device app resource, appended to its
// MarkdownDescription.
var resourcePrivileges = permissions.SectionWith(resourceRegistry, resourceSDKMethods, ldapgroups.Permissions)

// dataSourceSDKMethods lists the ProClassic SDK methods the mobile device app
// data source calls (lookup by ID or by exact name).
var dataSourceSDKMethods = []string{
	"GetMobileDeviceApplicationByID",
	"GetMobileDeviceApplicationByName",
}

// dataSourcePrivileges is the rendered "Required Jamf permissions" Markdown
// section for the mobile device app data source.
var dataSourcePrivileges = permissions.Section(proclassic.Privileges, dataSourceSDKMethods...)

// listResourceSDKMethods lists the ProClassic SDK methods the mobile device app
// list resource calls: the list fetch plus the per-item hydration GET issued
// when IncludeResource is requested (config generation).
var listResourceSDKMethods = []string{
	"ListMobileDeviceApplications",
	"GetMobileDeviceApplicationByID",
}

// listResourcePrivileges is the rendered "Required Jamf permissions" Markdown
// section for the mobile device app list resource.
var listResourcePrivileges = permissions.Section(proclassic.Privileges, listResourceSDKMethods...)
