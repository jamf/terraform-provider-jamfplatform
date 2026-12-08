// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package blueprint

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	appleprofiles "github.com/jamf/jamfplatform-go-sdk/appleschemas/profiles"
)

// payloadProblemCase pins one appleprofiles.ProblemKind to the diagnostic appendPayloadProblems
// raises for it: which attribute it is reported against, and whether it names the embedded snapshot
// and the raw_component escape hatch.
type payloadProblemCase struct {
	name          string
	payloadType   string
	settings      string
	kind          appleprofiles.ProblemKind
	target        path.Path
	summary       string
	namesSnapshot bool
}

// payloadProblemCases covers every ProblemKind appleprofiles can report for a legacy payload.
// Severity is the point of the table: each finding is an error because Jamf refuses or silently
// discards the write, and nothing else in this package fails if one is downgraded to a warning —
// an unrecognised key or payload type would become advisory again and the payload would apply as a
// no-op with a green plan. The snapshot column pins the other half: only a finding an older table
// could explain offers the escape hatch.
func payloadProblemCases() []payloadProblemCase {
	settingsPath := path.Root("legacy_payloads").AtListIndex(0).AtName("settings")
	typePath := path.Root("legacy_payloads").AtListIndex(0).AtName("payload_type")
	payloadPath := path.Root("legacy_payloads").AtListIndex(0)

	return []payloadProblemCase{
		{
			name:          "UnknownPayloadType",
			payloadType:   "com.example.notarealpayload",
			settings:      `{}`,
			kind:          appleprofiles.UnknownPayloadType,
			target:        typePath,
			summary:       "Unrecognised legacy payload type",
			namesSnapshot: true,
		},
		{
			name:          "MiscasedPayloadType",
			payloadType:   "com.apple.managedclient.preferences",
			settings:      `{}`,
			kind:          appleprofiles.MiscasedPayloadType,
			target:        typePath,
			summary:       "Unrecognised legacy payload type",
			namesSnapshot: false,
		},
		{
			name:          "UnknownKey",
			payloadType:   "com.apple.applicationaccess",
			settings:      `{"bogusKeyOneTwoThree":"x"}`,
			kind:          appleprofiles.UnknownKey,
			target:        settingsPath,
			summary:       "Legacy payload setting does not match Apple's schema",
			namesSnapshot: true,
		},
		{
			name:          "MiscasedKey",
			payloadType:   "com.apple.applicationaccess",
			settings:      `{"AllowCamera":true}`,
			kind:          appleprofiles.MiscasedKey,
			target:        settingsPath,
			summary:       "Legacy payload setting does not match Apple's schema",
			namesSnapshot: false,
		},
		{
			name:          "WrongType",
			payloadType:   "com.apple.applicationaccess",
			settings:      `{"allowScreenShot":"yes"}`,
			kind:          appleprofiles.WrongType,
			target:        settingsPath,
			summary:       "Legacy payload setting does not match Apple's schema",
			namesSnapshot: false,
		},
		{
			name:          "MissingRequiredKey",
			payloadType:   "com.apple.notificationsettings",
			settings:      `{}`,
			kind:          appleprofiles.MissingRequiredKey,
			target:        payloadPath,
			summary:       "Legacy payload is missing a required setting",
			namesSnapshot: true,
		},
		{
			name:          "IntegerOutOfRange",
			payloadType:   "com.apple.AssetCache.managed",
			settings:      `{"CacheLimit":2147483648}`,
			kind:          appleprofiles.IntegerOutOfRange,
			target:        settingsPath,
			summary:       "Legacy payload setting does not match Apple's schema",
			namesSnapshot: false,
		},
	}
}

func TestAppendPayloadProblems_EveryFindingIsAnError(t *testing.T) {
	for _, tc := range payloadProblemCases() {
		t.Run(tc.name, func(t *testing.T) {
			var decoded map[string]any
			if err := json.Unmarshal([]byte(tc.settings), &decoded); err != nil {
				t.Fatalf("failed to decode settings: %v", err)
			}

			if problems := appleprofiles.Validate(tc.payloadType, decoded); len(problems) != 1 || problems[0].Kind != tc.kind {
				t.Fatalf("fixture no longer produces exactly one %v: got %v", tc.kind, problems)
			}

			entry := path.Root("legacy_payloads").AtListIndex(0)
			var diags diag.Diagnostics
			appendPayloadProblems(&diags, tc.payloadType, decoded, entry, entry.AtName("payload_type"), entry.AtName("settings"))

			if len(diags.Warnings()) != 0 {
				t.Errorf("a finding Jamf refuses or silently discards must be an error, not a warning: %v", diags.Warnings())
			}
			if !diags.HasError() {
				t.Fatalf("expected an error diagnostic, got %v", diags)
			}
			if len(diags.Errors()) != 1 {
				t.Fatalf("expected exactly 1 error, got %v", diags.Errors())
			}

			d := diags.Errors()[0]
			if d.Summary() != tc.summary {
				t.Errorf("expected summary %q, got %q", tc.summary, d.Summary())
			}
			withPath, ok := d.(diag.DiagnosticWithPath)
			if !ok {
				t.Fatalf("expected an attribute error carrying a path, got %T", d)
			}
			if !withPath.Path().Equal(tc.target) {
				t.Errorf("expected the error against %s, got %s", tc.target, withPath.Path())
			}
		})
	}
}

func TestAppendPayloadProblems_SnapshotEscapeHatchIsPerBlock(t *testing.T) {
	for _, tc := range payloadProblemCases() {
		t.Run(tc.name, func(t *testing.T) {
			var decoded map[string]any
			if err := json.Unmarshal([]byte(tc.settings), &decoded); err != nil {
				t.Fatalf("failed to decode settings: %v", err)
			}

			entry := path.Root("legacy_payloads").AtListIndex(0)
			var diags diag.Diagnostics
			appendPayloadProblems(&diags, tc.payloadType, decoded, entry, entry.AtName("payload_type"), entry.AtName("settings"))

			if !diags.HasError() {
				t.Fatalf("expected an error diagnostic, got %v", diags)
			}
			detail := diags.Errors()[0].Detail()

			if tc.namesSnapshot {
				if !strings.Contains(detail, "apple/device-management") || !strings.Contains(detail, appleprofiles.ProvenanceSummary()) {
					t.Errorf("expected the snapshot named, got %q", detail)
				}
				if !strings.Contains(detail, "raw_component") {
					t.Errorf("expected the escape hatch offered, got %q", detail)
				}
				if !strings.Contains(detail, "every legacy payload in the same block") || !strings.Contains(detail, "com.jamf.ddm-configuration-profile") {
					t.Errorf("the escape hatch is per block, not per payload — the platform stores a block's payloads as one component; got %q", detail)
				}
				return
			}

			if strings.Contains(detail, "raw_component") || strings.Contains(detail, "apple/device-management") {
				t.Errorf("a finding the snapshot cannot explain must not offer the escape hatch, got %q", detail)
			}
		})
	}
}

// The summaries appendMCXDomainProblems reports for the two counts it refuses. They are named here
// rather than restated at each assertion so that the empty case can be asserted absent wherever the
// multi-domain case is asserted present, and the other way round.
const (
	severalPreferenceDomainsSummary  = "Custom settings payload sets more than one preference domain"
	emptyPreferenceDictionarySummary = "Custom settings payload sets no preference domain"
)

// mcxSettings renders a custom settings payload's settings for the named preference domains, each
// forcing one key of its own. That is the shape the Jamf Pro profile editor writes. Passing no
// domain at all renders the empty dictionary, which the provider refuses during plan.
func mcxSettings(t *testing.T, domains ...string) string {
	t.Helper()

	content := make(map[string]any, len(domains))
	for i, domain := range domains {
		content[domain] = map[string]any{
			"Forced": []any{map[string]any{"mcx_preference_settings": map[string]any{"orderedKey": i}}},
		}
	}

	encoded, err := json.Marshal(map[string]any{mcxPreferenceDomainsKey: content})
	if err != nil {
		t.Fatalf("marshalling a custom settings payload: %v", err)
	}
	return string(encoded)
}

// legacyPayloadElementType is the object type of one entry in a block's legacy_payloads list.
func legacyPayloadElementType() types.ObjectType {
	return types.ObjectType{AttrTypes: map[string]attr.Type{
		"payload_type": types.StringType,
		"settings":     types.StringType,
	}}
}

// legacyPayloadListValue builds a block's legacy_payloads list from (payload type, settings) pairs,
// so a test can drive ValidateList the way the framework does.
func legacyPayloadListValue(t *testing.T, payloads ...[2]string) types.List {
	t.Helper()

	elementType := legacyPayloadElementType()
	elements := make([]attr.Value, 0, len(payloads))
	for _, payload := range payloads {
		element, diags := types.ObjectValue(elementType.AttrTypes, map[string]attr.Value{
			"payload_type": types.StringValue(payload[0]),
			"settings":     types.StringValue(payload[1]),
		})
		if diags.HasError() {
			t.Fatalf("building a legacy payload element: %v", diags)
		}
		elements = append(elements, element)
	}

	list, diags := types.ListValue(elementType, elements)
	if diags.HasError() {
		t.Fatalf("building the legacy payload list: %v", diags)
	}
	return list
}

// legacyPayloadsListPath is the path the framework passes ValidateList.
func legacyPayloadsListPath() path.Path {
	return path.Root("component_blocks").AtListIndex(0).AtName("legacy_payloads")
}

// validateBlockLegacyPayloads runs the block list validator over a value and returns its
// diagnostics.
func validateBlockLegacyPayloads(t *testing.T, list types.List) diag.Diagnostics {
	t.Helper()

	var resp validator.ListResponse
	blockLegacyPayloadSchemaValidator().ValidateList(
		context.Background(),
		validator.ListRequest{Path: legacyPayloadsListPath(), ConfigValue: list},
		&resp,
	)
	return resp.Diagnostics
}

// TestLegacyPayloadValidator_SeveralPreferenceDomainsIsAnError covers the finding no other layer can
// produce. Apple declares the dictionary the domains sit under as free-form, so appleprofiles stops
// descending at it, and Jamf stores every domain faithfully — the loss happens on the device, which
// applies one domain and discards the rest while the deploy reports SUCCEEDED. Without this check
// the apply is green, every later plan settles, and two of three domains never reach a Mac.
func TestLegacyPayloadValidator_SeveralPreferenceDomainsIsAnError(t *testing.T) {
	t.Parallel()

	settings := mcxSettings(t, "com.example.first", "com.example.second")

	for _, tc := range []struct {
		name  string
		diags func(*testing.T) diag.Diagnostics
		want  path.Path
	}{
		{
			name: "block carrier",
			diags: func(t *testing.T) diag.Diagnostics {
				t.Helper()
				return validateBlockLegacyPayloads(t, legacyPayloadListValue(t, [2]string{mcxPayloadType, settings}))
			},
			want: legacyPayloadsListPath().AtListIndex(0).AtName("settings"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			diags := tc.diags(t)
			if !diags.HasError() {
				t.Fatalf("two preference domains in one payload produced no error: %v", diags)
			}
			if len(diags.Warnings()) != 0 {
				t.Errorf("the finding must be an error, not a warning: %v", diags.Warnings())
			}
			if len(diags.Errors()) != 1 {
				t.Fatalf("expected exactly 1 error, got %v", diags.Errors())
			}

			reported := diags.Errors()[0]
			if reported.Summary() != severalPreferenceDomainsSummary {
				t.Errorf("summary = %q", reported.Summary())
			}
			for _, domain := range []string{"com.example.first", "com.example.second"} {
				if !strings.Contains(reported.Detail(), domain) {
					t.Errorf("detail does not name %s: %s", domain, reported.Detail())
				}
			}

			withPath, ok := reported.(diag.DiagnosticWithPath)
			if !ok {
				t.Fatalf("expected an attribute error carrying a path, got %T", reported)
			}
			if !withPath.Path().Equal(tc.want) {
				t.Errorf("path = %s, want %s", withPath.Path(), tc.want)
			}
		})
	}
}

// TestLegacyPayloadValidator_OnePreferenceDomainPasses is the other half: the check must not reject
// the shape the whole fix tells an author to write. A rule that fired on a single domain would make
// every custom settings payload unauthorable.
func TestLegacyPayloadValidator_OnePreferenceDomainPasses(t *testing.T) {
	t.Parallel()

	settings := mcxSettings(t, "com.example.only")

	if diags := validateBlockLegacyPayloads(t, legacyPayloadListValue(t, [2]string{mcxPayloadType, settings})); diags.HasError() {
		t.Errorf("the validator rejected a single preference domain: %v", diags.Errors())
	}
}

// TestLegacyPayloadValidator_NoPreferenceDomainsIsRefused pins the shape that cannot round-trip.
// Jamf discards an empty dictionary: a payload sent with `PayloadContent: {}` reads back carrying
// only the stamped metadata keys, so the read finds no settings, flattenBlockLegacyPayloads writes a
// null, and Terraform fails the apply with "Provider produced inconsistent result after apply".
// State cannot hold what the author wrote, whatever the provider stores for it, so the refusal has
// to arrive at plan time. The summary is the empty case's own, not the multi-domain one, so an
// operator reads the count that applies.
func TestLegacyPayloadValidator_NoPreferenceDomainsIsRefused(t *testing.T) {
	t.Parallel()

	settings := mcxSettings(t)

	for _, tc := range []struct {
		name  string
		diags func(*testing.T) diag.Diagnostics
	}{
		{
			name: "block carrier",
			diags: func(t *testing.T) diag.Diagnostics {
				t.Helper()
				return validateBlockLegacyPayloads(t, legacyPayloadListValue(t, [2]string{mcxPayloadType, settings}))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			diags := tc.diags(t)
			if !diags.HasError() {
				t.Fatalf("an empty preference dictionary produced no error: %v", diags)
			}
			if len(diags.Warnings()) != 0 {
				t.Errorf("the finding must be an error, not a warning: %v", diags.Warnings())
			}
			if len(diags.Errors()) != 1 {
				t.Fatalf("expected exactly 1 error, got %v", diags.Errors())
			}
			if summary := diags.Errors()[0].Summary(); summary != emptyPreferenceDictionarySummary {
				t.Errorf("summary = %q, want the empty case's own summary", summary)
			}
		})
	}
}

// TestLegacyPayloadValidator_AbsentPreferenceDictionaryStaysApplesFinding keeps the domain-count
// check out of the way of the one that was already there. A payload carrying no dictionary at all is
// a missing required key, which names the key and offers the escape hatch; reporting the domain
// count instead would replace a precise diagnostic with a vaguer one.
//
// Both count summaries are asserted absent, the empty one above all: an absent dictionary and an
// empty dictionary are one line apart in mcxPreferenceDomains, and conflating them would report
// Jamf discarding a dictionary the author never wrote.
func TestLegacyPayloadValidator_AbsentPreferenceDictionaryStaysApplesFinding(t *testing.T) {
	t.Parallel()

	diags := validateBlockLegacyPayloads(t, legacyPayloadListValue(t, [2]string{mcxPayloadType, `{}`}))
	if !diags.HasError() {
		t.Fatal("a custom settings payload with no preference dictionary produced no error")
	}
	for _, reported := range diags.Errors() {
		switch reported.Summary() {
		case severalPreferenceDomainsSummary, emptyPreferenceDictionarySummary:
			t.Errorf("a domain count was reported for a payload that carries no dictionary: %s", reported.Detail())
		}
	}
	if summary := diags.Errors()[0].Summary(); summary != "Legacy payload is missing a required setting" {
		t.Errorf("summary = %q, want Apple's missing-required-key finding", summary)
	}
}

// TestLegacyPayloadValidator_NullDomainIsNotADomain pins the count against the platform's own
// null-discard behaviour, which the rest of this pipeline already honours: pruneJSONNulls tolerates
// an authored null and legacyPayloadSettingsBehaviour promises an author their nulls can stay in
// configuration. Wire-probed on the EU environment, 2026-09-17. `PayloadContent` sent as
// {"com.example.kept": {...}, "com.example.nulled": null} read back carrying only the kept domain,
// so counting the null one refuses a configuration the platform stores as a single domain, and the
// diagnostic would name a domain that never reaches a device. One sent as
// {"com.example.onlynull": null} read back with no PayloadContent at all, which is the shape the
// empty case exists to refuse — so counting it as a domain lets the very failure that branch was
// written for through to the apply.
func TestLegacyPayloadValidator_NullDomainIsNotADomain(t *testing.T) {
	t.Parallel()

	settings := func(t *testing.T, content map[string]any) string {
		t.Helper()
		encoded, err := json.Marshal(map[string]any{mcxPreferenceDomainsKey: content})
		if err != nil {
			t.Fatalf("marshalling a custom settings payload: %v", err)
		}
		return string(encoded)
	}
	domain := map[string]any{"Forced": []any{map[string]any{"mcx_preference_settings": map[string]any{"A": true}}}}

	t.Run("one real domain beside a null one passes", func(t *testing.T) {
		t.Parallel()

		value := settings(t, map[string]any{"com.example.kept": domain, "com.example.nulled": nil})
		if diags := validateBlockLegacyPayloads(t, legacyPayloadListValue(t, [2]string{mcxPayloadType, value})); diags.HasError() {
			t.Errorf("the validator refused a payload the platform stores as one domain: %v", diags.Errors())
		}
	})

	t.Run("a single null domain is the empty case", func(t *testing.T) {
		t.Parallel()

		value := settings(t, map[string]any{"com.example.onlynull": nil})
		diags := validateBlockLegacyPayloads(t, legacyPayloadListValue(t, [2]string{mcxPayloadType, value}))
		if !diags.HasError() {
			t.Fatal("a payload whose only preference domain is null produced no error")
		}
		if summary := diags.Errors()[0].Summary(); summary != emptyPreferenceDictionarySummary {
			t.Errorf("summary = %q, want the empty-dictionary finding", summary)
		}
	})
}

// TestLegacyPayloadValidator_DomainCountAppliesToCustomSettingsOnly pins the payload-type guard,
// which is the only thing scoping this rule to the managed preferences envelope. Apple declares a
// top-level PayloadContent on other payload types, and com.apple.security.scep declares it as a
// dictionary of named keys rather than of preference domains — so without the guard a SCEP payload
// is refused for setting several "preference domains" that are really its own settings, and a
// single-key one takes a domain-keyed identity that rotates its stored identifier on every write.
func TestLegacyPayloadValidator_DomainCountAppliesToCustomSettingsOnly(t *testing.T) {
	t.Parallel()

	const scepPayloadType = "com.apple.security.scep"
	scep, err := json.Marshal(map[string]any{mcxPreferenceDomainsKey: map[string]any{
		"URL":     "https://scep.example.com/scep",
		"Name":    "Example CA",
		"Keysize": 2048,
	}})
	if err != nil {
		t.Fatalf("marshalling a SCEP payload: %v", err)
	}

	for _, reported := range validateBlockLegacyPayloads(t, legacyPayloadListValue(t, [2]string{scepPayloadType, string(scep)})).Errors() {
		switch reported.Summary() {
		case severalPreferenceDomainsSummary, emptyPreferenceDictionarySummary:
			t.Errorf("a preference-domain count was reported for %s: %s", scepPayloadType, reported.Detail())
		}
	}

	if got := legacyPayloadIdentity(scepPayloadType, map[string]any{mcxPreferenceDomainsKey: map[string]any{"URL": "https://scep.example.com/scep"}}); got != scepPayloadType {
		t.Errorf("legacyPayloadIdentity(%s) = %q, want the bare payload type", scepPayloadType, got)
	}
}

// TestMCXPreferenceDomains covers the reads no other test reaches: the case-folded key, a
// dictionary that is not one, and the multi-domain arm of legacyPayloadIdentity. The last is
// load-bearing on the read path alone — configuration can no longer carry a multi-domain payload,
// but a blueprint edited outside Terraform can, and it has to key on the bare type so the duplicate
// check can still see two of them in one block.
func TestMCXPreferenceDomains(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		payloadType string
		settings    map[string]any
		want        []string
		wantPresent bool
	}{
		{
			name:        "apple's spelling",
			payloadType: mcxPayloadType,
			settings:    map[string]any{mcxPreferenceDomainsKey: map[string]any{"com.example.b": map[string]any{}, "com.example.a": map[string]any{}}},
			want:        []string{"com.example.a", "com.example.b"},
			wantPresent: true,
		},
		{
			name:        "a miscased key still carries its domains",
			payloadType: mcxPayloadType,
			settings:    map[string]any{"payloadcontent": map[string]any{"com.example.a": map[string]any{}}},
			want:        []string{"com.example.a"},
			wantPresent: true,
		},
		{
			name:        "apple's spelling wins over a miscased sibling",
			payloadType: mcxPayloadType,
			settings:    map[string]any{mcxPreferenceDomainsKey: map[string]any{"com.example.correct": map[string]any{}}, "payloadcontent": map[string]any{"com.example.miscased": map[string]any{}}},
			want:        []string{"com.example.correct"},
			wantPresent: true,
		},
		{
			name:        "a dictionary that is not one",
			payloadType: mcxPayloadType,
			settings:    map[string]any{mcxPreferenceDomainsKey: "not-a-dictionary"},
			want:        nil,
			wantPresent: false,
		},
		{
			name:        "an absent dictionary is not an empty one",
			payloadType: mcxPayloadType,
			settings:    map[string]any{"PayloadDisplayName": "Custom Settings"},
			want:        nil,
			wantPresent: false,
		},
		{
			name:        "another payload type yields nothing",
			payloadType: "com.apple.security.scep",
			settings:    map[string]any{mcxPreferenceDomainsKey: map[string]any{"URL": "https://scep.example.com/scep"}},
			want:        nil,
			wantPresent: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, present := mcxPreferenceDomains(tc.payloadType, tc.settings)
			if present != tc.wantPresent {
				t.Errorf("present = %t, want %t", present, tc.wantPresent)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("domains = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestLegacyPayloadIdentity_FallsBackWithoutASingleDomain pins the read-path fallback. Two domains
// and none both key on the bare payload type, which is what leaves appendLegacyConfigProfile's
// duplicate check able to see two such payloads in one block and reject the second.
func TestLegacyPayloadIdentity_FallsBackWithoutASingleDomain(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		content map[string]any
	}{
		{name: "two domains", content: map[string]any{"com.example.a": map[string]any{}, "com.example.b": map[string]any{}}},
		{name: "no domains", content: map[string]any{}},
		{name: "only a null domain", content: map[string]any{"com.example.a": nil}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := legacyPayloadIdentity(mcxPayloadType, map[string]any{mcxPreferenceDomainsKey: tc.content})
			if got != mcxPayloadType {
				t.Errorf("identity = %q, want the bare payload type", got)
			}
		})
	}

	single := legacyPayloadIdentity(mcxPayloadType, map[string]any{mcxPreferenceDomainsKey: map[string]any{"com.example.a": map[string]any{}}})
	if want := mcxPayloadType + " (com.example.a)"; single != want {
		t.Errorf("identity = %q, want %q", single, want)
	}
}

// TestMCXPayloadTypeIsAppleDeclared is the tripwire for the payload type this whole rule keys on.
// Nothing else would notice a typo: mcxPreferenceDomains returns nothing for an unrecognised type,
// so a misspelled constant makes the rule silently inert rather than failing. The acceptance tests
// restate the spelling because they are an external test package and cannot read the constant, so
// they agree with themselves; this asserts it against Apple's generated table instead.
func TestMCXPayloadTypeIsAppleDeclared(t *testing.T) {
	t.Parallel()

	payload, ok := appleprofiles.Lookup(mcxPayloadType)
	if !ok {
		t.Fatalf("Apple's schema table declares no payload type %q", mcxPayloadType)
	}
	if _, declared := payload.Keys[mcxPreferenceDomainsKey]; !declared {
		t.Errorf("Apple's schema for %s declares no %s key", mcxPayloadType, mcxPreferenceDomainsKey)
	}
}

// TestLegacyPayloadValidator_SkipsUnknownSettings pins issue #484. Terraform validates before it
// plans, with module variables and each.key or each.value still unknown, and the validator used to
// read unknown settings as an empty payload and report every required key missing, failing a valid
// configuration on every plan. The validator must skip without a diagnostic and leave the check to
// the planning call, where the value is resolved.
func TestLegacyPayloadValidator_SkipsUnknownSettings(t *testing.T) {
	t.Parallel()

	t.Run("an unknown settings string", func(t *testing.T) {
		t.Parallel()

		elementType := legacyPayloadElementType()
		element, diags := types.ObjectValue(elementType.AttrTypes, map[string]attr.Value{
			"payload_type": types.StringValue(mcxPayloadType),
			"settings":     types.StringUnknown(),
		})
		if diags.HasError() {
			t.Fatalf("building a legacy payload element: %v", diags)
		}
		list, diags := types.ListValue(elementType, []attr.Value{element})
		if diags.HasError() {
			t.Fatalf("building the legacy payload list: %v", diags)
		}

		if diags := validateBlockLegacyPayloads(t, list); len(diags) != 0 {
			t.Errorf("unknown settings produced diagnostics: %v", diags)
		}
	})
}

// energySaverSettings is the settings body of the blueprint in issue #565: one converted from a
// classic Energy Saver profile, carrying the three Energy Saver dictionaries that profile set.
const energySaverSettings = `{
  "com.apple.EnergySaver.desktop.ACPower": {"Display Sleep Timer": 10, "Disk Sleep Timer": 10, "System Sleep Timer": 30, "Wake on LAN": 1},
  "com.apple.EnergySaver.portable.ACPower": {"Display Sleep Timer": 10, "System Sleep Timer": 30},
  "com.apple.EnergySaver.portable.BatteryPower": {"Display Sleep Timer": 5, "System Sleep Timer": 15}
}`

// TestLegacyPayloadValidator_MCXVariantPayloadTypes pins issue #565. Apple files the Energy Saver,
// Accounts, Mobility, Time Server, Wi-Fi and FileVault payloads as com.apple.MCX(<Variant>).yaml,
// each declaring the bare payload type com.apple.MCX, while Jamf's blueprints service keys them on
// the variant: com.apple.MCX.EnergySaver stores, and the bare type is refused with 400. SDK v1.12.0
// regenerated the table to key each file by its variant. Before that, config generated from a
// blueprint the platform already held failed `terraform validate` with "Unrecognised legacy payload
// type", leaving an imported blueprint unplannable. The bare type is now refused at plan, matching
// what the platform does at apply.
func TestLegacyPayloadValidator_MCXVariantPayloadTypes(t *testing.T) {
	t.Parallel()

	t.Run("the issue's Energy Saver payload validates", func(t *testing.T) {
		t.Parallel()

		list := legacyPayloadListValue(t, [2]string{"com.apple.MCX.EnergySaver", energySaverSettings})
		if diags := validateBlockLegacyPayloads(t, list); len(diags) != 0 {
			t.Errorf("com.apple.MCX.EnergySaver produced diagnostics: %v", diags)
		}
	})

	t.Run("every variant is a declared payload type", func(t *testing.T) {
		t.Parallel()

		for _, variant := range []string{"Accounts", "EnergySaver", "FileVault2", "Mobility", "TimeMachine", "TimeServer", "WiFi"} {
			if _, ok := appleprofiles.Lookup("com.apple.MCX." + variant); !ok {
				t.Errorf("Apple's schema table declares no payload type com.apple.MCX.%s", variant)
			}
		}
	})

	t.Run("the bare type is refused", func(t *testing.T) {
		t.Parallel()

		diags := validateBlockLegacyPayloads(t, legacyPayloadListValue(t, [2]string{"com.apple.MCX", energySaverSettings}))
		if len(diags.Errors()) != 1 || diags.Errors()[0].Summary() != "Unrecognised legacy payload type" {
			t.Errorf("bare com.apple.MCX: want one %q error, got %v", "Unrecognised legacy payload type", diags)
		}
	})
}

// wifiSettings renders the Wi-Fi payload TestAccResource_Blueprint_LegacyPayloads_RedactedCredentials
// applies, with the three credentials the platform returns redacted set to the given values.
func wifiSettings(t *testing.T, password, userName, userPassword string) string {
	t.Helper()

	encoded, err := json.Marshal(map[string]any{
		"SSID_STR":       "EXAMPLE-CORP",
		"EncryptionType": "WPA2",
		"AutoJoin":       true,
		"Password":       password,
		"EAPClientConfiguration": map[string]any{
			"AcceptEAPTypes": []any{25},
			"UserName":       userName,
			"UserPassword":   userPassword,
			"OuterIdentity":  "anonymous",
		},
	})
	if err != nil {
		t.Fatalf("marshalling a Wi-Fi payload: %v", err)
	}
	return string(encoded)
}

// redactedLegacyPayloads runs the redaction check over a block's legacy payload list and returns its
// diagnostics.
func redactedLegacyPayloads(list types.List) diag.Diagnostics {
	var diags diag.Diagnostics
	appendLegacyPayloadRedactedProblems(context.Background(), &diags, list, legacyPayloadsListPath())
	return diags
}

// TestLegacyPayloadValidator_RedactedValueIsRefused pins issue #605. The platform returns a Wi-Fi
// Password, and EAPClientConfiguration's UserName and UserPassword, as a run of asterisks, so an
// imported blueprint and configuration generated from it carry the asterisks. restoreRedactedValues
// then restores the authored asterisks onto the wire ones and the plan settles, and the next write
// stores them as the credential. Each redacted value must be its own error on the payload's
// settings, naming the payload type and the setting's path, and nothing else may fire for a payload
// that is otherwise clean.
func TestLegacyPayloadValidator_RedactedValueIsRefused(t *testing.T) {
	t.Parallel()

	const redacted = "**********"
	const payloadType = "com.apple.wifi.managed"

	diags := redactedLegacyPayloads(legacyPayloadListValue(t, [2]string{payloadType, wifiSettings(t, redacted, redacted, redacted)}))

	if len(diags.Warnings()) != 0 {
		t.Errorf("the finding must be an error, not a warning: %v", diags.Warnings())
	}
	errs := diags.Errors()
	if len(errs) != 3 {
		t.Fatalf("expected 3 errors, one per redacted value, got %v", errs)
	}

	wantPath := legacyPayloadsListPath().AtListIndex(0).AtName("settings")
	for i, setting := range []string{"EAPClientConfiguration.UserName", "EAPClientConfiguration.UserPassword", "Password"} {
		reported := errs[i]
		if reported.Summary() != redactedValueSummary {
			t.Errorf("error %d summary = %q, want %q", i, reported.Summary(), redactedValueSummary)
		}
		if !strings.HasPrefix(reported.Detail(), setting+" in this "+payloadType+" payload") {
			t.Errorf("error %d does not name %s in %s: %s", i, setting, payloadType, reported.Detail())
		}
		if !strings.Contains(reported.Detail(), "Replace them with the real value") {
			t.Errorf("error %d does not tell the operator to replace the value: %s", i, reported.Detail())
		}
		withPath, ok := reported.(diag.DiagnosticWithPath)
		if !ok {
			t.Fatalf("error %d is not an attribute error carrying a path: %T", i, reported)
		}
		if !withPath.Path().Equal(wantPath) {
			t.Errorf("error %d path = %s, want %s", i, withPath.Path(), wantPath)
		}
	}
}

// TestLegacyPayloadValidator_RealCredentialPasses is the other half of issue #605: the check must
// not reject the configuration the error tells an operator to write, nor a short run of asterisks
// isRedacted does not trust as the placeholder.
func TestLegacyPayloadValidator_RealCredentialPasses(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		password string
	}{
		{name: "a real credential", password: "not-a-real-psk-abc123"},
		{name: "three asterisks", password: "***"},
		{name: "asterisks around text", password: "**psk**"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			settings := wifiSettings(t, tc.password, "svc-wifi", "not-a-real-password-abc123")
			if diags := redactedLegacyPayloads(legacyPayloadListValue(t, [2]string{"com.apple.wifi.managed", settings})); len(diags) != 0 {
				t.Errorf("a payload with no redacted value produced diagnostics: %v", diags)
			}
		})
	}
}

// TestRedactedSettingPaths pins the paths a redaction finding names. They are spelled the way
// appleprofiles.Problem.Path and discardedSettingsPaths spell them, so an operator reads one
// notation across every legacy payload diagnostic, and they come back in key order so that the
// diagnostics are stable across plans.
func TestRedactedSettingPaths(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		settings string
		want     []string
	}{
		{name: "top level", settings: `{"Password":"**********","SSID_STR":"X"}`, want: []string{"Password"}},
		{name: "nested", settings: `{"EAPClientConfiguration":{"UserPassword":"****"}}`, want: []string{"EAPClientConfiguration.UserPassword"}},
		{name: "array entry", settings: `{"Accounts":[{"Password":"x"},{"Password":"**********"}]}`, want: []string{"Accounts[1].Password"}},
		{name: "array of strings", settings: `{"Secrets":["a","**********"]}`, want: []string{"Secrets[1]"}},
		{name: "key order", settings: `{"b":"****","a":"****"}`, want: []string{"a", "b"}},
		{name: "nothing redacted", settings: `{"Password":"***","Count":4,"Flag":true,"Empty":null}`, want: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var settings map[string]any
			if err := json.Unmarshal([]byte(tc.settings), &settings); err != nil {
				t.Fatalf("decoding settings: %v", err)
			}
			if got := redactedSettingPaths(settings, ""); !slices.Equal(got, tc.want) {
				t.Errorf("redactedSettingPaths = %q, want %q", got, tc.want)
			}
		})
	}
}

// rawComponentElementType is the object type of one raw_component element.
func rawComponentElementType() types.ObjectType {
	return types.ObjectType{AttrTypes: map[string]attr.Type{
		"identifier":    types.StringType,
		"configuration": types.MapType{ElemType: types.StringType},
	}}
}

// rawComponentSetValue builds a block's raw_component set, so a test can drive ValidateSet the way
// the framework does.
func rawComponentSetValue(t *testing.T, components ...ComponentModel) types.Set {
	t.Helper()

	set, diags := types.SetValueFrom(context.Background(), rawComponentElementType(), components)
	if diags.HasError() {
		t.Fatalf("building the raw_component set: %v", diags)
	}
	return set
}

// rawLegacyProfile returns a raw_component holding a legacy configuration profile whose
// payloadContent is the given payloads, each a payload type and its settings JSON, written the way
// an author spells one with jsonencode.
func rawLegacyProfile(t *testing.T, payloads ...[2]string) ComponentModel {
	t.Helper()

	content := make([]any, 0, len(payloads))
	for _, payload := range payloads {
		var settings map[string]any
		if err := json.Unmarshal([]byte(payload[1]), &settings); err != nil {
			t.Fatalf("decoding settings: %v", err)
		}
		settings["payloadType"] = payload[0]
		content = append(content, settings)
	}
	encoded, err := json.Marshal(content)
	if err != nil {
		t.Fatalf("encoding payloadContent: %v", err)
	}
	return ComponentModel{
		Identifier: types.StringValue(legacyConfigProfileIdentifier),
		Configuration: types.MapValueMust(types.StringType, map[string]attr.Value{
			"payloadDisplayName": types.StringValue("Wi-Fi"),
			"payloadContent":     types.StringValue(string(encoded)),
		}),
	}
}

// rawComponentsSetPath is the path the raw_component validator tests run under.
func rawComponentsSetPath() path.Path {
	return path.Root("component_blocks").AtListIndex(0).AtName("raw_component")
}

// validateRawComponents runs the raw_component validator over a value and returns its diagnostics.
func validateRawComponents(set types.Set) diag.Diagnostics {
	var diags diag.Diagnostics
	appendRawComponentRedactedProblems(context.Background(), &diags, set, rawComponentsSetPath())
	return diags
}

// TestRawComponentValidator_RedactedLegacyProfileValueIsRefused pins issue #605 for a legacy
// configuration profile authored as a raw_component, the escape hatch from legacy_payloads. Jamf
// redacts its credentials the same way, and mapStepComponents restores an authored placeholder onto
// the wire one, so a placeholder carried across from an imported blueprint must be refused here as
// it is in legacy_payloads. Each finding reuses that wording and names the payload's position in
// payloadContent, because the protocol cannot point Terraform at a value inside a set element.
func TestRawComponentValidator_RedactedLegacyProfileValueIsRefused(t *testing.T) {
	t.Parallel()

	const redacted = "**********"
	const payloadType = "com.apple.wifi.managed"

	set := rawComponentSetValue(t, rawLegacyProfile(t,
		[2]string{payloadType, wifiSettings(t, "not-a-real-psk-abc123", "svc-wifi", "not-a-real-password-abc123")},
		[2]string{payloadType, wifiSettings(t, redacted, redacted, redacted)},
	))
	diags := validateRawComponents(set)

	if len(diags.Warnings()) != 0 {
		t.Errorf("the finding must be an error, not a warning: %v", diags.Warnings())
	}
	errs := diags.Errors()
	if len(errs) != 3 {
		t.Fatalf("expected 3 errors, one per redacted value in the second payload, got %v", errs)
	}

	wantPath := rawComponentsSetPath().AtSetValue(set.Elements()[0]).AtName("configuration")
	for i, setting := range []string{"EAPClientConfiguration.UserName", "EAPClientConfiguration.UserPassword", "Password"} {
		reported := errs[i]
		if reported.Summary() != redactedValueSummary {
			t.Errorf("error %d summary = %q, want %q", i, reported.Summary(), redactedValueSummary)
		}
		if want := "payloadContent[1]." + setting + " in this " + payloadType + " payload"; !strings.HasPrefix(reported.Detail(), want) {
			t.Errorf("error %d does not start %q: %s", i, want, reported.Detail())
		}
		withPath, ok := reported.(diag.DiagnosticWithPath)
		if !ok {
			t.Fatalf("error %d is not an attribute error carrying a path: %T", i, reported)
		}
		if !withPath.Path().Equal(wantPath) {
			t.Errorf("error %d path = %s, want %s", i, withPath.Path(), wantPath)
		}
	}
}

// TestRawComponentValidator_LeavesOtherConfigurationsAlone is the other half: a real credential
// passes, only the legacy profile is checked because it is the only component found redacted, and a
// configuration Terraform has yet to compute is left for the second validation pass.
func TestRawComponentValidator_LeavesOtherConfigurationsAlone(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		component ComponentModel
	}{
		{
			name:      "a real credential",
			component: rawLegacyProfile(t, [2]string{"com.apple.wifi.managed", wifiSettings(t, "not-a-real-psk-abc123", "svc-wifi", "not-a-real-password-abc123")}),
		},
		{
			name: "another component",
			component: ComponentModel{
				Identifier:    types.StringValue("com.example.component"),
				Configuration: types.MapValueMust(types.StringType, map[string]attr.Value{"secret": types.StringValue("**********")}),
			},
		},
		{
			name: "unknown configuration",
			component: ComponentModel{
				Identifier:    types.StringValue(legacyConfigProfileIdentifier),
				Configuration: types.MapUnknown(types.StringType),
			},
		},
		{
			name: "unknown payloadContent",
			component: ComponentModel{
				Identifier:    types.StringValue(legacyConfigProfileIdentifier),
				Configuration: types.MapValueMust(types.StringType, map[string]attr.Value{"payloadContent": types.StringUnknown()}),
			},
		},
		{
			name: "unknown identifier",
			component: ComponentModel{
				Identifier:    types.StringUnknown(),
				Configuration: rawLegacyProfile(t, [2]string{"com.apple.wifi.managed", wifiSettings(t, "**********", "svc-wifi", "x")}).Configuration,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if diags := validateRawComponents(rawComponentSetValue(t, tc.component)); len(diags) != 0 {
				t.Errorf("expected no diagnostics, got %v", diags)
			}
		})
	}
}
