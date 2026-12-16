// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

//go:build acceptance

// The Azure Blob Storage counterparts of the S3 IPA source tests. They read the
// archive from the account and container named in
// JAMFPLATFORM_ACC_CLOUDSTORAGE_AZURE_ACCOUNT and _AZURE_CONTAINER with the
// ambient Microsoft Entra credential, and skip when either is unset or no
// archive is named. An Azure ETag changes on every write where an S3 ETag
// follows the content, so the replace step is where the stores differ.

package mobile_device_app_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/jamf/terraform-provider-jamfplatform/internal/testhelpers"
)

func mobileAppAzureConfig(providerBlock, name, source, extraGeneral string) string {
	return providerBlock + mobileAppIPAConfig(name, source, extraGeneral)
}

// TestAccResource_ProMobileApp_IPAAzureBlobSource covers the lifecycle for an azblob:// object:
// create reads it and records its ETag, a metadata change uploads nothing, and
// replacing the object uploads it again and records the new ETag.
func TestAccResource_ProMobileApp_IPAAzureBlobSource(t *testing.T) {
	testhelpers.AccPreCheck(t)
	fixture := testhelpers.RequireAzureBlobFixture(t)
	ipa := testhelpers.RequireClassicIPA(t)
	name := "tf-acc-pro-mobileapp-ipa-azure-" + testhelpers.RunSuffix()
	object := fixture.Put(t, ipa.Name, ipa.Bytes())
	provider := fixture.ProviderBlock("")
	record := &ipaRecord{}
	var firstMarker string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckMobileAppDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: mobileAppAzureConfig(provider, name, object.Source, "allow_user_to_delete = true"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr(mobileAppResourceAddr, "ipa_file_source_version", ipaETagMarker),
					resource.TestCheckResourceAttr(mobileAppResourceAddr, "ipa_file_sha256", "sha256:"+object.SHA256),
					resource.TestCheckResourceAttr(mobileAppResourceAddr, "general.name", name),
					checkIPAOnServer(t, ipa.Name, record),
					captureAttr(mobileAppResourceAddr, "ipa_file_source_version", &firstMarker),
				),
			},
			{
				Config: mobileAppAzureConfig(provider, name, object.Source, "allow_user_to_delete = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(mobileAppResourceAddr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkAttrIs(mobileAppResourceAddr, "ipa_file_source_version", &firstMarker, true),
					checkIconUnchanged(t, record),
				),
			},
			{
				PreConfig: func() { object = fixture.Put(t, ipa.Name, ipa.Variant(t, "tf-acc-replaced-"+testhelpers.RunSuffix())) },
				Config:    mobileAppAzureConfig(provider, name, object.Source, "allow_user_to_delete = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(mobileAppResourceAddr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr(mobileAppResourceAddr, "ipa_file_source_version", ipaETagMarker),
					checkAttrIs(mobileAppResourceAddr, "ipa_file_source_version", &firstMarker, false),
					resource.TestCheckResourceAttrWith(mobileAppResourceAddr, "ipa_file_sha256", func(got string) error {
						if got != "sha256:"+object.SHA256 {
							return fmt.Errorf("ipa_file_sha256 = %q, want the replaced object's digest sha256:%s", got, object.SHA256)
						}
						return nil
					}),
					checkIconChanged(t, record),
				),
			},
			{
				Config:   mobileAppAzureConfig(provider, name, object.Source, "allow_user_to_delete = false"),
				PlanOnly: true,
			},
		},
	})
}

// TestAccResource_ProMobileApp_IPAAzureBlobSourceMissingObject pins that an object that
// does not exist fails before the app record is made.
func TestAccResource_ProMobileApp_IPAAzureBlobSourceMissingObject(t *testing.T) {
	testhelpers.AccPreCheck(t)
	fixture := testhelpers.RequireAzureBlobFixture(t)
	ipa := testhelpers.RequireClassicIPA(t)
	name := "tf-acc-pro-mobileapp-ipa-azure-missing-" + testhelpers.RunSuffix()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             checkNoMobileAppNamed(t, name),
		Steps: []resource.TestStep{
			{
				Config:      mobileAppAzureConfig(fixture.ProviderBlock(""), name, fixture.Source("absent-"+ipa.Name), ""),
				ExpectError: regexp.MustCompile(`IPA file not found in cloud storage`),
			},
		},
	})
}
