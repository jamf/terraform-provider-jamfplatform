// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package blueprint

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	appleprofiles "github.com/jamf/jamfplatform-go-sdk/appleschemas/profiles"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/helpers"
)

// legacyPayloadSchemaValidator checks each legacy payload against Apple's declared payload keys
// during plan, so the three ways Jamf refuses or rewrites a payload are caught before an apply:
// a value of the wrong type or a missing required key fails the write outright, and a miscased key
// is stored under Apple's spelling, leaving configuration and state permanently apart.
//
// Every finding is an error. Jamf accepts a payload carrying an unrecognised key, reports success
// and discards the key, so a warning would leave the operator with a payload that silently never
// applies — the same reasoning as the SDK's appleschemas/declarations. The escape hatch is the same
// too, but it is per block rather than per payload: appendLegacyConfigProfile folds every payload in
// a block into one com.jamf.ddm-configuration-profile component, so a partial move is rejected by
// rawComponentOverlapDiags rather than written as two copies of that component. The embedded tables
// are refreshed daily so that erroring on an unrecognised name cannot block a working configuration
// for long, and a finding that the snapshot could explain says so and names it. See
// the SDK's appleschemas/profiles.
//
// It also carries the one rule Apple's schemas cannot express: a custom settings payload sets
// exactly one preference domain. A Mac applies one of several and drops the others, and Jamf
// discards an empty dictionary. See appendMCXDomainProblems.
//
// The redaction placeholder is not checked here: whether a configured placeholder is a problem
// depends on whether component_blocks is being written, which only ModifyPlan can tell by comparing
// with state. See redactedValueProblems.
//
// A payload whose settings are not yet known is skipped silently. Terraform calls validators twice
// during a plan: first while validating, when module variables and each.key or each.value are still
// unknown, and again while planning, with those values resolved. Reading an unknown as empty would
// report every required key missing on the first call and fail a configuration that is valid. A value
// still unknown on the second call is known only at apply, and uncheckedPayloadWarnings reports that
// from ModifyPlan, which the validate step never reaches.
type legacyPayloadSchemaValidator struct{}

// blockLegacyPayloadSchemaValidator validates a component block's typed legacy payload list, whose
// settings arrive as JSON object strings.
func blockLegacyPayloadSchemaValidator() validator.List {
	return legacyPayloadSchemaValidator{}
}

func (v legacyPayloadSchemaValidator) Description(ctx context.Context) string {
	return v.MarkdownDescription(ctx)
}

func (v legacyPayloadSchemaValidator) MarkdownDescription(context.Context) string {
	_, release := appleprofiles.Provenance()
	return fmt.Sprintf(
		"each payload's settings must match Apple's declared keys for its payload type (schemas from %s) and a custom settings payload must set exactly one preference domain",
		release,
	)
}

// ValidateList checks a block's legacy payload list.
func (v legacyPayloadSchemaValidator) ValidateList(ctx context.Context, req validator.ListRequest, resp *validator.ListResponse) {
	if !helpers.IsConfiguredValue(req.ConfigValue) {
		return
	}

	var payloads []BlockLegacyPayloadModel
	diags := req.ConfigValue.ElementsAs(ctx, &payloads, false)
	if diags.HasError() {
		// An element still unknown at plan time cannot be validated; the wire will decide.
		return
	}

	for i, payload := range payloads {
		entry := req.Path.AtListIndex(i)
		if !helpers.IsConfiguredValue(payload.PayloadType) || payload.Settings.IsUnknown() {
			continue
		}

		var settings map[string]any
		if helpers.IsConfiguredValue(payload.Settings) && payload.Settings.ValueString() != "" {
			if err := json.Unmarshal([]byte(payload.Settings.ValueString()), &settings); err != nil {
				// collectBlockLegacyPayloads reports unparseable settings; nothing to add here.
				continue
			}
		}

		appendPayloadProblems(&resp.Diagnostics, payload.PayloadType.ValueString(), settings, entry, entry.AtName("payload_type"), entry.AtName("settings"))
		appendMCXDomainProblems(&resp.Diagnostics, payload.PayloadType.ValueString(), settings, entry.AtName("settings"))
	}
}

// redactedValueSummary is the summary appendRedactedValueProblems reports under.
const redactedValueSummary = "Legacy payload setting holds a redacted value"

// appendRedactedValueProblems reports every setting whose configured value is the run of asterisks
// the platform returns in place of a credential (see isRedacted), naming the payload type and the
// setting's path. at prefixes that path when the payload sits inside a larger value, as it does in a
// raw_component's payloadContent, and is empty when settingsPath already points at the payload.
//
// The placeholder reaches configuration through import and through `-generate-config-out` (issue
// #605). restoreRedactedValues has no authored value to put back on either path, so state keeps what
// the platform returned, and configuration generated from that state carries it as if it were the
// credential. Applied unchanged, that configuration plans no change at first, because it matches
// state. The next write of the blueprint for any other reason then sends the placeholder back.
// Whether the platform stores it literally or keeps the existing credential cannot be read back
// (every read is redacted), so the provider assumes the worse case. Nothing on the read side can
// tell the operator, because restoreRedactedValues substitutes an authored placeholder for the wire
// one and the plan settles.
//
// It is an error rather than a warning for the same reason as appendPayloadProblems: the outcome it
// prevents is a green apply that breaks the payload on the device. It runs over legacy payload
// settings only, in legacy_payloads and in a raw_component (see redactedValueProblems),
// because those are the only settings the provider restores a redaction for, and it recognises the
// value rather than a list of keys for the reason redactionSentinel gives. Its findings sit beside
// the schema and preference-domain findings and change neither.
func appendRedactedValueProblems(diags *diag.Diagnostics, payloadType string, settings map[string]any, at string, settingsPath path.Path) {
	for _, settingPath := range redactedSettingPaths(settings, at) {
		diags.AddAttributeError(
			settingsPath,
			redactedValueSummary,
			fmt.Sprintf(
				"%s in this %s payload holds the asterisks Jamf shows in place of a credential. "+
					"An imported blueprint and a generated configuration carry them because the real value cannot "+
					"be read back. Replace them with the real value. Left unchanged, the asterisks could be saved "+
					"as the credential the next time the blueprint is written.",
				settingPath, payloadType,
			),
		)
	}
}

// redactedValueProblems refuses Jamf's redaction placeholder anywhere the provider would write it,
// from ModifyPlan. It runs on create, and on an update only when component_blocks differs from state
// (see componentBlocksChanged), because an update that leaves the blocks alone does not send steps
// and so cannot store the placeholder (issue #645). A placeholder that equals what state holds is
// therefore accepted, which is how an imported blueprint is renamed or re-scoped without first
// supplying credentials it is not changing.
//
// It belongs in ModifyPlan rather than in a schema validator because a validator sees configuration
// alone and cannot compare with state. The configuration is read with GetAttribute, value by value,
// for the reason uncheckedPayloadWarnings gives.
func redactedValueProblems(ctx context.Context, config tfsdk.Config) diag.Diagnostics {
	var diags diag.Diagnostics

	blocksPath := path.Root("component_blocks")
	var blocks types.List
	if d := config.GetAttribute(ctx, blocksPath, &blocks); d.HasError() || !helpers.IsConfiguredValue(blocks) {
		return diags
	}
	for i, element := range blocks.Elements() {
		block, ok := element.(types.Object)
		if !ok || !helpers.IsConfiguredValue(block) {
			continue
		}
		blockPath := blocksPath.AtListIndex(i)
		attrs := block.Attributes()
		if list, ok := attrs["legacy_payloads"].(types.List); ok {
			appendLegacyPayloadRedactedProblems(ctx, &diags, list, blockPath.AtName("legacy_payloads"))
		}
		if set, ok := attrs["raw_component"].(types.Set); ok {
			appendRawComponentRedactedProblems(ctx, &diags, set, blockPath.AtName("raw_component"))
		}
	}

	return diags
}

// appendLegacyPayloadRedactedProblems reports the redacted settings of a block's typed legacy
// payload list, each on its payload's settings attribute.
func appendLegacyPayloadRedactedProblems(ctx context.Context, diags *diag.Diagnostics, list types.List, at path.Path) {
	if !helpers.IsConfiguredValue(list) {
		return
	}
	var payloads []BlockLegacyPayloadModel
	if d := list.ElementsAs(ctx, &payloads, false); d.HasError() {
		return
	}
	for i, payload := range payloads {
		if !helpers.IsConfiguredValue(payload.PayloadType) || !helpers.IsConfiguredValue(payload.Settings) || payload.Settings.ValueString() == "" {
			continue
		}
		var settings map[string]any
		if err := json.Unmarshal([]byte(payload.Settings.ValueString()), &settings); err != nil {
			continue
		}
		entry := at.AtListIndex(i)
		appendRedactedValueProblems(diags, payload.PayloadType.ValueString(), settings, "", entry.AtName("settings"))
	}
}

// appendRawComponentRedactedProblems reports Jamf's redaction placeholder in a legacy configuration
// profile authored as a raw_component, for the reason appendRedactedValueProblems gives. A legacy
// profile moved out of legacy_payloads to skip the Apple schema checks still has its credentials
// restored on read (see mapStepComponents), so a placeholder carried across from an imported
// blueprint would settle the plan in the same way. Every other raw component is left alone, because
// only this one is known to come back redacted; the probe mapStepComponents records read an Apple
// declarations component's Password key back in the clear.
//
// The configuration is decoded the way collectBlockComponents writes it, so each payload is the one
// the platform is sent, and a finding names the payload's position in payloadContent. The error is
// addressed to the set element's configuration; the protocol cannot carry a path into a set
// element, so Terraform highlights raw_component itself, and the position in the detail is what
// locates the value. A component whose identifier or configuration is not yet known is skipped, for
// the reason legacyPayloadSchemaValidator gives.
func appendRawComponentRedactedProblems(ctx context.Context, diags *diag.Diagnostics, set types.Set, at path.Path) {
	if !helpers.IsConfiguredValue(set) {
		return
	}

	for _, element := range set.Elements() {
		object, ok := element.(types.Object)
		if !ok || !helpers.IsConfiguredValue(object) {
			continue
		}
		var component ComponentModel
		if d := object.As(ctx, &component, basetypes.ObjectAsOptions{}); d.HasError() {
			continue
		}
		if component.Identifier.ValueString() != legacyConfigProfileIdentifier || !helpers.IsConfiguredValue(component.Configuration) {
			continue
		}
		configuration, d := rawConfigurationObject(ctx, component.Configuration)
		if d.HasError() {
			continue
		}

		payloads, _ := configuration["payloadContent"].([]any)
		for i, entry := range payloads {
			payload, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			payloadType, _ := payload["payloadType"].(string)
			appendRedactedValueProblems(diags, payloadType, payload, fmt.Sprintf("payloadContent[%d]", i), at.AtSetValue(element).AtName("configuration"))
		}
	}
}

// redactedSettingPaths returns the path of every redacted value under value, in key order, spelled
// the way appleprofiles.Problem.Path and discardedSettingsPaths spell one: dotted keys, with array
// entries indexed.
func redactedSettingPaths(value any, at string) []string {
	switch typed := value.(type) {
	case map[string]any:
		var paths []string
		for _, key := range slices.Sorted(maps.Keys(typed)) {
			child := key
			if at != "" {
				child = at + "." + key
			}
			paths = append(paths, redactedSettingPaths(typed[key], child)...)
		}
		return paths
	case []any:
		var paths []string
		for i, entry := range typed {
			paths = append(paths, redactedSettingPaths(entry, fmt.Sprintf("%s[%d]", at, i))...)
		}
		return paths
	default:
		if isRedacted(value) {
			return []string{at}
		}
		return nil
	}
}

// appendMCXDomainProblems reports a custom settings payload that sets any number of preference
// domains other than one, which Apple's schemas cannot catch and Jamf does not report.
//
// The dictionary the domains sit under is a declared free-form (wildcard) dictionary, so
// appleprofiles.Validate stops descending at it and everything below is passthrough — correctly,
// because Jamf stores whatever arrives there and a device honours it. What neither side checks is
// how many domains arrived, and each count off one has its own wire evidence.
//
// More than one is lost on the device. Wire probing on macOS 26.6 on 2026-09-17 found a payload
// storing several applies exactly one and discards the rest: the deploy reports SUCCEEDED,
// com.apple.ManagedClient logs nothing, and which domain survived was not predictable across two
// probes. Splitting the same domains one per payload applied all of them, which is what the Jamf Pro
// profile editor produces. Nothing else would catch it: a discarded domain is discarded by the
// device rather than by the service, so the stored blueprint round-trips, every plan settles, and
// appendLegacyPayloadDiscardWarnings sees nothing missing. That is why it is an error rather than a
// warning — a green apply delivering two of three domains is the outcome the check exists to
// prevent.
//
// None at all is lost on the wire. Jamf discards an empty dictionary: wire probing on the EU
// environment on 2026-09-17 sent a payload carrying `PayloadContent: {}` and read it back with the
// stamped metadata keys and no PayloadContent at all. The read then finds no settings,
// flattenBlockLegacyPayloads writes a null, and Terraform fails the apply with an inconsistent
// result. The shape cannot round-trip whatever the provider stores for it, so it has to be refused
// before the write. It carries its own summary so an operator reads the count that applies rather
// than the other one.
//
// An absent dictionary is appleprofiles.Validate's to report as a missing required key, and this
// check stays out of its way: mcxPreferenceDomains reports whether the dictionary exists at all,
// which is what separates an absent one from an empty one. A null-valued domain is not one either,
// for the reason mcxPreferenceDomains gives.
//
// The rule is not a macOS workaround, and the distinction matters because the device evidence above
// is macOS 26.6 alone and says nothing about iOS. One domain per payload is the shape the Jamf Pro
// profile editor produces on every platform, so it is the shape the platform's own tooling, its
// stored blueprints and any operator reading either will agree on. The macOS observation is why a
// multi-domain payload is actively harmful rather than merely unidiomatic; editor parity is why the
// rule holds regardless of what a device does with it.
//
// The detail says "This payload" because settingsPath already points at the element.
func appendMCXDomainProblems(diags *diag.Diagnostics, payloadType string, settings map[string]any, settingsPath path.Path) {
	domains, present := mcxPreferenceDomains(payloadType, settings)
	if !present || len(domains) == 1 {
		return
	}

	const subject = "This payload"

	if len(domains) == 0 {
		diags.AddAttributeError(
			settingsPath,
			"Custom settings payload sets no preference domain",
			subject+" sets no preference domain under PayloadContent. The platform discards an empty "+
				"dictionary, so the payload cannot be stored and the apply fails. Set one preference domain, "+
				"or remove the payload. A domain set to null counts as none, because the platform drops it "+
				"before storing.",
		)
		return
	}

	diags.AddAttributeError(
		settingsPath,
		"Custom settings payload sets more than one preference domain",
		fmt.Sprintf(
			"%s sets %d preference domains: %s. A Mac applies one and drops the rest without reporting it, "+
				"and you cannot predict which one it keeps. Write one payload per preference domain, as the "+
				"Jamf Pro profile editor does. A component block may carry as many custom settings payloads "+
				"as it has domains.",
			subject, len(domains), strings.Join(domains, ", "),
		),
	)
}

// appendPayloadProblems runs one payload through the schema table and turns each problem into a
// diagnostic. Every problem is an error, because Jamf was observed to refuse or silently rewrite
// each of these writes; a problem the embedded snapshot could explain
// (appleprofiles.Problem.StaleTableSuspect) additionally names the snapshot and the escape hatch,
// which is what distinguishes the two classes rather than the severity. validators_test.go pins
// that split, since nothing else in the package would fail if a finding became advisory again.
func appendPayloadProblems(diags *diag.Diagnostics, payloadType string, settings map[string]any, payloadPath, typePath, settingsPath path.Path) {
	problems := appleprofiles.Validate(payloadType, settings)
	if len(problems) == 0 {
		return
	}

	for _, problem := range problems {
		target := settingsPath
		summary := "Legacy payload setting does not match Apple's schema"
		switch problem.Kind {
		case appleprofiles.UnknownPayloadType, appleprofiles.MiscasedPayloadType:
			target = typePath
			summary = "Unrecognised legacy payload type"
		case appleprofiles.MissingRequiredKey:
			target = payloadPath
			summary = "Legacy payload is missing a required setting"
		}

		detail := problem.Detail
		if problem.Path != "" {
			detail = problem.Path + ": " + detail
		}
		if problem.StaleTableSuspect() {
			detail += fmt.Sprintf(
				" The provider's schemas come from apple/device-management %s. If Apple has published this since,"+
					" upgrade the provider; to deliver these payloads without these checks, move every legacy payload"+
					" in the same block to a single raw_component with identifier com.jamf.ddm-configuration-profile."+
					" The platform stores a block's legacy payloads as one component, so move them all or leave"+
					" them all here.",
				appleprofiles.ProvenanceSummary(),
			)
		}
		diags.AddAttributeError(target, summary, detail)
	}
}
