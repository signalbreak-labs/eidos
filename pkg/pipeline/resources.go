package pipeline

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// warnUnwritableManagedResource surfaces a Warning when a managed resource's
// schema has no practitioner-writable (Required or Optional) attributes. This
// is degenerate — Terraform cannot create or update a resource whose every
// attribute is Computed — and typically indicates the inferred create operation
// declares no request body (a spec defect), so every attribute is derived from
// the read response. Fail loud instead of silently emitting an unwritable
// resource.
func warnUnwritableManagedResource(diags *diagnostics.Diagnostics, res ir.ResourceIR, create *transformer.Operation) {
	for _, a := range res.Schema.Attributes {
		if a.Required || a.Optional {
			return
		}
	}
	createDesc := "no request body"
	if create != nil {
		if create.OperationID != "" {
			createDesc = "operation " + create.OperationID
		}
		if !create.RequestBody {
			if createDesc != "no request body" {
				createDesc += " declares no request body"
			}
		}
	}
	*diags = append(*diags, diagnostics.Diagnostic{
		Severity: diagnostics.Warning,
		Summary:  "Managed resource has no writable attributes",
		Detail: fmt.Sprintf(
			"Resource %s has no Required or Optional attributes, so every attribute is "+
				"Computed-only and a practitioner cannot create or update it. The inferred "+
				"create (%s) does not contribute a writable request body; verify the spec's "+
				"create operation declares its inputs, or supply a generator.yaml "+
				"resource_override pinning a create operation that does.",
			res.FullName, createDesc),
	})
}

// resourceOptions are the settings of a resource override that decide how its
// resource is built. The rest of the override is applied to the finished
// resource (transformer.ApplyOverrides).
type resourceOptions struct {
	// configuresID is set when id_attribute or import_format choose the
	// identifier: the schema builder then must not prefer another one, or the
	// override would name an attribute the schema does not have.
	configuresID          bool
	idAttribute           string
	includeCreateResponse []string
	readCollectionPath    string
	// noComputedImport is set by allow_computed_import: false.
	noComputedImport bool
	// explicit is set for each CRUD step whose operation the override names.
	explicit map[string]bool
	// created is set when the resource only exists because of the override.
	created bool
}

// add merges the settings of another override of the same resource.
func (o *resourceOptions) add(ro config.ResourceOverride) {
	o.configuresID = o.configuresID || strings.TrimSpace(ro.IDAttribute) != "" || strings.TrimSpace(ro.ImportFormat) != ""
	if strings.TrimSpace(ro.IDAttribute) != "" {
		o.idAttribute = ro.IDAttribute
	}
	o.includeCreateResponse = append(o.includeCreateResponse, ro.IncludeCreateResponseAttributes...)
	if ro.AllowComputedImport != nil {
		o.noComputedImport = !*ro.AllowComputedImport
	}
}

// buildResources returns the managed resources: one per complete CRUD group
// (Create, Read and Delete), and those that generator.yaml creates. Their
// operations are claimed, so that the per-operation pass does not generate
// anything else from them.
func (inf *inference) buildResources() []ir.ResourceIR {
	var resources []ir.ResourceIR
	used := make(map[int]bool)
	for _, g := range inf.groups {
		if !g.Complete() || !inf.keepMarkedOperations(&g) {
			continue
		}
		// Overrides match the resource as inference sees it, also when they
		// replace its operations.
		inferred := ir.ResourceIR{
			Name: g.Name, TypeName: inf.provider + "_" + g.Name, FullName: inf.provider + "_" + g.Name,
			SourceOperation: groupSourceOperation(g),
			CRUDMapping: ir.CRUDMappingIR{
				Create: ir.OperationMappingIR{Method: string(g.Create.Method), PathTemplate: g.Create.Path},
			},
		}
		create := keyOf(g.Create)
		options := resourceOptions{explicit: make(map[string]bool)}
		postUpdate := g.Update != nil && g.Update.Method == transformer.MethodPost
		for i, ro := range inf.overrides {
			if !transformer.ResourceOverrideMatches(inferred, ro) {
				continue
			}
			used[i] = true
			options.add(ro)
			inf.replaceOperations(&g, i, ro, &options)
		}
		source := inferred.SourceOperation
		if source == "" && keyOf(g.Create) != create {
			source = create.String()
		}
		for _, res := range inf.buildVariants(g, options, used) {
			res.SourceOperation = source
			resources = append(resources, res)
		}
		inf.claimOperations(g, g.Name, options.explicit)
		inf.claimShadowedPatch(g, g.Name)
		if postUpdate && !options.explicit["update"] {
			inf.report(diagnostics.Info, keyOf(g.Update), fmt.Sprintf("using %s as the update of resource %s", keyOf(g.Update), g.Name),
				"The instance path has no PUT or PATCH, and this POST accepts properties of the resource. "+
					"To use another operation, set update_operation in a resource_overrides entry.")
		}
	}
	for i, ro := range inf.overrides {
		if used[i] {
			continue
		}
		if res := inf.createResource(i, ro); res != nil {
			resources = append(resources, *res)
		}
	}
	inf.reportUndeletable()
	return resources
}

// buildVariants builds the resource of a group, or one resource per variant if
// its polymorphic schema is split. options has the settings of the overrides
// that match the group. Those that only match a variant are added for it, and
// recorded in used.
func (inf *inference) buildVariants(g transformer.ResourceCRUD, options resourceOptions, used map[int]bool) []ir.ResourceIR {
	// Before the split, which changes the schemas this looks at.
	g = g.KeepRequestFields()
	variants, err := transformer.SplitCRUD(g, inf.poly)
	if err != nil {
		*inf.diags = append(*inf.diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  fmt.Sprintf("resource %q cannot be split into its variants", g.Name),
			Detail:   err.Error() + ". It is generated as one resource.",
		})
	}
	if len(variants) == 0 {
		return []ir.ResourceIR{inf.buildResource(g, options)}
	}
	resources := make([]ir.ResourceIR, 0, len(variants))
	names := make([]string, 0, len(variants))
	delete(inf.resourceNames, g.Name)
	for _, variant := range variants {
		if inf.resourceNames[variant.Name] {
			variant.Name = g.Name + "_" + variant.Name
		}
		inf.resourceNames[variant.Name] = true
		own := options
		own.includeCreateResponse = slices.Clone(options.includeCreateResponse)
		for i, ro := range inf.overrides {
			named := ir.ResourceIR{Name: variant.Name, TypeName: inf.provider + "_" + variant.Name}
			if strings.TrimSpace(ro.Operation) == "" && transformer.ResourceOverrideMatches(named, ro) && strings.TrimSpace(ro.Schema) != "" {
				used[i] = true
				own.add(ro)
			}
		}
		res := inf.buildResource(variant.ResourceCRUD, own)
		res.VariantOf = g.Name
		if variant.Discriminator != "" {
			constants := map[string]string{variant.Discriminator: variant.Value}
			res.CRUDMapping.Create.BodyConstants = constants
			if res.CRUDMapping.Update != nil {
				res.CRUDMapping.Update.BodyConstants = constants
			}
		}
		resources = append(resources, res)
		names = append(names, res.Name)
	}
	inf.report(diagnostics.Info, keyOf(g.Create), fmt.Sprintf("resource %q is split into %s", g.Name, strings.Join(names, ", ")),
		"Each variant of its schema is a resource of its own. For one resource with all variants, set strategy: dynamic_union in polymorphism, or for this schema in polymorphism.oneOf.")
	return resources
}

// reportUndeletable reports the paths that look like a single object that can
// be read and replaced, such as the settings of an account, but that nothing
// deletes. Terraform destroys every resource it manages, so they cannot become
// resources on their own.
func (inf *inference) reportUndeletable() {
	var paths []string
	for _, key := range inf.index.keys {
		if key.method != "PUT" || strings.HasSuffix(transformer.PathShape(key.path), "{}") {
			continue
		}
		read := lookupTransformerOp(inf.index.pathOps, key.path, "GET")
		_, used := inf.claims[key]
		if used || read == nil || read.ResponseSchema == nil || !strings.EqualFold(read.ResponseSchema.Type, "object") ||
			lookupTransformerOp(inf.index.pathOps, key.path, "DELETE") != nil {
			continue
		}
		paths = append(paths, key.path)
	}
	if len(paths) == 0 {
		return
	}
	*inf.diags = append(*inf.diags, diagnostics.Diagnostic{
		Severity: diagnostics.Info,
		Summary:  fmt.Sprintf("%d object(s) with GET and PUT but no DELETE are not managed resources", len(paths)),
		Detail: "A resource needs an operation that deletes or resets it. Where there is one at another path, name it with delete_operation in a " +
			"resource_overrides entry whose operation is the PUT, together with read_operation. Until then, the GET becomes a data source and the PUT an action: " +
			strings.Join(paths, ", ") + ".",
	})
}

// keepMarkedOperations takes the operations out of the group that an
// x-terraform-* extension turns into another construct. It reports whether the
// group is still complete.
func (inf *inference) keepMarkedOperations(g *transformer.ResourceCRUD) bool {
	marked := func(op *transformer.Operation) bool {
		return op != nil && len(kindsOfExtensions(op.Extensions)) > 0
	}
	if marked(g.FullUpdate) && g.Update == g.FullUpdate {
		g.Update = g.PartialUpdate
	}
	if marked(g.PartialUpdate) {
		g.PartialUpdate = nil
	}
	if marked(g.FullUpdate) {
		g.FullUpdate = nil
	}
	if marked(g.Update) {
		g.Update = nil
	}
	for _, op := range []*transformer.Operation{g.Create, g.Read, g.Delete} {
		if !marked(op) {
			continue
		}
		kind := kindsOfExtensions(op.Extensions)[0]
		inf.report(diagnostics.Warning, keyOf(op), fmt.Sprintf("%s is marked as a construct of its own (%s), so there is no resource %s", keyOf(op), kind, g.Name), fmt.Sprintf(
			"%s, %s and %s would be the create, read and delete operations of a managed resource. "+
				"Without this one they become separate constructs. Remove the extension to get the resource.",
			keyOf(g.Create), keyOf(g.Read), keyOf(g.Delete)))
		return false
	}
	return true
}

// claimOperations claims the operations of a resource.
func (inf *inference) claimOperations(g transformer.ResourceCRUD, resource string, explicit map[string]bool) {
	inf.claim(g.Create, resource, explicit["create"])
	inf.claim(g.Read, resource, explicit["read"])
	inf.claim(g.Update, resource, explicit["update"])
	inf.claim(g.Delete, resource, explicit["delete"])
}

// claimShadowedPatch claims the PATCH next to a PUT that is the Update, unless
// generator.yaml asks for another construct. Its contract (a partial body, often
// with other required fields) is lost, so that is reported.
func (inf *inference) claimShadowedPatch(g transformer.ResourceCRUD, resource string) {
	patch := g.PartialUpdate
	if patch == nil || g.Update == nil || g.Update.Method != transformer.MethodPut || len(inf.requested[keyOf(patch)]) > 0 {
		return
	}
	if _, used := inf.claims[keyOf(patch)]; used {
		return
	}
	inf.claim(patch, resource, false)
	id := patch.OperationID
	if strings.TrimSpace(id) == "" {
		id = keyOf(patch).String()
	}
	inf.report(diagnostics.Warning, keyOf(patch), fmt.Sprintf("PATCH %q is shadowed by the sibling PUT and not generated", id), fmt.Sprintf(
		"The instance path %s declares both PUT and PATCH; the resource %q uses the PUT as its "+
			"Update mapping and the PATCH %s is consumed without generating any construct, so its "+
			"partial-body semantics are lost. To update with the PATCH, set update_operation: %q in the "+
			"resource's resource_overrides entry. To expose it as an action, add an action_overrides entry "+
			"for %q.",
		patch.Path, resource, id, overrideRef(keyOf(patch), &parser.Operation{OperationID: patch.OperationID}), keyOf(patch).String()))
}

// buildResource builds the managed resource of a CRUD group. Its operations may
// come from an override, so any of them may be missing or have a path of its
// own.
func (inf *inference) buildResource(g transformer.ResourceCRUD, options resourceOptions) ir.ResourceIR {
	// A malformed read_collection_path must never reach the generator, whose
	// navigation would silently resolve to an empty array and report the
	// resource removed on every read. Without it, the state shape of a child
	// resource is not used either, which is only honest when the nested read
	// selects the element.
	nestedPath := strings.TrimSpace(options.readCollectionPath)
	if nestedPath != "" && !transformer.ValidReadCollectionPath(nestedPath) {
		nestedPath = ""
		*inf.diags = append(*inf.diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  "read_collection_path override cannot be applied",
			Detail: fmt.Sprintf(
				"Resource %q: read_collection_path %q must be a dot-separated path with a wildcard only in the final segment (e.g. \"rules.*\").",
				g.Name, strings.TrimSpace(options.readCollectionPath),
			),
		})
	}

	res := ir.ResourceIR{
		Name:            g.Name,
		FullName:        inf.provider + "_" + g.Name,
		TypeName:        inf.provider + "_" + g.Name,
		Description:     operationDescription(crudGroupDescriptionOp(inf.spec, g), fmt.Sprintf("Manages the %s resource.", humanizeConstructName(g.Name))),
		SourceOperation: groupSourceOperation(g),
		// A CRUD group whose source operation is deprecated surfaces as a
		// deprecated resource so the flag reaches the generated schema.
		DeprecationMessage: groupDeprecationMessage(inf.spec, g),
		// The collection path is what pairs this resource with a list resource
		// (pairListResourceRegistrations).
		CollectionPath:  g.CollectionPath,
		OverrideCreated: options.created,
		// Carried on the IR so the config generator re-emits the override.
		IncludeCreateResponseAttributes: options.includeCreateResponse,
	}
	inf.mapOperations(&res, g, nestedPath)

	if options.configuresID && options.idAttribute != "" {
		// An id_attribute that does not exist is ignored.
		schema, _ := transformer.ManagedResourceSchemaWithDiagnostics(g, nil, true, nestedPath != "")
		options.configuresID = transformer.HasAttribute(schema, options.idAttribute)
	}
	schema, idAttr := transformer.ManagedResourceSchemaWithDiagnostics(g, inf.diags, options.configuresID, nestedPath != "")
	res.Schema = schema
	res.IDAttribute = idAttr
	bindings := transformer.PathBindings(schema.Attributes, idAttr, g)
	transformer.SetPathBindings(&res, bindings)
	// Create-response-only properties the override asked to keep (e.g. an
	// activation id returned by POST but absent from the collection read) are
	// appended as Computed attributes so the resource can track and delete the
	// instance.
	var createResp *transformer.SchemaSpec
	if g.Create != nil {
		createResp = g.Create.ResponseSchema
	}
	transformer.AddCreateResponseAttributes(&res.Schema, createResp, options.includeCreateResponse, inf.diags)
	transformer.ApplyOperationShapes(&res, g, inf.diags)
	warnUnwritableManagedResource(inf.diags, res, g.Create)

	// When the override configures the identifier, it replaces the import
	// format and reports what is wrong with it, so a warning about the inferred
	// one would be stale.
	importDiags := inf.diags
	if options.configuresID {
		importDiags = nil
	}
	if importFmt, ok := groupedImportFormatWithOptions(g, schema, idAttr, !options.noComputedImport, importDiags); ok {
		res.ImportIDFormat = importFmt
		res.Importable = true
	}
	return res
}

// mapOperations sets the CRUD mapping of a resource.
func (inf *inference) mapOperations(res *ir.ResourceIR, g transformer.ResourceCRUD, nestedPath string) {
	if g.Create != nil {
		res.CRUDMapping.Create = resourceOperationMapping(inf.spec, g.Create)
		res.CRUDMapping.Create.ResponseInnerPath = detectResponseInnerPath(g.Create, g.Read)
	}
	if g.Read != nil {
		read := resourceOperationMapping(inf.spec, g.Read)
		// A placeholder-free GET returns the whole collection, not one
		// instance: record it so the generated read selects the element whose
		// identifier matches (and reports the resource removed when none does)
		// instead of blindly reading the first element. A read whose path
		// carries placeholders is an instance read; an array response there is
		// a get-one wrapper, where the first element IS the instance.
		read.ResponseIsCollection = isCollectionRead(g, g.Read.Path)
		// A child resource's read is a parent GET whose response nests the
		// collection under a path (e.g. a port filter rule read via
		// GET /portFilters/{portId}, with the rules at "portFilter.rules.*").
		// The read is a collection read by construction, even though the
		// parent path carries a placeholder, which isCollectionRead would
		// reject.
		if nestedPath != "" {
			read.NestedCollectionPath = nestedPath
			read.ResponseIsCollection = true
		}
		res.CRUDMapping.Read = read
	}
	if g.Update != nil {
		update := resourceOperationMapping(inf.spec, g.Update)
		update.ResponseInnerPath = detectResponseInnerPath(g.Update, g.Read)
		res.CRUDMapping.Update = &update
	}
	if g.Delete != nil {
		res.CRUDMapping.Delete = resourceOperationMapping(inf.spec, g.Delete)
	}
}

// replaceOperations uses the operations that override i names for the resource
// that inference found. An operation that cannot be resolved is reported, and
// the inferred one is kept.
func (inf *inference) replaceOperations(g *transformer.ResourceCRUD, i int, ro config.ResourceOverride, options *resourceOptions) {
	replaced := false
	for _, step := range explicitSteps(g, ro) {
		if strings.TrimSpace(step.ref) == "" {
			continue
		}
		op, reason := inf.index.resolve(step.ref)
		if op == nil {
			inf.reportUnresolved(i, step, reason, "The inferred operation is used instead.")
			continue
		}
		options.explicit[step.name] = true
		if *step.op == nil || keyOf(*step.op) != keyOf(op) {
			*step.op = op
			replaced = true
		}
	}
	if !replaced {
		return
	}
	g.InstancePath = g.Read.Path
	g.ID = resourceID(*g)
}

// crudStep is a step of a resource's lifecycle for which generator.yaml can
// name the operation.
type crudStep struct {
	name string // as in <name>_operation
	ref  string
	op   **transformer.Operation
}

func explicitSteps(g *transformer.ResourceCRUD, ro config.ResourceOverride) []crudStep {
	return []crudStep{
		{"create", ro.CreateOperation, &g.Create},
		{"read", ro.ReadOperation, &g.Read},
		{"update", ro.UpdateOperation, &g.Update},
		{"delete", ro.DeleteOperation, &g.Delete},
	}
}

// reportUnresolved reports that override i names an operation that cannot be
// used, and what happens instead.
func (inf *inference) reportUnresolved(i int, step crudStep, reason, consequence string) {
	*inf.diags = append(*inf.diags, diagnostics.Diagnostic{
		Severity: diagnostics.Warning,
		Summary:  fmt.Sprintf("resource_overrides[%d]: %s_operation %q cannot be used", i, step.name, step.ref),
		Detail:   fmt.Sprintf("%q %s %s", step.ref, reason, consequence),
	})
}

// resourceID returns the identifier of a resource whose operations come from an
// override. It is taken from the first path that has parameters: the read may
// be a collection GET that filters by a query parameter, with the parameter
// only in the update and delete paths.
func resourceID(g transformer.ResourceCRUD) transformer.IDInfo {
	for _, op := range []*transformer.Operation{g.Read, g.Update, g.Delete} {
		if op == nil {
			continue
		}
		if id := transformer.DetectIDFromPath(op.Path); len(id.ParameterNames) > 0 {
			return id
		}
	}
	return transformer.IDInfo{}
}

// createResource builds the resource that override i asks for with
// generate_resource or with explicit operations, from operations that inference
// did not group, usually because their paths differ (POST /dashboards/db but
// GET|DELETE /dashboards/uid/{uid}). It returns nil when there is none to
// create. If an operation cannot be resolved, the resource is not created: its
// requests could not be sent, and its other operations would be lost.
func (inf *inference) createResource(i int, ro config.ResourceOverride) *ir.ResourceIR {
	explicit := ro.CreateOperation != "" || ro.ReadOperation != "" || ro.UpdateOperation != "" || ro.DeleteOperation != ""
	if !explicit && (ro.GenerateResource == nil || !*ro.GenerateResource) {
		return nil
	}
	seed := ro.CreateOperation
	if seed == "" {
		seed = ro.Operation
	}
	if strings.TrimSpace(seed) == "" {
		return nil
	}
	g := transformer.ResourceCRUD{}
	ro.CreateOperation = seed
	options := resourceOptions{
		readCollectionPath: ro.ReadCollectionPath,
		explicit:           make(map[string]bool),
		created:            true,
	}
	options.add(ro)
	for _, step := range explicitSteps(&g, ro) {
		if strings.TrimSpace(step.ref) == "" {
			continue
		}
		op, reason := inf.index.resolve(step.ref)
		if op == nil {
			inf.reportUnresolved(i, step, reason, "The resource is not generated, because it could not send all of its requests.")
			inf.reported[i] = true
			continue
		}
		*step.op = op
		options.explicit[step.name] = true
	}
	if inf.reported[i] {
		return nil
	}
	if owner, used := inf.claims[keyOf(g.Create)]; used {
		inf.reported[i] = true
		*inf.diags = append(*inf.diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  fmt.Sprintf("resource_overrides[%d] does not create a resource", i),
			Detail: fmt.Sprintf("%s (%q) already belongs to the resource %q. To change that resource, use schema: %s in the override.",
				keyOf(g.Create), seed, owner.resource, owner.resource),
		})
		return nil
	}
	// The override has to match the resource it creates, which is how its other
	// settings are applied. With schema, it matches by name, and resource_name
	// renames the resource later.
	if strings.TrimSpace(ro.Operation) == "" {
		g.Name = transformer.ToSnakeCase(ro.Schema)
	}
	if g.Name == "" {
		g.Name = transformer.ToSnakeCase(ro.ResourceName)
	}
	if g.Name == "" {
		g.Name = resourceNameOfPath(g.Create.Path)
	}
	g.CollectionPath = g.Create.Path
	if g.Read != nil {
		g.InstancePath = g.Read.Path
	}
	g.ID = resourceID(g)
	res := inf.buildResource(g.KeepRequestFields(), options)
	if strings.TrimSpace(ro.Operation) != "" {
		res.SourceOperation = strings.TrimSpace(ro.Operation)
	}
	inf.claimOperations(g, res.Name, options.explicit)
	return &res
}

// resourceNameOfPath returns the last part of a path that is not a parameter,
// in snake_case. Unlike the name of an inferred resource, it is not turned into
// the singular, because the path need not be a collection.
func resourceNameOfPath(path string) string {
	segments := strings.Split(strings.Trim(path, "/"), "/")
	for i := len(segments) - 1; i >= 0; i-- {
		if name := transformer.ToSnakeCase(segments[i]); name != "" && !strings.HasPrefix(segments[i], "{") {
			return name
		}
	}
	return "resource"
}

// emitPutAsCreateInfoDiagnostics surfaces an Info diagnostic for each surviving
// resource whose Create was inferred from the instance-path PUT (PUT-as-create
// upsert). inferredPutCreates is the set of create path templates that
// buildGroupedResources resolved via a PUT; only resources still present in the
// preview (i.e. not dropped by skip: true) and whose create path is in that set
// receive the diagnostic. The emitted list is sorted by resource name so the
// diagnostic order is deterministic for byte-identical generation.
func emitPutAsCreateInfoDiagnostics(preview *ir.ProviderIR, inferredPutCreates map[string]bool, diags *diagnostics.Diagnostics) {
	if len(inferredPutCreates) == 0 {
		return
	}
	type putCreate struct {
		name string
		path string
	}
	var puts []putCreate
	for _, r := range preview.Resources {
		if r.CRUDMapping.Create.Method != string(transformer.MethodPut) {
			continue
		}
		if !inferredPutCreates[r.CRUDMapping.Create.PathTemplate] {
			continue
		}
		puts = append(puts, putCreate{name: r.Name, path: r.CRUDMapping.Create.PathTemplate})
	}
	sort.Slice(puts, func(i, j int) bool { return puts[i].name < puts[j].name })
	for _, p := range puts {
		*diags = append(*diags, diagnostics.Diagnostic{
			Severity: diagnostics.Info,
			Summary:  fmt.Sprintf("using PUT %s as Create (upsert)", p.path),
			Detail: fmt.Sprintf(
				"resource %s: no collection POST exists; the instance-path PUT is used as the Create (upsert) mapping. "+
					"Set use_put_as_create: false to disable, or skip: true on this resource to drop it.",
				p.name),
		})
	}
}

// mediaTypeOf returns the request body media type carried on a transformer
// Operation (resolved from the spec's request body content map, application/json
// preferred). It is nil-safe so a CRUD group missing one step (rare) yields the
// empty media type the generator treats as JSON. The media type drives the
// generated body encoding: JSON, form-urlencoded, multipart, or XML.
func mediaTypeOf(op *transformer.Operation) string {
	if op == nil {
		return ""
	}
	return op.RequestMediaType
}

// envelopeOf returns the response-envelope key carried on a transformer
// Operation (the {data: ...} property the transformer flattened out of the
// response schema). It is nil-safe so a CRUD group missing one step yields the
// empty key the generator treats as "no envelope".
func envelopeOf(op *transformer.Operation) string {
	if op == nil {
		return ""
	}
	return op.ResponseEnvelope
}

// detectResponseInnerPath identifies the property under which a create or
// update response nests the created/updated resource alongside side-effect
// objects. The single-key envelope unwrap (transformer.UnwrapResponseEnvelope)
// strips one {data: ...} wrapper, but some create/update responses wrap the
// resource under a named property of that wrapper (e.g. SpaceTraders
// purchase-ship returns {data:{ship:{...},transaction:{...},agent:{...}}},
// where the ship is under "ship"). After the envelope is stripped the
// response is {ship, transaction, agent}, which does not match the resource
// model directly, so the generator would find no identifier and fail to track
// the resource.
//
// This matches a property of the unwrapped create/update response whose $ref
// (RefName) equals the resource's read response $ref, returning that property
// name so the generator navigates into it before applying the body to the
// model. It returns "" when the response applies directly after the envelope
// unwrap (the create response already IS the resource), when either side has
// no resolvable $ref, or when the match is ambiguous (zero or more than one
// property references the resource schema) — in those cases the generator
// applies the body as-is and surfaces a clear runtime diagnostic if the
// identifier remains unset (fail-loud, never silent).
func detectResponseInnerPath(write, read *transformer.Operation) string {
	if write == nil || write.ResponseSchema == nil || read == nil || read.ResponseSchema == nil {
		return ""
	}
	readRef := strings.TrimSpace(read.ResponseSchema.RefName)
	if readRef == "" {
		return ""
	}
	// The response applies directly when the create/update response itself is
	// the resource (same RefName) — no inner navigation needed.
	if strings.EqualFold(strings.TrimSpace(write.ResponseSchema.RefName), readRef) {
		return ""
	}
	if !strings.EqualFold(write.ResponseSchema.Type, "object") || len(write.ResponseSchema.Properties) == 0 {
		return ""
	}
	var match string
	count := 0
	for name, p := range write.ResponseSchema.Properties {
		if !strings.EqualFold(strings.TrimSpace(p.RefName), readRef) {
			continue
		}
		count++
		if count == 1 {
			match = name
		}
	}
	if count != 1 {
		return ""
	}
	return match
}

// groupSourceOperation returns the operation id that best identifies the group,
// preferring the Create operation id.
func groupSourceOperation(g transformer.ResourceCRUD) string {
	if g.Create != nil && strings.TrimSpace(g.Create.OperationID) != "" {
		return g.Create.OperationID
	}
	if g.Read != nil && strings.TrimSpace(g.Read.OperationID) != "" {
		return g.Read.OperationID
	}
	if g.Delete != nil && strings.TrimSpace(g.Delete.OperationID) != "" {
		return g.Delete.OperationID
	}
	return ""
}

// groupDeprecationMessage returns the deprecation message for a CRUD group whose
// source operation or schema declares deprecated: true, mirroring groupSourceOperation's
// priority (create, then read, then delete) so the message tracks the same
// operation the resource is sourced from.
func groupDeprecationMessage(spec *parser.Spec, g transformer.ResourceCRUD) string {
	if g.Create != nil {
		if op := parserOp(spec, g.Create.Path, string(g.Create.Method)); op != nil && op.Deprecated {
			return deprecationMessage("resource", true)
		}
	}
	if g.Read != nil {
		if op := parserOp(spec, g.Read.Path, string(g.Read.Method)); op != nil && op.Deprecated {
			return deprecationMessage("resource", true)
		}
	}
	if g.Delete != nil {
		if op := parserOp(spec, g.Delete.Path, string(g.Delete.Method)); op != nil && op.Deprecated {
			return deprecationMessage("resource", true)
		}
	}
	// A deprecated schema deprecates the resource that it describes.
	for _, op := range []*transformer.Operation{g.Create, g.Read} {
		if op != nil && ((op.RequestSchema != nil && op.RequestSchema.Deprecated) || (op.ResponseSchema != nil && op.ResponseSchema.Deprecated)) {
			return deprecationMessage("resource", true)
		}
	}
	return ""
}

// parserOp returns the operation for a (path, method) pair with its references
// resolved and its path item's parameters merged in (effectiveOperation), or
// nil when the path or method is absent. method is matched case-insensitively.
func parserOp(spec *parser.Spec, path, method string) *parser.Operation {
	if spec == nil {
		return nil
	}
	pi := spec.Paths[path]
	if pi == nil {
		return nil
	}
	var op *parser.Operation
	switch strings.ToUpper(method) {
	case "GET":
		op = pi.Get
	case "POST":
		op = pi.Post
	case "PUT":
		op = pi.Put
	case "PATCH":
		op = pi.Patch
	case "DELETE":
		op = pi.Delete
	}
	return effectiveOperation(spec, pi, op)
}

// crudGroupDescriptionOp returns the parser operation whose summary/description
// best describes a CRUD-grouped resource, preferring the Create operation then
// the Read (GET instance) operation. A resource's doc page is primarily about
// creating and managing the resource, and the Create operation's description
// ("Create a new X") is usually more accurate than the Read's ("Get X"). It
// feeds operationDescription so a grouped resource gets the same description
// fallback chain as a single-op construct (spec description if a real sentence,
// else summary, else a generated "Manages the X resource." phrase).
func crudGroupDescriptionOp(spec *parser.Spec, g transformer.ResourceCRUD) *parser.Operation {
	if g.Create != nil {
		if op := parserOp(spec, g.Create.Path, string(g.Create.Method)); op != nil {
			return op
		}
	}
	if g.Read != nil {
		if op := parserOp(spec, g.Read.Path, string(g.Read.Method)); op != nil {
			return op
		}
	}
	return nil
}

// isCollectionRead reports whether a CRUD group's Read fetches the whole
// collection rather than one instance: the read operation's own path carries
// no dynamic placeholder (e.g. GigaVUE-FM reads GET /apps/diameter/whitelists
// while delete is DELETE /apps/diameter/whitelists/{alias}) and the read
// response — after the transformer's envelope unwrap — is an array of
// instances. The generated readRemote selects the matching element by
// identifier for such reads.
func isCollectionRead(g transformer.ResourceCRUD, readPath string) bool {
	if g.Read == nil || g.Read.ResponseSchema == nil {
		return false
	}
	if strings.Contains(readPath, "{") {
		return false
	}
	return strings.EqualFold(g.Read.ResponseSchema.Type, "array")
}
