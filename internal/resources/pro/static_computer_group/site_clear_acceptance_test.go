// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

//go:build acceptance

package static_computer_group_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"

	"github.com/jamf/terraform-provider-jamfplatform/internal/testhelpers"
)

// TestAccResource_ProStaticComputerGroup_SiteClear proves "-1" is the only value that
// clears site_id (#573): "" and "0" are refused at plan time, "-1" clears the
// site on the server, and the cleared state plans empty.
func TestAccResource_ProStaticComputerGroup_SiteClear(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-static-computer-group-siteclear-" + suffix
	c := pro.New(testhelpers.NewAcceptanceClient(t))
	const addr = "jamfplatform_pro_static_computer_group.test"

	config := func(siteExpr string) string {
		return fmt.Sprintf(`
		resource "jamfplatform_pro_static_computer_group" "test" {
		  name    = %[1]q
		  site_id = %[2]s
		}
`, name, siteExpr)
	}
	live := func(want string) resource.TestCheckFunc {
		return testhelpers.CheckLiveObject(addr,
			func(ctx context.Context, id string) (*pro.StaticComputerGroup, error) {
				return c.GetStaticComputerGroupV3(ctx, id)
			},
			func(o *pro.StaticComputerGroup) error {
				return testhelpers.RequireEqual("site", want, testhelpers.Deref(o.SiteID))
			})
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckStaticComputerGroupDestroy(t),
		Steps:                    testhelpers.SiteClearSteps("static-computer-grou", suffix, addr, "site_id", config, live),
	})
}

// TestAccResource_ProStaticComputerGroup_SiteKeptWhenOmitted proves the
// omit-keeps contract on site_id (the issue #610 class) on the server. A group
// created in a site keeps it when the configuration stops declaring site_id:
// the plan is empty and Jamf Pro still holds the site. An import with a
// configuration that leaves site_id out plans no change, where the removed
// schema default planned a move to no site. The site is minted by the
// configuration, because the estate holds none. The minimal configuration keeps
// depends_on so the group is destroyed before the site, which Jamf Pro refuses
// to delete while the group still belongs to it.
func TestAccResource_ProStaticComputerGroup_SiteKeptWhenOmitted(t *testing.T) {
	testhelpers.AccPreCheck(t)
	suffix := testhelpers.RunSuffix()
	name := "tf-acc-static-computer-group-sitekept-" + suffix
	c := pro.New(testhelpers.NewAcceptanceClient(t))
	const addr = "jamfplatform_pro_static_computer_group.test"
	const siteAddr = "jamfplatform_pro_site.test"

	minimal := fmt.Sprintf(`
resource "jamfplatform_pro_site" "test" {
  name = "%[1]s-site"
}

resource "jamfplatform_pro_static_computer_group" "test" {
  name       = %[1]q
  depends_on = [jamfplatform_pro_site.test]
}
`, name)
	liveSiteIsFixture := func(s *terraform.State) error {
		siteRS, ok := s.RootModule().Resources[siteAddr]
		if !ok {
			return fmt.Errorf("%s not found in state", siteAddr)
		}
		return testhelpers.CheckLiveObject(addr,
			func(ctx context.Context, id string) (*pro.StaticComputerGroup, error) {
				return c.GetStaticComputerGroupV3(ctx, id)
			},
			func(o *pro.StaticComputerGroup) error {
				return testhelpers.RequireEqual("site", siteRS.Primary.ID, testhelpers.Deref(o.SiteID))
			})(s)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckStaticComputerGroupDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: configSiteScoped(name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(addr, "site_id", siteAddr, "id"),
					liveSiteIsFixture,
				),
			},
			{
				Config: minimal,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(addr, "site_id", siteAddr, "id"),
					liveSiteIsFixture,
				),
			},
			{
				Config:          minimal,
				ResourceName:    addr,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
			},
		},
	})
}
