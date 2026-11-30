// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package conformance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/jamf/jamfplatform-go-sdk/jamfplatform"

	jamfprovider "github.com/jamf/terraform-provider-jamfplatform/internal/provider"
	"github.com/jamf/terraform-provider-jamfplatform/internal/providerdata"
)

// unknownBlockMaxDepth bounds how far TestPlanTimeStepsTolerateUnknownBlocks
// descends through single objects: `scope` is depth 1 and
// `scope.limitations` depth 2.
const unknownBlockMaxDepth = 3

// TestPlanTimeStepsTolerateUnknownBlocks pins that no plan-time step fails a
// plan because a whole block or collection is unknown. Terraform plans a block
// as unknown when its entire value depends on something not yet known
// (`scope = terraform_data.x.output`, a module output built from another
// resource, a conditional on an unknown value, a `for` expression over a data
// source deferred to apply). A step that decodes the whole plan or
// configuration into a model holding that block as a struct pointer or a struct
// slice then fails with the framework's "Value Conversion Error ... Received
// unknown value", which Terraform reports as a provider bug and which aborts
// the plan. Literal HCL in an acceptance test never produces this shape, which
// is how it shipped (STYLE_GUIDE §Config-time validators MUST defer on unknown
// values).
//
// For every resource, and every action, each object or collection attribute
// (and block) at the top level, and beneath an object down to
// unknownBlockMaxDepth, is made unknown in turn with everything else null. The
// resource's ValidateConfig, each of its ConfigValidators and its ModifyPlan run
// on that value, ModifyPlan in a create shape (prior state null) and an update
// shape (prior state an object of nulls). A computed-only attribute is unknown
// in the plan alone, because configuration can never hold it. Any conversion
// diagnostic, or a panic, fails the test.
//
// Each construct is configured against a stub gateway (unknownBlockGateway)
// that reports a Jamf Pro version and answers every other request 404, so a
// ModifyPlan that returns early on a nil client or directory searcher runs past
// that guard. Impact alerts and the name collision check stay disabled: both
// skip their own work when the plan does not decode, so they cannot surface the
// error this test looks for.
//
// Limits. A step that returns before decoding because a lookup failed (the stub
// finds nothing) is exercised only up to that lookup, and a construct whose
// Configure refuses both stub scopes runs unconfigured; the test logs those.
// The steps behind such guards carry per-package unit tests instead. A list or
// set of objects is tried twice, wholly unknown and as a known collection
// holding one unknown element, and the validators declared on list-nested,
// set-nested and single-nested attributes are run on each case's value. Only
// object attributes are descended into, so a collection nested inside a
// collection element is not reached. Validators on primitive attributes and
// plan modifiers are not run: they receive one typed value and cannot hit a
// struct decode.
func TestPlanTimeStepsTolerateUnknownBlocks(t *testing.T) {
	ctx := context.Background()
	p, ok := jamfprovider.New("test")().(interface {
		provider.Provider
		provider.ProviderWithActions
	})
	if !ok {
		t.Fatal("provider no longer implements ProviderWithActions")
	}
	gateway := unknownBlockGateway(t)
	data := []*providerdata.Data{
		providerdata.New(jamfplatform.NewClient(gateway, "id", "secret", jamfplatform.WithRetryPolicy(0, 0, 0), jamfplatform.WithEnvironmentID("00000000-0000-0000-0000-000000000001"))),
		providerdata.New(jamfplatform.NewClient(gateway, "id", "secret", jamfplatform.WithRetryPolicy(0, 0, 0))),
	}

	var cases int
	var unconfigured []string
	for _, newResource := range p.Resources(ctx) {
		r, configured := configureUnknownBlockResource(ctx, newResource, data)
		var meta resource.MetadataResponse
		r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "jamfplatform"}, &meta)
		if !configured {
			unconfigured = append(unconfigured, meta.TypeName)
		}
		var sch resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &sch)
		s := sch.Schema
		configurable := func(p path.Path) bool {
			a, diags := s.AttributeAtPath(ctx, p)
			if diags.HasError() {
				return true
			}
			return a.IsOptional() || a.IsRequired()
		}
		for _, target := range unknownBlockTargets(s.Type(), path.Empty(), 1) {
			cases++
			name := meta.TypeName + "/" + target.String()
			nullState := tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}
			emptyState := tfsdk.State{Schema: s, Raw: unknownBlockEmptyObject(ctx, s.Type())}
			shapes := []bool{false}
			if unknownBlockHoldsObjects(ctx, s, target) {
				shapes = append(shapes, true)
			}
			for _, element := range shapes {
				label := name
				if element {
					cases++
					label += " [one unknown element]"
				}
				config, plan := unknownBlockValues(ctx, t, nullState, target, configurable(target), element)
				reportUnknownBlockDiags(t, label, "ValidateConfig", runResourceValidation(ctx, r, tfsdk.Config{Schema: s, Raw: config}))
				reportUnknownBlockDiags(t, label, "attribute validators", runAttributeValidators(ctx, s, target, tfsdk.Config{Schema: s, Raw: config}))
				reportUnknownBlockDiags(t, label, "ModifyPlan (create)", runResourceModifyPlan(ctx, r, config, plan, nullState))
				reportUnknownBlockDiags(t, label, "ModifyPlan (update)", runResourceModifyPlan(ctx, r, config, plan, emptyState))
			}
		}
	}

	for _, newAction := range p.Actions(ctx) {
		a, configured := configureUnknownBlockAction(ctx, newAction, data)
		var meta action.MetadataResponse
		a.Metadata(ctx, action.MetadataRequest{ProviderTypeName: "jamfplatform"}, &meta)
		if !configured {
			unconfigured = append(unconfigured, meta.TypeName)
		}
		var sch action.SchemaResponse
		a.Schema(ctx, action.SchemaRequest{}, &sch)
		s := sch.Schema
		for _, target := range unknownBlockTargets(s.Type(), path.Empty(), 1) {
			cases++
			name := meta.TypeName + "/" + target.String()
			base := tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}
			config, _ := unknownBlockValues(ctx, t, base, target, true, false)
			reportUnknownBlockDiags(t, name, "action validation", runActionValidation(ctx, a, tfsdk.Config{Schema: s, Raw: config}))
		}
	}

	if cases < 500 {
		t.Fatalf("exercised only %d unknown-block cases; the provider has far more object and collection attributes, so this walk is broken", cases)
	}
	t.Logf("exercised %d unknown-block cases", cases)
	if len(unconfigured) > 0 {
		t.Logf("ran unconfigured, so exercised only up to a nil-client guard: %s", strings.Join(unconfigured, ", "))
	}
}

// unknownBlockGateway is a stub Jamf gateway: it issues a token, reports a Jamf
// Pro version above every construct's floor, and answers anything else 404.
func unknownBlockGateway(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/auth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "token", "token_type": "Bearer", "expires_in": 3600})
		case strings.HasSuffix(r.URL.Path, "/jamf-pro-version"):
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "99.0.0"})
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"httpStatus": http.StatusNotFound, "errors": []any{}})
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// configureUnknownBlockResource builds the resource and configures it with the
// first provider data its Configure accepts, reporting whether any did.
func configureUnknownBlockResource(ctx context.Context, newResource func() resource.Resource, data []*providerdata.Data) (resource.Resource, bool) {
	r := newResource()
	if _, ok := r.(resource.ResourceWithConfigure); !ok {
		return r, true
	}
	for _, d := range data {
		candidate := newResource()
		resp := &resource.ConfigureResponse{}
		candidate.(resource.ResourceWithConfigure).Configure(ctx, resource.ConfigureRequest{ProviderData: d}, resp)
		if !resp.Diagnostics.HasError() {
			return candidate, true
		}
	}
	return r, false
}

// configureUnknownBlockAction is configureUnknownBlockResource for an action.
func configureUnknownBlockAction(ctx context.Context, newAction func() action.Action, data []*providerdata.Data) (action.Action, bool) {
	a := newAction()
	if _, ok := a.(action.ActionWithConfigure); !ok {
		return a, true
	}
	for _, d := range data {
		candidate := newAction()
		resp := &action.ConfigureResponse{}
		candidate.(action.ActionWithConfigure).Configure(ctx, action.ConfigureRequest{ProviderData: d}, resp)
		if !resp.Diagnostics.HasError() {
			return candidate, true
		}
	}
	return a, false
}

// unknownBlockTargets lists every object or collection attribute beneath the
// object type typ, at prefix, descending through object attributes only.
func unknownBlockTargets(typ attr.Type, prefix path.Path, depth int) []path.Path {
	object, ok := typ.(attr.TypeWithAttributeTypes)
	if !ok || depth > unknownBlockMaxDepth {
		return nil
	}
	names := make([]string, 0, len(object.AttributeTypes()))
	for name := range object.AttributeTypes() {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []path.Path
	for _, name := range names {
		child := object.AttributeTypes()[name]
		p := prefix.AtName(name)
		switch child.(type) {
		case attr.TypeWithAttributeTypes:
			out = append(out, p)
			out = append(out, unknownBlockTargets(child, p, depth+1)...)
		case attr.TypeWithElementType:
			out = append(out, p)
		}
	}
	return out
}

// unknownBlockValues returns the configuration and plan for one case: an
// object whose attributes are all null except target, which is unknown in the
// plan and, when the attribute is configurable, in the configuration too.
// With element set, target is instead a known list or set holding one unknown
// object element, the shape a configuration builds by listing one entry taken
// from a value known only at apply. schema carries the construct's schema.
func unknownBlockValues(ctx context.Context, t *testing.T, schema tfsdk.State, target path.Path, configurable, element bool) (config, plan tftypes.Value) {
	t.Helper()
	typ, diags := schema.Schema.TypeAtPath(ctx, target)
	if diags.HasError() {
		t.Fatalf("type at %s: %v", target, diags)
	}
	raw := tftypes.NewValue(typ.TerraformType(ctx), tftypes.UnknownValue)
	if element {
		elementType := typ.(attr.TypeWithElementType).ElementType().TerraformType(ctx)
		raw = tftypes.NewValue(typ.TerraformType(ctx), []tftypes.Value{tftypes.NewValue(elementType, tftypes.UnknownValue)})
	}
	unknown, err := typ.ValueFromTerraform(ctx, raw)
	if err != nil {
		t.Fatalf("unknown value at %s: %v", target, err)
	}
	empty := unknownBlockEmptyObject(ctx, schema.Schema.Type())
	state := tfsdk.State{Schema: schema.Schema, Raw: empty.Copy()}
	if diags := state.SetAttribute(ctx, target, unknown); diags.HasError() {
		t.Fatalf("setting %s unknown: %v", target, diags)
	}
	if configurable {
		return state.Raw, state.Raw
	}
	return empty, state.Raw
}

// unknownBlockEmptyObject is a known object of type typ whose attributes are
// all null, the prior state of the update shape.
func unknownBlockEmptyObject(ctx context.Context, typ attr.Type) tftypes.Value {
	objectType := typ.TerraformType(ctx).(tftypes.Object)
	values := make(map[string]tftypes.Value, len(objectType.AttributeTypes))
	for name, attrType := range objectType.AttributeTypes {
		values[name] = tftypes.NewValue(attrType, nil)
	}
	return tftypes.NewValue(objectType, values)
}

// unknownBlockHoldsObjects reports whether target is a list or set whose
// elements are objects, the collections a single unknown element can break.
func unknownBlockHoldsObjects(ctx context.Context, s rschema.Schema, target path.Path) bool {
	typ, diags := s.TypeAtPath(ctx, target)
	if diags.HasError() {
		return false
	}
	switch typ.TerraformType(ctx).(type) {
	case tftypes.List, tftypes.Set:
	default:
		return false
	}
	collection, ok := typ.(attr.TypeWithElementType)
	if !ok {
		return false
	}
	_, objects := collection.ElementType().(attr.TypeWithAttributeTypes)
	return objects
}

// runAttributeValidators runs the validators declared on the attribute at
// target with the value config holds there, the way the framework does during
// validation. ValidateConfig and ConfigValidators do not reach them, and an
// attribute validator that converts the elements of its value into structs
// fails on an unknown element the same way a whole-model decode does.
func runAttributeValidators(ctx context.Context, s rschema.Schema, target path.Path, config tfsdk.Config) (diags diag.Diagnostics) {
	defer recoverUnknownBlockPanic(&diags)
	a, attrDiags := s.AttributeAtPath(ctx, target)
	if attrDiags.HasError() {
		return nil
	}
	var value attr.Value
	if getDiags := config.GetAttribute(ctx, target, &value); getDiags.HasError() {
		return nil
	}
	switch typed := a.(type) {
	case rschema.ListNestedAttribute:
		list, _ := value.(basetypes.ListValuable).ToListValue(ctx)
		for _, v := range typed.Validators {
			resp := &validator.ListResponse{}
			v.ValidateList(ctx, validator.ListRequest{Path: target, Config: config, ConfigValue: list}, resp)
			diags.Append(resp.Diagnostics...)
		}
	case rschema.SetNestedAttribute:
		set, _ := value.(basetypes.SetValuable).ToSetValue(ctx)
		for _, v := range typed.Validators {
			resp := &validator.SetResponse{}
			v.ValidateSet(ctx, validator.SetRequest{Path: target, Config: config, ConfigValue: set}, resp)
			diags.Append(resp.Diagnostics...)
		}
	case rschema.SingleNestedAttribute:
		object, _ := value.(basetypes.ObjectValuable).ToObjectValue(ctx)
		for _, v := range typed.Validators {
			resp := &validator.ObjectResponse{}
			v.ValidateObject(ctx, validator.ObjectRequest{Path: target, Config: config, ConfigValue: object}, resp)
			diags.Append(resp.Diagnostics...)
		}
	}
	return diags
}

// runResourceValidation runs the resource's ValidateConfig and every one of its
// ConfigValidators on config.
func runResourceValidation(ctx context.Context, r resource.Resource, config tfsdk.Config) (diags diag.Diagnostics) {
	defer recoverUnknownBlockPanic(&diags)
	req := resource.ValidateConfigRequest{Config: config}
	if v, ok := r.(resource.ResourceWithValidateConfig); ok {
		resp := &resource.ValidateConfigResponse{}
		v.ValidateConfig(ctx, req, resp)
		diags.Append(resp.Diagnostics...)
	}
	if v, ok := r.(resource.ResourceWithConfigValidators); ok {
		for _, validator := range v.ConfigValidators(ctx) {
			resp := &resource.ValidateConfigResponse{}
			validator.ValidateResource(ctx, req, resp)
			diags.Append(resp.Diagnostics...)
		}
	}
	return diags
}

// runResourceModifyPlan runs the resource's ModifyPlan with the given prior
// state.
func runResourceModifyPlan(ctx context.Context, r resource.Resource, config, plan tftypes.Value, state tfsdk.State) (diags diag.Diagnostics) {
	defer recoverUnknownBlockPanic(&diags)
	m, ok := r.(resource.ResourceWithModifyPlan)
	if !ok {
		return nil
	}
	schema := state.Schema
	req := resource.ModifyPlanRequest{
		Config: tfsdk.Config{Schema: schema, Raw: config},
		Plan:   tfsdk.Plan{Schema: schema, Raw: plan},
		State:  state,
	}
	resp := &resource.ModifyPlanResponse{Plan: req.Plan}
	m.ModifyPlan(ctx, req, resp)
	return resp.Diagnostics
}

// runActionValidation runs the action's ValidateConfig, each of its
// ConfigValidators and its ModifyPlan on config.
func runActionValidation(ctx context.Context, a action.Action, config tfsdk.Config) (diags diag.Diagnostics) {
	defer recoverUnknownBlockPanic(&diags)
	req := action.ValidateConfigRequest{Config: config}
	if v, ok := a.(action.ActionWithValidateConfig); ok {
		resp := &action.ValidateConfigResponse{}
		v.ValidateConfig(ctx, req, resp)
		diags.Append(resp.Diagnostics...)
	}
	if v, ok := a.(action.ActionWithConfigValidators); ok {
		for _, validator := range v.ConfigValidators(ctx) {
			resp := &action.ValidateConfigResponse{}
			validator.ValidateAction(ctx, req, resp)
			diags.Append(resp.Diagnostics...)
		}
	}
	if m, ok := a.(action.ActionWithModifyPlan); ok {
		resp := &action.ModifyPlanResponse{}
		m.ModifyPlan(ctx, action.ModifyPlanRequest{Config: config}, resp)
		diags.Append(resp.Diagnostics...)
	}
	return diags
}

// recoverUnknownBlockPanic turns a panic in a plan-time step into an error
// diagnostic, so one construct cannot hide the rest of the walk.
func recoverUnknownBlockPanic(diags *diag.Diagnostics) {
	if r := recover(); r != nil {
		diags.AddError("panic", fmt.Sprint(r))
	}
}

// reportUnknownBlockDiags fails the test on a conversion diagnostic or a panic.
func reportUnknownBlockDiags(t *testing.T, name, step string, diags diag.Diagnostics) {
	t.Helper()
	for _, d := range diags {
		if d.Summary() == "Value Conversion Error" || strings.Contains(d.Detail(), "Received unknown value") || d.Summary() == "panic" {
			t.Errorf("%s: %s: %s: %s", name, step, d.Summary(), d.Detail())
		}
	}
}
