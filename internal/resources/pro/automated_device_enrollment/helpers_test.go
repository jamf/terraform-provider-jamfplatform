// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package automated_device_enrollment

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestServerTokenRotated pins when Update uploads the token. A null prior
// version with a declared one rotates (post-import re-upload on request); a
// null planned version never does (omitting both keeps the stored token).
func TestServerTokenRotated(t *testing.T) {
	for _, tc := range []struct {
		name  string
		plan  types.Int64
		state types.Int64
		want  bool
	}{
		{"unchanged version", types.Int64Value(1), types.Int64Value(1), false},
		{"bumped version", types.Int64Value(2), types.Int64Value(1), true},
		{"version declared after an import", types.Int64Value(1), types.Int64Null(), true},
		{"both omitted after an import", types.Int64Null(), types.Int64Null(), false},
		{"both removed after a create", types.Int64Null(), types.Int64Value(1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := serverTokenRotated(tc.plan, tc.state); got != tc.want {
				t.Fatalf("serverTokenRotated(%v, %v) = %v, want %v", tc.plan, tc.state, got, tc.want)
			}
		})
	}
}
