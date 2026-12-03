package schema

// JSONConvertSource is the generated internal/provider/json_convert.go:
// generic conversions between the Terraform Plugin Framework model structs and
// JSON-ready maps. What depends on the provider is in the wireNames that the
// generator declares in another file, so this is plain Go source.
const JSONConvertSource = `package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// modelToJSONMap converts a generated Terraform model struct into a JSON-ready
// map keyed by tfsdk attribute name. Null and unknown attribute values are
// omitted so optional attributes are not sent to the API. Dynamic attribute
// values cannot be represented as JSON and produce an error instead of being
// silently dropped.
func modelToJSONMap(model any) (map[string]any, error) {
	v := reflect.ValueOf(model)
	// Strip every layer of indirection so callers may pass a value, a pointer,
	// or a pointer-to-pointer (the extracted *Remote helpers receive the model
	// as a pointer parameter and the framework glue addresses it once more).
	for v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return nil, fmt.Errorf("expected a struct model, got %s", v.Kind())
	}
	t := v.Type()
	wireMap := wireNames[t.Name()]
	out := make(map[string]any, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		name := t.Field(i).Tag.Get("tfsdk")
		if name == "" {
			continue
		}
		// The jsonname tag carries the API's original property name when it differs
		// from the snake_case Terraform attribute name.
		wire := t.Field(i).Tag.Get("jsonname")
		if wire == "" {
			wire = name
		}
		if t.Field(i).Tag.Get("jsondir") == "response" {
			continue
		}
		value, ok := v.Field(i).Interface().(attr.Value)
		if !ok {
			continue
		}
		converted, keep, err := attrValueToJSON(value, wireMap, name)
		if err != nil {
			return nil, fmt.Errorf("attribute %q: %w", name, err)
		}
		if keep {
			putJSONValue(out, t.Field(i).Tag.Get("jsonpath"), wire, converted)
		}
	}
	return out, nil
}

// putJSONValue writes an ordinary top-level API field or a managed-resource
// path parameter promoted from one nested object. Map values are merged so a
// retained wrapper attribute and its promoted identity fields can share the
// same wire object regardless of generated struct-field order.
func putJSONValue(out map[string]any, parent, name string, value any) {
	if parent == "" {
		if incoming, ok := value.(map[string]any); ok {
			if existing, ok := out[name].(map[string]any); ok {
				for key, nested := range incoming {
					existing[key] = nested
				}
				return
			}
		}
		out[name] = value
		return
	}
	nested, ok := out[parent].(map[string]any)
	if !ok {
		nested = make(map[string]any)
		out[parent] = nested
	}
	nested[name] = value
}

// applyJSONToModel updates the fields of a generated Terraform model struct
// from a decoded JSON object keyed by tfsdk attribute name. Keys absent from
// data leave the corresponding fields untouched, so attributes the API does
// not return keep their current values.
func applyJSONToModel(model any, data map[string]any) error {
	v := reflect.ValueOf(model)
	// Strip every layer of indirection; see modelToJSONMap for the rationale.
	for v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return fmt.Errorf("expected a struct model, got %s", v.Kind())
	}
	t := v.Type()
	wireMap := wireNames[t.Name()]
	// A property may only be read under the name of an attribute if it is not
	// the property of another one.
	wires := make(map[string]bool, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		if wire := t.Field(i).Tag.Get("jsonname"); wire != "" {
			wires[wire] = true
		} else {
			wires[t.Field(i).Tag.Get("tfsdk")] = true
		}
	}
	for i := 0; i < t.NumField(); i++ {
		name := t.Field(i).Tag.Get("tfsdk")
		if name == "" {
			continue
		}
		if t.Field(i).Tag.Get("jsondir") == "request" {
			continue
		}
		// The jsonname tag carries the API's original property name when it differs
		// from the snake_case Terraform attribute name.
		wire := t.Field(i).Tag.Get("jsonname")
		if wire == "" {
			wire = name
		}
		raw, ok, err := jsonFieldValue(data, t.Field(i).Tag.Get("jsonpath"), name, wire, wires)
		if err != nil {
			return fmt.Errorf("attribute %q: %w", name, err)
		}
		if !ok {
			continue
		}
		field := v.Field(i)
		current, ok := field.Interface().(attr.Value)
		if !ok {
			continue
		}
		converted, err := jsonToAttrValue(current, raw, wireMap, name)
		if err != nil {
			return fmt.Errorf("attribute %q: %w", name, err)
		}
		field.Set(reflect.ValueOf(converted))
	}
	// Null-default any attribute the response did not carry so the resulting
	// state is fully KNOWN: the framework rejects unknown values after apply,
	// and a computed attribute the API never returns must become null rather
	// than staying unknown.
	for i := 0; i < t.NumField(); i++ {
		field := v.Field(i)
		current, ok := field.Interface().(attr.Value)
		if !ok || !current.IsUnknown() {
			continue
		}
		ctx := context.Background()
		at := current.Type(ctx)
		nullVal, err := at.ValueFromTerraform(ctx, tftypes.NewValue(at.TerraformType(ctx), nil))
		if err != nil {
			return fmt.Errorf("attribute %q: %w", t.Field(i).Tag.Get("tfsdk"), err)
		}
		field.Set(reflect.ValueOf(nullVal))
	}
	return nil
}

// jsonFieldValue reads an ordinary top-level API field or unwraps a field that
// the managed-resource schema promoted from one nested object. A top-level
// fallback keeps generated coverage fixtures and APIs that return either shape
// compatible while nested wire data remains authoritative when present.
func jsonFieldValue(data map[string]any, parent, name, wire string, wires map[string]bool) (any, bool, error) {
	if parent != "" {
		if parentValue, exists := data[parent]; exists {
			nested, ok := parentValue.(map[string]any)
			if !ok {
				return nil, false, fmt.Errorf("expected wire parent %q to be an object", parent)
			}
			if raw, ok := nested[wire]; ok {
				return raw, true, nil
			}
			if raw, ok := nested[name]; ok {
				return raw, true, nil
			}
		}
	}
	raw, ok := data[wire]
	if !ok && !wires[name] {
		raw, ok = data[name]
	}
	return raw, ok, nil
}

// attrValueToJSON converts a framework attribute value to a JSON-ready Go
// value. The boolean result reports whether the value should be included in
// the output; null and unknown values are excluded. wireMap carries the model's
// nested wire names and path is the dot-joined tfsdk path of the value, so
// nested object attributes are emitted under their API property names.
func attrValueToJSON(value attr.Value, wireMap map[string]string, path string) (any, bool, error) {
	if value == nil || value.IsNull() || value.IsUnknown() {
		return nil, false, nil
	}
	switch v := value.(type) {
	case types.String:
		return v.ValueString(), true, nil
	case types.Int64:
		return v.ValueInt64(), true, nil
	case types.Float64:
		return v.ValueFloat64(), true, nil
	case types.Bool:
		return v.ValueBool(), true, nil
	case types.Number:
		// A number inside a Dynamic attribute is parsed by the framework as a
		// basetypes.NumberValue (arbitrary precision), not Int64/Float64, so it
		// is not matched by the cases above. Render it as a json.Number to
		// preserve precision and emit a raw JSON number (no quotes) in the
		// request body.
		return json.Number(v.ValueBigFloat().Text('f', -1)), true, nil
	case types.List:
		return elementsToJSON(v.Elements(), wireMap, path+".*")
	case types.Set:
		return elementsToJSON(v.Elements(), wireMap, path+".*")
	case types.Tuple:
		// A Dynamic attribute that the practitioner configures with a list
		// literal (e.g. "allowed_to_merge = [ null ]" or a heterogeneous array)
		// is parsed by the framework as a Tuple value, not a List: a Dynamic
		// attribute's concrete element type is decided per value, and a list
		// literal whose elements are null or of differing types cannot be a
		// homogeneous List, so it becomes a Tuple. Serialize it as a JSON array
		// of its elements so the request body carries the array the API expects.
		// Without this case the request-body builder returns "unsupported
		// attribute value type basetypes.TupleValue" and every Create/Update on
		// such a resource fails.
		return elementsToJSON(v.Elements(), wireMap, path+".*")
	case types.Map:
		return mapToJSON(v.Elements(), wireMap, path+".*")
	case types.Object:
		if order := wireMap[path+"#union"]; order != "" {
			return unionToJSON(v, strings.Split(order, ","), wireMap, path)
		}
		return stringMapToJSON(v.Attributes(), wireMap, path)
	case types.Dynamic:
		// A dynamic attribute wraps an arbitrary attr.Value; convert the
		// wrapped value so the request body carries the practitioner's dynamic
		// payload.
		converted, err := dynamicToJSON(v.UnderlyingValue())
		return converted, err == nil, err
	}
	return nil, false, fmt.Errorf("unsupported attribute value type %T", value)
}

// dynamicToJSON converts the content of a dynamic attribute. It is free-form
// data, so there are no wire names, and a null is there because the
// practitioner wrote it.
func dynamicToJSON(value attr.Value) (any, error) {
	if value == nil || value.IsNull() || value.IsUnknown() {
		return nil, nil
	}
	var members map[string]attr.Value
	switch v := value.(type) {
	case types.Object:
		members = v.Attributes()
	case types.Map:
		members = v.Elements()
	case interface{ Elements() []attr.Value }:
		out := make([]any, 0, len(v.Elements()))
		for _, element := range v.Elements() {
			converted, err := dynamicToJSON(element)
			if err != nil {
				return nil, err
			}
			out = append(out, converted)
		}
		return out, nil
	default:
		converted, _, err := attrValueToJSON(value, nil, "")
		return converted, err
	}
	out := make(map[string]any, len(members))
	for name, member := range members {
		converted, err := dynamicToJSON(member)
		if err != nil {
			return nil, err
		}
		out[name] = converted
	}
	return out, nil
}

func elementsToJSON(elements []attr.Value, wireMap map[string]string, path string) (any, bool, error) {
	out := make([]any, 0, len(elements))
	for _, element := range elements {
		converted, keep, err := attrValueToJSON(element, wireMap, path)
		if err != nil {
			return nil, false, err
		}
		if !keep {
			converted = nil
		}
		out = append(out, converted)
	}
	return out, true, nil
}

// stringMapToJSON converts an object's attributes to a JSON object keyed by
// wire name. The wire map is consulted per attribute so nested objects use the
// API's property names. Null and unknown attributes are left out, like at
// the top level: to many APIs, null is an invalid value or a request to clear
// the property.
func stringMapToJSON(values map[string]attr.Value, wireMap map[string]string, path string) (any, bool, error) {
	out := make(map[string]any, len(values))
	for name, value := range values {
		wire := name
		if wireMap != nil {
			if w, ok := wireMap[path+"."+name]; ok {
				wire = w
			}
		}
		converted, keep, err := attrValueToJSON(value, wireMap, path+"."+name)
		if err != nil {
			return nil, false, err
		}
		if keep {
			out[wire] = converted
		}
	}
	return out, true, nil
}

// mapToJSON converts a map attribute to a JSON object. Map keys are arbitrary
// practitioner data, not schema attributes, so they are emitted verbatim; only
// the element values are converted (with the "*" path segment standing in for
// the map key so nested object elements resolve their wire names).
func mapToJSON(values map[string]attr.Value, wireMap map[string]string, path string) (any, bool, error) {
	out := make(map[string]any, len(values))
	for name, value := range values {
		converted, keep, err := attrValueToJSON(value, wireMap, path)
		if err != nil {
			return nil, false, err
		}
		if !keep {
			converted = nil
		}
		out[name] = converted
	}
	return out, true, nil
}

// jsonToAttrValue converts a decoded JSON value back into a framework
// attribute value with the same type as current. A nil raw value produces the
// null value for the attribute type. wireMap carries the model's nested wire
// names and path is the dot-joined tfsdk path of the value, so nested object
// attributes are read from the API's property names.
//
// JSON does not say everything about a value: several alternatives of a union
// can have the same JSON, a dynamic value may be a list, a set or a tuple, and
// an API does not return secrets. Where the JSON leaves it open, the result
// stays like current, the value in the plan or in the state.
func jsonToAttrValue(current attr.Value, raw any, wireMap map[string]string, path string) (attr.Value, error) {
	if raw == nil {
		return nullAttrValue(current)
	}
	switch v := current.(type) {
	case types.String:
		s, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("expected JSON string, got %T", raw)
		}
		return types.StringValue(s), nil
	case types.Int64:
		n, ok := raw.(json.Number)
		if !ok {
			return nil, fmt.Errorf("expected JSON number, got %T", raw)
		}
		i, ok := jsonInteger(n)
		if !ok {
			return nil, fmt.Errorf("expected a 64-bit JSON integer, got %q", n.String())
		}
		return types.Int64Value(i), nil
	case types.Float64:
		n, ok := raw.(json.Number)
		if !ok {
			return nil, fmt.Errorf("expected JSON number, got %T", raw)
		}
		f, err := n.Float64()
		if err != nil {
			return nil, fmt.Errorf("expected JSON number, got %q", n.String())
		}
		return types.Float64Value(f), nil
	case types.Bool:
		b, ok := raw.(bool)
		if !ok {
			return nil, fmt.Errorf("expected JSON boolean, got %T", raw)
		}
		return types.BoolValue(b), nil
	case types.List:
		elements, err := jsonToElements(v.ElementType(context.Background()), v.Elements(), true, raw, wireMap, path+".*")
		if err != nil {
			return nil, err
		}
		list, diags := types.ListValue(v.ElementType(context.Background()), elements)
		if diags.HasError() {
			return nil, fmt.Errorf("%s", diags.Errors()[0].Detail())
		}
		return list, nil
	case types.Set:
		elements, err := jsonToElements(v.ElementType(context.Background()), v.Elements(), false, raw, wireMap, path+".*")
		if err != nil {
			return nil, err
		}
		set, diags := types.SetValue(v.ElementType(context.Background()), elements)
		if diags.HasError() {
			return nil, fmt.Errorf("%s", diags.Errors()[0].Detail())
		}
		return set, nil
	case types.Map:
		values, err := jsonToStringMap(v.ElementType(context.Background()), v.Elements(), raw, wireMap, path+".*")
		if err != nil {
			return nil, err
		}
		m, diags := types.MapValue(v.ElementType(context.Background()), values)
		if diags.HasError() {
			return nil, fmt.Errorf("%s", diags.Errors()[0].Detail())
		}
		return m, nil
	case types.Object:
		attrTypes := v.AttributeTypes(context.Background())
		if order := wireMap[path+"#union"]; order != "" {
			return jsonToUnion(attrTypes, v.Attributes(), strings.Split(order, ","), raw, wireMap, path)
		}
		obj, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected JSON object, got %T", raw)
		}
		var err error
		wires := make(map[string]bool, len(attrTypes))
		for name := range attrTypes {
			wires[wireName(wireMap, path, name)] = true
		}
		known := v.Attributes()
		values := make(map[string]attr.Value, len(attrTypes))
		for name, attrType := range attrTypes {
			raw, ok := obj[wireName(wireMap, path, name)]
			if !ok && !wires[name] {
				raw, ok = obj[name]
			}
			if previous := known[name]; wireMap[path+"."+name+"#request"] != "" && previous != nil && !previous.IsUnknown() {
				// Responses never have this property, so it keeps its value.
				if values[name], err = resolveUnknown(previous); err != nil {
					return nil, fmt.Errorf("attribute %q: %w", name, err)
				}
				continue
			}
			converted, err := jsonToAttrValueOfType(attrType, known[name], raw, wireMap, path+"."+name)
			if err != nil {
				return nil, fmt.Errorf("attribute %q: %w", name, err)
			}
			values[name] = converted
		}
		object, diags := types.ObjectValue(attrTypes, values)
		if diags.HasError() {
			return nil, fmt.Errorf("%s", diags.Errors()[0].Detail())
		}
		return object, nil
	case types.Dynamic:
		// A dynamic attribute carries arbitrary JSON. tftypes' DynamicPseudoType
		// parser (jsonUnmarshalDynamicPseudoType) does NOT accept raw JSON; it
		// requires an envelope {"type":<type-json>,"value":<value-json>}. Feeding
		// it a raw array, scalar, or plain object yields "invalid JSON, expected
		// '{'" (for arrays: "expected '{', got '['"), so a Dynamic attribute whose
		// API value is non-null — e.g. GitLab allowed_to_merge (an array) or
		// Grafana alert_rule data — could never be read into state. Infer the
		// concrete tftypes.Type from the decoded Go value, build the envelope, and
		// let tftypes parse the value against that concrete type.
		return dynamicValueFromRaw(v.UnderlyingValue(), raw)
	}
	return nil, fmt.Errorf("unsupported attribute value type %T", current)
}

// jsonInteger returns the value of n if it is an integer in the range of an
// int64. JSON does not distinguish 3 from 3.0 and 0.3e1.
func jsonInteger(n json.Number) (int64, bool) {
	if i, err := n.Int64(); err == nil {
		return i, true
	}
	// The limit is enough for every int64 and keeps the exponent of an
	// untrusted number from using up the memory.
	f, err := n.Float64()
	if err != nil || len(n) > 64 || f >= 1<<63 || f < -1<<63 || (f != 0 && f > -1 && f < 1) {
		return 0, false
	}
	r, ok := new(big.Rat).SetString(n.String())
	if !ok || !r.IsInt() || !r.Num().IsInt64() {
		return 0, false
	}
	return r.Num().Int64(), true
}

// wireName returns the API's name of the attribute name of the object at path.
func wireName(wireMap map[string]string, path, name string) string {
	if wire, ok := wireMap[path+"."+name]; ok {
		return wire
	}
	return name
}

// resolveUnknown returns value, where every unknown value inside is null. The
// response that should have had these values did not, and Terraform accepts
// no unknown values after apply.
func resolveUnknown(value attr.Value) (attr.Value, error) {
	ctx := context.Background()
	tfValue, err := value.ToTerraformValue(ctx)
	if err != nil || tfValue.IsFullyKnown() {
		return value, err
	}
	tfValue, err = tftypes.Transform(tfValue, func(_ *tftypes.AttributePath, v tftypes.Value) (tftypes.Value, error) {
		if v.IsKnown() {
			return v, nil
		}
		return tftypes.NewValue(v.Type(), nil), nil
	})
	if err != nil {
		return nil, err
	}
	return value.Type(ctx).ValueFromTerraform(ctx, tfValue)
}

// inferTFTypes derives the concrete tftypes.Type of a decoded JSON value so a
// Dynamic attribute can be round-tripped through tftypes' DynamicPseudoType
// envelope (see dynamicValueFromRaw). Decoded numbers are json.Number when the
// decoder used UseNumber (the generated CRUD always does); float64 is accepted
// as a fallback. like is the value in the plan or in the state, or nil: where
// the JSON value can have its type, it gets this type. Otherwise arrays become
// tuples and objects become objects, which are the types of list and object
// expressions in a Terraform configuration.
func inferTFTypes(like attr.Value, raw any) (tftypes.Type, error) {
	if dynamic, ok := like.(types.Dynamic); ok {
		like = dynamic.UnderlyingValue()
	}
	if like != nil && raw == nil {
		return like.Type(context.Background()).TerraformType(context.Background()), nil
	}
	switch v := raw.(type) {
	case nil:
		// A null has no type of its own. tftypes' DynamicPseudoType parser
		// rejects raw null (it expects the {"type","value"} envelope), so a null
		// element/property must be typed as a concrete primitive for tftypes to
		// parse it as the null value of that type. String is the safe default:
		// the value is null regardless, so it round-trips as null, and String is
		// valid in both List and Tuple element positions and Object attributes.
		return tftypes.String, nil
	case bool:
		return tftypes.Bool, nil
	case json.Number:
		return tftypes.Number, nil
	case float64:
		return tftypes.Number, nil
	case string:
		return tftypes.String, nil
	case []any:
		var known []attr.Value
		elementType := func(tftypes.Type) tftypes.Type { return nil }
		switch l := like.(type) {
		case types.List:
			known = l.Elements()
			elementType = func(t tftypes.Type) tftypes.Type { return tftypes.List{ElementType: t} }
		case types.Set:
			known = l.Elements()
			elementType = func(t tftypes.Type) tftypes.Type { return tftypes.Set{ElementType: t} }
		case types.Tuple:
			known = l.Elements()
		}
		elemTypes := make([]tftypes.Type, 0, len(v))
		for i, e := range v {
			var element attr.Value
			if i < len(known) {
				element = known[i]
			}
			et, err := inferTFTypes(element, e)
			if err != nil {
				return nil, err
			}
			elemTypes = append(elemTypes, et)
		}
		if t := commonElementType(like, elemTypes); t != nil {
			if collection := elementType(t); collection != nil {
				return collection, nil
			}
		}
		return tftypes.Tuple{ElementTypes: elemTypes}, nil
	case map[string]any:
		var known map[string]attr.Value
		m, isMap := like.(types.Map)
		if isMap {
			known = m.Elements()
		} else if object, ok := like.(types.Object); ok {
			known = object.Attributes()
		}
		attrTypes := make(map[string]tftypes.Type, len(v))
		elemTypes := make([]tftypes.Type, 0, len(v))
		for k, val := range v {
			at, err := inferTFTypes(known[k], val)
			if err != nil {
				return nil, err
			}
			attrTypes[k] = at
			elemTypes = append(elemTypes, at)
		}
		if t := commonElementType(like, elemTypes); isMap && t != nil {
			return tftypes.Map{ElementType: t}, nil
		}
		return tftypes.Object{AttributeTypes: attrTypes}, nil
	default:
		return nil, fmt.Errorf("cannot infer tftypes.Type from %T", raw)
	}
}

// commonElementType returns the type of all elements of a list, set or map, or
// nil if they have different types. Equal compares the types deeply. Without
// elements it is the element type of like, the value in the plan or the state.
func commonElementType(like attr.Value, elements []tftypes.Type) tftypes.Type {
	if len(elements) == 0 {
		if collection, ok := like.(interface {
			ElementType(context.Context) attr.Type
		}); ok {
			return collection.ElementType(context.Background()).TerraformType(context.Background())
		}
		return nil
	}
	for _, t := range elements[1:] {
		if !t.Equal(elements[0]) {
			return nil
		}
	}
	return elements[0]
}

// dynamicValueFromRaw builds a types.Dynamic from an arbitrary decoded JSON
// value. tftypes' DynamicPseudoType parser requires the
// {"type":<type-json>,"value":<value-json>} envelope, so the concrete type is
// inferred from the Go value (inferTFTypes), both halves are marshaled, and
// tftypes parses the value against that concrete type. A nil raw value yields
// the null Dynamic. like is the value in the plan or in the state, or nil.
func dynamicValueFromRaw(like attr.Value, raw any) (attr.Value, error) {
	if raw == nil {
		return types.DynamicNull(), nil
	}
	raw = withKnownNulls(like, raw)
	typ, err := inferTFTypes(like, raw)
	if err != nil {
		return nil, fmt.Errorf("could not infer dynamic type: %w", err)
	}
	typeJSON, err := json.Marshal(typ)
	if err != nil {
		return nil, fmt.Errorf("could not marshal dynamic type: %w", err)
	}
	valueJSON, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("could not marshal dynamic value: %w", err)
	}
	envelope := make([]byte, 0, len(typeJSON)+len(valueJSON)+16)
	envelope = append(envelope, "{\"type\":"...)
	envelope = append(envelope, typeJSON...)
	envelope = append(envelope, ",\"value\":"...)
	envelope = append(envelope, valueJSON...)
	envelope = append(envelope, '}')
	tv, err := tftypes.ValueFromJSON(envelope, tftypes.DynamicPseudoType)
	if err != nil {
		return nil, fmt.Errorf("could not parse dynamic value: %w", err)
	}
	return types.DynamicType.ValueFromTerraform(context.Background(), tv)
}

// withKnownNulls returns raw with the null attributes of the object like that
// it lacks. An API may leave out what was sent as null.
func withKnownNulls(like attr.Value, raw any) any {
	if dynamic, ok := like.(types.Dynamic); ok {
		like = dynamic.UnderlyingValue()
	}
	switch v := raw.(type) {
	case map[string]any:
		object, ok := like.(types.Object)
		if !ok {
			return raw
		}
		out := make(map[string]any, len(v))
		for name, value := range object.Attributes() {
			if value.IsNull() {
				out[name] = nil
			}
		}
		for name, value := range v {
			out[name] = withKnownNulls(object.Attributes()[name], value)
		}
		return out
	case []any:
		collection, ok := like.(interface{ Elements() []attr.Value })
		if !ok || len(collection.Elements()) != len(v) {
			return raw
		}
		out := make([]any, len(v))
		for i, value := range v {
			out[i] = withKnownNulls(collection.Elements()[i], value)
		}
		return out
	}
	return raw
}

// jsonToAttrValueOfType converts a decoded JSON value into a framework
// attribute value of the given type. current is the value in the plan or in the
// state, or nil.
func jsonToAttrValueOfType(attrType attr.Type, current attr.Value, raw any, wireMap map[string]string, path string) (attr.Value, error) {
	if current == nil || current.IsNull() || current.IsUnknown() {
		null, err := nullAttrValueOfType(attrType)
		if err != nil {
			return nil, err
		}
		current = null
	}
	return jsonToAttrValue(current, raw, wireMap, path)
}

// jsonToElements converts the elements of a list (ordered) or of a set. current
// holds the elements in the plan or in the state.
func jsonToElements(elementType attr.Type, current []attr.Value, ordered bool, raw any, wireMap map[string]string, path string) ([]attr.Value, error) {
	items, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("expected JSON array, got %T", raw)
	}
	elements := make([]attr.Value, 0, len(items))
	if !dependsOnCurrent(wireMap, path) {
		current = nil
	}
	used := make([]bool, len(current))
	for i, item := range items {
		converted, err := jsonToAttrValueOfType(elementType, matchElement(current, used, i, ordered, item, wireMap, path), item, wireMap, path)
		if err != nil {
			return nil, err
		}
		elements = append(elements, converted)
	}
	return elements, nil
}

// dependsOnCurrent reports whether something inside the value at path keeps
// what it was: the alternative of a union, or a value that only requests have.
func dependsOnCurrent(wireMap map[string]string, path string) bool {
	for key := range wireMap {
		if strings.HasPrefix(key, path) && (strings.HasSuffix(key, "#union") || strings.HasSuffix(key, "#request")) {
			return true
		}
	}
	return false
}

// matchElement returns the unused one of current that item, the JSON element
// at the given index, was written from. It returns nil if there is none:
// nothing is known about an element that has changed or that is new.
func matchElement(current []attr.Value, used []bool, index int, ordered bool, item any, wireMap map[string]string, path string) attr.Value {
	for i, element := range current {
		if used[i] || (ordered && i != index) {
			continue
		}
		sent, _, err := attrValueToJSON(element, wireMap, path)
		if err == nil && jsonMatches(sent, item) {
			used[i] = true
			return element
		}
	}
	return nil
}

// jsonMatches reports whether received can be what an API returns for sent. It
// may leave out properties, such as secrets, and add others. Nothing is known
// about a value that was not sent.
func jsonMatches(sent, received any) bool {
	switch s := sent.(type) {
	case nil:
		return true
	case map[string]any:
		r, ok := received.(map[string]any)
		if !ok {
			return false
		}
		for name, value := range r {
			if !jsonMatches(s[name], value) {
				return false
			}
		}
		return true
	case []any:
		r, ok := received.([]any)
		if !ok || len(r) != len(s) {
			return false
		}
		for i := range s {
			if !jsonMatches(s[i], r[i]) {
				return false
			}
		}
		return true
	case string, bool:
		return sent == received
	}
	n, ok := received.(json.Number)
	if !ok {
		return false
	}
	r, rErr := n.Float64()
	s, sErr := json.Number(fmt.Sprint(sent)).Float64()
	return rErr == nil && sErr == nil && r == s
}

func jsonToStringMap(elementType attr.Type, current map[string]attr.Value, raw any, wireMap map[string]string, path string) (map[string]attr.Value, error) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("expected JSON object, got %T", raw)
	}
	values := make(map[string]attr.Value, len(obj))
	for name, item := range obj {
		converted, err := jsonToAttrValueOfType(elementType, current[name], item, wireMap, path)
		if err != nil {
			return nil, err
		}
		values[name] = converted
	}
	return values, nil
}

// unionToJSON converts a oneOf/anyOf variant object to the JSON value of its
// one set alternative: the API sees the alternative itself, not an object
// wrapping it. No alternative set omits the value; more than one is an error
// (the schema's UnionVariantValidator rejects that configuration at plan time).
func unionToJSON(v types.Object, order []string, wireMap map[string]string, path string) (any, bool, error) {
	attrs := v.Attributes()
	chosen := ""
	for _, name := range order {
		value, ok := attrs[name]
		if !ok || value == nil || value.IsNull() || value.IsUnknown() {
			continue
		}
		if chosen != "" {
			return nil, false, fmt.Errorf("only one of %s may be set, got %q and %q", strings.Join(order, ", "), chosen, name)
		}
		chosen = name
	}
	if chosen == "" {
		return nil, false, nil
	}
	return attrValueToJSON(attrs[chosen], wireMap, path+"."+chosen)
}

// jsonToUnion converts a JSON value into a oneOf/anyOf variant object. If the
// alternative that is set in current, the plan or the state, can hold the
// value, it stays set. Otherwise the alternative that fits best is set, and the
// first one in spec order if several fit equally well (see unionFit). A value
// that no alternative can hold is null if the union has alternatives that the
// schema leaves out ("#cut").
func jsonToUnion(attrTypes map[string]attr.Type, current map[string]attr.Value, order []string, raw any, wireMap map[string]string, path string) (attr.Value, error) {
	chosen, best := "", 0
	for _, name := range order {
		fit := unionFit(attrTypes[name], raw, wireMap, path+"."+name)
		if value := current[name]; fit > 0 && value != nil && !value.IsNull() && !value.IsUnknown() {
			chosen = name
			break
		}
		if fit > best {
			chosen, best = name, fit
		}
	}
	if chosen == "" {
		if wireMap[path+"#cut"] != "" {
			// The schema leaves out the alternatives that recurse deeper than
			// max_recursion_depth, and Terraform does not manage their values.
			return types.ObjectNull(attrTypes), nil
		}
		return nil, fmt.Errorf("JSON value of type %T matches none of the alternatives %s", raw, strings.Join(order, ", "))
	}
	values := make(map[string]attr.Value, len(attrTypes))
	for name, attrType := range attrTypes {
		var (
			value attr.Value
			err   error
		)
		if name == chosen {
			value, err = jsonToAttrValueOfType(attrType, current[name], raw, wireMap, path+"."+name)
		} else {
			value, err = nullAttrValueOfType(attrType)
		}
		if err != nil {
			return nil, fmt.Errorf("alternative %q: %w", name, err)
		}
		values[name] = value
	}
	object, diags := types.ObjectValue(attrTypes, values)
	if diags.HasError() {
		return nil, fmt.Errorf("%s", diags.Errors()[0].Detail())
	}
	return object, nil
}

// The results of unionFit for values other than objects. An object that has
// all properties of the JSON object fits better than any of them, and the
// better the fewer others it has.
const (
	noFit      = 0
	anyFit     = 1 // a dynamic value, which can hold anything
	partialFit = 2 // an object that lacks properties, or a number for an integer
	exactFit   = 3
	objectFit  = 1 << 20
)

// unionFit returns how well a union alternative of type t can hold the decoded
// JSON value raw: noFit if it cannot, and more the better it fits.
func unionFit(t attr.Type, raw any, wireMap map[string]string, path string) int {
	fits := func(ok bool) int {
		if ok {
			return exactFit
		}
		return noFit
	}
	switch tt := t.(type) {
	case basetypes.StringType:
		_, ok := raw.(string)
		return fits(ok)
	case basetypes.BoolType:
		_, ok := raw.(bool)
		return fits(ok)
	case basetypes.Int64Type:
		n, ok := raw.(json.Number)
		if ok {
			_, ok = jsonInteger(n)
		}
		return fits(ok)
	case basetypes.Float64Type, basetypes.NumberType:
		if _, ok := raw.(json.Number); ok {
			return partialFit
		}
	case basetypes.ListType:
		return elementsFit(tt.ElementType(), raw, wireMap, path)
	case basetypes.SetType:
		return elementsFit(tt.ElementType(), raw, wireMap, path)
	case basetypes.MapType:
		obj, ok := raw.(map[string]any)
		fit := fits(ok)
		for _, value := range obj {
			if value != nil {
				fit = min(fit, unionFit(tt.ElementType(), value, wireMap, path+".*"))
			}
		}
		return fit
	case basetypes.ObjectType:
		if order := wireMap[path+"#union"]; order != "" {
			// The JSON value of a union inside a union is the value of one of
			// its alternatives.
			fit := noFit
			for _, name := range strings.Split(order, ",") {
				fit = max(fit, unionFit(tt.AttrTypes[name], raw, wireMap, path+"."+name))
			}
			return fit
		}
		obj, ok := raw.(map[string]any)
		if !ok {
			return noFit
		}
		known := 0
		for name, attrType := range tt.AttrTypes {
			value, ok := obj[wireName(wireMap, path, name)]
			if !ok {
				continue
			}
			known++
			if value != nil && unionFit(attrType, value, wireMap, path+"."+name) == noFit {
				return noFit
			}
		}
		if known < len(obj) {
			return partialFit
		}
		return max(objectFit-(len(tt.AttrTypes)-known), exactFit)
	case basetypes.DynamicType:
		return anyFit
	}
	return noFit
}

// elementsFit is unionFit for a list or set with elements of type t.
func elementsFit(t attr.Type, raw any, wireMap map[string]string, path string) int {
	items, ok := raw.([]any)
	if !ok {
		return noFit
	}
	fit := exactFit
	for _, item := range items {
		if item != nil {
			fit = min(fit, unionFit(t, item, wireMap, path+".*"))
		}
	}
	return fit
}

// nullAttrValue returns the null value with the same type as current.
func nullAttrValue(current attr.Value) (attr.Value, error) {
	switch v := current.(type) {
	case types.String:
		return types.StringNull(), nil
	case types.Int64:
		return types.Int64Null(), nil
	case types.Float64:
		return types.Float64Null(), nil
	case types.Bool:
		return types.BoolNull(), nil
	case types.List:
		return types.ListNull(v.ElementType(context.Background())), nil
	case types.Set:
		return types.SetNull(v.ElementType(context.Background())), nil
	case types.Map:
		return types.MapNull(v.ElementType(context.Background())), nil
	case types.Object:
		return types.ObjectNull(v.AttributeTypes(context.Background())), nil
	case types.Dynamic:
		return types.DynamicNull(), nil
	}
	return nil, fmt.Errorf("unsupported attribute value type %T", current)
}

// nullAttrValueOfType returns the null value for the given attribute type.
func nullAttrValueOfType(attrType attr.Type) (attr.Value, error) {
	switch t := attrType.(type) {
	case basetypes.StringType:
		return types.StringNull(), nil
	case basetypes.Int64Type:
		return types.Int64Null(), nil
	case basetypes.Float64Type:
		return types.Float64Null(), nil
	case basetypes.BoolType:
		return types.BoolNull(), nil
	case basetypes.ListType:
		return types.ListNull(t.ElementType()), nil
	case basetypes.SetType:
		return types.SetNull(t.ElementType()), nil
	case basetypes.MapType:
		return types.MapNull(t.ElementType()), nil
	case basetypes.ObjectType:
		return types.ObjectNull(t.AttributeTypes()), nil
	case basetypes.DynamicType:
		return types.DynamicNull(), nil
	}
	return nil, fmt.Errorf("unsupported attribute type %T", attrType)
}
`

// XMLConvertSource is the generated internal/provider/xml_convert.go: the XML
// encoding of request bodies, for providers that send any.
const XMLConvertSource = `package provider

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"sort"
)

// mapToXML encodes a JSON-ready map as an XML document wrapped in a root
// element. Map keys are emitted as child elements in sorted order so the output
// is deterministic for the same input. Nested maps nest as child elements,
// arrays repeat the parent element name (the conventional XML array shape), and
// scalars become element character data. Custom XML element/attribute names and
// the OpenAPI xml keyword are out of scope; the encoding is a best-effort
// body for APIs that accept application/xml.
func mapToXML(m map[string]any, root string) ([]byte, error) {
	var buf bytes.Buffer
	enc := xml.NewEncoder(&buf)
	if err := writeXMLElement(enc, root, m); err != nil {
		return nil, err
	}
	if err := enc.Flush(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeXMLElement(enc *xml.Encoder, name string, v any) error {
	start := xml.StartElement{Name: xml.Name{Local: name}}
	if err := enc.EncodeToken(start); err != nil {
		return err
	}
	if err := writeXMLValue(enc, name, v); err != nil {
		return err
	}
	return enc.EncodeToken(start.End())
}

func writeXMLValue(enc *xml.Encoder, name string, v any) error {
	switch x := v.(type) {
	case nil:
		return nil
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if err := writeXMLElement(enc, k, x[k]); err != nil {
				return err
			}
		}
		return nil
	case []any:
		// Repeat the parent element name for each item — the conventional XML
		// array shape, e.g. {"pets":[{"id":1}]} -> <name><name>...</name></name>.
		for _, item := range x {
			if err := writeXMLElement(enc, name, item); err != nil {
				return err
			}
		}
		return nil
	default:
		return enc.EncodeToken(xml.CharData(fmt.Sprintf("%v", x)))
	}
}
`
