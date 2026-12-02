package parser

import (
	"strconv"
	"strings"
)

// Every pass over the raw document that needs to know what a mapping means —
// reference resolution, validation, cycle detection — shares the object-type
// model in this file. A key named "$ref" is a reference only where a Reference
// Object (or schema) is allowed; under "properties" it is a property name, and
// inside an example, default, enum or x-* extension it is literal data.

// patternedObjects lists objects whose own keys are patterns (URL paths, status
// codes, callback expressions) rather than fixed field names. Unlike a plain
// named map, they allow specification extensions, so an x-* key in one of them
// is never an entry.
var patternedObjects = map[string]string{
	"paths":     "pathItem",
	"responses": "response",
	"callback":  "pathItem",
}

// referenceableObjects lists the object types that may be replaced by a
// Reference Object ("$ref").
var referenceableObjects = map[string]bool{
	"schema": true, "items": true, "response": true, "parameter": true,
	"example": true, "requestBody": true, "header": true,
	"securityScheme": true, "link": true, "callback": true, "pathItem": true,
}

// isExtensionKey reports whether key is a specification extension.
func isExtensionKey(key string) bool {
	return strings.HasPrefix(strings.ToLower(key), "x-")
}

// childState returns the object type and named-map flag for a child value. The
// parent may itself be a named map, in which case every key is a name and the
// child value is an object of the parent's element type. An empty type means
// the child is literal data or an object this parser does not model.
func childState(parent string, parentNamed bool, key string) (string, bool) {
	if parentNamed {
		return parent, false
	}
	if elem, ok := patternedObjects[parent]; ok {
		if isExtensionKey(key) || key == "$ref" {
			return "", false
		}
		return elem, false
	}
	return childDesc(parent, key)
}

// childDescTable maps "parent|key" to the child object type and whether the child
// value is a named map. It is built once from the static parent/child rules below.
var childDescTable = buildChildDescTable()

func buildChildDescTable() map[string]childDescEntry {
	t := make(map[string]childDescEntry)
	add := func(parent, key, typ string, named bool) {
		t[parent+"|"+key] = childDescEntry{typ: typ, named: named}
	}
	add("root", "info", "info", false)
	add("root", "servers", "servers", false)
	add("root", "paths", "paths", false)
	add("root", "webhooks", "pathItem", true)
	add("root", "components", "components", false)
	add("root", "security", "security", false)
	add("root", "tags", "tags", false)
	add("root", "externalDocs", "externalDocs", false)
	add("root", "definitions", "schema", true)
	add("root", "parameters", "parameter", true)
	add("root", "responses", "response", true)
	add("root", "securityDefinitions", "securityScheme", true)
	add("info", "contact", "contact", false)
	add("info", "license", "license", false)
	add("server", "variables", "serverVariable", true)
	add("pathItem", "parameters", "parameters", false)
	add("pathItem", "servers", "servers", false)
	add("requestBody", "content", "mediaType", true)
	add("encoding", "headers", "header", true)
	add("securityScheme", "flows", "oauthFlows", false)
	add("tag", "externalDocs", "externalDocs", false)
	add("link", "server", "server", false)
	for _, method := range []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"} {
		add("pathItem", method, "operation", false)
	}
	for _, key := range []string{"parameters", "security", "servers"} {
		add("operation", key, key, false)
	}
	add("operation", "requestBody", "requestBody", false)
	add("operation", "responses", "responses", false)
	add("operation", "callbacks", "callback", true)
	add("operation", "externalDocs", "externalDocs", false)
	for _, parent := range []string{"parameter", "header"} {
		add(parent, "schema", "schema", false)
		add(parent, "items", "items", false)
		add(parent, "content", "mediaType", true)
		add(parent, "examples", "example", true)
	}
	add("items", "items", "items", false)
	add("mediaType", "schema", "schema", false)
	add("mediaType", "examples", "example", true)
	add("mediaType", "encoding", "encoding", true)
	add("response", "schema", "schema", false)
	add("response", "headers", "header", true)
	add("response", "content", "mediaType", true)
	add("response", "links", "link", true)
	add("components", "schemas", "schema", true)
	add("components", "responses", "response", true)
	add("components", "parameters", "parameter", true)
	add("components", "examples", "example", true)
	add("components", "requestBodies", "requestBody", true)
	add("components", "headers", "header", true)
	add("components", "securitySchemes", "securityScheme", true)
	add("components", "links", "link", true)
	add("components", "callbacks", "callback", true)
	add("components", "pathItems", "pathItem", true)
	for _, key := range []string{"allOf", "oneOf", "anyOf", "prefixItems"} {
		add("schema", key, key, false)
	}
	for _, key := range []string{
		"items", "not", "contains", "propertyNames", "unevaluatedProperties", "additionalProperties",
		// JSON Schema 2020-12 (OpenAPI 3.1) schema-valued keywords.
		"if", "then", "else", "unevaluatedItems", "contentSchema",
	} {
		add("schema", key, "schema", false)
	}
	for _, key := range []string{"properties", "patternProperties", "dependentSchemas", "$defs"} {
		add("schema", key, "schema", true)
	}
	add("schema", "discriminator", "discriminator", false)
	add("schema", "xml", "xml", false)
	add("schema", "externalDocs", "externalDocs", false)
	for _, key := range []string{"implicit", "password", "clientCredentials", "authorizationCode"} {
		add("oauthFlows", key, "oauthFlow", false)
	}
	return t
}

type childDescEntry struct {
	typ   string
	named bool
}

// childDesc maps a parent object type and child key to the child value's object
// type and whether the child value is a named map. It is only reached when the
// parent is neither a named map nor a patterned object; childState handles those
// before delegating here.
func childDesc(parent, key string) (string, bool) {
	if e, ok := childDescTable[parent+"|"+key]; ok {
		return e.typ, e.named
	}
	return "", false
}

// sequenceItemType maps a parent sequence's object type to the type of its
// items. An empty return value means the items are not validated as a known
// object type.
func sequenceItemType(parent string) string {
	switch parent {
	case "servers":
		return "server"
	case "tags":
		return "tag"
	case "parameters":
		return "parameter"
	case "security":
		return "securityRequirement"
	case "allOf", "oneOf", "anyOf", "prefixItems":
		return "schema"
	}
	return ""
}

// objectPos is the position of a node in its document: the chain of mapping
// keys and sequence indexes leading to it. Positions share their ancestors, so
// walking a document costs one small allocation per node and a pointer string
// is only built when a diagnostic needs it.
type objectPos struct {
	parent *objectPos
	token  string
}

func newObjectPos(tokens []string) *objectPos {
	var pos *objectPos
	for _, token := range tokens {
		pos = pos.child(token)
	}
	return pos
}

func (p *objectPos) child(token string) *objectPos {
	return &objectPos{parent: p, token: token}
}

func (p *objectPos) tokens() []string {
	n := 0
	for cur := p; cur != nil; cur = cur.parent {
		n++
	}
	out := make([]string, n)
	for cur := p; cur != nil; cur = cur.parent {
		n--
		out[n] = cur.token
	}
	return out
}

// pointer renders the position as a "#/..." JSON Pointer.
func (p *objectPos) pointer() string {
	return encodePointer(p.tokens())
}

// objectVisit is one typed value found by an objectWalker.
type objectVisit struct {
	node  Node
	typ   string
	named bool
	pos   *objectPos
}

// objectRef is one reference found by an objectWalker, together with what it
// resolved to. target.node is nil when resolution failed.
type objectRef struct {
	holder objectVisit
	value  Node
	ref    string
	target refTarget
	diags  []Diagnostic
}

// objectWalker visits every typed object of a document in source order, then
// every object that only a $ref reaches (another file, or a part of the entry
// document whose meaning depends on the reference, such as an x-* extension),
// in the order the references were met. Each object is visited once, so the
// walk is linear and terminates on cyclic references.
type objectWalker struct {
	resolver *refResolver
	visit    func(objectVisit)
	ref      func(objectRef)

	seen  map[objectVisitKey]bool
	queue []objectVisit
}

type objectVisitKey struct {
	node  Node
	typ   string
	named bool
}

// walkObjects runs an objectWalker over the resolver's entry document. Either
// callback may be nil.
func walkObjects(resolver *refResolver, visit func(objectVisit), ref func(objectRef)) {
	w := &objectWalker{resolver: resolver, visit: visit, ref: ref, seen: make(map[objectVisitKey]bool)}
	w.walk(objectVisit{node: resolver.entry.root, typ: "root"})
	for len(w.queue) > 0 {
		next := w.queue[0]
		w.queue = w.queue[1:]
		w.walk(next)
	}
}

func (w *objectWalker) walk(v objectVisit) {
	if v.node == nil || v.typ == "" {
		return
	}
	key := objectVisitKey{node: v.node, typ: v.typ, named: v.named}
	if w.seen[key] {
		return
	}
	w.seen[key] = true
	if w.visit != nil {
		w.visit(v)
	}
	forEachObjectChild(v, w.walk)
	value := referenceValue(v)
	if value == nil {
		return
	}
	ref := objectRef{holder: v, value: value}
	ref.ref, _ = referenceString(value)
	ref.target, ref.diags = w.resolver.resolve(ref.ref, nodeLoc(value))
	if w.ref != nil {
		w.ref(ref)
	}
	if ref.target.node != nil && ref.target.accepts(v.typ) {
		w.queue = append(w.queue, objectVisit{node: ref.target.node, typ: v.typ, pos: newObjectPos(ref.target.tokens)})
	}
}

// forEachObjectChild calls fn for every value directly below v that is itself
// a typed object, list or named map, in source order.
func forEachObjectChild(v objectVisit, fn func(objectVisit)) {
	switch node := v.node.(type) {
	case *MapNode:
		for _, e := range node.Entries {
			key := keyString(e.Key)
			if typ, named := childState(v.typ, v.named, key); typ != "" {
				fn(objectVisit{node: e.Value, typ: typ, named: named, pos: v.pos.child(key)})
			}
		}
	case *SequenceNode:
		if typ := sequenceItemType(v.typ); typ != "" && !v.named {
			for i, item := range node.Items {
				fn(objectVisit{node: item, typ: typ, pos: v.pos.child(strconv.Itoa(i))})
			}
		}
	}
}

// referenceValue returns the node holding v's reference string, or nil when v
// is not a reference. A reference is normally a mapping with a "$ref" key; the
// Swagger 2.0 converter also accepts a bare "#/..." string where a schema is
// expected, as some hand-written documents use.
func referenceValue(v objectVisit) Node {
	if v.named || !referenceableObjects[v.typ] {
		return nil
	}
	switch node := v.node.(type) {
	case *MapNode:
		if e := mapEntry(node, "$ref"); e != nil {
			return e.Value
		}
	case *ScalarNode:
		if s, ok := asString(node); ok && v.typ == "schema" && strings.HasPrefix(s, "#/") {
			return node
		}
	}
	return nil
}
