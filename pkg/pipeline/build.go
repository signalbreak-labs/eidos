package pipeline

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/generator"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// resolvePathItemReferences replaces every path item reference by the item it
// refers to. It returns the paths that were references.
func resolvePathItemReferences(spec *parser.Spec, diags *diagnostics.Diagnostics) []string {
	if spec == nil {
		return nil
	}
	var referenced []string
	for _, path := range SortedKeys(spec.Paths) {
		item := spec.Paths[path]
		if item == nil || item.Ref == "" {
			continue
		}
		resolved, refDiags := spec.ResolvePathItemReference(item)
		spec.Paths[path] = resolved
		*diags = append(*diags, refDiags...)
		referenced = append(referenced, path)
	}
	return referenced
}

// separateSharedOperations removes the operationId of an operation that
// several paths share through a path item reference, everywhere but in the
// first of them. Names derive from the operationId, so the same one at two
// paths would produce two constructs of one name; without it, the others are
// named after their path. It runs after the operation filters, which must still
// see the ID on every path.
func separateSharedOperations(spec *parser.Spec, referenced []string, diags *diagnostics.Diagnostics) {
	owners := make(map[string]string)
	for _, path := range SortedKeys(spec.Paths) {
		if !slices.Contains(referenced, path) {
			for _, op := range pathItemOperations(spec.Paths[path]) {
				owners[(*op).OperationID] = path
			}
		}
	}
	for _, path := range referenced {
		for _, op := range pathItemOperations(spec.Paths[path]) {
			id := (*op).OperationID
			owner, shared := owners[id]
			if id == "" || !shared {
				owners[id] = path
				continue
			}
			// The operation itself is shared with the owner, so change a copy.
			own := **op
			own.OperationID = ""
			*op = &own
			loc := own.SourceLocation
			*diags = append(*diags, diagnostics.Diagnostic{
				Severity: diagnostics.Info,
				Summary:  "Operation shared by several paths",
				Detail: fmt.Sprintf("Path %q reuses operation %q of path %q through a $ref. An operationId can only name one operation, so the one at %q is named after its path.",
					path, id, owner, path),
				SourceLocation: &loc,
			})
		}
	}
}

// pathItemOperations returns the slots of the operations a path item declares.
func pathItemOperations(item *parser.PathItem) []**parser.Operation {
	if item == nil {
		return nil
	}
	var ops []**parser.Operation
	for _, op := range []**parser.Operation{&item.Get, &item.Put, &item.Post, &item.Delete, &item.Patch} {
		if *op != nil {
			ops = append(ops, op)
		}
	}
	return ops
}

// BuildResult is the outcome of BuildIR.
type BuildResult struct {
	Provider    *ir.ProviderIR
	Diagnostics diagnostics.Diagnostics
	// MatchedResourceOverrides says, for each resource_overrides entry of the
	// config, whether it applied to a resource. It cannot be derived from
	// Provider: an applied override may have renamed or removed its resource.
	MatchedResourceOverrides []bool
}

// BuildIR assembles the ProviderIR for a converted spec: it filters operations,
// groups them into Terraform constructs, applies the generator.yaml overrides in
// cfg (which may be nil) and runs the provider-wide IR passes. Every lossy or
// ambiguous decision is reported in the returned diagnostics.
//
// maxSchemaNodes caps the size the spec's schemas may expand to, also when
// limits.max_schema_nodes asks for more; zero sets no extra cap. It is for
// callers that do not trust the config. The error is non-nil only when ctx is
// canceled.
func BuildIR(ctx context.Context, spec *parser.Spec, version parser.Version, cfg *config.Config, maxSchemaNodes int) (*BuildResult, error) {
	name := ProviderName(spec, cfg)
	providerVersion := config.DefaultProviderVersion
	if cfg != nil && strings.TrimSpace(cfg.Provider.Version) != "" {
		providerVersion = cfg.Provider.Version
	}

	var description string
	if spec.Info != nil {
		description = spec.Info.Description
	}
	// A generator.yaml provider.description overrides the spec's
	// info.description, mirroring provider.name/version precedence.
	if cfg != nil && strings.TrimSpace(cfg.Provider.Description) != "" {
		description = cfg.Provider.Description
	}

	preview := &ir.ProviderIR{
		Name:              name,
		FullName:          "terraform-provider-" + name,
		TypeName:          name,
		Version:           providerVersion,
		Description:       description,
		SourceSpecVersion: string(version),
	}
	preview.GenerateTerraformTests = cfg != nil && cfg.GenerateTerraformTests != nil && *cfg.GenerateTerraformTests
	preview.Servers = transformer.ServersFromParser(effectiveServers(spec, cfg))

	// Thread the generator.yaml client config onto the provider client IR so the
	// generator can bake the base URL, user agent, timeout, and retry settings
	// into the generated client. clientConfigFromIR guards each
	// field, so a partial ClientIR leaves the other client defaults intact.
	preview.ClientIR = clientIRFromConfig(cfg)
	previewDiags := make(diagnostics.Diagnostics, 0, len(spec.Paths))
	var serverDiags diagnostics.Diagnostics
	preview.ClientIR.BaseURL = resolveBaseURL(spec, cfg, &serverDiags)

	// Thread the generator.yaml pagination config onto the provider client IR.
	// resolvePagination combines it with what the spec says about each list
	// operation once all constructs are known.
	if cfg != nil {
		preview.ClientIR.Pagination = transformer.PaginationFromConfig(cfg.Pagination)
	}
	// Thread the generator.yaml logging config onto the provider client IR so
	// the generator can bake it into the Configure-time client.LoggingConfig.
	preview.ClientIR.Logging = loggingIRFromConfig(cfg)
	// Honor generator.yaml skip_operations / include_operations: drop the
	// matching operations from the spec so CRUD grouping and the per-operation
	// pass both exclude them. Both the CLI generate path and the MCP server
	// funnel through this function, so the filter applies everywhere.
	referencedPaths := resolvePathItemReferences(spec, &previewDiags)
	filterDiags := applyOperationFilters(spec, cfg)
	separateSharedOperations(spec, referencedPaths, &previewDiags)
	// Resolve security before building any construct: the constructs copy the
	// requirements of their operations.
	preview.SecurityIR = buildSecurityIR(spec, cfg, &previewDiags)
	pathOps, opsDiags, err := transformer.OperationsFromSpecWithOptions(ctx, spec, schemaOptions(cfg, maxSchemaNodes))
	if err != nil {
		return nil, err
	}
	// Surface schema-conversion diagnostics (e.g. unrepresentable allOf/oneOf/
	// anyOf composition in nested properties) instead of dropping them silently
	// (fail-loud). Warnings do not break Valid; Errors do.
	previewDiags = append(previewDiags, filterDiags...)
	previewDiags = append(previewDiags, opsDiags...)
	unwrapPaginatedCollections(pathOps, cfg)
	checkExtensions(spec, &previewDiags)
	reportUnusedMethods(spec, &previewDiags)
	// Managed resources come first. Every other operation becomes a construct
	// of its own.
	inf := newInference(spec, name, pathOps, cfg, &previewDiags)
	preview.Resources = inf.buildResources()
	// Remember the resources whose Create was inferred to be a PUT. The Info
	// about it is emitted after the overrides are applied, so that it is left
	// out for a resource that skip: true drops. An override that names the PUT
	// needs no such Info.
	inferredPutCreates := make(map[string]bool)
	for _, r := range preview.Resources {
		create := operationKey{r.CRUDMapping.Create.PathTemplate, r.CRUDMapping.Create.Method}
		if create.method == string(transformer.MethodPut) && !inf.claims[create].explicit {
			inferredPutCreates[create.path] = true
		}
	}
	if err := inf.addOperations(ctx, preview); err != nil {
		return nil, err
	}

	// Practitioners can point the provider at another server than the spec's
	// with the endpoint argument: a staging or self-hosted one, or the mock
	// server of the generated acceptance tests. It comes before the security
	// attributes so that none of them can take its name.
	preview.ConfigSchema.Attributes = append(preview.ConfigSchema.Attributes, endpointAttribute(preview.ClientIR.BaseURL))

	// Map each declared security scheme to the provider-config attributes a
	// practitioner sets to authenticate, and merge them into the config schema.
	// This is the IR-assembly half of the auth wiring: the generated Configure
	// reads these attributes back and constructs the matching client interceptors
	// (pkg/generator/provider_auth.go). Without this, the provider schema has no
	// auth surface and Configure has nothing to read even though the generated
	// client ships ready-made interceptors.
	applySecurityConfigAttributes(preview, &previewDiags)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	matchedOverrides := matchResourceOverrides(preview.Resources, cfg)
	inf.applyConfigOverrides(preview, cfg)
	resolvePagination(preview, cfg, pathOps, &previewDiags)
	// Surface PUT-as-create (upsert) inference with an Info diagnostic so the
	// load-bearing assumption is never silent (AGENTS.md "fail loud, never
	// silently"). Emitted after config overrides so a skip: true opt-out drops
	// both the resource and its Info — the hint it carries ("set skip: true")
	// would otherwise advise an action the practitioner already took. Only
	// inferred PUT-as-create groups qualify (inferredPutCreates); an explicit
	// create_operation override that happens to use a PUT is not an inference.
	emitPutAsCreateInfoDiagnostics(preview, inferredPutCreates, &previewDiags)
	// Report how each resource honors the spec's ETag conditional request
	// headers (If-Match / If-None-Match). Runs after config overrides so the
	// conditional_delete and etag_tracking overrides and skip: true opt-outs
	// are reflected.
	transformer.ConditionalRequestDiagnostics(preview, &previewDiags)
	// Write-only and secret (Sensitive) inference are spec-driven passes, not
	// generator.yaml preferences, so they run unconditionally (even when cfg is
	// nil) after config overrides so override-added constructs are covered too.
	applyWriteOnlyAttributesToProvider(preview, &previewDiags)
	inferSensitiveAttributesToProvider(preview, &previewDiags)

	// List resources share their identity schema with the paired managed
	// resource of the same type name: terraform query types the identities a
	// list resource streams against the managed resource's identity schema
	// (ResourceWithIdentity), so the two must match. Copy the list resource's
	// identity schema onto the managed resource so the generator emits the
	// IdentitySchema method the framework requires; without it terraform query
	// fails with "Identity schema not found for resource type".
	//
	// Registration pairing runs first: it renames promoted list resources to
	// their CRUD group's managed resource so the two share a type name (the
	// framework only registers lists that pair) and warns for lists that
	// cannot pair, which stay unregistered.
	pairListResourceRegistrations(preview, &previewDiags)
	pairListResourceIdentities(preview)
	inf.describeDocs(preview)

	dropUnsupportedSchemes(preview, &previewDiags)
	// A provider that sends no requests has no use for a base URL.
	if generator.ProviderUsesClient(*preview) {
		previewDiags = append(previewDiags, serverDiags...)
	} else {
		generator.RemoveEndpoint(preview)
	}

	previewDiags = append(previewDiags, generator.UnwiredDiagnostics(*preview)...)
	previewDiags = append(previewDiags, generator.ResourceDiagnostics(preview.Resources)...)

	// Two operations that normalize to the same construct name (e.g. duplicate
	// operationIds) would make the generator emit two files at one path. Fail
	// loud here with a diagnostic naming both source operations instead of
	// surfacing a confusing "duplicate output path" error from the generator.
	previewDiags = append(previewDiags, checkDuplicateConstructNames(preview)...)

	for _, r := range preview.Resources {
		if r.Timeouts != nil && *r.Timeouts != (ir.TimeoutConfigIR{}) && !r.HasTimeoutsBlock() {
			previewDiags = append(previewDiags, diagnostics.Diagnostic{
				Severity: diagnostics.Warning,
				Summary:  "Timeouts cannot be configured",
				Detail: fmt.Sprintf("The API has a property for the attribute \"timeouts\" of the resource %q, so the resource has no "+
					"timeouts block. The timeouts of generator.yaml still apply.", r.Name),
			})
		}
	}

	// Enforce the IR schema invariants (SchemaIR.Validate) on the fully
	// assembled provider, post-overrides. A transformer or override bug
	// that produces e.g. both Type and Collection on one node must fail loud
	// here instead of surfacing as an unrelated generated-code compile error.
	for _, verr := range ir.ValidateProviderIR(preview) {
		previewDiags = append(previewDiags, diagnostics.Diagnostic{
			Severity: diagnostics.Error,
			Summary:  "invalid IR schema (transformer/override produced a schema that violates IR invariants)",
			Detail:   verr.Error(),
		})
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &BuildResult{
		Provider:                 preview,
		Diagnostics:              previewDiags,
		MatchedResourceOverrides: matchedOverrides,
	}, nil
}

// schemaOptions returns the schema-conversion options for cfg, which may be
// nil. A positive maxNodes is an upper bound that cfg cannot raise.
func schemaOptions(cfg *config.Config, maxNodes int) transformer.SchemaOptions {
	var opts transformer.SchemaOptions
	if cfg != nil {
		opts.MaxRecursionDepth = cfg.MaxRecursionDepth
		if cfg.Limits != nil {
			opts.MaxSchemaNodes = cfg.Limits.MaxSchemaNodes
		}
	}
	if maxNodes > 0 && (opts.MaxSchemaNodes <= 0 || opts.MaxSchemaNodes > maxNodes) {
		opts.MaxSchemaNodes = maxNodes
	}
	return opts
}

// applyOperationFilters drops operations excluded by generator.yaml
// skip_operations/include_operations. It reports how many, and the patterns
// that match nothing.
func applyOperationFilters(spec *parser.Spec, cfg *config.Config) diagnostics.Diagnostics {
	if cfg == nil {
		return nil
	}
	var diags diagnostics.Diagnostics
	for _, list := range []struct {
		key      string
		patterns []string
	}{{"skip_operations", cfg.SkipOperations}, {"include_operations", cfg.IncludeOperations}} {
		for _, unmatched := range transformer.UnmatchedPatterns(spec, list.patterns) {
			diags = append(diags, diagnostics.Diagnostic{
				Severity: diagnostics.Warning,
				Summary:  list.key + " entry without effect",
				Detail:   unmatched,
			})
		}
	}
	if dropped := transformer.FilterSpecOperations(spec, cfg.SkipOperations, cfg.IncludeOperations); dropped > 0 {
		diags = append(diags, diagnostics.Diagnostic{
			Severity: diagnostics.Info,
			Summary:  "Operations excluded by generator.yaml filters",
			Detail: fmt.Sprintf(
				"skip_operations/include_operations dropped %d operation(s) before inference; "+
					"the excluded operations do not appear in the generated provider.", dropped),
		})
	}
	return diags
}

// addOperations generates constructs from the operations that no managed
// resource uses. OpenAPI 3.1 webhooks are deliberately excluded: a webhook
// describes a callback the API provider makes to the client, not an endpoint
// the server exposes, so classifying it as a provider-side operation would
// generate a wired action that POSTs to a path the server does not host.
// Webhooks are parsed but not mapped to a Terraform construct, and each is
// surfaced with a fail-loud warning so the omission is never silent.
//
// It checks ctx before every operation, since classifying one can take time
// proportional to the whole spec.
func (inf *inference) addOperations(ctx context.Context, preview *ir.ProviderIR) error {
	for _, key := range inf.index.keys {
		if err := ctx.Err(); err != nil {
			return err
		}
		inf.addOperation(preview, key)
	}
	for _, name := range SortedKeys(inf.spec.Webhooks) {
		*inf.diags = append(*inf.diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  fmt.Sprintf("OpenAPI webhook %q is parsed but not mapped to a Terraform construct", name),
			Detail: "Webhook operations describe callbacks the API provider makes to the client, " +
				"not endpoints the server exposes, so no action, resource, or data source is generated for them.",
		})
	}
	return nil
}

// reportUnusedMethods reports the operations whose method no construct can be
// generated from.
func reportUnusedMethods(spec *parser.Spec, diags *diagnostics.Diagnostics) {
	var unused []string
	var location *diagnostics.SourceLocation
	for _, path := range SortedKeys(spec.Paths) {
		pi := spec.Paths[path]
		if pi == nil {
			continue
		}
		for _, op := range []struct {
			method string
			*parser.Operation
		}{{"HEAD", pi.Head}, {"OPTIONS", pi.Options}, {"TRACE", pi.Trace}} {
			if op.Operation == nil {
				continue
			}
			unused = append(unused, op.method+" "+path)
			if location == nil && !op.SourceLocation.IsEmpty() {
				location = &op.SourceLocation
			}
		}
	}
	if len(unused) == 0 {
		return
	}
	*diags = append(*diags, diagnostics.Diagnostic{
		Severity:       diagnostics.Warning,
		Summary:        fmt.Sprintf("%d HEAD, OPTIONS or TRACE operation(s) are not generated", len(unused)),
		Detail:         "No Terraform construct is generated from these methods, so the provider does not send these requests: " + strings.Join(unused, ", ") + ".",
		SourceLocation: location,
	})
}

// SortedKeys returns the keys of m in lexicographic order. It is used to make
// map iteration deterministic so identical requests produce identical IR previews
// and pagination hints.
func SortedKeys[T any](m map[string]T) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// applyWriteOnlyAttributesToProvider runs ApplyWriteOnlyAttributes over every
// ObjectSchemaIR reachable in the provider IR. This ensures that any inferred or
// override-provided schemas receive the _wo/_version transformation. Naming-
// convention conflicts are appended to diags as warnings.
func applyWriteOnlyAttributesToProvider(provider *ir.ProviderIR, diags *diagnostics.Diagnostics) {
	if provider == nil {
		return
	}
	for i := range provider.Resources {
		transformer.ApplyWriteOnlyAttributesWithDiagnostics(&provider.Resources[i].Schema, diags)
	}
	for i := range provider.DataSources {
		transformer.ApplyWriteOnlyAttributesWithDiagnostics(&provider.DataSources[i].Schema, diags)
	}
	for i := range provider.Actions {
		transformer.ApplyWriteOnlyAttributesWithDiagnostics(&provider.Actions[i].ConfigSchema, diags)
	}
	for i := range provider.EphemeralResources {
		transformer.ApplyWriteOnlyAttributesWithDiagnostics(&provider.EphemeralResources[i].ConfigSchema, diags)
		// ResultSchema is also a reachable ObjectSchemaIR; visiting it keeps the
		// "every ObjectSchemaIR reachable" claim in the doc comment true.
		transformer.ApplyWriteOnlyAttributesWithDiagnostics(&provider.EphemeralResources[i].ResultSchema, diags)
	}
	for i := range provider.ListResources {
		transformer.ApplyWriteOnlyAttributesWithDiagnostics(&provider.ListResources[i].ConfigSchema, diags)
		transformer.ApplyWriteOnlyAttributesWithDiagnostics(&provider.ListResources[i].IdentitySchema, diags)
		if provider.ListResources[i].ResourceSchema != nil {
			transformer.ApplyWriteOnlyAttributesWithDiagnostics(provider.ListResources[i].ResourceSchema, diags)
		}
	}
}

// inferSensitiveAttributesToProvider marks string-typed attributes whose names
// indicate a secret (password/secret/token/...) as Sensitive across every
// schema kind the generator renders Sensitive for (resources, data sources,
// ephemeral resources). For schema kinds that ignore Sensitive — action config
// attributes (action.go) and list resource schema attributes (list.go) — it
// emits a Warning per secret-named attribute instead, so the limitation is
// surfaced rather than the secret leaking in state with no signal (fail-loud).
// Existing Sensitive attributes (security-scheme inference, write-only
// processing, overrides) are left untouched; this pass only ever adds.
func inferSensitiveAttributesToProvider(provider *ir.ProviderIR, diags *diagnostics.Diagnostics) {
	if provider == nil {
		return
	}
	for i := range provider.Resources {
		transformer.InferSensitiveAttributes(&provider.Resources[i].Schema)
	}
	for i := range provider.DataSources {
		transformer.InferSensitiveAttributes(&provider.DataSources[i].Schema)
	}
	for i := range provider.EphemeralResources {
		transformer.InferSensitiveAttributes(&provider.EphemeralResources[i].ConfigSchema)
		transformer.InferSensitiveAttributes(&provider.EphemeralResources[i].ResultSchema)
	}
	// Actions and list resources cannot render Sensitive (action.go/list.go);
	// surface the secret-named attributes we cannot mark so they are not
	// silent, and record them in the IR so the generated docs carry a
	// practitioner-facing admonition.
	for i := range provider.Actions {
		provider.Actions[i].UnmarkableSensitiveAttrs = transformer.WarnUnmarkableSensitive(
			&provider.Actions[i].ConfigSchema, "action", provider.Actions[i].TypeName, diags)
	}
	for i := range provider.ListResources {
		name := provider.ListResources[i].TypeName
		var unmarkable []string
		unmarkable = append(unmarkable, transformer.WarnUnmarkableSensitive(
			&provider.ListResources[i].ConfigSchema, "list resource", name, diags)...)
		unmarkable = append(unmarkable, transformer.WarnUnmarkableSensitive(
			&provider.ListResources[i].IdentitySchema, "list resource", name, diags)...)
		if provider.ListResources[i].ResourceSchema != nil {
			unmarkable = append(unmarkable, transformer.WarnUnmarkableSensitive(
				provider.ListResources[i].ResourceSchema, "list resource", name, diags)...)
		}
		provider.ListResources[i].UnmarkableSensitiveAttrs = unmarkable
	}
}

// clientIRFromConfig translates the generator.yaml client config onto the
// provider client IR. config.ClientConfig is the user-facing generator.yaml
// shape; ClientIR uses the generated client's field names. Duration fields are
// converted from the config Duration wrapper to time.Duration. Returns a
// zero-value ClientIR when no client config is set, so the generator's
// clientConfigFromIR guards fall back to the defaults.
func clientIRFromConfig(cfg *config.Config) ir.ClientIR {
	var out ir.ClientIR
	if cfg == nil || cfg.Client == nil {
		return out
	}
	out.UserAgent = cfg.Client.UserAgent
	out.RetryMax = cfg.Client.RetryMax
	if cfg.Client.Timeout != nil {
		timeout := cfg.Client.Timeout.Duration()
		out.Timeout = &timeout
	}
	if cfg.Client.RetryWaitMin != nil {
		out.RetryWaitMin = cfg.Client.RetryWaitMin.Duration()
	}
	if cfg.Client.RetryWaitMax != nil {
		out.RetryWaitMax = cfg.Client.RetryWaitMax.Duration()
	}
	return out
}

// loggingIRFromConfig translates the generator.yaml logging config onto the
// provider client IR. config.LoggingConfig is the user-facing generator.yaml
// shape; LoggingIR uses the generated client's field names (FilePath→LogFile).
// Enabled is dropped: logging is enabled iff LogFile is non-empty, matching
// the generated client's New guard. Returns nil when no logging config is set.
func loggingIRFromConfig(cfg *config.Config) *ir.LoggingIR {
	if cfg == nil || cfg.Logging == nil {
		return nil
	}
	logging := &ir.LoggingIR{
		CaptureRequestHeaders:  cfg.Logging.CaptureRequestHeaders,
		CaptureRequestBody:     cfg.Logging.CaptureRequestBody,
		CaptureResponseHeaders: cfg.Logging.CaptureResponseHeaders,
		CaptureResponseBody:    cfg.Logging.CaptureResponseBody,
		MaxBodyBytes:           cfg.Logging.MaxBodyBytes,
		RedactHeaders:          cfg.Logging.RedactHeaders,
	}
	if cfg.Logging.Enabled {
		logging.LogFile = cfg.Logging.FilePath
	}
	return logging
}

// providerRepositoryPrefix starts the name of every provider's repository.
const providerRepositoryPrefix = "terraform-provider-"

// ProviderName returns the provider name: the generator.yaml provider.name when
// set, otherwise a name derived from the spec title.
func ProviderName(spec *parser.Spec, cfg *config.Config) string {
	if cfg != nil && strings.TrimSpace(cfg.Provider.Name) != "" {
		return cfg.Provider.Name
	}
	if spec.Info != nil && strings.TrimSpace(spec.Info.Title) != "" {
		// Terraform provider type names allow only letters, digits, and hyphens
		// (no underscores or dots), so derive the default from the title as
		// kebab-case rather than snake_case (e.g. "Example Cloud API" ->
		// "example-cloud-api", not the invalid "example_cloud_api").
		name := transformer.ToProviderTypeName(spec.Info.Title)
		// A spec titled after its provider repository: Terraform rejects a
		// provider type with this prefix, which belongs to the repository only.
		for strings.HasPrefix(name, providerRepositoryPrefix) {
			name = strings.TrimPrefix(name, providerRepositoryPrefix)
		}
		if name != "" && name != strings.TrimSuffix(providerRepositoryPrefix, "-") {
			return name
		}
	}
	return "generated"
}

// addOperation generates the constructs for one operation. The caller visits
// the operations in a fixed order, which decides the order of the constructs.
func (inf *inference) addOperation(preview *ir.ProviderIR, key operationKey) {
	op := parserOp(inf.spec, key.path, key.method)
	if op == nil {
		return
	}
	pathOps, diags := inf.index.pathOps, inf.diags
	var kinds []operationKind
	if owner, used := inf.claims[key]; !used {
		kinds = inf.classify(key, op)
	} else if !owner.explicit {
		// The resource was inferred, so what generator.yaml asks for is
		// generated too.
		kinds = inf.requested[key]
		for _, kind := range kinds {
			inf.report(diagnostics.Info, key, fmt.Sprintf("%s is used by two constructs", key), fmt.Sprintf(
				"generator.yaml asks for this: %s. The inferred resource %q uses the operation too. "+
					"To keep only one of them, remove the override, or set skip: true in a resource_overrides entry for the resource.",
				kind, owner.resource))
		}
	}
	// rename replaces a name that another operation has, too.
	rename := func(name, typeName, fullName *string) {
		if distinct, ok := inf.names[key]; ok {
			*typeName = strings.TrimSuffix(*typeName, *name) + distinct
			*fullName = strings.TrimSuffix(*fullName, *name) + distinct
			*name = distinct
		}
	}
	for _, kind := range kinds {
		switch kind {
		case kindDataSource:
			ds := dataSourceFromOperation(op, inf.provider, key.path, key.method, pathOps, diags)
			rename(&ds.Name, &ds.TypeName, &ds.FullName)
			preview.DataSources = append(preview.DataSources, ds)
		case kindAction:
			a := actionFromOperation(op, inf.provider, key.path, key.method, pathOps, diags)
			rename(&a.Name, &a.TypeName, &a.FullName)
			preview.Actions = append(preview.Actions, a)
		case kindEphemeral:
			er := ephemeralFromOperation(inf.spec, op, inf.provider, key.path, key.method, pathOps, diags)
			rename(&er.Name, &er.TypeName, &er.FullName)
			preview.EphemeralResources = append(preview.EphemeralResources, er)
			// The operations that renew and close it do not become actions.
			// Their paths extend this one, so they are visited later.
			for _, m := range []*ir.OperationMappingIR{er.RenewMapping, er.CloseMapping} {
				if m != nil {
					inf.claims[operationKey{m.PathTemplate, m.Method}] = claim{resource: er.Name}
				}
			}
		case kindListResource:
			var identity []string
			collection := key.path
			if g := inf.lists[key]; g != nil {
				identity = transformer.PathPlaceholders(g.InstancePath)
				collection = g.CollectionPath
			}
			lr := listResourceFromOperation(op, inf.provider, key.path, key.method, pathOps, identity, diags)
			lr.CollectionPath = collection
			rename(&lr.Name, &lr.TypeName, &lr.FullName)
			preview.ListResources = append(preview.ListResources, lr)
			warnListUniqueItems(diags, pathOps, key.path, key.method)
		case kindFunction:
			f := functionFromOperation(op, inf.provider, key.path, key.method, pathOps)
			rename(&f.Name, &f.TypeName, &f.FullName)
			preview.Functions = append(preview.Functions, f)
		}
	}
}

// warnListUniqueItems surfaces a fail-loud warning when a list-classified
// operation declares uniqueItems on its response array. The experimental
// list/schema package has no Set types, so the generator downgrades a Set
// element to a List (list.go:372). The warning is emitted here — the only
// place the resolved response schema is reachable for a list-classified
// operation — instead of leaving the downgrade silent.
func warnListUniqueItems(diags *diagnostics.Diagnostics, pathOps map[string]map[transformer.HTTPMethod]transformer.Operation, path, method string) {
	if top := lookupTransformerOp(pathOps, path, method); top != nil && top.ResponseSchema != nil &&
		strings.EqualFold(top.ResponseSchema.Type, "array") && top.ResponseSchema.UniqueItems {
		*diags = append(*diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  "uniqueItems on a list resource is not supported by the list/schema API; falling back to List",
			Detail: fmt.Sprintf(
				"The list endpoint %s %s declares a response array with uniqueItems: true, "+
					"but the Terraform Plugin Framework list/schema package has no Set types, so the "+
					"generated list resource models the collection as a List (duplicates allowed).",
				strings.ToUpper(method), path),
		})
	}
}

// BuildProviderIR builds a ProviderIR from inline spec content. It is
// BuildProviderIRContext without a name or cancellation.
func BuildProviderIR(spec []byte, cfg *config.Config) (*ir.ProviderIR, parser.Version, diagnostics.Diagnostics, error) {
	return BuildProviderIRContext(context.Background(), Source{Data: spec}, cfg)
}

// BuildProviderIRContext parses and validates an OpenAPI document and builds a
// ProviderIR from it, applying the generator.yaml settings in cfg (which may be
// nil).
//
// The returned diagnostics are the warnings and errors from parsing, validation
// and the build; callers must check them for errors even when err is nil. err
// is non-nil when no IR could be built or ctx was canceled.
func BuildProviderIRContext(ctx context.Context, src Source, cfg *config.Config) (*ir.ProviderIR, parser.Version, diagnostics.Diagnostics, error) {
	root, err := src.Load()
	if err != nil {
		return nil, parser.VersionUnknown, nil, fmt.Errorf("failed to load spec: %w", err)
	}

	version, versionDiags := parser.DetectVersion(root)
	if diagnostics.Diagnostics(versionDiags).HasErrors() {
		return nil, version, diagnostics.Diagnostics(versionDiags), fmt.Errorf("failed to detect OpenAPI version: %s", diagnosticDetails(versionDiags))
	}

	sp, convertDiags, err := ConvertForVersion(root, version)
	if err != nil {
		return nil, version, append(diagnostics.Diagnostics(versionDiags), convertDiags...), fmt.Errorf("failed to convert OpenAPI spec: %w", err)
	}
	if err := EnableLocalReferences(sp, root, src.Name, version); err != nil {
		return nil, version, append(diagnostics.Diagnostics(versionDiags), convertDiags...), fmt.Errorf("failed to initialize local $ref resolution: %w", err)
	}

	allDiags := append(diagnostics.Diagnostics(versionDiags), convertDiags...)
	// Run the same structural and document-aware $ref validation the HTTP
	// /validate endpoint applies. Without it, generation could silently drop a
	// dangling reference and emit an empty-schema resource instead of failing.
	allDiags = append(allDiags, parser.Validate(root, sp, version)...)
	result, err := BuildIR(ctx, sp, version, cfg, 0)
	if err != nil {
		return nil, version, allDiags, err
	}
	allDiags = append(allDiags, result.Diagnostics...)
	// BuildIR has applied the operation filters, so it is now known which parts
	// of the spec the provider depends on.
	return result.Provider, version, sp.ScopeDiagnostics(allDiags), nil
}
