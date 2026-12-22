//go:build acceptance

// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package computer_prestage_enrollment_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
	"github.com/jamf/terraform-provider-jamfplatform/internal/testhelpers"
)

// accCleanupOrphans registers a t.Cleanup that force-deletes any
// prestages whose display name contains the test's
// unique suffix. Runs unconditionally — Terraform's own
// `terraform destroy` step is the primary teardown, but mid-step
// failures (or destroy itself erroring) can leak fixtures on the
// tenant. The cleanup is idempotent: 404 / INVALID_ID are tolerated.
func accCleanupOrphans(t *testing.T, suffix string) {
	t.Helper()
	t.Cleanup(func() {
		ctx := context.Background()
		c := pro.New(testhelpers.NewAcceptanceClient(t))

		// Computer prestages — list, match displayName by suffix, DELETE.
		prestages, err := c.ListComputerPrestagesV3(ctx, nil)
		if err != nil {
			t.Logf("orphan cleanup: list computer prestages failed: %v", err)
		} else {
			for _, p := range prestages {
				if !strings.Contains(p.DisplayName, suffix) {
					continue
				}
				if err := c.DeleteComputerPrestageV3(ctx, p.ID); err != nil && !helpers.IsNotFoundError(err) {
					t.Logf("orphan cleanup: delete prestage %s (%s) failed: %v", p.ID, p.DisplayName, err)
				} else {
					t.Logf("orphan cleanup: deleted prestage %s (%s)", p.ID, p.DisplayName)
				}
			}
		}

	})
}

const (
	resourceName  = "jamfplatform_pro_computer_prestage_enrollment.test"
	adeFixtureRef = "local.shared_ade_id"
)

// requireSharedADE returns the id of the one ADE instance every test in this
// package attaches its PreStage to, creating it on first use. Each test used to
// upload its own instance and wait about two minutes for Jamf Pro to report the
// first Apple sync; sharing one removes that wait from every test but the first.
// Skips when JAMFPLATFORM_ACC_PRO_DEP_TOKEN is unset. TestMain deletes it.
func requireSharedADE(t *testing.T) string {
	t.Helper()
	return testhelpers.RequireSharedADEInstance(t, "computer-prestage")
}

// requireADESerialFixture skips the test when JAMFPLATFORM_ACC_PRO_DEP_SERIAL is
// not set. Holds a real device serial number bound to the uploaded ADE
// token; without it scope writes return DEVICE_DOES_NOT_EXIST_ON_TOKEN.
func requireADESerialFixture(t *testing.T) string {
	t.Helper()
	v := testhelpers.AccEnv("JAMFPLATFORM_ACC_PRO_DEP_SERIAL")
	if v == "" {
		t.Skip("JAMFPLATFORM_ACC_PRO_DEP_SERIAL not set — scope acc test requires a real ADE-bound device serial.")
	}
	return v
}

// requireADESerial2Fixture skips when JAMFPLATFORM_ACC_PRO_DEP_SERIAL2 is unset.
// A second real ADE-bound serial used by the multi-serial diff test
// (exercises the add+remove paths that drive scope_serial_numbers
// changes between non-empty sets).
func requireADESerial2Fixture(t *testing.T) string {
	t.Helper()
	v := testhelpers.AccEnv("JAMFPLATFORM_ACC_PRO_DEP_SERIAL2")
	if v == "" {
		t.Skip("JAMFPLATFORM_ACC_PRO_DEP_SERIAL2 not set — multi-serial diff acc test requires a second real ADE-bound device serial.")
	}
	return v
}

// adeFixtureBlock emits the `local.shared_ade_id` that prestage configs
// reference (see adeFixtureRef), pointing at the package's shared ADE instance.
// Returned HCL is concatenated with the prestage block in each test config.
func adeFixtureBlock(adeID string) string {
	return fmt.Sprintf(`
locals {
  shared_ade_id = %q
}
`, adeID)
}

// importStateVerifyIgnore mirrors spike §13 — WriteOnly secrets and their
// `_wo_version` rotation triggers are never echoed back by Jamf Pro.
var importStateVerifyIgnore = []string{
	"timeouts",
	"recovery_lock_password",
	"recovery_lock_password_wo_version",
	"account_settings.admin_password",
	"account_settings.admin_password_wo_version",
	// profile_uuid is a server-generated MDM profile UUID that Jamf Pro
	// populates ASYNCHRONOUSLY (the "information out of date" window). A plain
	// GET can return it empty even on an otherwise-ready prestage, so its value
	// does not reliably round-trip on import — Step 1's check already documents
	// it as not-assertable at create time. It is not user-settable, so verifying
	// it on import adds no coverage; ignore it like the other non-round-tripping
	// attributes above.
	"profile_uuid",
}

// --- §13 #1: Minimal Create + Import + simple Update --------------------------

func TestAccResource_ProComputerPrestageEnrollment_Minimal(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)
	name := "tf-acc-computer-prestage-minimal-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: adeFixtureBlock(adeID) + testAccComputerPrestageMinimalConfig(name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "display_name", name),
					resource.TestCheckResourceAttrSet(resourceName, "id"),
					resource.TestCheckResourceAttrSet(resourceName, "device_enrollment_program_instance_id"),
					// `profile_uuid` is server-generated but may be empty
					// immediately after Create on a freshly-uploaded ADE
					// fixture — Jamf populates it asynchronously. The
					// attribute exists in state; the value is not assertable
					// at this point in the lifecycle. Drift-recovery in a
					// later Read cycle catches any persistent emptiness.
				),
			},
			{
				ResourceName:            resourceName,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: importStateVerifyIgnore,
			},
			{
				Config: adeFixtureBlock(adeID) + testAccComputerPrestageMinimalConfig(name+"-renamed"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "display_name", name+"-renamed"),
				),
			},
		},
	})
}

// --- §13 #2: Full Update round-trip -----------------------------------------

func TestAccResource_ProComputerPrestageEnrollment_Full_UpdateRoundTrip(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	// require_authentication = true (V1) is rejected by Jamf Pro with
	// PREREQUISITE_NOT_MET unless a Directory Service is configured on the
	// tenant. Stand up the shared Okta LDAP fixture and order the prestage
	// after it via depends_on. The fixture HCL is included in BOTH steps so
	// TF does not destroy the directory service between Create and Update.
	ldapEnv := testhelpers.RequireOktaLdapEnv(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)
	name := "tf-acc-computer-prestage-full-" + suffix
	ldapFixture := testhelpers.LdapServerFixture("tf-acc-prestage-ldap-"+suffix, ldapEnv)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: adeFixtureBlock(adeID) + ldapFixture + testAccComputerPrestageFullConfigV1(name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "display_name", name),
					resource.TestCheckResourceAttr(resourceName, "support_phone_number", "+44-1-555-0100"),
					resource.TestCheckResourceAttr(resourceName, "skip_setup_items.filevault", "true"),
					resource.TestCheckResourceAttr(resourceName, "location_information.username", "tf-acc-user"),
					resource.TestCheckResourceAttr(resourceName, "purchasing_information.apple_care_id", "AC-1"),
					resource.TestCheckResourceAttr(resourceName, "account_settings.create_managed_local_administrator_account", "true"),
					resource.TestCheckResourceAttr(resourceName, "account_settings.admin_username", "ladmin1"),
				),
			},
			{
				Config: adeFixtureBlock(adeID) + ldapFixture + testAccComputerPrestageFullConfigV2(name+"-v2"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "display_name", name+"-v2"),
					resource.TestCheckResourceAttr(resourceName, "support_phone_number", "+44-1-555-0200"),
					resource.TestCheckResourceAttr(resourceName, "skip_setup_items.filevault", "false"),
					resource.TestCheckResourceAttr(resourceName, "skip_setup_items.all_your_files_in_icloud", "true"),
					resource.TestCheckResourceAttr(resourceName, "location_information.username", "tf-acc-user-v2"),
					resource.TestCheckResourceAttr(resourceName, "purchasing_information.life_expectancy", "5"),
					resource.TestCheckResourceAttr(resourceName, "account_settings.admin_username", "ladmin2"),
					resource.TestCheckResourceAttr(resourceName, "account_settings.admin_password_wo_version", "2"),
				),
			},
			// Step 3 — REMOVE all four Optional-only nested blocks that were
			// managed in steps 1-2. Before the gate-on-target fix this Update
			// crashed with "Provider produced inconsistent result after apply:
			// .location_information: was null, but now cty.ObjectVal(...)" (and
			// the WriteOnly-masked "inconsistent values for sensitive
			// attribute" on account_settings). A clean apply here is the
			// regression guard; the framework's implicit post-apply plan must
			// also be empty, proving the removed blocks stay null on refresh
			// rather than re-appearing as drift.
			{
				Config: adeFixtureBlock(adeID) + ldapFixture + testAccComputerPrestageBlocksRemovedConfig(name+"-v2"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "display_name", name+"-v2"),
					resource.TestCheckNoResourceAttr(resourceName, "skip_setup_items.filevault"),
					resource.TestCheckNoResourceAttr(resourceName, "location_information.username"),
					resource.TestCheckNoResourceAttr(resourceName, "purchasing_information.apple_care_id"),
					resource.TestCheckNoResourceAttr(resourceName, "account_settings.admin_username"),
				),
			},
		},
	})
}

// --- §13 #3 / #4: Recovery Lock mutually-exclusive shapes -------------------

func TestAccResource_ProComputerPrestageEnrollment_RecoveryLockManual(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: adeFixtureBlock(adeID) +
					testAccComputerPrestageRecoveryLockManualConfig("tf-acc-rl-manual-"+suffix),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "enable_recovery_lock", "true"),
					resource.TestCheckResourceAttr(resourceName, "recovery_lock_password_type", "MANUAL"),
				),
			},
		},
	})
}

func TestAccResource_ProComputerPrestageEnrollment_RecoveryLockRandom(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: adeFixtureBlock(adeID) +
					testAccComputerPrestageRecoveryLockRandomConfig("tf-acc-rl-random-"+suffix),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "enable_recovery_lock", "true"),
					resource.TestCheckResourceAttr(resourceName, "recovery_lock_password_type", "RANDOM"),
				),
			},
		},
	})
}

// --- §13 #5 / #6: AccountSettings prefill modes -----------------------------

func TestAccResource_ProComputerPrestageEnrollment_AccountSettingsPrefillCustom(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: adeFixtureBlock(adeID) +
					testAccComputerPrestagePrefillCustomConfig("tf-acc-prefill-custom-"+suffix, `
    prefill_primary_account_info_feature_enabled = true
    prefill_account_full_name                    = "Acc Test"
    prefill_account_user_name                    = "acctest"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "account_settings.prefill_type", "CUSTOM"),
					resource.TestCheckResourceAttr(resourceName, "account_settings.prefill_account_full_name", "Acc Test"),
					resource.TestCheckResourceAttr(resourceName, "account_settings.prefill_account_user_name", "acctest"),
				),
			},
		},
	})
}

func TestAccResource_ProComputerPrestageEnrollment_InactiveCustomPrefill(t *testing.T) {
	testhelpers.AccPreCheck(t)
	fixture := adeFixtureBlock(requireSharedADE(t))
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)
	name := "tf-acc-prefill-inactive-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fixture + testAccComputerPrestagePrefillCustomConfig(name, `
    prefill_primary_account_info_feature_enabled = false
    prefill_account_full_name                    = ""
    prefill_account_user_name                    = ""`),
				Check: resource.TestCheckResourceAttr(resourceName, "account_settings.prefill_primary_account_info_feature_enabled", "false"),
			},
			{
				Config: fixture + testAccComputerPrestagePrefillCustomConfig(name, `
    prefill_primary_account_info_feature_enabled = true
    user_account_type                            = "SKIP"`),
				Check: resource.TestCheckResourceAttr(resourceName, "account_settings.user_account_type", "SKIP"),
			},
		},
	})
}

// seedUnknownPrefillType puts the named PreStage into the legacy state where
// Jamf Pro reports prefillType as UNKNOWN. The PUT can answer 500 after
// committing, so the read-back decides.
func seedUnknownPrefillType(t *testing.T, name string) {
	t.Helper()
	ctx := context.Background()
	c := pro.New(testhelpers.NewAcceptanceClient(t))
	id, err := c.ResolveComputerPrestageV3IDByName(ctx, name)
	if err != nil {
		t.Fatalf("resolve %s: %v", name, err)
	}
	got, err := c.GetComputerPrestageV3(ctx, id)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	body, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal %s: %v", name, err)
	}
	var put pro.PutComputerPrestageV3
	if err := json.Unmarshal(body, &put); err != nil {
		t.Fatalf("unmarshal %s: %v", name, err)
	}
	kind := "UNKNOWN"
	put.AccountSettings.PrefillType = &kind
	_, putErr := c.UpdateComputerPrestageV3(ctx, id, &put)
	after, err := c.GetComputerPrestageV3(ctx, id)
	if err != nil {
		t.Fatalf("read back %s: %v", name, err)
	}
	if after.AccountSettings.PrefillType != kind {
		t.Fatalf("seed prefillType %s on %s: got %q (PUT error: %v)", kind, name, after.AccountSettings.PrefillType, putErr)
	}
}

// TestAccResource_ProComputerPrestageEnrollment_LegacyUnknownPrefill proves a
// PreStage reporting UNKNOWN plans clean, imports and updates as CUSTOM.
func TestAccResource_ProComputerPrestageEnrollment_LegacyUnknownPrefill(t *testing.T) {
	testhelpers.AccPreCheck(t)
	fixture := adeFixtureBlock(requireSharedADE(t))
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)
	name := "tf-acc-prefill-legacy-" + suffix
	config := func(name string) string {
		return fixture + testAccComputerPrestagePrefillCustomConfig(name, `
    prefill_primary_account_info_feature_enabled = false`)
	}
	ignore := append([]string{"skip_setup_items"}, importStateVerifyIgnore...)
	check := resource.TestCheckResourceAttr(resourceName, "account_settings.prefill_type", "CUSTOM")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config(name), Check: check},
			{
				PreConfig: func() { seedUnknownPrefillType(t, name) },
				Config:    config(name),
				PlanOnly:  true,
			},
			{
				ResourceName:            resourceName,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: ignore,
			},
			{Config: config(name + "-renamed"), Check: check},
		},
	})
}

func TestAccResource_ProComputerPrestageEnrollment_AccountSettingsPrefillDeviceOwner(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: adeFixtureBlock(adeID) +
					testAccComputerPrestagePrefillDeviceOwnerConfig("tf-acc-prefill-device-owner-"+suffix),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "account_settings.prefill_type", "DEVICE_OWNER"),
				),
			},
		},
	})
}

// --- §13 #7: PSSO disabled (default) -----------------------------------------

func TestAccResource_ProComputerPrestageEnrollment_NoPSSOFields(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: adeFixtureBlock(adeID) +
					testAccComputerPrestageMinimalConfig("tf-acc-no-psso-"+suffix),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "psso_enabled", "false"),
				),
			},
		},
	})
}

// --- §13 #8: Scope round-trip ------------------------------------------------

func TestAccResource_ProComputerPrestageEnrollment_ScopeAssignments(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	serial := requireADESerialFixture(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)
	name := "tf-acc-scope-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: adeFixtureBlock(adeID) + testAccComputerPrestageScopeConfig(name, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "scope_serial_numbers.#", "0"),
				),
			},
			{
				Config: adeFixtureBlock(adeID) + testAccComputerPrestageScopeConfig(name, serial),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "scope_serial_numbers.#", "1"),
				),
			},
			{
				Config: adeFixtureBlock(adeID) + testAccComputerPrestageScopeConfig(name, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "scope_serial_numbers.#", "0"),
				),
			},
		},
	})
}

// --- §13 #8a: Scope multi-serial add/remove diff ---------------------------

// TestAccResource_ProComputerPrestageEnrollment_ScopeMultiSerialDiff
// exercises the (POST add + POST remove-multiple) diff logic in
// `applyScope` across every transition shape:
//
//	Step 1: [] → [s1]                  (pure add of one serial)
//	Step 2: [s1] → [s1, s2]            (pure add when scope is non-empty)
//	Step 3: [s1, s2] → [s2]            (pure remove of one of two serials)
//	Step 4: [s2] → [s1]                (combined add + remove in one apply)
//	Step 5: [s1] → []                  (pure remove of last serial)
//
// Gated on `JAMFPLATFORM_ACC_PRO_DEP_TOKEN`, `JAMFPLATFORM_ACC_PRO_DEP_SERIAL`, and
// `JAMFPLATFORM_ACC_PRO_DEP_SERIAL2` — all three must be set, both serials must
// be present on the uploaded ADE token, and neither serial may be
// scoped to any other PreStage at the time the test starts.
func TestAccResource_ProComputerPrestageEnrollment_ScopeMultiSerialDiff(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	s1 := requireADESerialFixture(t)
	s2 := requireADESerial2Fixture(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)
	name := "tf-acc-scope-multi-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Step 1: [] → [s1]
			{
				Config: adeFixtureBlock(adeID) + testAccComputerPrestageMultiScopeConfig(name, []string{s1}),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "scope_serial_numbers.#", "1"),
					resource.TestCheckTypeSetElemAttr(resourceName, "scope_serial_numbers.*", s1),
				),
			},
			// Step 2: [s1] → [s1, s2]
			{
				Config: adeFixtureBlock(adeID) + testAccComputerPrestageMultiScopeConfig(name, []string{s1, s2}),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "scope_serial_numbers.#", "2"),
					resource.TestCheckTypeSetElemAttr(resourceName, "scope_serial_numbers.*", s1),
					resource.TestCheckTypeSetElemAttr(resourceName, "scope_serial_numbers.*", s2),
				),
			},
			// Step 3: [s1, s2] → [s2]  (pure remove)
			{
				Config: adeFixtureBlock(adeID) + testAccComputerPrestageMultiScopeConfig(name, []string{s2}),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "scope_serial_numbers.#", "1"),
					resource.TestCheckTypeSetElemAttr(resourceName, "scope_serial_numbers.*", s2),
				),
			},
			// Step 4: [s2] → [s1]  (combined add + remove)
			{
				Config: adeFixtureBlock(adeID) + testAccComputerPrestageMultiScopeConfig(name, []string{s1}),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "scope_serial_numbers.#", "1"),
					resource.TestCheckTypeSetElemAttr(resourceName, "scope_serial_numbers.*", s1),
				),
			},
			// Step 5: [s1] → []  (pure remove of last serial)
			{
				Config: adeFixtureBlock(adeID) + testAccComputerPrestageMultiScopeConfig(name, []string{}),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "scope_serial_numbers.#", "0"),
				),
			},
		},
	})
}

func testAccComputerPrestageMultiScopeConfig(name string, serials []string) string {
	parts := make([]string, 0, len(serials))
	for _, s := range serials {
		parts = append(parts, fmt.Sprintf("%q", s))
	}
	scope := "[" + strings.Join(parts, ", ") + "]"
	return fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = %q
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  location_information   = {}
  purchasing_information = {}
  account_settings       = {}

  scope_serial_numbers = %s
}
`, name, adeFixtureRef, scope)
}

// --- §13 #8b: Scope ALREADY_SCOPED conflict ---------------------------------

// TestAccResource_ProComputerPrestageEnrollment_ScopeAlreadyScopedConflict
// verifies the provider's user-facing error path when a serial is assigned
// to one PreStage and a second PreStage tries to claim the same serial.
// Jamf Pro enforces single-PreStage-per-serial with `400 ALREADY_SCOPED`;
// the provider rewraps that diagnostic with guidance.
func TestAccResource_ProComputerPrestageEnrollment_ScopeAlreadyScopedConflict(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	serial := requireADESerialFixture(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Step 1: create both PreStages, scope serial to A only.
			{
				Config: adeFixtureBlock(adeID) +
					testAccTwoComputerPrestagesScopeConflictConfig("tf-acc-conflict-"+suffix, serial, false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("jamfplatform_pro_computer_prestage_enrollment.a", "scope_serial_numbers.#", "1"),
					resource.TestCheckResourceAttr("jamfplatform_pro_computer_prestage_enrollment.b", "scope_serial_numbers.#", "0"),
				),
			},
			// Step 2: try to scope the same serial to B without removing
			// from A. Jamf returns 400 ALREADY_SCOPED; the provider
			// surfaces a user-facing "scope conflict" error.
			{
				Config: adeFixtureBlock(adeID) +
					testAccTwoComputerPrestagesScopeConflictConfig("tf-acc-conflict-"+suffix, serial, true),
				ExpectError: regexp.MustCompile(`scope conflict|ALREADY_SCOPED`),
				// scope conflict matches both the documented `400
				// ALREADY_SCOPED` path and the 500-empty-errors
				// fallback wording the provider emits when Jamf
				// returns the bug-shaped 500 instead of the proper
				// 400.
			},
		},
	})
}

// testAccTwoComputerPrestagesScopeConflictConfig emits two prestage blocks
// (a and b). When `bClaims` is false, only a is scoped to the serial; when
// true, both attempt to claim the same serial (and Jamf rejects b's
// attempt).
func testAccTwoComputerPrestagesScopeConflictConfig(nameBase, serial string, bClaims bool) string {
	bScope := "[]"
	if bClaims {
		bScope = fmt.Sprintf(`[%q]`, serial)
	}
	return fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "a" {
  display_name                          = "%s-a"
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  location_information   = {}
  purchasing_information = {}
  account_settings       = {}

  scope_serial_numbers = [%q]
}

resource "jamfplatform_pro_computer_prestage_enrollment" "b" {
  display_name                          = "%s-b"
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  location_information   = {}
  purchasing_information = {}
  account_settings       = {}

  scope_serial_numbers = %s

  depends_on = [jamfplatform_pro_computer_prestage_enrollment.a]
}
`, nameBase, adeFixtureRef, serial, nameBase, adeFixtureRef, bScope)
}

// --- §13 #9: anchor_certificates silent-rollback hard-error path ------------

func TestAccResource_ProComputerPrestageEnrollment_AnchorCertificatesRollback(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)
	name := "tf-acc-anchor-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: adeFixtureBlock(adeID) + testAccComputerPrestageMinimalConfig(name),
				Check:  resource.TestCheckResourceAttrSet(resourceName, "id"),
			},
			{
				Config:      adeFixtureBlock(adeID) + testAccComputerPrestageAnchorsConfig(name, `["dGVzdA=="]`),
				ExpectError: regexp.MustCompile(`did not commit|anchor_certificates`),
			},
		},
	})
}

// --- §13 #10: ExpectError per declared validator ---------------------------

func TestAccResource_ProComputerPrestageEnrollment_ExpectError_RandomConflictsWithPassword(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: adeFixtureBlock(adeID) + fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = "tf-acc-expect-random-with-pwd-%s"
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  enable_recovery_lock              = true
  recovery_lock_password_type       = "RANDOM"
  recovery_lock_password            = "conflict-with-RANDOM"
  recovery_lock_password_wo_version = 1
}
`, suffix, adeFixtureRef),
				ExpectError: regexp.MustCompile(`conflicts with recovery_lock_password_type = RANDOM`),
			},
		},
	})
}

func TestAccResource_ProComputerPrestageEnrollment_ExpectError_PasswordRequiresEnable(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: adeFixtureBlock(adeID) + fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = "tf-acc-expect-pwd-disabled-%s"
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  enable_recovery_lock              = false
  recovery_lock_password_type       = "MANUAL"
  recovery_lock_password            = "ShouldFailHere"
  recovery_lock_password_wo_version = 1
}
`, suffix, adeFixtureRef),
				ExpectError: regexp.MustCompile(`enable_recovery_lock = true`),
			},
		},
	})
}

func TestAccResource_ProComputerPrestageEnrollment_ExpectError_PrefillCustomRequiresNames(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: adeFixtureBlock(adeID) + fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = "tf-acc-expect-prefill-custom-missing-names-%s"
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  account_settings = {
    prefill_type       = "CUSTOM"
  }
}
`, suffix, adeFixtureRef),
				ExpectError: regexp.MustCompile(`prefill_account_(full|user)_name is required`),
			},
		},
	})
}

func TestAccResource_ProComputerPrestageEnrollment_ExpectError_PssoModesMutuallyExclusive(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: adeFixtureBlock(adeID) + fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = "tf-acc-expect-psso-conflict-%s"
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  psso_enabled               = true
  platform_sso_app_bundle_id = "com.okta.mobile"
  psso_config_profile_id     = "123"
}
`, suffix, adeFixtureRef),
				ExpectError: regexp.MustCompile(`exclusive`),
			},
		},
	})
}

func TestAccResource_ProComputerPrestageEnrollment_ExpectError_AttendedPssoConflictsWithEnrollmentCustomization(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: adeFixtureBlock(adeID) + fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = "tf-acc-expect-attended-ec-conflict-%s"
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  psso_enabled                = true
  psso_config_profile_id      = "123"
  enrollment_customization_id = "5"
}
`, suffix, adeFixtureRef),
				ExpectError: regexp.MustCompile(`enrollment customization|incompatible`),
			},
		},
	})
}

func TestAccResource_ProComputerPrestageEnrollment_ExpectError_BadRecoveryLockType(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: adeFixtureBlock(adeID) + fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = "tf-acc-expect-bad-rl-type-%s"
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  recovery_lock_password_type = "BOGUS_VALUE"
}
`, suffix, adeFixtureRef),
				ExpectError: regexp.MustCompile(`must be one of:\s+\["MANUAL"\s+"RANDOM"\]`),
			},
		},
	})
}

func TestAccResource_ProComputerPrestageEnrollment_ExpectError_BadPrefillType(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: adeFixtureBlock(adeID) + fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = "tf-acc-expect-bad-prefill-%s"
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  account_settings = {
    prefill_type = "UNKNOWN"
  }
}
`, suffix, adeFixtureRef),
				ExpectError: regexp.MustCompile(`must be one of:\s+\["CUSTOM"\s+"DEVICE_OWNER"\]`),
			},
		},
	})
}

func TestAccResource_ProComputerPrestageEnrollment_ExpectError_BadUserAccountType(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: adeFixtureBlock(adeID) + fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = "tf-acc-expect-bad-uat-%s"
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  account_settings = {
    user_account_type = "ROOT"
  }
}
`, suffix, adeFixtureRef),
				ExpectError: regexp.MustCompile(`must be one of:\s+\["ADMINISTRATOR"\s+"STANDARD"\s+"SKIP"\]`),
			},
		},
	})
}

func TestAccResource_ProComputerPrestageEnrollment_ExpectError_BadMinOsTarget(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: adeFixtureBlock(adeID) + fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = "tf-acc-expect-bad-min-os-%s"
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  prestage_minimum_os_target_version_type = "LATEST_ONLY"
}
`, suffix, adeFixtureRef),
				ExpectError: regexp.MustCompile(`must be one of`),
			},
		},
	})
}

// --- Config helpers (prestage block only — ADE fixture is concatenated by caller) ---

func testAccComputerPrestageMinimalConfig(name string) string {
	return fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = %q
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  location_information   = {}
  purchasing_information = {}
  account_settings       = {}
  skip_setup_items       = {}

  scope_serial_numbers = []
}
`, name, adeFixtureRef)
}

func testAccComputerPrestageFullConfigV1(name string) string {
	return fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = %q
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  default_prestage                      = false
  support_phone_number                  = "+44-1-555-0100"
  support_email_address                 = "ops@example.test"
  department                            = "Operations"
  require_authentication                = true
  authentication_message                 = "Welcome to acceptance"
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  skip_setup_items = {
    filevault      = true
    siri           = true
    all_your_files_in_icloud = false
  }

  location_information = {
    username = "tf-acc-user"
    email    = "tf-acc@example.test"
  }

  purchasing_information = {
    purchased       = true
    apple_care_id   = "AC-1"
    life_expectancy = 3
  }

  account_settings = {
    create_managed_local_administrator_account                  = true
    admin_username                               = "ladmin1"
    admin_password                               = "InitialP@ss1"
    admin_password_wo_version                    = 1
    user_account_type                            = "ADMINISTRATOR"
    prefill_primary_account_info_feature_enabled = true
    prefill_type                                 = "DEVICE_OWNER"
  }

  scope_serial_numbers = []

  depends_on = [%[3]s]
}
`, name, adeFixtureRef, testhelpers.LdapFixtureResourceAddr)
}

// testAccComputerPrestageBlocksRemovedConfig is V2 with every Optional-only
// nested block (skip_setup_items, location_information, purchasing_information,
// account_settings) OMITTED. Used to exercise the remove-on-update transition:
// blocks managed in prior steps disappear from config, so the plan is null for
// each and the provider must write null (not repopulate from the wire GET).
func testAccComputerPrestageBlocksRemovedConfig(name string) string {
	return fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = %q
  make_mdm_profile_mandatory                             = false
  allow_mdm_profile_removal                         = false
  default_prestage                      = false
  support_phone_number                  = "+44-1-555-0200"
  support_email_address                 = "newops@example.test"
  department                            = "NewOps"
  require_authentication                = false
  authentication_message                 = "Updated prompt"
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = true
  use_existing_site_membership         = true
  automatically_advance_through_setup_assistant                    = true
  prevent_activation_lock               = true
  enable_device_based_activation_lock   = false

  custom_package_ids = []

  scope_serial_numbers = []

  depends_on = [%[3]s]
}
`, name, adeFixtureRef, testhelpers.LdapFixtureResourceAddr)
}

func testAccComputerPrestageFullConfigV2(name string) string {
	return fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = %q
  make_mdm_profile_mandatory                             = false
  allow_mdm_profile_removal                         = false
  default_prestage                      = false
  support_phone_number                  = "+44-1-555-0200"
  support_email_address                 = "newops@example.test"
  department                            = "NewOps"
  require_authentication                = false
  authentication_message                 = "Updated prompt"
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = true
  use_existing_site_membership         = true
  automatically_advance_through_setup_assistant                    = true
  prevent_activation_lock               = true
  enable_device_based_activation_lock   = false

  skip_setup_items = {
    filevault                   = false
    siri                        = false
    all_your_files_in_icloud    = true
    additional_privacy_settings = true
  }

  location_information = {
    username = "tf-acc-user-v2"
    realname = "Updated User"
    email    = "tf-acc-v2@example.test"
  }

  purchasing_information = {
    purchased       = true
    apple_care_id   = "AC-2"
    life_expectancy = 5
    vendor          = "Acme"
  }

  account_settings = {
    create_managed_local_administrator_account                  = true
    admin_username                               = "ladmin2"
    admin_password                               = "RotatedP@ss2"
    admin_password_wo_version                    = 2
    user_account_type                            = "ADMINISTRATOR"
    prefill_primary_account_info_feature_enabled = true
    prefill_type                                 = "DEVICE_OWNER"
  }

  custom_package_ids = []

  scope_serial_numbers = []

  depends_on = [%[3]s]
}
`, name, adeFixtureRef, testhelpers.LdapFixtureResourceAddr)
}

func testAccComputerPrestageRecoveryLockManualConfig(name string) string {
	return fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = %q
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  enable_recovery_lock              = true
  recovery_lock_password_type       = "MANUAL"
  recovery_lock_password            = "RecoveryP@ss123"
  recovery_lock_password_wo_version = 1

  location_information   = {}
  purchasing_information = {}
  account_settings       = {}
}
`, name, adeFixtureRef)
}

func testAccComputerPrestageRecoveryLockRandomConfig(name string) string {
	return fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = %q
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  enable_recovery_lock        = true
  recovery_lock_password_type = "RANDOM"

  location_information   = {}
  purchasing_information = {}
  account_settings       = {}
}
`, name, adeFixtureRef)
}

func testAccComputerPrestagePrefillCustomConfig(name, settings string) string {
	return fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = %q
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  account_settings = {
    prefill_type                                 = "CUSTOM"%s
  }

  location_information   = {}
  purchasing_information = {}
}
`, name, adeFixtureRef, settings)
}

func testAccComputerPrestagePrefillDeviceOwnerConfig(name string) string {
	return fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = %q
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  account_settings = {
    prefill_primary_account_info_feature_enabled = true
    prefill_type                                 = "DEVICE_OWNER"
  }

  location_information   = {}
  purchasing_information = {}
}
`, name, adeFixtureRef)
}

func testAccComputerPrestageScopeConfig(name, serial string) string {
	scope := "[]"
	if serial != "" {
		scope = fmt.Sprintf(`[%q]`, serial)
	}
	return fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = %q
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  location_information   = {}
  purchasing_information = {}
  account_settings       = {}

  scope_serial_numbers = %s
}
`, name, adeFixtureRef, scope)
}

func testAccComputerPrestageAnchorsConfig(name, anchors string) string {
	return fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = %q
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false

  anchor_certificates = %s

  location_information   = {}
  purchasing_information = {}
  account_settings       = {}
}
`, name, adeFixtureRef, anchors)
}

func testAccComputerPrestageBlocksConfig(name string, declared bool) string {
	blocks := ""
	if declared {
		blocks = `
  location_information   = { username = "tf-acc-user" }
  purchasing_information = { vendor = "tf-acc-vendor" }
  account_settings       = {}
  skip_setup_items       = { siri = true }`
	}
	return fmt.Sprintf(`
resource "jamfplatform_pro_computer_prestage_enrollment" "test" {
  display_name                          = %q
  make_mdm_profile_mandatory                             = true
  allow_mdm_profile_removal                         = true
  require_authentication                = false
  device_enrollment_program_instance_id = %s
  use_existing_location_information    = false
  use_existing_site_membership         = false
  automatically_advance_through_setup_assistant                    = false
  prevent_activation_lock               = false
  enable_device_based_activation_lock   = false
  scope_serial_numbers                  = []%s
}
`, name, adeFixtureRef, blocks)
}

// TestAccResource_ProComputerPrestageEnrollment_BlocksOmittedToDeclared declares
// the four optional blocks on a PreStage created without them. Each leaf the
// configuration leaves out is null in state, and UseStateForUnknown planned that
// null where Jamf Pro answered "", -1, false or 1970-01-01: "Provider produced
// inconsistent result after apply" on dozens of leaves, reproduced live
// 2026-10-14. Needs the ADE token blob the other tests here use.
func TestAccResource_ProComputerPrestageEnrollment_BlocksOmittedToDeclared(t *testing.T) {
	testhelpers.AccPreCheck(t)
	adeID := requireSharedADE(t)
	suffix := testhelpers.RunSuffix()
	accCleanupOrphans(t, suffix)
	name := "tf-acc-computer-prestage-blocks-" + suffix

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testhelpers.AccTestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: adeFixtureBlock(adeID) + testAccComputerPrestageBlocksConfig(name, false)},
			{
				Config: adeFixtureBlock(adeID) + testAccComputerPrestageBlocksConfig(name, true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "location_information.username", "tf-acc-user"),
					resource.TestCheckResourceAttrSet(resourceName, "location_information.building_id"),
					resource.TestCheckResourceAttrSet(resourceName, "purchasing_information.po_date"),
					resource.TestCheckResourceAttr(resourceName, "skip_setup_items.siri", "true"),
					resource.TestCheckResourceAttrSet(resourceName, "skip_setup_items.filevault"),
				),
			},
		},
	})
}
