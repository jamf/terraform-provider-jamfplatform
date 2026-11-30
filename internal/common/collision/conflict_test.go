// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package collision

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform"
)

func plannedChecker(ns Namespace) *Checker {
	c := newChecker(ModeError, false)
	c.noteRules(testResourceType, ns)
	return c
}

func conflict(description string) *jamfplatform.APIResponseError {
	return &jamfplatform.APIResponseError{StatusCode: 409, Errors: []jamfplatform.ErrorDetail{{Description: description}}}
}

func TestCreateConflictHint(t *testing.T) {
	ns := widgetNamespace(nil, nil)
	dup := conflict("Duplicate name")

	hint := plannedChecker(ns).CreateConflictHint(dup, testResourceType)
	if !strings.HasPrefix(hint, "\n\n") {
		t.Errorf("hint must start with a blank line so callers can append it: %q", hint)
	}
	for _, want := range []string{"Jamf Pro does not allow two objects with the same name", "Another resource in this configuration", "distinct value"} {
		if !strings.Contains(hint, want) {
			t.Errorf("hint missing %q:\n%s", want, hint)
		}
	}

	ns.KeyLabel = "display name"
	if got := plannedChecker(ns).CreateConflictHint(dup, testResourceType); !strings.Contains(got, "display name") {
		t.Errorf("hint must name the namespace's key label:\n%s", got)
	}
}

func TestCreateConflictHint_NamesEveryEnforcedRule(t *testing.T) {
	a := widgetNamespace(nil, nil)
	b := widgetNamespace(nil, nil)
	b.ID, b.KeyLabel = "pro.widget-files", "file name"
	c := newChecker(ModeError, false)
	c.noteRules(testResourceType, a, b, a)
	got := c.CreateConflictHint(conflict("Duplicate name"), testResourceType)
	if !strings.Contains(got, "name or file name") {
		t.Errorf("hint must name both attributes once each:\n%s", got)
	}
}

func TestCreateConflictHint_DuplicateWithoutA409(t *testing.T) {
	c := plannedChecker(widgetNamespace(nil, nil))
	dup := &jamfplatform.APIResponseError{StatusCode: 400, Errors: []jamfplatform.ErrorDetail{{Code: "DUPLICATE_FIELD", Field: "name", Description: "duplicate name"}}}
	if got := c.CreateConflictHint(dup, testResourceType); got == "" {
		t.Error("a 400 duplicate refusal must be explained")
	}
	other := &jamfplatform.APIResponseError{StatusCode: 400, Errors: []jamfplatform.ErrorDetail{{Code: "REQUIRED_FIELD", Field: "name", Description: "name is required"}}}
	if got := c.CreateConflictHint(other, testResourceType); got != "" {
		t.Errorf("an unrelated 400 must not be explained: %q", got)
	}
}

// TestCreateConflictHint_ConflictNeedsADuplicateDetail pins the #607 fix: Classic
// answers 409 for refusals that have nothing to do with a duplicate, so a 409 is
// explained only when its detail says the value is taken. The duplicate bodies are
// the ones recorded for the enforced namespaces that answer 409.
func TestCreateConflictHint_ConflictNeedsADuplicateDetail(t *testing.T) {
	c := plannedChecker(widgetNamespace(nil, nil))
	for _, body := range []string{
		"Duplicate name",
		"Duplicate extension",
		"name - This software title already exists for this site.",
		"Domain is already added to your organization",
		"Domain already in use.",
		"Hostname 'x.example.com' is already assigned to another App.",
		"Group with name 'Executives' already exists for customer 9282.",
	} {
		if got := c.CreateConflictHint(conflict(body), testResourceType); got == "" {
			t.Errorf("a 409 %q is a duplicate refusal and must be explained", body)
		}
	}
	coded := &jamfplatform.APIResponseError{StatusCode: 409, Errors: []jamfplatform.ErrorDetail{{Code: "DuplicateFieldException"}}}
	if got := c.CreateConflictHint(coded, testResourceType); got == "" {
		t.Error("a 409 whose code says duplicate must be explained")
	}
	unstructured := &jamfplatform.APIResponseError{StatusCode: 409, Body: `{"messageKey":null,"messageParams":null,"message":"Benchmark '6b0dd895cb81752cf15d13af' with title 'tf-acc-collide-pair-1796069475' already exists.","error":"DuplicateFieldException","logref":"05aa51ed7aefc7eab3df18b510196670","statusCode":409}`}
	if got := c.CreateConflictHint(unstructured, testResourceType); got == "" {
		t.Error("a 409 whose unstructured body says the value exists must be explained")
	}
	if got := c.CreateConflictHint(&jamfplatform.APIResponseError{StatusCode: 409, Body: "Problem with script"}, testResourceType); got != "" {
		t.Errorf("a 409 whose unstructured body is not a duplicate must not be explained: %q", got)
	}
	for _, body := range []string{"Problem with script", "Unable to update the database", "Problem with distribution server", "Conflict"} {
		if got := c.CreateConflictHint(conflict(body), testResourceType); got != "" {
			t.Errorf("a 409 %q is not a duplicate refusal and must not be explained: %q", body, got)
		}
	}
	if got := c.CreateConflictHint(&jamfplatform.APIResponseError{StatusCode: 409}, testResourceType); got != "" {
		t.Errorf("a 409 with no detail must not be explained: %q", got)
	}
}

func TestCreateConflictHint_Silent(t *testing.T) {
	ns := widgetNamespace(nil, nil)
	c := plannedChecker(ns)
	dup := conflict("Duplicate name")
	if got := c.CreateConflictHint(nil, testResourceType); got != "" {
		t.Errorf("nil error: %q", got)
	}
	if got := c.CreateConflictHint(errors.New("boom"), testResourceType); got != "" {
		t.Errorf("non-API error: %q", got)
	}
	if got := c.CreateConflictHint(&jamfplatform.APIResponseError{StatusCode: 500}, testResourceType); got != "" {
		t.Errorf("non-409: %q", got)
	}
	if got := c.CreateConflictHint(dup, "jamfplatform_pro_other"); got != "" {
		t.Errorf("a type never planned has no rule to name: %q", got)
	}
	ns.Enforced = false
	if got := plannedChecker(ns).CreateConflictHint(dup, testResourceType); got != "" {
		t.Errorf("an unenforced namespace has no 409 to explain: %q", got)
	}
	var nilChecker *Checker
	if got := nilChecker.CreateConflictHint(dup, testResourceType); got != "" {
		t.Errorf("nil checker: %q", got)
	}
}

func TestNoteManagedState(t *testing.T) {
	sch := schema.Schema{Attributes: map[string]schema.Attribute{"id": schema.StringAttribute{Computed: true}}}
	typ := sch.Type().TerraformType(context.Background())
	state := func(id *string) *tfsdk.State {
		var v tftypes.Value
		if id == nil {
			v = tftypes.NewValue(typ, nil)
		} else {
			v = tftypes.NewValue(typ, map[string]tftypes.Value{"id": tftypes.NewValue(tftypes.String, *id)})
		}
		return &tfsdk.State{Schema: sch, Raw: v}
	}
	id := "7"

	c := newChecker(ModeError, false)
	c.NoteManagedState(context.Background(), testResourceType, state(nil))
	if c.managed.matches(Match{ID: "7", ResourceType: testResourceType}) {
		t.Fatal("a removed resource must not be recorded")
	}
	c.NoteManagedState(context.Background(), testResourceType, state(&id))
	if !c.managed.matches(Match{ID: "7", ResourceType: testResourceType}) {
		t.Fatal("the state's id must be recorded")
	}

	var nilChecker *Checker
	nilChecker.NoteManagedState(context.Background(), testResourceType, state(&id))
	c.NoteManagedState(context.Background(), testResourceType, nil)
}

// TestCreateConflictHint_RecordedByCheck guards resources that call Check directly
// instead of through ReportPlan or ReportAttributePlan: the rules the hint names are
// recorded by the check itself, so a 409 on create is still explained.
func TestCreateConflictHint_RecordedByCheck(t *testing.T) {
	c := newChecker(ModeError, false)
	dup := conflict("Duplicate name")
	if got := c.CreateConflictHint(dup, testResourceType); got != "" {
		t.Fatalf("no rules recorded yet, hint must be empty: %q", got)
	}

	c.Check(context.Background(), request(widgetNamespace(nil, nil), []string{"a"}, nil, ""))

	got := c.CreateConflictHint(dup, testResourceType)
	if !strings.Contains(got, "Another resource in this configuration") {
		t.Errorf("a direct Check must record the rules the hint names:\n%q", got)
	}
}
