// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

// Package appcatalog resolves Jamf App Catalog titles by name and checks which of them a blueprint
// can carry.
//
// Two things share one list. The App Installers titles endpoint names the titles the tenant can
// install, and a title's id is what both the App Installer deployment and the blueprint App Catalog
// component are keyed on. The two constructs differ in what the id is checked against, and neither set
// contains the other. The blueprint component accepts 189 of the 377 listed titles (wire-probed on the
// EU gateway 2026-12-09: 188 were refused with NOT_FOUND), and it accepts titles the list omits (id
// 819, Workbrew, probed on the same gateway 2026-12-10, with no endpoint that names it). So the list
// is a way to find an id and a name, never the authority on whether an id is valid: membership is
// asked of the blueprints service, and a title the list does not name is ordinary.
//
// Matching is on the exact display name, decided here and never by the server's `titleName` filter:
// that filter is a case-insensitive glob, so accepting its verdict would store the author's spelling,
// reverse-resolve it to the canonical name on the next read and plan a diff for ever. The titles of a
// tenant are unique by name apart from one pair, and a name shared by two titles is an error rather
// than an arbitrary pick. Never match on bundle id: it repeats across 19 groups of titles.
package appcatalog

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/pro"
)

// ErrTitleNotInCatalog reports that no title carries the requested display name exactly. It is the
// resolver's own verdict rather than a server status: Jamf Pro answers a name that matches nothing
// with an empty list and a 200.
var ErrTitleNotInCatalog = errors.New("no App Catalog title has that exact name")

// AmbiguousNameError reports that more than one title carries the requested display name. Which one
// the author meant cannot be told, so the resolver never picks.
type AmbiguousNameError struct {
	Name string
	IDs  []string
}

// Error names the display name and every id that carries it.
func (e *AmbiguousNameError) Error() string {
	return fmt.Sprintf("the App Catalog holds %d titles named %q (IDs %s); reference one by ID instead", len(e.IDs), e.Name, strings.Join(e.IDs, ", "))
}

// Catalog is one snapshot of the tenant's App Installers titles. Production hands in the
// provider-instance cache, which reads the list once per Terraform run.
type Catalog interface {
	Titles(ctx context.Context) ([]pro.AppTitle, error)
}

// ReadTitles fetches the whole title list, and is the read function the provider-instance cache is
// built with.
//
// The filter is empty on purpose: every match is decided locally on byte equality, so a server-side
// filter would buy nothing and would tie the snapshot to one name. The list is a few hundred titles
// against an SDK page size of 2000, so it arrives whole in one round trip.
func ReadTitles(ctx context.Context, client *pro.Client) ([]pro.AppTitle, error) {
	return client.ListAppInstallerTitlesV1(ctx, nil, "")
}

// ResolveTitleID resolves a display name to its title id, matching the name exactly.
//
// A name that matches nothing, or matches only case-insensitively, returns ErrTitleNotInCatalog. Two
// titles sharing one exact name return an error naming both ids rather than an arbitrary pick. A nil
// catalog is an error, not a miss: it means the provider was not configured.
func ResolveTitleID(ctx context.Context, catalog Catalog, name string) (string, error) {
	if catalog == nil {
		return "", errors.New("no App Catalog client configured")
	}
	if name == "" {
		return "", ErrTitleNotInCatalog
	}

	candidates, err := catalog.Titles(ctx)
	if err != nil {
		return "", err
	}

	var matches []pro.AppTitle
	for _, t := range candidates {
		if t.TitleName == name {
			matches = append(matches, t)
		}
	}

	switch len(matches) {
	case 0:
		return "", ErrTitleNotInCatalog
	case 1:
		return matches[0].ID, nil
	default:
		ids := make([]string, 0, len(matches))
		for _, m := range matches {
			ids = append(ids, m.ID)
		}
		return "", &AmbiguousNameError{Name: name, IDs: ids}
	}
}

// TitleNameForID reverse-resolves a title id to its canonical display name from the snapshot. An id
// the snapshot does not hold returns ok=false, as does a failed read: a title withdrawn from the
// catalog cannot be named, and a caller outside import keeps what state already holds.
func TitleNameForID(ctx context.Context, catalog Catalog, id string) (string, bool) {
	if catalog == nil || id == "" {
		return "", false
	}
	titles, err := catalog.Titles(ctx)
	if err != nil {
		return "", false
	}
	for _, t := range titles {
		if t.ID == id {
			return t.TitleName, true
		}
	}
	return "", false
}
