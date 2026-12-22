// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package uploadsource

import "testing"

func TestPlanMarkerVerdict(t *testing.T) {
	cases := []struct {
		name  string
		facts MarkerFacts
		want  Verdict
	}{
		{"local or url source", MarkerFacts{Native: false, Examined: true, ObjectMarker: "etag:a", StateMarker: "etag:a"}, MarkerNone},
		{"create", MarkerFacts{Native: true, Creating: true, Examined: true, ObjectMarker: "etag:a"}, MarkerReplace},
		{"create, object not examined", MarkerFacts{Native: true, Creating: true}, MarkerDefer},
		{"unchanged", MarkerFacts{Native: true, Examined: true, ObjectMarker: "etag:a", StateMarker: "etag:a"}, MarkerKeep},
		{"object changed", MarkerFacts{Native: true, Examined: true, ObjectMarker: "etag:b", StateMarker: "etag:a"}, MarkerReplace},
		{"no marker in state", MarkerFacts{Native: true, Examined: true, ObjectMarker: "etag:a"}, MarkerReplace},
		{"source string changed to an object with the same etag", MarkerFacts{Native: true, SourceChanged: true, Examined: true, ObjectMarker: "etag:a", StateMarker: "etag:a"}, MarkerReplace},
		{"not examined", MarkerFacts{Native: true, StateMarker: "etag:a"}, MarkerDefer},
		{"store reported no marker", MarkerFacts{Native: true, Examined: true, StateMarker: "etag:a"}, MarkerDefer},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := PlanMarkerVerdict(tc.facts); got != tc.want {
				t.Errorf("got %d, want %d", got, tc.want)
			}
		})
	}
}
