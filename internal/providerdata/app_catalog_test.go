// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package providerdata

import (
	"testing"

	"github.com/jamf/jamfplatform-go-sdk/jamfplatform"
)

func appCatalogFakeClient() *jamfplatform.Client {
	return jamfplatform.NewClient("http://127.0.0.1:1", "test-id", "test-secret")
}

func TestAppCatalogProber_NilUntilEnabled(t *testing.T) {
	pd := New(appCatalogFakeClient())
	if pd.AppCatalogProber() != nil {
		t.Fatal("a provider that never switched the check on must hand out no prober")
	}

	pd.EnableAppCatalogValidation(true)
	prober := pd.AppCatalogProber()
	if prober == nil {
		t.Fatal("an enabled check must hand out a prober")
	}
	if pd.AppCatalogProber() != prober {
		t.Fatal("every blueprint must share one prober, so a verdict is asked for once per run")
	}

	pd.EnableAppCatalogValidation(false)
	if pd.AppCatalogProber() != nil {
		t.Fatal("switching the check off must hand out no prober")
	}
}

func TestAppCatalogProber_NilDataIsDisabled(t *testing.T) {
	var pd *Data
	if pd.AppCatalogProber() != nil {
		t.Fatal("a resource whose Configure never ran must degrade to no check, not panic")
	}
}
