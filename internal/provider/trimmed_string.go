// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// trimmedStringType is a string whose values are equal when they only
// differ in leading or trailing whitespace. Used for SSH public keys, which
// TransIP stores trimmed while file() keeps the trailing newline.
type trimmedStringType struct {
	basetypes.StringType
}

var (
	_ basetypes.StringTypable                    = trimmedStringType{}
	_ basetypes.StringValuableWithSemanticEquals = trimmedString{}
)

func (t trimmedStringType) Equal(o attr.Type) bool {
	_, ok := o.(trimmedStringType)
	return ok
}

func (t trimmedStringType) String() string { return "trimmedStringType" }

func (t trimmedStringType) ValueFromString(_ context.Context, in basetypes.StringValue) (basetypes.StringValuable, diag.Diagnostics) {
	return trimmedString{StringValue: in}, nil
}

func (t trimmedStringType) ValueFromTerraform(ctx context.Context, in tftypes.Value) (attr.Value, error) {
	v, err := t.StringType.ValueFromTerraform(ctx, in)
	if err != nil {
		return nil, err
	}
	sv, ok := v.(basetypes.StringValue)
	if !ok {
		return nil, fmt.Errorf("unexpected value type %T", v)
	}
	return trimmedString{StringValue: sv}, nil
}

func (t trimmedStringType) ValueType(context.Context) attr.Value { return trimmedString{} }

type trimmedString struct {
	basetypes.StringValue
}

func (v trimmedString) Type(context.Context) attr.Type { return trimmedStringType{} }

func (v trimmedString) Equal(o attr.Value) bool {
	other, ok := o.(trimmedString)
	return ok && v.StringValue.Equal(other.StringValue)
}

func (v trimmedString) StringSemanticEquals(_ context.Context, o basetypes.StringValuable) (bool, diag.Diagnostics) {
	other, ok := o.(trimmedString)
	if !ok {
		return false, nil
	}
	return strings.TrimSpace(v.ValueString()) == strings.TrimSpace(other.ValueString()), nil
}

func newTrimmedString(s string) trimmedString {
	return trimmedString{StringValue: basetypes.NewStringValue(s)}
}

// ignoreSurroundingSpace keeps the prior state value when the configured
// value only differs from it in leading or trailing whitespace. Semantic
// equality covers values the provider returns; this covers edits to the
// configuration itself, such as switching between file() and a literal, so
// they don't plan a replacement. Put it before RequiresReplace.
type ignoreSurroundingSpace struct{}

func (ignoreSurroundingSpace) Description(context.Context) string {
	return "Ignores leading and trailing whitespace changes."
}

func (m ignoreSurroundingSpace) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (ignoreSurroundingSpace) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.StateValue.IsNull() || req.PlanValue.IsNull() || req.PlanValue.IsUnknown() {
		return
	}
	if strings.TrimSpace(req.PlanValue.ValueString()) == strings.TrimSpace(req.StateValue.ValueString()) {
		resp.PlanValue = req.StateValue
	}
}
