package schema

// JSONStateSource is the generated internal/provider/json_state.go: the rules
// by which the wired resources build requests from plan, state and
// configuration, and turn responses into state. It uses the conversions in
// json_convert.go and the fieldRules of the provider. It does not depend on
// the provider, so it is plain Go source.
const JSONStateSource = `package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"reflect"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

// The values of fieldRules.
const (
	// fieldWriteOnly marks a write-only attribute. Its value is only available
	// from the configuration, and it must be null in plans and state.
	fieldWriteOnly = "write_only"
	// fieldAlways marks an attribute that every full representation of the
	// object has in a read response.
	fieldAlways = "always"
	// fieldOmitted marks an attribute that a read response leaves out when it
	// has no value.
	fieldOmitted = "omitted"
	// fieldKept marks an attribute that a read response can have, but whose
	// absence says nothing: the API may hide it, like a secret.
	fieldKept = "kept"
)

// missingValue reports whether a value cannot fill a part of a request path.
func missingValue(value attr.Value) bool {
	if value == nil || value.IsNull() || value.IsUnknown() {
		return true
	}
	text, ok := value.(types.String)
	return ok && text.ValueString() == ""
}

// noPathValue explains why a request is not sent when an attribute that its
// path needs has no value.
func noPathValue(attribute, path string) string {
	return fmt.Sprintf("The attribute %q has no value, so the request path %q is incomplete and no request was sent.", attribute, path)
}

// noAddress is noPathValue for a request about the object in the state.
func noAddress(attribute, path string) string {
	return noPathValue(attribute, path) + " Terraform does not know which remote object this is. Find it in the API, remove this resource from the state with terraform state rm, and import the object."
}

// decodeBody decodes a JSON response body. It returns nil when the body is
// empty.
func decodeBody(body io.Reader) (any, error) {
	decoder := json.NewDecoder(body)
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return value, nil
}

// unwrapBody returns the value that a response nests below the given
// properties. A level that does not have the property is returned as it is.
func unwrapBody(value any, properties ...string) any {
	for _, property := range properties {
		object, ok := value.(map[string]any)
		if !ok {
			return value
		}
		inner, ok := object[property]
		if !ok {
			return value
		}
		switch inner.(type) {
		case nil, map[string]any, []any:
			value = inner
		default:
			return value
		}
	}
	return value
}

// listAt returns the array at the given path of a response. "*" as the last
// element of the path stands for all arrays at that level, in the order of
// their names. An object without the property has an empty list.
func listAt(value any, path ...string) (any, error) {
	if value == nil {
		return nil, errors.New("the response has no body")
	}
	for _, name := range path {
		if value == nil {
			return []any{}, nil
		}
		object, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected a JSON object around %q, got %T", name, value)
		}
		if name != "*" {
			value = object[name]
			continue
		}
		names := make([]string, 0, len(object))
		for name := range object {
			names = append(names, name)
		}
		sort.Strings(names)
		items := []any{}
		for _, name := range names {
			if list, ok := object[name].([]any); ok {
				items = append(items, list...)
			}
		}
		return items, nil
	}
	if value == nil {
		return []any{}, nil
	}
	return value, nil
}

// selectObject returns the object that a response holds for the instance
// whose identifier, the property at idPath, is id. A response with an array is
// searched for it. found is false when the array does not have the instance.
// With collection set, the response is a list of all instances; otherwise it
// is about the one instance, so that an array with one object holds it even
// when the identifiers cannot be compared.
func selectObject(value any, collection bool, id string, idPath ...string) (object map[string]any, found bool, err error) {
	switch value := value.(type) {
	case nil:
		if collection {
			return nil, false, errors.New("the response has no body")
		}
		return nil, true, nil
	case map[string]any:
		if !collection || id != "" && propertyText(value, idPath) == id {
			return value, true, nil
		}
		return nil, false, errors.New("expected a JSON array of objects, got an object")
	case []any:
		objects := make([]map[string]any, 0, len(value))
		for _, item := range value {
			if object, ok := item.(map[string]any); ok {
				objects = append(objects, object)
			}
		}
		if len(objects) < len(value) {
			return nil, false, errors.New("expected a JSON array of objects, got other values in it")
		}
		for _, object := range objects {
			if id != "" && propertyText(object, idPath) == id {
				return object, true, nil
			}
		}
		if collection || len(objects) == 0 {
			return nil, false, nil
		}
		if len(objects) == 1 {
			return objects[0], true, nil
		}
		return nil, false, fmt.Errorf("the response has %d objects, and none of them can be identified as this one", len(objects))
	}
	return nil, false, fmt.Errorf("expected a JSON object, got %T", value)
}

// propertyText returns the property at path as text, or "" when there is none.
func propertyText(value any, path []string) string {
	for _, name := range path {
		object, ok := value.(map[string]any)
		if !ok {
			return ""
		}
		value = object[name]
	}
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

// omitFromBody removes properties that an operation does not accept from its
// request body. "*" in a path stands for all elements of an array or map. An
// object that has no properties left is removed too.
func omitFromBody(body any, paths ...[]string) {
	for _, path := range paths {
		omitPath(body, path)
	}
}

func omitPath(value any, path []string) {
	last := len(path) == 1
	switch value := value.(type) {
	case []any:
		if path[0] != "*" || last {
			return
		}
		for _, item := range value {
			omitPath(item, path[1:])
		}
	case map[string]any:
		if last {
			delete(value, path[0])
			return
		}
		if path[0] == "*" {
			for _, item := range value {
				omitPath(item, path[1:])
			}
			return
		}
		inner, ok := value[path[0]].(map[string]any)
		if !ok {
			omitPath(value[path[0]], path[1:])
			return
		}
		before := len(inner)
		omitPath(inner, path[1:])
		if before > 0 && len(inner) == 0 {
			delete(value, path[0])
		}
	}
}

// locationID returns the last path segment of a Location header, which
// identifies the object that a request created, or "".
func locationID(location string) string {
	if i := strings.IndexAny(location, "?#"); i >= 0 {
		location = location[:i]
	}
	location = strings.TrimRight(location, "/")
	segment := location[strings.LastIndex(location, "/")+1:]
	if unescaped, err := url.PathUnescape(segment); err == nil {
		return unescaped
	}
	return segment
}

// stateMapper turns responses into the state of one generated model. Paths are
// the same as in wireNames.
type stateMapper struct {
	wire  map[string]string
	rules map[string]string
	// clear is set while a response is trusted to leave out only what has no
	// value.
	clear bool
	// aligned is set when two lists of the same length can be matched by
	// position as a last resort, because one is the API's version of the other.
	aligned bool
}

// mapperFor returns the struct that model points to and its stateMapper.
func mapperFor(model any) (reflect.Value, stateMapper, error) {
	v := reflect.ValueOf(model)
	for v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return v, stateMapper{}, fmt.Errorf("expected a struct model, got %s", v.Kind())
	}
	name := v.Type().Name()
	return v, stateMapper{wire: wireNames[name], rules: fieldRules[name]}, nil
}

// modelValue returns the Terraform name and the value of field i. ok is false
// for a field that is not an attribute or block of the API.
func modelValue(v reflect.Value, i int) (name string, value attr.Value, ok bool) {
	name = v.Type().Field(i).Tag.Get("tfsdk")
	value, ok = v.Field(i).Interface().(attr.Value)
	return name, value, ok && name != ""
}

// fieldProperty returns the property of a response that belongs to field i.
// Responses never have the property of a field that is only for requests. wires
// are the properties of all fields (modelWires).
func fieldProperty(v reflect.Value, i int, data map[string]any, wires map[string]bool) (any, bool) {
	tag := v.Type().Field(i).Tag
	if tag.Get("jsondir") == "request" {
		return nil, false
	}
	name, wire := tag.Get("tfsdk"), tag.Get("jsonname")
	if parent, ok := data[tag.Get("jsonpath")].(map[string]any); ok && tag.Get("jsonpath") != "" {
		if raw, ok := objectProperty(parent, wire, name, nil); ok {
			return raw, true
		}
	}
	return objectProperty(data, wire, name, wires)
}

// modelWires returns the names of the properties that the fields of a model
// stand for.
func modelWires(v reflect.Value) map[string]bool {
	wires := make(map[string]bool, v.NumField())
	for i := range v.NumField() {
		tag := v.Type().Field(i).Tag
		if wire := tag.Get("jsonname"); wire != "" {
			wires[wire] = true
		} else {
			wires[tag.Get("tfsdk")] = true
		}
	}
	return wires
}

// objectProperty returns the property of object for the attribute name. It may
// only be read under that name if it is not the property of another attribute,
// which wires tells.
func objectProperty(object map[string]any, wire, name string, wires map[string]bool) (any, bool) {
	if wire == "" {
		wire = name
	}
	raw, ok := object[wire]
	if !ok && !wires[name] {
		raw, ok = object[name]
	}
	return raw, ok
}

// fillModel replaces every unknown value in model by the matching value in
// prior, or by null when prior has none.
func fillModel(model, prior any) error {
	v, mapper, err := mapperFor(model)
	if err != nil {
		return err
	}
	p, _, err := mapperFor(prior)
	if err != nil {
		return err
	}
	for i := range v.NumField() {
		name, value, ok := modelValue(v, i)
		if !ok {
			continue
		}
		old, _ := p.Field(i).Interface().(attr.Value)
		filled, err := mapper.fillUnknown(value, old, name)
		if err != nil {
			return fmt.Errorf("attribute %q: %w", name, err)
		}
		v.Field(i).Set(reflect.ValueOf(filled))
	}
	return nil
}

// addWriteOnly copies the write-only values, which are always null in a plan,
// from config to model.
func addWriteOnly(model, config any) error {
	v, mapper, err := mapperFor(model)
	if err != nil {
		return err
	}
	c, _, err := mapperFor(config)
	if err != nil {
		return err
	}
	for i := range v.NumField() {
		name, value, ok := modelValue(v, i)
		if !ok {
			continue
		}
		configured, _ := c.Field(i).Interface().(attr.Value)
		merged, err := mapper.withWriteOnly(value, configured, name)
		if err != nil {
			return fmt.Errorf("attribute %q: %w", name, err)
		}
		v.Field(i).Set(reflect.ValueOf(merged))
	}
	return nil
}

func (m stateMapper) withWriteOnly(value, configured attr.Value, path string) (attr.Value, error) {
	if m.rules[path] == fieldWriteOnly {
		return configured, nil
	}
	if value.IsNull() || value.IsUnknown() || configured == nil || configured.IsNull() || configured.IsUnknown() {
		return value, nil
	}
	ctx := context.Background()
	switch value := value.(type) {
	case types.Object:
		other, ok := configured.(types.Object)
		if !ok {
			return value, nil
		}
		values := value.Attributes()
		for name := range values {
			merged, err := m.withWriteOnly(values[name], other.Attributes()[name], path+"."+name)
			if err != nil {
				return nil, err
			}
			values[name] = merged
		}
		return known(types.ObjectValue(value.AttributeTypes(ctx), values))
	case types.List:
		other, ok := configured.(types.List)
		if !ok || len(other.Elements()) != len(value.Elements()) {
			return value, nil
		}
		elements := value.Elements()
		for i := range elements {
			merged, err := m.withWriteOnly(elements[i], other.Elements()[i], path+".*")
			if err != nil {
				return nil, err
			}
			elements[i] = merged
		}
		return known(types.ListValue(value.ElementType(ctx), elements))
	case types.Map:
		other, ok := configured.(types.Map)
		if !ok {
			return value, nil
		}
		elements := value.Elements()
		for key := range elements {
			merged, err := m.withWriteOnly(elements[key], other.Elements()[key], path+".*")
			if err != nil {
				return nil, err
			}
			elements[key] = merged
		}
		return known(types.MapValue(value.ElementType(ctx), elements))
	}
	return value, nil
}

// settleModel turns a plan into the state after its create or update request
// succeeded. Values that were known in the plan stay as planned, because
// Terraform rejects any other result; the next read detects a difference.
// Unknown values are taken from the response, then from prior, the state
// before an update (nil for a create), and are null when neither has them.
//
// The object exists by now and Terraform has to track it, so plan has no
// unknown values left even when there is an error. The error reports the
// properties of the response that could not be used.
func settleModel(plan, prior any, data map[string]any) error {
	v, mapper, err := mapperFor(plan)
	if err != nil {
		return err
	}
	var p reflect.Value
	if prior != nil {
		if p, _, err = mapperFor(prior); err != nil {
			return err
		}
	}
	wires := modelWires(v)
	var errs []error
	for i := range v.NumField() {
		name, planned, ok := modelValue(v, i)
		if !ok {
			continue
		}
		var old attr.Value
		if prior != nil {
			old, _ = p.Field(i).Interface().(attr.Value)
		}
		raw, returned := fieldProperty(v, i, data, wires)
		settled, err := mapper.settle(planned, old, raw, returned, name)
		if err != nil {
			errs = append(errs, fmt.Errorf("attribute %q: %w", name, err))
		}
		if settled != nil {
			v.Field(i).Set(reflect.ValueOf(settled))
		}
	}
	return errors.Join(errs...)
}

func (m stateMapper) settle(planned, prior attr.Value, raw any, returned bool, path string) (attr.Value, error) {
	if m.rules[path] == fieldWriteOnly {
		return nullAttrValue(planned)
	}
	if !hasUnknown(planned) {
		return planned, nil
	}
	base, err := m.fillUnknown(planned, prior, path)
	if err != nil {
		null, nullErr := nullAttrValue(planned)
		return null, errors.Join(err, nullErr)
	}
	if !returned {
		return base, nil
	}
	m.aligned = true
	actual, err := m.overlay(base, raw, path)
	if err != nil {
		return base, err
	}
	settled, err := m.fillUnknown(planned, actual, path)
	if err != nil {
		return base, err
	}
	return settled, nil
}

// readModel updates state from the response to a read request. An attribute
// whose property is missing from the response keeps its value, unless this
// means that it has no value anymore. That is the case when all of these are
// true:
//   - The API describes the property as part of the response (fieldRules).
//   - The response is a full representation of the object: it has every
//     property that the API always returns, including the identifier.
//   - The attribute is not required, and not sensitive: APIs often hide
//     secrets, and never drop what they require.
//   - The current value is not empty (false, 0, "" or an empty collection):
//     many APIs leave out such a value although it is set.
func readModel(state any, data map[string]any) error {
	v, mapper, err := mapperFor(state)
	if err != nil {
		return err
	}
	mapper.aligned = true
	wires := modelWires(v)
	returned := false
	mapper.clear = true
	for i := range v.NumField() {
		name, _, ok := modelValue(v, i)
		rule := mapper.rules[name]
		if !ok || rule == "" || rule == fieldWriteOnly {
			continue
		}
		_, has := fieldProperty(v, i, data, wires)
		returned = returned || has
		if !has && rule == fieldAlways {
			mapper.clear = false
		}
	}
	mapper.clear = mapper.clear && returned
	for i := range v.NumField() {
		name, value, ok := modelValue(v, i)
		if !ok {
			continue
		}
		raw, has := fieldProperty(v, i, data, wires)
		updated, err := mapper.member(value, raw, has, name)
		if err != nil {
			return fmt.Errorf("attribute %q: %w", name, err)
		}
		v.Field(i).Set(reflect.ValueOf(updated))
	}
	return nil
}

// member returns the new value of an attribute from its property, if the
// response has it.
func (m stateMapper) member(current attr.Value, raw any, returned bool, path string) (attr.Value, error) {
	if current.IsUnknown() || m.rules[path] == fieldWriteOnly {
		null, err := nullAttrValue(current)
		if err != nil || m.rules[path] == fieldWriteOnly {
			return null, err
		}
		current = null
	}
	if returned {
		return m.overlay(current, raw, path)
	}
	if m.clear && m.rules[path] == fieldOmitted && !isEmptyValue(current) {
		return nullAttrValue(current)
	}
	return current, nil
}

// overlay converts a JSON value to the type of current. Properties that the
// API does not return keep their value from current, at any depth; see
// readModel for when they are cleared instead.
func (m stateMapper) overlay(current attr.Value, raw any, path string) (attr.Value, error) {
	if raw == nil {
		return nullAttrValue(current)
	}
	ctx := context.Background()
	switch current := current.(type) {
	case types.Object:
		if _, union := m.wire[path+"#union"]; union {
			break
		}
		object, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected JSON object, got %T", raw)
		}
		attrTypes := current.AttributeTypes(ctx)
		wires := make(map[string]bool, len(attrTypes))
		for name := range attrTypes {
			wires[wireName(m.wire, path, name)] = true
		}
		for name := range attrTypes {
			child := path + "." + name
			if _, has := objectProperty(object, m.wire[child], name, wires); !has && m.rules[child] == fieldAlways {
				m.clear = false
			}
		}
		attributes := current.Attributes()
		values := make(map[string]attr.Value, len(attrTypes))
		for name, attrType := range attrTypes {
			child := path + "." + name
			value := attributes[name]
			if value == nil {
				null, err := nullAttrValueOfType(attrType)
				if err != nil {
					return nil, fmt.Errorf("attribute %q: %w", name, err)
				}
				value = null
			}
			property, has := objectProperty(object, m.wire[child], name, wires)
			if m.wire[child+"#request"] != "" {
				// Responses never have this property, so it keeps its value.
				property, has = nil, false
			}
			updated, err := m.member(value, property, has, child)
			if err != nil {
				return nil, fmt.Errorf("attribute %q: %w", name, err)
			}
			values[name] = updated
		}
		return known(types.ObjectValue(attrTypes, values))
	case types.List:
		if hasProperties(current.ElementType(ctx)) {
			elements, err := m.overlayElements(current.ElementType(ctx), current.Elements(), raw, m.aligned, path+".*")
			if err != nil {
				return nil, err
			}
			return known(types.ListValue(current.ElementType(ctx), elements))
		}
	case types.Set:
		if hasProperties(current.ElementType(ctx)) {
			elements, err := m.overlayElements(current.ElementType(ctx), current.Elements(), raw, false, path+".*")
			if err != nil {
				return nil, err
			}
			return known(types.SetValue(current.ElementType(ctx), elements))
		}
	case types.Map:
		object, ok := raw.(map[string]any)
		if ok && hasProperties(current.ElementType(ctx)) {
			elements := current.Elements()
			values := make(map[string]attr.Value, len(object))
			for key, item := range object {
				value := elements[key]
				if value == nil {
					null, err := nullAttrValueOfType(current.ElementType(ctx))
					if err != nil {
						return nil, err
					}
					value = null
				}
				updated, err := m.overlay(value, item, path+".*")
				if err != nil {
					return nil, err
				}
				values[key] = updated
			}
			return known(types.MapValue(current.ElementType(ctx), values))
		}
	}
	return jsonToAttrValue(current, raw, m.wire, path)
}

func (m stateMapper) overlayElements(elementType attr.Type, current []attr.Value, raw any, aligned bool, path string) ([]attr.Value, error) {
	items, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("expected JSON array, got %T", raw)
	}
	null, err := nullAttrValueOfType(elementType)
	if err != nil {
		return nil, err
	}
	elements := make([]attr.Value, len(items))
	for i, item := range items {
		if elements[i], err = m.overlay(null, item, path); err != nil {
			return nil, err
		}
	}
	for i, match := range matchElements(elements, current, aligned) {
		if match == nil {
			continue
		}
		if elements[i], err = m.overlay(match, items[i], path); err != nil {
			return nil, err
		}
	}
	return elements, nil
}

// hasProperties reports whether values of type t can contain objects with
// attributes.
func hasProperties(t attr.Type) bool {
	switch t := t.(type) {
	case basetypes.ObjectType:
		return true
	case attr.TypeWithElementType:
		return hasProperties(t.ElementType())
	}
	return false
}

// fillUnknown replaces every unknown part of value by the matching part of
// prior, or by null when prior (which can be nil) has none.
func (m stateMapper) fillUnknown(value, prior attr.Value, path string) (attr.Value, error) {
	if !hasUnknown(value) {
		return value, nil
	}
	if prior != nil && (prior.IsNull() || prior.IsUnknown()) {
		prior = nil
	}
	if value.IsUnknown() {
		if prior != nil && !hasUnknown(prior) {
			return prior, nil
		}
		return nullAttrValue(value)
	}
	ctx := context.Background()
	switch value := value.(type) {
	case types.Object:
		var old map[string]attr.Value
		if prior, ok := prior.(types.Object); ok {
			old = prior.Attributes()
		}
		values := value.Attributes()
		// Only one alternative of a oneOf/anyOf is set, so a known one leaves
		// no room for the others.
		_, union := m.wire[path+"#union"]
		chosen := false
		for _, v := range values {
			chosen = chosen || !v.IsNull() && !v.IsUnknown()
		}
		for name, v := range values {
			other := old[name]
			if union && chosen && v.IsUnknown() {
				other = nil
			}
			filled, err := m.fillUnknown(v, other, path+"."+name)
			if err != nil {
				return nil, fmt.Errorf("attribute %q: %w", name, err)
			}
			values[name] = filled
		}
		return known(types.ObjectValue(value.AttributeTypes(ctx), values))
	case types.List:
		var old []attr.Value
		if prior, ok := prior.(types.List); ok {
			old = prior.Elements()
		}
		elements, err := m.fillElements(value.Elements(), old, m.aligned, path+".*")
		if err != nil {
			return nil, err
		}
		return known(types.ListValue(value.ElementType(ctx), elements))
	case types.Set:
		var old []attr.Value
		if prior, ok := prior.(types.Set); ok {
			old = prior.Elements()
		}
		elements, err := m.fillElements(value.Elements(), old, false, path+".*")
		if err != nil {
			return nil, err
		}
		return known(types.SetValue(value.ElementType(ctx), elements))
	case types.Map:
		var old map[string]attr.Value
		if prior, ok := prior.(types.Map); ok {
			old = prior.Elements()
		}
		elements := value.Elements()
		for key, v := range elements {
			filled, err := m.fillUnknown(v, old[key], path+".*")
			if err != nil {
				return nil, err
			}
			elements[key] = filled
		}
		return known(types.MapValue(value.ElementType(ctx), elements))
	}
	return nullAttrValue(value)
}

func (m stateMapper) fillElements(elements, prior []attr.Value, aligned bool, path string) ([]attr.Value, error) {
	for i, match := range matchElements(elements, prior, aligned) {
		filled, err := m.fillUnknown(elements[i], match, path)
		if err != nil {
			return nil, err
		}
		elements[i] = filled
	}
	return elements, nil
}

// matchElements returns, for each element, the one in others that can be the
// same object, or nil. Each of the others is used once, preferably at the same
// position. With aligned set, two lists of the same length are matched by
// position where nothing else fits.
func matchElements(elements, others []attr.Value, aligned bool) []attr.Value {
	matches := make([]attr.Value, len(elements))
	used := make([]bool, len(others))
	for i, element := range elements {
		if i < len(others) && compatible(element, others[i]) {
			matches[i], used[i] = others[i], true
		}
	}
	for i, element := range elements {
		for j := 0; matches[i] == nil && j < len(others); j++ {
			if !used[j] && compatible(element, others[j]) {
				matches[i], used[j] = others[j], true
			}
		}
	}
	if aligned && len(elements) == len(others) {
		for i := range elements {
			if matches[i] == nil && !used[i] {
				matches[i] = others[i]
			}
		}
	}
	return matches
}

// compatible reports whether two values do not contradict each other. Null
// and unknown parts agree with everything.
func compatible(a, b attr.Value) bool {
	if a.IsNull() || a.IsUnknown() || b.IsNull() || b.IsUnknown() {
		return true
	}
	switch a := a.(type) {
	case types.Object:
		b, ok := b.(types.Object)
		if !ok {
			return false
		}
		others := b.Attributes()
		for name, value := range a.Attributes() {
			if other, ok := others[name]; ok && !compatible(value, other) {
				return false
			}
		}
		return true
	case types.List:
		b, ok := b.(types.List)
		if !ok || len(a.Elements()) != len(b.Elements()) {
			return false
		}
		others := b.Elements()
		for i, value := range a.Elements() {
			if !compatible(value, others[i]) {
				return false
			}
		}
		return true
	case types.Set:
		b, ok := b.(types.Set)
		return ok && len(a.Elements()) == len(b.Elements())
	case types.Map:
		b, ok := b.(types.Map)
		if !ok || len(a.Elements()) != len(b.Elements()) {
			return false
		}
		others := b.Elements()
		for key, value := range a.Elements() {
			if other, ok := others[key]; !ok || !compatible(value, other) {
				return false
			}
		}
		return true
	}
	return a.Equal(b)
}

// hasUnknown reports whether value is unknown or contains an unknown value.
func hasUnknown(value attr.Value) bool {
	if value == nil || value.IsNull() {
		return false
	}
	if value.IsUnknown() {
		return true
	}
	switch value := value.(type) {
	case types.Object:
		for _, v := range value.Attributes() {
			if hasUnknown(v) {
				return true
			}
		}
	case types.Map:
		for _, v := range value.Elements() {
			if hasUnknown(v) {
				return true
			}
		}
	case types.Dynamic:
		return hasUnknown(value.UnderlyingValue())
	case interface{ Elements() []attr.Value }:
		for _, v := range value.Elements() {
			if hasUnknown(v) {
				return true
			}
		}
	}
	return false
}

// isEmptyValue reports whether value is null or the zero value of its type,
// which many APIs leave out of their responses.
func isEmptyValue(value attr.Value) bool {
	if value.IsNull() {
		return true
	}
	switch value := value.(type) {
	case types.String:
		return value.ValueString() == ""
	case types.Bool:
		return !value.ValueBool()
	case types.Int64:
		return value.ValueInt64() == 0
	case types.Float64:
		return value.ValueFloat64() == 0
	case types.Object:
		for _, v := range value.Attributes() {
			if !isEmptyValue(v) {
				return false
			}
		}
		return true
	case types.Map:
		return len(value.Elements()) == 0
	case types.Dynamic:
		return isEmptyValue(value.UnderlyingValue())
	case interface{ Elements() []attr.Value }:
		return len(value.Elements()) == 0
	}
	return false
}

// sameModel reports whether two models have the same attribute values.
func sameModel(a, b any) bool {
	v, _, err := mapperFor(a)
	if err != nil {
		return false
	}
	w, _, err := mapperFor(b)
	if err != nil {
		return false
	}
	for i := range v.NumField() {
		_, value, ok := modelValue(v, i)
		if !ok {
			continue
		}
		other, ok := w.Field(i).Interface().(attr.Value)
		if !ok || !value.Equal(other) {
			return false
		}
	}
	return true
}

// keepComputed returns a plan modifier that keeps the prior state of the
// computed values in an object or collection.
func keepComputed() keepComputedModifier {
	return keepComputedModifier{}
}

type keepComputedModifier struct{}

func (keepComputedModifier) Description(context.Context) string {
	return "Once set, the computed values in this attribute will not change."
}

func (m keepComputedModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (keepComputedModifier) PlanModifyObject(_ context.Context, req planmodifier.ObjectRequest, resp *planmodifier.ObjectResponse) {
	if !req.State.Raw.IsNull() {
		keepState(&resp.PlanValue, req.ConfigValue, req.StateValue, &resp.Diagnostics)
	}
}

func (keepComputedModifier) PlanModifyList(_ context.Context, req planmodifier.ListRequest, resp *planmodifier.ListResponse) {
	if !req.State.Raw.IsNull() {
		keepState(&resp.PlanValue, req.ConfigValue, req.StateValue, &resp.Diagnostics)
	}
}

func (keepComputedModifier) PlanModifySet(_ context.Context, req planmodifier.SetRequest, resp *planmodifier.SetResponse) {
	if !req.State.Raw.IsNull() {
		keepState(&resp.PlanValue, req.ConfigValue, req.StateValue, &resp.Diagnostics)
	}
}

func (keepComputedModifier) PlanModifyMap(_ context.Context, req planmodifier.MapRequest, resp *planmodifier.MapResponse) {
	if !req.State.Raw.IsNull() {
		keepState(&resp.PlanValue, req.ConfigValue, req.StateValue, &resp.Diagnostics)
	}
}

func keepState[T attr.Value](planned *T, config, state attr.Value, diags *diag.Diagnostics) {
	kept, err := keptState(*planned, config, state)
	if err != nil {
		diags.AddError("Could not plan the computed values", err.Error())
		return
	}
	if value, ok := kept.(T); ok {
		*planned = value
	}
}

// keptState replaces the parts of planned that are unknown because the
// configuration does not set them by the matching parts of state. What is
// unknown in the configuration stays unknown.
func keptState(planned, config, state attr.Value) (attr.Value, error) {
	if !hasUnknown(planned) || state == nil || config != nil && config.IsUnknown() {
		return planned, nil
	}
	if planned.IsUnknown() {
		return state, nil
	}
	ctx := context.Background()
	switch planned := planned.(type) {
	case types.Object:
		config, _ := config.(types.Object)
		state, _ := state.(types.Object)
		configs, states, values := config.Attributes(), state.Attributes(), planned.Attributes()
		for name, value := range values {
			kept, err := keptState(value, configs[name], states[name])
			if err != nil {
				return nil, err
			}
			values[name] = kept
		}
		return known(types.ObjectValue(planned.AttributeTypes(ctx), values))
	case types.Map:
		config, _ := config.(types.Map)
		state, _ := state.(types.Map)
		configs, states, values := config.Elements(), state.Elements(), planned.Elements()
		for key, value := range values {
			kept, err := keptState(value, configs[key], states[key])
			if err != nil {
				return nil, err
			}
			values[key] = kept
		}
		return known(types.MapValue(planned.ElementType(ctx), values))
	case types.List:
		config, _ := config.(types.List)
		state, _ := state.(types.List)
		elements, err := keptElements(planned.Elements(), config.Elements(), state.Elements())
		if err != nil {
			return nil, err
		}
		return known(types.ListValue(planned.ElementType(ctx), elements))
	case types.Set:
		config, _ := config.(types.Set)
		state, _ := state.(types.Set)
		elements, err := keptElements(planned.Elements(), config.Elements(), state.Elements())
		if err != nil {
			return nil, err
		}
		return known(types.SetValue(planned.ElementType(ctx), elements))
	}
	return planned, nil
}

func keptElements(planned, configs, states []attr.Value) ([]attr.Value, error) {
	if len(planned) != len(configs) {
		return planned, nil
	}
	for i, state := range matchElements(planned, states, false) {
		kept, err := keptState(planned[i], configs[i], state)
		if err != nil {
			return nil, err
		}
		planned[i] = kept
	}
	return planned, nil
}

// known turns the diagnostics of a value constructor into an error.
func known[T attr.Value](value T, diags diag.Diagnostics) (attr.Value, error) {
	if diags.HasError() {
		return nil, errors.New(diags.Errors()[0].Detail())
	}
	return value, nil
}
`

// UploadSource is the generated internal/provider/upload.go, which adds files
// to the multipart request bodies of resources. Like JSONStateSource, it does
// not depend on the provider.
const UploadSource = `package provider

import (
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
)

// addUpload adds the file at path to a multipart request body. Only the last
// element of its path is sent as the file name.
func addUpload(writer *multipart.Writer, field, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	part, err := writer.CreateFormFile(field, filepath.Base(path))
	if err != nil {
		return err
	}
	_, err = io.Copy(part, file)
	return err
}
`
