// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package automated_device_enrollment

import (
	"os"
	"regexp"
	"sort"
	"testing"

	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/permissions"
)

// sdkClientCallRe matches an SDK client method call on this package's client
// receiver fields: crud.go uses both r.client.<Method> and a bare
// client.<Method> (waitForAdeSync takes the client as a parameter), the data
// source uses d.client.<Method> and the list resource uses r.client.<Method>.
// The capture group is the method name.
var sdkClientCallRe = regexp.MustCompile(`\b\w*[Cc]lient\.([A-Za-z0-9]+)\(`)

// calledSDKMethods reads a source file and returns the set of SDK method names
// it calls on a client receiver, filtered to methods present in the given
// registry. Filtering to the registry drops synthetic resolver/apply wrappers
// (e.g. ResolveDeviceEnrollmentV1ByName) that the SDK privilege registry does
// not carry, so the comparison reflects exactly the privilege-bearing calls a
// construct makes.
func calledSDKMethods(t *testing.T, filenames []string, reg permissions.Registry) map[string]bool {
	t.Helper()
	called := map[string]bool{}
	for _, filename := range filenames {
		src, err := os.ReadFile(filename)
		if err != nil {
			t.Fatalf("reading %s: %v", filename, err)
		}
		for _, m := range sdkClientCallRe.FindAllStringSubmatch(string(src), -1) {
			if _, ok := reg[m[1]]; ok {
				called[m[1]] = true
			}
		}
	}
	return called
}

// assertDeclaredMatchesCalled fails if the source file calls a registry-known
// SDK method not declared, or declares one it does not call.
func assertDeclaredMatchesCalled(t *testing.T, filenames []string, reg permissions.Registry, declaredMethods []string) {
	t.Helper()
	called := calledSDKMethods(t, filenames, reg)
	declared := map[string]bool{}
	for _, m := range declaredMethods {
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
		t.Errorf("%v calls SDK methods missing from the declared list: %v", filenames, undeclared)
	}
	if len(uncalled) > 0 {
		t.Errorf("declared list contains methods %v does not call: %v", filenames, uncalled)
	}
}

// TestResourceSDKMethods_KnownToSDK fails if a declared resource method has been
// renamed or removed in the Pro privilege registry.
func TestResourceSDKMethods_KnownToSDK(t *testing.T) {
	if missing := permissions.Missing(pro.Privileges, resourceSDKMethods...); len(missing) > 0 {
		t.Fatalf("resourceSDKMethods not present in pro.Privileges (SDK drift): %v", missing)
	}
}

// TestResourceSDKMethods_MatchCRUDCalls keeps the resource privilege table
// honest as crud.go changes.
func TestResourceSDKMethods_MatchCRUDCalls(t *testing.T) {
	assertDeclaredMatchesCalled(t, []string{"crud.go", "validators.go"}, pro.Privileges, resourceSDKMethods)
}

// TestResourcePrivileges_Rendered guards that the table actually rendered into
// the resource description.
func TestResourcePrivileges_Rendered(t *testing.T) {
	if !permissions.Renders(resourcePrivileges, "device-enrollment-program-instances:create") {
		t.Fatalf("resourcePrivileges did not render the device-enrollment privileges:\n%s", resourcePrivileges)
	}
}

// TestDataSourceSDKMethods_KnownToSDK fails if a declared data source method has
// been renamed or removed in the Pro privilege registry.
func TestDataSourceSDKMethods_KnownToSDK(t *testing.T) {
	if missing := permissions.Missing(pro.Privileges, dataSourceSDKMethods...); len(missing) > 0 {
		t.Fatalf("dataSourceSDKMethods not present in pro.Privileges (SDK drift): %v", missing)
	}
}

// TestDataSourceSDKMethods_MatchReadCalls keeps the data source privilege table
// honest as data_source.go changes.
func TestDataSourceSDKMethods_MatchReadCalls(t *testing.T) {
	assertDeclaredMatchesCalled(t, []string{"data_source.go"}, pro.Privileges, dataSourceSDKMethods)
}

// TestDataSourcePrivileges_Rendered guards that the table actually rendered into
// the data source description.
func TestDataSourcePrivileges_Rendered(t *testing.T) {
	if !permissions.Renders(dataSourcePrivileges, "device-enrollment-program-instances:read") {
		t.Fatalf("dataSourcePrivileges did not render the device-enrollment privileges:\n%s", dataSourcePrivileges)
	}
}

// TestListResourceSDKMethods_KnownToSDK fails if a declared list resource method
// has been renamed or removed in the Pro privilege registry.
func TestListResourceSDKMethods_KnownToSDK(t *testing.T) {
	if missing := permissions.Missing(pro.Privileges, listResourceSDKMethods...); len(missing) > 0 {
		t.Fatalf("listResourceSDKMethods not present in pro.Privileges (SDK drift): %v", missing)
	}
}

// TestListResourceSDKMethods_MatchListCalls keeps the list resource privilege
// table honest as list_resource.go changes.
func TestListResourceSDKMethods_MatchListCalls(t *testing.T) {
	assertDeclaredMatchesCalled(t, []string{"list_resource.go"}, pro.Privileges, listResourceSDKMethods)
}

// TestListResourcePrivileges_Rendered guards that the table actually rendered
// into the list resource description.
func TestListResourcePrivileges_Rendered(t *testing.T) {
	if !permissions.Renders(listResourcePrivileges, "device-enrollment-program-instances:read") {
		t.Fatalf("listResourcePrivileges did not render the device-enrollment privileges:\n%s", listResourcePrivileges)
	}
}
