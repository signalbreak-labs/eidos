package provider

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/attr"
)

// requestBody returns the JSON object with the named attributes of a model. Its
// keys are the API's property names. Null attributes are left out.
func requestBody(model any, attributes ...string) (map[string]any, error) {
	body := make(map[string]any, len(attributes))
	err := eachValue(model, attributes, func(_, property string, value any) { body[property] = value })
	return body, err
}

// modelValues returns the JSON values of the named attributes of a model, by
// attribute name. Null attributes are left out.
func modelValues(model any, attributes ...string) (map[string]any, error) {
	values := make(map[string]any, len(attributes))
	err := eachValue(model, attributes, func(attribute, _ string, value any) { values[attribute] = value })
	return values, err
}

// keepConfigured copies the attributes that are set in config to result.
// Terraform rejects a result in which a configured value has changed, for
// example because the API spells it differently.
func keepConfigured(result, config any) {
	to, from := reflect.Indirect(reflect.ValueOf(result)), reflect.Indirect(reflect.ValueOf(config))
	for i := range from.NumField() {
		if value, ok := from.Field(i).Interface().(attr.Value); ok && !value.IsNull() {
			to.Field(i).Set(from.Field(i))
		}
	}
}

// eachValue calls visit for each of the named attributes of a model that has a
// value.
func eachValue(model any, attributes []string, visit func(attribute, property string, value any)) error {
	v := reflect.Indirect(reflect.ValueOf(model))
	t := v.Type()
	for i := range t.NumField() {
		attribute := t.Field(i).Tag.Get("tfsdk")
		if !slices.Contains(attributes, attribute) {
			continue
		}
		field, ok := v.Field(i).Interface().(attr.Value)
		if !ok {
			return fmt.Errorf("attribute %q: unexpected type %s", attribute, t.Field(i).Type)
		}
		value, isSet, err := attrValueToJSON(field, wireNames[t.Name()], attribute)
		if err != nil {
			return fmt.Errorf("attribute %q: %w", attribute, err)
		}
		if !isSet {
			continue
		}
		property := t.Field(i).Tag.Get("jsonname")
		if property == "" {
			property = attribute
		}
		visit(attribute, property, value)
	}
	return nil
}
