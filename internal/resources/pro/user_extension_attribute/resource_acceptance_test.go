// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

//go:build acceptance

// Tests in this file talk to the Jamf Pro Classic /userextensionattributes
// endpoint. User EAs support Text Field and Pop-up Menu only.

package user_extension_attribute_test

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/querycheck"
	"github.com/hashicorp/terraform-plugin-testing/querycheck/queryfilter"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/proclassic"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
	"github.com/jamf/terraform-provider-jamfplatform/internal/testhelpers"
)

const ueaResource = "jamfplatform_pro_user_extension_attribute.test"

func testAccCheckUEADestroy(t *testing.T) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		c := proclassic.New(testhelpers.NewAcceptanceClient(t))
		ctx := context.Background()
		for _, rs := range s.RootModule().Resources {
			if rs.Type != "jamfplatform_pro_user_extension_attribute" {
				continue
			}
			_, err := c.GetUserExtensionAttributeByID(ctx, rs.Primary.ID)
			if err != nil {
				if helpers.IsNotFoundError(err) {
					continue
				}
				return fmt.Errorf("error checking user EA %s: %s", rs.Primary.ID, err)
			}
			return fmt.Errorf("user EA %s still exists", rs.Primary.ID)
		}
		return nil
	}
}

func ueaText(name string) string {
	return fmt.Sprintf(`
		resource "jamfplatform_pro_user_extension_attribute" "test" {
			name        = %q
			description = "probe"
			data_type   = "String"
			input_type  = "Text Field"
		}
	`, name)
}

func ueaPopup(name string) string {
	return fmt.Sprintf(`
		resource "jamfplatform_pro_user_extension_attribute" "test" {
			name               = %q
			data_type          = "String"
			input_type         = "Pop-up Menu"
			popup_menu_choices = ["Red", "Green", "Blue"]
		}
	`, name)
}

func TestAccResource_ProUserExtensionAttribute_Lifecycle(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-pro-uea-" + suffix
	renamed := "tf-acc-pro-uea-renamed-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckUEADestroy(t),
		Steps: []resource.TestStep{
			{
				Config: ueaText(name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(ueaResource, "id"),
					resource.TestCheckResourceAttr(ueaResource, "input_type", "Text Field"),
					resource.TestCheckResourceAttr(ueaResource, "data_type", "String"),
					resource.TestCheckNoResourceAttr(ueaResource, "popup_menu_choices.0"),
				),
			},
			{
				// Text Field → Pop-up Menu: server auto-clears nothing extra; the
				// flatten round-trips the ordered choices.
				Config: ueaPopup(renamed),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ueaResource, "name", renamed),
					resource.TestCheckResourceAttr(ueaResource, "input_type", "Pop-up Menu"),
					resource.TestCheckResourceAttr(ueaResource, "popup_menu_choices.#", "3"),
					resource.TestCheckResourceAttr(ueaResource, "popup_menu_choices.0", "Red"),
				),
			},
			{
				ResourceName:            ueaResource,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"timeouts"},
			},
		},
	})
}

// ueaPopupChoices is a Pop-up Menu attribute; choices is the HCL expression for
// popup_menu_choices, or "" to leave the attribute out.
func ueaPopupChoices(name, choices string) string {
	line := ""
	if choices != "" {
		line = "popup_menu_choices = " + choices
	}
	return fmt.Sprintf(`
		resource "jamfplatform_pro_user_extension_attribute" "test" {
			name       = %q
			data_type  = "String"
			input_type = "Pop-up Menu"
			%s
		}
	`, name, line)
}

// TestAccResource_ProUserExtensionAttribute_PopupSplitOwnership proves the
// popup_menu_choices contract (issue #597) on the server. Choices edited outside
// Terraform survive an apply whose configuration leaves the attribute out (the
// write replaces <input_type> as a whole, so they survive only because the
// provider sends them back), `[]` clears them, and a change of input_type away
// from Pop-up Menu with the attribute left out clears them without an
// inconsistent result. Each outcome is read back from Jamf Pro, because a null
// or empty value in state cannot tell a clear from a retain.
func TestAccResource_ProUserExtensionAttribute_PopupSplitOwnership(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-pro-uea-split-" + suffix
	renamed := "tf-acc-pro-uea-split-renamed-" + suffix
	outOfBand := []string{"Cyan", "Magenta", "Yellow"}
	c := proclassic.New(testhelpers.NewAcceptanceClient(t))

	get := func(ctx context.Context, id string) (*proclassic.UserExtensionAttribute, error) {
		return c.GetUserExtensionAttributeByID(ctx, id)
	}
	liveChoices := func(want ...string) resource.TestCheckFunc {
		return testhelpers.CheckLiveObject(ueaResource, get, func(ea *proclassic.UserExtensionAttribute) error {
			var got []string
			if ea.InputType != nil && ea.InputType.PopupChoices != nil && ea.InputType.PopupChoices.Choice != nil {
				got = *ea.InputType.PopupChoices.Choice
			}
			return testhelpers.RequireEqual("popup choices", fmt.Sprint(want), fmt.Sprint(got))
		})
	}
	var eaID string
	captureID := func(s *terraform.State) error {
		eaID = s.RootModule().Resources[ueaResource].Primary.ID
		return nil
	}
	setChoicesOutOfBand := func() {
		ctx := context.Background()
		ea, err := c.GetUserExtensionAttributeByID(ctx, eaID)
		if err != nil {
			t.Fatalf("out-of-band GET: %v", err)
		}
		choices := slices.Clone(outOfBand)
		ea.InputType.PopupChoices = &proclassic.UserExtensionAttributeInputTypePopupChoices{Choice: &choices}
		if err := c.UpdateUserExtensionAttributeByID(ctx, eaID, ea); err != nil {
			t.Fatalf("out-of-band PUT: %v", err)
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckUEADestroy(t),
		Steps: []resource.TestStep{
			{
				Config: ueaPopupChoices(name, `["Red", "Green", "Blue"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ueaResource, "popup_menu_choices.#", "3"),
					liveChoices("Red", "Green", "Blue"),
					captureID,
				),
			},
			{
				PreConfig: setChoicesOutOfBand,
				Config:    ueaPopupChoices(renamed, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ueaResource, "name", renamed),
					resource.TestCheckResourceAttr(ueaResource, "popup_menu_choices.#", "3"),
					resource.TestCheckResourceAttr(ueaResource, "popup_menu_choices.0", "Cyan"),
					resource.TestCheckResourceAttr(ueaResource, "popup_menu_choices.2", "Yellow"),
					liveChoices(outOfBand...),
				),
			},
			{
				Config: ueaPopupChoices(renamed, "[]"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ueaResource, "popup_menu_choices.#", "0"),
					liveChoices(),
				),
			},
			{
				Config: ueaPopupChoices(renamed, `["Red"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ueaResource, "popup_menu_choices.#", "1"),
					liveChoices("Red"),
				),
			},
			{
				Config: fmt.Sprintf(`
					resource "jamfplatform_pro_user_extension_attribute" "test" {
						name       = %q
						data_type  = "String"
						input_type = "Text Field"
					}
				`, renamed),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ueaResource, "input_type", "Text Field"),
					resource.TestCheckNoResourceAttr(ueaResource, "popup_menu_choices.#"),
					liveChoices(),
				),
			},
		},
	})
}

func TestAccResource_ProUserExtensionAttribute_ValidatorErrors(t *testing.T) {
	testhelpers.AccPreCheck(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// popup_menu_choices forbidden on Text Field.
				Config: `
					resource "jamfplatform_pro_user_extension_attribute" "test" {
						name               = "tf-acc-uea-bad"
						data_type          = "String"
						input_type         = "Text Field"
						popup_menu_choices = ["a"]
					}
				`,
				ExpectError: regexp.MustCompile(`Pop-up`),
			},
		},
	})
}

func TestAccDataSource_ProUserExtensionAttribute_ByName(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-pro-uea-ds-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckUEADestroy(t),
		Steps: []resource.TestStep{
			{
				Config: ueaText(name) + `
					data "jamfplatform_pro_user_extension_attribute" "by_name" {
						name = jamfplatform_pro_user_extension_attribute.test.name
					}
				`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("data.jamfplatform_pro_user_extension_attribute.by_name", "id", ueaResource, "id"),
					resource.TestCheckResourceAttr("data.jamfplatform_pro_user_extension_attribute.by_name", "data_type", "String"),
				),
			},
		},
	})
}

// The Classic list endpoint returns id + name only, so include_resource hydrates
// just those; data_type/input_type are null on list results by design.
func TestAccListResource_ProUserExtensionAttribute_Basic(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-pro-uea-list-" + suffix

	resource.Test(t, resource.TestCase{
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.SkipBelow(tfversion.Version1_14_0),
		},
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckUEADestroy(t),
		Steps: []resource.TestStep{
			{
				Config: ueaText(name),
				Check:  resource.TestCheckResourceAttrSet(ueaResource, "id"),
			},
			{
				Query: true,
				Config: fmt.Sprintf(`
					provider "jamfplatform" {}

					list "jamfplatform_pro_user_extension_attribute" "test" {
						provider         = jamfplatform
						include_resource = true

						config {
							filter = {
								name_substring = %q
							}
						}
					}
				`, name),
				QueryResultChecks: []querycheck.QueryResultCheck{
					querycheck.ExpectLength("jamfplatform_pro_user_extension_attribute.test", 1),
					querycheck.ExpectResourceKnownValues(
						"jamfplatform_pro_user_extension_attribute.test",
						queryfilter.ByDisplayName(knownvalue.StringExact(name)),
						[]querycheck.KnownValueCheck{
							{Path: tfjsonpath.New("name"), KnownValue: knownvalue.StringExact(name)},
						},
					),
				},
			},
		},
	})
}
