package parser

import (
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
)

// refObject describes how one kind of model object refers to another and how a
// reference target of that kind becomes a model object.
type refObject[T comparable] struct {
	typ string
	// ref returns the object's $ref and the location it resolves from.
	ref func(T) (string, SourceLocation)
	// component returns the named entry of the spec's components. Returning the
	// already-converted object keeps its identity, so everything that refers to
	// a component shares one model object.
	component func(*Components, string) (T, bool)
	convert   func(*refResolver, refTarget) (T, []Diagnostic)
	mark      func(T, circularMatcher)
}

// componentSections maps an object type to the component section holding it:
// the OpenAPI 3.x name under "components" and the Swagger 2.0 root key.
var componentSections = map[string]struct{ v3, v2 string }{
	"schema":         {"schemas", "definitions"},
	"parameter":      {"parameters", "parameters"},
	"response":       {"responses", "responses"},
	"requestBody":    {"requestBodies", ""},
	"pathItem":       {"pathItems", ""},
	"securityScheme": {"securitySchemes", "securityDefinitions"},
}

// componentName returns the component name tokens point at, or false when they
// point anywhere else (including inside a component).
func componentName(typ string, tokens []string) (string, bool) {
	section := componentSections[typ]
	switch {
	case len(tokens) == 3 && tokens[0] == "components" && tokens[1] == section.v3:
		return tokens[2], true
	case len(tokens) == 2 && section.v2 != "" && tokens[0] == section.v2:
		return tokens[1], true
	}
	return "", false
}

// resolve follows one reference. It returns the zero value when the object's
// reference cannot be resolved; Validate reports why.
func (k refObject[T]) resolve(spec *Spec, object T) (T, string, []Diagnostic) {
	var none T
	ref, loc := k.ref(object)
	if spec.refs == nil {
		// A model built without a source document can only refer to its own
		// components.
		fragment, ok := strings.CutPrefix(ref, "#")
		if !ok || spec.Components == nil {
			return none, ref, nil
		}
		if tokens, err := parseFragmentPointer(fragment); err == nil {
			if name, ok := componentName(k.typ, tokens); ok {
				component, _ := k.component(spec.Components, name)
				return component, ref, nil
			}
		}
		return none, ref, nil
	}

	r := spec.refs
	target, _ := r.resolve(ref, loc)
	if target.node == nil || !target.accepts(k.typ) {
		return none, target.key, nil
	}
	if target.doc == r.entry && spec.Components != nil {
		if name, ok := componentName(k.typ, target.tokens); ok {
			if component, ok := k.component(spec.Components, name); ok {
				return component, target.key, nil
			}
		}
	}
	cacheKey := k.typ + "\x00" + target.key
	if cached, ok := r.typed[cacheKey].(T); ok {
		return cached, target.key, nil
	}
	converted, diags := k.convert(r, target)
	if converted != none {
		k.mark(converted, r.isCircular)
	}
	r.typed[cacheKey] = converted
	return converted, target.key, locateDiagnostics(target.doc.root, diags)
}

// resolveChain follows references until it reaches an object that is not one.
// It returns the last object it could reach, which is still a reference when
// the chain is broken or cyclic. Diagnostics come from converting objects that
// are not components, the first time each is reached.
func (k refObject[T]) resolveChain(spec *Spec, object T) (T, []Diagnostic) {
	var none T
	if object == none || spec == nil {
		return object, nil
	}
	var diags []Diagnostic
	seen := make(map[string]bool)
	for {
		if ref, _ := k.ref(object); ref == "" {
			return object, diags
		}
		next, key, convertDiags := k.resolve(spec, object)
		diags = append(diags, convertDiags...)
		if next == none || next == object || seen[key] {
			return object, diags
		}
		seen[key] = true
		object = next
	}
}

var schemaRefs = refObject[*Schema]{
	typ: "schema",
	ref: func(s *Schema) (string, SourceLocation) { return s.Ref, s.SourceLocation },
	component: func(c *Components, name string) (*Schema, bool) {
		s := c.Schemas[name]
		return s, s != nil
	},
	convert: func(r *refResolver, target refTarget) (*Schema, []Diagnostic) {
		if r.version == Version2_0 {
			return parseSchema(target.node)
		}
		c := r.converter()
		return c.convertSchema(target.node), c.diags
	},
	mark: markSchema,
}

var parameterRefs = refObject[*Parameter]{
	typ: "parameter",
	ref: func(p *Parameter) (string, SourceLocation) { return p.Ref, p.SourceLocation },
	component: func(c *Components, name string) (*Parameter, bool) {
		p := c.Parameters[name]
		return p, p != nil
	},
	convert: func(r *refResolver, target refTarget) (*Parameter, []Diagnostic) {
		if r.version == Version2_0 {
			p, diags := parseParameter(target.node)
			return &p, diags
		}
		c := r.converter()
		return c.convertParameter(target.node), c.diags
	},
	mark: markParameter,
}

var requestBodyRefs = refObject[*RequestBody]{
	typ: "requestBody",
	ref: func(rb *RequestBody) (string, SourceLocation) { return rb.Ref, rb.SourceLocation },
	component: func(c *Components, name string) (*RequestBody, bool) {
		rb := c.RequestBodies[name]
		return rb, rb != nil
	},
	convert: func(r *refResolver, target refTarget) (*RequestBody, []Diagnostic) {
		c := r.converter()
		return c.convertRequestBody(target.node), c.diags
	},
	mark: markRequestBody,
}

var responseRefs = refObject[*Response]{
	typ: "response",
	ref: func(resp *Response) (string, SourceLocation) { return resp.Ref, resp.SourceLocation },
	component: func(c *Components, name string) (*Response, bool) {
		resp := c.Responses[name]
		return resp, resp != nil
	},
	convert: func(r *refResolver, target refTarget) (*Response, []Diagnostic) {
		if r.version == Version2_0 {
			return parseResponse(target.node, r.defaults.produces)
		}
		c := r.converter()
		return c.convertResponse(target.node), c.diags
	},
	mark: markResponse,
}

var securitySchemeRefs = refObject[*SecurityScheme]{
	typ: "securityScheme",
	ref: func(s *SecurityScheme) (string, SourceLocation) { return s.Ref, s.SourceLocation },
	component: func(c *Components, name string) (*SecurityScheme, bool) {
		s := c.SecuritySchemes[name]
		return s, s != nil
	},
	convert: func(r *refResolver, target refTarget) (*SecurityScheme, []Diagnostic) {
		if r.version == Version2_0 {
			return parseSecurityScheme(target.node)
		}
		c := r.converter()
		return c.convertSecurityScheme(target.node), c.diags
	},
	mark: func(*SecurityScheme, circularMatcher) {},
}

var pathItemRefs = refObject[*PathItem]{
	typ: "pathItem",
	ref: func(item *PathItem) (string, SourceLocation) { return item.Ref, item.SourceLocation },
	component: func(c *Components, name string) (*PathItem, bool) {
		item := c.PathItems[name]
		return item, item != nil
	},
	convert: func(r *refResolver, target refTarget) (*PathItem, []Diagnostic) {
		if r.version == Version2_0 {
			m, ok := target.node.(*MapNode)
			if !ok {
				return nil, []Diagnostic{diagInvalidType("path item", "object", target.node)}
			}
			return parsePathItem(m, r.defaults)
		}
		c := r.converter()
		return c.convertPathItem(target.node), c.diags
	},
	mark: markPathItem,
}

// AppliesRefSiblings reports whether keywords next to a schema's $ref apply
// together with the referenced schema, as OpenAPI 3.1 defines. Earlier versions
// ignore them.
func (spec *Spec) AppliesRefSiblings() bool {
	return spec != nil && strings.HasPrefix(spec.OpenAPI, "3.1")
}

// ReferenceKey returns an identity for the target of ref as written at loc.
// References that resolve to the same object share a key however they are
// spelled (percent-encoding, relative file paths), which lets schema traversal
// recognize a cycle whose raw strings differ at each hop.
func (spec *Spec) ReferenceKey(ref string, loc SourceLocation) string {
	if spec == nil || spec.refs == nil || ref == "" {
		return ref
	}
	target, _ := spec.refs.resolve(ref, loc)
	return target.key
}

// ReferenceName returns a short name for what ref points at: its last pointer
// segment, decoded, or the file name when the reference names a whole file. It
// is empty when that segment is only structure (an array index, or a keyword
// such as "schema" or "items"), which would name unrelated targets alike.
func ReferenceName(ref string) string {
	file, fragment, _ := strings.Cut(ref, "#")
	tokens, err := parseFragmentPointer(fragment)
	if err != nil {
		return ""
	}
	if len(tokens) == 0 {
		if decoded, unescapeErr := url.PathUnescape(file); unescapeErr == nil {
			file = decoded
		}
		base := file[strings.LastIndex(file, "/")+1:]
		if dot := strings.LastIndex(base, "."); dot > 0 {
			base = base[:dot]
		}
		return base
	}
	last := tokens[len(tokens)-1]
	parent := ""
	if len(tokens) > 1 {
		parent = tokens[len(tokens)-2]
	}
	if _, isIndex := pointerIndex(last); isIndex {
		return ""
	}
	if structuralPointerSegments[last] && parent != "schemas" && parent != "definitions" &&
		parent != "$defs" && parent != "properties" {
		return ""
	}
	return last
}

// structuralPointerSegments are schema-valued keywords: as the last segment of
// a pointer they say where a schema is, not what it is called.
var structuralPointerSegments = map[string]bool{
	"schema": true, "items": true, "additionalProperties": true, "not": true,
	"contains": true, "propertyNames": true, "unevaluatedProperties": true,
	"unevaluatedItems": true, "contentSchema": true, "if": true, "then": true, "else": true,
}

// ResolveSchemaReference follows one hop of schema's $ref. It returns schema
// itself when it is not a reference or cannot be resolved.
func (spec *Spec) ResolveSchemaReference(schema *Schema) (*Schema, []Diagnostic) {
	if schema == nil || schema.Ref == "" || spec == nil {
		return schema, nil
	}
	resolved, _, diags := schemaRefs.resolve(spec, schema)
	if resolved == nil {
		return schema, diags
	}
	return resolved, diags
}

// ResolveParameterReference resolves a Parameter Reference Object.
func (spec *Spec) ResolveParameterReference(parameter *Parameter) (*Parameter, []Diagnostic) {
	return parameterRefs.resolveChain(spec, parameter)
}

// ResolveRequestBodyReference resolves a Request Body Reference Object.
func (spec *Spec) ResolveRequestBodyReference(body *RequestBody) (*RequestBody, []Diagnostic) {
	return requestBodyRefs.resolveChain(spec, body)
}

// ResolveResponseReference resolves a Response Reference Object.
func (spec *Spec) ResolveResponseReference(response *Response) (*Response, []Diagnostic) {
	return responseRefs.resolveChain(spec, response)
}

// ResolveSecuritySchemeReference resolves a Security Scheme Reference Object.
func (spec *Spec) ResolveSecuritySchemeReference(scheme *SecurityScheme) (*SecurityScheme, []Diagnostic) {
	return securitySchemeRefs.resolveChain(spec, scheme)
}

// ResolvePathItemReference resolves a path item's $ref. Fields written next to
// the $ref are combined with the referenced item's: OpenAPI 3.x allows them,
// and leaves a field present in both undefined, so the one next to the $ref is
// used and the conflict reported. The result is a copy, which keeps two paths
// that reference one item independent of each other.
func (spec *Spec) ResolvePathItemReference(item *PathItem) (*PathItem, []Diagnostic) {
	if item == nil || item.Ref == "" || spec == nil {
		return item, nil
	}
	return spec.resolvePathItem(item, make(map[string]bool))
}

func (spec *Spec) resolvePathItem(item *PathItem, seen map[string]bool) (*PathItem, []Diagnostic) {
	if item.Ref == "" {
		return item, nil
	}
	next, key, diags := pathItemRefs.resolve(spec, item)
	if next == nil || seen[key] {
		return item, diags
	}
	seen[key] = true
	base, baseDiags := spec.resolvePathItem(next, seen)
	diags = append(diags, baseDiags...)
	merged, mergeDiags := spec.mergePathItem(base, item)
	return merged, append(diags, mergeDiags...)
}

// mergePathItem returns a copy of base, the item a $ref resolved to, with the
// fields holder declares next to that $ref applied on top.
func (spec *Spec) mergePathItem(base, holder *PathItem) (*PathItem, []Diagnostic) {
	var diags []Diagnostic
	out := *base
	if holder.Summary != "" {
		out.Summary = holder.Summary
	}
	if holder.Description != "" {
		out.Description = holder.Description
	}
	if len(holder.Servers) > 0 {
		out.Servers = holder.Servers
	}
	if len(holder.Extensions) > 0 {
		out.Extensions = maps.Clone(base.Extensions)
		if out.Extensions == nil {
			out.Extensions = make(map[string]any, len(holder.Extensions))
		}
		maps.Copy(out.Extensions, holder.Extensions)
	}
	holderSlots := holder.operationSlots()
	for i, slot := range out.operationSlots() {
		own := *holderSlots[i].op
		if own == nil {
			continue
		}
		if *slot.op != nil {
			loc := own.SourceLocation
			diags = append(diags, Diagnostic{
				Severity: SeverityWarning,
				Summary:  "Operation declared twice",
				Detail: fmt.Sprintf("The path item declares %s next to $ref %q, and the referenced path item declares it too. The operation next to the $ref is used.",
					strings.ToUpper(slot.method), holder.Ref),
				SourceLocation: &loc,
			})
		}
		*slot.op = own
	}
	out.Parameters = spec.overrideParameters(holder.Parameters, base.Parameters)
	if len(holder.v2Parameters) > 0 {
		// Swagger 2.0 body parameters next to the $ref become part of the
		// request bodies, so the operations have to be rebuilt. They are copied
		// first because other paths may reference the same item.
		out.v2Parameters = spec.overrideParameters(holder.v2Parameters, base.v2Parameters)
		for _, slot := range out.operationSlots() {
			if *slot.op != nil {
				op := **slot.op
				*slot.op = &op
			}
		}
		diags = append(diags, spec.normalizeV2PathItem(&out)...)
	}
	return &out, diags
}

// overrideParameters returns own followed by the parameters of inherited that
// own does not redefine. A parameter is identified by its name and location.
func (spec *Spec) overrideParameters(own, inherited []Parameter) []Parameter {
	if len(own) == 0 {
		return inherited
	}
	type identity struct{ name, in string }
	identify := func(p *Parameter) identity {
		resolved, _ := spec.ResolveParameterReference(p)
		return identity{resolved.Name, resolved.In}
	}
	defined := make(map[identity]bool, len(own))
	for i := range own {
		defined[identify(&own[i])] = true
	}
	out := slices.Clone(own)
	for i := range inherited {
		if !defined[identify(&inherited[i])] {
			out = append(out, inherited[i])
		}
	}
	return out
}
