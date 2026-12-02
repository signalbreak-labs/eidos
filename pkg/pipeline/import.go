package pipeline

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// groupedImportFormat builds the brace-enclosed import ID format for a grouped
// resource and reports whether the resource is importable. A simple-id resource
// is importable when its single identifier attribute exists in the schema; the
// format is "{<idAttr>}" (or "{id}" when the generator defaults the attribute).
// A composite-id resource is importable only when every path parameter is a
// top-level schema attribute (so each import segment targets a real attribute);
// the format joins them as "{p1}:{p2}:...". When the identifier attributes are
// not present (e.g. a nested-response resource whose path parameters are not
// top-level fields), the resource is not importable — honest, not silent.
func groupedImportFormat(g transformer.ResourceCRUD, schema ir.ObjectSchemaIR, idAttr string) (string, bool) {
	return groupedImportFormatWithDiagnostics(g, schema, idAttr, nil)
}

// groupedImportFormatWithDiagnostics is groupedImportFormat that appends
// fail-loud warnings to diags (a nil diags is allowed and simply suppresses
// emission).
func groupedImportFormatWithDiagnostics(g transformer.ResourceCRUD, schema ir.ObjectSchemaIR, idAttr string, diags *diagnostics.Diagnostics) (string, bool) {
	return groupedImportFormatWithOptions(g, schema, idAttr, false, diags)
}

// groupedImportFormatWithOptions is groupedImportFormatWithDiagnostics with
// allowComputed: whether a Computed-only identifier is an acceptable import
// target. It is by default, because practitioners import by the identifier that
// the API or its UI shows them, and is not with allow_computed_import: false.
func groupedImportFormatWithOptions(g transformer.ResourceCRUD, schema ir.ObjectSchemaIR, idAttr string, allowComputed bool, diags *diagnostics.Diagnostics) (string, bool) {
	findAttr := func(name string) (ir.AttributeIR, bool) {
		for _, a := range schema.Attributes {
			if a.Name == name {
				return a, true
			}
		}
		return ir.AttributeIR{}, false
	}
	// userSettable reports whether an import may target the attribute.
	userSettable := func(name string) bool {
		a, ok := findAttr(name)
		return ok && (allowComputed || !a.ComputedOnly())
	}

	placeholderAttr := placeholderAttributes(g, schema, idAttr)

	var parts []string
	switch g.ID.Kind {
	case transformer.IDComposite:
		p, ok := compositeImportParts(g, schema, placeholderAttr, userSettable, diags)
		if !ok {
			return "", false
		}
		parts = p
	default: // IDSimple
		if len(g.ID.ParameterNames) == 0 && len(requiredReadParams(g.Read)) == 0 {
			// Singleton resource: the read substitutes nothing into the path
			// and carries no required query/header parameters, so any import
			// ID refreshes cleanly. The import populates the resolved ID
			// attribute with the raw req.ID even when it is Computed-only —
			// the refresh that follows ignores it and repopulates state from
			// the response (GigaVUE-FM's copilot_config, a static
			// /copilot/config endpoint, previously stayed non-importable
			// because its only identity candidate is a computed id echo).
			p, ok := singletonImportBase(g, findAttr, idAttr, diags)
			if !ok {
				return "", false
			}
			parts = []string{"{" + p + "}"}
		} else {
			p, ok := simpleImportBase(g, schema, placeholderAttr, userSettable, idAttr, diags)
			if !ok {
				return "", false
			}
			parts = []string{"{" + p + "}"}
		}
	}
	parts, ok := appendRequiredReadParams(g, parts, findAttr, userSettable, diags)
	if !ok {
		return "", false
	}
	return strings.Join(parts, ":"), true
}

// placeholderAttributes returns a function that names the attribute that fills
// a path placeholder when the resource is read.
func placeholderAttributes(g transformer.ResourceCRUD, schema ir.ObjectSchemaIR, idAttr string) func(placeholder string) string {
	var bindings map[string]string
	if g.Read != nil {
		bindings = transformer.PathBindings(schema.Attributes, idAttr, g)[g.Read.Path]
	}
	return func(placeholder string) string {
		if name, ok := bindings[placeholder]; ok {
			return name
		}
		for _, a := range schema.Attributes {
			if a.PathPlaceholder == placeholder {
				return a.Name
			}
		}
		for _, a := range schema.Attributes {
			if a.Name == placeholder || a.WireName == placeholder {
				return a.Name
			}
		}
		return transformer.SanitizeAttributeName(placeholder)
	}
}

// compositeImportParts builds the {param} segments for a composite-identity
// resource: every path parameter, sanitized, must be user-settable or the
// resource is not importable (warnNotImportable fires via diags).
func compositeImportParts(g transformer.ResourceCRUD, schema ir.ObjectSchemaIR, placeholderAttr func(string) string, userSettable func(string) bool, diags *diagnostics.Diagnostics) ([]string, bool) {
	if len(g.ID.ParameterNames) == 0 {
		return nil, false
	}
	parts := make([]string, 0, len(g.ID.ParameterNames))
	for _, p := range g.ID.ParameterNames {
		snake := placeholderAttr(p)
		if hasFixedValue(g.Read, p) && !slices.ContainsFunc(schema.Attributes, func(a ir.AttributeIR) bool { return a.Name == snake }) {
			continue // the same in every request, like an API version
		}
		if !userSettable(snake) {
			reportNotImportable(diags, g.Name, schema, snake, "path parameter {"+p+"}")
			return nil, false
		}
		parts = append(parts, "{"+snake+"}")
	}
	return parts, len(parts) > 0
}

// hasFixedValue reports whether the spec declares the value of a path
// parameter.
func hasFixedValue(op *transformer.Operation, name string) bool {
	return op != nil && slices.ContainsFunc(op.Parameters, func(p transformer.Parameter) bool {
		return strings.EqualFold(p.In, "path") && p.Name == name && p.Fixed
	})
}

// simpleImportBase resolves the single attribute an import populates for a
// simple-identity resource.
//
// The import must populate the attribute the read substitutes into the path
// placeholder. When a schema attribute carries the raw path parameter name
// ({name} or {userName} → user_name), that attribute is what the read uses; the resolved
// ID attribute (e.g. "id" from a response echo) may be a different field the
// read does not substitute — importing by it would set the wrong attribute
// and the follow-up read would 404 (e.g. intent_policy's {name} path with an
// "id" response property). Fall back to the resolved ID attribute only when
// no attribute matches the path parameter name.
func simpleImportBase(g transformer.ResourceCRUD, schema ir.ObjectSchemaIR, placeholderAttr func(string) string, userSettable func(string) bool, idAttr string, diags *diagnostics.Diagnostics) (string, bool) {
	has := func(name string) bool {
		return slices.ContainsFunc(schema.Attributes, func(a ir.AttributeIR) bool { return a.Name == name })
	}
	base := ""
	if len(g.ID.ParameterNames) > 0 {
		if name := placeholderAttr(g.ID.ParameterNames[0]); has(name) {
			base = name
		}
	}
	if base == "" {
		base = idAttr
		if base == "" {
			base = "id"
		}
	}
	if !has(base) {
		return "", false
	}
	if !userSettable(base) {
		reportNotImportable(diags, g.Name, schema, base, "identifier")
		return "", false
	}
	return base, true
}

// singletonImportBase resolves the attribute a singleton resource's import
// populates. A singleton's read substitutes nothing into the path, so any
// import ID refreshes cleanly; the import stores the raw req.ID in the
// resolved ID attribute even when that attribute is Computed-only (the
// refresh that follows repopulates it from the response). ok=false when the
// resource carries no such attribute at all, so the import would target an
// attribute that does not exist — the resource stays non-importable, honest
// rather than silent. An Info diagnostic notes the placeholder semantics so
// provider authors see why import succeeded without a real identity.
func singletonImportBase(g transformer.ResourceCRUD, findAttr func(string) (ir.AttributeIR, bool), idAttr string, diags *diagnostics.Diagnostics) (string, bool) {
	base := idAttr
	if base == "" {
		base = "id"
	}
	if _, ok := findAttr(base); !ok {
		return "", false
	}
	if diags != nil {
		*diags = append(*diags, diagnostics.Diagnostic{
			Severity: diagnostics.Info,
			Summary:  "singleton resource import uses a placeholder ID",
			Detail: fmt.Sprintf(
				"Resource %q reads without any path or required query parameters, so its import accepts any identifier and stores it in attribute %q; the refresh that follows the import repopulates state from the response.",
				g.Name, base,
			),
		})
	}
	return base, true
}

// appendRequiredReadParams extends parts with the read operation's required
// query/header parameters. A required query/header parameter on the READ is
// sent from state on the refresh that follows every import, so the import must
// populate it too — otherwise the generated read goes out with an empty value
// the API rejects (e.g. GigaVUE-FM's required clusterId query parameter on
// /portConfig/gigastreams/advHash/{slotId}). Parameters whose schema
// attribute is user-settable join the composite import format; a Computed-only
// one is not knowable by the practitioner, so the resource stays honestly
// non-importable with a warning (ok reports whether the format survived).
func appendRequiredReadParams(g transformer.ResourceCRUD, parts []string, findAttr func(string) (ir.AttributeIR, bool), userSettable func(string) bool, diags *diagnostics.Diagnostics) ([]string, bool) {
	for _, p := range requiredReadParams(g.Read) {
		if _, ok := findAttr(p); !ok {
			continue // no schema attribute: the read is scaffolded anyway
		}
		if !userSettable(p) {
			reportNotImportable(diags, g.Name, ir.ObjectSchemaIR{Attributes: []ir.AttributeIR{{Name: p}}}, p, "required read parameter")
			return parts, false
		}
		dup := false
		for _, existing := range parts {
			if existing == "{"+p+"}" {
				dup = true
				break
			}
		}
		if !dup {
			parts = append(parts, "{"+p+"}")
		}
	}
	return parts, true
}

// requiredReadParams returns the sanitized names of the read operation's
// required query and header parameters, sorted for deterministic import
// formats. Path parameters are handled by the identifier logic and are
// excluded.
func requiredReadParams(read *transformer.Operation) []string {
	if read == nil {
		return nil
	}
	var names []string
	for _, p := range read.Parameters {
		in := strings.ToLower(p.In)
		if in != "query" && in != "header" {
			continue
		}
		if !p.Required {
			continue
		}
		names = append(names, transformer.SanitizeAttributeName(p.Name))
	}
	sort.Strings(names)
	return names
}

// reportNotImportable says why a resource cannot be imported: no attribute holds
// a part of its import ID, or only the server assigns it and generator.yaml
// rules out importing by such a value.
func reportNotImportable(diags *diagnostics.Diagnostics, resource string, schema ir.ObjectSchemaIR, attr, role string) {
	if diags == nil {
		return
	}
	if !slices.ContainsFunc(schema.Attributes, func(a ir.AttributeIR) bool { return a.Name == attr }) {
		*diags = append(*diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  fmt.Sprintf("resource %q cannot be imported", resource),
			Detail: fmt.Sprintf("No attribute holds the value of its %s, so an import could not read it. "+
				"Set path_params for the read in a resource_overrides entry, or import_format.", role),
		})
		return
	}
	*diags = append(*diags, diagnostics.Diagnostic{
		Severity: diagnostics.Info,
		Summary:  fmt.Sprintf("resource %q is not importable: allow_computed_import is false", resource),
		Detail:   fmt.Sprintf("The attribute %q (its %s) is computed-only: the server assigns it.", attr, role),
	})
}
