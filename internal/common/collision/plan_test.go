// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package collision

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

var reportIdentitySchema = identityschema.Schema{
	Attributes: map[string]identityschema.Attribute{
		"id": identityschema.StringAttribute{RequiredForImport: true},
	},
}

// withIdentity gives a request the resource identity Terraform sends. A nil id
// is the null identity of a create, which is what the framework passes when
// Terraform sends none.
func withIdentity(req resource.ModifyPlanRequest, id *string) resource.ModifyPlanRequest {
	typ := reportIdentitySchema.Type().TerraformType(context.Background())
	raw := tftypes.NewValue(typ, nil)
	if id != nil {
		raw = tftypes.NewValue(typ, map[string]tftypes.Value{"id": str(*id)})
	}
	req.Identity = &tfsdk.ResourceIdentity{Schema: reportIdentitySchema, Raw: raw}
	return req
}

func replacementReport(entries []Entry) AttributeReport {
	return attributeReport(widgetNamespace(entries, nil))
}

// replacementPlan is the second PlanResourceChange call Terraform makes for a
// replacement: no prior state, and the identity of the object being replaced.
func replacementPlan(id string) resource.ModifyPlanRequest {
	return withIdentity(planRequest(nullObject(), reportObject(unknownString, str("kept"))), &id)
}

func createPlan() resource.ModifyPlanRequest {
	return withIdentity(planRequest(nullObject(), reportObject(unknownString, str("kept"))), nil)
}

func TestReportAttributePlan_ReplacementDoesNotCollideWithItself(t *testing.T) {
	ctx := context.Background()
	rep := replacementReport([]Entry{{ID: "7", Key: "kept"}})
	obj := reportObject(str("7"), str("kept"))

	var update resource.ModifyPlanResponse
	ReportAttributePlan(ctx, planRequest(obj, obj), &update, rep)
	if len(update.Diagnostics) != 0 {
		t.Fatalf("an unchanged name must not be checked, got %v", update.Diagnostics)
	}

	var create resource.ModifyPlanResponse
	ReportAttributePlan(ctx, replacementPlan("7"), &create, rep)
	if len(create.Diagnostics) != 0 {
		t.Fatalf("the object being replaced must not collide with itself, got %v", create.Diagnostics)
	}
}

func TestReportAttributePlan_ReplacementIdentityAloneIsEnough(t *testing.T) {
	var resp resource.ModifyPlanResponse
	ReportAttributePlan(context.Background(), replacementPlan("7"), &resp, replacementReport([]Entry{{ID: "7", Key: "kept"}}))
	if len(resp.Diagnostics) != 0 {
		t.Fatalf("the identity must identify the object being replaced without an earlier plan, got %v", resp.Diagnostics)
	}
}

func TestReportAttributePlan_NewResourceStillCollidesWithAnUnreplacedObject(t *testing.T) {
	ctx := context.Background()
	rep := replacementReport([]Entry{{ID: "7", Key: "kept"}})
	obj := reportObject(str("7"), str("kept"))

	var update resource.ModifyPlanResponse
	ReportAttributePlan(ctx, planRequest(obj, reportObject(str("7"), str("kept"))), &update, rep)

	var create resource.ModifyPlanResponse
	ReportAttributePlan(ctx, createPlan(), &create, rep)
	if !create.Diagnostics.HasError() {
		t.Fatal("a new resource taking the name of an object that is not being replaced must collide, even when that object has pending changes")
	}
}

func TestReportAttributePlan_ReplacementIsPerResourceType(t *testing.T) {
	rep := replacementReport([]Entry{{ID: "7", Key: "kept"}})
	other := rep
	other.ResourceType = "jamfplatform_pro_other"
	var create resource.ModifyPlanResponse
	ReportAttributePlan(context.Background(), replacementPlan("7"), &create, other)
	if !create.Diagnostics.HasError() {
		t.Fatal("an identity of one resource type must not excuse another")
	}
}

// TestReportAttributePlan_TaintedReplacementWarns covers `terraform taint`: the
// replacement is planned as a plain create, and only the Read of the tainted
// object recorded it. The plan must not fail.
func TestReportAttributePlan_TaintedReplacementWarns(t *testing.T) {
	rep := replacementReport([]Entry{{ID: "7", Key: "kept"}})
	rep.Checker.NoteManaged(testResourceType, "7")

	var create resource.ModifyPlanResponse
	ReportAttributePlan(context.Background(), createPlan(), &create, rep)
	if create.Diagnostics.HasError() || create.Diagnostics.WarningsCount() != 1 {
		t.Fatalf("a tainted resource's replacement must warn, not fail, got %v", create.Diagnostics)
	}
}

func TestReportAttributePlan_SiblingHoldingTheNameIsAnError(t *testing.T) {
	ctx := context.Background()
	rep := replacementReport([]Entry{{ID: "7", Key: "kept"}})
	rep.Checker.NoteManaged(testResourceType, "7")
	obj := reportObject(str("7"), str("kept"))

	var sibling resource.ModifyPlanResponse
	ReportAttributePlan(ctx, planRequest(obj, obj), &sibling, rep)

	var create resource.ModifyPlanResponse
	ReportAttributePlan(ctx, createPlan(), &create, rep)
	if !create.Diagnostics.HasError() {
		t.Fatalf("a new resource taking the name another resource holds must fail, got %v", create.Diagnostics)
	}
}

// TestReportAttributePlan_DestroyRecordsTheObject covers a resource block renamed
// without a moved block: the old address is planned for destroy, and the new one
// must still be told the name is held.
func TestReportAttributePlan_DestroyRecordsTheObject(t *testing.T) {
	ctx := context.Background()
	rep := replacementReport([]Entry{{ID: "7", Key: "kept"}})
	rep.Checker.NoteManaged(testResourceType, "7")

	var destroy resource.ModifyPlanResponse
	ReportAttributePlan(ctx, planRequest(reportObject(str("7"), str("kept")), nullObject()), &destroy, rep)
	if len(destroy.Diagnostics) != 0 {
		t.Fatalf("a destroy is never a collision, got %v", destroy.Diagnostics)
	}

	var create resource.ModifyPlanResponse
	ReportAttributePlan(ctx, createPlan(), &create, rep)
	if !create.Diagnostics.HasError() {
		t.Fatalf("a new resource taking the name of an object planned for destroy must fail, got %v", create.Diagnostics)
	}
}

func TestReportPlan_ReplacementIdentityIsSelf(t *testing.T) {
	ns := widgetNamespace([]Entry{{ID: "7", Key: "kept"}}, nil)
	rep := PlanReport[reportModel]{
		Checker:      newChecker(ModeError, false),
		ResourceType: testResourceType,
		Rules: []Rule[reportModel]{{
			Namespace: ns,
			Path:      path.Root("name"),
			Keys:      func(m *reportModel) []types.String { return []types.String{m.Name} },
		}},
	}
	var resp resource.ModifyPlanResponse
	ReportPlan(context.Background(), replacementPlan("7"), &resp, rep)
	if len(resp.Diagnostics) != 0 {
		t.Fatalf("ReportPlan must read the object's own ID from the identity on a replacement, got %v", resp.Diagnostics)
	}

	var create resource.ModifyPlanResponse
	ReportPlan(context.Background(), createPlan(), &create, rep)
	if !create.Diagnostics.HasError() {
		t.Fatal("a create with a null identity must still collide")
	}
}

func TestNotePlan(t *testing.T) {
	ctx := context.Background()
	c := newChecker(ModeError, false)
	id := "9"

	if got := c.NotePlan(ctx, createPlan(), testResourceType, path.Path{}); got != "" {
		t.Errorf("a create has no ID, got %q", got)
	}
	if got := c.NotePlan(ctx, planRequest(nullObject(), reportObject(unknownString, str("kept"))), testResourceType, path.Path{}); got != "" {
		t.Errorf("a request with no identity at all has no ID, got %q", got)
	}
	if got := c.NotePlan(ctx, replacementPlan("7"), testResourceType, path.Path{}); got != "7" {
		t.Errorf("a replacement's ID comes from the identity, got %q", got)
	}
	if c.planned.matches(Match{ID: "7", ResourceType: testResourceType}) {
		t.Error("a replacement has no prior state and must not be recorded as planned")
	}

	update := withIdentity(planRequest(reportObject(str("8"), str("kept")), reportObject(str("8"), str("kept"))), &id)
	if got := c.NotePlan(ctx, update, testResourceType, path.Path{}); got != "8" {
		t.Errorf("prior state is read before the identity, got %q", got)
	}
	if !c.planned.matches(Match{ID: "8", ResourceType: testResourceType}) {
		t.Error("a plan from prior state must be recorded")
	}

	var nilChecker *Checker
	if got := nilChecker.NotePlan(ctx, update, testResourceType, path.Path{}); got != "" {
		t.Errorf("a nil checker returns no ID, got %q", got)
	}
}
