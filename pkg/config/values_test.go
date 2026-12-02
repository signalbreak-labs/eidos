package config

import (
	"os"
	"strings"
	"testing"
)

const testProvider = "provider: {name: things, version: 0.1.0}\n"

// Each of these used to load and then be ignored, replaced by a default, or
// fail only when files were written.
func TestLoadBytes_RejectsInvalidValues(t *testing.T) {
	for _, tc := range []struct{ config, wantErr string }{
		{"provider: {name: 'my provider/../x', version: 0.1.0}", "provider.name"},
		{"provider: {name: my_provider, version: 0.1.0}", "provider.name"},
		{"provider: {name: MyProvider, version: 0.1.0}", "provider.name"},
		{"provider: {name: things-, version: 0.1.0}", "provider.name"},
		{testProvider + "logging: {max_body_bytes: -1}", "logging.max_body_bytes"},
		{testProvider + "limits: {max_schema_nodes: -1}", "limits.max_schema_nodes"},
		{testProvider + "spec: {auth: {scheme: digest}}", "spec.auth.scheme"},
		{testProvider + "naming: {resource_prefix: 'Bad-'}", "naming.resource_prefix"},
		{testProvider + "naming: {datasource_prefix: 'a b'}", "naming.datasource_prefix"},
		{testProvider + "naming: {resource_suffix: 'x/y'}", "naming.resource_suffix"},
		{testProvider + "servers: [{description: no url}]", "servers[0].url"},
		{testProvider + "resource_overrides: [{schema: pet, schema_version: -3}]", "schema_version"},
		{testProvider + "auth: [{scheme: oauth2, flow: clientCredentials, token_url: 'https://x/token'}]", "client_credentials, password"},
		{testProvider + "action_overrides: [{operation: a, modify_plan_operation: checkThing}]", "action_overrides[0].modify_plan_operation"},
		{testProvider + "action_overrides: [{operation: a, validate_config_operation: 'POST things'}]", "validate_config_operation"},
		{testProvider + "ephemeral_resource_overrides: [{operation: a, open_mapping: 'FETCH /x'}]", "open_mapping"},
		{testProvider + "ephemeral_resource_overrides: [{operation: a, renew_mapping: /x}]", "renew_mapping"},
		{testProvider + "ephemeral_resource_overrides: [{operation: a, close_mapping: 'POST /x y'}]", "close_mapping"},
		{testProvider + "ephemeral_resource_overrides: [{operation: a, result_fields: [{name: x, type: strnig}]}]", "result_fields[0].type"},
		{testProvider + "ephemeral_resource_overrides: [{operation: a, result_fields: [{type: string}]}]", "result_fields[0].name"},
		{testProvider + "list_resource_overrides: [{operation: a, config_schema: [{name: x, type: list}]}]", "config_schema[0].type"},
		{testProvider + "function_overrides: [{operation: a, return_type: 'list(x)'}]", "return_type"},
		{testProvider + "function_overrides: [{operation: a, arguments: [{name: x, type: text}]}]", "arguments[0].type"},
	} {
		if _, err := LoadBytes([]byte(tc.config)); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s\nerror = %v, want it to mention %q", tc.config, err, tc.wantErr)
		}
	}
}

func TestLoadBytes_AcceptsValidValues(t *testing.T) {
	cfg, err := LoadBytes([]byte(`provider: {name: my-things2, version: 1.2.3-rc.1+build5, protocol_version: 6}
logging: {enabled: true, file_path: trace.log, max_body_bytes: 0}
limits: {max_schema_size_bytes: -1, warn_schema_size_bytes: 999, max_schema_nodes: 10}
spec: {auth: {scheme: apiKey}}
naming: {resource_prefix: acme_, resource_suffix: _v2}
auth:
  - {scheme: oauth2, flow: client_credentials, token_url: 'https://x/token', client_id_env: CID, client_secret_env: CSECRET}
action_overrides: [{operation: a, modify_plan_operation: 'post  /a/{id}/plan'}]
ephemeral_resource_overrides:
  - operation: b
    open_mapping: POST /b
    result_fields: [{name: x, type: string}, {name: y, type: 'map(list(integer))'}, {name: z}]
function_overrides: [{operation: c, return_type: object, arguments: [{name: x, type: Boolean}]}]
`))
	if err != nil {
		t.Fatalf("LoadBytes: %v", err)
	}
	if len(cfg.Warnings) != 0 {
		t.Errorf("warnings = %q, want none", cfg.Warnings)
	}
}

func TestLoadBytes_WarnsAboutSettingsWithoutEffect(t *testing.T) {
	for _, tc := range []struct{ config, want string }{
		{"provider: {name: things, version: 0.1.0, protocol_version: 5}", "provider.protocol_version"},
		{"provider: {name: things, version: banana}", "provider.version"},
		{testProvider + "limits: {max_schema_size_bytes: 10, warn_schema_size_bytes: 10}", "limits.warn_schema_size_bytes"},
		{testProvider + "logging: {enabled: true}", "logging.enabled"},
		{testProvider + "generation: {actions: {package: extra}}", "generation.actions.package"},
		{testProvider + "generation: {list_resources: {packages: [{name: extra}]}}", "generation.list_resources.packages"},
	} {
		cfg, err := LoadBytes([]byte(tc.config))
		if err != nil {
			t.Errorf("%s: %v", tc.config, err)
			continue
		}
		if len(cfg.Warnings) != 1 || !strings.Contains(cfg.Warnings[0], tc.want) {
			t.Errorf("%s: warnings = %q, want one about %s", tc.config, cfg.Warnings, tc.want)
		}
	}
}

// A credential pasted in place of a variable name must be caught without being
// printed.
func TestValidateAuth_EnvVarHoldingASecret(t *testing.T) {
	const secret = "sk-live+very/secret="
	errs := ValidateAuth(AuthConfig{Scheme: "bearer", EnvVar: secret})
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "env_var") {
		t.Fatalf("errors = %v, want one about env_var", errs)
	}
	if strings.Contains(errs[0].Error(), secret) {
		t.Errorf("the error repeats the value: %v", errs[0])
	}
}

func TestLoadBytes_RepositorySample(t *testing.T) {
	data, err := os.ReadFile("../../generator.yaml")
	if err != nil {
		t.Fatalf("read sample: %v", err)
	}
	if _, err := LoadBytes(data); err != nil {
		t.Errorf("the sample config does not load: %v", err)
	}
}
