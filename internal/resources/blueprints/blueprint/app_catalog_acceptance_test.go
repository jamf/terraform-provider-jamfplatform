// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

//go:build acceptance

package blueprint_test

import (
	"context"
	"fmt"
	"regexp"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	bpSDK "github.com/jamf/jamfplatform-go-sdk/jamfplatform/blueprints"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/appcatalog"
	"github.com/jamf/terraform-provider-jamfplatform/internal/testhelpers"
)

// appCatalogApp is a title with its id, as the App Installers list reports it.
type appCatalogApp struct {
	ID   string
	Name string
}

// appCatalogFixture is the apps a tenant's Jamf App Catalog does and does not carry, sorted out once
// per run with the same sentinel check the provider plans with. The catalogue is a subset of the
// App Installers titles and nothing on a title says which, so a test cannot hard-code a name and
// expect it to stay valid.
type appCatalogFixture struct {
	present []appCatalogApp
	absent  *appCatalogApp
	skip    string
}

var (
	appCatalogFixtureOnce  sync.Once
	appCatalogFixtureValue appCatalogFixture
)

func loadAppCatalogFixture(t *testing.T) appCatalogFixture {
	appCatalogFixtureOnce.Do(func() { appCatalogFixtureValue = readAppCatalogFixture(t) })
	return appCatalogFixtureValue
}

func readAppCatalogFixture(t *testing.T) appCatalogFixture {
	ctx := context.Background()
	client := testhelpers.NewAcceptanceClient(t)

	components, err := bpSDK.New(client).ListBlueprintComponents(ctx)
	if err != nil {
		return appCatalogFixture{skip: "could not list the blueprint components: " + err.Error()}
	}
	enabled := false
	for _, component := range components {
		if component.Identifier == appcatalog.ComponentIdentifier {
			enabled = true
		}
	}
	if !enabled {
		return appCatalogFixture{skip: "the Jamf App Catalog blueprint component is not enabled on this environment"}
	}

	titles, err := pro.New(client).ListAppInstallerTitlesV1(ctx, nil, "")
	if err != nil {
		return appCatalogFixture{skip: "could not list the App Installers titles: " + err.Error()}
	}
	count := map[string]int{}
	ids := make([]string, 0, len(titles))
	for _, title := range titles {
		count[title.TitleName]++
		ids = append(ids, title.ID)
	}
	missing, err := appcatalog.NewProber(bpSDK.New(client)).Missing(ctx, ids)
	if err != nil {
		return appCatalogFixture{skip: "the membership check could not be read: " + err.Error()}
	}

	var fixture appCatalogFixture
	for _, title := range titles {
		if count[title.TitleName] != 1 {
			continue
		}
		app := appCatalogApp{ID: title.ID, Name: title.TitleName}
		if _, gone := missing[title.ID]; gone {
			if fixture.absent == nil {
				fixture.absent = &app
			}
			continue
		}
		if len(fixture.present) < 4 {
			fixture.present = append(fixture.present, app)
		}
	}
	if len(fixture.present) < 4 {
		fixture.skip = fmt.Sprintf("found %d uniquely named App Catalog apps, need 4", len(fixture.present))
	}
	return fixture
}

func requireAppCatalogFixture(t *testing.T) appCatalogFixture {
	t.Helper()
	testhelpers.AccPreCheck(t)

	fixture := loadAppCatalogFixture(t)
	if fixture.skip != "" {
		t.Skip(fixture.skip)
	}
	return fixture
}

// TestAccResource_Blueprint_AppCatalog drives the component through every shape of maintenance
// window the Jamf editor offers, and through the move between Immediate and Scheduled in both
// directions.
//
// App ids are never written in the configuration: each app is named, and the test asserts the id the
// provider resolved. The blueprint is left undeployed so the suite never installs software on the
// sandbox's enrolled computers.
func TestAccResource_Blueprint_AppCatalog(t *testing.T) {
	fixture := requireAppCatalogFixture(t)
	chrome, slack, firefox, fourth := fixture.present[0], fixture.present[1], fixture.present[2], fixture.present[3]
	name := "tf-acc-bp-appcatalog-" + testhelpers.RunSuffix()
	address := "jamfplatform_blueprints_blueprint.apps"

	config := func(apps string) string {
		return testBlueprintConfig(smartGroupHCL("appcatalog"), fmt.Sprintf(`
			resource "jamfplatform_blueprints_blueprint" "apps" {
				name          = %q
				description   = "Acceptance test — safe to delete"
				deployed      = false
				device_groups = [jamfplatform_device_group.scope.id]

				component_blocks = [
					{
						name = "Apps"
						app_catalog = {
							apps = [%s]
						}
					},
				]
			}
		`, name, apps))
	}

	immediate := func(app appCatalogApp) string {
		return fmt.Sprintf(`{ app_name = %q }`, app.Name)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: config(immediate(chrome) + "," + immediate(slack)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "component_blocks.0.app_catalog.apps.#", "2"),
					resource.TestCheckResourceAttr(address, "component_blocks.0.app_catalog.apps.0.app_name", chrome.Name),
					resource.TestCheckResourceAttr(address, "component_blocks.0.app_catalog.apps.0.app_id", chrome.ID),
					resource.TestCheckResourceAttr(address, "component_blocks.0.app_catalog.apps.1.app_id", slack.ID),
					resource.TestCheckNoResourceAttr(address, "component_blocks.0.app_catalog.apps.0.maintenance_windows"),
				),
			},
			{
				ResourceName:      address,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: config(fmt.Sprintf(`
					{ app_name = %q },
					{
						app_name = %q
						maintenance_windows = [
							{
								start_time = "22:00:00"
								end_time   = "06:00:00"
								time_zone  = "Europe/London"
								recurrence = "daily"
								start_date = "2026-12-10"
							},
							{
								start_time         = "01:00:00"
								end_time           = "03:00:00"
								recurrence         = "weekly"
								repeat_every_weeks = 2
								week_days          = ["saturday", "sunday"]
								start_date         = "2026-12-10"
								end_date           = "2027-06-30"
							},
							{
								start_time  = "12:30:00"
								end_time    = "13:30:00"
								recurrence  = "monthly"
								month_days  = [1, 15, 31]
								start_date  = "2026-12-10"
							},
						]
					},
					{ app_name = %q },
				`, firefox.Name, slack.Name, chrome.Name)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "component_blocks.0.app_catalog.apps.#", "3"),
					resource.TestCheckResourceAttr(address, "component_blocks.0.app_catalog.apps.0.app_id", firefox.ID),
					resource.TestCheckResourceAttr(address, "component_blocks.0.app_catalog.apps.1.app_id", slack.ID),
					resource.TestCheckResourceAttr(address, "component_blocks.0.app_catalog.apps.1.maintenance_windows.#", "3"),
					resource.TestCheckResourceAttr(address, "component_blocks.0.app_catalog.apps.1.maintenance_windows.0.time_zone", "Europe/London"),
					resource.TestCheckResourceAttr(address, "component_blocks.0.app_catalog.apps.1.maintenance_windows.1.repeat_every_weeks", "2"),
					resource.TestCheckResourceAttr(address, "component_blocks.0.app_catalog.apps.1.maintenance_windows.1.week_days.#", "2"),
					resource.TestCheckResourceAttr(address, "component_blocks.0.app_catalog.apps.1.maintenance_windows.2.month_days.#", "3"),
					resource.TestCheckResourceAttr(address, "component_blocks.0.app_catalog.apps.2.app_id", chrome.ID),
				),
			},
			{
				ResourceName:      address,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: config(fmt.Sprintf(`{ app_name = %q }, { app_name = %q }`, fourth.Name, slack.Name)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "component_blocks.0.app_catalog.apps.#", "2"),
					resource.TestCheckResourceAttr(address, "component_blocks.0.app_catalog.apps.0.app_id", fourth.ID),
					resource.TestCheckResourceAttr(address, "component_blocks.0.app_catalog.apps.1.app_id", slack.ID),
					resource.TestCheckNoResourceAttr(address, "component_blocks.0.app_catalog.apps.1.maintenance_windows"),
				),
			},
		},
	})
}

var regexpAppNotInCatalogue = regexp.MustCompile(`App is not in the\s+Jamf App Catalog`)
var regexpAppNotFound = regexp.MustCompile(`App not found`)

// TestAccResource_Blueprint_AppCatalog_RefusesAnAppAtPlan pins the two plan-time refusals: a name no
// App Installers title carries, and a title the App Installers list offers that the Jamf App Catalog
// does not carry. Neither reaches an apply, so no blueprint is created.
func TestAccResource_Blueprint_AppCatalog_RefusesAnAppAtPlan(t *testing.T) {
	fixture := requireAppCatalogFixture(t)
	if fixture.absent == nil {
		t.Skip("every uniquely named App Installers title is also in the Jamf App Catalog on this environment")
	}

	config := func(appName string) string {
		return testBlueprintConfig(smartGroupHCL("appcatalogbad"), fmt.Sprintf(`
			resource "jamfplatform_blueprints_blueprint" "bad" {
				name          = "tf-acc-bp-appcatalog-bad-%s"
				deployed      = false
				device_groups = [jamfplatform_device_group.scope.id]

				component_blocks = [
					{
						name = "Apps"
						app_catalog = {
							apps = [{ app_name = %q }, { app_name = %q }]
						}
					},
				]
			}
		`, testhelpers.RunSuffix(), fixture.present[0].Name, appName))
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBlueprintResourcesDestroy(t),
		Steps: []resource.TestStep{
			{
				Config:      config(fixture.absent.Name),
				PlanOnly:    true,
				ExpectError: regexpAppNotInCatalogue,
			},
			{
				Config:      config("No Such App Anywhere"),
				PlanOnly:    true,
				ExpectError: regexpAppNotFound,
			},
		},
	})
}
