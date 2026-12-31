// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package tool

import (
	"slices"
	"testing"

	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/aigovernance"
)

// TestSortToolsByID_IsIndependentOfServerOrder covers two orders the service has returned for one
// unchanged catalogue.
func TestSortToolsByID_IsIndependentOfServerOrder(t *testing.T) {
	want := []string{"ai.perplexity.computer.policy", "com.anthropic.claudecode", "com.sap.joule-desktop"}

	for _, served := range [][]string{
		{"ai.perplexity.computer.policy", "com.sap.joule-desktop", "com.anthropic.claudecode"},
		{"com.anthropic.claudecode", "ai.perplexity.computer.policy", "com.sap.joule-desktop"},
	} {
		tools := make([]aigovernance.ToolSummary, 0, len(served))
		for _, id := range served {
			tools = append(tools, aigovernance.ToolSummary{ID: id})
		}

		sortToolsByID(tools)

		got := make([]string, 0, len(tools))
		for _, tool := range tools {
			got = append(got, tool.ID)
		}
		if !slices.Equal(got, want) {
			t.Errorf("served %v: got %v, want %v", served, got, want)
		}
	}
}
