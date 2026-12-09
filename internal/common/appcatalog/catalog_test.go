// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package appcatalog

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"
)

type fakeCatalog struct {
	titles []pro.AppTitle
	err    error
	reads  int
}

func (f *fakeCatalog) Titles(context.Context) ([]pro.AppTitle, error) {
	f.reads++
	return f.titles, f.err
}

func titles(pairs ...string) []pro.AppTitle {
	out := make([]pro.AppTitle, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, pro.AppTitle{ID: pairs[i], TitleName: pairs[i+1]})
	}
	return out
}

func TestResolveTitleID_ExactMatchOnly(t *testing.T) {
	catalog := &fakeCatalog{titles: titles("0BC", "Google Chrome", "0B3", "Mozilla Firefox")}

	id, err := ResolveTitleID(context.Background(), catalog, "Google Chrome")
	if err != nil || id != "0BC" {
		t.Fatalf("ResolveTitleID = %q, %v; want 0BC", id, err)
	}

	for _, name := range []string{"google chrome", "Google", "Google Chrome ", "Google*", ""} {
		if _, err := ResolveTitleID(context.Background(), catalog, name); !errors.Is(err, ErrTitleNotInCatalog) {
			t.Errorf("name %q: want ErrTitleNotInCatalog, got %v", name, err)
		}
	}
}

func TestResolveTitleID_AmbiguousNameIsAnErrorNamingBothIDs(t *testing.T) {
	catalog := &fakeCatalog{titles: titles("00A", "ExpressVPN", "00B", "ExpressVPN")}

	_, err := ResolveTitleID(context.Background(), catalog, "ExpressVPN")
	if err == nil || errors.Is(err, ErrTitleNotInCatalog) {
		t.Fatalf("want an ambiguity error, got %v", err)
	}
	for _, want := range []string{"00A", "00B", "ExpressVPN"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
}

func TestResolveTitleID_PropagatesAReadFailureAndRejectsANilCatalog(t *testing.T) {
	boom := errors.New("boom")
	if _, err := ResolveTitleID(context.Background(), &fakeCatalog{err: boom}, "Google Chrome"); !errors.Is(err, boom) {
		t.Errorf("want the read error, got %v", err)
	}
	if _, err := ResolveTitleID(context.Background(), nil, "Google Chrome"); err == nil || errors.Is(err, ErrTitleNotInCatalog) {
		t.Errorf("a nil catalog must be a configuration error, got %v", err)
	}
}

func TestTitleNameForID(t *testing.T) {
	catalog := &fakeCatalog{titles: titles("0BC", "Google Chrome")}

	if name, ok := TitleNameForID(context.Background(), catalog, "0BC"); !ok || name != "Google Chrome" {
		t.Errorf("TitleNameForID = %q, %v", name, ok)
	}
	if _, ok := TitleNameForID(context.Background(), catalog, "0bc"); ok {
		t.Error("an id is case-sensitive")
	}
	if _, ok := TitleNameForID(context.Background(), catalog, ""); ok {
		t.Error("an empty id names nothing")
	}
	if _, ok := TitleNameForID(context.Background(), &fakeCatalog{err: errors.New("down")}, "0BC"); ok {
		t.Error("a failed read names nothing")
	}
	if _, ok := TitleNameForID(context.Background(), nil, "0BC"); ok {
		t.Error("a nil catalog names nothing")
	}
}
