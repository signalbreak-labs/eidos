package parser

import (
	"fmt"
	"sort"
	"strings"
)

// objectValidator checks every typed object reachable from the entry document,
// including those in referenced files. Diagnostics are kept per topic and come
// out in document order, so identical input always reports identically.
type objectValidator struct {
	version  Version
	resolver *refResolver

	refs     []Diagnostic
	required []Diagnostic
	keywords []Diagnostic
	types    []Diagnostic

	operationIDs map[string]string
	siblings     map[string]*ignoredSiblings
	siblingOrder []*ignoredSiblings
}

func validateObjects(resolver *refResolver, version Version) []Diagnostic {
	v := &objectValidator{
		version:      version,
		resolver:     resolver,
		operationIDs: make(map[string]string),
		siblings:     make(map[string]*ignoredSiblings),
	}
	walkObjects(resolver, v.visit, v.checkRef)
	diags := v.required
	diags = append(diags, v.refs...)
	diags = append(diags, v.siblingDiagnostics()...)
	diags = append(diags, v.keywords...)
	return append(diags, v.types...)
}

// report builds a diagnostic for the value at pos.
func report(severity Severity, summary, detail string, loc SourceLocation, pos *objectPos) Diagnostic {
	loc.Path = pos.pointer()
	return Diagnostic{Severity: severity, Summary: summary, Detail: detail, SourceLocation: &loc}
}

// where names the part of the document pos lies in: the operation or path it
// belongs to, or its JSON Pointer elsewhere.
func where(pos *objectPos) string {
	tokens := pos.tokens()
	if len(tokens) >= 2 && (tokens[0] == "paths" || tokens[0] == "webhooks") {
		name := tokens[1]
		if tokens[0] == "webhooks" {
			name = "webhook " + name
		}
		if len(tokens) >= 3 && isHTTPMethod(tokens[2]) {
			return strings.ToUpper(tokens[2]) + " " + name
		}
		return name
	}
	return pos.pointer()
}

func (v *objectValidator) visit(o objectVisit) {
	m, ok := o.node.(*MapNode)
	if !ok {
		return
	}
	v.checkMisplacedRef(m, o)
	if o.named {
		return
	}
	v.checkKeywords(m, o)
	isRef := referenceValue(o) != nil
	switch o.typ {
	case "operation":
		v.checkOperation(m, o)
	case "pathItem":
		v.checkPathTemplate(m, o)
	case "responses":
		v.checkResponseCodes(m, o)
	case "response":
		if !isRef {
			v.checkResponse(m, o)
		}
	case "parameter":
		if !isRef {
			v.checkParameter(m, o)
		}
	}
	if o.typ == "schema" || (v.version == Version2_0 && legacyTypedObjects[o.typ]) {
		first := len(v.types)
		checkSchemaTypeEntry(m, v.version, &v.types)
		for i := range v.types[first:] {
			v.types[first+i].SourceLocation.Path = o.pos.child("type").pointer()
		}
	}
}

// legacyTypedObjects carry "type" directly in Swagger 2.0.
var legacyTypedObjects = map[string]bool{"items": true, "parameter": true, "header": true}

// stringField returns the string value of a key, or "" when it is absent or
// not a string.
func stringField(m *MapNode, key string) string {
	if e := mapEntry(m, key); e != nil {
		s, _ := asString(e.Value)
		return s
	}
	return ""
}

// hasField reports whether a key is present with a non-null value.
func hasField(m *MapNode, key string) bool {
	e := mapEntry(m, key)
	if e == nil {
		return false
	}
	s, isScalar := e.Value.(*ScalarNode)
	return e.Value != nil && (!isScalar || s.Value != nil)
}

func (v *objectValidator) checkParameter(m *MapNode, o objectVisit) {
	missing := func(format string, args ...any) {
		v.required = append(v.required, report(SeverityError, "Missing required field", fmt.Sprintf(format, args...), nodeLoc(m), o.pos))
	}
	name, in := stringField(m, "name"), stringField(m, "in")
	if name == "" {
		missing("Parameter in %s is missing the required 'name' field.", where(o.pos))
	}
	if in == "" {
		missing("Parameter %q in %s is missing the required 'in' field.", name, where(o.pos))
		return
	}
	locations := []string{"query", "header", "path", "cookie"}
	if v.version == Version2_0 {
		locations = []string{"query", "header", "path", "formData", "body"}
	}
	valid := false
	for _, location := range locations {
		valid = valid || in == location
	}
	if !valid {
		v.required = append(v.required, report(SeverityError, "Invalid parameter location",
			fmt.Sprintf("Parameter %q in %s has in: %q, which is not one of %s.", name, where(o.pos), in, strings.Join(locations, ", ")),
			nodeLoc(m), o.pos))
	}
	if in != "path" {
		return
	}
	isRequired := false
	if e := mapEntry(m, "required"); e != nil {
		isRequired, _ = nodeBool(e.Value)
	}
	if !isRequired {
		v.required = append(v.required, report(SeverityWarning, "Missing required field",
			fmt.Sprintf("Path parameter %q in %s must set required: true. A path parameter is always required, so it is treated as if it did.", name, where(o.pos)),
			nodeLoc(m), o.pos))
	}
}

// checkResponse reports a missing description. An empty one is valid, and
// generation does not depend on it either way.
func (v *objectValidator) checkResponse(m *MapNode, o objectVisit) {
	if hasField(m, "description") {
		return
	}
	name := ""
	if o.pos != nil {
		name = o.pos.token
	}
	v.required = append(v.required, report(SeverityWarning, "Missing required field",
		fmt.Sprintf("Response %q in %s is missing the required 'description' field.", name, where(o.pos)),
		nodeLoc(m), o.pos))
}

func (v *objectValidator) checkOperation(m *MapNode, o objectVisit) {
	// OpenAPI 3.1 made responses optional. Without it the operation simply has
	// no modeled response, which is what 3.1 says it means.
	if v.version != Version3_1 {
		if responses, ok := findEntryValue(m, "responses").(*MapNode); !ok || len(responses.Entries) == 0 {
			v.required = append(v.required, report(SeverityWarning, "Missing required field",
				fmt.Sprintf("Operation %s is missing the required 'responses' object. It is treated as having no response body.", where(o.pos)),
				nodeLoc(m), o.pos))
		}
	}

	id := stringField(m, "operationId")
	if id == "" {
		return
	}
	first, duplicate := v.operationIDs[id]
	if !duplicate {
		v.operationIDs[id] = where(o.pos)
		return
	}
	v.required = append(v.required, report(SeverityWarning, "Duplicate operationId",
		fmt.Sprintf("operationId %q is used by both %s and %s. Every operation needs its own: generated names and generator.yaml rules identify operations by it.", id, first, where(o.pos)),
		nodeLoc(m), o.pos))
}

func (v *objectValidator) checkResponseCodes(m *MapNode, o objectVisit) {
	for _, e := range m.Entries {
		code := keyString(e.Key)
		if e.Key == nil || code == "default" || isExtensionKey(code) || code == "$ref" || isStatusCode(code) {
			continue
		}
		v.required = append(v.required, report(SeverityWarning, "Invalid response code",
			fmt.Sprintf("%q in %s is not an HTTP status code, a range such as 2XX, or \"default\"; this response is ignored.", code, where(o.pos)),
			e.Key.SourceLocation, o.pos.child(code)))
	}
}

// isStatusCode reports whether code is an HTTP status code or a range (2XX).
func isStatusCode(code string) bool {
	if len(code) != 3 || code[0] < '1' || code[0] > '5' {
		return false
	}
	return strings.EqualFold(code[1:], "XX") || strings.Trim(code[1:], "0123456789") == ""
}

// checkPathTemplate compares the {placeholders} of a path with the path
// parameters each of its operations can use.
func (v *objectValidator) checkPathTemplate(m *MapNode, o objectVisit) {
	if o.pos == nil || o.pos.parent == nil || o.pos.parent.parent != nil || o.pos.parent.token != "paths" {
		return
	}
	placeholders := pathPlaceholders(o.pos.token)
	items := v.resolver.followNode(m, "pathItem")
	shared := make(map[string]bool)
	for _, item := range items {
		v.collectPathParameters(item, shared)
	}
	checked := make(map[string]bool)
	for _, item := range items {
		for _, e := range item.Entries {
			method := keyString(e.Key)
			op, ok := e.Value.(*MapNode)
			if !ok || !isHTTPMethod(method) || checked[method] {
				continue
			}
			checked[method] = true
			declared := make(map[string]bool, len(shared))
			v.collectPathParameters(op, declared)
			operation := strings.ToUpper(method) + " " + o.pos.token
			for _, name := range placeholders {
				if !declared[name] && !shared[name] {
					v.required = append(v.required, report(SeverityWarning, "Undeclared path parameter",
						fmt.Sprintf("%s has the placeholder {%s} but no path parameter declares it. Unless a schema attribute of that name supplies the value, the operation is not wired to the API.", operation, name),
						nodeLoc(op), o.pos.child(method)))
				}
			}
			for _, name := range placeholders {
				delete(declared, name)
			}
			for _, name := range sortedNames(declared) {
				v.required = append(v.required, report(SeverityWarning, "Unused path parameter",
					fmt.Sprintf("%s declares the path parameter %q, but its path has no {%s} placeholder, so the value cannot be sent.", operation, name, name),
					nodeLoc(op), o.pos.child(method)))
			}
		}
	}
}

func sortedNames(set map[string]bool) []string {
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// collectPathParameters adds the names of the path parameters in the
// "parameters" list of a path item or operation to names.
func (v *objectValidator) collectPathParameters(m *MapNode, names map[string]bool) {
	params, ok := findEntryValue(m, "parameters").(*SequenceNode)
	if !ok {
		return
	}
	for _, item := range params.Items {
		chain := v.resolver.followNode(item, "parameter")
		if len(chain) == 0 {
			continue
		}
		if p := chain[len(chain)-1]; stringField(p, "in") == "path" {
			names[stringField(p, "name")] = true
		}
	}
}

// followNode returns n and the objects its $ref chain leads to, in order. It
// stops at a reference that does not resolve or leads back into the chain.
func (r *refResolver) followNode(n Node, typ string) []*MapNode {
	var chain []*MapNode
	seen := make(map[Node]bool)
	for {
		m, ok := n.(*MapNode)
		if !ok || seen[m] {
			return chain
		}
		seen[m] = true
		chain = append(chain, m)
		value := referenceValue(objectVisit{node: m, typ: typ})
		ref, isString := referenceString(value)
		if value == nil || !isString {
			return chain
		}
		target, _ := r.resolve(ref, nodeLoc(value))
		if !target.accepts(typ) {
			return chain
		}
		n = target.node
	}
}

// pathPlaceholders returns the names of the {placeholders} in a path template.
func pathPlaceholders(path string) []string {
	var names []string
	for {
		_, rest, found := strings.Cut(path, "{")
		if !found {
			return names
		}
		name, tail, closed := strings.Cut(rest, "}")
		if !closed {
			return names
		}
		names = append(names, name)
		path = tail
	}
}

// checkMisplacedRef reports a $ref where OpenAPI does not allow a reference.
// Nothing resolves it, so the content it stands for would be missing. In a map
// of named entries only a string value is a mistake: an object there is an
// entry whose name happens to be "$ref".
func (v *objectValidator) checkMisplacedRef(m *MapNode, o objectVisit) {
	e := mapEntry(m, "$ref")
	if e == nil || (!o.named && referenceableObjects[o.typ]) {
		return
	}
	ref, isString := referenceString(e.Value)
	if !isString {
		return
	}
	v.refs = append(v.refs, report(SeverityError, "Misplaced $ref",
		fmt.Sprintf("$ref %q is not followed: OpenAPI does not allow a reference in place of this object. Reference the objects inside it instead.", ref),
		nodeLoc(e.Value), o.pos))
}

func (v *objectValidator) checkRef(r objectRef) {
	loc := nodeLoc(r.value)
	if _, isString := referenceString(r.value); !isString {
		// A non-string $ref (e.g. `$ref: 123` or `$ref: {…}`) is invalid and
		// must not pass silently.
		v.refs = append(v.refs, report(SeverityError, "Invalid $ref",
			"$ref must be a string containing a JSON Pointer reference.", loc, r.holder.pos))
		return
	}
	for _, d := range r.diags {
		v.refs = append(v.refs, report(d.Severity, d.Summary, d.Detail, loc, r.holder.pos))
	}
	if r.target.node == nil {
		return
	}
	if !r.target.accepts(r.holder.typ) {
		v.refs = append(v.refs, report(SeverityError, "Wrong $ref target",
			fmt.Sprintf("$ref %q is used as a %s, but it points to %s.", r.ref, objectTypeName(r.holder.typ), describeTarget(r.target)),
			loc, r.holder.pos))
		return
	}
	if problem := unusableTarget(r); problem != nil {
		v.refs = append(v.refs, report(problem.Severity, problem.Summary, problem.Detail, loc, r.holder.pos))
	}
	v.recordSiblings(r)
}

// objectTypeName spells an object type the way the OpenAPI specification does.
func objectTypeName(typ string) string {
	switch typ {
	case "requestBody":
		return "request body"
	case "pathItem":
		return "path item"
	case "mediaType":
		return "media type"
	case "securityScheme":
		return "security scheme"
	case "root":
		return "whole document"
	}
	return typ
}

func describeTarget(t refTarget) string {
	switch {
	case t.typ == "root":
		return "the whole document"
	case t.named:
		return fmt.Sprintf("a map of %s objects", objectTypeName(t.typ))
	}
	return withArticle(objectTypeName(t.typ))
}

// unusableTarget reports a target whose value cannot be what the reference
// needs. Boolean schemas are valid in 3.1 and an empty (null) schema is at
// worst untyped, so neither blocks generation.
func unusableTarget(r objectRef) *Diagnostic {
	if _, ok := r.target.node.(*MapNode); ok {
		return nil
	}
	if scalar, ok := r.target.node.(*ScalarNode); ok && r.holder.typ == "schema" {
		_, isBool := scalar.Value.(bool)
		if isBool || referenceValue(objectVisit{node: scalar, typ: "schema"}) != nil {
			return nil
		}
		if scalar.Value == nil {
			return &Diagnostic{Severity: SeverityWarning, Summary: "Empty $ref target",
				Detail: fmt.Sprintf("$ref %q points to an empty value, so the schema has no type.", r.ref)}
		}
	}
	return &Diagnostic{Severity: SeverityError, Summary: "Wrong $ref target",
		Detail: fmt.Sprintf("$ref %q must point to an object, but it points to %s.", r.ref, describeKind(r.target.node))}
}

// ignoredSiblings groups the references that carry the same set of keywords
// next to their $ref which have no effect.
type ignoredSiblings struct {
	typ      string
	keywords string
	count    int
	first    Diagnostic
}

// inertSiblings are keywords whose loss next to a $ref does not change the
// generated provider. A description next to a schema $ref is in fact used, as
// a fallback for a target without one.
var inertSiblings = map[string]bool{
	"$ref": true, "description": true, "summary": true, "title": true,
	"example": true, "examples": true, "externalDocs": true, "$comment": true,
}

// appliesRefSiblings reports whether the version gives keywords next to an
// object's $ref a meaning. OpenAPI 3.1 schemas are JSON Schema 2020-12, where
// $ref is one keyword among others; a path item's $ref may always be combined
// with the item's own fields.
func appliesRefSiblings(version Version, typ string) bool {
	return typ == "pathItem" || (typ == "schema" && version == Version3_1)
}

func (v *objectValidator) recordSiblings(r objectRef) {
	m, ok := r.holder.node.(*MapNode)
	if !ok || appliesRefSiblings(v.version, r.holder.typ) {
		return
	}
	var ignored []string
	for _, e := range m.Entries {
		key := keyString(e.Key)
		if key == "" || inertSiblings[key] || (isExtensionKey(key) && !strings.HasPrefix(key, "x-terraform-")) {
			continue
		}
		ignored = append(ignored, key)
	}
	if len(ignored) == 0 {
		return
	}
	sort.Strings(ignored)
	keywords := strings.Join(ignored, ", ")
	group := v.siblings[r.holder.typ+"\x00"+keywords]
	if group == nil {
		group = &ignoredSiblings{typ: r.holder.typ, keywords: keywords, first: report(SeverityWarning, "", "", nodeLoc(m), r.holder.pos)}
		v.siblings[r.holder.typ+"\x00"+keywords] = group
		v.siblingOrder = append(v.siblingOrder, group)
	}
	group.count++
}

func (v *objectValidator) siblingDiagnostics() []Diagnostic {
	diags := make([]Diagnostic, 0, len(v.siblingOrder))
	for _, group := range v.siblingOrder {
		d := group.first
		d.Summary = "Keywords next to $ref are ignored"
		d.Detail = fmt.Sprintf("OpenAPI %s ignores keywords next to the $ref of a %s. %d reference(s) declare %s there without effect, the first one at %s.",
			v.version, objectTypeName(group.typ), group.count, group.keywords, d.SourceLocation.Path)
		if group.typ == "schema" {
			d.Detail += " To combine them with the referenced schema, put the $ref in an allOf list next to them."
		}
		diags = append(diags, d)
	}
	return diags
}

// checkKeywords reports keys that are not recognized for the object's type.
func (v *objectValidator) checkKeywords(m *MapNode, o objectVisit) {
	set, ok := knownKeys[v.version][o.typ]
	if !ok || len(set.allowed) == 0 {
		return
	}
	for _, e := range m.Entries {
		key := keyString(e.Key)
		// checkRef and checkMisplacedRef deal with $ref.
		if key == "" || key == "$ref" || set.allowed[key] || isExtensionKey(key) {
			continue
		}
		// Info, not Warning: the keyword is inert — the parser ignores it and
		// generation proceeds — so the diagnostic can only restate that the
		// spec carries a vendor extension eidos does not interpret. That
		// restatement fires once per keyword occurrence (1,121 on
		// gigavuecore: `readonly` ×614, `since` ×461, …) and at Warning
		// volume it drowned out the actionable diagnostics. Info
		// keeps it visible for the rare genuine typo without the noise.
		v.keywords = append(v.keywords, report(SeverityInfo, "Unsupported keyword",
			fmt.Sprintf("%s does not support %q.", set.name, key), e.Key.SourceLocation, o.pos.child(key)))
	}
}
