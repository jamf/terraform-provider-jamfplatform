// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package appcatalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"sync"

	"github.com/jamf/jamfplatform-go-sdk/jamfplatform"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform/blueprints"
)

const (
	// ComponentIdentifier is the blueprint component identifier of the Jamf App Catalog. The SDK
	// declares the component through a spec overlay that generates no identifier constant.
	ComponentIdentifier = "com.jamf.alme"

	// MaxApps is the number of apps one component holds.
	MaxApps = 40

	// codeNotFound is the code the blueprints service answers for an app id the catalogue does not
	// hold. The SDK generates no constant for a blueprints error code, so it is restated here; the
	// wire evidence is in the SDK's docs/WIRE-FACTS.md, section "com.jamf.alme (Jamf App Catalog) is
	// live ahead of the bundle".
	codeNotFound = "NOT_FOUND"

	// sentinelID is an app id no catalogue holds, sent last in every probe so the answer proves the
	// server reported every id before it. A request carrying it can never be created.
	sentinelID = "ZZZ-NOT-A-TITLE"

	// probeScopeGroup is a device group id the create never looks up. The blueprints service checks
	// that a scope is present and non-empty and does not check the group exists, so the probe needs no
	// real group.
	probeScopeGroup = "00000000-0000-0000-0000-000000000000"

	probeBlueprintName = "terraform-provider-jamfplatform app catalog check"
	probeStepName      = "Step 1"
)

// maxProbeApps is the number of ids one probe request checks: the component's limit less the sentinel.
const maxProbeApps = MaxApps - 1

// appIDFieldRe captures the index of an app in the field the service attributes an error to.
var appIDFieldRe = regexp.MustCompile(`configuration\.apps\[(\d+)\]\.appId$`)

// ErrProbeUnusable reports that a membership check ran and could not be read. It says nothing about
// the apps: the create stays the authority and reports the same errors, so a caller treats this as at
// most a warning.
var ErrProbeUnusable = errors.New("the App Catalog membership check could not be read")

// BlueprintWriter is the part of the blueprints client the probe calls.
type BlueprintWriter interface {
	CreateBlueprint(ctx context.Context, request *blueprints.CreateBlueprintRequest) (*blueprints.CreateResponse, error)
	DeleteBlueprint(ctx context.Context, blueprintID string) error
}

// Prober asks the blueprints service which title ids the Jamf App Catalog component accepts.
//
// There is no catalogue endpoint, and nothing on a title says whether the catalogue holds it. What
// does exist is a request that validates every app id and cannot succeed: a create for a blueprint
// whose component also carries a sentinel id no catalogue holds. The service answers one 400 listing
// a NOT_FOUND for each unknown index, so up to 39 ids are checked per request and nothing is stored.
// The sentinel goes last. If it is missing from the errors the server stopped at an earlier one, every
// id after that is unchecked, and the whole answer is discarded as unusable rather than read as "all
// available".
//
// A verdict is remembered for the life of the Prober. Terraform plans a resource once to show the plan
// and again when it applies, and a title that leaves the catalogue between the two fails the create,
// which is the authority. Safe for concurrent use; checks run one at a time.
type Prober struct {
	client BlueprintWriter

	mu    sync.Mutex
	known map[string]bool
}

// NewProber returns a Prober that issues its requests through client.
func NewProber(client BlueprintWriter) *Prober {
	return &Prober{client: client, known: map[string]bool{}}
}

// Missing returns the subset of ids the catalogue does not hold. A nil Prober checks nothing and
// returns an empty set, which is how a disabled provider switch reads.
//
// An error means the check could not be read. It carries ErrProbeUnusable, or the transport failure
// that stopped it, and the ids it returned alongside are those already settled by an earlier request.
func (p *Prober) Missing(ctx context.Context, ids []string) (map[string]struct{}, error) {
	missing := map[string]struct{}{}
	if p == nil || len(ids) == 0 {
		return missing, nil
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	var pending []string
	seen := map[string]struct{}{}
	for _, id := range ids {
		if _, dup := seen[id]; dup || id == "" {
			continue
		}
		seen[id] = struct{}{}
		present, settled := p.known[id]
		if !settled {
			pending = append(pending, id)
		} else if !present {
			missing[id] = struct{}{}
		}
	}

	var firstErr error
	for start := 0; start < len(pending); start += maxProbeApps {
		chunk := pending[start:min(start+maxProbeApps, len(pending))]
		absent, err := p.probe(ctx, chunk)
		if err != nil {
			firstErr = err
			break
		}
		for _, id := range chunk {
			_, gone := absent[id]
			p.known[id] = !gone
			if gone {
				missing[id] = struct{}{}
			}
		}
	}
	return missing, firstErr
}

// probe sends one create that cannot succeed and reads which of ids it names as unknown.
func (p *Prober) probe(ctx context.Context, ids []string) (map[string]struct{}, error) {
	apps := make([]blueprints.JamfAppCatalogApp, 0, len(ids)+1)
	for _, id := range ids {
		apps = append(apps, blueprints.JamfAppCatalogApp{AppID: id})
	}
	apps = append(apps, blueprints.JamfAppCatalogApp{AppID: sentinelID})

	configuration, err := marshalConfiguration(blueprints.JamfAppCatalogConfiguration{Apps: apps})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProbeUnusable, err)
	}

	name := probeStepName
	created, err := p.client.CreateBlueprint(ctx, &blueprints.CreateBlueprintRequest{
		Name:  probeBlueprintName,
		Scope: blueprints.CreateScope{DeviceGroups: []string{probeScopeGroup}},
		Steps: []blueprints.BlueprintStep{{
			Name:       &name,
			Components: []blueprints.Component{{Identifier: ComponentIdentifier, Configuration: configuration}},
		}},
	})
	if err == nil {
		if created != nil && created.ID != "" {
			_ = p.client.DeleteBlueprint(ctx, created.ID)
		}
		return nil, fmt.Errorf("%w: the request was accepted, which the sentinel id should have prevented, and the blueprint it stored was removed", ErrProbeUnusable)
	}

	apiErr := jamfplatform.AsAPIError(err)
	if apiErr == nil || !apiErr.HasStatus(400) {
		return nil, fmt.Errorf("%w: %v", ErrProbeUnusable, err)
	}

	absent := map[int]struct{}{}
	for _, detail := range apiErr.Details() {
		if detail.Code != codeNotFound {
			continue
		}
		match := appIDFieldRe.FindStringSubmatch(detail.Field)
		if match == nil {
			continue
		}
		index, convErr := strconv.Atoi(match[1])
		if convErr != nil {
			continue
		}
		absent[index] = struct{}{}
	}

	if _, reported := absent[len(ids)]; !reported {
		return nil, fmt.Errorf("%w: the answer did not name the sentinel id, so the ids before it were not all checked", ErrProbeUnusable)
	}

	unknown := make(map[string]struct{}, len(absent))
	for index := range absent {
		if index < len(ids) {
			unknown[ids[index]] = struct{}{}
		}
	}
	return unknown, nil
}

// marshalConfiguration encodes a component configuration for the blueprints request.
func marshalConfiguration(configuration blueprints.JamfAppCatalogConfiguration) (json.RawMessage, error) {
	return json.Marshal(configuration)
}
