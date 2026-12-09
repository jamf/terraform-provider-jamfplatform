// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package blueprint

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	bp "github.com/jamf/jamfplatform-go-sdk/jamfplatform/blueprints"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/permissions"
)

// sdkCallRe matches SDK client method calls of the form `<recv>.client.<Method>(`.
var sdkCallRe = regexp.MustCompile(`\bclient\.([A-Za-z0-9]+)\(`)

// sdkCallsIn reads the named construct source file and returns the set of SDK
// client method calls it makes that resolve to a privilege entry in the
// registry. Filtering to registry-known names drops same-named helper calls on
// non-SDK clients (e.g. resolver wrappers absent from the privilege registry).
func sdkCallsIn(t *testing.T, filename string, moreFiles ...string) map[string]bool {
	t.Helper()
	called := map[string]bool{}
	for _, f := range append([]string{filename}, moreFiles...) {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("reading %s: %v", f, err)
		}
		for _, m := range sdkCallRe.FindAllStringSubmatch(string(src), -1) {
			name := m[1]
			if _, ok := bp.Privileges[name]; ok {
				called[name] = true
			}
		}
	}
	return called
}

// assertMatch fails if the construct's source calls an SDK method not declared
// in methods, or declares one the source does not call.
func assertMatch(t *testing.T, filename string, methods []string, moreFiles ...string) {
	t.Helper()
	called := sdkCallsIn(t, filename, moreFiles...)
	declared := map[string]bool{}
	for _, m := range methods {
		declared[m] = true
	}

	var undeclared, uncalled []string
	for m := range called {
		if !declared[m] {
			undeclared = append(undeclared, m)
		}
	}
	for m := range declared {
		if !called[m] {
			uncalled = append(uncalled, m)
		}
	}
	sort.Strings(undeclared)
	sort.Strings(uncalled)

	if len(undeclared) > 0 {
		t.Errorf("%s calls SDK methods missing from declared list: %v", filename, undeclared)
	}
	if len(uncalled) > 0 {
		t.Errorf("declared list has methods %s does not call: %v", filename, uncalled)
	}
}

// TestResourceSDKMethods_KnownToSDK fails if a declared method has been renamed
// or removed in the SDK privilege registry.
func TestResourceSDKMethods_KnownToSDK(t *testing.T) {
	if missing := permissions.Missing(bp.Privileges, resourceSDKMethods...); len(missing) > 0 {
		t.Fatalf("resourceSDKMethods not present in bp.Privileges (SDK drift): %v", missing)
	}
}

// TestResourceSDKMethods_MatchCRUDCalls fails if crud.go calls an SDK method
// not declared in resourceSDKMethods, or declares one it does not call.
func TestResourceSDKMethods_MatchCRUDCalls(t *testing.T) {
	assertMatch(t, "crud.go", resourceSDKMethods, "collision.go", "helpers.go")
}

// TestResourcePrivileges_Rendered guards that the table actually rendered into
// the resource description (catches an empty/parse-skipped registry).
func TestResourcePrivileges_Rendered(t *testing.T) {
	if !permissions.Renders(resourcePrivileges, "blueprints:create") {
		t.Fatalf("resourcePrivileges did not render the blueprints privileges:\n%s", resourcePrivileges)
	}
}

// TestAppCatalogTitlesHelper_KnownToSDKAndRendered fails if the title list read the app_catalog
// attribute depends on has been renamed or removed in the SDK privilege registry, or no longer
// reaches the resource description as a conditional table.
func TestAppCatalogTitlesHelper_KnownToSDKAndRendered(t *testing.T) {
	if missing := permissions.Missing(appCatalogTitlesHelper.Registry, appCatalogTitlesHelper.Methods...); len(missing) > 0 {
		t.Fatalf("appCatalogTitlesHelper methods not present in pro.Privileges (SDK drift): %v", missing)
	}
	if !permissions.Renders(resourcePrivileges, "applications:read") {
		t.Fatalf("resourcePrivileges did not render the conditional App Installers read:\n%s", resourcePrivileges)
	}
	if !strings.Contains(resourcePrivileges, "`app_catalog`") {
		t.Fatalf("the conditional table must say when it applies:\n%s", resourcePrivileges)
	}
}

// TestDataSourceSDKMethods_KnownToSDK fails if a declared method has been
// renamed or removed in the SDK privilege registry.
func TestDataSourceSDKMethods_KnownToSDK(t *testing.T) {
	if missing := permissions.Missing(bp.Privileges, dataSourceSDKMethods...); len(missing) > 0 {
		t.Fatalf("dataSourceSDKMethods not present in bp.Privileges (SDK drift): %v", missing)
	}
}

// TestDataSourceSDKMethods_MatchReadCalls fails if data_source.go calls an SDK
// method not declared in dataSourceSDKMethods, or declares one it does not call.
func TestDataSourceSDKMethods_MatchReadCalls(t *testing.T) {
	assertMatch(t, "data_source.go", dataSourceSDKMethods)
}

// TestDataSourcePrivileges_Rendered guards that the table actually rendered into
// the data source description.
func TestDataSourcePrivileges_Rendered(t *testing.T) {
	if !permissions.Renders(dataSourcePrivileges, "blueprints:read") {
		t.Fatalf("dataSourcePrivileges did not render the blueprints privileges:\n%s", dataSourcePrivileges)
	}
}

// TestListResourceSDKMethods_KnownToSDK fails if a declared method has been
// renamed or removed in the SDK privilege registry.
func TestListResourceSDKMethods_KnownToSDK(t *testing.T) {
	if missing := permissions.Missing(bp.Privileges, listResourceSDKMethods...); len(missing) > 0 {
		t.Fatalf("listResourceSDKMethods not present in bp.Privileges (SDK drift): %v", missing)
	}
}

// TestListResourceSDKMethods_MatchListCalls fails if list_resource.go calls an
// SDK method not declared in listResourceSDKMethods, or declares one it does not
// call.
func TestListResourceSDKMethods_MatchListCalls(t *testing.T) {
	assertMatch(t, "list_resource.go", listResourceSDKMethods)
}

// TestListResourcePrivileges_Rendered guards that the table actually rendered
// into the list resource description.
func TestListResourcePrivileges_Rendered(t *testing.T) {
	if !permissions.Renders(listResourcePrivileges, "blueprints:read") {
		t.Fatalf("listResourcePrivileges did not render the blueprints privileges:\n%s", listResourcePrivileges)
	}
}
