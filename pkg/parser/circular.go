package parser

import "fmt"

// circularMatcher reports whether the reference ref, written at loc, closes a
// schema cycle.
type circularMatcher func(ref string, loc SourceLocation) bool

// linkReferences finishes the work that needs references to be resolvable: it
// finds the schema cycles, builds the request bodies of Swagger 2.0 operations,
// and marks every schema reference that closes a cycle.
func (spec *Spec) linkReferences() []Diagnostic {
	diags := spec.refs.findCircularRefs()
	if spec.refs.version == Version2_0 {
		diags = append(diags, spec.normalizeV2RequestBodies()...)
	}
	markCircularSchemaRefs(spec, spec.refs.isCircular)
	return diags
}

// isCircular reports whether a reference closes a cycle. findCircularRefs must
// have run.
func (r *refResolver) isCircular(ref string, loc SourceLocation) bool {
	if len(r.circular) == 0 {
		return false
	}
	target, _ := r.resolve(ref, loc)
	_, ok := r.circular[target.key]
	return ok
}

// schemaRef is one schema reference: an edge of the schema graph that jumps to
// another part of the documents.
type schemaRef struct {
	holder, target int
	ref, key       string
	loc            SourceLocation
}

// schemaGraph has a vertex for every schema object and an edge from each schema
// to its subschemas and to the schema it references. Discriminator mappings are
// not edges: they name alternatives, they do not nest one schema in another.
type schemaGraph struct {
	vertices map[Node]int
	edges    [][]int
	refs     []schemaRef
}

func (g *schemaGraph) vertex(n Node) int {
	id, ok := g.vertices[n]
	if !ok {
		id = len(g.edges)
		g.vertices[n] = id
		g.edges = append(g.edges, nil)
	}
	return id
}

func (g *schemaGraph) addEdge(from, to int) {
	g.edges[from] = append(g.edges[from], to)
}

// addSubschemas adds an edge from a schema to each schema directly below v,
// looking through the lists and named maps that hold them.
func (g *schemaGraph) addSubschemas(from int, v objectVisit) {
	forEachObjectChild(v, func(child objectVisit) {
		switch {
		case child.typ == "schema" && !child.named:
			g.addEdge(from, g.vertex(child.node))
		case child.typ == "schema" || sequenceItemType(child.typ) == "schema":
			g.addSubschemas(from, child)
		}
	})
}

// findCircularRefs records which references close a schema cycle in r.circular
// and reports each distinct target once, in source order. A reference closes a cycle when its target can reach the
// schema holding it, that is, when both lie in the same strongly connected
// component of the schema graph. One pass over the graph finds all components,
// so the cost is linear in the size of the documents.
func (r *refResolver) findCircularRefs() []Diagnostic {
	graph := &schemaGraph{vertices: make(map[Node]int)}
	walkObjects(r, func(v objectVisit) {
		if v.typ == "schema" && !v.named {
			graph.addSubschemas(graph.vertex(v.node), v)
		}
	}, func(ref objectRef) {
		if ref.holder.typ != "schema" || ref.target.node == nil || !ref.target.accepts("schema") {
			return
		}
		edge := schemaRef{
			holder: graph.vertex(ref.holder.node),
			target: graph.vertex(ref.target.node),
			ref:    ref.ref,
			key:    ref.target.key,
			loc:    nodeLoc(ref.holder.node),
		}
		graph.addEdge(edge.holder, edge.target)
		graph.refs = append(graph.refs, edge)
	})

	components := stronglyConnected(graph.edges)
	r.circular = make(map[string]struct{})
	var diags []Diagnostic
	for _, edge := range graph.refs {
		if components[edge.holder] != components[edge.target] {
			continue
		}
		if _, reported := r.circular[edge.key]; reported {
			continue
		}
		r.circular[edge.key] = struct{}{}
		loc := edge.loc
		// Info, not Warning: a recursive schema is valid OpenAPI. The schema
		// conversion bounds the recursion (generator.yaml max_recursion_depth)
		// and reports where it truncates.
		diags = append(diags, Diagnostic{
			Severity:       SeverityInfo,
			Summary:        "Circular schema reference",
			Detail:         fmt.Sprintf("Schema $ref %q resolves back to itself or an ancestor schema, forming a cycle.", edge.ref),
			SourceLocation: &loc,
		})
	}
	return diags
}

// stronglyConnected returns the strongly connected component of every vertex
// (Tarjan's algorithm). It keeps its own stack because the graph can be far
// deeper than any single document: a chain of references is one long path.
func stronglyConnected(edges [][]int) []int {
	const unvisited = -1
	n := len(edges)
	component := make([]int, n)
	order := make([]int, n)
	low := make([]int, n)
	for i := range order {
		component[i], order[i] = unvisited, unvisited
	}
	type frame struct{ vertex, next int }
	var (
		calls      []frame
		open       []int
		visited    int
		components int
	)
	enter := func(v int) {
		order[v], low[v] = visited, visited
		visited++
		open = append(open, v)
		calls = append(calls, frame{vertex: v})
	}
	for start := range edges {
		if order[start] != unvisited {
			continue
		}
		enter(start)
		for len(calls) > 0 {
			top := &calls[len(calls)-1]
			v := top.vertex
			if top.next < len(edges[v]) {
				w := edges[v][top.next]
				top.next++
				if order[w] == unvisited {
					enter(w)
				} else if component[w] == unvisited {
					low[v] = min(low[v], order[w])
				}
				continue
			}
			calls = calls[:len(calls)-1]
			if len(calls) > 0 {
				parent := calls[len(calls)-1].vertex
				low[parent] = min(low[parent], low[v])
			}
			if low[v] != order[v] {
				continue
			}
			for {
				w := open[len(open)-1]
				open = open[:len(open)-1]
				component[w] = components
				if w == v {
					break
				}
			}
			components++
		}
	}
	return component
}

// markCircularSchemaRefs marks every Schema in spec whose $ref closes a cycle
// as Opaque.
func markCircularSchemaRefs(spec *Spec, circular circularMatcher) {
	if spec == nil {
		return
	}
	markComponents(spec.Components, circular)
	for _, item := range spec.Paths {
		markPathItem(item, circular)
	}
	for _, item := range spec.Webhooks {
		markPathItem(item, circular)
	}
}

func markComponents(c *Components, circular circularMatcher) {
	if c == nil {
		return
	}
	for _, s := range c.Schemas {
		markSchema(s, circular)
	}
	for _, r := range c.Responses {
		markResponse(r, circular)
	}
	for _, p := range c.Parameters {
		markParameter(p, circular)
	}
	for _, rb := range c.RequestBodies {
		markRequestBody(rb, circular)
	}
	for _, h := range c.Headers {
		markHeader(h, circular)
	}
	for _, cb := range c.Callbacks {
		markCallback(cb, circular)
	}
	for _, item := range c.PathItems {
		markPathItem(item, circular)
	}
}

func markPathItem(item *PathItem, circular circularMatcher) {
	if item == nil {
		return
	}
	for i := range item.Parameters {
		markParameter(&item.Parameters[i], circular)
	}
	markOperation(item.Get, circular)
	markOperation(item.Put, circular)
	markOperation(item.Post, circular)
	markOperation(item.Delete, circular)
	markOperation(item.Options, circular)
	markOperation(item.Head, circular)
	markOperation(item.Patch, circular)
	markOperation(item.Trace, circular)
}

func markOperation(op *Operation, circular circularMatcher) {
	if op == nil {
		return
	}
	for i := range op.Parameters {
		markParameter(&op.Parameters[i], circular)
	}
	markRequestBody(op.RequestBody, circular)
	for _, r := range op.Responses {
		markResponse(r, circular)
	}
	// Operation-level callbacks contain PathItems with their own request bodies
	// and responses whose schemas may participate in a cycle; without walking
	// them, circular refs reachable only through callbacks are detected but
	// never marked Opaque.
	for _, cb := range op.Callbacks {
		markCallback(cb, circular)
	}
}

func markParameter(p *Parameter, circular circularMatcher) {
	if p == nil {
		return
	}
	markSchema(p.Schema, circular)
}

func markRequestBody(rb *RequestBody, circular circularMatcher) {
	if rb == nil {
		return
	}
	for _, mt := range rb.Content {
		markMediaType(mt, circular)
	}
}

func markResponse(r *Response, circular circularMatcher) {
	if r == nil {
		return
	}
	for _, mt := range r.Content {
		markMediaType(mt, circular)
	}
	for _, h := range r.Headers {
		markHeader(h, circular)
	}
}

func markHeader(h *Header, circular circularMatcher) {
	if h == nil {
		return
	}
	markSchema(h.Schema, circular)
}

func markMediaType(mt *MediaType, circular circularMatcher) {
	if mt == nil {
		return
	}
	markSchema(mt.Schema, circular)
	// Encoding.Headers maps to Header objects whose Schema may participate in
	// a cycle; without walking them, circular refs reachable only through
	// encoding headers are detected but never marked Opaque.
	for _, h := range mt.Encoding {
		if h == nil {
			continue
		}
		for _, hdr := range h.Headers {
			markHeader(hdr, circular)
		}
	}
}

func markCallback(cb Callback, circular circularMatcher) {
	for _, item := range cb {
		markPathItem(item, circular)
	}
}

// markSchema marks schemas whose $ref participates in a cycle as Opaque. It
// walks the schema sub-tree that can contain nested schema $refs. Metadata
// fields such as examples, example values, externalDocs, and xml are not
// traversed because they do not contain schema $refs in practice.
func markSchema(s *Schema, circular circularMatcher) {
	if s == nil {
		return
	}
	if s.Ref != "" && circular(s.Ref, s.SourceLocation) {
		s.Opaque = true
	}
	markSchemaList(s.AllOf, circular)
	markSchemaList(s.OneOf, circular)
	markSchemaList(s.AnyOf, circular)
	markSchemaList(s.PrefixItems, circular)
	markSchemaMap(s.Properties, circular)
	markSchemaMap(s.PatternProperties, circular)
	if itemSchema, ok := s.Items.(*Schema); ok {
		markSchema(itemSchema, circular)
	}
	markSchema(s.Not, circular)
	markSchema(s.Contains, circular)
	markSchema(s.PropertyNames, circular)
	markSchema(s.UnevaluatedProperties, circular)
	// JSON Schema conditional and dependent-schema edges also carry schema
	// $refs that can close a cycle. Without walking If/Then/Else,
	// DependentSchemas, and UnevaluatedItems, circular refs reachable only
	// through those edges are detected but never marked Opaque, leaving
	// downstream recursion protection incomplete.
	markSchema(s.If, circular)
	markSchema(s.Then, circular)
	markSchema(s.Else, circular)
	markSchema(s.UnevaluatedItems, circular)
	markSchemaMap(s.DependentSchemas, circular)
	markSchema(s.ContentSchema, circular)
	if ap, ok := s.AdditionalProperties.(*Schema); ok {
		markSchema(ap, circular)
	}
}

func markSchemaList(list []*Schema, circular circularMatcher) {
	for _, s := range list {
		markSchema(s, circular)
	}
}

func markSchemaMap(m map[string]*Schema, circular circularMatcher) {
	for _, s := range m {
		markSchema(s, circular)
	}
}
