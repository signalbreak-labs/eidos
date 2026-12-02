package generator

import (
	"slices"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// This file has the Go files of the generated provider that the request code of
// data sources, actions, ephemeral resources and list resources calls. Their
// content does not depend on the spec. A provider only gets the ones it uses.

// helperFile is a generated Go file with fixed content.
type helperFile struct {
	path, description string
	source            astgen.Source
	needed            func(ir.ProviderIR) bool
}

var helperFiles = []helperFile{
	{
		path:        "internal/provider/model_values.go",
		description: "conversion of single model attributes to JSON",
		source:      modelValuesSource,
		needed: func(p ir.ProviderIR) bool {
			return AnyActionSendsBody(p.Actions) || AnyEphemeralWired(p.EphemeralResources) || AnyListResourceWired(p.ListResources)
		},
	},
	{
		path:        "internal/provider/response.go",
		description: "decoding of API responses",
		source:      responseSource,
		needed: func(p ir.ProviderIR) bool {
			return AnyEphemeralWired(p.EphemeralResources) || slices.ContainsFunc(p.DataSources, func(ds ir.DataSourceIR) bool {
				plan := planDataSourceWiring(ds)
				return plan.wired && !plan.list
			})
		},
	},
	{
		path:        "internal/provider/opened_resource.go",
		description: "what Open leaves for Renew and Close of ephemeral resources",
		source:      openedResourceSource,
		needed: func(p ir.ProviderIR) bool {
			return slices.ContainsFunc(p.EphemeralResources, func(er ir.EphemeralResourceIR) bool {
				return planEphemeralWiring(er).saves()
			})
		},
	},
	{
		path:        "internal/provider/listed_objects.go",
		description: "conversion of API objects to list results",
		source:      listedObjectsSource,
		needed:      func(p ir.ProviderIR) bool { return AnyListResourceWired(p.ListResources) },
	},
}

// usesJSONConvert reports whether the generated provider uses the conversions
// between models and JSON of json_convert.go.
func usesJSONConvert(p ir.ProviderIR) bool {
	return AnyResourceWired(p.Resources) || AnyDataSourceWired(p.DataSources) || AnyEphemeralWired(p.EphemeralResources) ||
		AnyActionSendsBody(p.Actions) || AnyListResourceWired(p.ListResources)
}

// usedHelperFiles returns the helper files that the generated provider uses.
func usedHelperFiles(provider ir.ProviderIR) []helperFile {
	var used []helperFile
	for _, f := range helperFiles {
		if f.needed(provider) {
			used = append(used, f)
		}
	}
	return used
}

// file returns the file to generate.
func (f helperFile) file() File { return GoSource(f.path, f.source) }

const modelValuesSource = `package provider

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
`

const responseSource = `package provider

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
)

// decodeResponse returns the JSON object in the body of a response or, if
// envelope is set, the object in that property of it. It is an error if there
// is no object, since nothing would be read from the response then.
func decodeResponse(resp *http.Response, envelope string) (map[string]any, error) {
	var data map[string]any
	if err := decodeNonEmpty(resp.Body, &data); err != nil {
		return nil, err
	}
	if data == nil {
		return nil, errors.New("the response is null instead of an object")
	}
	if envelope == "" {
		return data, nil
	}
	switch enveloped := data[envelope].(type) {
	case map[string]any:
		return enveloped, nil
	case []any:
		// Some APIs return one object as a list with one element.
		if len(enveloped) > 0 {
			if first, ok := enveloped[0].(map[string]any); ok {
				return first, nil
			}
		}
	}
	// A response that is not in its envelope is the object itself.
	return data, nil
}

// decodeWholeResponse returns an object that has the whole response as the
// value of property, for a response that is not an object itself. If envelope
// is set, the response is that property of the body. With text, a body that is
// not JSON is the value as it is.
func decodeWholeResponse(resp *http.Response, envelope, property string, text bool) (map[string]any, error) {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if text && len(body) > 0 && !isJSON(resp.Header.Get("Content-Type")) {
		// The body can still be a JSON string.
		var value string
		if json.Unmarshal(body, &value) != nil {
			value = string(body)
		}
		return map[string]any{property: value}, nil
	}
	var value any
	if err := decodeNonEmpty(strings.NewReader(string(body)), &value); err != nil {
		return nil, err
	}
	if object, ok := value.(map[string]any); ok && envelope != "" {
		if enveloped, ok := object[envelope]; ok {
			value = enveloped
		}
	}
	if value == nil {
		return nil, errors.New("the response is null")
	}
	return map[string]any{property: value}, nil
}

// decodeNonEmpty decodes JSON. Other than decodeBody, it reports an empty body.
func decodeNonEmpty(body io.Reader, value any) error {
	decoder := json.NewDecoder(body)
	decoder.UseNumber()
	err := decoder.Decode(value)
	if errors.Is(err, io.EOF) {
		return errors.New("the response is empty")
	}
	return err
}

// isJSON reports whether a Content-Type is JSON, such as application/json or
// application/problem+json.
func isJSON(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && (mediaType == "application/json" || strings.HasSuffix(mediaType, "+json"))
}
`

const openedResourceSource = `package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
)

// openedResource is what Open leaves for Renew and Close, which get neither the
// configuration nor the result of an ephemeral resource. Terraform keeps it in
// memory and discards it at the end of the run.
type openedResource struct {
	// Values has the JSON values of the attributes that the requests of Renew
	// and Close use.
	Values map[string]any
	// RenewAfter is how long after Open the ephemeral resource had to be
	// renewed. It is zero if that is not known.
	RenewAfter time.Duration
}

// openedResourceKey is the key of the openedResource in the private data.
const openedResourceKey = "opened"

const (
	// renewalMargin is how long before it expires an ephemeral resource is
	// renewed. One that is valid for less than twice as long is renewed after
	// half of that time.
	renewalMargin = 5 * time.Minute
	// minLifetime is how long an ephemeral resource has to be valid to be
	// renewed. It prevents requests without a pause between them.
	minLifetime = 10 * time.Second
)

// renewalTime returns when to renew an ephemeral resource with the given
// expiry, which a response has: a time or, with seconds, a number of seconds.
// The result is zero, which means never, without an expiry.
func renewalTime(expiry any, seconds bool, diags *diag.Diagnostics) time.Time {
	if expiry == nil {
		return time.Time{}
	}
	now := time.Now()
	delay, err := renewalDelay(expiry, seconds, now)
	if err != nil {
		diags.AddWarning("Ephemeral Resource Will Not Be Renewed", fmt.Sprintf("Terraform cannot renew it before it expires, because the expiry in the API response cannot be used: %s.", err))
		return time.Time{}
	}
	return now.Add(delay)
}

// nextRenewalTime returns when to renew an ephemeral resource again that has
// just been renewed. If the response does not say when it expires now, that is
// after as much time as the first time.
func (o openedResource) nextRenewalTime(resp *http.Response, envelope, property string, seconds bool, diags *diag.Diagnostics) time.Time {
	// The response does not have to have a body.
	if data, err := decodeResponse(resp, envelope); err == nil && data[property] != nil {
		return renewalTime(data[property], seconds, diags)
	}
	if o.RenewAfter <= 0 {
		return time.Time{}
	}
	return time.Now().Add(o.RenewAfter)
}

// renewalDelay returns how long to wait before renewing something that expires
// after a number of seconds, or else at a time: in RFC 3339 format, or in
// seconds or milliseconds since 1970.
func renewalDelay(expiry any, seconds bool, now time.Time) (time.Duration, error) {
	text := fmt.Sprint(expiry)
	number, err := strconv.ParseFloat(text, 64)
	if math.IsNaN(number) {
		return 0, fmt.Errorf("%q is not a number or time", text)
	}
	var lifetime time.Duration
	switch {
	case seconds && err != nil:
		return 0, fmt.Errorf("%q is not a number of seconds", text)
	case seconds:
		// The limits avoid overflows.
		lifetime = time.Duration(max(0, min(number, 1e9)) * float64(time.Second))
	case err != nil:
		at, err := time.Parse(time.RFC3339, text)
		if err != nil {
			return 0, fmt.Errorf("%q is not a time", text)
		}
		lifetime = at.Sub(now)
	case number >= 1e11:
		lifetime = time.UnixMilli(int64(min(number, 1e15))).Sub(now)
	default:
		lifetime = time.Unix(int64(max(0, number)), 0).Sub(now)
	}
	if lifetime < minLifetime {
		return 0, fmt.Errorf("%q leaves less than %s to renew it", text, minLifetime)
	}
	return lifetime - min(renewalMargin, lifetime/2), nil
}

// privateWriter and privateReader are the private data of ephemeral resources.
type (
	privateWriter interface {
		SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
	}
	privateReader interface {
		GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
	}
)

// saveOpenedResource leaves the named attributes of the result for Renew and
// Close.
func saveOpenedResource(ctx context.Context, private privateWriter, renewAt time.Time, result any, attributes ...string) diag.Diagnostics {
	var opened openedResource
	if !renewAt.IsZero() {
		opened.RenewAfter = time.Until(renewAt)
	}
	var data []byte
	var err error
	if opened.Values, err = modelValues(result, attributes...); err == nil {
		data, err = json.Marshal(opened)
	}
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("Could Not Save Ephemeral Resource Data", err.Error())
		return diags
	}
	return private.SetKey(ctx, openedResourceKey, data)
}

// loadOpenedResource returns what Open left. It is an error if one of the
// required attributes has no value, because the request would be for something
// else without it.
func loadOpenedResource(ctx context.Context, private privateReader, required ...string) (openedResource, diag.Diagnostics) {
	var opened openedResource
	data, diags := private.GetKey(ctx, openedResourceKey)
	if diags.HasError() {
		return opened, diags
	}
	err := errors.New("the provider has no data about it")
	if data != nil {
		err = decodeNonEmpty(bytes.NewReader(data), &opened)
	}
	for _, attribute := range required {
		if err == nil && opened.text(attribute) == "" {
			err = fmt.Errorf("the API did not return its %s", attribute)
		}
	}
	if err != nil {
		diags.AddError("Unknown Ephemeral Resource", fmt.Sprintf("The request needs information about the opened ephemeral resource that is missing: %s.", err))
	}
	return opened, diags
}

// text returns the value of an attribute as text, for example for a path.
func (o openedResource) text(attribute string) string {
	if value := o.Values[attribute]; value != nil {
		return fmt.Sprint(value)
	}
	return ""
}

// texts returns the elements of a list, or the only value of another attribute,
// as text. There are none if the attribute has no value.
func (o openedResource) texts(attribute string) []string {
	list, ok := o.Values[attribute].([]any)
	if !ok {
		if o.Values[attribute] == nil {
			return nil
		}
		return []string{o.text(attribute)}
	}
	texts := make([]string, len(list))
	for i, value := range list {
		texts[i] = fmt.Sprint(value)
	}
	return texts
}

// body returns a JSON object with the attribute that properties names for each
// of its keys. Attributes without a value are left out.
func (o openedResource) body(properties map[string]string) map[string]any {
	body := make(map[string]any, len(properties))
	for property, attribute := range properties {
		if value := o.Values[attribute]; value != nil {
			body[property] = value
		}
	}
	return body
}
`

const listedObjectsSource = `package provider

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
`
