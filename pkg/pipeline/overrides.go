package pipeline

import (
	"fmt"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// matchResourceOverrides reports, for each resource_overrides entry of cfg,
// whether it targets one of the resources. It must run on the resources before
// overrides rename or remove them, but after override-created resources exist.
func matchResourceOverrides(resources []ir.ResourceIR, cfg *config.Config) []bool {
	if cfg == nil {
		return nil
	}
	matched := make([]bool, len(cfg.ResourceOverrides))
	for i, ro := range cfg.ResourceOverrides {
		matched[i] = resourceOverrideMatchesAny(resources, ro)
	}
	return matched
}

// applyConfigOverrides applies the overrides of generator.yaml to the
// constructs, and reports the ones that match nothing.
//
// The overrides of actions, ephemeral resources, list resources, functions and
// data sources already decided what is generated from the operations they name
// (requestedKinds), so here they find the construct they describe. The fields
// that transformer.ApplyOverrides does not handle (preflight endpoints,
// lifecycle mappings, function arguments) are applied here.
func (inf *inference) applyConfigOverrides(preview *ir.ProviderIR, cfg *config.Config) {
	if cfg == nil {
		return
	}
	for i, ro := range cfg.ResourceOverrides {
		if !inf.reported[i] && !resourceOverrideMatchesAny(preview.Resources, ro) {
			inf.reportUnmatchedResource(preview, ro)
		}
	}
	inf.applyDatasourceOverrides(preview, cfg.DatasourceOverrides)
	inf.applyActionOverrides(preview, cfg.ActionOverrides)
	inf.applyEphemeralOverrides(preview, cfg.EphemeralOverrides)
	for i, lo := range cfg.ListResourceOverrides {
		inf.pairListOverride(preview, i, lo)
	}
	inf.applyFunctionOverrides(preview, cfg.FunctionOverrides)

	dataSources := resourcesWithDataSource(preview.Resources, cfg.ResourceOverrides)
	if err := transformer.ApplyOverridesWithDiagnostics(preview, cfg, inf.diags); err != nil {
		*inf.diags = append(*inf.diags, diagnostics.Diagnostic{
			Severity: diagnostics.Error,
			Summary:  "Failed to apply generator.yaml overrides",
			Detail:   err.Error(),
		})
	}

	// resource_overrides.generate_datasource emits a data source mirroring a
	// matched managed resource. Run after ApplyOverrides so renames and
	// skip:true opt-outs are authoritative: a skipped resource must not emit, and
	// the data source must match the resource's final name.
	applyGenerateDatasourceOverrides(preview, inf.provider, inf.index.pathOps, dataSources, cfg, inf.diags)
}

func (inf *inference) applyDatasourceOverrides(preview *ir.ProviderIR, overrides []config.DatasourceOverride) {
	for i, do := range overrides {
		if slices.ContainsFunc(preview.DataSources, func(ds ir.DataSourceIR) bool { return transformer.DatasourceOverrideMatches(ds, do) }) {
			continue
		}
		ref := do.Operation
		if strings.TrimSpace(ref) == "" {
			ref = do.Name
		}
		inf.reportUnmatched("datasource_overrides", i, kindDataSource, ref, namesOf(preview.DataSources, func(d ir.DataSourceIR) string { return d.Name }))
	}
}

func (inf *inference) applyActionOverrides(preview *ir.ProviderIR, overrides []config.ActionOverride) {
	for i, ao := range overrides {
		if idx := matchingActionIndex(preview.Actions, ao); idx >= 0 {
			inf.applyActionOverrideExtras(&preview.Actions[idx], ao)
			continue
		}
		inf.reportUnmatched("action_overrides", i, kindAction, ao.Operation, namesOf(preview.Actions, func(a ir.ActionIR) string { return a.Name }))
	}
}

func (inf *inference) applyEphemeralOverrides(preview *ir.ProviderIR, overrides []config.EphemeralOverride) {
	for i, eo := range overrides {
		if matchingEphemeralIndex(preview.EphemeralResources, eo) < 0 {
			if er := inf.ephemeralFromOpenMapping(eo); er != nil {
				preview.EphemeralResources = append(preview.EphemeralResources, *er)
			}
		}
		if idx := matchingEphemeralIndex(preview.EphemeralResources, eo); idx >= 0 {
			inf.applyEphemeralOverrideExtras(&preview.EphemeralResources[idx], eo)
			continue
		}
		inf.reportUnmatched("ephemeral_resource_overrides", i, kindEphemeral, eo.Operation, namesOf(preview.EphemeralResources, func(e ir.EphemeralResourceIR) string { return e.Name }))
	}
}

func (inf *inference) applyFunctionOverrides(preview *ir.ProviderIR, overrides []config.FunctionOverride) {
	for i, fo := range overrides {
		if idx := matchingFunctionIndex(preview.Functions, fo); idx >= 0 {
			inf.applyFunctionOverrideExtras(&preview.Functions[idx], fo)
			continue
		}
		inf.reportUnmatched("function_overrides", i, kindFunction, fo.Operation, namesOf(preview.Functions, func(f ir.FunctionIR) string { return f.Name }))
	}
}

func namesOf[T any](constructs []T, name func(T) string) []string {
	names := make([]string, 0, len(constructs))
	for _, c := range constructs {
		names = append(names, name(c))
	}
	return names
}

// reportUnmatchedResource reports a resource override that matches no resource.
func (inf *inference) reportUnmatchedResource(preview *ir.ProviderIR, ro config.ResourceOverride) {
	hint := ""
	if strings.TrimSpace(ro.Operation) != "" {
		found := inf.index.find(ro.Operation)
		switch {
		case len(found) == 0:
			hint = inf.index.suggest(ro.Operation)
		case inf.claims[found[0]].resource != "":
			hint = fmt.Sprintf(" %s belongs to the resource %q, but an override has to name the operation that creates it, or the resource as schema: %s.",
				found[0], inf.claims[found[0]].resource, inf.claims[found[0]].resource)
		default:
			hint = fmt.Sprintf(" %s is not the create operation of a complete create, read and delete group. "+
				"To make a resource of it, name the other operations with read_operation, update_operation and delete_operation.", found[0])
		}
	} else {
		hint = transformer.DidYouMean(ro.Schema, namesOf(preview.Resources, func(r ir.ResourceIR) string { return r.Name }))
	}
	*inf.diags = append(*inf.diags, diagnostics.Diagnostic{
		Severity: diagnostics.Warning,
		Summary:  "resource override did not match any generated resource",
		Detail:   fmt.Sprintf("resource_overrides entry %s matched no resource; it is ignored.%s", overrideSeedLabel(ro), hint),
	})
}

// reportUnmatched reports override i of a section that matches no construct of
// its kind. names are the constructs of that kind.
func (inf *inference) reportUnmatched(section string, i int, kind operationKind, ref string, names []string) {
	summary := fmt.Sprintf("%s[%d] (%s) matches no %s and is ignored", section, i, strings.TrimSpace(ref), kind)
	found := inf.index.find(ref)
	if len(found) == 0 {
		hint := inf.index.suggest(ref)
		if hint == "" {
			hint = transformer.DidYouMean(ref, names)
		}
		*inf.diags = append(*inf.diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  summary,
			Detail:   fmt.Sprintf("%q is neither an operation of the spec nor the name of a generated %s.%s", ref, kind, hint),
		})
		return
	}
	if owner := inf.claims[found[0]]; owner.explicit {
		inf.report(diagnostics.Warning, found[0], summary, fmt.Sprintf(
			"resource_overrides assigns %s to the resource %q, and generator.yaml can assign an operation to one construct only. "+
				"Remove it from one of the two overrides.", found[0], owner.resource))
		return
	}
	inf.report(diagnostics.Warning, found[0], summary, fmt.Sprintf(
		"%s is not a GET, and a %s can only be generated from a GET.", found[0], kind))
}

// pairListOverride finds the list resource that list override i describes and
// pairs it with the managed resource it names. operation names the request that
// lists, resource the managed resource whose instances it lists. One of them is
// enough when both belong to the same collection.
func (inf *inference) pairListOverride(preview *ir.ProviderIR, i int, lo config.ListResourceOverride) {
	var resource *ir.ResourceIR
	for r := range preview.Resources {
		if transformer.ResourceOverrideMatches(preview.Resources[r], config.ResourceOverride{Schema: lo.Resource}) {
			resource = &preview.Resources[r]
		}
	}
	list := matchingListResource(preview.ListResources, lo)
	if strings.TrimSpace(lo.Operation) != "" {
		if list == nil {
			inf.reportUnmatched("list_resource_overrides", i, kindListResource, lo.Operation, nil)
			return
		}
		if strings.TrimSpace(lo.Resource) == "" {
			return
		}
	}
	if resource == nil {
		if list == nil || strings.TrimSpace(lo.Operation) != "" {
			*inf.diags = append(*inf.diags, diagnostics.Diagnostic{
				Severity: diagnostics.Warning,
				Summary:  fmt.Sprintf("list_resource_overrides[%d]: no resource is named %q", i, lo.Resource),
				Detail:   "resource has to name the managed resource whose instances are listed." + transformer.DidYouMean(lo.Resource, namesOf(preview.Resources, func(r ir.ResourceIR) string { return r.Name })),
			})
		}
		return
	}
	if list == nil && resource.CollectionPath != "" {
		for l := range preview.ListResources {
			if preview.ListResources[l].CollectionPath == resource.CollectionPath {
				list = &preview.ListResources[l]
			}
		}
	}
	if list == nil {
		*inf.diags = append(*inf.diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  fmt.Sprintf("list_resource_overrides[%d] (%s) matches no list resource and is ignored", i, lo.Resource),
			Detail:   fmt.Sprintf("No GET on %s lists the instances of the resource %q. Name the operation that does with operation.", resource.CollectionPath, resource.Name),
		})
		return
	}
	// The list resource has the name of the managed resource, which is also how
	// the override finds it from here on.
	list.Name, list.TypeName, list.FullName = resource.Name, resource.TypeName, resource.TypeName
	list.CollectionPath = resource.CollectionPath
}

// applyGenerateDatasourceOverrides emits a data source mirroring each managed
// resource whose matching resource_override sets generate_datasource: true.
// The resource's read operation is consumed by its CRUD group, so no
// standalone data source is inferred for it; this re-emits the read as a
// practitioner-facing data source. The schema is the read-shaped data source
// schema (path/query params as inputs, response properties as Computed outputs)
// built from the resolved read operation, mirroring dataSourceFromOperation.
//
// The emitted data source carries the resource's SourceOperation (not the read
// operation's) so the round-trip config generator can recognize it as
// resource-derived: convertResources re-emits generate_datasource + datasource_name
// and convertDatasources skips it, so a normalized generator.yaml reproduces the
// same data source instead of silently dropping it.
func applyGenerateDatasourceOverrides(preview *ir.ProviderIR, providerName string, pathOps map[string]map[transformer.HTTPMethod]transformer.Operation, requests []dataSourceRequest, cfg *config.Config, diags *diagnostics.Diagnostics) {
	for _, request := range requests {
		idx := slices.IndexFunc(preview.Resources, func(r ir.ResourceIR) bool { return resourceIdentity(r) == request.resource })
		if idx < 0 {
			continue // dropped by skip: true
		}
		matched := preview.Resources[idx]
		ds := datasourceFromResource(providerName, matched, request.override, pathOps, diags)
		if ds == nil {
			*diags = append(*diags, diagnostics.Diagnostic{
				Severity: diagnostics.Warning,
				Summary:  "generate_datasource: true but the resource has no wired read operation",
				Detail:   fmt.Sprintf("resource %q has no read operation (or its read cannot be resolved), so no data source was emitted", matched.Name),
			})
			continue
		}
		// Apply the datasource naming prefix after ApplyOverrides ran, so a
		// generated data source honors datasource_prefix the way inferred ones do.
		if cfg.Naming != nil {
			ds.Name = cfg.Naming.DatasourcePrefix + ds.Name
			ds.TypeName = providerName + "_" + ds.Name
			ds.FullName = ds.TypeName
		}
		if existing := conflictingDataSource(preview.DataSources, *ds); existing != nil {
			if existing.Name == ds.Name && !sameRead(*existing, *ds) {
				*diags = append(*diags, diagnostics.Diagnostic{
					Severity: diagnostics.Warning,
					Summary:  fmt.Sprintf("generate_datasource: there already is a data source %q", ds.Name),
					Detail: fmt.Sprintf(
						"It reads %s %s, not %s %s, so no data source is generated for the resource %q. Choose another name with datasource_name.",
						existing.ReadMapping.Method, existing.ReadMapping.PathTemplate, ds.ReadMapping.Method, ds.ReadMapping.PathTemplate, matched.Name),
				})
			}
			continue
		}
		preview.DataSources = append(preview.DataSources, *ds)
	}
}

// dataSourceRequest asks for a data source for the resource with this
// resourceIdentity.
type dataSourceRequest struct {
	resource string
	override config.ResourceOverride
}

// resourceIdentity identifies a resource independently of its name.
func resourceIdentity(r ir.ResourceIR) string {
	create := r.CRUDMapping.Create
	return create.Method + " " + create.PathTemplate + " " + r.SourceOperation
}

// resourcesWithDataSource matches the overrides that set generate_datasource to
// their resources. It runs before the overrides rename the resources, because a
// schema that names one would not match it afterwards. An override that matches
// nothing is reported elsewhere.
func resourcesWithDataSource(resources []ir.ResourceIR, overrides []config.ResourceOverride) []dataSourceRequest {
	var requests []dataSourceRequest
	for _, ro := range overrides {
		if ro.GenerateDatasource == nil || !*ro.GenerateDatasource {
			continue
		}
		for _, r := range resources {
			if transformer.ResourceOverrideMatches(r, ro) {
				requests = append(requests, dataSourceRequest{resource: resourceIdentity(r), override: ro})
				break
			}
		}
	}
	return requests
}

// resourceOverrideMatchesAny reports whether any provider resource matches the
// override, using the same rules applyResourceOverrides applies.
func resourceOverrideMatchesAny(resources []ir.ResourceIR, ro config.ResourceOverride) bool {
	for _, r := range resources {
		if transformer.ResourceOverrideMatches(r, ro) {
			return true
		}
	}
	return false
}

// overrideSeedLabel renders a resource override's matching key for diagnostics.
func overrideSeedLabel(ro config.ResourceOverride) string {
	if strings.TrimSpace(ro.Operation) != "" {
		return "operation=" + ro.Operation
	}
	if strings.TrimSpace(ro.Schema) != "" {
		return "schema=" + ro.Schema
	}
	return "(no schema or operation)"
}

// datasourceFromResource builds a DataSourceIR mirroring a managed resource for
// the generate_datasource opt-in. The data source schema is the read-shaped
// schema built from the resource's resolved read operation (the read is consumed
// by the resource, so pathOps still resolves it), not the resource's write-shaped
// create schema. A resource with no read mapping, or whose read operation cannot
// be resolved in pathOps, yields nil so the caller can surface a diagnostic.
func datasourceFromResource(providerName string, r ir.ResourceIR, override config.ResourceOverride, pathOps map[string]map[transformer.HTTPMethod]transformer.Operation, diags *diagnostics.Diagnostics) *ir.DataSourceIR {
	read := r.CRUDMapping.Read
	if strings.TrimSpace(read.PathTemplate) == "" || strings.TrimSpace(read.Method) == "" {
		return nil
	}
	top := lookupTransformerOp(pathOps, read.PathTemplate, read.Method)
	if top == nil {
		return nil
	}
	name := strings.TrimSpace(override.DatasourceName)
	if name == "" {
		name = r.Name
		if r.VariantOf != "" {
			name = r.VariantOf // the read returns every variant
		}
	}
	name = transformer.ToSnakeCase(name)
	ds := ir.DataSourceIR{
		Name:            name,
		FullName:        providerName + "_" + name,
		TypeName:        providerName + "_" + name,
		Description:     datasourceDescriptionFromRead(*top, override, name),
		Schema:          transformer.DataSourceSchema(*top, diags),
		ReadMapping:     read,
		SourceOperation: r.SourceOperation,
		// A data source derived from a deprecated resource inherits the
		// deprecation so the flag reaches the generated schema.
		DeprecationMessage: r.DeprecationMessage,
	}
	return &ds
}

// datasourceDescriptionFromRead returns the description of a generate_datasource
// data source: the override's datasource_description when set, else the read
// operation's description or summary (the same rule inferred data sources
// follow via operationDescription), else the generic fallback.
func datasourceDescriptionFromRead(read transformer.Operation, override config.ResourceOverride, name string) string {
	if desc := strings.TrimSpace(override.DatasourceDescription); desc != "" {
		return desc
	}
	return operationDescription(&parser.Operation{Summary: read.Summary, Description: read.Description},
		fmt.Sprintf("Reads the %s data source.", humanizeConstructName(name)))
}

// conflictingDataSource returns the data source that already has the name of ds
// or reads the same endpoint, or nil.
func conflictingDataSource(dataSources []ir.DataSourceIR, ds ir.DataSourceIR) *ir.DataSourceIR {
	for i := range dataSources {
		if dataSources[i].Name == ds.Name || sameRead(dataSources[i], ds) {
			return &dataSources[i]
		}
	}
	return nil
}

// sameRead reports whether two data sources read the same endpoint.
func sameRead(a, b ir.DataSourceIR) bool {
	return a.ReadMapping.PathTemplate != "" && a.ReadMapping.PathTemplate == b.ReadMapping.PathTemplate &&
		strings.EqualFold(a.ReadMapping.Method, b.ReadMapping.Method)
}

// matchingActionIndex returns the index of the first action an override matches
// (by source operation, method+path, or name identity), or -1. When an override
// matches an already-inferred action, it modifies that action rather than
// declaring a new one.
func matchingActionIndex(actions []ir.ActionIR, ao config.ActionOverride) int {
	for i := range actions {
		if transformer.OverrideMatchesEntity(actions[i].SourceOperation, actions[i].InvokeMapping, ao.Operation, actions[i].Name, actions[i].TypeName, actions[i].FullName) {
			return i
		}
	}
	return -1
}

// applyActionOverrideExtras applies the action-override fields that
// transformer.ApplyOverrides does not handle — the explicit preflight and
// server-side validation endpoints — to an existing action matched by an
// override. Without this, an override that matches an existing action would
// silently drop its declared modify_plan_operation / validate_config_operation.
func (inf *inference) applyActionOverrideExtras(a *ir.ActionIR, ao config.ActionOverride) {
	if strings.TrimSpace(ao.ModifyPlanOperation) != "" {
		m := inf.endpoint("modify_plan_operation", ao.ModifyPlanOperation)
		a.ModifyPlanMapping = &m
		a.ModifyPlan = true
	}
	if strings.TrimSpace(ao.ValidateConfigOperation) != "" {
		m := inf.endpoint("validate_config_operation", ao.ValidateConfigOperation)
		a.ValidateConfigMapping = &m
	}
}

// endpoint maps the operation that an override names for an extra request,
// as "METHOD /path" or by its operationId. One that the spec does not have is
// still used, but reported.
func (inf *inference) endpoint(field, ref string) ir.OperationMappingIR {
	op, _ := inf.index.resolve(ref)
	if op != nil {
		return operationMappingFromString(keyOf(op).String())
	}
	*inf.diags = append(*inf.diags, diagnostics.Diagnostic{
		Severity: diagnostics.Warning,
		Summary:  fmt.Sprintf("%s: the spec has no operation %q", field, strings.TrimSpace(ref)),
		Detail:   "The request is generated as given." + inf.index.suggest(ref),
	})
	return operationMappingFromString(ref)
}

func matchingEphemeralIndex(ephemerals []ir.EphemeralResourceIR, eo config.EphemeralOverride) int {
	for i := range ephemerals {
		if transformer.OverrideMatchesEntity(ephemerals[i].SourceOperation, ephemerals[i].OpenMapping, eo.Operation, ephemerals[i].Name, ephemerals[i].TypeName, ephemerals[i].FullName) {
			return i
		}
	}
	return -1
}

// applyEphemeralOverrideExtras applies the ephemeral-override fields that
// transformer.ApplyOverrides does not handle — the Open/Renew/Close lifecycle
// mappings — to an existing ephemeral resource matched by an override.
func (inf *inference) applyEphemeralOverrideExtras(e *ir.EphemeralResourceIR, eo config.EphemeralOverride) {
	if strings.TrimSpace(eo.OpenMapping) != "" {
		if m := inf.endpoint("open_mapping", eo.OpenMapping); m.Method != e.OpenMapping.Method || m.PathTemplate != e.OpenMapping.PathTemplate {
			e.OpenMapping = m
		}
	}
	if strings.TrimSpace(eo.RenewMapping) != "" {
		m := inf.endpoint("renew_mapping", eo.RenewMapping)
		if e.RenewMapping == nil || m.Method != e.RenewMapping.Method || m.PathTemplate != e.RenewMapping.PathTemplate {
			e.RenewMapping = &m
		}
		e.HasRenew = true
	}
	if strings.TrimSpace(eo.CloseMapping) != "" {
		m := inf.endpoint("close_mapping", eo.CloseMapping)
		if e.CloseMapping == nil || m.Method != e.CloseMapping.Method || m.PathTemplate != e.CloseMapping.PathTemplate {
			e.CloseMapping = &m
		}
		e.HasClose = true
	}
}

// ephemeralFromOpenMapping declares the ephemeral resource of an override whose
// operation is only a name, because open_mapping says which request opens it.
// It returns nil when the spec does not have that request.
func (inf *inference) ephemeralFromOpenMapping(eo config.EphemeralOverride) *ir.EphemeralResourceIR {
	if len(inf.index.find(eo.Operation)) > 0 {
		return nil
	}
	open, _ := inf.index.resolve(eo.OpenMapping)
	if open == nil {
		return nil
	}
	op := parserOp(inf.spec, open.Path, string(open.Method))
	er := ephemeralFromOperation(inf.spec, op, inf.provider, open.Path, string(open.Method), inf.index.pathOps, inf.diags)
	er.SourceOperation = eo.Operation
	er.Name = transformer.ToSnakeCase(eo.Operation)
	er.TypeName = inf.provider + "_" + er.Name
	er.FullName = er.TypeName
	return &er
}

// matchingListResource returns the list resource that an override matches by
// its operation, or by its resource when it names no operation, or nil.
func matchingListResource(lists []ir.ListResourceIR, lo config.ListResourceOverride) *ir.ListResourceIR {
	for i := range lists {
		if transformer.ListResourceOverrideMatches(lists[i], lo) {
			return &lists[i]
		}
	}
	return nil
}

func matchingFunctionIndex(functions []ir.FunctionIR, fo config.FunctionOverride) int {
	for i := range functions {
		if transformer.OverrideMatchesEntity(functions[i].SourceOperation, ir.OperationMappingIR{}, fo.Operation, functions[i].Name, functions[i].TypeName, functions[i].FullName) {
			return i
		}
	}
	return -1
}

// applyFunctionOverrideExtras applies the function-override fields that
// transformer.ApplyOverrides does not handle — the declared arguments — to an
// existing function matched by an override.
//
// Declared arguments MERGE with the function's inferred arguments by name: an
// override argument whose name matches an inferred argument (case-insensitively,
// ignoring underscores) replaces that argument's type so the override can
// correct an inferred type without duplicating it; an override argument with no
// inferred counterpart is appended. Blindly appending every declared argument
// duplicates the inferred signature when an override redeclares the same
// parameters (e.g. an auto-generated config that records an inferred
// function's query-parameter signature), producing "Parameter names must be
// unique" validation errors at provider load.
func (inf *inference) applyFunctionOverrideExtras(f *ir.FunctionIR, fo config.FunctionOverride) {
	for _, arg := range fo.Arguments {
		name := strings.TrimSpace(arg.Name)
		if name == "" {
			continue
		}
		schema := ir.SchemaIR{Type: primitiveTypeFromString(arg.Type)}
		if idx := functionArgumentIndex(f.Arguments, name); idx >= 0 {
			// Replace only the type; preserve the inferred WireName and
			// Description, which the override does not carry.
			f.Arguments[idx].Schema = schema
			continue
		}
		f.Arguments = append(f.Arguments, ir.FunctionParamIR{
			Name:   transformer.SanitizeAttributeName(name),
			Schema: schema,
		})
	}
}

// functionArgumentIndex returns the index of the first function argument whose
// name matches target. Names are compared case-insensitively and with
// underscores stripped so that an override's snake_case name (e.g. "start_time")
// matches an inferred name derived from a camelCase or dotted parameter (e.g.
// "startTime" or "fm.tags").
func functionArgumentIndex(args []ir.FunctionParamIR, target string) int {
	want := looseName(target)
	if want == "" {
		return -1
	}
	for i := range args {
		if looseName(args[i].Name) == want {
			return i
		}
	}
	return -1
}

// primitiveTypeFromString maps a generator.yaml primitive type name to the
// corresponding IR primitive type. Unrecognized or empty values resolve to
// TypeDynamic so callers can see that the type was declared but not understood.
func primitiveTypeFromString(s string) ir.PrimitiveType {
	switch strings.ToLower(strings.TrimSpace(s)) {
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

// operationMappingFromString parses a preview operation mapping of the form
// "METHOD /path" (e.g. "GET /pets/{id}"). The method is matched case-insensitively
// and normalized to upper-case, and separated from the path by whitespace. If
// the input does not match this format the entire string is used as the path
// template with an empty method and no default success codes, which is a
// preview-only fallback. An empty input produces an all-empty OperationMappingIR;
// that is the canonical "unset" signal used by callers to detect a missing
// mapping (the prior doc claimed the method "must be upper-cased", but the
// code and tests accept lower-case input and normalize it).
func operationMappingFromString(s string) ir.OperationMappingIR {
	parts := strings.Fields(s)
	if len(parts) == 2 {
		return ir.OperationMappingIR{
			Method:       strings.ToUpper(parts[0]),
			PathTemplate: parts[1],
			SuccessCodes: defaultSuccessCodes(strings.ToUpper(parts[0])),
		}
	}
	return ir.OperationMappingIR{PathTemplate: s}
}
