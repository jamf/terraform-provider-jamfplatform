// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package planmodifiers

import (
	"context"
	"maps"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

var (
	codLeafType  = tftypes.Object{AttributeTypes: map[string]tftypes.Type{"leaf": tftypes.Bool}}
	codOuterType = tftypes.Object{AttributeTypes: map[string]tftypes.Type{"inner": codLeafType}}
	codRootType  = tftypes.Object{AttributeTypes: map[string]tftypes.Type{
		"kind":  tftypes.String,
		"flag":  tftypes.Bool,
		"blk":   codLeafType,
		"outer": codOuterType,
		"items": tftypes.List{ElementType: codLeafType},
	}}
)

func codSchema() schema.Schema {
	leaf := map[string]schema.Attribute{"leaf": schema.BoolAttribute{Optional: true, Computed: true}}
	return schema.Schema{Attributes: map[string]schema.Attribute{
		"kind": schema.StringAttribute{Optional: true},
		"flag": schema.BoolAttribute{Optional: true, Computed: true},
		"blk":  schema.SingleNestedAttribute{Optional: true, Attributes: leaf},
		"outer": schema.SingleNestedAttribute{Optional: true, Attributes: map[string]schema.Attribute{
			"inner": schema.SingleNestedAttribute{Required: true, Attributes: leaf},
		}},
		"items": schema.ListNestedAttribute{Optional: true, NestedObject: schema.NestedAttributeObject{Attributes: leaf}},
	}}
}

// codObject is a fixture object value. Every key of the root type not named in
// vals is null.
func codObject(vals map[string]tftypes.Value) tftypes.Value {
	all := map[string]tftypes.Value{}
	for k, typ := range codRootType.AttributeTypes {
		all[k] = tftypes.NewValue(typ, nil)
	}
	maps.Copy(all, vals)
	return tftypes.NewValue(codRootType, all)
}

func codLeaf(v any) tftypes.Value {
	return tftypes.NewValue(codLeafType, map[string]tftypes.Value{"leaf": tftypes.NewValue(tftypes.Bool, v)})
}

var codNullState = tfsdk.State{Schema: codSchema(), Raw: tftypes.NewValue(codRootType, nil)}

func codState(vals map[string]tftypes.Value) tfsdk.State {
	return tfsdk.State{Schema: codSchema(), Raw: codObject(vals)}
}

// TestCreateOnlyDefaultBool covers every branch: the value is planned only
// where the object holding the attribute is new, a stored value is carried,
// and anything configured or already known is left alone.
func TestCreateOnlyDefaultBool(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	top := path.Root("flag")
	inBlock := path.Root("blk").AtName("leaf")
	inInner := path.Root("outer").AtName("inner").AtName("leaf")
	inElement := path.Root("items").AtListIndex(0).AtName("leaf")

	for _, tc := range []struct {
		name       string
		path       path.Path
		state      tfsdk.State
		stateValue types.Bool
		config     types.Bool
		plan       types.Bool
		want       types.Bool
	}{
		{
			name:       "create: omitted plans the value",
			path:       top,
			state:      codNullState,
			stateValue: types.BoolNull(),
			config:     types.BoolNull(),
			plan:       types.BoolUnknown(),
			want:       types.BoolValue(true),
		},
		{
			name:       "replace: the re-plan has null prior state, so it plans the value as a create does",
			path:       inBlock,
			state:      codNullState,
			stateValue: types.BoolNull(),
			config:     types.BoolNull(),
			plan:       types.BoolUnknown(),
			want:       types.BoolValue(true),
		},
		{
			name:       "update: omitted carries the stored value, not the create value",
			path:       top,
			state:      codState(map[string]tftypes.Value{"flag": tftypes.NewValue(tftypes.Bool, false)}),
			stateValue: types.BoolValue(false),
			config:     types.BoolNull(),
			plan:       types.BoolUnknown(),
			want:       types.BoolValue(false),
		},
		{
			name:       "update: a null stored value stays unknown",
			path:       top,
			state:      codState(nil),
			stateValue: types.BoolNull(),
			config:     types.BoolNull(),
			plan:       types.BoolUnknown(),
			want:       types.BoolUnknown(),
		},
		{
			name:       "configured value wins",
			path:       top,
			state:      codState(map[string]tftypes.Value{"flag": tftypes.NewValue(tftypes.Bool, false)}),
			stateValue: types.BoolValue(false),
			config:     types.BoolValue(true),
			plan:       types.BoolValue(true),
			want:       types.BoolValue(true),
		},
		{
			name:       "configured value wins on create",
			path:       top,
			state:      codNullState,
			stateValue: types.BoolNull(),
			config:     types.BoolValue(false),
			plan:       types.BoolValue(false),
			want:       types.BoolValue(false),
		},
		{
			name:       "unknown configuration stays unknown",
			path:       top,
			state:      codState(map[string]tftypes.Value{"flag": tftypes.NewValue(tftypes.Bool, false)}),
			stateValue: types.BoolValue(false),
			config:     types.BoolUnknown(),
			plan:       types.BoolUnknown(),
			want:       types.BoolUnknown(),
		},
		{
			name:       "unknown configuration stays unknown on create",
			path:       top,
			state:      codNullState,
			stateValue: types.BoolNull(),
			config:     types.BoolUnknown(),
			plan:       types.BoolUnknown(),
			want:       types.BoolUnknown(),
		},
		{
			name:       "an unchanged plan is left alone",
			path:       top,
			state:      codState(map[string]tftypes.Value{"flag": tftypes.NewValue(tftypes.Bool, false)}),
			stateValue: types.BoolValue(false),
			config:     types.BoolNull(),
			plan:       types.BoolValue(false),
			want:       types.BoolValue(false),
		},
		{
			name:       "block added to an existing object plans the value",
			path:       inBlock,
			state:      codState(nil),
			stateValue: types.BoolNull(),
			config:     types.BoolNull(),
			plan:       types.BoolUnknown(),
			want:       types.BoolValue(true),
		},
		{
			name:       "existing block carries the stored value",
			path:       inBlock,
			state:      codState(map[string]tftypes.Value{"blk": codLeaf(false)}),
			stateValue: types.BoolValue(false),
			config:     types.BoolNull(),
			plan:       types.BoolUnknown(),
			want:       types.BoolValue(false),
		},
		{
			name:       "existing block with a null stored value stays unknown",
			path:       inBlock,
			state:      codState(map[string]tftypes.Value{"blk": codLeaf(nil)}),
			stateValue: types.BoolNull(),
			config:     types.BoolNull(),
			plan:       types.BoolUnknown(),
			want:       types.BoolUnknown(),
		},
		{
			name:       "required block under a new optional block plans the value",
			path:       inInner,
			state:      codState(nil),
			stateValue: types.BoolNull(),
			config:     types.BoolNull(),
			plan:       types.BoolUnknown(),
			want:       types.BoolValue(true),
		},
		{
			name:       "required block under an existing optional block carries the stored value",
			path:       inInner,
			state:      codState(map[string]tftypes.Value{"outer": tftypes.NewValue(codOuterType, map[string]tftypes.Value{"inner": codLeaf(false)})}),
			stateValue: types.BoolValue(false),
			config:     types.BoolNull(),
			plan:       types.BoolUnknown(),
			want:       types.BoolValue(false),
		},
		{
			name:       "list element of an existing object never plans the value",
			path:       inElement,
			state:      codState(nil),
			stateValue: types.BoolNull(),
			config:     types.BoolNull(),
			plan:       types.BoolUnknown(),
			want:       types.BoolUnknown(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := planmodifier.BoolRequest{
				Path:        tc.path,
				State:       tc.state,
				Plan:        tfsdk.Plan{Schema: codSchema(), Raw: codObject(nil)},
				ConfigValue: tc.config,
				StateValue:  tc.stateValue,
				PlanValue:   tc.plan,
			}
			resp := &planmodifier.BoolResponse{PlanValue: req.PlanValue}
			CreateOnlyDefaultBool(true).PlanModifyBool(ctx, req, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("diagnostics: %v", resp.Diagnostics)
			}
			if !resp.PlanValue.Equal(tc.want) {
				t.Errorf("planned %s, want %s", resp.PlanValue, tc.want)
			}
		})
	}
}

// TestCreateOnlyDefaultStringAndInt64 runs the create and update cases through
// the two siblings, which share holderIsNew with the bool and differ only in
// the value type.
func TestCreateOnlyDefaultStringAndInt64(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p := path.Root("flag")
	existing := codState(nil)

	stringCases := []struct {
		name  string
		state tfsdk.State
		prior types.String
		want  types.String
	}{
		{"create", codNullState, types.StringNull(), types.StringValue("Any")},
		{"update carries", existing, types.StringValue("Mac"), types.StringValue("Mac")},
		{"update null prior", existing, types.StringNull(), types.StringUnknown()},
	}
	for _, tc := range stringCases {
		req := planmodifier.StringRequest{Path: p, State: tc.state, ConfigValue: types.StringNull(), StateValue: tc.prior, PlanValue: types.StringUnknown()}
		resp := &planmodifier.StringResponse{PlanValue: req.PlanValue}
		CreateOnlyDefaultString("Any").PlanModifyString(ctx, req, resp)
		if !resp.PlanValue.Equal(tc.want) {
			t.Errorf("string %s: planned %s, want %s", tc.name, resp.PlanValue, tc.want)
		}
	}
	configured := planmodifier.StringRequest{Path: p, State: codNullState, ConfigValue: types.StringValue("Windows"), StateValue: types.StringNull(), PlanValue: types.StringValue("Windows")}
	configuredResp := &planmodifier.StringResponse{PlanValue: configured.PlanValue}
	CreateOnlyDefaultString("Any").PlanModifyString(ctx, configured, configuredResp)
	if !configuredResp.PlanValue.Equal(types.StringValue("Windows")) {
		t.Errorf("string configured: planned %s, want \"Windows\"", configuredResp.PlanValue)
	}

	int64Cases := []struct {
		name  string
		state tfsdk.State
		prior types.Int64
		want  types.Int64
	}{
		{"create", codNullState, types.Int64Null(), types.Int64Value(30)},
		{"update carries", existing, types.Int64Value(90), types.Int64Value(90)},
		{"update null prior", existing, types.Int64Null(), types.Int64Unknown()},
	}
	for _, tc := range int64Cases {
		req := planmodifier.Int64Request{Path: p, State: tc.state, ConfigValue: types.Int64Null(), StateValue: tc.prior, PlanValue: types.Int64Unknown()}
		resp := &planmodifier.Int64Response{PlanValue: req.PlanValue}
		CreateOnlyDefaultInt64(30).PlanModifyInt64(ctx, req, resp)
		if !resp.PlanValue.Equal(tc.want) {
			t.Errorf("int64 %s: planned %s, want %s", tc.name, resp.PlanValue, tc.want)
		}
	}
	unknownCfg := planmodifier.Int64Request{Path: p, State: existing, ConfigValue: types.Int64Unknown(), StateValue: types.Int64Value(90), PlanValue: types.Int64Unknown()}
	unknownResp := &planmodifier.Int64Response{PlanValue: unknownCfg.PlanValue}
	CreateOnlyDefaultInt64(30).PlanModifyInt64(ctx, unknownCfg, unknownResp)
	if !unknownResp.PlanValue.IsUnknown() {
		t.Errorf("int64 unknown configuration: planned %s, want unknown", unknownResp.PlanValue)
	}
}

// TestBoolWhenSiblingLeaves pins that the forced value is planned only on a
// transition of the discriminator away from its active value, with the
// attribute omitted.
func TestBoolWhenSiblingLeaves(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	str := func(v any) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
	plan := func(kind tftypes.Value) tfsdk.Plan {
		return tfsdk.Plan{Schema: codSchema(), Raw: codObject(map[string]tftypes.Value{"kind": kind})}
	}
	stateWith := func(kind tftypes.Value) tfsdk.State {
		return codState(map[string]tftypes.Value{"kind": kind, "flag": tftypes.NewValue(tftypes.Bool, false)})
	}

	for _, tc := range []struct {
		name   string
		state  tfsdk.State
		plan   tfsdk.Plan
		config types.Bool
		want   types.Bool
	}{
		{"leaving the active value plans the forced value", stateWith(str("SCRIPT")), plan(str("TEXT")), types.BoolNull(), types.BoolValue(true)},
		{"an unchanged sibling keeps the carried value", stateWith(str("TEXT")), plan(str("TEXT")), types.BoolNull(), types.BoolValue(false)},
		{"moving to the active value keeps the carried value", stateWith(str("TEXT")), plan(str("SCRIPT")), types.BoolNull(), types.BoolValue(false)},
		{"an unknown sibling keeps the carried value", stateWith(str("SCRIPT")), plan(tftypes.NewValue(tftypes.String, tftypes.UnknownValue)), types.BoolNull(), types.BoolValue(false)},
		{"a configured value wins", stateWith(str("SCRIPT")), plan(str("TEXT")), types.BoolValue(false), types.BoolValue(false)},
		{"create is left to the carry modifier", codNullState, plan(str("TEXT")), types.BoolNull(), types.BoolValue(false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := planmodifier.BoolRequest{
				Path:        path.Root("flag"),
				State:       tc.state,
				Plan:        tc.plan,
				ConfigValue: tc.config,
				StateValue:  types.BoolValue(false),
				PlanValue:   types.BoolValue(false),
			}
			resp := &planmodifier.BoolResponse{PlanValue: req.PlanValue}
			BoolWhenSiblingLeaves(path.Root("kind"), "SCRIPT", true).PlanModifyBool(ctx, req, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("diagnostics: %v", resp.Diagnostics)
			}
			if !resp.PlanValue.Equal(tc.want) {
				t.Errorf("planned %s, want %s", resp.PlanValue, tc.want)
			}
		})
	}
}
