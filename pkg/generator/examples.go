package generator

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"unicode"

	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/schema"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// ResourceExampleFile returns the generated examples/resources/<name>/resource.tf
// file for a single Terraform managed resource built from the supplied ResourceIR.
func ResourceExampleFile(r ir.ResourceIR) File {
	relPath := path.Join("examples", "resources", naming.SnakeCase(r.Name), "resource.tf")
	return safeFile(relPath, func() File { return staticFile(relPath, generateResourceExampleHCL(r)) })
}

// ResourceExampleFiles returns the generated resource example files for every
// ResourceIR in the provider. Files are emitted in the order the resources are
// supplied.
func ResourceExampleFiles(resources []ir.ResourceIR) []File {
	files := make([]File, 0, len(resources))
	for _, r := range resources {
		files = append(files, ResourceExampleFile(r))
	}
	return files
}

// DataSourceExampleFile returns the generated examples/data-sources/<name>/data-source.tf
// file for a single Terraform data source built from the supplied DataSourceIR.
func DataSourceExampleFile(ds ir.DataSourceIR) File {
	relPath := path.Join("examples", "data-sources", naming.SnakeCase(ds.Name), "data-source.tf")
	return safeFile(relPath, func() File { return staticFile(relPath, generateDataSourceExampleHCL(ds)) })
}

// DataSourceExampleFiles returns the generated data source example files for every
// DataSourceIR in the provider. Files are emitted in the order supplied.
func DataSourceExampleFiles(dataSources []ir.DataSourceIR) []File {
	files := make([]File, 0, len(dataSources))
	for _, ds := range dataSources {
		files = append(files, DataSourceExampleFile(ds))
	}
	return files
}

// EphemeralResourceExampleFile returns the generated
// examples/ephemeral-resources/<name>/ephemeral-resource.tf file for a single
// Terraform ephemeral resource built from the supplied EphemeralResourceIR.
func EphemeralResourceExampleFile(er ir.EphemeralResourceIR) File {
	relPath := path.Join("examples", "ephemeral-resources", naming.SnakeCase(er.Name), "ephemeral-resource.tf")
	return safeFile(relPath, func() File { return staticFile(relPath, generateEphemeralResourceExampleHCL(er)) })
}

// EphemeralResourceExampleFiles returns the generated ephemeral resource example
// files for every EphemeralResourceIR in the provider.
func EphemeralResourceExampleFiles(ers []ir.EphemeralResourceIR) []File {
	files := make([]File, 0, len(ers))
	for _, er := range ers {
		files = append(files, EphemeralResourceExampleFile(er))
	}
	return files
}

// ActionExampleFile returns the generated examples/actions/<name>/action.tf file
// for a single Terraform action built from the supplied ActionIR.
func ActionExampleFile(a ir.ActionIR) File {
	relPath := path.Join("examples", "actions", naming.SnakeCase(a.Name), "action.tf")
	return safeFile(relPath, func() File { return staticFile(relPath, generateActionExampleHCL(a)) })
}

// ActionExampleFiles returns the generated action example files for every
// ActionIR in the provider.
func ActionExampleFiles(actions []ir.ActionIR) []File {
	files := make([]File, 0, len(actions))
	for _, a := range actions {
		files = append(files, ActionExampleFile(a))
	}
	return files
}

// FunctionExampleFile returns the generated
// examples/functions/<name>/function.tf file for a single provider-defined
// function built from the supplied FunctionIR. providerName is the provider
// type (e.g. "mycloud") used in the provider::<name>::<function>(...) example
// invocation.
func FunctionExampleFile(fn ir.FunctionIR, providerName string) File {
	relPath := path.Join("examples", "functions", naming.SnakeCase(fn.Name), "function.tf")
	return safeFile(relPath, func() File { return staticFile(relPath, generateFunctionExampleHCL(fn, providerName)) })
}

// FunctionExampleFiles returns the generated function example files for every
// FunctionIR in the provider. providerName is the provider type used in the
// example invocations.
func FunctionExampleFiles(functions []ir.FunctionIR, providerName string) []File {
	files := make([]File, 0, len(functions))
	for _, fn := range functions {
		files = append(files, FunctionExampleFile(fn, providerName))
	}
	return files
}

// ListResourceExampleFile returns the generated
// examples/list-resources/<name>/list.tfquery.hcl file for a single list
// resource built from the supplied ListResourceIR. The example is a `list`
// block consumed by `terraform query`, so it carries the .tfquery.hcl
// extension rather than .tf. Unregisterable list resources (no paired managed
// resource) get no example, mirroring their suppressed docs: terraform query
// never exposes them, so an example would advertise a construct the provider
// cannot serve.
func ListResourceExampleFile(lr ir.ListResourceIR) File {
	relPath := path.Join("examples", "list-resources", naming.SnakeCase(lr.Name), "list.tfquery.hcl")
	return safeFile(relPath, func() File { return staticFile(relPath, generateListResourceExampleHCL(lr)) })
}

// ListResourceExampleFiles returns the generated list resource example files
// for every registerable ListResourceIR in the provider.
func ListResourceExampleFiles(lrs []ir.ListResourceIR) []File {
	files := make([]File, 0, len(lrs))
	for _, lr := range lrs {
		if !lr.Registerable {
			continue
		}
		files = append(files, ListResourceExampleFile(lr))
	}
	return files
}

// ExampleFiles returns the complete set of generated HCL example files for a
// provider. It includes resources, data sources, ephemeral resources,
// actions, list resources, and functions when the provider defines them. Both
// a nil provider and a non-nil provider that produces no files return nil, so
// callers can rely on a single zero-state value.
func ExampleFiles(pir *ir.ProviderIR) []File {
	if pir == nil {
		return nil
	}

	files := make([]File, 0, 6)
	files = append(files, ResourceExampleFiles(pir.Resources)...)
	files = append(files, DataSourceExampleFiles(pir.DataSources)...)
	files = append(files, EphemeralResourceExampleFiles(pir.EphemeralResources)...)
	files = append(files, ActionExampleFiles(pir.Actions)...)
	files = append(files, ListResourceExampleFiles(pir.ListResources)...)
	files = append(files, FunctionExampleFiles(pir.Functions, providerDocsTypeName(*pir))...)
	if len(files) == 0 {
		return nil
	}
	return files
}

// hclBuilder accumulates indented HCL text.
type hclBuilder struct {
	b      strings.Builder
	indent int
}

// writeLinef appends an indented formatted line followed by a newline. An empty
// line is not indented.
func (h *hclBuilder) writeLinef(format string, args ...any) {
	if format != "" {
		h.b.WriteString(strings.Repeat("  ", h.indent))
	}
	fmt.Fprintf(&h.b, format, args...)
	h.b.WriteByte('\n')
}

// hclString returns s as a quoted HCL string that evaluates to exactly s. Go
// quoting does not do: "${" and "%{" would start a template, which can call any
// Terraform function, and HCL has no \x escapes.
func hclString(s string) string {
	return `"` + hclEscape(s) + `"`
}

// hclEscape returns s as the content of a quoted HCL string.
func hclEscape(s string) string {
	var b strings.Builder
	for i, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case (r == '$' || r == '%') && strings.HasPrefix(s[i+1:], "{"):
			b.WriteRune(r)
			b.WriteRune(r)
		case r > 0xFFFF && !unicode.IsPrint(r):
			fmt.Fprintf(&b, `\U%08x`, r)
		case !unicode.IsPrint(r):
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// trimTrailingNewline strips trailing newlines from an example HCL body
// embedded in a docs template. The hclBuilder helpers terminate every line,
// so an untrimmed body leaves a stray blank line before the template's
// closing code fence.
func trimTrailingNewline(s string) string {
	return strings.TrimRight(s, "\n")
}

// generateResourceExampleHCL builds the HCL body for a managed resource example.
func generateResourceExampleHCL(r ir.ResourceIR) string {
	var h hclBuilder
	h.writeLinef(`resource "%s" "example" {`, resourceTypeName(r))
	h.indent++
	writeHCLBody(&h, r.Schema)
	h.indent--
	h.writeLinef("}")
	return h.b.String()
}

// generateDataSourceExampleHCL builds the HCL body for a data source example.
func generateDataSourceExampleHCL(ds ir.DataSourceIR) string {
	var h hclBuilder
	h.writeLinef(`data "%s" "example" {`, dataSourceTypeName(ds))
	h.indent++
	writeHCLBody(&h, ds.Schema)
	h.indent--
	h.writeLinef("}")
	return h.b.String()
}

// generateEphemeralResourceExampleHCL builds the HCL body for an ephemeral resource example.
func generateEphemeralResourceExampleHCL(er ir.EphemeralResourceIR) string {
	var h hclBuilder
	h.writeLinef(`ephemeral "%s" "example" {`, ephemeralResourceTypeName(er))
	h.indent++
	writeHCLBody(&h, er.ConfigSchema)
	h.indent--
	h.writeLinef("}")
	return h.b.String()
}

// generateActionExampleHCL builds the HCL body for an action example.
func generateActionExampleHCL(a ir.ActionIR) string {
	var h hclBuilder
	h.writeLinef(`action "%s" "example" {`, actionExampleTypeName(a))
	h.indent++
	// Terraform 1.14+ wraps an action's configurable arguments in a nested
	// `config` block; only meta-arguments (provider/count/for_each) live at the
	// action block's top level. Emitting the action's attributes directly under
	// the action block produces "Unsupported argument" at validate/plan time,
	// even though GetProviderSchema reports them as required. Standalone
	// actions are invoked with `terraform apply -invoke=action.<type>.<name>`
	// (or a resource lifecycle action_trigger); a plain `terraform apply` does
	// not invoke a standalone action block.
	h.writeLinef("config {")
	h.indent++
	writeHCLBody(&h, a.ConfigSchema)
	h.indent--
	h.writeLinef("}")
	h.indent--
	h.writeLinef("}")
	return h.b.String()
}

// actionExampleTypeName returns the Terraform action type name to use in the
// generated example. It prefers ActionIR.TypeName and falls back to a
// snake_cased action name when TypeName is empty, consistent with the other
// example type-name helpers.
func actionExampleTypeName(a ir.ActionIR) string {
	if t := actionTypeName(a); t != "" {
		return t
	}
	return typeNameFallback(a.Name)
}

// hclRow is a single-line attribute assignment collected while rendering an HCL
// body, so consecutive assignments can be emitted with aligned `=` signs (the
// run-based alignment terraform fmt applies).
type hclRow struct {
	name  string
	value string
}

// hclRows collects single-line attribute assignments and emits them aligned
// when flushed. A multi-line attribute value or a nested block ends a run.
type hclRows struct {
	h    *hclBuilder
	rows []hclRow
}

// flush emits any pending assignments with aligned `=` signs. The longest name
// in the run sets the width; shorter names are padded so the `=` lines up, the
// way terraform fmt aligns a run of single-line `name = value` assignments.
func (r *hclRows) flush() {
	if len(r.rows) == 0 {
		return
	}
	width := 0
	for _, row := range r.rows {
		if len(row.name) > width {
			width = len(row.name)
		}
	}
	for _, row := range r.rows {
		r.h.writeLinef("%-*s = %s", width, row.name, row.value)
	}
	r.rows = r.rows[:0]
}

// add appends a single-line assignment to the pending run.
func (r *hclRows) add(name, value string) {
	r.rows = append(r.rows, hclRow{name, value})
}

// writeHCLBody renders configurable attributes and blocks for an object schema.
// Computed-only attributes are omitted because they are set by the provider.
// Consecutive single-line assignments are emitted with aligned `=` signs; a
// multi-line attribute value or a nested block ends the run, matching
// terraform fmt so the generated example is fmt-clean.
func writeHCLBody(h *hclBuilder, obj ir.ObjectSchemaIR) {
	rows := &hclRows{h: h}
	for _, attr := range obj.Attributes {
		if !includeInExample(attr) {
			continue
		}
		if value, single := writeHCLAttributeValue(attr); single {
			rows.add(attr.Name, value)
			continue
		}
		rows.flush()
		writeHCLAttributeLiteral(h, attr)
	}
	rows.flush()
	for _, block := range obj.Blocks {
		writeHCLBlock(h, block)
	}
}

// includeInExample reports whether an attribute should appear in an HCL example.
// Configurable attributes (required or optional) are included; computed-only
// attributes are omitted because they are set by the provider.
func includeInExample(attr ir.AttributeIR) bool {
	return attr.Required || attr.Optional
}

// writeHCLAttributeValue returns the single-line RHS value for a configurable
// attribute, or (value="", single=false) when the attribute renders as a
// multi-line literal handled by writeHCLAttributeLiteral. Object-like attributes
// map to SingleNestedAttribute in the generated schema, so they must use
// assignment syntax (`name = { ... }`), never block syntax (`name { ... }`),
// which is reserved for real nested blocks (ir.BlockIR).
func writeHCLAttributeValue(attr ir.AttributeIR) (value string, single bool) {
	s := attr.Schema

	// A DynamicAttribute (primitive dynamic, or a collection degraded to dynamic
	// because its element is/nests a dynamic) carries arbitrary JSON. The IR
	// still retains the collection shape for a degraded collection, so render a
	// populated literal from it rather than a bare null: examples are
	// documentation, and a null/empty placeholder reads as broken. (A collection
	// literal on a DynamicAttribute can fail to round-trip at apply, but
	// the example is illustrative, not a guarantee of apply-ability.) A bare
	// primitive dynamic gets a scalar "example" placeholder for both Required and
	// Optional so the example never shows null.
	if schema.IsDynamicAttribute(s) {
		if s.Collection != nil {
			if schema.IsObjectLike(s.Collection.ElementType) {
				return "", false
			}
			return dynamicCollectionExampleValue(s.Collection), true
		}
		return `"example"`, true
	}

	if s.Collection != nil {
		elem := s.Collection.ElementType
		switch s.Collection.Kind {
		case ir.List, ir.Set:
			if schema.IsPrimitiveSchema(elem) {
				// Primitive lists/sets render as compact single-line literals; keeping
				// primitives on one line makes simple examples easier to scan. The
				// element placeholder honors the element's own constraints
				// (e.g. an enum-constrained element validates against
				// listvalidator ValueStringsAre emitted from the same schema).
				return exampleList(s, schemaExampleLiteral), true
			}
			if elem.Collection != nil {
				return typedLiteral(s), true
			}
			if !schema.IsObjectLike(elem) {
				// Unsupported element (for example, a degenerate empty schema):
				// emit a populated placeholder so the example shows a real value
				// rather than an empty literal.
				return dynamicCollectionExampleValue(s.Collection), true
			}
			return "", false
		case ir.Map:
			if elem.Collection != nil {
				return typedLiteral(s), true
			}
			if schema.IsPrimitiveSchema(elem) || schema.IsObjectLike(elem) {
				return "", false
			}
			return dynamicCollectionExampleValue(s.Collection), true
		default:
			return dynamicCollectionExampleValue(s.Collection), true
		}
	}

	// Union types (oneOf/anyOf): a discriminated union renders as a
	// SingleNestedAttribute merging variant fields plus the discriminator, with
	// a DiscriminatorValidator; any other union degrades to a
	// DynamicAttribute and is emitted as a scalar placeholder. This mirrors the
	// resource schema emission order (resource.go) so the example matches the
	// generated schema shape.
	if s.Union != nil {
		if schema.MergedDiscriminatedUnion(s) != nil {
			return "", false
		}
		// A non-discriminated union degrades to a DynamicAttribute; emit a
		// scalar placeholder so the example shows a real value rather than null.
		return `"example"`, true
	}

	if schema.IsObjectLike(s) {
		return "", false
	}

	// The placeholder honors the schema's constraints (enum/const/bounds/
	// length/pattern) so the example satisfies the validators the schema
	// emits; an unconstrained schema keeps the type-only placeholder.
	return schemaExampleLiteral(s), true
}

// writeHCLAttributeLiteral renders a configurable attribute as a multi-line
// literal: a single nested object, a nested collection of objects, or a
// discriminated union object. The caller must flush any pending run first,
// because a multi-line value ends the assignment run.
func writeHCLAttributeLiteral(h *hclBuilder, attr ir.AttributeIR) {
	s := attr.Schema
	if s.Collection != nil {
		writeHCLCollectionLiteral(h, attr)
		return
	}
	if s.Union != nil {
		// Discriminated union (SingleNestedAttribute with a discriminator). The
		// non-discriminated case is a scalar placeholder handled by
		// writeHCLAttributeValue, so the literal path can write it directly.
		writeHCLDiscriminatedUnionAligned(h, attr)
		return
	}
	// Single nested attribute: assignment syntax (SingleNestedAttribute).
	h.writeLinef("%s = {", attr.Name)
	h.indent++
	writeHCLBody(h, schema.ExampleBody(s))
	h.indent--
	h.writeLinef("}")
}

// writeHCLDiscriminatedUnion emits an HCL object literal for a discriminated
// union attribute, which the generator renders as a SingleNestedAttribute
// merging all variant fields plus the discriminator, with a
// DiscriminatorValidator. The discriminator property is set to the first
// sorted variant key so the validator accepts the example/config; the
// remaining configurable merged attributes are rendered by attrWriter. It
// returns false when the union cannot be merged (non-discriminated, or variant
// fields collide), in which case the caller emits a dynamic placeholder
// (the schema degrades to DynamicAttribute). attrWriter is the per-call-site
// attribute renderer (writeHCLAttribute for examples, writeHCLAcceptanceAttribute
// for acceptance configs) so nested attributes follow each call site's rules
// (e.g. the acceptance config's %s placeholder for the varied primitive).
func writeHCLDiscriminatedUnion(h *hclBuilder, attr ir.AttributeIR, attrWriter func(*hclBuilder, ir.AttributeIR)) bool {
	merged := schema.MergedDiscriminatedUnion(attr.Schema)
	if merged == nil {
		return false
	}
	disc := attr.Schema.Union.Discriminator
	discName := transformer.SanitizeAttributeName(disc.PropertyName)
	keys := make([]string, 0, len(disc.Mapping))
	for k := range disc.Mapping {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h.writeLinef("%s = {", attr.Name)
	h.indent++
	// The discriminator is a Required string attribute; it must always be
	// present. When the spec's discriminator declares a mapping, emit the first
	// (sorted) key so the DiscriminatorValidator accepts the value. When the
	// mapping is absent (inline variants, no $ref names to infer from) the
	// validator's allowed-key set is empty and it skips the membership check, so
	// any string satisfies it — emit "example" to satisfy the Required field.
	if len(keys) > 0 {
		h.writeLinef("%s = %s", discName, hclString(keys[0]))
	} else {
		h.writeLinef("%s = %q", discName, "example")
	}
	// Emit the remaining configurable attributes in merged-attribute order,
	// skipping the discriminator (already written) and Computed-only fields.
	for _, a := range merged.Attributes {
		if a.Name == discName || !includeInExample(a) {
			continue
		}
		attrWriter(h, a)
	}
	h.indent--
	h.writeLinef("}")
	return true
}

// writeHCLCollectionLiteral renders a list, set, or map attribute whose value
// is a multi-line literal. List/Set-of-object and Map-of-object attributes map
// to ListNestedAttribute, SetNestedAttribute, and MapNestedAttribute
// respectively in the generated schema, so they must use assignment syntax with
// object/map literals — not repeated block syntax. Only real nested blocks
// (ir.BlockIR) use block syntax. Primitive collections and the empty-literal
// fallback are single-line and handled by writeHCLAttributeValue, so this
// function only sees object-like elements.
func writeHCLCollectionLiteral(h *hclBuilder, attr ir.AttributeIR) {
	s := attr.Schema
	elem := s.Collection.ElementType

	switch s.Collection.Kind {
	case ir.List, ir.Set:
		// Object collections (ListNestedAttribute/SetNestedAttribute) use a
		// list-of-objects assignment literal.
		writeExampleObjects(h, attr, func(element ir.SchemaIR) { writeHCLBody(h, schema.ExampleBody(element)) })
	case ir.Map:
		// Use a domain-relevant placeholder key derived from the attribute name
		// rather than the generic "key" string.
		writeExampleMap(h, attr, naming.SnakeCase(attr.Name), func(key string) {
			if schema.IsPrimitiveSchema(elem) {
				h.writeLinef("%s = %s", key, schemaExampleLiteral(elem))
				return
			}
			h.writeLinef("%s = {", key)
			h.indent++
			writeHCLBody(h, schema.ExampleBody(elem))
			h.indent--
			h.writeLinef("}")
		})
	}
}

// writeHCLDiscriminatedUnionAligned emits an HCL object literal for a
// discriminated union attribute, which the generator renders as a
// SingleNestedAttribute merging all variant fields plus the discriminator, with
// a DiscriminatorValidator. The discriminator property is set to the first
// sorted variant key so the validator accepts the example/config; the remaining
// configurable merged attributes follow with aligned `=` signs so the literal
// body is fmt-clean. It returns false when the union cannot be merged, in which
// case the caller emits a scalar placeholder (writeHCLAttributeValue already
// rules this out for the literal path).
func writeHCLDiscriminatedUnionAligned(h *hclBuilder, attr ir.AttributeIR) bool {
	merged := schema.MergedDiscriminatedUnion(attr.Schema)
	if merged == nil {
		return false
	}
	disc := attr.Schema.Union.Discriminator
	discName := transformer.SanitizeAttributeName(disc.PropertyName)
	keys := make([]string, 0, len(disc.Mapping))
	for k := range disc.Mapping {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	// The discriminator is a Required string attribute; it must always be
	// present. When the spec's discriminator declares a mapping, emit the first
	// (sorted) key so the DiscriminatorValidator accepts the value. When the
	// mapping is absent (inline variants, no $ref names to infer from) the
	// validator's allowed-key set is empty and it skips the membership check, so
	// any string satisfies it — emit "example" to satisfy the Required field.
	discValue := `"example"`
	if len(keys) > 0 {
		discValue = hclString(keys[0])
	}
	h.writeLinef("%s = {", attr.Name)
	h.indent++
	rows := &hclRows{h: h}
	rows.add(discName, discValue)
	for _, a := range merged.Attributes {
		if a.Name == discName || !includeInExample(a) {
			continue
		}
		if value, single := writeHCLAttributeValue(a); single {
			rows.add(a.Name, value)
			continue
		}
		rows.flush()
		writeHCLAttributeLiteral(h, a)
	}
	rows.flush()
	h.indent--
	h.writeLinef("}")
	return true
}

// writeHCLBlock renders a nested block in HCL.
func writeHCLBlock(h *hclBuilder, block ir.BlockIR) {
	h.writeLinef("%s {", block.Name)
	h.indent++
	writeHCLBody(h, block.Schema)
	h.indent--
	h.writeLinef("}")
}

// dynamicCollectionExampleValue returns a populated single-line literal for a
// collection that degraded to a DynamicAttribute. The IR retains the collection
// kind, so the placeholder matches the collection shape (a list/set literal for
// List/Set, a map literal for Map) with a single "example" element.
func dynamicCollectionExampleValue(c *ir.CollectionType) string {
	if c.Kind == ir.Map {
		return `{ "key" = "example" }`
	}
	return `["example"]`
}

// typedLiteral returns an HCL literal for a value that is converted to the type
// of s, such as the element of a collection of collections. Unlike the value of
// a nested attribute, an object has to have all of its attributes.
func typedLiteral(s ir.SchemaIR) string {
	if merged := schema.MergedDiscriminatedUnion(s); merged != nil {
		s = *merged
	}
	switch {
	case s.Collection != nil && s.Collection.Kind == ir.Map:
		return exampleMap(s, typedLiteral(s.Collection.ElementType))
	case s.Collection != nil:
		return exampleList(s, typedLiteral)
	case schema.IsObjectLike(s):
		fields := make([]string, len(s.Attributes))
		for i, attr := range s.Attributes {
			value := "null"
			if s.VariantUnion && i == 0 || !s.VariantUnion && includeInExample(attr) {
				value = typedLiteral(attr.Schema)
			}
			fields[i] = attr.Name + " = " + value
		}
		return "{ " + strings.Join(fields, ", ") + " }"
	}
	return schemaExampleLiteral(s)
}

// exampleMap returns an HCL literal for the map s with copies of value.
func exampleMap(s ir.SchemaIR, value string) string {
	keys := exampleKeys(s, "key")
	if len(keys) == 0 {
		return "{}"
	}
	entries := make([]string, len(keys))
	for i, key := range keys {
		entries[i] = hclString(key) + " = " + value
	}
	return "{ " + strings.Join(entries, ", ") + " }"
}

// maxExampleElements limits the number of elements in examples.
const maxExampleElements = 100

// exampleCount returns the number of elements in an example of a collection that
// has between smallest and largest elements: one, unless that is not allowed.
func exampleCount(smallest, largest *int) int {
	count := 1
	if smallest != nil {
		count = min(max(*smallest, 1), maxExampleElements)
	}
	if largest != nil && *largest < count {
		count = max(*largest, 0)
	}
	return count
}

// exampleElements returns the schemas of the elements in an example of the list
// or set s. Those of a set only allow different values.
func exampleElements(s ir.SchemaIR) []ir.SchemaIR {
	return exampleVariants(s.Collection.ElementType, exampleCount(s.MinItems, s.MaxItems), s.Collection.Kind == ir.Set)
}

// exampleList returns an HCL literal for the list or set s, with elements that
// literal returns.
func exampleList(s ir.SchemaIR, literal func(ir.SchemaIR) string) string {
	elements := exampleElements(s)
	literals := make([]string, len(elements))
	for i, element := range elements {
		literals[i] = literal(element)
	}
	return "[" + strings.Join(literals, ", ") + "]"
}

// writeExampleObjects writes the list or set attr with the objects whose
// attributes body writes.
func writeExampleObjects(h *hclBuilder, attr ir.AttributeIR, body func(element ir.SchemaIR)) {
	elements := exampleElements(attr.Schema)
	if len(elements) == 0 {
		h.writeLinef("%s = []", attr.Name)
		return
	}
	h.writeLinef("%s = [{", attr.Name)
	for i, element := range elements {
		if i > 0 {
			h.writeLinef("}, {")
		}
		h.indent++
		body(element)
		h.indent--
	}
	h.writeLinef("}]")
}

// writeExampleMap writes the map attr, with values that value writes.
func writeExampleMap(h *hclBuilder, attr ir.AttributeIR, name string, value func(key string)) {
	keys := exampleKeys(attr.Schema, name)
	if len(keys) == 0 {
		h.writeLinef("%s = {}", attr.Name)
		return
	}
	h.writeLinef("%s = {", attr.Name)
	h.indent++
	for _, key := range keys {
		value(hclString(key))
	}
	h.indent--
	h.writeLinef("}")
}

// exampleKeys returns the keys in an example of the map s, which have to satisfy
// its constraints. The first one is name if possible.
func exampleKeys(s ir.SchemaIR, name string) []string {
	constraints := ir.SchemaIR{}
	if s.PropertyNames != nil {
		constraints = *s.PropertyNames
	}
	count := exampleCount(s.MinProperties, s.MaxProperties)
	if keys := stringExamples(constraints, name, count); len(keys) > 0 || count == 0 {
		return keys
	}
	return []string{name}
}

// primitiveExampleValue returns a placeholder HCL literal for a primitive type.
// Unrecognized PrimitiveType constants fall back to a string placeholder so that
// example generation does not fail silently; when adding a new PrimitiveType,
// update this switch to return a type-appropriate value.
func primitiveExampleValue(t ir.PrimitiveType) string {
	switch t {
	case ir.TypeString:
		return `"example"`
	case ir.TypeInt:
		return "0"
	case ir.TypeFloat:
		return "1.0"
	case ir.TypeBool:
		return "true"
	case ir.TypeDynamic:
		return `"example"`
	default:
		return `"example"`
	}
}
