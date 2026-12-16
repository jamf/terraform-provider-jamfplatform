// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package mobile_device_app

import (
	"os"
	"regexp"
	"sort"
	"testing"

	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/proclassic"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/permissions"
)

// clientCallRe matches SDK client method calls on the resource/data source/list
// resource receiver (e.g. r.client.Foo( or d.client.Foo().
var clientCallRe = regexp.MustCompile(`\bclient\.([A-Za-z0-9]+)\(`)

// calledSDKMethods returns the distinct SDK method names invoked in the named
// source file, restricted to those present in the proclassic privilege registry
// so unrelated helper calls (e.g. helpers.*) do not leak in.
func calledSDKMethods(t *testing.T, filename string) map[string]bool {
	t.Helper()
	src, err := os.ReadFile(filename)
	if err != nil {
		t.Fatalf("reading %s: %v", filename, err)
	}
	called := map[string]bool{}
	for _, m := range clientCallRe.FindAllStringSubmatch(string(src), -1) {
		if _, ok := proclassic.Privileges[m[1]]; ok {
			called[m[1]] = true
		}
	}
	return called
}

// assertMatch fails if the file's SDK client calls and the declared method list
// diverge in either direction, keeping the privileges table honest as the
// construct's source changes.
func assertMatch(t *testing.T, filename string, declaredList []string, extraFiles ...string) {
	t.Helper()
	called := calledSDKMethods(t, filename)
	for _, f := range extraFiles {
		for m := range calledSDKMethods(t, f) {
			called[m] = true
		}
	}
	declared := map[string]bool{}
	for _, m := range declaredList {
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

// --- resource ---

// TestResourceSDKMethods_KnownToSDK fails if a declared method has been renamed
// or removed in the SDK privilege registry.
func TestResourceSDKMethods_KnownToSDK(t *testing.T) {
	if missing := permissions.Missing(resourceRegistry, resourceSDKMethods...); len(missing) > 0 {
		t.Fatalf("resourceSDKMethods not present in the merged privilege registry (SDK drift): %v", missing)
	}
}

// TestResourceRegistryMergeIsDisjoint pins the reason the two registries can be
// merged: no method the resource declares is carried by both, so the merge
// cannot answer for one family with the other's entry.
func TestResourceRegistryMergeIsDisjoint(t *testing.T) {
	for _, method := range resourceSDKMethods {
		_, inPro := pro.Privileges[method]
		_, inClassic := proclassic.Privileges[method]
		if inPro && inClassic {
			t.Errorf("%s is in both the Pro and ProClassic registries; the merged table may document the wrong one", method)
		}
	}
}

// TestResourceSDKMethods_MatchCRUDCalls fails if the resource's source calls an
// SDK method not declared in resourceSDKMethods, or declares one it does not
// call.
func TestResourceSDKMethods_MatchCRUDCalls(t *testing.T) {
	called := map[string]bool{}
	for _, file := range []string{"crud.go", "collision.go", "ipa_upload.go"} {
		calls, err := permissions.SDKCallsInFile(file, resourceRegistry)
		if err != nil {
			t.Fatalf("reading SDK calls from %s: %v", file, err)
		}
		for m := range calls {
			called[m] = true
		}
	}
	declared := map[string]bool{}
	for _, m := range resourceSDKMethods {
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
		t.Errorf("resource source calls SDK methods missing from resourceSDKMethods: %v", undeclared)
	}
	if len(uncalled) > 0 {
		t.Errorf("resourceSDKMethods has methods the resource source does not call: %v", uncalled)
	}
}

// TestResourcePrivileges_Rendered guards that the table actually rendered into
// the resource description, including the IPA upload rows.
func TestResourcePrivileges_Rendered(t *testing.T) {
	for _, scoped := range []string{"applications:create", "file-uploads:create", "cloud-distribution-point:read"} {
		if !permissions.Renders(resourcePrivileges, scoped) {
			t.Fatalf("resourcePrivileges did not render %s:\n%s", scoped, resourcePrivileges)
		}
	}
}

// --- data source ---

// TestDataSourceSDKMethods_KnownToSDK fails if a declared method has been
// renamed or removed in the SDK privilege registry.
func TestDataSourceSDKMethods_KnownToSDK(t *testing.T) {
	if missing := permissions.Missing(proclassic.Privileges, dataSourceSDKMethods...); len(missing) > 0 {
		t.Fatalf("dataSourceSDKMethods not present in proclassic.Privileges (SDK drift): %v", missing)
	}
}

// TestDataSourceSDKMethods_MatchCalls fails if data_source.go calls an SDK
// method not declared in dataSourceSDKMethods, or declares one it does not call.
func TestDataSourceSDKMethods_MatchCalls(t *testing.T) {
	assertMatch(t, "data_source.go", dataSourceSDKMethods)
}

// TestDataSourcePrivileges_Rendered guards that the table actually rendered into
// the data source description.
func TestDataSourcePrivileges_Rendered(t *testing.T) {
	if !permissions.Renders(dataSourcePrivileges, "applications:read") {
		t.Fatalf("dataSourcePrivileges did not render the mobile-device-applications privileges:\n%s", dataSourcePrivileges)
	}
}

// --- list resource ---

// TestListResourceSDKMethods_KnownToSDK fails if a declared method has been
// renamed or removed in the SDK privilege registry.
func TestListResourceSDKMethods_KnownToSDK(t *testing.T) {
	if missing := permissions.Missing(proclassic.Privileges, listResourceSDKMethods...); len(missing) > 0 {
		t.Fatalf("listResourceSDKMethods not present in proclassic.Privileges (SDK drift): %v", missing)
	}
}

// TestListResourceSDKMethods_MatchCalls fails if list_resource.go calls an SDK
// method not declared in listResourceSDKMethods, or declares one it does not
// call.
func TestListResourceSDKMethods_MatchCalls(t *testing.T) {
	assertMatch(t, "list_resource.go", listResourceSDKMethods)
}

// TestListResourcePrivileges_Rendered guards that the table actually rendered
// into the list resource description.
func TestListResourcePrivileges_Rendered(t *testing.T) {
	if !permissions.Renders(listResourcePrivileges, "applications:read") {
		t.Fatalf("listResourcePrivileges did not render the mobile-device-applications privileges:\n%s", listResourcePrivileges)
	}
}
