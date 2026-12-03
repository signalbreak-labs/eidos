package transformer

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// ApplyOverrides applies user-supplied generator.yaml overrides to an inferred
// ProviderIR. It mutates the supplied ProviderIR in place.
//
// Applied overrides include naming conventions, per-resource settings (names,
// id_attribute, import_format, timeouts, computed/sensitive/write_only/force_new
// attributes, skip), per-datasource/action/ephemeral/list/function overrides,
// global timeouts, and polymorphism strategy configuration.
//
// Override precedence: per-entity overrides are applied in the order they appear
// in generator.yaml. For resources, a matching override with skip: true removes
// the resource and stops processing later overrides for that resource, but any
// earlier matching overrides have already been applied.
func ApplyOverrides(provider *ir.ProviderIR, cfg *config.Config) error {
	return ApplyOverridesWithDiagnostics(provider, cfg, nil)
}

// ApplyOverridesWithDiagnostics is ApplyOverrides that appends fail-loud
// warnings to diags (a nil diags is allowed and simply suppresses emission).
// It warns when a computed_attributes override targets an attribute the
// generated CRUD body sends with a required value (e.g. a required query
// parameter like clusterId): making it Computed-only would leave the request
// sending a value the practitioner can never supply, so the override is
// skipped for that attribute and the attribute keeps its Required semantics.
func ApplyOverridesWithDiagnostics(provider *ir.ProviderIR, cfg *config.Config, diags *diagnostics.Diagnostics) error {
	if provider == nil || cfg == nil {
		return nil
	}

	// Apply naming conventions first so that prefix/suffix transforms are
	// applied to inferred names; explicit per-entity overrides may then rename
	// them further. They still find their entity by its inferred name.
	inferred := applyNamingOverrides(provider, cfg.Naming)

	// Per-entity overrides.
	if err := applyResourceOverrides(provider, cfg.ResourceOverrides, inferred, diags); err != nil {
		return err
	}
	applyDatasourceOverrides(provider, cfg.DatasourceOverrides, inferred, diags)
	applyActionOverrides(provider, cfg.ActionOverrides, diags)
	applyEphemeralOverrides(provider, cfg.EphemeralOverrides, diags)
	applyListResourceOverrides(provider, cfg.ListResourceOverrides)
	applyFunctionOverrides(provider, cfg.FunctionOverrides, diags)

	// Global fallback overrides.
	applyGlobalTimeouts(provider, cfg.GlobalTimeouts)

	// Polymorphism overrides.
	applyPolymorphismOverrides(provider, cfg.Polymorphism, diags)

	return nil
}

// applyNamingOverrides applies global naming prefix/suffix settings to the
// names stored in the IR. The naming transform setting is intentionally left as
// a no-op here because inferred Terraform names are already normalized to
// snake_case during inference; applying a different convention would require a
// full re-normalization pass that is out of scope for override application.
//
// It returns the names that the changed resources and data sources had before,
// by their type name.
func applyNamingOverrides(provider *ir.ProviderIR, naming *config.NamingConfig) map[string]string {
	inferred := make(map[string]string)
	if naming == nil {
		return inferred
	}
	for i := range provider.Resources {
		r := &provider.Resources[i]
		old := r.Name
		affixName(&r.Name, &r.TypeName, &r.FullName, naming.ResourcePrefix, naming.ResourceSuffix)
		inferred["resource "+r.Name] = old
	}
	for i := range provider.DataSources {
		// NOTE: data source naming currently only supports a prefix. Adding a
		// DatasourceSuffix field to NamingConfig would require updating this loop.
		ds := &provider.DataSources[i]
		old := ds.Name
		affixName(&ds.Name, &ds.TypeName, &ds.FullName, naming.DatasourcePrefix, "")
		inferred["data source "+ds.Name] = old
	}
	return inferred
}

// affixName adds a prefix and a suffix to the name of a construct. In its type
// name, they go after the provider's name, which Terraform uses to find the
// provider of a type.
func affixName(name, typeName, fullName *string, prefix, suffix string) {
	affixed := prefix + *name + suffix
	for _, s := range []*string{typeName, fullName} {
		if provider, ok := strings.CutSuffix(*s, *name); ok && *s != "" {
			*s = provider + affixed
		} else if *s != "" {
			*s = prefix + *s + suffix
		}
	}
	*name = affixed
}

// renameConstruct gives a construct the name that an override sets, in the
// form that Terraform accepts. The type name keeps the prefix it has: without
// the name of the provider, Terraform could not find the provider of the type.
func renameConstruct(name, typeName, fullName *string, newName, setting string, diags *diagnostics.Diagnostics) {
	if strings.TrimSpace(newName) == "" {
		return
	}
	valid := ToSnakeCase(newName)
	switch {
	case valid == "":
		warnOverride(diags, fmt.Sprintf("%s %q is ignored", setting, newName), "It has no letter or digit.")
		return
	case valid == *name:
		return // the display name is for the same name
	case valid != newName && diags != nil:
		*diags = append(*diags, diagnostics.Diagnostic{
			Severity: diagnostics.Info,
			Summary:  fmt.Sprintf("%s %q is written as %q", setting, newName, valid),
			Detail:   "Terraform only accepts names of lower-case letters, digits and underscores here.",
		})
	}
	*typeName = strings.TrimSuffix(*typeName, *name) + valid
	*name = valid
	*fullName = toHumanName(valid)
}

// applyResourceOverrides applies resource_overrides entries to matching
// resources.
//
// Matching overrides are processed in order. If a resource matches multiple
// overrides, each matching override is applied sequentially. A skip override
// removes the resource regardless of any prior mutations applied by earlier
// matching overrides, and subsequent overrides for that resource are ignored.
func applyResourceOverrides(provider *ir.ProviderIR, overrides []config.ResourceOverride, inferred map[string]string, diags *diagnostics.Diagnostics) error {
	if len(overrides) == 0 {
		return nil
	}

	var kept []ir.ResourceIR
	for i := range provider.Resources {
		r := &provider.Resources[i]
		skip := false
		original := inferred["resource "+r.Name]

		for _, override := range overrides {
			named := strings.TrimSpace(override.Operation) == "" && nameMatchesIdentity(override.Schema, original)
			if !named && !resourceMatchesOverride(*r, override) {
				continue
			}

			if override.Skip != nil && *override.Skip {
				skip = true
				break
			}

			if r.VariantOf != "" && strings.TrimSpace(override.ResourceName) != "" && !nameMatchesIdentity(override.Schema, r.Name, r.TypeName, r.FullName, original) {
				warnOverride(diags, fmt.Sprintf("resource_name %q does not rename resource %q", override.ResourceName, r.Name),
					fmt.Sprintf("It is one of the variants that %q is split into, and they cannot have the same name. Set resource_name for each variant in polymorphism.oneOf, or use polymorphism.strategy: dynamic_union for one resource.", r.VariantOf))
			} else {
				renameConstruct(&r.Name, &r.TypeName, &r.FullName, override.ResourceName, "resource_name", diags)
			}
			if override.AllowComputedImport != nil {
				r.AllowComputedImport = override.AllowComputedImport
			}
			applyResourceIDOverride(r, override, diags)
			applyResourceImportFormatOverride(r, override, diags)
			applyResourceTimeoutOverride(r, override)
			applyResourceStateUpgradeOverride(r, override)
			applyResourceDescriptionOverride(r, override)
			applyResourcePathParamOverride(r, override, diags)
			applyResourcePathParamTransforms(r, override, diags)
			applyResourceConditionalOverrides(r, override, diags)
			applyResourceReadCollectionPath(r, override, diags)
			if err := applyResourceAttributeOverrides(r, override, diags); err != nil {
				return err
			}
		}

		if !skip {
			kept = append(kept, *r)
		}
	}

	provider.Resources = kept
	return nil
}

func resourceMatchesOverride(r ir.ResourceIR, override config.ResourceOverride) bool {
	if strings.TrimSpace(override.Operation) != "" {
		return operationMatches(r.SourceOperation, r.CRUDMapping.Create, override.Operation)
	}
	if strings.TrimSpace(override.Schema) != "" {
		return nameMatchesIdentity(override.Schema, r.Name, r.TypeName, r.FullName, r.VariantOf)
	}
	return operationMatches(r.SourceOperation, r.CRUDMapping.Create, override.CreateOperation)
}

// ResourceOverrideMatches reports whether a resource override targets a
// resource. It mirrors the matching applyResourceOverrides uses, exported so the
// API layer can re-resolve matched resources after override application (e.g.
// for the resource_overrides.generate_datasource opt-in) without duplicating the
// matching rules.
func ResourceOverrideMatches(r ir.ResourceIR, override config.ResourceOverride) bool {
	return resourceMatchesOverride(r, override)
}

// normalizeName trims surrounding whitespace, strips underscores, and lowercases
// a name so that minor formatting differences (e.g. snake_case vs camelCase or
// PascalCase) do not prevent a match. It is used for schema/name and operation
// identity comparisons.
func normalizeName(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "_", "")
	return strings.ToLower(s)
}

func nameMatchesIdentity(pattern string, names ...string) bool {
	pattern = normalizeName(pattern)
	if pattern == "" {
		return false
	}
	for _, n := range names {
		if normalizeName(n) == pattern {
			return true
		}
	}
	return false
}

// sourceOperationMatches reports whether an override operation identifier
// matches an entity's source operation. Comparisons are case-insensitive, trim
// surrounding whitespace, and ignore underscores so that OpenAPI operation IDs
// and generator.yaml overrides tolerate formatting differences. Both arguments
// are normalized symmetrically before comparison.
func sourceOperationMatches(sourceOp, overrideOp string) bool {
	normalizedOverride := normalizeName(overrideOp)
	if normalizedOverride == "" {
		return false
	}
	return normalizeName(sourceOp) == normalizedOverride
}

// operationMatches reports whether an override operation identifier matches an
// entity's source operation. The override may be either an OpenAPI operationId
// (matched case-insensitively, ignoring underscores) or a "METHOD /path" form
// (matched against the entity's method and path template). The method+path form
// disambiguates operations that share an operationId — a duplicate operationId
// in the spec — which the operationId form cannot, because it matches every
// operation carrying that operationId.
func operationMatches(sourceOp string, m ir.OperationMappingIR, overrideOp string) bool {
	if sourceOperationMatches(sourceOp, overrideOp) {
		return true
	}
	if m.Method == "" || m.PathTemplate == "" {
		return false
	}
	return sourceOperationMatches(m.Method+" "+m.PathTemplate, overrideOp)
}

// entityOperationMatches reports whether an override operation identifier matches
// an entity. It first compares the entity's source operation (case-insensitive,
// with trimmed whitespace) or its method+path (see operationMatches). If that
// does not match, it falls back to matching the override operation against one
// or more identity strings supplied by the caller (e.g., name, type name, full
// name).
func entityOperationMatches(sourceOp string, m ir.OperationMappingIR, overrideOp string, names ...string) bool {
	if operationMatches(sourceOp, m, overrideOp) {
		return true
	}
	return nameMatchesIdentity(overrideOp, names...)
}

// OverrideMatchesEntity reports whether an override operation identifier matches
// an entity by source operation, method+path, or name identity. It mirrors the
// matching used by ApplyOverrides and is exported so the API layer can decide
// whether an override declares a new construct or modifies an existing one
// (avoiding a duplicate when both would apply).
func OverrideMatchesEntity(sourceOp string, m ir.OperationMappingIR, overrideOp string, names ...string) bool {
	return entityOperationMatches(sourceOp, m, overrideOp, names...)
}

func applyResourceIDOverride(r *ir.ResourceIR, override config.ResourceOverride, diags *diagnostics.Diagnostics) {
	if strings.TrimSpace(override.IDAttribute) == "" {
		return
	}
	newID, reason := identifyingAttribute(r, override.IDAttribute)
	if reason != "" {
		warnOverride(diags, fmt.Sprintf("id_attribute %q on resource %q is ignored", override.IDAttribute, r.Name), reason)
		return
	}
	old := r.IDAttribute
	r.IDAttribute = newID
	// An explicit import_format supersedes the "{id_attribute}" format and
	// is checked by applyResourceImportFormatOverride, so warning here too
	// would report the same target twice.
	if strings.TrimSpace(override.ImportFormat) == "" {
		warnComputedOnlyImportTarget(r, override, "{"+newID+"}", diags)
	}
	dropSupersededIDAttribute(r, old, newID, diags)
	if old == "" {
		old = "id"
	}
	for _, m := range crudMappings(r) {
		for placeholder, attr := range m.PathBindings {
			if attr == old {
				m.PathBindings[placeholder] = newID
			}
		}
	}
	// An explicit id_attribute override wires the import to the named
	// attribute, mirroring applyResourceImportFormatOverride's "explicit
	// configuration wins" policy: the practitioner chose the identifier. An
	// existing inferred format is preserved, except that it names the new
	// identifier instead of the old one.
	switch {
	case r.Importable:
		r.ImportIDFormat = strings.ReplaceAll(r.ImportIDFormat, "{"+old+"}", "{"+newID+"}")
	case r.CRUDMapping.Read.Method != "" || r.CRUDMapping.Read.PathTemplate != "":
		r.ImportIDFormat = "{" + newID + "}"
		extendImportFormatWithRequiredReadParams(r, diags)
		r.Importable = true
	}
}

// crudMappings returns the mappings of a resource's operations.
func crudMappings(r *ir.ResourceIR) []*ir.OperationMappingIR {
	mappings := []*ir.OperationMappingIR{&r.CRUDMapping.Create, &r.CRUDMapping.Read, &r.CRUDMapping.Delete}
	if r.CRUDMapping.Update != nil {
		mappings = append(mappings, r.CRUDMapping.Update)
	}
	return mappings
}

// identifyingAttribute returns the name of the top-level attribute that an
// override means by name. The reason says why the attribute cannot be part of
// an identifier, if it cannot.
func identifyingAttribute(r *ir.ResourceIR, name string) (attribute, reason string) {
	name = strings.TrimSpace(name)
	i := matchAttributeIndex(r.Schema.Attributes, name)
	if i < 0 {
		return "", fmt.Sprintf("The resource has no attribute %q.%s", name, DidYouMean(name, siblingNames(r.Schema.Attributes)))
	}
	attr := r.Schema.Attributes[i]
	switch attr.Schema.Type {
	case ir.TypeString, ir.TypeInt, ir.TypeFloat, ir.TypeBool:
		return attr.Name, ""
	}
	return "", fmt.Sprintf("The attribute %q is not a string, number or bool.", attr.Name)
}

func siblingNames(attrs []ir.AttributeIR) []string {
	names := make([]string, 0, len(attrs))
	for _, a := range attrs {
		names = append(names, a.Name)
	}
	return names
}

// warnOverride reports a setting of generator.yaml that is not applied.
func warnOverride(diags *diagnostics.Diagnostics, summary, detail string) {
	if diags != nil {
		*diags = append(*diags, diagnostics.Diagnostic{Severity: diagnostics.Warning, Summary: summary, Detail: detail})
	}
}

// HasAttribute reports whether an override that names an attribute matches a
// top-level one.
func HasAttribute(obj ir.ObjectSchemaIR, name string) bool {
	return matchAttributeIndex(obj.Attributes, name) >= 0
}

// dropSupersededIDAttribute removes the previous identifier attribute when an
// explicit id_attribute override supersedes it with a different attribute and
// the old one is the inferred synthetic placeholder: the Computed-only
// attribute resolveIdentifierAttribute appends, named for the path parameter
// (e.g. {serverAlias} → server_alias) with no WireName because the response
// does not echo it. Left in place it renders as a dead, always-null Computed
// attribute in the schema and docs (gigavuecore's archive_server with
// id_attribute: alias; spacetraders' ship with id_attribute: symbol). The
// removal is surfaced with a Warning, never silent, and skipped when the old
// attribute is real (response-derived attributes always carry a WireName), is
// itself user-settable, is still referenced by a path template, or the new
// identifier is not present in the schema. The new identifier need not be
// user-settable: when it is Computed-only (a server-assigned id echoed by the
// response, e.g. spacetraders' ship symbol), the generator's id-attribute
// fallback still fills the path placeholder with it, so the old synthetic is
// dead weight either way.
func dropSupersededIDAttribute(r *ir.ResourceIR, old, newID string, diags *diagnostics.Diagnostics) {
	if r == nil || old == "" || old == newID {
		return
	}
	var oldAttr, newAttr *ir.AttributeIR
	for i := range r.Schema.Attributes {
		switch r.Schema.Attributes[i].Name {
		case old:
			oldAttr = &r.Schema.Attributes[i]
		case newID:
			newAttr = &r.Schema.Attributes[i]
		}
	}
	if oldAttr == nil || newAttr == nil {
		return
	}
	if oldAttr.WireName != "" || !oldAttr.ComputedOnly() {
		return // real (echoed or input) attribute, not the synthetic placeholder
	}
	templates := []string{r.CRUDMapping.Create.PathTemplate, r.CRUDMapping.Read.PathTemplate, r.CRUDMapping.Delete.PathTemplate}
	if r.CRUDMapping.Update != nil {
		templates = append(templates, r.CRUDMapping.Update.PathTemplate)
	}
	for _, tmpl := range templates {
		if strings.Contains(tmpl, "{"+old+"}") {
			return // a path still name-matches the old attribute; it stays load-bearing
		}
	}
	kept := make([]ir.AttributeIR, 0, len(r.Schema.Attributes))
	for _, a := range r.Schema.Attributes {
		if a.Name != old {
			kept = append(kept, a)
		}
	}
	r.Schema.Attributes = kept
	if diags != nil {
		*diags = append(*diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  "id_attribute override drops the inferred placeholder attribute",
			Detail: fmt.Sprintf(
				"Resource %q: id_attribute %q supersedes the inferred Computed placeholder %q (named for the path parameter and never populated by the response), so %q is dropped from the schema.",
				r.Name, newID, old, old,
			),
		})
	}
}

// applyResourceDescriptionOverride overwrites the resource's Description with
// the override's Description whenever it is non-empty. An omitted description
// does not erase the spec-supplied text, matching the action/ephemeral
// overrides and the write-only attribute description handling.
func applyResourceDescriptionOverride(r *ir.ResourceIR, override config.ResourceOverride) {
	if strings.TrimSpace(override.Description) != "" {
		r.Description = override.Description
	}
}

// applyResourcePathParamOverride records the override's path_params mapping on
// the resource and validates it fail-loud. Each operation must be part of the
// resource's CRUD mapping, each placeholder must appear in that operation's
// path template, and each mapped attribute must exist in the schema. A mapping
// entry that fails validation is dropped (never applied) so the generator does
// not wire a path with a nonexistent model field; the drop is surfaced with a
// Warning, never silent. Placeholder keys tolerate surrounding braces
// ("{entlItemId}" and "entlItemId" are equivalent).
func applyResourcePathParamOverride(r *ir.ResourceIR, override config.ResourceOverride, diags *diagnostics.Diagnostics) {
	if len(override.PathParams) == 0 {
		return
	}
	ops := map[string]ir.OperationMappingIR{
		"create": r.CRUDMapping.Create,
		"read":   r.CRUDMapping.Read,
		"delete": r.CRUDMapping.Delete,
	}
	if r.CRUDMapping.Update != nil {
		ops["update"] = *r.CRUDMapping.Update
	}
	attrs := make(map[string]bool, len(r.Schema.Attributes))
	for _, a := range r.Schema.Attributes {
		attrs[a.Name] = true
	}
	out := make(map[string]map[string]string, len(override.PathParams))
	for _, op := range sortedKeys(override.PathParams) {
		m := override.PathParams[op]
		mapping, ok := ops[op]
		if !ok {
			warnPathParamOverride(r, op, "", "", "operation is not part of the resource's CRUD mapping", diags)
			continue
		}
		resolved := make(map[string]string, len(m))
		for _, placeholder := range sortedKeys(m) {
			attr := m[placeholder]
			ph := strings.Trim(strings.TrimSpace(placeholder), "{}")
			if !strings.Contains(mapping.PathTemplate, "{"+ph+"}") {
				warnPathParamOverride(r, op, placeholder, attr, fmt.Sprintf("placeholder %q does not appear in the %s path %q", ph, op, mapping.PathTemplate), diags)
				continue
			}
			if !attrs[attr] {
				warnPathParamOverride(r, op, placeholder, attr, fmt.Sprintf("attribute %q is not in the resource schema", attr), diags)
				continue
			}
			resolved[ph] = attr
		}
		if len(resolved) > 0 {
			out[op] = resolved
		}
	}
	if len(out) > 0 {
		r.PathParamOverrides = out
	}
}

// applyResourcePathParamTransforms records the override's path_param_transforms
// mapping on the resource and validates it fail-loud: each transform name must
// be known, and each placeholder must appear in at least one of the resource's
// CRUD path templates. An entry that fails validation is dropped (never applied)
// and surfaced with a Warning, never silent. Placeholder keys tolerate
// surrounding braces ("{portId}" and "portId" are equivalent). Transforms are
// per-placeholder rather than per-operation because they describe a property of
// the substituted value, not of one request: a GigaVUE-FM port is written
// underscore-form in every path it names.
func applyResourcePathParamTransforms(r *ir.ResourceIR, override config.ResourceOverride, diags *diagnostics.Diagnostics) {
	if len(override.PathParamTransforms) == 0 {
		return
	}
	templates := map[string]bool{
		strings.TrimSpace(r.CRUDMapping.Create.PathTemplate): true,
		strings.TrimSpace(r.CRUDMapping.Read.PathTemplate):   true,
		strings.TrimSpace(r.CRUDMapping.Delete.PathTemplate): true,
	}
	if r.CRUDMapping.Update != nil {
		templates[strings.TrimSpace(r.CRUDMapping.Update.PathTemplate)] = true
	}
	out := make(map[string]string, len(override.PathParamTransforms))
	for _, placeholder := range sortedKeys(override.PathParamTransforms) {
		transform := override.PathParamTransforms[placeholder]
		ph := strings.Trim(strings.TrimSpace(placeholder), "{}")
		if transform != "slash_to_underscore" {
			warnPathParamTransform(r, placeholder, fmt.Sprintf("unknown transform %q (want slash_to_underscore)", transform), diags)
			continue
		}
		found := false
		for template := range templates {
			if template != "" && strings.Contains(template, "{"+ph+"}") {
				found = true
				break
			}
		}
		if !found {
			warnPathParamTransform(r, placeholder, fmt.Sprintf("placeholder %q appears in no CRUD path template of this resource", ph), diags)
			continue
		}
		out[ph] = transform
	}
	if len(out) > 0 {
		r.PathParamTransforms = out
	}
}

// applyResourceConditionalOverrides records the conditional_delete and
// etag_tracking overrides on the resource. An override that cannot take effect
// because the spec declares no matching conditional header is surfaced with a
// Warning instead of being silently ignored.
func applyResourceConditionalOverrides(r *ir.ResourceIR, override config.ResourceOverride, diags *diagnostics.Diagnostics) {
	switch override.ConditionalDelete {
	case "":
	case ir.ConditionalDeleteWhenRequired, ir.ConditionalDeleteAlways:
		r.ConditionalDelete = override.ConditionalDelete
		if r.CRUDMapping.Delete.IfMatch == "" && diags != nil {
			*diags = append(*diags, diagnostics.Diagnostic{
				Severity: diagnostics.Warning,
				Summary:  "conditional_delete override has no effect",
				Detail: fmt.Sprintf(
					"resource_overrides for %q sets conditional_delete: %s, but the resource's delete operation declares no If-Match header, so no conditional delete can be sent.",
					r.Name, override.ConditionalDelete,
				),
			})
		}
	default:
		if diags != nil {
			*diags = append(*diags, diagnostics.Diagnostic{
				Severity: diagnostics.Warning,
				Summary:  "unknown conditional_delete value",
				Detail: fmt.Sprintf(
					"resource_overrides for %q sets conditional_delete: %q; want when_required or always. The override is ignored.",
					r.Name, override.ConditionalDelete,
				),
			})
		}
	}
	if override.ETagTracking != nil {
		r.ETagTrackingDisabled = !*override.ETagTracking
		declared := r.CRUDMapping.Delete.IfMatch != "" || (r.CRUDMapping.Update != nil && r.CRUDMapping.Update.IfMatch != "")
		if !declared && diags != nil {
			*diags = append(*diags, diagnostics.Diagnostic{
				Severity: diagnostics.Warning,
				Summary:  "etag_tracking override has no effect",
				Detail: fmt.Sprintf(
					"resource_overrides for %q sets etag_tracking: %t, but neither the resource's update nor its delete operation declares an If-Match header, so the resource has no ETag to track.",
					r.Name, *override.ETagTracking,
				),
			})
		}
	}
}

// warnPathParamTransform emits a fail-loud Warning for a path_param_transforms
// entry that cannot be applied.
func warnPathParamTransform(r *ir.ResourceIR, placeholder, detail string, diags *diagnostics.Diagnostics) {
	if diags == nil {
		return
	}
	*diags = diags.Append(diagnostics.Diagnostic{
		Severity: diagnostics.Warning,
		Summary:  "path_param_transforms override cannot be applied",
		Detail:   fmt.Sprintf("Resource %q: path_param_transforms %q: %s", r.Name, placeholder, detail),
	})
}

// warnPathParamOverride emits a fail-loud Warning for a path_params mapping
// entry that cannot be applied.
func warnPathParamOverride(r *ir.ResourceIR, op, placeholder, attr, detail string, diags *diagnostics.Diagnostics) {
	if diags == nil {
		return
	}
	*diags = diags.Append(diagnostics.Diagnostic{
		Severity: diagnostics.Warning,
		Summary:  "path_params override cannot be applied",
		Detail:   fmt.Sprintf("Resource %q: path_params.%s %q → %q: %s", r.Name, op, placeholder, attr, detail),
	})
}

// applyResourceReadCollectionPath records the override's read_collection_path
// on the resource's read mapping. A child resource's read is a parent GET whose
// response (after the envelope unwrap) nests the collection under a path (e.g.
// a port filter rule read via GET /portFilters/{portId}, whose response unwraps
// to {port, rules: {passRules, dropRules}} with the rules at "rules.*"); the
// generated read then selects the element whose identifier matches state
// instead of applying the whole parent. The read is a collection read by
// construction, so ResponseIsCollection is set alongside the path. A malformed
// path (empty segments, a wildcard in a non-final position) is surfaced
// fail-loud and the override is dropped so the generator never emits a
// navigation it cannot satisfy.
func applyResourceReadCollectionPath(r *ir.ResourceIR, override config.ResourceOverride, diags *diagnostics.Diagnostics) {
	path := strings.TrimSpace(override.ReadCollectionPath)
	if path == "" {
		return
	}
	if !validCollectionPath(path) {
		if diags != nil {
			*diags = diags.Append(diagnostics.Diagnostic{
				Severity: diagnostics.Warning,
				Summary:  "read_collection_path override cannot be applied",
				Detail: fmt.Sprintf(
					"Resource %q: read_collection_path %q must be a dot-separated path with a wildcard only in the final segment (e.g. \"rules.*\").",
					r.Name, path,
				),
			})
		}
		return
	}
	r.CRUDMapping.Read.NestedCollectionPath = path
	r.CRUDMapping.Read.ResponseIsCollection = true
	// The child-resource state shape (create-body attributes plus folded path
	// parameters) is only derived for override-created resources, where the API
	// layer receives the path before the schema is built. An inferred resource
	// keeps its read-response-derived schema even though the generated read now
	// applies a nested child element to it — a silent shape mismatch. Warn so
	// the practitioner promotes the resource deliberately (generate_resource:
	// true) instead of discovering the mismatch at plan time.
	if !r.OverrideCreated && diags != nil {
		*diags = diags.Append(diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  "read_collection_path on an inferred resource keeps the read-response state shape",
			Detail: fmt.Sprintf(
				"Resource %q: read_collection_path %q selects a nested element whose shape comes from the create request body, but this resource was inferred, so its schema was derived from the parent read response. Recreate it with generate_resource: true (and its CRUD operations) so the schema, folded path parameters, and read stay consistent.",
				r.Name, path,
			),
		})
	}
}

// ValidReadCollectionPath reports whether a read_collection_path is well-formed:
// a non-empty dot-separated path whose segments are non-empty and whose wildcard
// ("*"), if any, appears only in the final segment. It is exported so the API
// layer can validate the override at resource-creation time (the malformed path
// must never reach the generator, which would silently emit a navigation that
// always resolves to "removed").
func ValidReadCollectionPath(path string) bool {
	return validCollectionPath(path)
}

// validCollectionPath reports whether a read_collection_path is well-formed: a
// non-empty dot-separated path whose segments are non-empty and whose wildcard
// ("*"), if any, appears only in the final segment.
func validCollectionPath(path string) bool {
	segs := strings.Split(path, ".")
	if len(segs) == 0 {
		return false
	}
	for i, seg := range segs {
		if seg == "" {
			return false
		}
		if seg == "*" && i != len(segs)-1 {
			return false
		}
	}
	return true
}

// applyResourceImportFormatOverride makes the resource importable with the
// configured format, if the resource can be read and each name in the format is
// an attribute that can hold a part of the import ID. Otherwise the import
// would always fail, so the format is ignored and reported.
func applyResourceImportFormatOverride(r *ir.ResourceIR, override config.ResourceOverride, diags *diagnostics.Diagnostics) {
	format := strings.TrimSpace(override.ImportFormat)
	if format == "" {
		return
	}
	resolved, reason := resolveImportFormat(r, format)
	if reason != "" {
		warnOverride(diags, fmt.Sprintf("import_format %q on resource %q is ignored", format, r.Name), reason)
		return
	}
	if attrs := importFormatAttrs(resolved); len(attrs) == 1 && r.IDAttribute != "" && attrs[0] != r.IDAttribute {
		warnOverride(diags, fmt.Sprintf("import_format %q on resource %q is replaced by id_attribute", format, r.Name),
			fmt.Sprintf("An import ID with one part is stored in the identifier, which is %q, not in %q. Change id_attribute or import_format so that they agree.", r.IDAttribute, attrs[0]))
		resolved = "{" + r.IDAttribute + "}"
	}
	r.ImportIDFormat = resolved
	warnComputedOnlyImportTarget(r, override, resolved, diags)
	// Afterwards, only parameters that could not be added still warn.
	extendImportFormatWithRequiredReadParams(r, diags)
	// Without a read there is no GET-by-ID path to support import.
	if r.CRUDMapping.Read.Method != "" || r.CRUDMapping.Read.PathTemplate != "" {
		r.Importable = true
	}
}

// resolveImportFormat replaces the names in an import format by those of the
// attributes they mean. A name can also be that of a path parameter of the
// read, as in a format copied from the path.
func resolveImportFormat(r *ir.ResourceIR, format string) (resolved, reason string) {
	if !strings.Contains(format, "{") {
		format = "{" + strings.Trim(format, "/") + "}"
	}
	for _, name := range importFormatAttrs(format) {
		attr, why := identifyingAttribute(r, name)
		if why != "" && slices.Contains(PathPlaceholders(r.CRUDMapping.Read.PathTemplate), name) {
			target := r.CRUDMapping.Read.PathBindings[name]
			if target == "" {
				target = r.IDAttribute
			}
			if target == "" {
				target = "id"
			}
			attr, why = identifyingAttribute(r, target)
		}
		if why != "" {
			return "", why
		}
		format = strings.Replace(format, "{"+name+"}", "{"+attr+"}", 1)
	}
	return format, ""
}

// extendImportFormatWithRequiredReadParams appends the read operation's
// required query parameters to the import format when the format does not
// already populate them and the parameter maps to a user-settable schema
// attribute. The refresh that follows an import sends those parameters from
// state, so an import format that omits one (GigaVUE-FM's required clusterId
// query parameter, across dozens of resources) produces a read the API
// rejects with an empty value. Auto-extending keeps the import usable
// without forcing every generator.yaml entry to spell the full cluster
// addressing; the extension is surfaced with an Info diagnostic, never
// silent. Parameters with no matching user-settable attribute are left to
// warnMissingRequiredReadParams — they need a config decision, not an
// invented attribute.
func extendImportFormatWithRequiredReadParams(r *ir.ResourceIR, diags *diagnostics.Diagnostics) {
	if r == nil || !strings.Contains(r.ImportIDFormat, "{") {
		// Brace-less formats are parsed as bare attribute words; appending a
		// braced segment would turn them into mixed static text, so leave them
		// to the fail-loud warning instead.
		if r != nil {
			warnMissingRequiredReadParams(r, r.ImportIDFormat, diags)
		}
		return
	}
	covered := map[string]bool{}
	for _, attr := range importFormatAttrs(r.ImportIDFormat) {
		covered[attr] = true
	}
	original := r.ImportIDFormat
	extended := original
	var added []string
	for _, p := range r.CRUDMapping.Read.QueryParams {
		if !p.Required {
			continue
		}
		attr := SanitizeAttributeName(p.Name)
		if covered[attr] || !hasUserSettableAttribute(r, attr) {
			continue
		}
		extended += "/{" + attr + "}"
		covered[attr] = true
		added = append(added, attr)
	}
	if len(added) == 0 {
		warnMissingRequiredReadParams(r, r.ImportIDFormat, diags)
		return
	}
	r.ImportIDFormat = extended
	if diags != nil {
		*diags = append(*diags, diagnostics.Diagnostic{
			Severity: diagnostics.Info,
			Summary:  "import format extended with required read parameters",
			Detail: fmt.Sprintf(
				"The import format on resource %q was extended from %q to %q so the read after import populates its required query parameter(s) (%s) instead of sending an empty value.",
				r.Name, original, r.ImportIDFormat, strings.Join(added, ", "),
			),
		})
	}
	warnMissingRequiredReadParams(r, r.ImportIDFormat, diags)
}

// hasUserSettableAttribute reports whether the resource schema has an attribute
// with the given name that the practitioner can set in configuration.
func hasUserSettableAttribute(r *ir.ResourceIR, name string) bool {
	for _, a := range r.Schema.Attributes {
		if a.Name == name {
			return a.Required || a.Optional
		}
	}
	return false
}

// warnComputedOnlyImportTarget reports an explicit id_attribute or import_format
// that targets a Computed-only attribute although allow_computed_import is
// false. The two contradict each other, and the more specific one applies.
func warnComputedOnlyImportTarget(r *ir.ResourceIR, override config.ResourceOverride, format string, diags *diagnostics.Diagnostics) {
	if diags == nil || r == nil || override.AllowComputedImport == nil || *override.AllowComputedImport {
		return
	}
	// A singleton resource (parameterless read) accepts any import ID — the
	// refresh repopulates the Computed-only target from the response — so a
	// Computed-only import target is not a friction signal there; the import
	// gate notes the placeholder semantics via its own Info diagnostic.
	if singletonResourceRead(r) {
		return
	}
	for _, attr := range importFormatAttrs(format) {
		for _, a := range r.Schema.Attributes {
			if a.Name == attr && a.ComputedOnly() {
				*diags = append(*diags, diagnostics.Diagnostic{
					Severity: diagnostics.Warning,
					Summary:  "import target is computed-only",
					Detail: fmt.Sprintf(
						"The import format %q on resource %q targets the attribute %q, which only the server assigns, although allow_computed_import is false. The format is used.",
						format, r.Name, attr,
					),
				})
			}
		}
	}
}

// singletonResourceRead reports whether the resource's read operation takes no
// path parameters and no required query/header parameters, so the refresh
// after import succeeds regardless of the import ID's value.
func singletonResourceRead(r *ir.ResourceIR) bool {
	read := r.CRUDMapping.Read
	if read.Method == "" && read.PathTemplate == "" {
		return false
	}
	if len(read.PathParams) > 0 {
		return false
	}
	for _, p := range read.QueryParams {
		if p.Required {
			return false
		}
	}
	for _, p := range read.HeaderParams {
		if p.Required {
			return false
		}
	}
	return true
}

// warnMissingRequiredReadParams surfaces a fail-loud warning when the explicit
// import format does not populate every required query/header parameter of the
// read operation: the refresh that follows import sends those parameters from
// state, and an unpopulated one leaves the request sending an empty value the
// API rejects (e.g. GigaVUE-FM's required clusterId query parameter).
func warnMissingRequiredReadParams(r *ir.ResourceIR, format string, diags *diagnostics.Diagnostics) {
	if diags == nil || r == nil {
		return
	}
	covered := map[string]bool{}
	for _, attr := range importFormatAttrs(format) {
		covered[attr] = true
	}
	for _, p := range r.CRUDMapping.Read.QueryParams {
		if !p.Required {
			continue
		}
		if covered[SanitizeAttributeName(p.Name)] {
			continue
		}
		*diags = append(*diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  "import format omits a required read parameter",
			Detail: fmt.Sprintf(
				"The import format %q on resource %q does not populate the required read query parameter %q; the read after import will send an empty value. Extend the import format with the corresponding attribute (e.g. {%s}).",
				format, r.Name, p.Name, SanitizeAttributeName(p.Name),
			),
		})
	}
}

// importFormatAttrs extracts the brace-enclosed attribute names from an import
// format string (e.g. "{slot_id}:{cluster_id}" → ["slot_id", "cluster_id"]).
func importFormatAttrs(format string) []string {
	var attrs []string
	start := -1
	for i, c := range format {
		switch c {
		case '{':
			start = i + 1
		case '}':
			if start >= 0 && start < i {
				attrs = append(attrs, format[start:i])
			}
			start = -1
		}
	}
	return attrs
}

func applyResourceTimeoutOverride(r *ir.ResourceIR, override config.ResourceOverride) {
	if override.Timeouts != nil {
		r.Timeouts = timeoutConfigFromOverride(override.Timeouts)
	}
}

// applyResourceStateUpgradeOverride propagates the configured schema_version and
// state_upgrades from a resource override onto the resource IR. Without this
// propagation, hasStateUpgrades (pkg/generator/state_upgrade.go) is always false
// in production and no UpgradeState method is ever emitted — the state-upgrade
// generator is exercised only by direct-IR tests. The schema_version is copied
// unconditionally (an explicit 0 is a no-op), and each StateUpgradeConfig is
// converted to a StateUpgradeIR preserving FromVersion and attribute Renames.
func applyResourceStateUpgradeOverride(r *ir.ResourceIR, override config.ResourceOverride) {
	if override.SchemaVersion > 0 {
		r.SchemaVersion = override.SchemaVersion
	}
	if len(override.StateUpgrades) == 0 {
		return
	}
	upgrades := make([]ir.StateUpgradeIR, 0, len(override.StateUpgrades))
	for _, su := range override.StateUpgrades {
		var renames map[string]string
		if len(su.Renames) > 0 {
			renames = make(map[string]string, len(su.Renames))
			for oldName, newName := range su.Renames {
				renames[oldName] = newName
			}
		}
		var blockRenames map[string]string
		if len(su.BlockRenames) > 0 {
			blockRenames = make(map[string]string, len(su.BlockRenames))
			for oldName, newName := range su.BlockRenames {
				blockRenames[oldName] = newName
			}
		}
		upgrades = append(upgrades, ir.StateUpgradeIR{
			FromVersion:       su.From,
			Renames:           renames,
			BlockRenames:      blockRenames,
			AddedAttributes:   append([]string(nil), su.AddedAttributes...),
			AddedBlocks:       append([]string(nil), su.AddedBlocks...),
			RemovedAttributes: append([]string(nil), su.RemovedAttributes...),
			RemovedBlocks:     append([]string(nil), su.RemovedBlocks...),
		})
	}
	r.StateUpgrades = upgrades
}

func applyResourceAttributeOverrides(r *ir.ResourceIR, override config.ResourceOverride, diags *diagnostics.Diagnostics) error {
	// Before force_new, which treats write-only attributes differently.
	if len(override.WriteOnlyAttributes) > 0 {
		addWriteOnlyAttributes(&r.Schema, override.WriteOnlyAttributes, r.Name, diags)
	}
	if len(override.ForceNew) > 0 {
		applyForceNewOverride(&r.Schema, override.ForceNew, r.Name, diags)
	}
	if err := applyFlagOverride(r, override.ComputedAttributes, "computed", diags); err != nil {
		return err
	}
	// After computed_attributes so an attribute that override makes Computed
	// can also be listed here.
	if len(override.UseStateForUnknown) > 0 {
		applyUseStateForUnknownOverride(&r.Schema, override.UseStateForUnknown, r.Name, diags)
	}
	if err := applyFlagOverride(r, override.SensitiveAttributes, "sensitive", diags); err != nil {
		return err
	}
	applyExcludeOverride(r, override.ExcludeAttributes, diags)
	return nil
}

// isAttributePath reports whether an entry addresses one attribute by its path
// ("owner.email") rather than every attribute of a name.
func isAttributePath(entry string) bool {
	return strings.ContainsAny(entry, ".[")
}

// applyFlagOverride applies a computed_attributes or sensitive_attributes
// override. A bare name matches at every depth, a path one attribute. An entry
// that matches nothing is reported: the practitioner would believe, for
// example, that a secret is redacted.
func applyFlagOverride(r *ir.ResourceIR, entries []string, flag string, diags *diagnostics.Diagnostics) error {
	ctx := &computedOverrideContext{resourceName: r.Name, diags: diags}
	var names []string
	for _, entry := range entries {
		if isAttributePath(entry) {
			attr, reason := resolveAttributePath(&r.Schema, entry)
			if attr == nil {
				warnOverride(diags, flag+"_attributes entry matched no attribute",
					fmt.Sprintf("The %s_attributes entry %q on resource %q %s.", flag, entry, r.Name, reason))
				continue
			}
			if err := mutateAttributeFlag(attr, flag, splitAttributePath(entry), ctx); err != nil {
				return err
			}
			continue
		}
		if known := allNames(&r.Schema); !slices.ContainsFunc(known, func(n string) bool { return attributeNameMatches(n, entry) }) {
			warnOverride(diags, flag+"_attributes entry matched no attribute",
				fmt.Sprintf("The %s_attributes entry %q on resource %q matches no attribute at any depth.%s", flag, entry, r.Name, DidYouMean(entry, known)))
			continue
		}
		names = append(names, entry)
	}
	if len(names) == 0 {
		return nil
	}
	return setAttributeFlagAtPath(&r.Schema, names, flag, nil, ctx)
}

// allNames returns the names of the attributes and blocks of a schema at every
// depth, each one once.
func allNames(obj *ir.ObjectSchemaIR) []string {
	var names []string
	seen := make(map[string]bool)
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	var visitObject func(attrs []ir.AttributeIR, blocks []ir.BlockIR)
	var visit func(schema *ir.SchemaIR)
	visit = func(schema *ir.SchemaIR) {
		visitObject(schema.Attributes, schema.Blocks)
		if schema.Collection != nil {
			visit(&schema.Collection.ElementType)
		}
		if schema.Union != nil {
			for i := range schema.Union.Variants {
				visit(&schema.Union.Variants[i])
			}
		}
	}
	visitObject = func(attrs []ir.AttributeIR, blocks []ir.BlockIR) {
		for i := range attrs {
			add(attrs[i].Name)
			visit(&attrs[i].Schema)
		}
		for i := range blocks {
			add(blocks[i].Name)
			visitObject(blocks[i].Schema.Attributes, blocks[i].Schema.Blocks)
		}
	}
	visitObject(obj.Attributes, obj.Blocks)
	return names
}

// applyExcludeOverride removes attributes from a resource. A bare name matches
// at every depth, a path one attribute. An attribute that the requests need for
// their URL cannot be removed, because the resource would not work without it.
func applyExcludeOverride(r *ir.ResourceIR, entries []string, diags *diagnostics.Diagnostics) {
	needed := requestAttributes(r)
	var names, applied []string
	for _, entry := range entries {
		warn := func(detail string) {
			warnOverride(diags, fmt.Sprintf("exclude_attributes entry %q on resource %q is ignored", entry, r.Name), detail)
		}
		path := splitAttributePath(entry)
		if len(path) == 0 {
			continue
		}
		if i := matchAttributeIndex(r.Schema.Attributes, path[0]); len(path) == 1 && i >= 0 {
			attr := r.Schema.Attributes[i]
			if needed[attr.Name] {
				warn(fmt.Sprintf("The URLs of the resource's requests contain the value of %q. To exclude a nested attribute of that name, use its path.", attr.Name))
				continue
			}
			if attr.Required && !attr.PathParam {
				warnOverride(diags, fmt.Sprintf("exclude_attributes removes %q from resource %q, which the API requires", attr.Name, r.Name),
					"Requests are sent without it. Unless the API has a default that the spec does not mention, it will reject them.")
			}
		}
		if isAttributePath(entry) {
			if !removeAttributePath(&r.Schema, path) {
				_, reason := resolveAttributePath(&r.Schema, entry)
				warn("It " + reason + ".")
				continue
			}
		} else {
			if known := allNames(&r.Schema); !slices.ContainsFunc(known, func(n string) bool { return attributeNameMatches(n, entry) }) {
				warn("It matches no attribute at any depth." + DidYouMean(entry, known))
				continue
			}
			names = append(names, entry)
		}
		applied = append(applied, entry)
	}
	if len(names) > 0 {
		excludeAttributesAtPath(&r.Schema, names)
	}
	if len(applied) > 0 {
		// Record the exclusion so the config generator can re-emit the override
		// on round-trip; the attributes themselves are gone from Schema.
		r.ExcludedAttributes = applied
	}
}

// removeAttributePath removes the attribute or block at path and reports
// whether there was one.
func removeAttributePath(obj *ir.ObjectSchemaIR, path []string) bool {
	attrs, blocks := &obj.Attributes, &obj.Blocks
	for len(path) > 1 {
		if i := matchAttributeIndex(*attrs, path[0]); i >= 0 {
			nested := &(*attrs)[i].Schema
			for nested.Collection != nil {
				nested = &nested.Collection.ElementType
			}
			attrs, blocks = &nested.Attributes, &nested.Blocks
		} else if i := matchBlockIndex(*blocks, path[0]); i >= 0 {
			nested := &(*blocks)[i].Schema
			attrs, blocks = &nested.Attributes, &nested.Blocks
		} else {
			return false
		}
		path = path[1:]
	}
	if i := matchAttributeIndex(*attrs, path[0]); i >= 0 {
		*attrs = slices.Delete(*attrs, i, i+1)
		return true
	}
	if i := matchBlockIndex(*blocks, path[0]); i >= 0 {
		*blocks = slices.Delete(*blocks, i, i+1)
		return true
	}
	return false
}

// requestAttributes returns the names of the attributes whose values the URLs
// and the required parameters of the resource's requests are made of.
func requestAttributes(r *ir.ResourceIR) map[string]bool {
	needed := make(map[string]bool)
	identifier := r.IDAttribute
	if identifier == "" {
		identifier = "id"
	}
	steps := map[*ir.OperationMappingIR]string{&r.CRUDMapping.Create: "create", &r.CRUDMapping.Read: "read", &r.CRUDMapping.Delete: "delete"}
	if r.CRUDMapping.Update != nil {
		steps[r.CRUDMapping.Update] = "update"
	}
	for _, m := range crudMappings(r) {
		for _, placeholder := range PathPlaceholders(m.PathTemplate) {
			name := placeholderAttribute(r, steps[m], m, placeholder)
			if name == "" {
				name = identifier
			}
			needed[name] = true
		}
		for _, params := range [][]ir.ParamIR{m.QueryParams, m.HeaderParams, m.CookieParams} {
			for _, p := range params {
				if p.Required {
					needed[SanitizeAttributeName(p.Name)] = true
				}
			}
		}
	}
	for _, bound := range r.PathParamOverrides {
		for _, name := range bound {
			needed[name] = true
		}
	}
	return needed
}

// placeholderAttribute returns the name of the attribute that fills a
// placeholder in the path of m, the operation of step, or "" if it is the
// identifier. It goes in the order of the generator's resolvePathSubstitution.
func placeholderAttribute(r *ir.ResourceIR, step string, m *ir.OperationMappingIR, placeholder string) string {
	if name, ok := r.PathParamOverrides[step][placeholder]; ok {
		return name
	}
	if name := m.PathBindings[placeholder]; name != "" {
		return name
	}
	if i := slices.IndexFunc(r.Schema.Attributes, func(a ir.AttributeIR) bool { return a.PathPlaceholder == placeholder }); i >= 0 {
		return r.Schema.Attributes[i].Name
	}
	if i := slices.IndexFunc(r.Schema.Attributes, func(a ir.AttributeIR) bool { return a.Name == placeholder || a.WireName == placeholder }); i >= 0 {
		return r.Schema.Attributes[i].Name
	}
	return ""
}

// applyForceNewOverride marks the attributes named by a force_new override as
// requiring replacement. Unlike the computed/sensitive overrides, force_new is
// scoped: a bare name ("name") matches a top-level attribute only, and a nested
// attribute is addressed with a path ("items[].name" or "items.name"). Matching
// a bare name at every depth made a nested, optional `items[].name` force the
// whole resource to be replaced whenever a list item was added, renamed or
// reordered. An entry that resolves to no attribute is surfaced as a Warning
// rather than silently ignored. A write-only attribute can also be named by
// its _wo or _wo_version name. Terraform plans no value for it, so its version
// forces replacement instead (ApplyWriteOnlyAttributes).
func applyForceNewOverride(obj *ir.ObjectSchemaIR, entries []string, resourceName string, diags *diagnostics.Diagnostics) {
	for _, entry := range entries {
		attr, reason := resolveAttributePath(obj, entry)
		if attr == nil {
			attr = writeOnlyAttributeNamed(obj, entry)
		}
		if attr != nil {
			// For a write-only attribute, ApplyWriteOnlyAttributes moves the
			// flag to its <name>_wo_version.
			attr.ForceNew = true
			continue
		}
		if diags != nil {
			*diags = append(*diags, diagnostics.Diagnostic{
				Severity: diagnostics.Warning,
				Summary:  "force_new entry matched no attribute",
				Detail: fmt.Sprintf(
					"The force_new entry %q on resource %q %s. A bare name matches a top-level attribute only; address a nested attribute with a path such as \"items[].name\".",
					entry, resourceName, reason,
				),
			})
		}
	}
}

// writeOnlyAttributeNamed returns the write-only attribute that entry names by
// one of the names that ApplyWriteOnlyAttributes gives it and its version
// later ("ttl_days_wo" and "ttl_days_wo_version" for "ttl_days"), or nil.
func writeOnlyAttributeNamed(obj *ir.ObjectSchemaIR, entry string) *ir.AttributeIR {
	for _, suffix := range []string{"_wo_version", "_wo"} {
		base, ok := strings.CutSuffix(strings.TrimSpace(entry), suffix)
		if !ok {
			continue
		}
		if attr, _ := resolveAttributePath(obj, base); attr != nil && attr.WriteOnly {
			return attr
		}
	}
	return nil
}

// applyUseStateForUnknownOverride adds a UseStateForUnknown plan modifier to
// each attribute a use_state_for_unknown override names (scoped like
// force_new). The modifier only affects Computed attributes — it copies the
// prior state value into the plan when the value would otherwise be unknown —
// so an entry naming a non-Computed attribute, or matching nothing, is
// surfaced as a Warning instead of silently doing nothing.
func applyUseStateForUnknownOverride(obj *ir.ObjectSchemaIR, entries []string, resourceName string, diags *diagnostics.Diagnostics) {
	warn := func(summary, detail string) {
		if diags != nil {
			*diags = append(*diags, diagnostics.Diagnostic{Severity: diagnostics.Warning, Summary: summary, Detail: detail})
		}
	}
	for _, entry := range entries {
		attr, reason := resolveAttributePath(obj, entry)
		if attr == nil {
			warn("use_state_for_unknown entry matched no attribute", fmt.Sprintf(
				"The use_state_for_unknown entry %q on resource %q %s. A bare name matches a top-level attribute only; address a nested attribute with a path such as \"items[].id\".",
				entry, resourceName, reason))
			continue
		}
		if !attr.Computed {
			warn("use_state_for_unknown entry names a non-computed attribute", fmt.Sprintf(
				"The use_state_for_unknown entry %q on resource %q names an attribute that is not Computed; UseStateForUnknown only affects values the provider computes, so the entry is ignored.",
				entry, resourceName))
			continue
		}
		if !hasPlanModifier(attr.PlanModifiers, ir.PlanModifierTypeUseStateForUnknown) {
			attr.PlanModifiers = append(attr.PlanModifiers, ir.PlanModifierIR{Type: ir.PlanModifierTypeUseStateForUnknown})
		}
	}
}

// hasPlanModifier reports whether pms already carries a modifier of type typ.
func hasPlanModifier(pms []ir.PlanModifierIR, typ string) bool {
	for _, pm := range pms {
		if pm.Type == typ {
			return true
		}
	}
	return false
}

// resolveAttributePath returns the attribute a scoped override entry addresses.
// The entry is a dot-separated path of attribute (or block) names; a segment
// may carry a "[]" suffix to mark that it steps into a list/set/map element,
// which is accepted for readability but not required ("items[].name" and
// "items.name" are equivalent). Each segment is matched like the other
// attribute overrides (case- and underscore-insensitive, an exact name winning
// over a fuzzy one) against the current nesting level only. When no attribute
// matches, the returned reason explains why for the diagnostic.
func resolveAttributePath(obj *ir.ObjectSchemaIR, entry string) (*ir.AttributeIR, string) {
	segments := splitAttributePath(entry)
	if obj == nil || len(segments) == 0 {
		return nil, "is empty"
	}
	attrs, blocks := &obj.Attributes, &obj.Blocks
	for i, seg := range segments {
		last := i == len(segments)-1
		if idx := matchAttributeIndex(*attrs, seg); idx >= 0 {
			attr := &(*attrs)[idx]
			if last {
				return attr, ""
			}
			nested := &attr.Schema
			for nested.Collection != nil {
				nested = &nested.Collection.ElementType
			}
			attrs, blocks = &nested.Attributes, &nested.Blocks
			continue
		}
		if idx := matchBlockIndex(*blocks, seg); idx >= 0 {
			if last {
				return nil, fmt.Sprintf("names the block %q, not an attribute", seg)
			}
			block := &(*blocks)[idx]
			attrs, blocks = &block.Schema.Attributes, &block.Schema.Blocks
			continue
		}
		if i == 0 {
			return nil, fmt.Sprintf("has no top-level attribute %q", seg)
		}
		return nil, fmt.Sprintf("has no attribute %q under %q", seg, strings.Join(segments[:i], "."))
	}
	return nil, "is empty"
}

// splitAttributePath splits a scoped override entry into its segments,
// dropping "[]" element markers and empty segments.
func splitAttributePath(entry string) []string {
	parts := strings.Split(strings.TrimSpace(entry), ".")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(p), "[]"))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// matchAttributeIndex returns the index of the attribute at this level that
// name addresses: an exact (case-insensitive) match first, then the first
// underscore-insensitive match. It returns -1 when none matches.
func matchAttributeIndex(attrs []ir.AttributeIR, name string) int {
	for i := range attrs {
		if exactAttributeName(attrs[i].Name, name) {
			return i
		}
	}
	for i := range attrs {
		if attributeNameMatches(attrs[i].Name, name) {
			return i
		}
	}
	return -1
}

// matchBlockIndex is matchAttributeIndex for blocks.
func matchBlockIndex(blocks []ir.BlockIR, name string) int {
	for i := range blocks {
		if exactAttributeName(blocks[i].Name, name) {
			return i
		}
	}
	for i := range blocks {
		if attributeNameMatches(blocks[i].Name, name) {
			return i
		}
	}
	return -1
}

// excludeAttributesAtPath removes every attribute whose name matches one of the
// supplied target names, at any nesting depth. Matching mirrors
// setAttributeFlagAtPath: case-insensitive and underscore-insensitive, with an
// exact-name match winning over the fuzzy match so an entry for "user_name"
// does not also claim a distinct "username" attribute. Removing an
// attribute drops it from the generated model, so the create/update body omits
// it and the read ignores it — the mechanism a child resource uses to stop the
// parent from exposing a nested collection it manages separately (e.g.
// port_filter's "rules" once port_filter_rule owns the rules).
func excludeAttributesAtPath(obj *ir.ObjectSchemaIR, names []string) {
	if obj == nil {
		return
	}
	exactIndex := exactNameIndex(obj.Attributes, names)
	kept := obj.Attributes[:0]
	for i := range obj.Attributes {
		excluded := false
		for _, n := range names {
			if !attributeNameMatches(obj.Attributes[i].Name, n) {
				continue
			}
			if j, ok := exactIndex[n]; ok && j != i {
				continue // a distinct exact match claims this entry
			}
			excluded = true
			break
		}
		if excluded {
			continue
		}
		kept = append(kept, obj.Attributes[i])
	}
	obj.Attributes = kept

	// A block whose own name matches is dropped entirely, with the same
	// exact-name-wins disambiguation as attributes — a nested collection
	// rendered as a block (legacy nesting mode) must leave the parent's schema
	// just as completely as one rendered as an attribute.
	exactBlockIndex := exactBlockNameIndex(obj.Blocks, names)
	keptBlocks := obj.Blocks[:0]
	for i := range obj.Blocks {
		excluded := false
		for _, n := range names {
			if !attributeNameMatches(obj.Blocks[i].Name, n) {
				continue
			}
			if j, ok := exactBlockIndex[n]; ok && j != i {
				continue // a distinct exact match claims this entry
			}
			excluded = true
			break
		}
		if excluded {
			continue
		}
		keptBlocks = append(keptBlocks, obj.Blocks[i])
	}
	obj.Blocks = keptBlocks

	for j := range obj.Blocks {
		excludeAttributesAtPath(&obj.Blocks[j].Schema, names)
	}
	for i := range obj.Attributes {
		excludeAttributesRecursiveSchema(&obj.Attributes[i].Schema, names)
	}
}

// excludeAttributesRecursiveSchema applies excludeAttributesAtPath to every
// nested schema node reachable from schema, mirroring
// setAttributeFlagRecursiveSchema's traversal so an exclusion reaches the same
// nodes a computed/sensitive/force_new override does.
func excludeAttributesRecursiveSchema(schema *ir.SchemaIR, names []string) {
	if schema == nil {
		return
	}
	if len(schema.Attributes) > 0 || len(schema.Blocks) > 0 {
		obj := ir.ObjectSchemaIR{
			Attributes:        schema.Attributes,
			Blocks:            schema.Blocks,
			DependentRequired: schema.DependentRequired,
		}
		excludeAttributesAtPath(&obj, names)
		schema.Attributes = obj.Attributes
		schema.Blocks = obj.Blocks
	}

	recurse := func(children ...*ir.SchemaIR) {
		for _, c := range children {
			if c == nil {
				continue
			}
			excludeAttributesRecursiveSchema(c, names)
		}
	}

	var children []*ir.SchemaIR
	if schema.Collection != nil {
		children = append(children, &schema.Collection.ElementType)
	}
	if schema.Union != nil {
		for i := range schema.Union.Variants {
			children = append(children, &schema.Union.Variants[i])
		}
	}
	children = append(children, schema.Not, schema.IfSchema, schema.ThenSchema, schema.ElseSchema)
	for _, dep := range schema.DependentSchemas {
		children = append(children, dep)
	}
	for _, pp := range schema.PatternProperties {
		children = append(children, pp)
	}
	children = append(children, schema.PropertyNames, schema.UnevaluatedProperties)
	recurse(children...)
}

// computedOverrideContext carries the warning channel for a computed_attributes
// override: a request-input attribute that is Required keeps its Required
// semantics (the request needs a practitioner-supplied value), so applying the
// computed flag to it is refused and surfaced rather than silently breaking the
// generated request.
type computedOverrideContext struct {
	resourceName string
	diags        *diagnostics.Diagnostics
}

// setAttributeFlagAtPath sets the flag on matching attributes at any depth: the
// object's own attributes and blocks, plus every nested schema reachable from
// an attribute (nested object/list/set attributes, union variants, conditional
// and dependent schemas). Without the nested-attribute recursion an override
// like computed_attributes: ["nested_field"] for a field nested under an object
// attribute matched nothing and returned nil silently.
func setAttributeFlagAtPath(obj *ir.ObjectSchemaIR, names []string, flag string, path []string, computed *computedOverrideContext) error {
	if obj == nil {
		return nil
	}

	exactIndex := exactNameIndex(obj.Attributes, names)
	for i := range obj.Attributes {
		if err := applyAttributeFlag(&obj.Attributes[i], i, names, exactIndex, flag, path, computed); err != nil {
			return err
		}
	}

	for j := range obj.Blocks {
		if err := setAttributeFlagAtPath(&obj.Blocks[j].Schema, names, flag, append(path, obj.Blocks[j].Name), computed); err != nil {
			return err
		}
	}

	// Recurse into each attribute's schema so a name nested under an object
	// attribute, inside a list/set element, or under a union variant is reached.
	// This mirrors applyWriteOnlyRecursive's traversal (writeonly.go), which
	// already covers these nodes; the two walks must stay in step so every flag
	// override and the write-only pass behave identically on nested schemas.
	for i := range obj.Attributes {
		if err := setAttributeFlagRecursiveSchema(&obj.Attributes[i].Schema, names, flag, append(path, obj.Attributes[i].Name), computed); err != nil {
			return err
		}
	}
	return nil
}

// exactNameIndex maps each override entry to the index of the first attribute
// whose name is an exact (case-insensitive, underscores intact) match. An
// exact-name match wins over the underscore-insensitive fuzzy match: when
// "user_name" and "username" both exist as distinct attributes, an override
// entry for "user_name" must not also claim "username" (gigavuecore
// v3_user — the computed_attributes entry for the synthetic user_name id
// attribute also demoted the distinct create-required username, making the
// resource uncreatable). Fuzzy matching stays for entries whose spelling
// differs from the attribute only by underscores.
func exactNameIndex(attrs []ir.AttributeIR, names []string) map[string]int {
	exactIndex := make(map[string]int, len(names))
	for _, n := range names {
		if _, ok := exactIndex[n]; ok {
			continue
		}
		for i := range attrs {
			if exactAttributeName(attrs[i].Name, n) {
				exactIndex[n] = i
				break
			}
		}
	}
	return exactIndex
}

// exactBlockNameIndex is exactNameIndex for blocks: for each target name, the
// index of the block at this level that matches exactly (case-insensitive,
// underscore-sensitive — mirroring exactAttributeName). A name matches at most
// one block; the first exact match wins.
func exactBlockNameIndex(blocks []ir.BlockIR, names []string) map[string]int {
	exactIndex := make(map[string]int, len(names))
	for _, n := range names {
		if _, ok := exactIndex[n]; ok {
			continue
		}
		for i := range blocks {
			if exactAttributeName(blocks[i].Name, n) {
				exactIndex[n] = i
				break
			}
		}
	}
	return exactIndex
}

// UnchangedByFlag returns the names in names that, as entries of
// computed_attributes or sensitive_attributes, would only be for attributes of
// obj that has accepts, in the same order. Such entries are for attributes at
// any depth, so a name can also be the one of attributes that are not meant.
func UnchangedByFlag(obj ir.ObjectSchemaIR, names []string, has func(ir.AttributeIR) bool) []string {
	byKey := make(map[string][]string, len(names))
	for _, name := range names {
		key := normalizeAttributeName(name)
		byKey[key] = append(byKey[key], name)
	}
	changed := make(map[string]bool)
	checkLevel := func(attrs []ir.AttributeIR) {
		for i, attr := range attrs {
			candidates := byKey[normalizeAttributeName(attr.Name)]
			if len(candidates) == 0 || has(attr) {
				continue
			}
			exact := exactNameIndex(attrs, candidates)
			for _, name := range candidates {
				if j, ok := exact[name]; !ok || j == i {
					changed[name] = true
				}
			}
		}
	}
	var checkSchema func(s ir.SchemaIR)
	checkSchema = func(s ir.SchemaIR) {
		checkLevel(s.Attributes)
		for _, attr := range s.Attributes {
			checkSchema(attr.Schema)
		}
		for _, block := range s.Blocks {
			checkSchema(ir.SchemaIR{Attributes: block.Schema.Attributes, Blocks: block.Schema.Blocks})
		}
		if s.Collection != nil {
			checkSchema(s.Collection.ElementType)
		}
		if s.Union != nil {
			for _, variant := range s.Union.Variants {
				checkSchema(variant)
			}
		}
	}
	checkSchema(ir.SchemaIR{Attributes: obj.Attributes, Blocks: obj.Blocks})
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool { return changed[name] })
}

// applyAttributeFlag applies the flag to attr for the first names entry it
// matches (fuzzy), unless a distinct attribute holds that entry's exact match
// (exactIndex). The matched entry wins and the remaining entries are skipped,
// mirroring the pre-refactor single-break behavior.
func applyAttributeFlag(attr *ir.AttributeIR, attrIndex int, names []string, exactIndex map[string]int, flag string, path []string, computed *computedOverrideContext) error {
	for _, n := range names {
		if !attributeNameMatches(attr.Name, n) {
			continue
		}
		if j, ok := exactIndex[n]; ok && j != attrIndex {
			continue // a distinct exact match claims this entry
		}
		if err := mutateAttributeFlag(attr, flag, path, computed); err != nil {
			return err
		}
		break
	}
	return nil
}

// mutateAttributeFlag mutates a single attribute per the override flag.
func mutateAttributeFlag(attr *ir.AttributeIR, flag string, path []string, computed *computedOverrideContext) error {
	switch flag {
	case "computed":
		// Forcing an attribute Computed declares it server-managed.
		// The plugin framework forbids Computed together with Required
		// (a practitioner cannot be forced to supply a value the server
		// also populates), so clear Required when a computed_attributes
		// override claims a previously-Required attribute. Optional is
		// preserved: Optional+Computed is valid (the practitioner may
		// set the value and the server may also populate it).
		//
		// A request-input attribute that is Required is exempt:
		// the generated CRUD body sends its value (e.g. a required
		// query parameter like clusterId, or a required create-body
		// field), so making it Computed-only would leave the request
		// sending a value the practitioner can never supply and break
		// create and import. The override is refused for that
		// attribute and surfaced with a Warning instead of silently
		// breaking the request.
		if attr.RequestInput && attr.Required {
			if computed != nil && computed.diags != nil {
				pathStr := strings.Join(path, ".")
				if pathStr == "" {
					pathStr = "<root>"
				}
				*computed.diags = append(*computed.diags, diagnostics.Diagnostic{
					Severity: diagnostics.Warning,
					Summary:  "computed_attributes override refused for a required request input",
					Detail: fmt.Sprintf(
						"The attribute %q on resource %q (path %q) is sent by the generated request with a required value, so marking it computed would make the resource uncreatable and unimportable. The computed_attributes entry is ignored for this attribute; remove it from generator.yaml or make the attribute optional in the spec.",
						attr.Name, computed.resourceName, pathStr,
					),
				})
			}
			return nil
		}
		attr.Computed = true
		attr.Required = false
	case "sensitive":
		attr.Sensitive = true
	case "force_new":
		attr.ForceNew = true
	default:
		pathStr := strings.Join(path, ".")
		if pathStr == "" {
			pathStr = "<root>"
		}
		return fmt.Errorf("unknown attribute flag %q for attribute %q (path: %q)", flag, attr.Name, pathStr)
	}
	return nil
}

// setAttributeFlagRecursiveSchema applies setAttributeFlagAtPath to every nested
// schema node reachable from schema: object schemas (attributes/blocks),
// collection element types, union variants, and the conditional/dependent/
// pattern/property-name/unevaluated nodes. It mirrors applyWriteOnlyRecursive so
// computed/sensitive/force_new overrides reach the same nodes write-only
// processing does.
func setAttributeFlagRecursiveSchema(schema *ir.SchemaIR, names []string, flag string, path []string, computed *computedOverrideContext) error {
	if schema == nil {
		return nil
	}

	if len(schema.Attributes) > 0 || len(schema.Blocks) > 0 {
		obj := ir.ObjectSchemaIR{
			Attributes:        schema.Attributes,
			Blocks:            schema.Blocks,
			DependentRequired: schema.DependentRequired,
		}
		if err := setAttributeFlagAtPath(&obj, names, flag, path, computed); err != nil {
			return err
		}
		schema.Attributes = obj.Attributes
		schema.Blocks = obj.Blocks
	}

	// recurse applies setAttributeFlagRecursiveSchema to each child node in turn,
	// returning the first error. Collecting the reachable children into a slice
	// keeps the per-node nil checks flat (one loop) instead of a chain of ifs, so
	// the function stays under the cognitive-complexity budget while covering the
	// same node set as applyWriteOnlyRecursive.
	recurse := func(children ...*ir.SchemaIR) error {
		for _, c := range children {
			if c == nil {
				continue
			}
			if err := setAttributeFlagRecursiveSchema(c, names, flag, path, computed); err != nil {
				return err
			}
		}
		return nil
	}

	var children []*ir.SchemaIR
	if schema.Collection != nil {
		children = append(children, &schema.Collection.ElementType)
	}
	if schema.Union != nil {
		for i := range schema.Union.Variants {
			children = append(children, &schema.Union.Variants[i])
		}
	}
	children = append(children, schema.Not, schema.IfSchema, schema.ThenSchema, schema.ElseSchema)
	for _, dep := range schema.DependentSchemas {
		children = append(children, dep)
	}
	for _, pp := range schema.PatternProperties {
		children = append(children, pp)
	}
	children = append(children, schema.PropertyNames, schema.UnevaluatedProperties)
	return recurse(children...)
}

func attributeNameMatches(attrName, target string) bool {
	return strings.EqualFold(normalizeAttributeName(attrName), normalizeAttributeName(target))
}

// normalizeAttributeName strips underscores and lowercases the name so that
// e.g. "createdAt" and "created_at" compare equal. This is intentionally a
// fuzzier comparison than ToSnakeCase: it is used for matching existing
// attributes, while ToSnakeCase produces the canonical Terraform attribute name
// for newly declared write-only attributes.
func normalizeAttributeName(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "_", "")
	return strings.ToLower(s)
}

// addWriteOnlyAttributes appends declared write-only attributes to the top-level
// resource schema. Attributes that already exist by the same normalized name are
// updated in place rather than duplicated. Existing Required, Computed,
// Validators, and PlanModifiers are preserved; only the write-only behavior,
// description, and sensitivity are overridden.
//
// An entry whose path is not just its name addresses a nested attribute, which
// has to exist.
func addWriteOnlyAttributes(obj *ir.ObjectSchemaIR, additions []config.WriteOnlyAttribute, resourceName string, diags *diagnostics.Diagnostics) {
	if obj == nil {
		return
	}

	for _, add := range additions {
		if path := splitAttributePath(add.Path); len(path) > 1 {
			attr, reason := resolveAttributePath(obj, add.Path)
			if attr == nil {
				warnOverride(diags, "write_only_attributes entry matched no attribute",
					fmt.Sprintf("The path %q of a write_only_attributes entry on resource %q %s.", add.Path, resourceName, reason))
				continue
			}
			if reason := allowWriteOnlyInside(obj, path[:len(path)-1], resourceName, diags); reason != "" {
				warnOverride(diags, "write_only_attributes entry is ignored",
					fmt.Sprintf("%q on resource %q cannot be write-only: %s.", add.Path, resourceName, reason))
				continue
			}
			makeWriteOnly(attr, add)
			continue
		}
		name := ToSnakeCase(strings.TrimSpace(add.Name))
		if name == "" {
			name = ToSnakeCase(strings.TrimSpace(add.Path))
		}
		if name == "" {
			continue
		}

		if existing := findAttributeIndex(obj.Attributes, name); existing >= 0 {
			makeWriteOnly(&obj.Attributes[existing], add)
			continue
		}

		if diags != nil {
			*diags = append(*diags, diagnostics.Diagnostic{
				Severity: diagnostics.Info,
				Summary:  fmt.Sprintf("write_only_attributes adds the attribute %q to resource %q", name, resourceName),
				Detail:   "The spec has no such attribute." + DidYouMean(name, siblingNames(obj.Attributes)),
			})
		}
		obj.Attributes = append(obj.Attributes, ir.AttributeIR{
			Name:        name,
			Description: add.Description,
			Schema:      ir.SchemaIR{Type: ir.TypeString},
			Optional:    true,
			WriteOnly:   true,
			Sensitive:   add.Sensitive,
		})
	}
}

// allowWriteOnlyInside makes the objects on a path able to contain a write-only
// attribute, or returns why they cannot. The framework allows none inside a
// Computed object or a set.
func allowWriteOnlyInside(obj *ir.ObjectSchemaIR, parents []string, resourceName string, diags *diagnostics.Diagnostics) string {
	var computed []*ir.AttributeIR
	for i := range parents {
		path := strings.Join(parents[:i+1], ".")
		parent, _ := resolveAttributePath(obj, path)
		switch {
		case parent == nil: // a block, which cannot be Computed
			continue
		case parent.Schema.Collection != nil && parent.Schema.Collection.Kind == ir.Set:
			return fmt.Sprintf("%q is a set", path)
		case parent.Computed && !parent.Optional:
			return fmt.Sprintf("%q cannot be configured", path)
		case parent.Computed:
			computed = append(computed, parent)
		}
	}
	for _, parent := range computed {
		parent.Computed = false
		if diags != nil {
			*diags = append(*diags, diagnostics.Diagnostic{
				Severity: diagnostics.Info,
				Summary:  fmt.Sprintf("%q on resource %q is no longer computed", parent.Name, resourceName),
				Detail:   "Terraform allows a write-only attribute only in an object that is not computed. When the configuration leaves the object out, the provider no longer fills it from the response.",
			})
		}
	}
	return ""
}

// makeWriteOnly turns an attribute into a write-only one. Its validators and
// plan modifiers are kept, and so is its description if the override has none.
func makeWriteOnly(attr *ir.AttributeIR, override config.WriteOnlyAttribute) {
	if strings.TrimSpace(override.Description) != "" {
		attr.Description = override.Description
	}
	attr.WriteOnly = true
	attr.Sensitive = override.Sensitive
	// The framework forbids WriteOnly together with Computed: an attribute that
	// the practitioner supplies cannot be read-only.
	attr.Computed = false
	if !attr.Required {
		attr.Optional = true
	}
}

func findAttributeIndex(attrs []ir.AttributeIR, name string) int {
	// An exact-name match (case-insensitive, underscores intact) wins over the
	// underscore-insensitive fuzzy match, for the same reason as in
	// setAttributeFlagAtPath: "user_name" and "username" are distinct
	// attributes, and an override entry must resolve to the one it names.
	for i, a := range attrs {
		if exactAttributeName(a.Name, name) {
			return i
		}
	}
	for i, a := range attrs {
		if attributeNameMatches(a.Name, name) {
			return i
		}
	}
	return -1
}

// exactAttributeName reports whether attrName and target are the same name
// ignoring case but keeping underscores, so distinct snake_case attributes
// (user_name vs username) do not collide.
func exactAttributeName(attrName, target string) bool {
	return strings.EqualFold(strings.TrimSpace(attrName), strings.TrimSpace(target))
}

func timeoutConfigFromOverride(override *config.TimeoutConfig) *ir.TimeoutConfigIR {
	if override == nil {
		return nil
	}

	cfg := &ir.TimeoutConfigIR{}
	if override.Create != nil {
		d := time.Duration(*override.Create)
		cfg.Create = &d
	}
	if override.Read != nil {
		d := time.Duration(*override.Read)
		cfg.Read = &d
	}
	if override.Update != nil {
		d := time.Duration(*override.Update)
		cfg.Update = &d
	}
	if override.Delete != nil {
		d := time.Duration(*override.Delete)
		cfg.Delete = &d
	}
	return cfg
}

// applyDatasourceOverrides applies datasource_overrides entries to matching data
// sources by source operation ID, falling back to name/type name matching.
func applyDatasourceOverrides(provider *ir.ProviderIR, overrides []config.DatasourceOverride, inferred map[string]string, diags *diagnostics.Diagnostics) {
	for _, override := range overrides {
		for i := range provider.DataSources {
			ds := &provider.DataSources[i]
			named := strings.TrimSpace(override.Operation) == "" && nameMatchesIdentity(override.Name, inferred["data source "+ds.Name])
			if !named && !DatasourceOverrideMatches(*ds, override) {
				continue
			}
			renameConstruct(&ds.Name, &ds.TypeName, &ds.FullName, override.DatasourceName, "datasource_name", diags)
			if strings.TrimSpace(override.Description) != "" {
				ds.Description = override.Description
			}
		}
	}
}

// DatasourceOverrideMatches reports whether a data source override targets ds.
func DatasourceOverrideMatches(ds ir.DataSourceIR, override config.DatasourceOverride) bool {
	if strings.TrimSpace(override.Operation) != "" {
		return operationMatches(ds.SourceOperation, ds.ReadMapping, override.Operation)
	}
	if strings.TrimSpace(override.Name) != "" {
		return nameMatchesIdentity(override.Name, ds.Name, ds.TypeName, ds.FullName)
	}
	return false
}

// applyActionOverrides applies action_overrides entries to matching actions by
// source operation ID, falling back to name/type name matching.
func applyActionOverrides(provider *ir.ProviderIR, overrides []config.ActionOverride, diags *diagnostics.Diagnostics) {
	for _, override := range overrides {
		for i := range provider.Actions {
			a := &provider.Actions[i]
			if !entityOperationMatches(a.SourceOperation, a.InvokeMapping, override.Operation, a.Name, a.TypeName, a.FullName) {
				continue
			}
			renameConstruct(&a.Name, &a.TypeName, &a.FullName, override.Name, "action name", diags)
			if strings.TrimSpace(override.Description) != "" {
				a.Description = override.Description
			}
			if override.ProgressMessages {
				a.ProgressMessages = true
			}
			if override.ModifyPlan {
				a.ModifyPlan = true
			}
		}
	}
}

// applyEphemeralOverrides applies ephemeral_resource_overrides entries to
// matching ephemeral resources by source operation ID, falling back to name/type
// name matching.
func applyEphemeralOverrides(provider *ir.ProviderIR, overrides []config.EphemeralOverride, diags *diagnostics.Diagnostics) {
	for _, override := range overrides {
		for i := range provider.EphemeralResources {
			e := &provider.EphemeralResources[i]
			if !entityOperationMatches(e.SourceOperation, e.OpenMapping, override.Operation, e.Name, e.TypeName, e.FullName) {
				continue
			}
			renameConstruct(&e.Name, &e.TypeName, &e.FullName, override.Name, "ephemeral resource name", diags)
			if strings.TrimSpace(override.Description) != "" {
				e.Description = override.Description
			}
			applyResultFields(e, override.ResultFields)
		}
	}
}

// applyListResourceOverrides applies list_resource_overrides entries to matching
// list resources. When an override specifies Operation, it matches by source
// operation first and falls back to the resource's name, type name, or full name.
// When only Resource is specified, matching is by name, type name, or full name.
func applyListResourceOverrides(provider *ir.ProviderIR, overrides []config.ListResourceOverride) {
	for _, override := range overrides {
		for i := range provider.ListResources {
			lr := &provider.ListResources[i]
			if !ListResourceOverrideMatches(*lr, override) {
				continue
			}
			if override.Pagination != nil {
				lr.PaginationOverride = PaginationFromConfig(override.Pagination)
			}
			if len(override.ConfigSchema) > 0 {
				applyListResourceConfigSchema(lr, override.ConfigSchema)
			}
		}
	}
}

// ListResourceOverrideMatches reports whether a list resource override targets
// lr.
func ListResourceOverrideMatches(lr ir.ListResourceIR, override config.ListResourceOverride) bool {
	if strings.TrimSpace(override.Operation) != "" {
		return entityOperationMatches(lr.SourceOperation, lr.ListMapping, override.Operation, lr.Name, lr.TypeName, lr.FullName)
	}
	if strings.TrimSpace(override.Resource) != "" {
		return nameMatchesIdentity(override.Resource, lr.Name, lr.TypeName, lr.FullName)
	}
	return false
}

func applyListResourceConfigSchema(lr *ir.ListResourceIR, overrides []config.ListConfigSchema) {
	for _, override := range overrides {
		name := ToSnakeCase(strings.TrimSpace(override.Name))
		if name == "" {
			continue
		}

		schema, typed := typeFromConfig(override.Type)
		if !typed {
			schema = ir.SchemaIR{Type: primitiveTypeFromConfig(override.Type)}
		}

		existing := findAttributeIndex(lr.ConfigSchema.Attributes, name)
		if existing >= 0 {
			// A type that the attribute already has must not remove the rest of
			// its schema, such as its allowed values, and neither must a type
			// that is omitted or that says too little.
			if attr := &lr.ConfigSchema.Attributes[existing]; typed && !hasType(attr.Schema, schema) {
				attr.Schema = schema
			}
			// See addWriteOnlyAttributes: an omitted `description` must not erase
			// the one the spec's parameter supplied.
			if strings.TrimSpace(override.Description) != "" {
				lr.ConfigSchema.Attributes[existing].Description = override.Description
			}
			// Optional is a *bool, so an omitted `optional:` key (nil) must
			// not overwrite the existing attribute's Required/Optional — a
			// description-only override would otherwise flip a spec-optional
			// filter to Required. Only an explicit `optional:` value changes it.
			if override.Optional != nil {
				lr.ConfigSchema.Attributes[existing].Required = !*override.Optional
				lr.ConfigSchema.Attributes[existing].Optional = *override.Optional
			}
			continue
		}

		// New attribute: an omitted `optional:` keeps the historical default of
		// Required (matching the pre-M-7 behavior for brand-new entries); only an
		// explicit `optional:` value changes it.
		required := true
		optional := false
		if override.Optional != nil {
			required = !*override.Optional
			optional = *override.Optional
		}
		lr.ConfigSchema.Attributes = append(lr.ConfigSchema.Attributes, ir.AttributeIR{
			Name:        name,
			Description: override.Description,
			Schema:      schema,
			Required:    required,
			Optional:    optional,
		})
	}
}

// applyResultFields applies result_fields to the result of an ephemeral
// resource: it changes the fields that exist and adds the others.
func applyResultFields(e *ir.EphemeralResourceIR, fields []config.ResultField) {
	for _, field := range fields {
		name := strings.TrimSpace(field.Name)
		if name == "" {
			continue
		}
		schema, typed := typeFromConfig(field.Type)
		if i := findAttributeIndex(e.ResultSchema.Attributes, name); i >= 0 {
			attr := &e.ResultSchema.Attributes[i]
			if typed && schema.Collection == nil && attr.Schema.Type != "" && attr.Schema.Type != schema.Type {
				attr.Schema.Type = schema.Type
			}
			attr.Sensitive = attr.Sensitive || field.Sensitive
			continue
		}
		if !typed {
			schema = ir.SchemaIR{Type: ir.TypeString}
		}
		e.ResultSchema.Attributes = append(e.ResultSchema.Attributes, ir.AttributeIR{
			Name:      SanitizeAttributeName(name),
			WireName:  name,
			Schema:    schema,
			Computed:  true,
			Sensitive: field.Sensitive,
		})
	}
	slices.SortStableFunc(e.ResultSchema.Attributes, func(a, b ir.AttributeIR) int { return strings.Compare(a.Name, b.Name) })
}

// hasType reports whether s has the type of typ, which typeFromConfig returned.
func hasType(s, typ ir.SchemaIR) bool {
	if typ.Collection == nil {
		return s.Collection == nil && s.Type == typ.Type
	}
	return s.Collection != nil && s.Collection.Kind == typ.Collection.Kind &&
		hasType(s.Collection.ElementType, typ.Collection.ElementType)
}

// typeFromConfig returns the schema that a type name in generator.yaml stands
// for: a primitive type, or a list, set or map of one ("list(string)"). ok is
// false for any other name, such as "object", which says too little.
func typeFromConfig(name string) (schema ir.SchemaIR, ok bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	for prefix, kind := range map[string]ir.CollectionKind{"list(": ir.List, "set(": ir.Set, "map(": ir.Map} {
		element, isKind := strings.CutPrefix(name, prefix)
		if !isKind {
			continue
		}
		inner, ok := typeFromConfig(strings.TrimSuffix(element, ")"))
		if !ok || inner.Collection != nil {
			return ir.SchemaIR{}, false
		}
		return ir.SchemaIR{Collection: &ir.CollectionType{Kind: kind, ElementType: inner}}, true
	}
	switch t := primitiveTypeFromConfig(name); t {
	case ir.TypeString, ir.TypeInt, ir.TypeFloat, ir.TypeBool:
		return ir.SchemaIR{Type: t}, true
	}
	return ir.SchemaIR{}, false
}

func primitiveTypeFromConfig(t string) ir.PrimitiveType {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "string":
		return ir.TypeString
	case "integer", "int":
		return ir.TypeInt
	case "number", "float":
		return ir.TypeFloat
	case "boolean", "bool":
		return ir.TypeBool
	case "null":
		return ir.TypeNull
	case "":
		return ir.TypeDynamic
	default:
		return ir.TypeDynamic
	}
}

// applyFunctionOverrides applies function_overrides entries to matching
// functions by source operation ID, falling back to name/type name matching.
func applyFunctionOverrides(provider *ir.ProviderIR, overrides []config.FunctionOverride, diags *diagnostics.Diagnostics) {
	for _, override := range overrides {
		for i := range provider.Functions {
			f := &provider.Functions[i]
			// Functions carry no method+path mapping in the IR, so the override
			// operation matches by operationId or name only.
			if !entityOperationMatches(f.SourceOperation, ir.OperationMappingIR{}, override.Operation, f.Name, f.TypeName, f.FullName) {
				continue
			}
			renameConstruct(&f.Name, &f.TypeName, &f.FullName, override.Name, "function name", diags)
			if schema, ok := typeFromConfig(override.ReturnType); ok {
				// Keep the shape of a return type that the name only summarizes.
				if f.ReturnType.Type != schema.Type || schema.Collection != nil {
					f.ReturnType = schema
				}
			}
		}
	}
}

// applyGlobalTimeouts fills in missing resource timeouts from the global
// timeout configuration. Individual timeout fields that are already set (e.g., from
// a per-resource override) are preserved; only unset fields are filled.
func applyGlobalTimeouts(provider *ir.ProviderIR, global *config.TimeoutConfig) {
	if global == nil {
		return
	}

	for i := range provider.Resources {
		r := &provider.Resources[i]
		if r.Timeouts == nil {
			r.Timeouts = &ir.TimeoutConfigIR{}
		}
		if r.Timeouts.Create == nil && global.Create != nil {
			d := time.Duration(*global.Create)
			r.Timeouts.Create = &d
		}
		if r.Timeouts.Read == nil && global.Read != nil {
			d := time.Duration(*global.Read)
			r.Timeouts.Read = &d
		}
		if r.Timeouts.Update == nil && global.Update != nil {
			d := time.Duration(*global.Update)
			r.Timeouts.Update = &d
		}
		if r.Timeouts.Delete == nil && global.Delete != nil {
			d := time.Duration(*global.Delete)
			r.Timeouts.Delete = &d
		}
	}
}

// applyPolymorphismOverrides gives the data sources of variants the names that
// the configuration has for them. The resources were split and named when they
// were built (SplitCRUD). The names only apply to schemas that are split, so
// that a data source which shares the name of a variant is not renamed.
func applyPolymorphismOverrides(provider *ir.ProviderIR, cfg *config.PolymorphismConfig, diags *diagnostics.Diagnostics) {
	polyCfg := NewPolymorphismConfig(cfg)
	for _, oneOf := range polyCfg.OneOf {
		strategy := strings.TrimSpace(oneOf.Strategy)
		if strategy == "" {
			strategy = strings.TrimSpace(polyCfg.Strategy)
		}
		if strings.EqualFold(strategy, string(StrategySplitResources)) {
			renameDataSourcesByVariants(provider.DataSources, oneOf.Variants, diags)
		}
	}
}

func renameDataSourcesByVariants(dataSources []ir.DataSourceIR, variants []PolymorphismVariantConfig, diags *diagnostics.Diagnostics) {
	for i := range dataSources {
		ds := &dataSources[i]
		for _, variant := range variants {
			if !strings.EqualFold(ds.Name, variant.Schema) && !strings.EqualFold(ds.TypeName, variant.Schema) {
				continue
			}
			renameConstruct(&ds.Name, &ds.TypeName, &ds.FullName, variant.DataSourceName, "datasource_name", diags)
		}
	}
}

// NewPolymorphismConfig converts the polymorphism section of generator.yaml.
func NewPolymorphismConfig(cfg *config.PolymorphismConfig) PolymorphismConfig {
	if cfg == nil {
		return PolymorphismConfig{}
	}

	out := PolymorphismConfig{
		Strategy: cfg.Strategy,
	}
	for _, oneOf := range cfg.OneOf {
		entry := PolymorphismOneOfConfig{
			Schema:   strings.TrimSpace(oneOf.Schema),
			Strategy: oneOf.Strategy,
		}
		discriminator := DiscriminatorSpec{Mapping: map[string]string{}}
		if oneOf.Discriminator != nil {
			discriminator.PropertyName = oneOf.Discriminator.PropertyName
			maps.Copy(discriminator.Mapping, oneOf.Discriminator.Mapping)
		}
		for _, v := range oneOf.Variants {
			entry.Variants = append(entry.Variants, PolymorphismVariantConfig{
				Schema:         strings.TrimSpace(v.Schema),
				ResourceName:   v.ResourceName,
				DataSourceName: v.DatasourceName,
			})
			if v.Discriminator == nil {
				continue
			}
			if discriminator.PropertyName == "" {
				discriminator.PropertyName = v.Discriminator.PropertyName
			}
			for value := range v.Discriminator.Mapping {
				// Older generated configurations have a reference here.
				_, set := discriminator.Mapping[value]
				if !set && !strings.HasPrefix(value, "#/") {
					discriminator.Mapping[value] = strings.TrimSpace(v.Schema)
				}
			}
		}
		if discriminator.PropertyName != "" || len(discriminator.Mapping) > 0 {
			entry.Discriminator = &discriminator
		}
		out.OneOf = append(out.OneOf, entry)
	}
	return out
}
