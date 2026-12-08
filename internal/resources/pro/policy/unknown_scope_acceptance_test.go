// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

//go:build acceptance

package policy_test

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/jamf/terraform-provider-jamfplatform/internal/testhelpers"
)

// TestAccPolicyResource_ScopeFromAnUnknownValue pins that a policy whose whole
// scope block comes from a value known only at apply plans and applies. The
// plan holds `scope` as wholly unknown, which the plan-time steps used to
// decode into a struct pointer and fail with "Value Conversion Error ...
// Received unknown value". The PreApply check proves the step exercised that
// shape rather than a known scope with unknown leaves.
func TestAccPolicyResource_ScopeFromAnUnknownValue(t *testing.T) {
	testhelpers.AccPreCheck(t)
	name := "tf-acc-policy-unknown-scope-" + testhelpers.RunSuffix()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckPolicyDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: policyConfigScopeFromTerraformData(name),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue("jamfplatform_pro_policy.test", tfjsonpath.New("scope")),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(
						"jamfplatform_pro_policy.test",
						tfjsonpath.New("scope").AtMapKey("targets").AtMapKey("all_computers"),
						knownvalue.Bool(true),
					),
				},
			},
		},
	})
}

// policyConfigScopeFromTerraformData takes the whole scope block from a
// terraform_data output, which is unknown until terraform_data is created.
func policyConfigScopeFromTerraformData(name string) string {
	return fmt.Sprintf(`
resource "terraform_data" "scope" {
  input = {
    targets = {
      all_computers = true
    }
  }
}

resource "jamfplatform_pro_policy" "test" {
  general = {
    name = %q
  }
  scope = terraform_data.scope.output
}
`, name)
}
