// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package computer_check_in_settings

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"
)

// TestBuildComputerCheckInSettingsInput verifies every plan field maps to the correct SDK
// pointer. Distinct bool values per field catch a swapped mapping.
func TestBuildComputerCheckInSettingsInput(t *testing.T) {
	plan := ComputerCheckInSettingsResourceModel{
		CheckInFrequency:                types.Int64Value(60),
		CreateStartupScript:             types.BoolValue(true),
		StartupLog:                      types.BoolValue(false),
		StartupPolicies:                 types.BoolValue(true),
		StartupSsh:                      types.BoolValue(false),
		CreateLoginHook:                 types.BoolValue(true),
		LoginHookLog:                    types.BoolValue(false),
		LoginHookPolicies:               types.BoolValue(true),
		AllowNetworkStateChangeTriggers: types.BoolValue(false),
	}

	out := buildComputerCheckInSettingsInput(plan, nil)

	if out.CheckInFrequency == nil || *out.CheckInFrequency != 60 {
		t.Errorf("CheckInFrequency = %v, want 60", out.CheckInFrequency)
	}

	checks := []struct {
		name string
		got  *bool
		want bool
	}{
		{"CreateStartupScript", out.CreateStartupScript, true},
		{"StartupLog", out.StartupLog, false},
		{"StartupPolicies", out.StartupPolicies, true},
		{"StartupSsh", out.StartupSsh, false},
		{"CreateHooks (create_login_hook)", out.CreateHooks, true},
		{"HookLog (login_hook_log)", out.HookLog, false},
		{"HookPolicies (login_hook_policies)", out.HookPolicies, true},
	}
	for _, c := range checks {
		if c.got == nil {
			t.Errorf("%s: nil pointer, want %v", c.name, c.want)
			continue
		}
		if *c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, *c.got, c.want)
		}
	}
}

// TestBuildComputerCheckInSettingsInput_OmittedAdoptsCurrent verifies the
// GET-on-create merge: a toggle omitted from the plan (Unknown, as on first create)
// takes the value from the live settings `current` rather than defaulting to false,
// so the singleton is adopted, not reset. A declared toggle still wins over current.
func TestBuildComputerCheckInSettingsInput_OmittedAdoptsCurrent(t *testing.T) {
	tr, fa := true, false
	current := &pro.ClientCheckInV3{
		CreateStartupScript:              &tr, // omitted in plan -> adopt true
		StartupLog:                       &tr, // declared false in plan -> plan wins
		StartupPolicies:                  &tr, // omitted -> adopt true
		StartupSsh:                       &fa, // omitted -> adopt false
		CreateHooks:                      &tr, // omitted -> adopt true
		HookLog:                          &tr, // omitted -> adopt true
		HookPolicies:                     &tr, // omitted -> adopt true
		EnableLocalConfigurationProfiles: &tr, // omitted -> adopt true
	}
	plan := ComputerCheckInSettingsResourceModel{
		CheckInFrequency:                types.Int64Value(15),
		CreateStartupScript:             types.BoolUnknown(),
		StartupLog:                      types.BoolValue(false), // declared
		StartupPolicies:                 types.BoolUnknown(),
		StartupSsh:                      types.BoolNull(),
		CreateLoginHook:                 types.BoolUnknown(),
		LoginHookLog:                    types.BoolUnknown(),
		LoginHookPolicies:               types.BoolUnknown(),
		AllowNetworkStateChangeTriggers: types.BoolUnknown(),
	}

	out := buildComputerCheckInSettingsInput(plan, current)

	want := map[string]struct {
		got  *bool
		want bool
	}{
		"CreateStartupScript":              {out.CreateStartupScript, true},
		"StartupLog":                       {out.StartupLog, false}, // plan wins
		"StartupPolicies":                  {out.StartupPolicies, true},
		"StartupSsh":                       {out.StartupSsh, false},
		"CreateHooks":                      {out.CreateHooks, true},
		"HookLog":                          {out.HookLog, true},
		"HookPolicies":                     {out.HookPolicies, true},
		"EnableLocalConfigurationProfiles": {out.EnableLocalConfigurationProfiles, true},
	}
	for name, c := range want {
		if c.got == nil {
			t.Errorf("%s = nil, want %v", name, c.want)
			continue
		}
		if *c.got != c.want {
			t.Errorf("%s = %v, want %v", name, *c.got, c.want)
		}
	}
}

func TestBuildComputerCheckInSettingsInput_NetworkStateTriggersNotSent(t *testing.T) {
	plan := ComputerCheckInSettingsResourceModel{
		CheckInFrequency:                types.Int64Value(15),
		AllowNetworkStateChangeTriggers: types.BoolValue(true),
	}

	out := buildComputerCheckInSettingsInput(plan, &pro.ClientCheckInV3{EnableLocalConfigurationProfiles: new(false)})
	if out.EnableLocalConfigurationProfiles == nil || *out.EnableLocalConfigurationProfiles {
		t.Errorf("EnableLocalConfigurationProfiles = %v, want live false carried unchanged", out.EnableLocalConfigurationProfiles)
	}

	out = buildComputerCheckInSettingsInput(plan, nil)
	if out.EnableLocalConfigurationProfiles != nil {
		t.Errorf("EnableLocalConfigurationProfiles = %v, want nil with no live base", out.EnableLocalConfigurationProfiles)
	}
}

func TestBuildPolicyPropertiesInput(t *testing.T) {
	tests := []struct {
		name string
		plan types.Bool
		live *pro.PolicyPropertiesV1
		want *bool
	}{
		{"null plan writes nothing", types.BoolNull(), &pro.PolicyPropertiesV1{AllowNetworkStateChangeTriggers: new(true)}, nil},
		{"unknown plan writes nothing", types.BoolUnknown(), &pro.PolicyPropertiesV1{AllowNetworkStateChangeTriggers: new(true)}, nil},
		{"equal to live writes nothing", types.BoolValue(true), &pro.PolicyPropertiesV1{AllowNetworkStateChangeTriggers: new(true)}, nil},
		{"differs from live writes", types.BoolValue(true), &pro.PolicyPropertiesV1{AllowNetworkStateChangeTriggers: new(false)}, new(true)},
		{"nil live field writes", types.BoolValue(false), &pro.PolicyPropertiesV1{}, new(false)},
		{"nil live object writes", types.BoolValue(true), nil, new(true)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := buildPolicyPropertiesInput(ComputerCheckInSettingsResourceModel{AllowNetworkStateChangeTriggers: tt.plan}, tt.live)
			if tt.want == nil {
				if out != nil {
					t.Fatalf("got %+v, want no write", out)
				}
				return
			}
			if out == nil || out.AllowNetworkStateChangeTriggers == nil || *out.AllowNetworkStateChangeTriggers != *tt.want {
				t.Fatalf("got %+v, want AllowNetworkStateChangeTriggers=%v", out, *tt.want)
			}
		})
	}
}

func TestBuildPolicyPropertiesInput_EchoesReadOnlyField(t *testing.T) {
	live := &pro.PolicyPropertiesV1{AllowNetworkStateChangeTriggers: new(false), PoliciesRequireNetworkStateChange: new(true)}
	out := buildPolicyPropertiesInput(ComputerCheckInSettingsResourceModel{AllowNetworkStateChangeTriggers: types.BoolValue(true)}, live)
	if out == nil || out.PoliciesRequireNetworkStateChange == nil || !*out.PoliciesRequireNetworkStateChange {
		t.Errorf("PoliciesRequireNetworkStateChange = %+v, want live true echoed", out)
	}
}
