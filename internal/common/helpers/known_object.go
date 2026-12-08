// Copyright Jamf Software LLC 2026
// SPDX-License-Identifier: MPL-2.0

package helpers

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

// AttributeReader is what a plan, configuration or prior state offers a
// plan-time step: tfsdk.Plan, tfsdk.Config and tfsdk.State all satisfy it.
type AttributeReader interface {
	GetAttribute(ctx context.Context, p path.Path, target any) diag.Diagnostics
}

// KnownObjectAt decodes the object attribute at p into a new T for a plan-time
// step, and returns nil, with no diagnostic, when the object is null or
// unknown.
//
// It exists because a plan-time step must not decode a whole plan or
// configuration into a resource model that holds blocks as struct pointers. A
// block whose entire value depends on something not yet known (`scope =
// terraform_data.x.output`) is unknown at plan time, and the framework refuses
// an unknown value into a struct pointer with a "Value Conversion Error" that
// tells the operator to report a provider bug, which fails the plan. Reading
// the one block a step needs as a types.Object first, and decoding it only when
// it is known, avoids that (STYLE_GUIDE §Config-time validators MUST defer on
// unknown values).
//
// Two limits. A nil result means absent or not yet known, so use it only where
// both mean "skip": the framework also reads a path beneath a wholly unknown
// parent as null, so nil cannot tell a missing block from one inside an unknown
// block. A required-when check must read the parent itself. And T must hold
// only framework value types (types.String, types.Set and so on), because an
// unknown nested block inside a known one fails the decode in the same way.
func KnownObjectAt[T any](ctx context.Context, source AttributeReader, p path.Path) (*T, diag.Diagnostics) {
	var object types.Object
	diags := source.GetAttribute(ctx, p, &object)
	if diags.HasError() || object.IsNull() || object.IsUnknown() {
		return nil, diags
	}
	var out T
	diags.Append(object.As(ctx, &out, basetypes.ObjectAsOptions{})...)
	if diags.HasError() {
		return nil, diags
	}
	return &out, diags
}
