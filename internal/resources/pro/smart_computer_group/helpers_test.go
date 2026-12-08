// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package smart_computer_group

import (
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/criteria"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/progroups"
)

// patchCriterion is the issue #606 shape: a patch reporting criterion naming a
// title the tenant has no patch software title for.
func patchCriterion() criteria.CriterionModel {
	return criterion(progroups.PatchReportingCriterionPrefix+"Placeholder Title", "is", "Latest Version")
}

// TestMissingCriteria_ReportsEveryCriterionOfAGroupStoredWithNone is issue #606
// itself: the fallback stored the group with no criteria at all, so every
// written criterion is missing, the unrelated one included.
func TestMissingCriteria_ReportsEveryCriterionOfAGroupStoredWithNone(t *testing.T) {
	written := []criteria.CriterionModel{patchCriterion(), criterion("Model", "like", "MacBook")}

	if got := missingCriteria(written, nil); !slices.Equal(got, []int{0, 1}) {
		t.Errorf("expected both criteria missing, got %v", got)
	}
}

// TestMissingCriteria_ReportsOnlyWhatWasLost pins that a group which kept some
// criteria names only the ones it lost, whatever position they held, and that a
// duplicate criterion is matched once per stored copy.
func TestMissingCriteria_ReportsOnlyWhatWasLost(t *testing.T) {
	model := criterion("Model", "like", "MacBook")
	written := []criteria.CriterionModel{model, patchCriterion(), model}
	stored := []criteria.CriterionModel{model}

	if got := missingCriteria(written, stored); !slices.Equal(got, []int{1, 2}) {
		t.Errorf("expected the patch criterion and the second copy missing, got %v", got)
	}
}

// TestMissingCriteria_NothingMissingWhenTheCountHolds pins the gate: equal
// counts report nothing, so an ordinary write, a write of no criteria and the
// `criteria = []` clear cost no comparison and raise no error.
func TestMissingCriteria_NothingMissingWhenTheCountHolds(t *testing.T) {
	written := []criteria.CriterionModel{criterion("Model", "like", "MacBook")}
	joined := written[0]
	joined.AndOr = types.StringValue("or")

	cases := map[string]struct{ written, stored []criteria.CriterionModel }{
		"every criterion stored":    {written, written},
		"a join stored differently": {written, []criteria.CriterionModel{joined}},
		"no criteria written":       {nil, nil},
		"the empty list clear":      {[]criteria.CriterionModel{}, nil},
	}
	for label, tc := range cases {
		t.Run(label, func(t *testing.T) {
			if got := missingCriteria(tc.written, tc.stored); got != nil {
				t.Errorf("expected nothing missing, got %v", got)
			}
		})
	}
}

// TestMissingCriteria_IgnoresTheWhitespaceTheOlderInterfaceTrims pins that a
// criterion the fallback stored with its outer whitespace removed (issue #517)
// counts as stored rather than lost.
func TestMissingCriteria_IgnoresTheWhitespaceTheOlderInterfaceTrims(t *testing.T) {
	written := []criteria.CriterionModel{criterion("Model ", "like", " MacBook"), patchCriterion()}
	stored := []criteria.CriterionModel{criterion("Model", "like", "MacBook")}

	if got := missingCriteria(written, stored); !slices.Equal(got, []int{1}) {
		t.Errorf("expected only the patch criterion missing, got %v", got)
	}
}

// TestCriteriaNotSavedDetail_NamesTheCriterionAndTheCause pins the message
// issue #606 asked for: what Jamf Pro kept, which criterion it left out, why it
// drops a patch reporting criterion, and that a group with no criteria holds
// every computer.
func TestCriteriaNotSavedDetail_NamesTheCriterionAndTheCause(t *testing.T) {
	authored := []criteria.CriterionModel{patchCriterion()}
	detail := criteriaNotSavedDetail(authored, []int{0}, 0)

	for _, want := range []string{
		"0 of its 1 criteria",
		`"Patch Reporting: Placeholder Title" is "Latest Version"`,
		"no patch software title has that name",
		"contains every computer",
	} {
		if !strings.Contains(detail, want) {
			t.Errorf("detail must contain %q, got:\n%s", want, detail)
		}
	}
}

// TestCriteriaNotSavedDetail_OmitsWhatDoesNotApply pins that the patch
// reporting explanation and the every-computer warning appear only when they
// are true of this shortfall.
func TestCriteriaNotSavedDetail_OmitsWhatDoesNotApply(t *testing.T) {
	authored := []criteria.CriterionModel{criterion("Model", "like", "MacBook"), criterion("Computer Name", "like", "lab")}
	detail := criteriaNotSavedDetail(authored, []int{1}, 1)

	if strings.Contains(detail, "patch software title") {
		t.Errorf("no patch reporting criterion was left out, got:\n%s", detail)
	}
	if strings.Contains(detail, "every computer") {
		t.Errorf("the group kept a criterion, got:\n%s", detail)
	}
	if !strings.Contains(detail, `"Computer Name" like "lab"`) || strings.Contains(detail, `"Model"`) {
		t.Errorf("only the missing criterion must be named, got:\n%s", detail)
	}
}

// TestCriteriaNotSavedDiagnostic_IsAnErrorOnCriteria pins the severity and the
// attribute the error points at, and that the outcome sentence follows the
// detail.
func TestCriteriaNotSavedDiagnostic_IsAnErrorOnCriteria(t *testing.T) {
	d := criteriaNotSavedDiagnostic("the detail", "the outcome")

	if d.Severity() != diag.SeverityError {
		t.Errorf("expected an error, got %v", d.Severity())
	}
	withPath, ok := d.(diag.DiagnosticWithPath)
	if !ok || !withPath.Path().Equal(path.Root("criteria")) {
		t.Errorf("the error must point at criteria, got %#v", d)
	}
	if d.Detail() != "the detail\n\nthe outcome" {
		t.Errorf("unexpected detail %q", d.Detail())
	}
}

// TestSmartComputerGroupReflectsPlan_NeverSettlesOnAShortRead pins why the
// read-back runs to its bound before a shortfall is reported: a read holding
// fewer criteria than were written does not settle, because on Jamf Pro 11.32.0
// the stale first read after an update that adds criteria is short in the same
// way.
func TestSmartComputerGroupReflectsPlan_NeverSettlesOnAShortRead(t *testing.T) {
	description := ""
	siteID := progroups.NoSiteID
	plan := SmartComputerGroupResourceModel{
		Name:        types.StringValue("placeholder group"),
		Description: types.StringValue(description),
		SiteID:      types.StringValue(siteID),
	}
	written := []criteria.CriterionModel{criterion("Model", "like", "MacBook")}
	written[0].Priority = types.Int64Unknown()

	short := &pro.SmartComputerGroupV3{Name: "placeholder group", Description: &description, SiteID: &siteID}
	if smartComputerGroupReflectsPlan(plan, written, short) {
		t.Error("a read missing a written criterion must not settle")
	}

	full := []pro.ComputerSmartGroupCriteriaV2{{Name: "Model", SearchType: "like", Value: "MacBook", AndOr: "and", Priority: 0}}
	short.Criteria = &full
	if !smartComputerGroupReflectsPlan(plan, written, short) {
		t.Error("a read carrying every written criterion must settle")
	}
	if smartComputerGroupReflectsPlan(plan, written, nil) {
		t.Error("a missing read must not settle")
	}
}
