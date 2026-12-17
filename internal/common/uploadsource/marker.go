// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package uploadsource

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"

	"github.com/jamf/terraform-provider-jamfplatform/internal/common/filesources"
)

// StatTimeout bounds the metadata request a plan makes to the store. It is one
// small request, so a stall is a network problem and must not hold a plan for
// the length of an upload timeout.
const StatTimeout = 60 * time.Second

// Verdict is what a plan does with the attribute holding a source's marker.
type Verdict int

const (
	// MarkerNone plans null: the source is not in cloud storage.
	MarkerNone Verdict = iota
	// MarkerKeep plans the value in state: the object is the one last read.
	MarkerKeep
	// MarkerReplace plans the object's current marker as a known value, with
	// what the upload derives left Unknown: the object is new or has changed.
	MarkerReplace
	// MarkerDefer plans Unknown, with what the upload derives left Unknown: the
	// object cannot be examined yet, so the apply decides.
	MarkerDefer
)

// MarkerFacts is what PlanMarkerVerdict decides from. StateMarker is empty when
// state holds none, and ObjectMarker is empty when the object was not examined
// or the store reported no marker.
type MarkerFacts struct {
	Native        bool
	Creating      bool
	SourceChanged bool
	StateMarker   string
	Examined      bool
	ObjectMarker  string
}

// PlanMarkerVerdict decides the planned value of a marker attribute.
//
// The marker in state is kept only when everything says the bytes in Jamf Pro
// are the bytes the object holds now: the resource exists, the source string
// is the one the marker was recorded for, state has a marker, and the store
// reports the same one. Anything less is a difference. That includes a null
// marker, which is what an adopted resource and one whose file was replaced in
// Jamf Pro both carry, and a changed source string whose new object happens to
// share the ETag, because two objects with the same content can.
//
// An object that was not examined defers to the apply, and so does one whose
// store reported no marker: without a marker there is nothing to pin the read
// to or to compare next time.
func PlanMarkerVerdict(f MarkerFacts) Verdict {
	switch {
	case !f.Native:
		return MarkerNone
	case !f.Examined || f.ObjectMarker == "":
		return MarkerDefer
	case !f.Creating && !f.SourceChanged && f.StateMarker != "" && f.StateMarker == f.ObjectMarker:
		return MarkerKeep
	default:
		return MarkerReplace
	}
}

// Examine asks the store about a cloud storage source during a plan and returns
// facts with Examined and ObjectMarker filled in where it could. facts must
// already hold Native, Creating, SourceChanged and StateMarker.
//
// It makes one metadata request, and three cases make no request or cannot use
// the answer:
//
//   - A source carrying ?versionId= names one immutable version. Once state
//     holds its marker for the same source string, nothing can have changed.
//   - A file_sources value the source's store needs is unknown, because it
//     derives from a resource Terraform has not created. The plan defers with a
//     warning naming the value.
//   - The object does not exist. It may be created earlier in the same apply,
//     by a resource this one depends on, so the plan defers with a warning in
//     place of failing. A mistyped name surfaces during apply.
//
// Every other failure is an error on at. A credential that does not work is not
// something an apply would fix, and skipping the check silently, as a local-file
// check does for an unreadable file, would let a changed object go unnoticed.
// ok is false after such an error, and the caller returns.
func Examine(ctx context.Context, diags *diag.Diagnostics, sources *filesources.Resolver, at path.Path, src string, facts MarkerFacts, l Labels) (MarkerFacts, bool) {
	switch {
	case filesources.Versioned(src) && !facts.Creating && !facts.SourceChanged && facts.StateMarker != "":
		facts.Examined, facts.ObjectMarker = true, facts.StateMarker
	case len(sources.UnresolvedFor(src)) > 0:
		diags.AddAttributeWarning(at, l.capitalised()+" not examined during this plan", fmt.Sprintf(
			"The provider's %s is not known until apply, so the object cannot be read yet. "+
				"The plan shows the %s as changing, and the apply decides whether to upload it.",
			strings.Join(sources.UnresolvedFor(src), ", "), l.Noun))
	default:
		statCtx, cancel := context.WithTimeout(ctx, StatTimeout)
		attributes, err := sources.Stat(statCtx, src)
		cancel()
		switch {
		case errors.Is(err, filesources.ErrNotFound):
			diags.AddAttributeWarning(at, l.capitalised()+" not found during this plan",
				"The object does not exist yet. If another resource in this configuration creates it, the apply reads it then. "+
					"Otherwise check the bucket and the object name: the apply fails if the object is still missing.")
		case err != nil:
			summary, detail := Problem(err, l)
			diags.AddAttributeError(at, summary, detail)
			return facts, false
		case attributes.Marker == "":
			diags.AddAttributeError(at, "Cloud storage reports no ETag for the "+l.Noun,
				"The provider tells a changed object from an unchanged one by its ETag, and reads it pinned to that ETag. "+
					"This store returned none, so every plan would show the file as changing. Use an http(s):// URL for this store instead.")
			return facts, false
		default:
			facts.Examined, facts.ObjectMarker = true, attributes.Marker
		}
	}
	return facts, true
}
