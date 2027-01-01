// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package planmodifiers

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

var matchingElemType = tftypes.Object{AttributeTypes: map[string]tftypes.Type{
	"name":  tftypes.String,
	"value": tftypes.String,
	"flag":  tftypes.Bool,
}}

func matchingElem(name, value string, flag any) tftypes.Value {
	return tftypes.NewValue(matchingElemType, map[string]tftypes.Value{
		"name":  tftypes.NewValue(tftypes.String, name),
		"value": tftypes.NewValue(tftypes.String, value),
		"flag":  tftypes.NewValue(tftypes.Bool, flag),
	})
}

func matchingRoot(elems ...tftypes.Value) tftypes.Value {
	listType := tftypes.List{ElementType: matchingElemType}
	return tftypes.NewValue(tftypes.Object{AttributeTypes: map[string]tftypes.Type{"items": listType}},
		map[string]tftypes.Value{"items": tftypes.NewValue(listType, elems)})
}

func matchingSchema() schema.Schema {
	return schema.Schema{Attributes: map[string]schema.Attribute{
		"items": schema.ListNestedAttribute{
			Optional: true,
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"name":  schema.StringAttribute{Required: true},
				"value": schema.StringAttribute{Required: true},
				"flag":  schema.BoolAttribute{Optional: true, Computed: true},
			}},
		},
	}}
}

// runMatching plans the flag of element idx with the framework's view of an
// omitted Optional+Computed attribute: configuration null, plan Unknown, and
// the prior value at the same index as StateValue.
func runMatching(t *testing.T, state, plan tftypes.Value, idx int) types.Bool {
	t.Helper()
	ctx := context.Background()
	sch := matchingSchema()
	st := tfsdk.State{Schema: sch, Raw: state}
	p := path.Root("items").AtListIndex(idx).AtName("flag")

	stateValue := types.BoolNull()
	if !state.IsNull() {
		_ = st.GetAttribute(ctx, p, &stateValue)
	}
	resp := &planmodifier.BoolResponse{PlanValue: types.BoolUnknown()}
	UseMatchingElementStateForUnknownBool("name", "value").PlanModifyBool(ctx, planmodifier.BoolRequest{
		Path: p, Plan: tfsdk.Plan{Schema: sch, Raw: plan}, State: st,
		PlanValue: types.BoolUnknown(), ConfigValue: types.BoolNull(), StateValue: stateValue,
	}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("diagnostics: %v", resp.Diagnostics)
	}
	return resp.PlanValue
}

func TestUseMatchingElementStateForUnknown(t *testing.T) {
	t.Parallel()
	unknown := func(name, value string) tftypes.Value { return matchingElem(name, value, tftypes.UnknownValue) }

	for _, tc := range []struct {
		name  string
		state tftypes.Value
		plan  tftypes.Value
		idx   int
		want  types.Bool
	}{
		{
			name:  "same element at the same index → carried",
			state: matchingRoot(matchingElem("serial", "A", true)),
			plan:  matchingRoot(unknown("serial", "A")),
			want:  types.BoolValue(true),
		},
		{
			name:  "a different element took the index → left Unknown",
			state: matchingRoot(matchingElem("serial", "A", true)),
			plan:  matchingRoot(unknown("serial", "B")),
			want:  types.BoolUnknown(),
		},
		{
			name:  "prepend: the new element does not inherit index 0",
			state: matchingRoot(matchingElem("serial", "A", false), matchingElem("serial", "B", true)),
			plan:  matchingRoot(unknown("serial", "N"), unknown("serial", "A"), unknown("serial", "B")),
			idx:   0,
			want:  types.BoolUnknown(),
		},
		{
			name:  "prepend: the shifted element does not inherit its successor's value",
			state: matchingRoot(matchingElem("serial", "A", false), matchingElem("serial", "B", true)),
			plan:  matchingRoot(unknown("serial", "N"), unknown("serial", "A"), unknown("serial", "B")),
			idx:   1,
			want:  types.BoolUnknown(),
		},
		{
			name:  "appended element past the end of state → left Unknown",
			state: matchingRoot(matchingElem("serial", "A", true)),
			plan:  matchingRoot(unknown("serial", "A"), unknown("serial", "B")),
			idx:   1,
			want:  types.BoolUnknown(),
		},
		{
			name:  "prior value null → left Unknown",
			state: matchingRoot(matchingElem("serial", "A", nil)),
			plan:  matchingRoot(unknown("serial", "A")),
			want:  types.BoolUnknown(),
		},
		{
			name:  "create (no state) → left Unknown",
			state: tftypes.NewValue(matchingRoot().Type(), nil),
			plan:  matchingRoot(unknown("serial", "A")),
			want:  types.BoolUnknown(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := runMatching(t, tc.state, tc.plan, tc.idx); !got.Equal(tc.want) {
				t.Errorf("flag = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestUseMatchingElementStateForUnknown_KnownPlanValueIsKept(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sch := matchingSchema()
	state := tfsdk.State{Schema: sch, Raw: matchingRoot(matchingElem("serial", "A", true))}
	plan := tfsdk.Plan{Schema: sch, Raw: matchingRoot(matchingElem("serial", "A", false))}

	resp := &planmodifier.BoolResponse{PlanValue: types.BoolValue(false)}
	UseMatchingElementStateForUnknownBool("name", "value").PlanModifyBool(ctx, planmodifier.BoolRequest{
		Path: path.Root("items").AtListIndex(0).AtName("flag"), Plan: plan, State: state,
		PlanValue: types.BoolValue(false), ConfigValue: types.BoolValue(false), StateValue: types.BoolValue(true),
	}, resp)
	if !resp.PlanValue.Equal(types.BoolValue(false)) {
		t.Errorf("a configured value was overwritten: %v", resp.PlanValue)
	}
}
