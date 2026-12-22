// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

//go:build acceptance

// Every test here reads the in-house app archive from the bucket named in
// JAMFPLATFORM_ACC_CLOUDSTORAGE_S3_BUCKET, with the AWS default credential
// chain, and skips when no bucket or no archive is named. The object is the
// archive from JAMFPLATFORM_ACC_CLASSIC_IPA_PATH written under a name unique to
// the run, which becomes the app's IPA file name.

package mobile_device_app_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/jamf/terraform-provider-jamfplatform/internal/testhelpers"
)

var ipaETagMarker = regexp.MustCompile(`^etag:.+`)

func mobileAppS3Config(providerBlock, name, source, extraGeneral string) string {
	return providerBlock + mobileAppIPAConfig(name, source, extraGeneral)
}

// TestAccResource_ProMobileApp_IPAS3Source covers the lifecycle for an S3 object:
// create reads it and records its ETag, a metadata change uploads nothing, and
// replacing the object uploads it again and records the new ETag.
func TestAccResource_ProMobileApp_IPAS3Source(t *testing.T) {
	testhelpers.AccPreCheck(t)
	fixture := testhelpers.RequireCloudStorageFixture(t)
	ipa := testhelpers.RequireClassicIPA(t)
	name := "tf-acc-pro-mobileapp-ipa-s3-" + testhelpers.RunSuffix()
	object := fixture.Put(t, ipa.Name, ipa.Bytes())
	provider := fixture.ProviderBlock("")
	record := &ipaRecord{}
	var firstMarker string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckMobileAppDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: mobileAppS3Config(provider, name, object.Source, "allow_user_to_delete = true"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr(mobileAppResourceAddr, "ipa_file_source_version", ipaETagMarker),
					resource.TestCheckResourceAttr(mobileAppResourceAddr, "ipa_file_sha256", "sha256:"+object.SHA256),
					resource.TestCheckResourceAttr(mobileAppResourceAddr, "general.name", name),
					checkIPAOnServer(t, ipa.Name, record),
					captureAttr(mobileAppResourceAddr, "ipa_file_source_version", &firstMarker),
				),
			},
			{
				Config: mobileAppS3Config(provider, name, object.Source, "allow_user_to_delete = false"),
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
				Config:    mobileAppS3Config(provider, name, object.Source, "allow_user_to_delete = false"),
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
				Config:   mobileAppS3Config(provider, name, object.Source, "allow_user_to_delete = false"),
				PlanOnly: true,
			},
		},
	})
}

// TestAccResource_ProMobileApp_IPAS3SourceMissingObject pins that an object that
// does not exist fails before the app record is made.
func TestAccResource_ProMobileApp_IPAS3SourceMissingObject(t *testing.T) {
	testhelpers.AccPreCheck(t)
	fixture := testhelpers.RequireCloudStorageFixture(t)
	ipa := testhelpers.RequireClassicIPA(t)
	name := "tf-acc-pro-mobileapp-ipa-s3-missing-" + testhelpers.RunSuffix()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             checkNoMobileAppNamed(t, name),
		Steps: []resource.TestStep{
			{
				Config:      mobileAppS3Config(fixture.ProviderBlock(""), name, fixture.Source("absent-"+ipa.Name), ""),
				ExpectError: regexp.MustCompile(`IPA file not found in cloud storage`),
			},
		},
	})
}

func captureAttr(addr, attr string, into *string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[addr]
		if !ok {
			return fmt.Errorf("%s not in state", addr)
		}
		*into = rs.Primary.Attributes[attr]
		return nil
	}
}

func checkAttrIs(addr, attr string, want *string, equal bool) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[addr]
		if !ok {
			return fmt.Errorf("%s not in state", addr)
		}
		got := rs.Primary.Attributes[attr]
		if (got == *want) != equal {
			return fmt.Errorf("%s = %q; equal to %q is %v, want %v", attr, got, *want, got == *want, equal)
		}
		return nil
	}
}
