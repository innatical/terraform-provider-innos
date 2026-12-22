package provider

import (
	"context"
	"fmt"
	"math/big"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/function"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/pelletier/go-toml/v2"
)

type tomlFunction struct{}

func newTomlFunction() function.Function {
	return &tomlFunction{}
}

func (f *tomlFunction) Metadata(_ context.Context, _ function.MetadataRequest, resp *function.MetadataResponse) {
	resp.Name = "toml"
}

func (f *tomlFunction) Definition(_ context.Context, _ function.DefinitionRequest, resp *function.DefinitionResponse) {
	resp.Definition = function.Definition{
		Summary:     "Writes a value as TOML",
		Description: "Turns an object, such as a deploy file written in HCL, into TOML. Null attributes are left out.",
		Parameters: []function.Parameter{
			function.DynamicParameter{Name: "value", Description: "An object to write as a TOML document."},
		},
		Return: function.StringReturn{},
	}
}

func (f *tomlFunction) Run(ctx context.Context, req function.RunRequest, resp *function.RunResponse) {
	var value types.Dynamic
	resp.Error = function.ConcatFuncErrors(req.Arguments.Get(ctx, &value))
	if resp.Error != nil {
		return
	}
	text, err := encodeTOML(value)
	if err != nil {
		resp.Error = function.NewArgumentFuncError(0, err.Error())
		return
	}
	resp.Error = function.ConcatFuncErrors(resp.Result.Set(ctx, text))
}

func encodeTOML(value attr.Value) (string, error) {
	native, err := toNative(value)
	if err != nil {
		return "", err
	}
	table, ok := native.(map[string]any)
	if !ok {
		return "", fmt.Errorf("a TOML document has to be an object, not %T", native)
	}
	text, err := toml.Marshal(table)
	if err != nil {
		return "", err
	}
	return string(text), nil
}

func toNative(value attr.Value) (any, error) {
	if value == nil || value.IsNull() {
		return nil, nil
	}
	if value.IsUnknown() {
		return nil, fmt.Errorf("the value isn't known until apply")
	}
	switch v := value.(type) {
	case basetypes.DynamicValue:
		return toNative(v.UnderlyingValue())
	case basetypes.ObjectValue:
		return table(v.Attributes())
	case basetypes.MapValue:
		return table(v.Elements())
	case basetypes.TupleValue:
		return list(v.Elements())
	case basetypes.ListValue:
		return list(v.Elements())
	case basetypes.SetValue:
		return list(v.Elements())
	case basetypes.StringValue:
		return v.ValueString(), nil
	case basetypes.BoolValue:
		return v.ValueBool(), nil
	case basetypes.NumberValue:
		return number(v.ValueBigFloat()), nil
	case basetypes.Int64Value:
		return v.ValueInt64(), nil
	case basetypes.Float64Value:
		return v.ValueFloat64(), nil
	default:
		return nil, fmt.Errorf("TOML can't hold a %s", value.Type(context.Background()))
	}
}

func number(value *big.Float) any {
	if value.IsInt() {
		if whole, accuracy := value.Int64(); accuracy == big.Exact {
			return whole
		}
	}
	float, _ := value.Float64()
	return float
}

func table(attributes map[string]attr.Value) (map[string]any, error) {
	out := make(map[string]any, len(attributes))
	for key, value := range attributes {
		native, err := toNative(value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		if native != nil {
			out[key] = native
		}
	}
	return out, nil
}

func list(elements []attr.Value) ([]any, error) {
	out := make([]any, 0, len(elements))
	for i, value := range elements {
		native, err := toNative(value)
		if err != nil {
			return nil, fmt.Errorf("[%d]: %w", i, err)
		}
		if native == nil {
			return nil, fmt.Errorf("[%d]: TOML lists can't hold null", i)
		}
		out = append(out, native)
	}
	return out, nil
}
