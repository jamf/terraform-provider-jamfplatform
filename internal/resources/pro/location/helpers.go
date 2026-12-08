// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package location

import (
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// serviceTokenRotated reports whether Update must send the configured
// service_token, given the planned and prior service_token_wo_version. A
// rotation sends the token, reclaims the location and waits for a fresh
// content sync; anything else is a metadata-only PATCH.
//
// A set version that differs from state rotates, and that includes a null
// prior version: after an import state holds no version, so a configuration
// declaring one re-sends, which is what declaring the trigger asks for
// (STYLE_GUIDE §Blocks holding a WriteOnly secret). A null planned version
// never rotates. AlsoRequires pairs it with the token, so a null version means
// the configuration omits the token too, and omitting both keeps the stored
// token, including when a configuration drops a version it used to set (issue
// #608). Before the pair became Optional a planned version could not be null.
func serviceTokenRotated(plan, state types.Int64) bool {
	return !plan.IsNull() && !plan.Equal(state)
}
