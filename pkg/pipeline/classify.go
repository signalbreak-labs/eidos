package pipeline

import (
	"fmt"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/parser"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// operationKind is the kind of construct that an operation outside of a managed
// resource becomes.
type operationKind string

const (
	kindDataSource   operationKind = "data source"
	kindAction       operationKind = "action"
	kindEphemeral    operationKind = "ephemeral resource"
	kindListResource operationKind = "list resource"
	kindFunction     operationKind = "function"
)

// constructMarkers are the operation extensions that choose the kind of
// construct, in order of precedence.
var constructMarkers = []struct {
	key  string
	kind operationKind
}{
	{"x-terraform-action", kindAction},
	{"x-terraform-ephemeral", kindEphemeral},
	{"x-terraform-list", kindListResource},
	{"x-terraform-function", kindFunction},
}

var (
	// functionWords name endpoints that compute their result from their input.
	functionWords = []string{"search", "compute", "calculate", "convert", "lookup", "query"}
	// ephemeralWords name things that expire.
	ephemeralWords = []string{"credential", "token", "session", "lease", "ticket"}
)

// classify returns the kinds of construct to generate from an operation that no
// managed resource uses. In order of precedence, they are what generator.yaml
// asks for, what the spec's extensions ask for, and what the operation looks
// like. Only the last step uses words of the path, and it says so, because
// words are a weak sign.
func (inf *inference) classify(key operationKey, op *parser.Operation) []operationKind {
	requested := inf.requested[key]
	// A list resource only works together with a managed resource, so it is
	// generated in addition.
	if slices.Equal(requested, []operationKind{kindListResource}) {
		kinds := inf.infer(key, op)
		if !slices.Contains(kinds, kindListResource) {
			kinds = append(kinds, kindListResource)
		}
		return kinds
	}
	if len(requested) > 0 {
		return requested
	}
	return inf.infer(key, op)
}

// infer is classify without generator.yaml.
func (inf *inference) infer(key operationKey, op *parser.Operation) []operationKind {
	if marked := markedKinds(op); len(marked) > 0 {
		return marked[:1]
	}
	switch {
	case inf.lists[key] != nil:
		// A collection that can be listed and read by instance is additionally
		// promoted to a list resource. The data source is kept.
		return []operationKind{kindDataSource, kindListResource}
	case key.method == "GET" && slices.Contains(functionWords, strings.ToLower(lastPathSegment(key.path))):
		inf.report(diagnostics.Info, key, fmt.Sprintf("%s is generated as a function", key), fmt.Sprintf(
			"Its path ends in %q. Provider functions cannot call the API, so its body has to be written by hand. "+
				"For a data source that calls the API, name the operation in datasource_overrides (operation: %q).",
			lastPathSegment(key.path), overrideRef(key, op)))
		return []operationKind{kindFunction}
	case key.method == "GET":
		return []operationKind{kindDataSource}
	case key.method == "POST":
		if word, ok := inf.opensEphemeral(key); ok {
			inf.report(diagnostics.Info, key, fmt.Sprintf("%s is generated as an ephemeral resource", key), fmt.Sprintf(
				"Its path has the word %q, what it returns is secret or expires, and nothing reads it back. "+
					"Terraform sends this request in every plan and apply. For an action, which is only sent when it is invoked, "+
					"name the operation in action_overrides (operation: %q).",
				word, overrideRef(key, op)))
			return []operationKind{kindEphemeral}
		}
	}
	// A write that no complete group uses cannot become a resource: a resource
	// without a Read or Delete could not be refreshed or destroyed.
	return []operationKind{kindAction}
}

// overrideRef returns how generator.yaml can name an operation.
func overrideRef(key operationKey, op *parser.Operation) string {
	if op != nil && strings.TrimSpace(op.OperationID) != "" {
		return op.OperationID
	}
	return key.String()
}

// opensEphemeral reports whether a POST returns something that only exists
// until it expires, such as a session or a token, and returns the word that
// says so. Terraform repeats the request in every plan, so for anything else
// that would create objects nobody keeps track of. Besides the word, which has
// to be the last one of a whole path segment that no parameter follows, the
// response has to hold a secret or an expiry, or there has to be an operation
// that renews or closes it, and no operation may read the object back.
func (inf *inference) opensEphemeral(key operationKey) (string, bool) {
	if transformer.IsLifecycleSubpath(key.path) {
		return "", false
	}
	segments := strings.Split(strings.Trim(transformer.PathShape(key.path), "/"), "/")
	at, word := -1, ""
	for i := len(segments) - 1; i >= 0 && segments[i] != "{}"; i-- {
		if w := lastWord(segments[i]); slices.Contains(ephemeralWords, w) {
			at, word = i, segments[i]
			break
		}
	}
	if at < 0 || inf.readable["/"+strings.Join(segments[:at+1], "/")] || inf.readable["/"+strings.Join(segments, "/")] {
		return "", false
	}
	response := inf.index.operation(key).ResponseSchema
	if response != nil && transformer.HasSecretOrExpiry(response) {
		return word, true
	}
	for _, sibling := range ephemeralLifecycle {
		if lookupTransformerOp(inf.index.pathOps, key.path+sibling.suffix, sibling.method) != nil {
			return word, true
		}
	}
	return "", false
}

// lastWord returns the last word of a path segment in the singular.
func lastWord(segment string) string {
	name := transformer.SingularName(segment)
	return name[strings.LastIndexByte(name, '_')+1:]
}

// lastPathSegment returns the final slash-delimited segment of path, with any
// trailing slash removed. It returns "" for the root path.
func lastPathSegment(path string) string {
	path = strings.TrimSuffix(path, "/")
	return path[strings.LastIndex(path, "/")+1:]
}

// markedKinds returns the kinds of construct that the operation's extensions
// ask for. The first one counts.
func markedKinds(op *parser.Operation) []operationKind {
	if op == nil {
		return nil
	}
	return kindsOfExtensions(op.Extensions)
}

func kindsOfExtensions(extensions map[string]any) []operationKind {
	var kinds []operationKind
	for _, marker := range constructMarkers {
		if set, _ := extensionBool(extensions[marker.key]); set {
			kinds = append(kinds, marker.kind)
		}
	}
	return kinds
}

// extensionBool returns the value of an extension that is true or false. JSON
// and YAML specs may write it as a string. ok is false for any other value.
func extensionBool(v any) (value, ok bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	case string:
		return strings.EqualFold(x, "true"), strings.EqualFold(x, "true") || strings.EqualFold(x, "false")
	}
	return false, false
}

// checkExtensions reports the construct markers that cannot have an effect: a
// value that is neither true nor false, a second marker on the same operation,
// a marker on the path item, and a key that only resembles a marker.
func checkExtensions(spec *parser.Spec, diags *diagnostics.Diagnostics) {
	schemas := &schemaExtensions{
		spec: spec, diags: diags,
		seen: make(map[*parser.Schema]bool), reported: make(map[parser.SourceLocation]bool),
	}
	keys := make([]string, 0, len(constructMarkers))
	for _, marker := range constructMarkers {
		keys = append(keys, marker.key)
	}
	for _, path := range SortedKeys(spec.Paths) {
		pi := spec.Paths[path]
		if pi == nil {
			continue
		}
		for _, name := range SortedKeys(pi.Extensions) {
			if marker, ok := resembles(name, keys); ok {
				warnExtension(diags, pi.SourceLocation, name, "the path "+path, fmt.Sprintf("Set %s on the operations it applies to.", marker))
			}
		}
		for _, method := range operationMethods {
			op := parserOp(spec, path, method)
			if op == nil {
				continue
			}
			where := method + " " + path
			checkMarkers(diags, op.Extensions, keys, op.SourceLocation, where)
			schemas.checkOperation(op, where)
			if kinds := markedKinds(op); len(kinds) > 1 {
				d := diagnostics.Diagnostic{
					Severity: diagnostics.Warning,
					Summary:  "several x-terraform-* extensions on " + where,
					Detail:   fmt.Sprintf("They ask for different constructs. Only the first one counts, so it becomes this: %s.", kinds[0]),
				}
				if !op.SourceLocation.IsEmpty() {
					d.SourceLocation = &op.SourceLocation
				}
				*diags = append(*diags, d)
			}
		}
	}
}

// forceNewMarker is the property extension that makes a change of the property
// replace the resource.
const forceNewMarker = "x-terraform-force-new"

// schemaExtensions reports the force-new markers without an effect in the
// schemas of operations.
type schemaExtensions struct {
	spec  *parser.Spec
	diags *diagnostics.Diagnostics
	seen  map[*parser.Schema]bool
	// reported holds the places of markers that are not on a property. Several
	// operations can share them.
	reported map[parser.SourceLocation]bool
}

func (c *schemaExtensions) checkOperation(op *parser.Operation, where string) {
	for _, p := range op.Parameters {
		c.checkNoProperty(p.Extensions, p.SourceLocation, fmt.Sprintf("the parameter %q of %s", p.Name, where))
	}
	if op.RequestBody != nil {
		c.checkContent(op.RequestBody.Content, "the request body of "+where)
	}
	for _, code := range SortedKeys(op.Responses) {
		if resp := op.Responses[code]; resp != nil && strings.HasPrefix(code, "2") {
			c.checkContent(resp.Content, "the response of "+where)
		}
	}
}

func (c *schemaExtensions) checkContent(content map[string]*parser.MediaType, where string) {
	for _, mediaType := range SortedKeys(content) {
		mt := content[mediaType]
		if mt == nil {
			continue
		}
		if schema := c.resolve(mt.Schema); schema != nil {
			c.checkNoProperty(schema.Extensions, schema.SourceLocation, "the schema of "+where)
			c.checkProperties(schema, "")
		}
	}
}

// resolve returns the schema that a reference stands for. References that
// cannot be resolved are reported when the schemas are converted.
func (c *schemaExtensions) resolve(schema *parser.Schema) *parser.Schema {
	if schema == nil || schema.Ref == "" {
		return schema
	}
	resolved, _ := c.spec.ResolveSchemaReference(schema)
	return resolved
}

// checkNoProperty reports a marker on something that is not a property.
func (c *schemaExtensions) checkNoProperty(extensions map[string]any, loc parser.SourceLocation, where string) {
	for _, name := range SortedKeys(extensions) {
		if isForceNew(name) && (loc.IsEmpty() || !c.reported[loc]) {
			c.reported[loc] = true
			warnExtension(c.diags, loc, name, where, fmt.Sprintf("Set %s on the properties it applies to.", forceNewMarker))
		}
	}
}

// checkProperties checks the properties of a schema, at every depth. path names
// the property that the schema belongs to.
func (c *schemaExtensions) checkProperties(schema *parser.Schema, path string) {
	schema = c.resolve(schema)
	if schema == nil || c.seen[schema] {
		return
	}
	c.seen[schema] = true
	if path != "" {
		c.checkProperty(schema, path)
	}
	for _, name := range SortedKeys(schema.Properties) {
		c.checkProperties(schema.Properties[name], strings.TrimPrefix(path+"."+name, "."))
	}
	if items, ok := schema.Items.(*parser.Schema); ok {
		c.checkProperties(items, path)
	}
	if values, ok := schema.AdditionalProperties.(*parser.Schema); ok {
		c.checkProperties(values, path)
	}
	for _, members := range [][]*parser.Schema{schema.AllOf, schema.OneOf, schema.AnyOf} {
		for _, member := range members {
			c.checkProperties(member, path)
		}
	}
}

func (c *schemaExtensions) checkProperty(schema *parser.Schema, path string) {
	for _, name := range SortedKeys(schema.Extensions) {
		if !isForceNew(name) {
			continue
		}
		where := fmt.Sprintf("the property %q", path)
		if name != forceNewMarker {
			warnExtension(c.diags, schema.SourceLocation, name, where, fmt.Sprintf("Did you mean %q?", forceNewMarker))
		} else if _, ok := extensionBool(schema.Extensions[name]); !ok {
			warnExtension(c.diags, schema.SourceLocation, name, where,
				fmt.Sprintf("Its value is %v; it has to be true or false.", schema.Extensions[name]))
		}
	}
}

// isForceNew reports whether an extension is the force-new marker or probably
// should be.
func isForceNew(name string) bool {
	_, ok := resembles(name, []string{forceNewMarker, "x-force-new"})
	return ok
}

// checkMarkers reports extensions that are one of the true-or-false keys but
// have another value, or only resemble one.
func checkMarkers(diags *diagnostics.Diagnostics, extensions map[string]any, keys []string, loc parser.SourceLocation, where string) {
	for _, name := range SortedKeys(extensions) {
		marker, ok := resembles(name, keys)
		if !ok {
			continue
		}
		if name != marker {
			warnExtension(diags, loc, name, where, fmt.Sprintf("Did you mean %q?", marker))
		} else if _, ok := extensionBool(extensions[name]); !ok {
			warnExtension(diags, loc, name, where, fmt.Sprintf("Its value is %v; it has to be true or false.", extensions[name]))
		}
	}
}

func warnExtension(diags *diagnostics.Diagnostics, loc parser.SourceLocation, name, where, detail string) {
	d := diagnostics.Diagnostic{
		Severity: diagnostics.Warning,
		Summary:  fmt.Sprintf("%s on %s has no effect", name, where),
		Detail:   detail,
	}
	if !loc.IsEmpty() {
		d.SourceLocation = &loc
	}
	*diags = append(*diags, d)
}

// resembles returns the key that name is, or probably should be: one that only
// differs in case, separators, a plural "s", or "tf" for "terraform".
func resembles(name string, keys []string) (string, bool) {
	simplify := func(s string) string {
		s = strings.TrimSuffix(strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(s)), "s")
		if rest, ok := strings.CutPrefix(s, "xtf"); ok {
			return "xterraform" + rest
		}
		return s
	}
	for _, key := range keys {
		if simplify(name) == simplify(key) {
			return key, true
		}
	}
	return "", false
}
