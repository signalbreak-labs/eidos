package parser

import (
	"fmt"
	"strings"
)

// ScopeDiagnostics turns errors that cannot affect the generated provider into
// warnings. An error in an operation that generator.yaml filters exclude, in a
// component nothing generated refers to, or in an example, a webhook, or the
// body of an error response concerns a part of the spec that generation never
// reads, so leaving it out is safe. Every other error is kept, including one
// whose place in the documents is not known.
//
// Generated operations are the ones left in spec.Paths, so this must run after
// the operation filters. Identical errors are merged into the first one.
func (spec *Spec) ScopeDiagnostics(diags []Diagnostic) []Diagnostic {
	if spec == nil || spec.refs == nil {
		return diags
	}
	var used map[sourcePosition]bool
	out := make([]Diagnostic, 0, len(diags))
	type identity struct{ summary, detail string }
	repeats := make(map[identity]int)
	first := make(map[identity]int)
	for _, d := range diags {
		if d.Severity != SeverityError {
			out = append(out, d)
			continue
		}
		if used == nil {
			used = spec.usedPositions()
		}
		if d.SourceLocation != nil && spec.refs.isUnused(*d.SourceLocation, used) {
			d.Severity = SeverityWarning
			d.Detail = strings.TrimSpace(d.Detail + " Generation does not use this part of the spec and continues without it.")
		}
		id := identity{d.Summary, d.Detail}
		if _, seen := first[id]; seen {
			repeats[id]++
			continue
		}
		first[id] = len(out)
		out = append(out, d)
	}
	for id, count := range repeats {
		d := &out[first[id]]
		d.Detail = fmt.Sprintf("%s The same problem occurs in %d more place(s).", d.Detail, count)
	}
	return out
}

type sourcePosition struct {
	file         string
	line, column int
}

func positionOf(loc SourceLocation) sourcePosition {
	return sourcePosition{loc.File, loc.Line, loc.Column}
}

// isUnused reports whether loc is a known position in one of the spec's
// documents that generation does not read.
func (r *refResolver) isUnused(loc SourceLocation, used map[sourcePosition]bool) bool {
	return loc.Line > 0 && r.byFile[loc.File] != nil && !used[positionOf(loc)]
}

// unusedFields lists, for each object type, the fields generation never reads.
// The operations of a path item, the responses of an operation and the
// sections of the document are handled by usageWalker.
var unusedFields = map[string]map[string]bool{
	"root":      {"webhooks": true, "tags": true, "externalDocs": true, "definitions": true, "parameters": true, "responses": true},
	"operation": {"callbacks": true, "tags": true, "externalDocs": true},
	"response":  {"headers": true, "links": true, "examples": true},
	"mediaType": {"example": true, "examples": true, "encoding": true},
	"parameter": {"example": true, "examples": true},
	"schema":    {"example": true, "examples": true, "externalDocs": true, "xml": true, "$defs": true},
	"tag":       {"externalDocs": true},
}

// usageWalker collects the positions of everything generation reads, starting
// from the generated operations and following references.
type usageWalker struct {
	resolver *refResolver
	used     map[sourcePosition]bool
	seen     map[objectVisitKey]bool
	literals map[Node]bool
	queue    []objectVisit
}

func (spec *Spec) usedPositions() map[sourcePosition]bool {
	w := &usageWalker{
		resolver: spec.refs,
		used:     make(map[sourcePosition]bool),
		seen:     make(map[objectVisitKey]bool),
		literals: make(map[Node]bool),
	}
	root, ok := spec.refs.entry.root.(*MapNode)
	if !ok {
		return w.used
	}
	w.mark(root)
	for _, e := range root.Entries {
		key := keyString(e.Key)
		if unusedFields["root"][key] || isExtensionKey(key) {
			continue
		}
		w.markKey(e.Key)
		switch key {
		case "paths":
			w.usePaths(spec, e.Value)
		case "components":
			w.useComponents(e.Value)
		default:
			w.useChild(objectVisit{node: root, typ: "root"}, key, e.Value)
		}
	}
	for len(w.queue) > 0 {
		next := w.queue[0]
		w.queue = w.queue[1:]
		w.use(next)
	}
	return w.used
}

func (w *usageWalker) mark(n Node) {
	if n != nil {
		w.used[positionOf(nodeLoc(n))] = true
	}
}

func (w *usageWalker) markKey(key *ScalarNode) {
	if key != nil {
		w.used[positionOf(key.SourceLocation)] = true
	}
}

// markAll marks a value that has no object type, with everything in it.
func (w *usageWalker) markAll(n Node) {
	if n == nil || w.literals[n] {
		return
	}
	w.literals[n] = true
	w.mark(n)
	switch v := n.(type) {
	case *MapNode:
		for _, e := range v.Entries {
			w.markKey(e.Key)
			w.markAll(e.Value)
		}
	case *SequenceNode:
		for _, item := range v.Items {
			w.markAll(item)
		}
	}
}

// useComponents marks the security schemes, which generation reads directly.
// Other components are used only where something refers to them.
func (w *usageWalker) useComponents(n Node) {
	w.mark(n)
	components, ok := n.(*MapNode)
	if !ok {
		return
	}
	for _, e := range components.Entries {
		if _, isMap := e.Value.(*MapNode); !isMap && !isExtensionKey(keyString(e.Key)) {
			w.mark(e.Value)
		}
		if keyString(e.Key) == "securitySchemes" {
			w.markKey(e.Key)
			w.use(objectVisit{node: e.Value, typ: "securityScheme", named: true})
		}
	}
}

// usePaths marks the generated operations, and whatever hides operations: a
// path item that is not an object, or a reference that does not lead to one.
func (w *usageWalker) usePaths(spec *Spec, n Node) {
	w.mark(n)
	paths, ok := n.(*MapNode)
	if !ok {
		return
	}
	for _, e := range paths.Entries {
		path := keyString(e.Key)
		if isExtensionKey(path) {
			continue
		}
		if path == "$ref" {
			w.mark(e.Value)
			continue
		}
		chain := w.resolver.followNode(e.Value, "pathItem")
		if len(chain) == 0 {
			w.mark(e.Value)
			continue
		}
		if value := referenceValue(objectVisit{node: chain[len(chain)-1], typ: "pathItem"}); value != nil {
			w.mark(value)
		}
		w.usePathItem(spec.Paths[path], chain)
	}
}

// usePathItem marks the fields of a path item, given as its chain of
// references, that the generated operations in item need.
func (w *usageWalker) usePathItem(item *PathItem, chain []*MapNode) {
	used := make(map[string]bool)
	for _, slot := range item.operationSlots() {
		switch slot.method {
		case "get", "put", "post", "delete", "patch":
			// Until a reference is resolved, the item does not know its
			// operations, and all of them count.
			used[slot.method] = *slot.op != nil || item.Ref != ""
		}
	}
	needed := false
	for _, isUsed := range used {
		needed = needed || isUsed
	}
	if !needed {
		return
	}
	for _, m := range chain {
		w.mark(m)
		for _, e := range m.Entries {
			key := keyString(e.Key)
			if isExtensionKey(key) || (isHTTPMethod(key) && !used[key]) {
				continue
			}
			w.markKey(e.Key)
			w.useChild(objectVisit{node: m, typ: "pathItem"}, key, e.Value)
			if used[key] {
				// The operation next to the reference replaces the one behind it.
				used[key] = false
			}
		}
	}
}

// useChild marks the value that parent, a mapping, holds under key.
func (w *usageWalker) useChild(parent objectVisit, key string, value Node) {
	if typ, named := childState(parent.typ, parent.named, key); typ != "" {
		w.use(objectVisit{node: value, typ: typ, named: named})
		return
	}
	w.markAll(value)
}

func (w *usageWalker) use(v objectVisit) {
	if v.node == nil {
		return
	}
	id := objectVisitKey{node: v.node, typ: v.typ, named: v.named}
	if w.seen[id] {
		return
	}
	w.seen[id] = true
	w.mark(v.node)
	switch node := v.node.(type) {
	case *MapNode:
		for _, e := range node.Entries {
			key := keyString(e.Key)
			switch {
			case !v.named && (unusedFields[v.typ][key] || isExtensionKey(key)):
				// Extensions are not validated; what a reference finds in one
				// is reached through that reference.
				continue
			case v.typ == "responses" && !v.named && !strings.HasPrefix(key, "2"):
				// Only a successful response describes a schema.
				continue
			}
			w.markKey(e.Key)
			w.useChild(v, key, e.Value)
		}
	case *SequenceNode:
		typ := sequenceItemType(v.typ)
		for _, item := range node.Items {
			if typ == "" {
				w.markAll(item)
			} else {
				w.use(objectVisit{node: item, typ: typ})
			}
		}
	}
	if value := referenceValue(v); value != nil {
		ref, _ := asString(value)
		if target, _ := w.resolver.resolve(ref, nodeLoc(value)); target.node != nil && target.accepts(v.typ) {
			w.queue = append(w.queue, objectVisit{node: target.node, typ: v.typ})
		}
	}
}
