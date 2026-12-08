// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package collision

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/jamf/jamfplatform-go-sdk/jamfplatform"
)

// CreateConflictHint explains a duplicate refusal on a create for a resource type checked
// against a namespace Jamf enforces, as a paragraph that starts with a blank
// line so a caller appends it to an error detail with a plain +. It returns ""
// for any other error, a nil Checker, or a type with no enforced rule.
//
// The plan-time check lists the tenant once, so two new objects declared with
// one key both pass it: neither exists yet, and a resource cannot see a
// sibling's plan. The second create then reaches Jamf and is refused. The hint
// names that cause, which the bare 409 does not. Callers append it to the API
// error detail. The attributes it names are the ones the resource's plan-time
// rules compare, recorded when the resource was planned.
func (c *Checker) CreateConflictHint(err error, resourceType string) string {
	if c == nil || err == nil {
		return ""
	}
	if !isDuplicateRefusal(err) {
		return ""
	}
	var labels []string
	product := ""
	for _, ns := range c.rulesFor(resourceType) {
		if !ns.Enforced {
			continue
		}
		labels = append(labels, ns.keyLabel())
		product = ns.Product
	}
	if len(labels) == 0 {
		return ""
	}
	which := joinAnd(labels)
	return fmt.Sprintf("\n\nIf this is a duplicate: %s does not allow two objects with the same %s, and the plan found none. Another resource in this configuration probably declares the same %s and was created first in this apply. Give each a distinct value. If no resource does, something else created it after the plan.",
		product, which, which)
}

// duplicateMarkers are the phrases an API uses, in an error detail, to refuse a
// value another object already holds. Jamf Pro v1 answers "[DUPLICATE_FIELD]
// name: duplicate name" with a 400, Classic "Duplicate name" with a 409, Jamf
// Account "Domain is already added to your organization" with a 409, and Jamf
// Security Cloud "Hostname '...' is already assigned to another App." with a 409.
var duplicateMarkers = []string{"duplicate", "already exist", "already in use", "already added", "already assigned", "must be unique"}

// isDuplicateRefusal reports whether err is a 400, 409 or 422 whose error details
// say the value is already taken. A 409 alone is not enough: Classic answers 409
// for unrelated refusals too ("Problem with script", "Unable to update the
// database", "Problem with distribution server", wire-probed 2026-11-30), and a
// duplicate hint there points at the wrong cause. The match is otherwise loose,
// since the hint it gates reads as a possibility and not a diagnosis.
//
// A response with no structured details is matched on its body instead. The
// compliance benchmarks service answers a duplicate title with its own shape,
// `{"message":"Benchmark '…' with title '…' already exists.","error":
// "DuplicateFieldException",…}`, which carries no `errors` array (CI, PR #621,
// 2026-11-30).
func isDuplicateRefusal(err error) bool {
	apiErr := jamfplatform.AsAPIError(err)
	if apiErr == nil {
		return false
	}
	switch apiErr.StatusCode {
	case http.StatusBadRequest, http.StatusConflict, http.StatusUnprocessableEntity:
	default:
		return false
	}
	texts := make([]string, 0, len(apiErr.Details()))
	for _, detail := range apiErr.Details() {
		texts = append(texts, detail.Code+" "+detail.Description)
	}
	if len(texts) == 0 {
		texts = append(texts, apiErr.Body)
	}
	for _, text := range texts {
		text = strings.ToLower(text)
		for _, marker := range duplicateMarkers {
			if strings.Contains(text, marker) {
				return true
			}
		}
	}
	return false
}
