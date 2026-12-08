// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

// Package collision detects, during `terraform plan`, a create or rename whose
// key already belongs to an object that exists in the tenant.
//
// Jamf refuses a duplicate name for most object types, and the refusal arrives
// halfway through an apply. For the types Jamf does not check, the apply
// succeeds and leaves two objects with one name. Both are findable at plan time
// by listing the type once per provider instance and comparing keys under the
// collation Jamf itself applies. The check runs from a resource's ModifyPlan, which
// Terraform repeats immediately before each apply, so an object created in the
// web interface between plan and apply is still caught.
//
// A check never blocks a plan it cannot evaluate. A listing that fails yields
// one warning per namespace and the plan continues.
package collision

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Mode selects what a detected collision does to the plan.
type Mode string

const (
	// ModeOff disables the check.
	ModeOff Mode = "off"
	// ModeWarn reports a collision as a warning and lets the plan proceed.
	ModeWarn Mode = "warn"
	// ModeError reports a collision as an error and fails the plan.
	ModeError Mode = "error"
)

// Modes lists the accepted values of the provider's mode setting.
func Modes() []string {
	return []string{string(ModeOff), string(ModeWarn), string(ModeError)}
}

// Config is the provider-level setting. IncludeUnenforced extends the check to
// types for which Jamf stores duplicates, so a second object of the same name
// is reported although Jamf would accept it.
type Config struct {
	Mode              Mode
	IncludeUnenforced bool
}

// Entry is one existing key in a namespace. A single object contributes several
// entries when its uniqueness key is a collection, such as DNS zone domains.
// ID is the identifier the source's Terraform resource imports by. AltIDs holds
// the identifiers other Terraform resource types import the same object by,
// keyed by resource type, for an object that two resource types can manage
// under different identifiers, such as a Jamf Pro group that is also a Platform
// device group.
type Entry struct {
	ID     string
	Key    string
	AltIDs map[string]string
}

// Source reads the existing objects of one type. Noun is the object name as the
// admin UI writes it ("static computer group"). ResourceType is the Terraform
// resource that adopts it ("jamfplatform_pro_static_computer_group"), empty when
// no resource in this provider manages the type.
//
// List returns every object in one sweep, shared by the whole plan. Find returns
// the objects whose key could collide with one planned key and is used instead of
// List for a type whose list endpoint is unreliable: Jamf Pro 11.32.0 left rows
// out of a Classic list while reads by name still worked. It costs one read per
// planned key. Set exactly one of the two; the candidates Find returns are
// compared under the namespace's collation like any other entry.
type Source struct {
	Noun         string
	ResourceType string
	List         func(ctx context.Context) ([]Entry, error)
	Find         func(ctx context.Context, key string) ([]Entry, error)
}

// Namespace is a set of object types that share one uniqueness rule. Computer
// groups are the case that needs more than one source: smart groups, static
// groups and Platform COMPUTER device groups draw on one pool of names.
//
// ID keys the per-provider cache and must be unique per rule. Product names the
// service in a diagnostic ("Jamf Pro"). KeyLabel names the compared attribute
// and defaults to "name". Enforced records whether Jamf refuses a duplicate.
type Namespace struct {
	ID        string
	Product   string
	KeyLabel  string
	Enforced  bool
	Collation Collation
	Sources   []Source
}

func (n Namespace) nouns() string {
	plural := make([]string, 0, len(n.Sources))
	for _, s := range n.Sources {
		plural = append(plural, s.Noun+"s")
	}
	return joinAnd(plural)
}

func (n Namespace) keyLabel() string {
	if n.KeyLabel == "" {
		return "name"
	}
	return n.KeyLabel
}

// sweepTimeout bounds one namespace listing. The listing is shared by every
// resource in the plan, so it runs detached from the context of whichever
// resource asked first.
const sweepTimeout = 2 * time.Minute

// sweepConcurrency bounds parallel namespace listings, matching the budget the
// impact alert sweeps keep to.
const sweepConcurrency = 5

type sweep struct {
	once    sync.Once
	entries []taggedEntry
	err     error
	notice  sync.Once

	findMu sync.Mutex
	finds  map[findKey]*findResult
}

type findKey struct {
	source int
	key    string
}

type findResult struct {
	once    sync.Once
	entries []taggedEntry
	err     error
}

type taggedEntry struct {
	Entry
	source Source
}

// Checker holds the per-provider listing cache. A nil *Checker is valid and
// checks nothing, which is how ModeOff is represented, so resources need no flag
// check of their own.
//
// managed holds the objects a Read or Create has recorded, and planned the
// objects a resource has been planned against from prior state. See NoteManaged
// and NotePlan.
type Checker struct {
	cfg Config
	sem chan struct{}

	mu     sync.Mutex
	sweeps map[string]*sweep

	managed idSet
	planned idSet

	rulesMu sync.Mutex
	rules   map[string][]Namespace
}

// idSet records object identifiers per Terraform resource type.
type idSet struct {
	mu  sync.Mutex
	ids map[string]map[string]bool
}

func (s *idSet) add(resourceType, id string) {
	if resourceType == "" || id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ids == nil {
		s.ids = make(map[string]map[string]bool)
	}
	if s.ids[resourceType] == nil {
		s.ids[resourceType] = make(map[string]bool)
	}
	s.ids[resourceType][id] = true
}

// matches reports whether any Terraform resource type has recorded the matched
// object, under the identifier that type imports it by.
func (s *idSet) matches(m Match) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m.ResourceType != "" && s.ids[m.ResourceType][m.ID] {
		return true
	}
	for resourceType, id := range m.AltIDs {
		if s.ids[resourceType][id] {
			return true
		}
	}
	return false
}

// New returns a Checker for the configuration, or nil when the mode is off.
func New(cfg Config) *Checker {
	if cfg.Mode == ModeOff || cfg.Mode == "" {
		return nil
	}
	return &Checker{
		cfg:    cfg,
		sem:    make(chan struct{}, sweepConcurrency),
		sweeps: make(map[string]*sweep),
	}
}

// NotePlan returns the identifier of the object a ModifyPlan call plans, or ""
// on a create, and records an object planned from prior state.
//
// The identifier is read at idPath, the top-level "id" attribute when idPath is
// empty, from prior state, or from the resource identity when prior state is
// null. Terraform plans a replacement (-replace, or an attribute that requires
// one) by calling PlanResourceChange a second time with null prior state and the
// existing object's identity, and the framework passes that identity to
// ModifyPlan, so the identity is what keeps a replacement from colliding with
// the object it replaces. Every resource that wires the check names its identity
// attribute after the state attribute it mirrors, so one path serves both.
//
// A tainted resource has neither: Terraform plans its replacement as a create,
// with no prior state, private state or identity (Terraform 1.17.2,
// NodeAbstractResourceInstance.plan). The only trace is the Read of the tainted
// object earlier in the same plan, recorded by NoteManaged. Every other managed
// object is planned from prior state as well, an orphan being destroyed included
// when its resource runs the check on a destroy, and that plan is what this
// records. A create matching an object that was read but not planned is
// therefore taken to be a replacement and reported as a warning; see Check. It
// is a no-op returning "" on a nil Checker.
func (c *Checker) NotePlan(ctx context.Context, req resource.ModifyPlanRequest, resourceType string, idPath path.Path) string {
	if c == nil {
		return ""
	}
	if len(idPath.Steps()) == 0 {
		idPath = path.Root("id")
	}
	var id types.String
	switch {
	case !req.State.Raw.IsNull():
		if diags := req.State.GetAttribute(ctx, idPath, &id); diags.HasError() {
			return ""
		}
		c.planned.add(resourceType, id.ValueString())
	case req.Identity != nil && !req.Identity.Raw.IsNull():
		if diags := req.Identity.GetAttribute(ctx, idPath, &id); diags.HasError() {
			return ""
		}
	}
	return id.ValueString()
}

// NoteManaged records that the object with this ID is managed by a resource of
// this type in the configuration being planned. Resources call it from Read and
// Create, so a collision with an object this configuration already manages can
// often be told apart from one with an object nothing manages. Importing the
// second kind is the remedy; importing the first would put one object under two
// addresses. The record is best effort: Terraform refreshes and plans each
// resource instance on its own, so a sibling's Read can land after this
// resource's ModifyPlan, and a refresh-less plan, a targeted plan or an apply of
// a saved plan never reads at all. An object not recorded is therefore unknown,
// not unmanaged, and the message that offers an import says so. It is a no-op on
// a nil Checker.
func (c *Checker) NoteManaged(resourceType, id string) {
	if c == nil {
		return
	}
	c.managed.add(resourceType, id)
}

// NoteManagedState is NoteManaged for the ID held in a resource's state. A
// resource defers it at the top of Read and Create, so whatever state the
// function ends up writing is recorded and a removed or failed one is not. The
// ID is the top-level "id" attribute unless idPath says otherwise. It is a
// no-op on a nil Checker.
func (c *Checker) NoteManagedState(ctx context.Context, resourceType string, state *tfsdk.State, idPath ...path.Path) {
	if c == nil || state == nil || state.Raw.IsNull() {
		return
	}
	at := path.Root("id")
	if len(idPath) > 0 {
		at = idPath[0]
	}
	var id types.String
	if diags := state.GetAttribute(ctx, at, &id); diags.HasError() {
		return
	}
	c.NoteManaged(resourceType, id.ValueString())
}

// noteRules records the enforced namespaces a resource type is checked
// against, so a failed create can say which keys to look at without each
// resource restating them.
func (c *Checker) noteRules(resourceType string, namespaces ...Namespace) {
	if c == nil || resourceType == "" {
		return
	}
	c.rulesMu.Lock()
	defer c.rulesMu.Unlock()
	if c.rules == nil {
		c.rules = make(map[string][]Namespace)
	}
	for _, ns := range namespaces {
		known := false
		for _, have := range c.rules[resourceType] {
			if have.ID == ns.ID {
				known = true
				break
			}
		}
		if !known {
			c.rules[resourceType] = append(c.rules[resourceType], ns)
		}
	}
}

func (c *Checker) rulesFor(resourceType string) []Namespace {
	c.rulesMu.Lock()
	defer c.rulesMu.Unlock()
	return c.rules[resourceType]
}

// Enabled reports whether the checker will report anything.
func (c *Checker) Enabled() bool { return c != nil }

// Config returns the configuration the checker was built with.
func (c *Checker) Config() Config {
	if c == nil {
		return Config{Mode: ModeOff}
	}
	return c.cfg
}

// applies reports whether a namespace is checked under this configuration.
func (c *Checker) applies(ns Namespace) bool {
	return c != nil && (ns.Enforced || c.cfg.IncludeUnenforced)
}

func (c *Checker) sweepFor(ns Namespace) *sweep {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.sweeps[ns.ID]
	if !ok {
		s = &sweep{}
		c.sweeps[ns.ID] = s
	}
	return s
}

func (c *Checker) load(ctx context.Context, ns Namespace) *sweep {
	s := c.sweepFor(ns)
	s.once.Do(func() {
		c.sem <- struct{}{}
		defer func() { <-c.sem }()

		listCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sweepTimeout)
		defer cancel()

		for _, src := range ns.Sources {
			if src.List == nil {
				continue
			}
			entries, err := src.List(listCtx)
			if err != nil {
				s.err = fmt.Errorf("listing %ss: %w", src.Noun, err)
				s.entries = nil
				return
			}
			for _, e := range entries {
				s.entries = append(s.entries, taggedEntry{Entry: e, source: src})
			}
		}
	})
	return s
}

// Match is an existing object whose key collides with a planned one.
//
// Managed is set when this configuration already manages the object, so
// importing it again is the wrong remedy. maybeReplaced is set on a create
// whose match is managed but has not been planned from prior state, which is
// how the replacement of a tainted resource looks; see NotePlan.
type Match struct {
	Entry
	Noun          string
	ResourceType  string
	Managed       bool
	maybeReplaced bool
}

// lookup reads the candidates of every Find source for one key, once per folded
// key. A failure is returned for the caller to report and is memoised, so a
// broken endpoint costs one read per key and one notice per namespace.
func (c *Checker) lookup(ctx context.Context, ns Namespace, s *sweep, key string) ([]taggedEntry, error) {
	var out []taggedEntry
	for i, src := range ns.Sources {
		if src.Find == nil {
			continue
		}
		fk := findKey{source: i, key: ns.Collation.Fold(key)}
		s.findMu.Lock()
		if s.finds == nil {
			s.finds = make(map[findKey]*findResult)
		}
		r, ok := s.finds[fk]
		if !ok {
			r = &findResult{}
			s.finds[fk] = r
		}
		s.findMu.Unlock()

		r.once.Do(func() {
			c.sem <- struct{}{}
			defer func() { <-c.sem }()

			findCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sweepTimeout)
			defer cancel()

			entries, err := src.Find(findCtx, key)
			if err != nil {
				r.err = fmt.Errorf("looking up %s %q: %w", src.Noun, key, err)
				return
			}
			for _, e := range entries {
				r.entries = append(r.entries, taggedEntry{Entry: e, source: src})
			}
		})
		if r.err != nil {
			return nil, r.err
		}
		out = append(out, r.entries...)
	}
	return out, nil
}

// AdoptID returns the identifier the given resource type imports this object by,
// and whether that resource type can manage it at all.
func (m Match) AdoptID(resourceType string) (string, bool) {
	if resourceType == "" {
		return "", false
	}
	if m.ResourceType == resourceType {
		return m.ID, true
	}
	id, ok := m.AltIDs[resourceType]
	return id, ok
}

// find returns the existing objects colliding with key. An entry is the object
// being planned, and is skipped, when selfID is the identifier its source or
// its AltIDs gives for the resource type being planned.
func (s *sweep) find(ns Namespace, key, selfID, resourceType string, extra []taggedEntry) []Match {
	want := ns.Collation.Fold(key)
	var out []Match
	for _, e := range append(append([]taggedEntry(nil), s.entries...), extra...) {
		m := Match{Entry: e.Entry, Noun: e.source.Noun, ResourceType: e.source.ResourceType}
		if id, ok := m.AdoptID(resourceType); ok && selfID != "" && id == selfID {
			continue
		}
		if ns.Collation.Fold(e.Key) != want {
			continue
		}
		out = append(out, m)
	}
	return out
}
