// Package generator emits Terraform provider source code, documentation, tests,
// and release artifacts.
package generator

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// GenerateConfig converts a ProviderIR into a generator.yaml Config.
//
// The returned Config covers every top-level field defined in
// PROJECT_DESIGN.md#14: provider, servers, security (auth), resources,
// data_sources, actions, ephemeral_resources, list_resources, polymorphism,
// timeouts, pagination, logging, and generate_terraform_tests.
func GenerateConfig(providerIR ir.ProviderIR) (*config.Config, error) {
	return GenerateConfigWithBase(providerIR, nil)
}

// GenerateConfigWithBase converts a ProviderIR into a generator.yaml Config,
// preserving the input-only sections of an existing generator.yaml (base) that
// the IR does not model: the spec: block, generation: toggles, provider
// author/license/repository/contact_email metadata, client/naming/security/
// limits settings, operation filters, and the *bool feature toggles. Without
// the overlay, the emitted config was a lossy round-trip: re-generating from
// the output directory silently dropped those settings. base may be nil
// (starter configs from a bare spec).
func GenerateConfigWithBase(providerIR ir.ProviderIR, base *config.Config) (*config.Config, error) {
	cfg := &config.Config{
		Provider: config.ProviderConfig{
			Name:            providerIR.Name,
			DisplayName:     providerIR.FullName,
			Version:         defaultVersion(providerIR.Version),
			Description:     providerIR.Description,
			ProtocolVersion: config.DefaultProtocolVersion,
		},
		Servers:                convertServers(providerIR.Servers),
		ResourceOverrides:      convertResources(providerIR),
		DatasourceOverrides:    convertDatasources(providerIR),
		ActionOverrides:        convertActions(providerIR.Actions),
		EphemeralOverrides:     convertEphemeralResources(providerIR.EphemeralResources),
		ListResourceOverrides:  convertListResources(providerIR.ListResources),
		FunctionOverrides:      convertFunctions(providerIR.Functions),
		Auth:                   convertAuth(providerIR.SecurityIR),
		Pagination:             convertPagination(providerIR.ClientIR.Pagination),
		Logging:                convertLogging(providerIR.ClientIR.Logging),
		GenerateTerraformTests: boolPtr(providerIR.GenerateTerraformTests),
	}

	// Derive any polymorphism configuration from union schemas discovered in the IR.
	cfg.Polymorphism = convertPolymorphism(detectUnions(providerIR))
	if cfg.Polymorphism != nil && slices.ContainsFunc(providerIR.Resources, func(r ir.ResourceIR) bool { return r.VariantOf != "" }) {
		// A global strategy would undo the split of the other schemas.
		for i := range cfg.Polymorphism.OneOf {
			cfg.Polymorphism.OneOf[i].Strategy = cfg.Polymorphism.Strategy
		}
		cfg.Polymorphism.Strategy = ""
	}

	// Preserve the input config's sections the IR does not carry before
	// defaults and validation run, so the emitted generator.yaml round-trips
	// losslessly.
	overlayBaseConfig(cfg, base)

	config.ApplyDefaults(cfg)
	if err := config.Validate(cfg); err != nil {
		return nil, fmt.Errorf("generated config is invalid: %w", err)
	}

	return cfg, nil
}

// overlayBaseConfig copies the input-only sections of base onto cfg verbatim.
// These sections have no IR representation, so reconstructing them from the
// provider IR is impossible; copying them is what makes the emitted
// generator.yaml a faithful round-trip of the one the run consumed. Fields the
// IR does model (provider name/description, servers, auth, resource overrides
// and their timeouts, pagination, logging, tests) are deliberately left as the IR-derived
// values: the IR already reflects whatever the base config contributed to them.
func overlayBaseConfig(cfg, base *config.Config) {
	if base == nil {
		return
	}
	cfg.Spec = base.Spec
	cfg.GlobalTimeouts = base.GlobalTimeouts
	cfg.Generation = base.Generation
	if strings.TrimSpace(base.Provider.DisplayName) != "" {
		cfg.Provider.DisplayName = base.Provider.DisplayName
	}
	cfg.Provider.Author = base.Provider.Author
	cfg.Provider.ContactEmail = base.Provider.ContactEmail
	cfg.Provider.License = base.Provider.License
	cfg.Provider.Repository = base.Provider.Repository
	cfg.Provider.Namespace = base.Provider.Namespace
	cfg.Client = base.Client
	cfg.Security = base.Security
	cfg.Naming = base.Naming
	cfg.SkipOperations = base.SkipOperations
	cfg.IncludeOperations = base.IncludeOperations
	cfg.Limits = base.Limits
	cfg.UsePutAsCreate = base.UsePutAsCreate
	cfg.SignRelease = base.SignRelease
	cfg.GoModule = base.GoModule
	cfg.MaxRecursionDepth = base.MaxRecursionDepth
}

// MarshalConfig serializes a ProviderIR into generator.yaml bytes.
func MarshalConfig(providerIR ir.ProviderIR) ([]byte, error) {
	return MarshalConfigWithBase(providerIR, nil)
}

// MarshalConfigWithBase serializes a ProviderIR into generator.yaml bytes,
// preserving the input-only sections of base (see GenerateConfigWithBase).
func MarshalConfigWithBase(providerIR ir.ProviderIR, base *config.Config) ([]byte, error) {
	cfg, err := GenerateConfigWithBase(providerIR, base)
	if err != nil {
		return nil, err
	}
	return yaml.Marshal(cfg)
}

// ConfigFileWithBase is ConfigFile with an input generator.yaml (base) whose
// input-only sections are preserved in the emitted file (see
// GenerateConfigWithBase). base may be nil.
func ConfigFileWithBase(providerIR ir.ProviderIR, base *config.Config) File {
	return safeFile("generator.yaml", func() File {
		data, err := MarshalConfigWithBase(providerIR, base)
		if err != nil {
			return ErrorFile("generator.yaml", fmt.Errorf("failed to marshal generator.yaml: %w", err))
		}
		return File{
			Path: "generator.yaml",
			Render: func(w io.Writer) error {
				_, err := w.Write(data)
				return err
			},
		}
	})
}

func defaultVersion(v string) string {
	if strings.TrimSpace(v) == "" {
		return config.DefaultProviderVersion
	}
	return v
}

// convertLogging maps a LoggingIR back to the generator.yaml logging section.
// It is the exact inverse of the transformer's forward mapping (handler.go's
// buildLoggingIR: Enabled -> LogFile=FilePath, capture flags/max/redact copied):
// FilePath gets FilePath and Enabled is derived from a non-empty LogFile, so
// feeding the emitted `logging:` section back into a run reproduces the same
// ClientIR.Logging and the same generated LoggingConfig. When the IR has
// no logging configured (a run without a logging section), nil is returned so
// the canonical generator.yaml stays honest instead of declaring logging
// defaults the generated code never applied.
func convertLogging(l *ir.LoggingIR) *config.LoggingConfig {
	if l == nil {
		return nil
	}
	return &config.LoggingConfig{
		Enabled:                l.LogFile != "",
		FilePath:               l.LogFile,
		CaptureRequestHeaders:  l.CaptureRequestHeaders,
		CaptureRequestBody:     l.CaptureRequestBody,
		CaptureResponseHeaders: l.CaptureResponseHeaders,
		CaptureResponseBody:    l.CaptureResponseBody,
		MaxBodyBytes:           l.MaxBodyBytes,
		RedactHeaders:          l.RedactHeaders,
	}
}

func convertServers(servers []ir.ServerIR) []config.ServerConfig {
	out := make([]config.ServerConfig, 0, len(servers))
	for _, s := range servers {
		variables := make(map[string]config.ServerVariableConfig, len(s.Variables))
		for name, v := range s.Variables {
			variables[name] = config.ServerVariableConfig{
				Default:     v.Default,
				Enum:        v.Enum,
				Description: v.Description,
			}
		}
		out = append(out, config.ServerConfig{
			URL:         s.URL,
			Description: s.Description,
			Variables:   variables,
		})
	}
	return out
}

func convertResources(provider ir.ProviderIR) []config.ResourceOverride {
	resources := provider.Resources
	out := make([]config.ResourceOverride, 0, len(resources))
	for _, r := range resources {
		var timeouts *config.TimeoutConfig
		if r.Timeouts != nil {
			timeouts = convertTimeoutConfigIR(r.Timeouts)
		}

		schemaName := r.Name
		if schemaName == "" {
			schemaName = r.TypeName
		}

		writeOnly := extractWriteOnlyAttributes(r.Schema)
		computed := extractComputedAttributes(r.Schema)
		forceNew := extractForceNewAttributes(r.Schema)
		useStateForUnknown := extractUseStateForUnknownAttributes(r.Schema)
		sensitive := extractSensitiveAttributes(r.Schema)

		ro := config.ResourceOverride{
			Operation:           r.SourceOperation,
			ResourceName:        r.Name,
			IDAttribute:         r.IDAttribute,
			ImportFormat:        r.ImportIDFormat,
			AllowComputedImport: r.AllowComputedImport,
			Timeouts:            timeouts,
			ForceNew:            forceNew,
			ComputedAttributes:  computed,
			UseStateForUnknown:  useStateForUnknown,
			SensitiveAttributes: sensitive,
			WriteOnlyAttributes: writeOnly,
			// Excluded attributes are gone from the schema, so unlike the other
			// attribute overrides they cannot be re-extracted from the IR; re-emit
			// the recorded names for every resource that carries them (inferred or
			// override-created) so a normalized generator.yaml round-trips.
			ExcludeAttributes: r.ExcludedAttributes,
			// Path-param transforms are a property of the substituted value and
			// apply to inferred resources too, so re-emit them for every resource
			// that carries them.
			PathParamTransforms: r.PathParamTransforms,
			// Conditional-request overrides tune spec-declared ETag headers and
			// apply to inferred resources too, so re-emit them whenever set.
			ConditionalDelete: r.ConditionalDelete,
			ETagTracking:      etagTrackingOverride(r),
			Description:       r.Description,
		}
		// Emit exactly one match key. Operation is the authoritative key (it
		// takes precedence when both are set), so emitting Schema alongside it
		// produced a "both are set" warning on every reload of the emitted
		// config — 87 warnings on gigavuecore — while the Schema key was
		// ignored anyway. Schema is emitted only when there is no source
		// operation to key on.
		if r.SourceOperation == "" {
			ro.Schema = schemaName
		}
		// The variants of a split schema share their operations, so only their
		// names tell them apart.
		if r.VariantOf != "" {
			ro.Operation, ro.Schema = "", schemaName
		}
		// Override-created resources (promoted from a resource_override with
		// generate_resource/create_operation/...) are not reproducible from CRUD
		// inference alone. Re-emit generate_resource plus the CRUD operation ids
		// so a normalized generator.yaml round-trips instead of silently dropping
		// the resource on regeneration. Inferred resources stay bare; the
		// grouping pass reproduces them without these fields.
		if r.OverrideCreated {
			ro.GenerateResource = boolPtr(true)
			ro.CreateOperation = operationRef(r.CRUDMapping.Create)
			ro.ReadOperation = operationRef(r.CRUDMapping.Read)
			if r.CRUDMapping.Update != nil {
				ro.UpdateOperation = operationRef(*r.CRUDMapping.Update)
			}
			ro.DeleteOperation = operationRef(r.CRUDMapping.Delete)
			// The create-response-only attributes, path-param mapping, and nested
			// collection read path are not reproducible from inference, so re-emit
			// them for round-trip too.
			ro.IncludeCreateResponseAttributes = r.IncludeCreateResponseAttributes
			ro.PathParams = r.PathParamOverrides
			ro.ReadCollectionPath = r.CRUDMapping.Read.NestedCollectionPath
		}
		// A data source emitted by the resource_overrides.generate_datasource
		// opt-in carries the resource's SourceOperation (not the read operation's)
		// as its marker. Re-emit generate_datasource + datasource_name so a
		// normalized generator.yaml round-trips instead of silently dropping the
		// data source on regeneration.
		for _, ds := range provider.DataSources {
			if ds.SourceOperation != "" && ds.SourceOperation == r.SourceOperation {
				ro.GenerateDatasource = boolPtr(true)
				ro.DatasourceName = ds.Name
				ro.DatasourceDescription = ds.Description
				break
			}
		}
		out = append(out, ro)
	}
	return out
}

// operationRef returns the reference to an operation for generator.yaml.
func operationRef(m ir.OperationMappingIR) string {
	if m.OperationID != "" {
		return m.OperationID
	}
	return mappingString(m)
}

func convertDatasources(provider ir.ProviderIR) []config.DatasourceOverride {
	// Skip data sources emitted by the generate_datasource opt-in: they carry the
	// resource's SourceOperation as their marker, and convertResources re-emits
	// generate_datasource for them. Emitting a DatasourceOverride here too would
	// key it on the resource's create operation — semantically wrong for a data
	// source override — and duplicate the data source on regeneration.
	resourceDerived := make(map[string]bool)
	for _, r := range provider.Resources {
		if r.SourceOperation != "" {
			resourceDerived[r.SourceOperation] = true
		}
	}
	ds := provider.DataSources
	out := make([]config.DatasourceOverride, 0, len(ds))
	for _, d := range ds {
		if d.SourceOperation != "" && resourceDerived[d.SourceOperation] {
			continue
		}
		// Match the transformer's override resolution, which keys data source
		// overrides against SourceOperation (transformer/override.go). Every
		// sibling converter uses SourceOperation with a Name fallback; using
		// Name directly here produced generator.yaml files that failed to
		// match overrides whenever Name != SourceOperation.
		op := d.SourceOperation
		if op == "" {
			op = d.Name
		}
		out = append(out, config.DatasourceOverride{
			Operation:      op,
			DatasourceName: d.Name,
			Description:    d.Description,
		})
	}
	return out
}

func convertActions(actions []ir.ActionIR) []config.ActionOverride {
	out := make([]config.ActionOverride, 0, len(actions))
	for _, a := range actions {
		op := a.SourceOperation
		if op == "" {
			op = a.Name
		}
		out = append(out, config.ActionOverride{
			Operation:        op,
			Name:             a.Name,
			Description:      a.Description,
			ProgressMessages: a.ProgressMessages,
			ModifyPlan:       a.ModifyPlan,
		})
	}
	return out
}

func convertEphemeralResources(ephemerals []ir.EphemeralResourceIR) []config.EphemeralOverride {
	out := make([]config.EphemeralOverride, 0, len(ephemerals))
	for _, e := range ephemerals {
		op := e.SourceOperation
		if op == "" {
			op = e.Name
		}
		out = append(out, config.EphemeralOverride{
			Operation:    op,
			Name:         e.Name,
			Description:  e.Description,
			OpenMapping:  mappingString(e.OpenMapping),
			CloseMapping: mappingStringPtr(e.CloseMapping),
			RenewMapping: mappingStringPtr(e.RenewMapping),
			ResultFields: convertResultFields(e.ResultSchema),
		})
	}
	return out
}

func convertListResources(lists []ir.ListResourceIR) []config.ListResourceOverride {
	out := make([]config.ListResourceOverride, 0, len(lists))
	for _, l := range lists {
		resourceName := l.Name
		if resourceName == "" {
			resourceName = l.TypeName
		}

		lo := config.ListResourceOverride{
			ConfigSchema: convertListConfigSchema(l.ConfigSchema),
			Pagination:   convertPagination(l.PaginationOverride),
		}
		// Emit exactly one match key, mirroring convertResources: Operation is
		// authoritative when set, and emitting Resource alongside it produced a
		// "both are set" warning on every reload (119 on gigavuecore). When
		// there is no source operation, Resource (the paired managed resource
		// name) is the only key that can match, so the previous name fallback
		// into Operation is dropped too.
		if l.SourceOperation != "" {
			lo.Operation = l.SourceOperation
		} else {
			lo.Resource = resourceName
		}
		out = append(out, lo)
	}
	return out
}

func convertFunctions(functions []ir.FunctionIR) []config.FunctionOverride {
	out := make([]config.FunctionOverride, 0, len(functions))
	for _, f := range functions {
		op := f.SourceOperation
		if op == "" {
			op = f.Name
		}
		out = append(out, config.FunctionOverride{
			Operation:  op,
			Name:       f.Name,
			Type:       f.TypeName,
			Arguments:  convertFunctionArguments(f.Arguments),
			ReturnType: schemaTypeString(f.ReturnType),
		})
	}
	return out
}

// convertAuth returns an auth entry for each security scheme that can have one.
// Its name says which scheme it is for, so several schemes of a type are not
// mixed up. It repeats the settings of the scheme that the entry can change, and
// only has environment variables that were configured.
func convertAuth(sec ir.SecurityIR) []config.AuthConfig {
	out := make([]config.AuthConfig, 0, len(sec.Schemes))
	for _, scheme := range sec.Schemes {
		if ac := convertSecurityScheme(scheme); ac.Scheme != "" {
			ac.Name = scheme.Name
			out = append(out, ac)
		}
	}
	return out
}

// convertSecurityScheme returns the auth entry for a scheme without its name, or
// an empty one if auth entries cannot be for such schemes.
func convertSecurityScheme(scheme ir.SecuritySchemeIR) config.AuthConfig {
	ac := config.AuthConfig{EnvVar: scheme.EnvVar}
	switch scheme.Type {
	case ir.SecuritySchemeAPIKey:
		ac.Scheme = "apiKey"
		// Keys in the query or in a cookie have no header.
		if scheme.In == "header" || scheme.In == "" {
			ac.HeaderName = scheme.NameField
		}
	case ir.SecuritySchemeHTTP:
		if kind := strings.ToLower(scheme.Scheme); kind == "basic" || kind == "bearer" {
			ac.Scheme = kind
		}
	case ir.SecuritySchemeOAuth2:
		ac.Scheme = "oauth2"
		ac.Flow = scheme.SelectedFlow
		ac.TokenURL = oauth2TokenURL(scheme)
		ac.ClientIDEnv = scheme.ClientIDEnv
		ac.ClientSecretEnv = scheme.ClientSecretEnv
	case ir.SecuritySchemeOpenIDConnect:
		ac.Scheme = "oauth2"
		ac.Flow = config.OpenIDConnectFlow
		ac.DiscoveryURL = scheme.OpenIDConnectURL
		ac.ClientIDEnv = scheme.ClientIDEnv
		ac.ClientSecretEnv = scheme.ClientSecretEnv
	}
	return ac
}

// oauth2TokenURL returns the token URL of the OAuth2 flow the generated provider
// will use: the flow named by the scheme's SelectedFlow override when set,
// otherwise the priority-order first declared flow. A generator.yaml `auth:`
// token_url override is applied to that flow by ApplyAuthOverrides, so reading
// the active flow here preserves the override through the round-trip.
func oauth2TokenURL(scheme ir.SecuritySchemeIR) string {
	if scheme.Flows == nil {
		return ""
	}
	switch scheme.SelectedFlow {
	case "client_credentials":
		if scheme.Flows.ClientCredentials != nil {
			return scheme.Flows.ClientCredentials.TokenURL
		}
	case "password":
		if scheme.Flows.Password != nil {
			return scheme.Flows.Password.TokenURL
		}
	case "authorization_code":
		if scheme.Flows.AuthorizationCode != nil {
			return scheme.Flows.AuthorizationCode.TokenURL
		}
	case "implicit":
		if scheme.Flows.Implicit != nil {
			return scheme.Flows.Implicit.TokenURL
		}
	}
	switch {
	case scheme.Flows.ClientCredentials != nil:
		return scheme.Flows.ClientCredentials.TokenURL
	case scheme.Flows.Password != nil:
		return scheme.Flows.Password.TokenURL
	case scheme.Flows.AuthorizationCode != nil:
		return scheme.Flows.AuthorizationCode.TokenURL
	}
	return ""
}

func convertPagination(pag *ir.PaginationIR) *config.PaginationConfig {
	if pag == nil {
		return nil
	}
	return &config.PaginationConfig{
		Style:            pag.Style,
		PageParam:        pag.PageParam,
		PageStart:        pag.PageStart,
		PageUnit:         pag.PageUnit,
		PerPageParam:     pag.PerPageParam,
		PageSize:         pag.PageSize,
		TotalCountHeader: pag.TotalCountHeader,
		NextLinkHeader:   pag.NextLinkHeader,
		CursorField:      pag.CursorField,
		CursorParam:      pag.CursorParam,
	}
}

func convertTimeoutConfigIR(t *ir.TimeoutConfigIR) *config.TimeoutConfig {
	if t == nil {
		return nil
	}
	out := &config.TimeoutConfig{}
	hasAny := false
	if t.Create != nil {
		out.Create = durationPtr(config.Duration(*t.Create))
		hasAny = true
	}
	if t.Read != nil {
		out.Read = durationPtr(config.Duration(*t.Read))
		hasAny = true
	}
	if t.Update != nil {
		out.Update = durationPtr(config.Duration(*t.Update))
		hasAny = true
	}
	if t.Delete != nil {
		out.Delete = durationPtr(config.Duration(*t.Delete))
		hasAny = true
	}
	if !hasAny {
		return nil
	}
	return out
}

// convertListConfigSchema converts list-resource filter/search arguments. An
// attribute is marked Optional when it is explicitly optional or when it is not
// explicitly required; this treats unset optionality as optional for list filter
// parameters, which is the expected default for search arguments.
func convertListConfigSchema(schema ir.ObjectSchemaIR) []config.ListConfigSchema {
	out := make([]config.ListConfigSchema, 0, len(schema.Attributes))
	for _, attr := range schema.Attributes {
		optional := attr.Optional || !attr.Required
		out = append(out, config.ListConfigSchema{
			Name:        attr.Name,
			Type:        schemaTypeString(attr.Schema),
			Optional:    &optional,
			Description: attr.Description,
		})
	}
	return out
}

func convertResultFields(schema ir.ObjectSchemaIR) []config.ResultField {
	out := make([]config.ResultField, 0, len(schema.Attributes))
	for _, attr := range schema.Attributes {
		out = append(out, config.ResultField{
			Name:      attr.Name,
			Type:      schemaTypeString(attr.Schema),
			Sensitive: attr.Sensitive,
		})
	}
	return out
}

func convertFunctionArguments(args []ir.FunctionParamIR) []config.FunctionArgument {
	out := make([]config.FunctionArgument, 0, len(args))
	for _, a := range args {
		out = append(out, config.FunctionArgument{
			Name: a.Name,
			Type: schemaTypeString(a.Schema),
		})
	}
	return out
}

func schemaTypeString(s ir.SchemaIR) string {
	if s.Type != "" {
		return string(s.Type)
	}
	if s.Collection != nil {
		return fmt.Sprintf("%s(%s)", s.Collection.Kind, schemaTypeString(s.Collection.ElementType))
	}
	if s.Union != nil {
		return "dynamic"
	}
	if len(s.Attributes) > 0 || len(s.Blocks) > 0 {
		return "object"
	}
	return "string"
}

func mappingString(m ir.OperationMappingIR) string {
	if m.Method == "" && m.PathTemplate == "" {
		return ""
	}
	return fmt.Sprintf("%s %s", m.Method, m.PathTemplate)
}

func mappingStringPtr(m *ir.OperationMappingIR) string {
	if m == nil {
		return ""
	}
	return mappingString(*m)
}

func extractWriteOnlyAttributes(schema ir.ObjectSchemaIR) []config.WriteOnlyAttribute {
	var attrs []config.WriteOnlyAttribute
	// Dedupe by the full dotted path, not the bare leaf name: two attributes
	// named "name" at different nesting levels are distinct write-only arguments
	// and must not collapse into a single config entry.
	seen := make(map[string]struct{})
	walkObjectSchemaWithPath(schema, func(attr ir.AttributeIR, path string) {
		// AttributeIR is the single source of truth for attribute flags; the
		// embedded SchemaIR no longer duplicates them.
		// Nested write-only attributes come from the spec, so they need no
		// override. The generated name ends in _wo; an override has the name
		// that the attribute gets it from.
		if attr.WriteOnly && !strings.Contains(path, ".") {
			if _, ok := seen[path]; !ok {
				name := attr.Name
				if attr.WireName != "" && transformer.SanitizeAttributeName(attr.WireName)+"_wo" == name {
					name = strings.TrimSuffix(name, "_wo")
				}
				attrs = append(attrs, config.WriteOnlyAttribute{
					Name:        name,
					Path:        name,
					Description: attr.Description,
					Sensitive:   attr.Sensitive,
				})
				seen[path] = struct{}{}
			}
		}
	})
	return attrs
}

// extractComputedAttributes returns the names of computed attributes for
// computed_attributes. It leaves out those whose value a request sends: marking
// them as computed would keep practitioners from setting it.
func extractComputedAttributes(schema ir.ObjectSchemaIR) []string {
	return extractFlag(schema, func(attr ir.AttributeIR) bool {
		return attr.Computed && !attr.Required && !attr.RequestInput
	})
}

// extractSensitiveAttributes returns the names of sensitive attributes for
// sensitive_attributes. Write-only attributes get their names after overrides
// are applied, and write_only_attributes says whether they are sensitive.
func extractSensitiveAttributes(schema ir.ObjectSchemaIR) []string {
	return extractFlag(schema, func(attr ir.AttributeIR) bool { return attr.Sensitive && !attr.WriteOnly })
}

// extractFlag returns the names of the attributes that has accepts. Entries of
// these overrides are for all attributes of a name, so a name that is also the
// one of an attribute that has does not accept is left out: the entry would
// change that attribute. Inference flags the others without it.
func extractFlag(schema ir.ObjectSchemaIR, has func(ir.AttributeIR) bool) []string {
	var names []string
	seen := make(map[string]struct{})
	walkObjectSchema(schema, func(attr ir.AttributeIR) {
		if _, ok := seen[attr.Name]; !ok && has(attr) {
			names = append(names, attr.Name)
			seen[attr.Name] = struct{}{}
		}
	})
	return transformer.UnchangedByFlag(schema, names, has)
}

func hasRequiresReplace(pms []ir.PlanModifierIR) bool {
	for _, pm := range pms {
		if pm.Type == ir.PlanModifierTypeRequiresReplace {
			return true
		}
	}
	return false
}

// extractForceNewAttributes returns the attributes that force replacement, as
// force_new entries: a top-level attribute by its bare name and a nested one by
// its dotted path (e.g. "items.name"), because force_new is scoped — a bare
// name matches only the top level — so a nested entry must carry its path to
// round-trip.
func extractForceNewAttributes(schema ir.ObjectSchemaIR) []string {
	var attrs []string
	seen := make(map[string]struct{})
	walkObjectSchemaWithPath(schema, func(attr ir.AttributeIR, path string) {
		// AttributeIR is the single source of truth for attribute flags.
		if attr.ForceNew || hasRequiresReplace(attr.PlanModifiers) {
			if _, ok := seen[path]; !ok {
				attrs = append(attrs, path)
				seen[path] = struct{}{}
			}
		}
	})
	return attrs
}

// extractUseStateForUnknownAttributes returns the attributes carrying a
// UseStateForUnknown plan modifier as use_state_for_unknown entries (bare name
// at the top level, dotted path when nested — the override is scoped like
// force_new). The automatic modifier on a Computed-only identifier is added at
// render time, not in the IR, so it is not re-emitted.
func extractUseStateForUnknownAttributes(schema ir.ObjectSchemaIR) []string {
	var attrs []string
	seen := make(map[string]struct{})
	walkObjectSchemaWithPath(schema, func(attr ir.AttributeIR, path string) {
		for _, pm := range attr.PlanModifiers {
			if pm.Type != ir.PlanModifierTypeUseStateForUnknown {
				continue
			}
			if _, ok := seen[path]; !ok {
				attrs = append(attrs, path)
				seen[path] = struct{}{}
			}
		}
	})
	return attrs
}

func walkObjectSchema(schema ir.ObjectSchemaIR, fn func(ir.AttributeIR)) {
	walkObjectSchemaNode(schema, nil, fn)
}

// walkObjectSchemaWithPath visits every attribute in the schema tree, passing
// the dotted path of each attribute (e.g. "owner.password"). The root-level
// attributes have a path equal to their own name. It is the path-aware
// counterpart to walkObjectSchema for callers that need to distinguish
// same-named attributes at different nesting levels.
func walkObjectSchemaWithPath(schema ir.ObjectSchemaIR, fn func(attr ir.AttributeIR, path string)) {
	walkSchemaNodeWithPath(ir.SchemaIR{Attributes: schema.Attributes, Blocks: schema.Blocks}, "", fn)
}

// walkSchemaNodeWithPath is the recursive driver for walkObjectSchemaWithPath.
// parent is the dotted path of the enclosing attribute or block.
func walkSchemaNodeWithPath(schema ir.SchemaIR, parent string, fn func(attr ir.AttributeIR, path string)) {
	for _, attr := range schema.Attributes {
		path := attr.Name
		if parent != "" {
			path = parent + "." + attr.Name
		}
		fn(attr, path)
		walkSchemaNodeWithPath(attr.Schema, path, fn)
	}
	for _, block := range schema.Blocks {
		child := block.Name
		if parent != "" {
			child = parent + "." + block.Name
		}
		walkSchemaNodeWithPath(ir.SchemaIR{Attributes: block.Schema.Attributes, Blocks: block.Schema.Blocks}, child, fn)
	}
	if schema.Collection != nil {
		// Nested attributes inside a collection element keep the parent path;
		// the element itself is not a named attribute.
		walkSchemaNodeWithPath(schema.Collection.ElementType, parent, fn)
	}
	if schema.Union != nil {
		for _, variant := range schema.Union.Variants {
			walkSchemaNodeWithPath(variant, parent, fn)
		}
	}
}

// walkSchemaNode recursively visits every SchemaIR node in a schema tree. The
// optional schemaFn callback is invoked for each node before recursing; the
// optional attrFn callback is invoked for each attribute encountered. Either
// callback may be nil, in which case that phase of the walk is skipped. This
// partial contract is intentional: callers such as detectUnions only need the
// schema visitor, while the extract* helpers only need the attribute visitor.
func walkSchemaNode(schema ir.SchemaIR, schemaFn func(ir.SchemaIR), attrFn func(ir.AttributeIR)) {
	if schemaFn != nil {
		schemaFn(schema)
	}
	for _, attr := range schema.Attributes {
		if attrFn != nil {
			attrFn(attr)
		}
		walkSchemaNode(attr.Schema, schemaFn, attrFn)
	}
	for _, block := range schema.Blocks {
		walkObjectSchemaNode(block.Schema, schemaFn, attrFn)
	}
	if schema.Collection != nil {
		walkSchemaNode(schema.Collection.ElementType, schemaFn, attrFn)
	}
	if schema.Union != nil {
		for _, variant := range schema.Union.Variants {
			walkSchemaNode(variant, schemaFn, attrFn)
		}
	}
}

// walkObjectSchemaNode is the object-level entry point for walkSchemaNode.
func walkObjectSchemaNode(schema ir.ObjectSchemaIR, schemaFn func(ir.SchemaIR), attrFn func(ir.AttributeIR)) {
	for _, attr := range schema.Attributes {
		if attrFn != nil {
			attrFn(attr)
		}
		walkSchemaNode(attr.Schema, schemaFn, attrFn)
	}
	for _, block := range schema.Blocks {
		walkObjectSchemaNode(block.Schema, schemaFn, attrFn)
	}
}

// unionDetection captures a single oneOf-style union discovered while walking IR.
type unionDetection struct {
	Schema        string
	Variants      []ir.SchemaIR
	Discriminator *ir.DiscriminatorIR
}

func detectUnions(providerIR ir.ProviderIR) []unionDetection {
	var detections []unionDetection
	seen := make(map[*ir.UnionType]struct{})

	collect := func(s ir.SchemaIR) {
		if s.Union == nil {
			return
		}
		if _, ok := seen[s.Union]; ok {
			return
		}
		seen[s.Union] = struct{}{}
		detections = append(detections, unionDetection{
			Schema:        s.Name,
			Variants:      s.Union.Variants,
			Discriminator: s.Union.Discriminator,
		})
	}

	for _, r := range providerIR.Resources {
		walkObjectSchemaNode(r.Schema, collect, nil)
	}
	for _, d := range providerIR.DataSources {
		walkObjectSchemaNode(d.Schema, collect, nil)
	}
	for _, a := range providerIR.Actions {
		walkObjectSchemaNode(a.ConfigSchema, collect, nil)
	}
	for _, e := range providerIR.EphemeralResources {
		walkObjectSchemaNode(e.ConfigSchema, collect, nil)
		walkObjectSchemaNode(e.ResultSchema, collect, nil)
	}
	for _, l := range providerIR.ListResources {
		walkObjectSchemaNode(l.ConfigSchema, collect, nil)
		walkObjectSchemaNode(l.IdentitySchema, collect, nil)
		if l.ResourceSchema != nil {
			walkObjectSchemaNode(*l.ResourceSchema, collect, nil)
		}
	}
	for _, f := range providerIR.Functions {
		for _, arg := range f.Arguments {
			walkSchemaNode(arg.Schema, collect, nil)
		}
		walkSchemaNode(f.ReturnType, collect, nil)
	}

	return detections
}

// discriminatorValueFor returns the discriminator value that a mapping has for
// the variant with this schema name, which may be given as a reference.
func discriminatorValueFor(mapping map[string]string, variant string) string {
	for _, value := range slices.Sorted(maps.Keys(mapping)) {
		ref := mapping[value]
		if ref[strings.LastIndexByte(ref, '/')+1:] == variant {
			return value
		}
	}
	return ""
}

func convertPolymorphism(detections []unionDetection) *config.PolymorphismConfig {
	if len(detections) == 0 {
		return nil
	}
	var overrides []config.OneOfOverride
	for _, d := range detections {
		if strings.TrimSpace(d.Schema) == "" {
			continue
		}
		variants := make([]config.Variant, 0, len(d.Variants))
		for _, v := range d.Variants {
			if strings.TrimSpace(v.Name) == "" {
				continue
			}
			var vdisc *config.DiscriminatorConfig
			if d.Discriminator != nil {
				if value := discriminatorValueFor(d.Discriminator.Mapping, v.Name); value != "" {
					// Each variant carries only its own discriminator mapping entry.
					// This is intentional: the per-variant mapping is used to identify
					// the variant, not the whole union mapping. The cost is O(V) map
					// allocations; do not refactor to a shared map without changing
					// the semantics.
					vdisc = &config.DiscriminatorConfig{
						PropertyName: d.Discriminator.PropertyName,
						Mapping:      map[string]string{value: v.Name},
					}
				}
			}
			variants = append(variants, config.Variant{
				Schema:        v.Name,
				Discriminator: vdisc,
			})
		}
		if len(variants) == 0 {
			continue
		}
		var odisc *config.DiscriminatorConfig
		if d.Discriminator != nil {
			odisc = &config.DiscriminatorConfig{
				PropertyName: d.Discriminator.PropertyName,
				Mapping:      d.Discriminator.Mapping,
			}
		}
		overrides = append(overrides, config.OneOfOverride{
			Schema:        d.Schema,
			Variants:      variants,
			Discriminator: odisc,
		})
	}
	if len(overrides) == 0 {
		return nil
	}
	return &config.PolymorphismConfig{
		Strategy: "dynamic_union",
		OneOf:    overrides,
	}
}

func boolPtr(b bool) *bool {
	return &b
}

func durationPtr(d config.Duration) *config.Duration {
	return &d
}

// etagTrackingOverride re-emits etag_tracking: false for a resource whose ETag
// tracking an override disabled; tracking is on by default, so nothing is
// emitted otherwise.
func etagTrackingOverride(r ir.ResourceIR) *bool {
	if !r.ETagTrackingDisabled {
		return nil
	}
	off := false
	return &off
}
