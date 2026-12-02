package config

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

var (
	// providerNamePattern is what Terraform accepts as a provider type. The
	// name is also the prefix of every resource type.
	providerNamePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	// semverPattern is the semantic versioning 2.0.0 grammar, without leading
	// zero checks.
	semverPattern = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
	// affixPattern is what may be added to a Terraform resource type name.
	affixPattern  = regexp.MustCompile(`^[a-z0-9_]*$`)
	envVarPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// collectionTypePattern matches a collection type such as list(string).
	collectionTypePattern = regexp.MustCompile(`^(?:list|set|map|tuple)\((.+)\)$`)
)

// validateValues checks settings whose value would otherwise be ignored,
// replaced by a default, or only fail later, when files are written. It also
// reports settings without an effect as warnings.
func validateValues(cfg *Config) []error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if name := cfg.Provider.Name; strings.TrimSpace(name) != "" && !providerNamePattern.MatchString(name) {
		add("provider.name %q is not a valid Terraform provider name; use lower-case letters, digits and single hyphens between them", name)
	}
	if cfg.Logging != nil && cfg.Logging.MaxBodyBytes < 0 {
		add("logging.max_body_bytes must not be negative, got %d", cfg.Logging.MaxBodyBytes)
	}
	if cfg.Limits != nil && cfg.Limits.MaxSchemaNodes < 0 {
		add("limits.max_schema_nodes must not be negative, got %d (0 uses the default)", cfg.Limits.MaxSchemaNodes)
	}
	if cfg.Spec.Auth != nil {
		if scheme := strings.TrimSpace(cfg.Spec.Auth.Scheme); scheme != "" && !slices.Contains([]string{"bearer", "basic", "apikey", "oauth2-client-credentials"}, strings.ToLower(scheme)) {
			add("spec.auth.scheme %q is not supported (want bearer, basic, apiKey, or oauth2-client-credentials)", scheme)
		}
	}
	if n := cfg.Naming; n != nil {
		for _, affix := range []struct{ key, value string }{
			{"resource_prefix", n.ResourcePrefix}, {"datasource_prefix", n.DatasourcePrefix}, {"resource_suffix", n.ResourceSuffix},
		} {
			if !affixPattern.MatchString(affix.value) {
				add("naming.%s %q must contain only lower-case letters, digits and underscores", affix.key, affix.value)
			}
		}
	}
	for i, s := range cfg.Servers {
		if strings.TrimSpace(s.URL) == "" {
			add("servers[%d].url is required", i)
		}
	}
	for i, ro := range cfg.ResourceOverrides {
		if ro.SchemaVersion < 0 {
			add("resource_overrides[%d].schema_version must not be negative, got %d", i, ro.SchemaVersion)
		}
	}
	errs = append(errs, validateMappings(cfg)...)
	errs = append(errs, validateTypeNames(cfg)...)
	cfg.Warnings = append(cfg.Warnings, ineffectiveSettings(cfg)...)
	return errs
}

// validateMappings checks the settings of the form "METHOD /path".
func validateMappings(cfg *Config) []error {
	var errs []error
	check := func(key, value string) {
		if strings.TrimSpace(value) == "" {
			return
		}
		method, path, ok := strings.Cut(strings.Join(strings.Fields(value), " "), " ")
		methods := []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}
		if !ok || !slices.Contains(methods, strings.ToUpper(method)) || !strings.HasPrefix(path, "/") || strings.Contains(path, " ") {
			errs = append(errs, fmt.Errorf("%s must be an HTTP method and a path, such as \"POST /things\", got %q", key, value))
		}
	}
	for i, ao := range cfg.ActionOverrides {
		check(fmt.Sprintf("action_overrides[%d].modify_plan_operation", i), ao.ModifyPlanOperation)
		check(fmt.Sprintf("action_overrides[%d].validate_config_operation", i), ao.ValidateConfigOperation)
	}
	for i, eo := range cfg.EphemeralOverrides {
		check(fmt.Sprintf("ephemeral_resource_overrides[%d].open_mapping", i), eo.OpenMapping)
		check(fmt.Sprintf("ephemeral_resource_overrides[%d].renew_mapping", i), eo.RenewMapping)
		check(fmt.Sprintf("ephemeral_resource_overrides[%d].close_mapping", i), eo.CloseMapping)
	}
	return errs
}

// validateTypeNames checks the settings that name a type. An unknown name would
// be treated as a dynamic type, so a typo would change the schema.
func validateTypeNames(cfg *Config) []error {
	var errs []error
	check := func(key, value string) {
		if strings.TrimSpace(value) != "" && !isTypeName(value) {
			errs = append(errs, fmt.Errorf("%s: unknown type %q (want string, integer, number, boolean, dynamic, object, or a collection such as list(string))", key, value))
		}
	}
	for i, eo := range cfg.EphemeralOverrides {
		for j, field := range eo.ResultFields {
			if strings.TrimSpace(field.Name) == "" {
				errs = append(errs, fmt.Errorf("ephemeral_resource_overrides[%d].result_fields[%d].name is required", i, j))
			}
			check(fmt.Sprintf("ephemeral_resource_overrides[%d].result_fields[%d].type", i, j), field.Type)
		}
	}
	for i, lo := range cfg.ListResourceOverrides {
		for j, attr := range lo.ConfigSchema {
			check(fmt.Sprintf("list_resource_overrides[%d].config_schema[%d].type", i, j), attr.Type)
		}
	}
	for i, fo := range cfg.FunctionOverrides {
		check(fmt.Sprintf("function_overrides[%d].return_type", i), fo.ReturnType)
		for j, arg := range fo.Arguments {
			check(fmt.Sprintf("function_overrides[%d].arguments[%d].type", i, j), arg.Type)
		}
	}
	return errs
}

// isTypeName reports whether s is a type name that a config can contain,
// including every name that eidos writes into generated configs.
func isTypeName(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "string", "integer", "int", "int64", "number", "float", "float64", "boolean", "bool", "null", "dynamic", "object":
		return true
	}
	m := collectionTypePattern.FindStringSubmatch(s)
	return len(m) == 2 && isTypeName(m[1])
}

// ineffectiveSettings returns a warning for every setting that is accepted but
// changes nothing. Remove an entry when its setting gets an effect.
func ineffectiveSettings(cfg *Config) []string {
	var warnings []string
	warn := func(format string, args ...any) { warnings = append(warnings, fmt.Sprintf(format, args...)) }

	if version := strings.TrimSpace(cfg.Provider.Version); version != "" && !semverPattern.MatchString(version) {
		warn("provider.version %q is not a semantic version such as 1.2.3; Terraform only accepts those for published providers", version)
	}
	if l := cfg.Limits; l != nil && l.MaxSchemaBytes > 0 && l.WarnSchemaBytes >= l.MaxSchemaBytes {
		warn("limits.warn_schema_size_bytes has no effect because it is not lower than limits.max_schema_size_bytes")
	}
	if l := cfg.Logging; l != nil && l.Enabled && strings.TrimSpace(l.FilePath) == "" {
		warn("logging.enabled has no effect without logging.file_path")
	}
	for _, kind := range []struct {
		name string
		cfg  *ResourceGenerationConfig
	}{
		{"resources", &cfg.Generation.Resources},
		{"datasources", &cfg.Generation.DataSources},
		{"actions", &cfg.Generation.Actions},
		{"ephemeral_resources", &cfg.Generation.EphemeralResources},
		{"list_resources", &cfg.Generation.ListResources},
		{"functions", &cfg.Generation.Functions},
	} {
		if strings.TrimSpace(kind.cfg.Package) != "" {
			warn("generation.%s.package has no effect; all constructs are generated in one package", kind.name)
		}
		if len(kind.cfg.Packages) > 0 {
			warn("generation.%s.packages has no effect; all constructs are generated in one package", kind.name)
		}
	}
	return warnings
}

// validateEnvVar checks that name, if set, can name an environment variable. A
// common mistake is to put the credential itself there.
func validateEnvVar(key, name string) error {
	if name == "" || envVarPattern.MatchString(name) {
		return nil
	}
	// The value may be a secret, so it is not repeated in the error.
	return errors.New(key + " must be the name of an environment variable (letters, digits and underscores), not its value")
}
