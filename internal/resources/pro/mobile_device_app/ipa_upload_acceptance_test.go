// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

//go:build acceptance

// Every test here uploads an in-house app archive named by
// JAMFPLATFORM_ACC_CLASSIC_IPA_PATH and skips without one. Jamf Pro holds an
// IPA's file name unique across the tenant, so each test copies the archive
// under a name unique to the run. The upload overwrites name, version, bundle id
// and the app's icons with what is inside the archive, and creates a new icon
// every time, which is how these tests tell an upload from a metadata update
// without reading anything back from the archive.

package mobile_device_app_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/proclassic"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
	"github.com/jamf/terraform-provider-jamfplatform/internal/testhelpers"
)

func mobileAppIPAConfig(name, source, extraGeneral string) string {
	return fmt.Sprintf(`
		resource "jamfplatform_pro_mobile_device_app" "test" {
			ipa_file_source = %q
			general = {
				name = %q
				%s
			}
		}
	`, source, name, extraGeneral)
}

func mobileAppIPAConfigNameOmitted(source, extraGeneral string) string {
	return fmt.Sprintf(`
		resource "jamfplatform_pro_mobile_device_app" "test" {
			ipa_file_source = %q
			general = {
				%s
			}
		}
	`, source, extraGeneral)
}

type ipaRecord struct{ iconID string }

func intValue(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func mobileAppRecord(t *testing.T, s *terraform.State) (*proclassic.MobileDeviceApplication, error) {
	t.Helper()
	rs, ok := s.RootModule().Resources[mobileAppResourceAddr]
	if !ok {
		return nil, fmt.Errorf("%s not in state", mobileAppResourceAddr)
	}
	return proclassic.New(testhelpers.NewAcceptanceClient(t)).GetMobileDeviceApplicationByID(context.Background(), rs.Primary.ID)
}

func checkIPAOnServer(t *testing.T, fileName string, record *ipaRecord) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		got, err := mobileAppRecord(t, s)
		if err != nil {
			return err
		}
		if got.General == nil || got.General.Ipa == nil || helpers.DerefString(got.General.Ipa.Name) != fileName {
			return fmt.Errorf("the app reports its IPA as %v, want %q", got.General, fileName)
		}
		if record != nil && got.General.Icon != nil {
			record.iconID = fmt.Sprint(intValue(got.General.Icon.ID))
		}
		return nil
	}
}

func checkNameMatchesServer(t *testing.T) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		got, err := mobileAppRecord(t, s)
		if err != nil {
			return err
		}
		rs := s.RootModule().Resources[mobileAppResourceAddr]
		if got.General == nil || got.General.Name == nil {
			return fmt.Errorf("the app reports no name")
		}
		if state := rs.Primary.Attributes["general.name"]; state == "" || state != *got.General.Name {
			return fmt.Errorf("general.name in state is %q, the app is named %q", state, *got.General.Name)
		}
		return nil
	}
}

func checkIconUnchanged(t *testing.T, record *ipaRecord) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		got, err := mobileAppRecord(t, s)
		if err != nil {
			return err
		}
		if got.General == nil || got.General.Icon == nil {
			return fmt.Errorf("the app reports no icon")
		}
		if now := fmt.Sprint(intValue(got.General.Icon.ID)); now != record.iconID {
			return fmt.Errorf("icon id changed from %s to %s: the file was uploaded again", record.iconID, now)
		}
		return nil
	}
}

func checkIconChanged(t *testing.T, record *ipaRecord) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		got, err := mobileAppRecord(t, s)
		if err != nil {
			return err
		}
		if got.General == nil || got.General.Icon == nil {
			return fmt.Errorf("the app reports no icon")
		}
		if now := fmt.Sprint(intValue(got.General.Icon.ID)); now == record.iconID {
			return fmt.Errorf("icon id is still %s: the replaced file was not uploaded", now)
		}
		return nil
	}
}

// TestAccResource_ProMobileApp_IPAUpload covers the upload lifecycle: create
// uploads and takes version and bundle id from the archive, a metadata change
// does not upload again, and replacing the file at the same path does.
func TestAccResource_ProMobileApp_IPAUpload(t *testing.T) {
	testhelpers.AccPreCheck(t)
	ipa := testhelpers.RequireClassicIPA(t)
	name := "tf-acc-pro-mobileapp-ipa-" + testhelpers.RunSuffix()
	record := &ipaRecord{}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckMobileAppDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: mobileAppIPAConfig(name, ipa.Path, "allow_user_to_delete = true"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(mobileAppResourceAddr, "general.name", name),
					resource.TestMatchResourceAttr(mobileAppResourceAddr, "general.version", regexp.MustCompile(`.+`)),
					resource.TestMatchResourceAttr(mobileAppResourceAddr, "general.bundle_id", regexp.MustCompile(`^[^ ]+\.[^ ]+$`)),
					resource.TestMatchResourceAttr(mobileAppResourceAddr, "ipa_file_sha256", regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)),
					resource.TestCheckResourceAttrWith(mobileAppResourceAddr, "general.bundle_id", func(v string) error {
						if v == "pending.ipa.upload" {
							return fmt.Errorf("bundle_id is still the create placeholder")
						}
						return nil
					}),
					checkIPAOnServer(t, ipa.Name, record),
				),
			},
			{
				Config:   mobileAppIPAConfig(name, ipa.Path, "allow_user_to_delete = true"),
				PlanOnly: true,
			},
			{
				Config: mobileAppIPAConfig(name, ipa.Path, "allow_user_to_delete = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(mobileAppResourceAddr, plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue(mobileAppResourceAddr, tfjsonpath.New("ipa_file_sha256"), knownvalue.StringRegexp(regexp.MustCompile(`^sha256:[0-9a-f]{64}$`))),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(mobileAppResourceAddr, "general.allow_user_to_delete", "false"),
					checkIconUnchanged(t, record),
				),
			},
			{
				PreConfig: func() { ipa.Rewrite(t, "tf-acc-replaced-"+testhelpers.RunSuffix()) },
				Config:    mobileAppIPAConfig(name, ipa.Path, "allow_user_to_delete = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(mobileAppResourceAddr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(mobileAppResourceAddr, "general.name", name),
					checkIPAOnServer(t, ipa.Name, nil),
					checkIconChanged(t, record),
				),
			},
			{
				Config:   mobileAppIPAConfig(name, ipa.Path, "allow_user_to_delete = false"),
				PlanOnly: true,
			},
			{
				ResourceName:      mobileAppResourceAddr,
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{
					"ipa_file_source",
					"ipa_file_source_checksum",
					"ipa_file_sha256",
					"ipa_file_source_version",
					"timeouts",
					"scope",
					"self_service",
					"vpp",
					"app_configuration",
				},
			},
		},
	})
}

// TestAccResource_ProMobileApp_IPAUploadNameFromIPA covers an app whose name
// configuration leaves to the archive: create takes the name Jamf Pro derives,
// a re-plan is clean, a metadata change keeps the name and uploads nothing, and
// replacing the file uploads it again without the name drifting or the apply
// being refused for a changed value.
func TestAccResource_ProMobileApp_IPAUploadNameFromIPA(t *testing.T) {
	testhelpers.AccPreCheck(t)
	ipa := testhelpers.RequireClassicIPA(t)
	record := &ipaRecord{}
	var firstName string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckMobileAppDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: mobileAppIPAConfigNameOmitted(ipa.Path, "allow_user_to_delete = true"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr(mobileAppResourceAddr, "general.name", regexp.MustCompile(`.+`)),
					checkNameMatchesServer(t),
					checkIPAOnServer(t, ipa.Name, record),
					captureAttr(mobileAppResourceAddr, "general.name", &firstName),
				),
			},
			{
				Config:   mobileAppIPAConfigNameOmitted(ipa.Path, "allow_user_to_delete = true"),
				PlanOnly: true,
			},
			{
				Config: mobileAppIPAConfigNameOmitted(ipa.Path, "allow_user_to_delete = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(mobileAppResourceAddr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkAttrIs(mobileAppResourceAddr, "general.name", &firstName, true),
					checkNameMatchesServer(t),
					checkIconUnchanged(t, record),
				),
			},
			{
				PreConfig: func() { ipa.Rewrite(t, "tf-acc-replaced-"+testhelpers.RunSuffix()) },
				Config:    mobileAppIPAConfigNameOmitted(ipa.Path, "allow_user_to_delete = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(mobileAppResourceAddr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkAttrIs(mobileAppResourceAddr, "general.name", &firstName, true),
					checkNameMatchesServer(t),
					checkIPAOnServer(t, ipa.Name, nil),
					checkIconChanged(t, record),
				),
			},
			{
				Config:   mobileAppIPAConfigNameOmitted(ipa.Path, "allow_user_to_delete = false"),
				PlanOnly: true,
			},
		},
	})
}

// TestAccResource_ProMobileApp_IPAChecksumMismatch pins that a checksum that
// does not match the file fails before anything is created.
func TestAccResource_ProMobileApp_IPAChecksumMismatch(t *testing.T) {
	testhelpers.AccPreCheck(t)
	ipa := testhelpers.RequireClassicIPA(t)
	name := "tf-acc-pro-mobileapp-ipa-sum-" + testhelpers.RunSuffix()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             checkNoMobileAppNamed(t, name),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
					resource "jamfplatform_pro_mobile_device_app" "test" {
						ipa_file_source          = %q
						ipa_file_source_checksum = %q
						general = {
							name = %q
						}
					}
				`, ipa.Path, strings.Repeat("0", 64), name),
				ExpectError: regexp.MustCompile(`did not match the\s+file`),
			},
		},
	})
}

// TestAccResource_ProMobileApp_IPAFileNameClash pins the tenant-wide uniqueness
// of an IPA's file name: a second app uploading the same name is refused with a
// named error, and no record is left behind for it.
func TestAccResource_ProMobileApp_IPAFileNameClash(t *testing.T) {
	testhelpers.AccPreCheck(t)
	ipa := testhelpers.RequireClassicIPA(t)
	suffix := testhelpers.RunSuffix()
	first := "tf-acc-pro-mobileapp-ipa-first-" + suffix
	second := "tf-acc-pro-mobileapp-ipa-second-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			testAccCheckMobileAppDestroy(t),
			checkNoMobileAppNamed(t, second),
		),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
					resource "jamfplatform_pro_mobile_device_app" "test" {
						ipa_file_source = %[1]q
						general = {
							name = %[2]q
						}
					}
					resource "jamfplatform_pro_mobile_device_app" "clash" {
						depends_on      = [jamfplatform_pro_mobile_device_app.test]
						ipa_file_source = %[1]q
						general = {
							name = %[3]q
						}
					}
				`, ipa.Path, first, second),
				ExpectError: regexp.MustCompile(`IPA file name already in use`),
			},
		},
	})
}

func checkNoMobileAppNamed(t *testing.T, name string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		apps, err := proclassic.New(testhelpers.NewAcceptanceClient(t)).ListMobileDeviceApplications(context.Background())
		if err != nil {
			return fmt.Errorf("listing mobile device apps: %w", err)
		}
		if apps != nil {
			for _, app := range apps.MobileDeviceApplications {
				if helpers.DerefString(app.Name) == name {
					return fmt.Errorf("app %q was left behind by a create that failed", name)
				}
			}
		}
		return nil
	}
}
