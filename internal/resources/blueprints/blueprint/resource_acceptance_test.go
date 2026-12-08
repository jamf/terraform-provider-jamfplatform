// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

//go:build acceptance

package blueprint_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform"
	aigovSDK "github.com/jamf/jamfplatform-go-sdk/jamfplatform/aigovernance"
	bpSDK "github.com/jamf/jamfplatform-go-sdk/jamfplatform/blueprints"
	dgSDK "github.com/jamf/jamfplatform-go-sdk/jamfplatform/devicegroups"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
	"github.com/jamf/terraform-provider-jamfplatform/internal/testhelpers"
)

// testBlueprintConfig returns a helper that builds a blueprint config referencing a smart group.
func testBlueprintConfig(groupConfig string, blueprintBlock string) string {
	return groupConfig + "\n" + blueprintBlock
}

// smartGroupHCL returns HCL for a smart group with a unique name derived from the test suffix
// and the run-wide suffix.
func smartGroupHCL(testSuffix string) string {
	return fmt.Sprintf(`
resource "jamfplatform_device_group" "scope" {
	name        = "tf-acc-bp-scope-%s-%s"
	group_type  = "smart"
	device_type = "computer"
	criteria = [{
		criteria = "Serial Number"
		operator = "like"
		value    = ""
	}]
}
`, testSuffix, testhelpers.RunSuffix())
}

// testAccCheckBlueprintResourcesDestroy verifies that blueprints and device groups
// created during the test have been destroyed.
func testAccCheckBlueprintResourcesDestroy(t *testing.T) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		c := testhelpers.NewAcceptanceClient(t)
		bpClient := bpSDK.New(c)
		dgClient := dgSDK.New(c)
		aiClient := aigovSDK.New(c)
		ctx := context.Background()

		for _, rs := range s.RootModule().Resources {
			switch rs.Type {
			case "jamfplatform_blueprints_blueprint":
				_, err := bpClient.GetBlueprint(ctx, rs.Primary.ID)
				if err == nil {
					return fmt.Errorf("blueprint %s still exists after destroy", rs.Primary.ID)
				}
				if !helpers.IsNotFoundError(err) {
					return fmt.Errorf("error checking blueprint %s: %s", rs.Primary.ID, err)
				}
			case "jamfplatform_ai_governance_policy":
				_, err := aiClient.GetPolicy(ctx, rs.Primary.ID)
				if err == nil {
					return fmt.Errorf("AI policy %s still exists after destroy", rs.Primary.ID)
				}
				if apiErr := jamfplatform.AsAPIError(err); apiErr == nil || !apiErr.HasStatus(404) {
					return fmt.Errorf("error checking AI policy %s: %s", rs.Primary.ID, err)
				}
			case "jamfplatform_device_group":
				deadline := time.Now().Add(60 * time.Second)
				for time.Now().Before(deadline) {
					_, err := dgClient.GetDeviceGroup(ctx, rs.Primary.ID)
					if err != nil {
						if helpers.IsNotFoundError(err) {
							break
						}
						return fmt.Errorf("error checking device group %s: %s", rs.Primary.ID, err)
					}
					time.Sleep(2 * time.Second)
				}
			}
		}
		return nil
	}
}

func TestAccResource_Blueprint_CreateAndUpdate(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-create-update-blueprint-" + suffix
	nameRenamed := "tf-acc-create-update-blueprint-renamed-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: testBlueprintConfig(smartGroupHCL("update"), fmt.Sprintf(`
					resource "jamfplatform_blueprints_blueprint" "test_update" {
						name          = %q
						description   = "Acceptance test — safe to delete"
						deployed      = false
						device_groups = [jamfplatform_device_group.scope.id]

						component_blocks = [
							{
								name = "Passcode Policy"
								passcode_policy = {
									require_passcode = true
									minimum_length   = 6
								}
							},
						]
					}
				`, name)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("jamfplatform_blueprints_blueprint.test_update", "id"),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_update", "name", name),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_update", "deployed", "false"),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_update", "component_blocks.#", "1"),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_update", "component_blocks.0.name", "Passcode Policy"),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_update", "component_blocks.0.passcode_policy.minimum_length", "6"),
				),
			},
			{
				Config: testBlueprintConfig(smartGroupHCL("update"), fmt.Sprintf(`
					resource "jamfplatform_blueprints_blueprint" "test_update" {
						name          = %q
						description   = "Updated description"
						deployed      = false
						device_groups = [jamfplatform_device_group.scope.id]

						component_blocks = [
							{
								name = "Passcode Policy"
								passcode_policy = {
									require_passcode = true
									minimum_length   = 8
								}
							},
						]
					}
				`, nameRenamed)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_update", "name", nameRenamed),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_update", "description", "Updated description"),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_update", "component_blocks.0.passcode_policy.minimum_length", "8"),
				),
			},
		},
	})
}

// checkActivationConditionsContainGroupID verifies the first block's activation_conditions
// expression embeds the managed device group's ID verbatim, proving Terraform interpolation of a
// device-group reference round-trips through the API.
func checkActivationConditionsContainGroupID(blueprintRes, groupRes string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		group, ok := s.RootModule().Resources[groupRes]
		if !ok {
			return fmt.Errorf("device group resource %q not found in state", groupRes)
		}
		blueprint, ok := s.RootModule().Resources[blueprintRes]
		if !ok {
			return fmt.Errorf("blueprint resource %q not found in state", blueprintRes)
		}
		groupID := group.Primary.ID
		conditions := blueprint.Primary.Attributes["component_blocks.0.activation_conditions"]
		if !strings.Contains(conditions, groupID) {
			return fmt.Errorf("component_blocks.0.activation_conditions %q does not contain device group id %q", conditions, groupID)
		}
		return nil
	}
}

func TestAccResource_Blueprint_ActivationConditions(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-activation-conditions-" + suffix
	res := "jamfplatform_blueprints_blueprint.test_activation"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			// Step 1: a block's activation_conditions references the managed device group by id via
			// Terraform interpolation; the resolved expression must round-trip with the group's UUID
			// embedded verbatim.
			{
				Config: testBlueprintConfig(smartGroupHCL("activation"), fmt.Sprintf(`
					resource "jamfplatform_blueprints_blueprint" "test_activation" {
						name          = %q
						description   = "Acceptance test — safe to delete"
						deployed      = false
						device_groups = [jamfplatform_device_group.scope.id]

						component_blocks = [
							{
								name                  = "Shared iPad Software Updates"
								activation_conditions = "ANY @property(jamf.device.groups) IN {'${jamfplatform_device_group.scope.id}'} AND @status(device.model.family) == 'iPad'"
								software_update = {
									ignore_major_versions = true
									deployment_time       = "02:00"
									enforce_after_days    = 7
								}
							},
						]
					}
				`, name)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(res, "id"),
					resource.TestMatchResourceAttr(
						res,
						"component_blocks.0.activation_conditions",
						regexp.MustCompile(`^ANY @property\(jamf\.device\.groups\) IN \{'[0-9a-fA-F-]{36}'\} AND @status\(device\.model\.family\) == 'iPad'$`),
					),
					checkActivationConditionsContainGroupID(res, "jamfplatform_device_group.scope"),
				),
			},
			// Step 2: replace with a static expression; verifies the update path round-trips the
			// value byte-for-byte (no server-side normalization).
			{
				Config: testBlueprintConfig(smartGroupHCL("activation"), fmt.Sprintf(`
					resource "jamfplatform_blueprints_blueprint" "test_activation" {
						name          = %q
						description   = "Acceptance test — safe to delete"
						deployed      = false
						device_groups = [jamfplatform_device_group.scope.id]

						component_blocks = [
							{
								name                  = "Shared iPad Software Updates"
								activation_conditions = "@status(device.model.family) == 'iPad'"
								software_update = {
									ignore_major_versions = true
									deployment_time       = "02:00"
									enforce_after_days    = 7
								}
							},
						]
					}
				`, name)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "component_blocks.0.activation_conditions", "@status(device.model.family) == 'iPad'"),
				),
			},
			// Step 3: drop the block's activation_conditions entirely; it must clear back to null.
			{
				Config: testBlueprintConfig(smartGroupHCL("activation"), fmt.Sprintf(`
					resource "jamfplatform_blueprints_blueprint" "test_activation" {
						name          = %q
						description   = "Acceptance test — safe to delete"
						deployed      = false
						device_groups = [jamfplatform_device_group.scope.id]

						component_blocks = [
							{
								name = "Shared iPad Software Updates"
								software_update = {
									ignore_major_versions = true
									deployment_time       = "02:00"
									enforce_after_days    = 7
								}
							},
						]
					}
				`, name)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(res, "component_blocks.0.activation_conditions"),
				),
			},
		},
	})
}

func TestAccResource_Blueprint_PasscodePolicy(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-passcode-policy-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: testBlueprintConfig(smartGroupHCL("passcode"), fmt.Sprintf(`
					resource "jamfplatform_blueprints_blueprint" "test_passcode" {
						name          = %q
						description   = "Acceptance test — safe to delete"
						deployed      = false
						device_groups = [jamfplatform_device_group.scope.id]

						component_blocks = [
							{
								name = "Passcode Policy"
								passcode_policy = {
									require_passcode              = true
									minimum_length                = 8
									maximum_failed_attempts       = 5
									maximum_inactivity_in_minutes = 10
								}
							},
						]
					}
				`, name)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("jamfplatform_blueprints_blueprint.test_passcode", "id"),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_passcode", "name", name),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_passcode", "component_blocks.0.passcode_policy.minimum_length", "8"),
				),
			},
		},
	})
}

func TestAccResource_Blueprint_MathSettings(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-math-settings-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: testBlueprintConfig(smartGroupHCL("math"), fmt.Sprintf(`
					resource "jamfplatform_blueprints_blueprint" "test_math" {
						name          = %q
						description   = "Acceptance test — safe to delete"
						deployed      = false
						device_groups = [jamfplatform_device_group.scope.id]

						component_blocks = [
							{
								name = "Math Settings"
								math_settings = {
									calculator_basic_mode_add_square_root  = true
									calculator_scientific_mode_enabled     = true
									calculator_programmer_mode_enabled     = false
									calculator_math_notes_mode_enabled     = true
									calculator_input_modes_unit_conversion = true
									calculator_input_modes_rpn             = false
									system_behavior_keyboard_suggestions   = true
									system_behavior_math_notes             = true
								}
							},
						]
					}
				`, name)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("jamfplatform_blueprints_blueprint.test_math", "id"),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_math", "name", name),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_math", "component_blocks.0.math_settings.calculator_scientific_mode_enabled", "true"),
				),
			},
		},
	})
}

func TestAccResource_Blueprint_AudioAccessorySettings(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-audio-accessory-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: testBlueprintConfig(smartGroupHCL("audio"), fmt.Sprintf(`
					resource "jamfplatform_blueprints_blueprint" "test_audio" {
						name          = %q
						description   = "Acceptance test — safe to delete"
						deployed      = false
						device_groups = [jamfplatform_device_group.scope.id]

						component_blocks = [
							{
								name = "Audio Accessory Settings"
								audio_accessory_settings = {
									temporary_pairing_disabled = true
									unpairing_time_policy      = "Hour"
									unpairing_time_hour        = 14
								}
							},
						]
					}
				`, name)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("jamfplatform_blueprints_blueprint.test_audio", "id"),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_audio", "name", name),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_audio", "component_blocks.0.audio_accessory_settings.unpairing_time_hour", "14"),
				),
			},
		},
	})
}

func TestAccResource_Blueprint_DiskManagement(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-disk-management-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: testBlueprintConfig(smartGroupHCL("disk"), fmt.Sprintf(`
					resource "jamfplatform_blueprints_blueprint" "test_disk" {
						name          = %q
						description   = "Acceptance test — safe to delete"
						deployed      = false
						device_groups = [jamfplatform_device_group.scope.id]

						component_blocks = [
							{
								name = "Disk Management"
								disk_management_settings = {
									external_storage = "ReadOnly"
									network_storage  = "Disallowed"
								}
							},
						]
					}
				`, name)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("jamfplatform_blueprints_blueprint.test_disk", "id"),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_disk", "name", name),
				),
			},
		},
	})
}

func TestAccResource_Blueprint_SafariSettings(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-safari-settings-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: testBlueprintConfig(smartGroupHCL("safari"), fmt.Sprintf(`
					resource "jamfplatform_blueprints_blueprint" "test_safari" {
						name          = %q
						description   = "Acceptance test — safe to delete"
						deployed      = false
						device_groups = [jamfplatform_device_group.scope.id]

						component_blocks = [
							{
								name = "Safari Settings"
								safari_settings = {
									accept_cookies         = "VisitedWebsites"
									allow_private_browsing = false
									allow_javascript       = true
									allow_popups           = false
									allow_history_clearing = false
								}
							},
						]
					}
				`, name)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("jamfplatform_blueprints_blueprint.test_safari", "id"),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_safari", "name", name),
				),
			},
		},
	})
}

func TestAccResource_Blueprint_SoftwareUpdateSettings(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-sw-update-settings-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: testBlueprintConfig(smartGroupHCL("swu-settings"), fmt.Sprintf(`
					resource "jamfplatform_blueprints_blueprint" "test_swu_settings" {
						name          = %q
						description   = "Acceptance test — safe to delete"
						deployed      = false
						device_groups = [jamfplatform_device_group.scope.id]

						component_blocks = [
							{
								name = "Software Update Settings"
								software_update_settings = {
									allow_standard_user_os_updates           = true
									automatic_download                       = "AlwaysOn"
									automatic_install_os_updates             = "AlwaysOn"
									automatic_install_security_updates       = "AlwaysOn"
									deferral_combined_period_days            = 7
									deferral_major_period_days               = 30
									deferral_minor_period_days               = 14
									deferral_system_period_days              = 3
									notifications_enabled                    = true
									rapid_security_response_enabled          = true
									rapid_security_response_rollback_enabled = false
									recommended_cadence                      = "Newest"
								}
							},
						]
					}
				`, name)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("jamfplatform_blueprints_blueprint.test_swu_settings", "id"),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_swu_settings", "name", name),
				),
			},
		},
	})
}

func TestAccResource_Blueprint_SoftwareUpdate_Automatic(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-sw-update-auto-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: testBlueprintConfig(smartGroupHCL("swu-auto"), fmt.Sprintf(`
					resource "jamfplatform_blueprints_blueprint" "test_swu_auto" {
						name          = %q
						description   = "Acceptance test — safe to delete"
						deployed      = false
						device_groups = [jamfplatform_device_group.scope.id]

						component_blocks = [
							{
								name = "Latest OS Software Updates"
								software_update = {
									ignore_major_versions = true
									deployment_time       = "02:00"
									enforce_after_days    = 7
								}
							},
						]
					}
				`, name)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("jamfplatform_blueprints_blueprint.test_swu_auto", "id"),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_swu_auto", "name", name),
				),
			},
		},
	})
}

func TestAccResource_Blueprint_LegacyPayloads(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-legacy-payloads-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: testBlueprintConfig(smartGroupHCL("legacy"), fmt.Sprintf(`
					resource "jamfplatform_blueprints_blueprint" "test_legacy" {
						name          = %q
						description   = "Acceptance test — safe to delete"
						deployed      = false
						device_groups = [jamfplatform_device_group.scope.id]

						component_blocks = [
							{
								name = "Safari Restrictions"
								legacy_payloads = [
									{
										payload_type = "com.apple.applicationaccess"
										settings = jsonencode({
											allowSafariHistoryClearing = false
											allowSafariPrivateBrowsing = false
										})
									}
								]
							},
						]
					}
				`, name)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("jamfplatform_blueprints_blueprint.test_legacy", "id"),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_legacy", "name", name),
				),
			},
		},
	})
}

// TestAccResource_Blueprint_LegacyPayloads_NullFields_PlanStability is a regression test for issue
// #282, adapted to component_blocks. A legacy payload whose settings contain explicit nulls (here
// com.apple.notificationsettings) previously produced a perpetual in-place update, and applying that
// update failed with "Provider produced inconsistent result after apply" on the server-stamped
// `updated` attribute. Step 1 creates the blueprint; step 2 re-applies the identical config and
// asserts an empty plan (the dynamic null-typing reconcile); step 3 makes a genuine metadata change
// (description) that forces an in-place update and must apply without an inconsistent-result error
// (ModifyPlan marks `updated` unknown); step 4 confirms plan stability after that update; step 5
// makes a genuine change to the payload itself, proving the reconcile surfaces real payload edits
// rather than masking them; step 6 confirms stability again.
func TestAccResource_Blueprint_LegacyPayloads_NullFields_PlanStability(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-legacy-null-" + suffix
	addr := "jamfplatform_blueprints_blueprint.test_legacy_null"

	config := func(description string, firstNotificationsEnabled bool) string {
		return testBlueprintConfig(smartGroupHCL("legacynull"), fmt.Sprintf(`
			resource "jamfplatform_blueprints_blueprint" "test_legacy_null" {
				name          = %q
				description   = %q
				deployed      = false
				device_groups = [jamfplatform_device_group.scope.id]

				component_blocks = [
					{
						name = "Notification Settings"
						legacy_payloads = [
							{
								payload_type = "com.apple.notificationsettings"
								settings = jsonencode({
									NotificationSettings = [
										{
											AlertType                = 0
											PreviewType              = null
											GroupingType             = null
											BadgesEnabled            = null
											ShowInCarPlay            = null
											SoundsEnabled            = null
											BundleIdentifier         = "_SYSTEM_CENTER_:com.apple.followup.alert"
											ShowInLockScreen         = false
											CriticalAlertEnabled     = null
											NotificationsEnabled     = %t
											ShowInNotificationCenter = false
										},
										{
											AlertType                = 2
											PreviewType              = null
											GroupingType             = null
											BadgesEnabled            = true
											ShowInCarPlay            = null
											SoundsEnabled            = true
											BundleIdentifier         = "au.bartreardon.dialog"
											ShowInLockScreen         = false
											CriticalAlertEnabled     = true
											NotificationsEnabled     = true
											ShowInNotificationCenter = true
										},
									]
								})
							},
						]
					},
				]
			}
		`, name, description, firstNotificationsEnabled))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: config("Acceptance test — safe to delete", false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(addr, "id"),
					resource.TestCheckResourceAttr(addr, "name", name),
					resource.TestCheckResourceAttrSet(addr, "updated"),
				),
			},
			{
				Config: config("Acceptance test — safe to delete", false),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: config("Updated description", false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "description", "Updated description"),
				),
			},
			{
				Config: config("Updated description", false),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: config("Updated description", true),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectNonEmptyPlan()},
				},
			},
			{
				Config: config("Updated description", true),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccResource_Blueprint_CustomDeclarations(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-custom-declarations-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: testBlueprintConfig(smartGroupHCL("custom"), fmt.Sprintf(`
					resource "jamfplatform_blueprints_blueprint" "test_custom" {
						name          = %q
						description   = "Acceptance test — safe to delete"
						deployed      = false
						device_groups = [jamfplatform_device_group.scope.id]

						component_blocks = [
							{
								name = "Custom Declarations"
								custom_declarations = {
									declaration = [{
										channel = "SYSTEM"
										kind    = "CONFIGURATION"
										type    = "com.apple.configuration.softwareupdate.settings"
										payload = jsonencode({
											Beta = {
												ProgramEnrollment = "AlwaysOff"
											}
										})
									}]
								}
							},
						]
					}
				`, name)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("jamfplatform_blueprints_blueprint.test_custom", "id"),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_custom", "name", name),
				),
			},
		},
	})
}

func TestAccResource_Blueprint_SafariBookmarks(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-safari-bookmarks-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: testBlueprintConfig(smartGroupHCL("bookmarks"), fmt.Sprintf(`
					resource "jamfplatform_blueprints_blueprint" "test_bookmarks" {
						name          = %q
						description   = "Acceptance test — safe to delete"
						deployed      = false
						device_groups = [jamfplatform_device_group.scope.id]

						component_blocks = [
							{
								name = "Safari Bookmarks"
								safari_bookmarks = {
									managed_bookmarks = [{
										group_identifier = "tf-acc-group-1"
										title            = "Test Bookmarks"
										bookmarks = [{
											type  = "bookmark"
											title = "Jamf"
											url   = "https://www.jamf.com"
										}]
									}]
								}
							},
						]
					}
				`, name)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("jamfplatform_blueprints_blueprint.test_bookmarks", "id"),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_bookmarks", "name", name),
				),
			},
		},
	})
}

func TestAccResource_Blueprint_SafariExtensions(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-safari-extensions-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: testBlueprintConfig(smartGroupHCL("extensions"), fmt.Sprintf(`
					resource "jamfplatform_blueprints_blueprint" "test_extensions" {
						name          = %q
						deployed      = false
						device_groups = [jamfplatform_device_group.scope.id]

						component_blocks = [
							{
								name = "Safari Extensions"
								safari_extensions = {
									managed_extensions = [
										{ extension_id = "com.example.test.extension (ABC1234567)", state = "Allowed" },
										{ extension_id = "com.example.test.extension (ABC1234567)", state = "AlwaysOff" },
									]
								}
							},
						]
					}
				`, name)),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Safari extension configured more than once`),
			},
			{
				Config: testBlueprintConfig(smartGroupHCL("extensions"), fmt.Sprintf(`
					resource "jamfplatform_blueprints_blueprint" "test_extensions" {
						name          = %q
						description   = "Acceptance test — safe to delete"
						deployed      = false
						device_groups = [jamfplatform_device_group.scope.id]

						component_blocks = [
							{
								name = "Safari Extensions"
								safari_extensions = {
									managed_extensions = [{
										extension_id     = "com.example.test.extension (ABC1234567)"
										state            = "Allowed"
										private_browsing = "AlwaysOff"
									}]
								}
							},
						]
					}
				`, name)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("jamfplatform_blueprints_blueprint.test_extensions", "id"),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_extensions", "name", name),
				),
			},
		},
	})
}

func TestAccDataSource_Blueprint(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-ds-blueprint-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: testBlueprintConfig(smartGroupHCL("ds"), fmt.Sprintf(`
					resource "jamfplatform_blueprints_blueprint" "source" {
						name          = %q
						description   = "Acceptance test — safe to delete"
						deployed      = false
						device_groups = [jamfplatform_device_group.scope.id]

						component_blocks = [
							{
								name = "Passcode Policy"
								passcode_policy = {
									require_passcode = true
									minimum_length   = 6
								}
							},
						]
					}

					data "jamfplatform_blueprints_blueprint" "test" {
						name = jamfplatform_blueprints_blueprint.source.name
					}
				`, name)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.jamfplatform_blueprints_blueprint.test", "name", name),
					resource.TestCheckResourceAttrSet("data.jamfplatform_blueprints_blueprint.test", "blueprint_id"),
					resource.TestCheckResourceAttr("data.jamfplatform_blueprints_blueprint.test", "component_blocks.#", "1"),
					resource.TestCheckResourceAttr("data.jamfplatform_blueprints_blueprint.test", "component_blocks.0.name", "Passcode Policy"),
					resource.TestCheckResourceAttrSet("data.jamfplatform_blueprints_blueprint.test", "component_blocks.0.component.#"),
				),
			},
		},
	})
}

func TestAccDataSource_Blueprints(t *testing.T) {
	testhelpers.AccPreCheck(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: `
					data "jamfplatform_blueprints" "all" {}
				`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("data.jamfplatform_blueprints.all", "blueprints.#"),
				),
			},
		},
	})
}

func TestAccDataSource_BlueprintComponents(t *testing.T) {
	testhelpers.AccPreCheck(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: `
					data "jamfplatform_blueprints_components" "all" {}
				`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("data.jamfplatform_blueprints_components.all", "components.#"),
				),
			},
		},
	})
}

// TestAccResource_Blueprint_LegacyPayloads_SchemaValidation covers the plan-time check against
// Apple's declared payload keys (the SDK's appleschemas/profiles). Each step asserts a configuration
// Jamf would refuse or quietly rewrite is stopped at plan, so no write is attempted: a value of the
// wrong type and a missing required key both fail the write outright, and a miscased key is stored
// under Apple's spelling, which configuration could never match. Every case here was wire-probed
// against a live tenant before being pinned.
//
// One step is not Apple's rule but the provider's (issue #605): a Wi-Fi Password set to the
// asterisks the platform returns in place of a credential, as an imported or generated
// configuration carries it, is refused at plan, because applying it would store the asterisks as
// the credential.
func TestAccResource_Blueprint_LegacyPayloads_SchemaValidation(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-legacy-schema-" + suffix

	config := func(payloadType, settings string) string {
		return testBlueprintConfig(smartGroupHCL("legacyschema"), fmt.Sprintf(`
			resource "jamfplatform_blueprints_blueprint" "test_legacy_schema" {
				name          = %q
				description   = "Acceptance test — safe to delete"
				deployed      = false
				device_groups = [jamfplatform_device_group.scope.id]

				component_blocks = [
					{
						name = "Schema"
						legacy_payloads = [
							{
								payload_type = %q
								settings     = %s
							}
						]
					},
				]
			}
		`, name, payloadType, settings))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				// allowScreenShot is declared <boolean>; the service returns a validation failure.
				Config:      config("com.apple.applicationaccess", `jsonencode({ allowScreenShot = "yes" })`),
				ExpectError: regexp.MustCompile(`Apple declares a boolean here`),
				PlanOnly:    true,
			},
			{
				// The service stores this as allowCamera, which the configuration can never match.
				Config:      config("com.apple.applicationaccess", `jsonencode({ AllowCamera = true })`),
				ExpectError: regexp.MustCompile(`not spelled the way Apple defines it`),
				PlanOnly:    true,
			},
			{
				// NotificationSettings is required; the service rejects the write without it.
				Config:      config("com.apple.notificationsettings", `jsonencode({})`),
				ExpectError: regexp.MustCompile(`marks "NotificationSettings" required`),
				PlanOnly:    true,
			},
			{
				// BundleIdentifier is required inside each array entry.
				Config:      config("com.apple.notificationsettings", `jsonencode({ NotificationSettings = [{ AlertType = 1 }] })`),
				ExpectError: regexp.MustCompile(`BundleIdentifier`),
				PlanOnly:    true,
			},
			{
				// A key Apple does not declare is an ERROR, not a warning. Jamf accepts the write
				// and discards the key, so the payload silently never applies and the plan never
				// converges — the escape hatch is raw_component, not a softer diagnostic.
				Config:      config("com.apple.applicationaccess", `jsonencode({ zzNotARealKey = true })`),
				ExpectError: regexp.MustCompile(`does not define`),
				PlanOnly:    true,
			},
			{
				// The payload type is matched case-sensitively by the service.
				Config: config("com.apple.Dock", `jsonencode({ orientation = "left" })`),
				// Terraform wraps diagnostic text at roughly 80 columns, so the pattern must stay
				// inside one rendered line (see the payload type, which the message quotes first).
				ExpectError: regexp.MustCompile(`payload type "com\.apple\.Dock" is not spelled`),
				PlanOnly:    true,
			},
			{
				Config:      config("com.apple.wifi.managed", `jsonencode({ SSID_STR = "TF-ACC-REDACTED", EncryptionType = "WPA2", AutoJoin = true, Password = "**********" })`),
				ExpectError: regexp.MustCompile(`holds a redacted value`),
				PlanOnly:    true,
			},
			{
				// A clean payload plans and applies. Nulls and the free-form MCX subtree are both
				// left alone, so this exercises the two tolerances alongside the checks above.
				Config: config("com.apple.applicationaccess", `jsonencode({ allowCamera = true, allowSafariPrivateBrowsing = false, allowScreenShot = null })`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("jamfplatform_blueprints_blueprint.test_legacy_schema", "id"),
					resource.TestCheckResourceAttr("jamfplatform_blueprints_blueprint.test_legacy_schema", "name", name),
				),
			},
			{
				Config: config("com.apple.applicationaccess", `jsonencode({ allowCamera = true, allowSafariPrivateBrowsing = false, allowScreenShot = null })`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// TestAccResource_Blueprint_LegacyPayloads_MCXPassthrough pins that an MCX "Custom Settings" payload
// is left alone by the schema check. Everything below a preference domain is free-form — the service
// stores arbitrary keys there verbatim — so validating past the wildcard would reject configurations
// that work. The envelope itself is still checked, which the unit tests cover.
func TestAccResource_Blueprint_LegacyPayloads_MCXPassthrough(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-legacy-mcx-" + suffix
	addr := "jamfplatform_blueprints_blueprint.test_legacy_mcx"

	config := testBlueprintConfig(smartGroupHCL("legacymcx"), fmt.Sprintf(`
		resource "jamfplatform_blueprints_blueprint" "test_legacy_mcx" {
			name          = %q
			description   = "Acceptance test — safe to delete"
			deployed      = false
			device_groups = [jamfplatform_device_group.scope.id]

			component_blocks = [
				{
					name = "Custom Settings"
					legacy_payloads = [
						{
							payload_type = "com.apple.ManagedClient.preferences"
							settings = jsonencode({
								PayloadContent = {
									"com.example.notarealapp" = {
										Forced = [
											{
												mcx_preference_settings = {
													totallyMadeUpKey = "whatever"
													aNumber          = 42
													nested           = { deep = [1, 2, { x = true }] }
												}
											},
										]
									}
								}
							})
						}
					]
				},
			]
		}
	`, name))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(addr, "id"),
					resource.TestCheckResourceAttr(addr, "name", name),
				),
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// TestAccResource_Blueprint_LegacyPayloads_MCXEnergySaver pins issue #565 end to end: a
// com.apple.MCX.EnergySaver payload, carrying the three Energy Saver dictionaries from the issue,
// plans, applies, settles and imports. Jamf's blueprints service keys Apple's
// com.apple.MCX(<Variant>).yaml payloads by variant, and the schema table did not until SDK v1.12.0,
// so config generated from a blueprint the platform already held failed `terraform validate`. The
// import step is the issue's own path: the state an import reads back must agree with what was
// applied, so config generated from it describes the same blueprint.
func TestAccResource_Blueprint_LegacyPayloads_MCXEnergySaver(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-legacy-energy-" + suffix
	addr := "jamfplatform_blueprints_blueprint.test_legacy_energy"

	config := testBlueprintConfig(smartGroupHCL("legacyenergy"), fmt.Sprintf(`
		resource "jamfplatform_blueprints_blueprint" "test_legacy_energy" {
			name          = %q
			description   = "Acceptance test — safe to delete"
			deployed      = false
			device_groups = [jamfplatform_device_group.scope.id]

			component_blocks = [
				{
					name = "Energy"
					legacy_payloads = [
						{
							payload_type = "com.apple.MCX.EnergySaver"
							settings = jsonencode({
								"com.apple.EnergySaver.desktop.ACPower" = {
									"Display Sleep Timer" = 10
									"Disk Sleep Timer"    = 10
									"System Sleep Timer"  = 30
									"Wake on LAN"         = 1
								}
								"com.apple.EnergySaver.portable.ACPower" = {
									"Display Sleep Timer" = 10
									"System Sleep Timer"  = 30
								}
								"com.apple.EnergySaver.portable.BatteryPower" = {
									"Display Sleep Timer" = 5
									"System Sleep Timer"  = 15
								}
							})
						}
					]
				},
			]
		}
	`, name))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(addr, "id"),
					resource.TestCheckResourceAttr(addr, "component_blocks.0.legacy_payloads.0.payload_type", "com.apple.MCX.EnergySaver"),
				),
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// TestAccResource_Blueprint_LegacyPayloads_RedactedCredentials pins the round trip for a payload
// carrying credentials. Jamf returns a Wi-Fi Password, and EAPClientConfiguration's UserName and
// UserPassword, as a run of asterisks rather than the value written, so without restoring the
// authored value the resource could never settle: step 1 would fail with an inconsistent result and
// every later plan would show a change that applying cannot resolve. Step 2 asserts the empty plan.
func TestAccResource_Blueprint_LegacyPayloads_RedactedCredentials(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-legacy-redacted-" + suffix
	addr := "jamfplatform_blueprints_blueprint.test_legacy_redacted"

	config := func(ssid string) string {
		return testBlueprintConfig(smartGroupHCL("legacyredacted"), fmt.Sprintf(`
			resource "jamfplatform_blueprints_blueprint" "test_legacy_redacted" {
				name          = %q
				description   = "Acceptance test — safe to delete"
				deployed      = false
				device_groups = [jamfplatform_device_group.scope.id]

				component_blocks = [
					{
						name = "Wi-Fi"
						legacy_payloads = [
							{
								payload_type = "com.apple.wifi.managed"
								settings = jsonencode({
									SSID_STR       = %q
									EncryptionType = "WPA2"
									AutoJoin       = true
									Password       = "not-a-real-psk-abc123"
									EAPClientConfiguration = {
										AcceptEAPTypes = [25]
										UserName       = "svc-wifi"
										UserPassword   = "not-a-real-password-abc123"
										OuterIdentity  = "anonymous"
									}
								})
							}
						]
					},
				]
			}
		`, name, ssid))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: config("TF-ACC-REDACTED"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(addr, "id"),
					resource.TestCheckResourceAttr(addr, "name", name),
				),
			},
			{
				Config: config("TF-ACC-REDACTED"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				// A genuine edit alongside the credentials must still be seen and applied.
				Config: config("TF-ACC-REDACTED-2"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(addr, "id"),
				),
			},
			{
				Config: config("TF-ACC-REDACTED-2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// TestAccResource_Blueprint_ImportedCredentialSurvivesRename pins issue #645. Jamf returns a Wi-Fi
// Password as a run of asterisks, so a blueprint imported into configuration carries the mask. An
// update that changes only the name must not send steps, because a write of steps without the real
// value removes the credential from the stored payload, and the plan must accept the mask while
// component_blocks equals state. Only the key's presence can be observed, never the value.
//
// Step 2 drops the blueprint from state without destroying it, and step 3 persists an import so
// state holds the mask, as it does for an operator. Step 4 renames the blueprint with the mask still
// configured; the refusal of #625 applies only when the blocks change, which this step does not do.
// Step 6 changes the blocks and must be refused, and step 7 returns to a valid configuration because
// the post-test destroy plans with the last step's.
func TestAccResource_Blueprint_ImportedCredentialSurvivesRename(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-import-rename-" + suffix
	addr := "jamfplatform_blueprints_blueprint.test_import_rename"

	config := func(blueprintName, password, ssid string) string {
		return testBlueprintConfig(smartGroupHCL("importrename"), fmt.Sprintf(`
			resource "jamfplatform_blueprints_blueprint" "test_import_rename" {
				name          = %q
				description   = "Acceptance test — safe to delete"
				deployed      = false
				device_groups = [jamfplatform_device_group.scope.id]

				component_blocks = [
					{
						name = "Wi-Fi"
						legacy_payloads = [
							{
								payload_type = "com.apple.wifi.managed"
								settings = jsonencode({
									SSID_STR       = %q
									EncryptionType = "WPA2"
									AutoJoin       = true
									Password       = %q
								})
							}
						]
					},
				]
			}
		`, blueprintName, ssid, password))
	}

	forgotten := func() string {
		return smartGroupHCL("importrename") + `
			removed {
				from = jamfplatform_blueprints_blueprint.test_import_rename
				lifecycle {
					destroy = false
				}
			}
		`
	}

	var blueprintID string
	passwordKeyStored := func() resource.TestCheckFunc {
		return func(s *terraform.State) error {
			stored, err := storedWifiPasswordKey(t, blueprintID)
			if err != nil {
				return err
			}
			if !stored {
				return fmt.Errorf("blueprint %s no longer stores a Password key on its Wi-Fi payload", blueprintID)
			}
			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: config(name, "not-a-real-psk-abc123", "TF-ACC-IMPORT"),
				Check: resource.ComposeAggregateTestCheckFunc(
					captureBlueprintID(addr, &blueprintID),
					passwordKeyStored(),
				),
			},
			{
				Config: testBlueprintConfig(forgotten(), ""),
			},
			{
				Config:             config(name, "**********", "TF-ACC-IMPORT"),
				ResourceName:       addr,
				ImportState:        true,
				ImportStateIdFunc:  func(*terraform.State) (string, error) { return blueprintID, nil },
				ImportStatePersist: true,
			},
			{
				Config: config(name+"-renamed", "**********", "TF-ACC-IMPORT"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "name", name+"-renamed"),
					passwordKeyStored(),
				),
			},
			{
				Config: config(name+"-renamed", "**********", "TF-ACC-IMPORT"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config:      config(name+"-renamed", "**********", "TF-ACC-IMPORT-2"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)holds\s+a\s+redacted\s+value`),
			},
			{
				Config: config(name+"-renamed", "not-a-real-psk-abc123", "TF-ACC-IMPORT-2"),
				Check:  passwordKeyStored(),
			},
		},
	})
}

// storedWifiPasswordKey reports whether the blueprint's stored Wi-Fi payload carries a Password key.
func storedWifiPasswordKey(t *testing.T, blueprintID string) (bool, error) {
	t.Helper()

	if blueprintID == "" {
		return false, fmt.Errorf("no blueprint id was captured")
	}
	blueprint, err := bpSDK.New(testhelpers.NewAcceptanceClient(t)).GetBlueprint(context.Background(), blueprintID)
	if err != nil {
		return false, fmt.Errorf("reading blueprint %s: %w", blueprintID, err)
	}
	for _, step := range blueprint.Steps {
		for _, component := range step.Components {
			var configuration struct {
				PayloadContent []map[string]any `json:"payloadContent"`
			}
			if err := json.Unmarshal(component.Configuration, &configuration); err != nil {
				continue
			}
			for _, payload := range configuration.PayloadContent {
				if payload["payloadType"] == "com.apple.wifi.managed" {
					_, ok := payload["Password"]
					return ok, nil
				}
			}
		}
	}
	return false, fmt.Errorf("blueprint %s stores no Wi-Fi payload", blueprintID)
}

// TestAccResource_Blueprint_RawLegacyProfile_RedactedCredentials is the same round trip for a legacy
// configuration profile authored as a raw_component (issue #605). Jamf redacts its credentials
// exactly as it does for legacy_payloads, so without restoring the authored value step 1 fails with
// an inconsistent result and leaves the blueprint tainted, which is what a live run before the fix
// produced on 2026-11-30. The penultimate step pins the plan-time refusal of the asterisks; the last
// one returns to a valid configuration, because the post-test destroy plans with the last step's
// configuration and the refusal would block it.
//
// The payload authors the metadata Jamf stamps onto every payload (payloadIdentifier, payloadUUID,
// payloadDisplayName, payloadOrganization, payloadVersion) with the values Jamf keeps, because a
// raw_component is compared verbatim: without them the round trip fails on the stamped keys alone,
// which is not what this test is about.
func TestAccResource_Blueprint_RawLegacyProfile_RedactedCredentials(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-raw-legacy-redacted-" + suffix
	addr := "jamfplatform_blueprints_blueprint.test_raw_legacy_redacted"

	config := func(ssid, password string) string {
		return testBlueprintConfig(smartGroupHCL("rawlegacyredacted"), fmt.Sprintf(`
			resource "jamfplatform_blueprints_blueprint" "test_raw_legacy_redacted" {
				name          = %q
				description   = "Acceptance test — safe to delete"
				deployed      = false
				device_groups = [jamfplatform_device_group.scope.id]

				component_blocks = [
					{
						name = "Wi-Fi"
						raw_component = [
							{
								identifier = "com.jamf.ddm-configuration-profile"
								configuration = {
									payloadDisplayName = %q
									payloadContent = jsonencode([
										{
											payloadType         = "com.apple.wifi.managed"
											payloadIdentifier   = "6F1D7C0E-0000-4000-8000-00000000A605"
											payloadUUID         = "6F1D7C0E-0000-4000-8000-00000000A605"
											payloadDisplayName  = "Wi-Fi"
											payloadOrganization = "JAMF Software"
											payloadVersion      = 1
											SSID_STR            = %q
											EncryptionType      = "WPA2"
											AutoJoin            = true
											Password            = %q
											EAPClientConfiguration = {
												AcceptEAPTypes = [25]
												UserName       = "svc-wifi"
												UserPassword   = "not-a-real-password-abc123"
												OuterIdentity  = "anonymous"
											}
										}
									])
								}
							}
						]
					},
				]
			}
		`, name, name, ssid, password))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: config("TF-ACC-RAW-REDACTED", "not-a-real-psk-abc123"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(addr, "id"),
					resource.TestCheckResourceAttr(addr, "name", name),
				),
			},
			{
				Config: config("TF-ACC-RAW-REDACTED", "not-a-real-psk-abc123"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: config("TF-ACC-RAW-REDACTED-2", "not-a-real-psk-abc123"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(addr, "id"),
				),
			},
			{
				Config: config("TF-ACC-RAW-REDACTED-2", "not-a-real-psk-abc123"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config:      config("TF-ACC-RAW-REDACTED-2", "**********"),
				ExpectError: regexp.MustCompile(`holds a redacted value`),
				PlanOnly:    true,
			},
			{
				Config:   config("TF-ACC-RAW-REDACTED-2", "not-a-real-psk-abc123"),
				PlanOnly: true,
			},
		},
	})
}

// TestAccResource_Blueprint_LegacyPayloads_IntegerOutOfRange pins the plan-time check for Jamf's
// 32-bit integer field. Apple declares CacheLimit unbounded, so only wire probing reveals the limit;
// the write fails with a validation error, which is worth catching before an apply.
func TestAccResource_Blueprint_LegacyPayloads_IntegerOutOfRange(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-legacy-int32-" + suffix

	config := func(cacheLimit string) string {
		return testBlueprintConfig(smartGroupHCL("legacyint32"), fmt.Sprintf(`
			resource "jamfplatform_blueprints_blueprint" "test_legacy_int32" {
				name          = %q
				description   = "Acceptance test — safe to delete"
				deployed      = false
				device_groups = [jamfplatform_device_group.scope.id]

				component_blocks = [
					{
						name = "Content Caching"
						legacy_payloads = [
							{
								payload_type = "com.apple.AssetCache.managed"
								settings     = jsonencode({ CacheLimit = %s })
							}
						]
					},
				]
			}
		`, name, cacheLimit))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config:      config("2147483648"),
				ExpectError: regexp.MustCompile(`32-bit signed field`),
				PlanOnly:    true,
			},
			{
				// One below the ceiling applies, which is what makes the bound the real thing.
				Config: config("2147483647"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("jamfplatform_blueprints_blueprint.test_legacy_int32", "id"),
				),
			},
		},
	})
}
