package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// listedObjects says how the objects that an API lists become list results.
type listedObjects struct {
	// configured maps the identity attributes that are the same for every
	// object, because they are in the path of the list, to the arguments that
	// have their values. The model of the arguments is config.
	configured map[string]string
	config     any
	// properties has the names of the properties that can have the value of
	// each other identity attribute, the best first. Some APIs have them in a
	// "metadata" object.
	properties map[string][]string
	// resource returns a new model of the managed resource, and attributes
	// maps identity attributes to the attributes of the resource with the same
	// value.
	resource   func() any
	attributes map[string]string
}

// listedItems returns the items on the pages of a list. property is the
// property of a page that has them. It is empty if a page is the array of items
// itself.
func listedItems(pages iter.Seq2[[]byte, error], property string) iter.Seq2[any, error] {
	return func(yield func(any, error) bool) {
		for page, err := range pages {
			if err != nil {
				yield(nil, fmt.Errorf("read list response: %w", err))
				return
			}
			items, err := pageItems(page, property)
			if err != nil {
				yield(nil, fmt.Errorf("decode list page: %w", err))
				return
			}
			for _, item := range items {
				if !yield(item, nil) {
					return
				}
			}
		}
	}
}

func pageItems(page []byte, property string) ([]any, error) {
	if property == "" {
		var items []any
		return items, decodeJSON(page, &items)
	}
	var object map[string]any
	if err := decodeJSON(page, &object); err != nil {
		return nil, err
	}
	items, ok := object[property].([]any)
	if !ok {
		return nil, fmt.Errorf("missing %q array", property)
	}
	return items, nil
}

func decodeJSON(data []byte, value any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return decoder.Decode(value)
}

// push sends a result for each item until there is an error in reading the
// items, Terraform has enough of them, or it stops the list. An item that
// cannot be converted becomes a result with an error.
func (o listedObjects) push(ctx context.Context, req list.ListRequest, summary string, items iter.Seq2[any, error], push func(list.ListResult) bool) {
	var sent int64
	for item, err := range items {
		result := req.NewListResult(ctx)
		if err != nil {
			result.Diagnostics.AddError(summary, fmt.Sprintf("Could not %s", err))
			push(result)
			return
		}
		o.convert(ctx, req, summary, item, &result)
		if !push(result) {
			return
		}
		if !result.Diagnostics.HasError() {
			sent++
		}
		if req.Limit > 0 && sent >= req.Limit {
			return
		}
	}
}

// convert sets the identity and name, and the resource if it is asked for, of
// the result for an item.
func (o listedObjects) convert(ctx context.Context, req list.ListRequest, summary string, item any, result *list.ListResult) {
	object, ok := item.(map[string]any)
	if !ok {
		result.Diagnostics.AddError(summary, "A list item is not an object.")
		return
	}
	identity, err := o.identity(object)
	var encoded []byte
	if err == nil {
		encoded, err = json.Marshal(identity)
	}
	if err == nil {
		result.Identity.Raw, err = tftypes.ValueFromJSON(encoded, req.ResourceIdentitySchema.Type().TerraformType(ctx))
	}
	if err != nil {
		result.Diagnostics.AddError(summary, fmt.Sprintf("Could not identify a list item: %s.", err))
		return
	}
	result.DisplayName = o.displayName(object, identity)
	if req.IncludeResource {
		// The identity is still useful without the resource.
		if err := o.setResource(ctx, object, encoded, result); err != nil {
			result.Resource = nil
			result.Diagnostics.AddWarning(summary, fmt.Sprintf("Could not convert the list item %q to the resource: %s", result.DisplayName, err))
		}
	}
}

// identity returns the values of the identity attributes for an object.
func (o listedObjects) identity(object map[string]any) (map[string]any, error) {
	arguments := make([]string, 0, len(o.configured))
	for _, argument := range o.configured {
		arguments = append(arguments, argument)
	}
	var values map[string]any
	if len(arguments) > 0 {
		var err error
		if values, err = modelValues(o.config, arguments...); err != nil {
			return nil, err
		}
	}
	identity := make(map[string]any, len(o.configured)+len(o.properties))
	for attribute, argument := range o.configured {
		identity[attribute] = values[argument]
	}
	metadata, _ := object["metadata"].(map[string]any)
	for attribute, properties := range o.properties {
		for _, property := range properties {
			if identity[attribute] = scalar(object[property]); identity[attribute] == nil {
				identity[attribute] = scalar(metadata[property])
			}
			if identity[attribute] != nil {
				break
			}
		}
	}
	for attribute, value := range identity {
		if value == nil {
			return nil, fmt.Errorf("it has no value for the identity attribute %q", attribute)
		}
	}
	return identity, nil
}

// scalar returns value if it is a string, number or boolean, and nil otherwise.
func scalar(value any) any {
	switch value.(type) {
	case string, json.Number, bool:
		return value
	}
	return nil
}

// displayName returns the name of an object for people. An object without one
// is named after the part of its identity that differs between the objects.
func (o listedObjects) displayName(object, identity map[string]any) string {
	metadata, _ := object["metadata"].(map[string]any)
	for _, property := range []string{"display_name", "displayName", "name", "title", "label"} {
		for _, from := range []map[string]any{object, metadata} {
			if name, ok := from[property].(string); ok && name != "" {
				return name
			}
		}
	}
	var parts []string
	for _, attribute := range slices.Sorted(maps.Keys(o.properties)) {
		parts = append(parts, fmt.Sprint(identity[attribute]))
	}
	return strings.Join(parts, "/")
}

// setResource sets the resource of a result to the object, like reading the
// resource does. Attributes that the object does not have and that are in the
// identity get their value from there. The others are null.
func (o listedObjects) setResource(ctx context.Context, object map[string]any, encodedIdentity []byte, result *list.ListResult) error {
	if o.resource == nil {
		return errors.New("the provider does not have this resource")
	}
	// Getting the model from an object with null attributes sets their types.
	objectType, ok := result.Resource.Schema.Type().TerraformType(ctx).(tftypes.Object)
	if !ok {
		return errors.New("its schema is not an object")
	}
	attributes := make(map[string]tftypes.Value, len(objectType.AttributeTypes))
	for name, attributeType := range objectType.AttributeTypes {
		attributes[name] = tftypes.NewValue(attributeType, nil)
	}
	result.Resource.Raw = tftypes.NewValue(objectType, attributes)
	model := o.resource()
	if err := firstError(result.Resource.Get(ctx, model)); err != nil {
		return err
	}
	if err := applyJSONToModel(model, object); err != nil {
		return err
	}
	var identity map[string]any
	if err := decodeJSON(encodedIdentity, &identity); err != nil {
		return err
	}
	missing := make(map[string]any)
	for from, to := range o.attributes {
		values, err := modelValues(model, to)
		if err != nil {
			return err
		}
		if values[to] == nil {
			missing[to] = identity[from]
		}
	}
	if err := applyJSONToModel(model, missing); err != nil {
		return err
	}
	if err := firstError(result.Resource.Set(ctx, model)); err != nil {
		return err
	}
	for name, attribute := range result.Resource.Schema.GetAttributes() {
		if attribute.IsWriteOnly() {
			if err := firstError(result.Resource.SetAttribute(ctx, path.Root(name), nil)); err != nil {
				return err
			}
		}
	}
	return nil
}

func firstError(diags diag.Diagnostics) error {
	for _, d := range diags.Errors() {
		return fmt.Errorf("%s: %s", d.Summary(), d.Detail())
	}
	return nil
}
