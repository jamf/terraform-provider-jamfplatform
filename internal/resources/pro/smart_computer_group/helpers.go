// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package smart_computer_group

import (
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/criteria"
	"github.com/jamf/terraform-provider-jamfplatform/internal/common/progroups"
)

// missingCriteria returns the positions in written of the criteria Jamf Pro did
// not store, or nil when it stored at least as many criteria as were written.
//
// It exists for issue #606. A patch reporting criterion naming a title the
// tenant has no patch software title for sends the write down the fallback,
// which stores the group with no criteria at all, and a smart group with no
// criteria holds every computer. Left to Terraform's own consistency check, the
// shortfall surfaces as "inconsistent result after apply", which names no
// criterion and says nothing of why.
//
// The count decides whether anything is missing. Which criteria are missing is
// decided by matching each written criterion to a stored one by name, operator
// and value, each stored criterion used once, so a group that kept some of its
// criteria reports only the ones it lost. Names and values are compared without
// their outer whitespace, because the older group interface trims both (issue
// #517) and a trimmed criterion was stored, not lost.
func missingCriteria(written, stored []criteria.CriterionModel) []int {
	if len(stored) >= len(written) {
		return nil
	}
	remaining := slices.Clone(stored)
	var missing []int
	for i, w := range written {
		j := slices.IndexFunc(remaining, func(s criteria.CriterionModel) bool { return sameCriterion(w, s) })
		if j < 0 {
			missing = append(missing, i)
			continue
		}
		remaining = slices.Delete(remaining, j, j+1)
	}
	return missing
}

// sameCriterion reports whether a stored criterion is the written one, by the
// three fields that say what it matches. The join and the parentheses are left
// out: they say how a criterion combines with its neighbours, and a criterion
// stored with a different join was still stored.
func sameCriterion(written, stored criteria.CriterionModel) bool {
	return strings.TrimSpace(written.Name.ValueString()) == strings.TrimSpace(stored.Name.ValueString()) &&
		written.SearchType.ValueString() == stored.SearchType.ValueString() &&
		strings.TrimSpace(written.Value.ValueString()) == strings.TrimSpace(stored.Value.ValueString())
}

// criteriaNotSavedDetail describes criteria Jamf Pro left out of a group it
// saved: how many it kept, which ones it did not, and, for a patch reporting
// criterion, the reason Jamf Pro drops one.
//
// authored is the planned criteria in the form they were configured, which the
// written list matches position for position, so a directory-service group
// criterion is named the way the configuration names it rather than by the
// reference value Jamf Pro stores.
func criteriaNotSavedDetail(authored []criteria.CriterionModel, missing []int, storedCount int) string {
	var detail strings.Builder
	fmt.Fprintf(&detail, "Jamf Pro saved this group with %d of its %d criteria. It left out:\n", storedCount, len(authored))
	patchReporting := false
	for _, i := range missing {
		c := authored[i]
		fmt.Fprintf(&detail, "\n  - %q %s %q", c.Name.ValueString(), c.SearchType.ValueString(), c.Value.ValueString())
		if strings.HasPrefix(c.Name.ValueString(), progroups.PatchReportingCriterionPrefix) {
			patchReporting = true
		}
	}
	if patchReporting {
		detail.WriteString("\n\nJamf Pro leaves out a patch reporting criterion when no patch software title has that name. Check the title in Patch Management, then apply again.")
	}
	if storedCount == 0 {
		detail.WriteString("\n\nA smart computer group with no criteria contains every computer.")
	}
	return detail.String()
}

// criteriaNotSavedDiagnostic is the error for a write Jamf Pro stored with
// criteria missing. outcome says what Terraform did about it, the one part that
// differs between a create, which deletes the group again, and an update, which
// records what Jamf Pro holds.
func criteriaNotSavedDiagnostic(detail, outcome string) diag.Diagnostic {
	return diag.NewAttributeErrorDiagnostic(
		path.Root("criteria"),
		"Jamf Pro did not save every criterion of this "+groupLabel,
		detail+"\n\n"+outcome,
	)
}
