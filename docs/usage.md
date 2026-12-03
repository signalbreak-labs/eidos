# Eidos Usage Guide

This guide covers installing Eidos, running each CLI command, authoring
`generator.yaml`, and interpreting generator output.

For a short project overview, see [`README.md`](../README.md).  
For design and architecture details, see [`PROJECT_DESIGN.md`](PROJECT_DESIGN.md).

## Table of Contents

- [Installation](#installation)
- [Command overview](#command-overview)
- [`eidos generate`](#eidos-generate)
- [`eidos generate-config`](#eidos-generate-config)
- [`eidos api`](#eidos-api)
- [`eidos mcp`](#eidos-mcp)
- [`generator.yaml` reference](#generatoryaml-reference)
- [Specification extensions](#specification-extensions)
- [Generated provider layout](#generated-provider-layout)
- [Dry-run output](#dry-run-output)
- [Build/release files](#buildrelease-files)
- [CI image](#ci-image)
- [Examples](#examples)
- [How operations become constructs](#how-operations-become-constructs)
- [How generated resources behave](#how-generated-resources-behave)
- [Current limitations](#current-limitations)
- [Environment variables](#environment-variables)
- [Troubleshooting](#troubleshooting)

## Installation

On macOS, install with Homebrew (recommended):

```bash
brew tap signalbreak-labs/tap
brew install eidos
```

Homebrew only has the macOS version. On Linux and Windows, use `go install` (see
below) or a binary from the
[GitHub releases](https://github.com/signalbreak-labs/eidos/releases).

Or build from source. From the repository root:

```bash
go build -o eidos ./cmd/eidos
```

Or install the latest release with Go (replace `latest` with a tag to pin a
release):

```bash
go install github.com/signalbreak-labs/eidos/cmd/eidos@latest
```

Confirm the binary works:

```bash
eidos --version
```

## Command overview

```text
Usage:
  eidos [command]

Available Commands:
  api             Start the Eidos HTTP API server
  completion      Generate the autocompletion script for the specified shell
  generate        Generate a Terraform provider from an OpenAPI specification
  generate-config Generate a starter generator.yaml from an OpenAPI specification
  help            Help about any command
  mcp             Start the Eidos MCP server

Flags:
  -h, --help      help for eidos
  -v, --version   version for eidos

Use "eidos [command] --help" for more information about a command.
```

Commands take no positional arguments; everything is set with flags.

## `eidos generate`

Generate a Terraform provider from an OpenAPI specification.

```bash
eidos generate --spec ./api.yaml --config ./generator.yaml --output ./terraform-provider-mycloud
```

### Flags

| Flag | Default | Required | Description |
|------|---------|----------|-------------|
| `--spec` | — | no* | Path to the OpenAPI spec file (JSON or YAML), or an http(s) URL to fetch. Optional when `--config` supplies `spec.path`. |
| `--output` | — | **yes** (full generation) | Target directory for generated files. Required when not using `--dry-run`. |
| `--config` | *(none)* | no | Path to a `generator.yaml` overrides file. |
| `--dry-run` | `false` | no | Run the pipeline without writing files and print a summary. |
| `--spec-allow-http` | `false` | no | Permit `http://` spec and token URLs (https is the default). Spec credentials are then sent unencrypted. Also settable with `EIDOS_SPEC_ALLOW_HTTP=1`. |
| `--spec-max-bytes` | 100 MiB local, 10 MiB remote | no | Maximum size of the entry spec in bytes. Also settable with `EIDOS_SPEC_MAX_BYTES`, which the MCP server reads too. |
| `--spec-auth-scheme` | *(none)* | no | Authenticate a remote spec fetch: `bearer`, `basic`, `apiKey`, or `oauth2-client-credentials`. Credential *values* come from environment variables (see below). |
| `--spec-token-env` | *(none)* | no | Environment variable holding the bearer token for `--spec-auth-scheme bearer`. |
| `--spec-username-env` | *(none)* | no | Environment variable holding the username for `--spec-auth-scheme basic`. |
| `--spec-password-env` | *(none)* | no | Environment variable holding the password for `--spec-auth-scheme basic`. |
| `--spec-key-env` | *(none)* | no | Environment variable holding the API key for `--spec-auth-scheme apiKey`. |
| `--spec-header-name` | *(none)* | no | Header name the `apiKey` scheme sends the key in. |
| `--spec-token-url` | *(none)* | no | OAuth2 token endpoint for `--spec-auth-scheme oauth2-client-credentials`. |
| `--spec-client-id-env` | *(none)* | no | Environment variable holding the OAuth2 client ID. |
| `--spec-client-secret-env` | *(none)* | no | Environment variable holding the OAuth2 client secret. |
| `--dry-run-output` | stdout | no | Write the dry-run summary to a file. JSON is used when the path ends in `.json`; otherwise plain text is used. The path must be inside the current working directory, also after following symbolic links. An existing file is only replaced if it is an earlier summary, or with `--force`. |
| `--generate-config` | `false` | no | Emit a starter `generator.yaml` into the output directory. Can be combined with `--dry-run`. |
| `--provider-name` | *(spec title)* | no | Provider name for the starter config. Requires `--generate-config`. |
| `--force` | `false` | no | Overwrite an existing `generator.yaml` when used with `--generate-config`, generated provider files in write mode, or any file with `--dry-run-output`. In write mode, it also **deletes** files that the previous run wrote, that are no longer generated, and that nobody has changed (see [Behavior](#behavior)). |
| `--generate-terraform-tests` | `false` | no | Emit native `.tftest.hcl` suites in the output `tests/` directory. |
| `--no-use-put-as-create` | `false` | no | Requires `--generate-config`. Record `use_put_as_create: false` (the kill-switch) in the starter config. By default the starter config records `use_put_as_create: true` (PUT-as-create inference on). |
| `--skip-build` | `false` | no | Omit the build/CI/release files (`GNUmakefile`, `.goreleaser.yml`, `.github/workflows/release.yml`, `terraform-registry-manifest.json`) from the output. Mirrors `generation.skip_build`; the flag wins when both are set. |
| `--only-build` | `false` | no | Emit only the build/CI/release files, not even `go.mod`, `main.go`, or the provider/client packages. With `--dynamic-release`, also its workflow and the `.gitignore` that goes with it. Mutually exclusive with `--skip-build`; overrides `generation.skip_build`. Requires `--output` unless `--dry-run`. |
| `--dynamic-release` | `false` | no | Also generate `.github/workflows/regenerate-and-release.yml`: a manually-dispatched workflow that regenerates the provider from its spec and publishes a release using the eidos CI image. Mirrors `generation.dynamic_release.enabled`; the flag wins when both are set. |

### Behavior

When `--generate-config` is set, Eidos writes a starter `generator.yaml` and
returns. The result is the same as from `eidos generate-config`: it is derived
from the spec alone, and a `--config` file is only used to find the spec. If
`--dry-run` is also set, nothing is written. Eidos prints where the starter
config would go, followed by the usual dry-run summary.

When `--dry-run` is set without `--generate-config`, Eidos runs the generator
in record mode and prints the list of files that would be created. The pipeline
does not modify the filesystem.

Diagnostics go to stderr as `file:line:column: severity: summary: detail`. The
location is left out when a diagnostic is not about one place in the spec. The
summary repeats them; its JSON form has a `source_location` object.

Omitting `--dry-run` runs the generator in write mode and writes the provider
files to `--output` (which is required for full generation). Write mode refuses
to overwrite existing files unless `--force` is supplied. Use `--dry-run` to
preview the generated provider layout first.

Write mode is all-or-nothing. Every file is rendered and every conflict is
checked before anything is written, so a refused run changes nothing and lists
the conflicting files. If a write fails part-way (a full disk, for example), the
run is rolled back. While files are being replaced, their originals are in
`.eidos-backup/` inside the output directory; if eidos is killed at that moment,
the next run stops and asks you to restore or delete that directory. Eidos never
writes or deletes through a symbolic link below `--output`.

Eidos records what it wrote, with a checksum for each file, in
`.eidos-generated.json`; commit this file with the provider. A dry run does not
list it. With `--force`, a
file from the previous run that is no longer generated is deleted, but only
while its content still matches its checksum. Files you have changed, files a
manifest from an older eidos version lists without a checksum, and entries that
do not name a regular file inside the output directory are kept and reported as
warnings. `--only-build` and full runs are tracked separately.

## `eidos generate-config`

Create a starter `generator.yaml` from a spec so you can review and edit it
before running `eidos generate`.

```bash
eidos generate-config --spec ./api.yaml --output ./generator.yaml --provider-name mycloud
```

Using the unchanged config gives the same provider, with the same warnings, as
generating without one (apart from a name that you set with `--provider-name`).
It lists the constructs and settings that were found, so it has no settings that
change the provider, such as timeouts or environment variables for credentials.
The same is true for the `generator.yaml` that `eidos generate` writes into its
output directory.

### Flags

| Flag | Default | Required | Description |
|------|---------|----------|-------------|
| `--spec` | — | **yes** | Path to the OpenAPI spec file (JSON or YAML), or an http(s) URL to fetch. |
| `--output` | `generator.yaml` | no | Path to write the starter config. |
| `--provider-name` | *(spec title)* | no | Provider short name used in the config. |
| `--force` | `false` | no | Overwrite the output file if it already exists. |
| `--no-use-put-as-create` | `false` | no | Record `use_put_as_create: false` (the kill-switch) in the starter config. By default the starter config records `use_put_as_create: true` so an instance-path PUT with no collection POST is used as the Create (upsert). |
| `--spec-allow-http` | `false` | no | Permit `http://` spec and token URLs (https is the default). Spec credentials are then sent unencrypted. Also settable with `EIDOS_SPEC_ALLOW_HTTP=1`. |
| `--spec-max-bytes` | 100 MiB local, 10 MiB remote | no | Maximum size of the entry spec in bytes. Also settable with `EIDOS_SPEC_MAX_BYTES`, which the MCP server reads too. |
| `--spec-auth-scheme` | *(none)* | no | Authenticate a remote spec fetch: `bearer`, `basic`, `apiKey`, or `oauth2-client-credentials`. Credential *values* come from environment variables (see below). |
| `--spec-token-env` | *(none)* | no | Environment variable holding the bearer token for `--spec-auth-scheme bearer`. |
| `--spec-username-env` | *(none)* | no | Environment variable holding the username for `--spec-auth-scheme basic`. |
| `--spec-password-env` | *(none)* | no | Environment variable holding the password for `--spec-auth-scheme basic`. |
| `--spec-key-env` | *(none)* | no | Environment variable holding the API key for `--spec-auth-scheme apiKey`. |
| `--spec-header-name` | *(none)* | no | Header name the `apiKey` scheme sends the key in. |
| `--spec-token-url` | *(none)* | no | OAuth2 token endpoint for `--spec-auth-scheme oauth2-client-credentials`. |
| `--spec-client-id-env` | *(none)* | no | Environment variable holding the OAuth2 client ID. |
| `--spec-client-secret-env` | *(none)* | no | Environment variable holding the OAuth2 client secret. |

The command fails with a clear message if the output file exists and `--force`
is not set.

## `eidos api`

Start a lightweight HTTP server with a single validation endpoint.

```bash
eidos api --host 127.0.0.1 --port 8080
```

### Flags

| Flag | Default | Description |
|------|---------|-------------|
| `--host` | `127.0.0.1` | Interface to bind to. |
| `--port` | `8080` | TCP port; must be between `1` and `65535`. |

### `POST /api/v1/validate`

Accepts an OpenAPI document (JSON or YAML) with an optional top-level
`config` string containing `generator.yaml` contents. Returns a JSON report:

| Field | Meaning |
|-------|---------|
| `valid` | `true` if no error-level diagnostics were produced. |
| `diagnostics` | Parse, validation, and generation messages. |
| `detected` | Counts of paths, schemas, operations, resources, data sources, actions, ephemeral resources, list resources, functions, security schemes, schemas using `oneOf`/`allOf`/`anyOf`, write/read-only/nullable attributes, pagination style, importable resources, and state upgraders, plus `generate_terraform_tests`, `logging_enabled`, and `polymorphism_strategy`. |
| `ir_preview` | A preview of the `ProviderIR` that would drive generation. |
| `suggested_config` | The starter `generator.yaml` that `eidos generate-config` writes (without its `spec` section), plus a `pagination` section when list operations have parameters that look like pagination. That section is a guess from parameter names; check it before you use it. If no config can be made, the field is missing and a warning gives the reason. |

Status codes:

| Status | Meaning |
|--------|---------|
| `200` | The document was read. Check `valid` for the result, also for a spec or config with errors. |
| `400` | The body is empty or is neither JSON nor YAML. The response has the shape above, with `valid: false`. |
| `404`, `405` | Wrong path or method. |
| `413` | The body is over 10 MiB. |
| `503` | Processing took more than 25 seconds, or the server was too busy to start in that time. |

Other than `200` and a `400` for an unparseable body, responses have the shape
`{"error": "...", "code": "..."}`. `Content-Type` is only a hint for choosing
between the JSON and YAML parsers.

The server has no authentication and no TLS, so `--host` should stay on a
loopback address unless something in front of it controls access; eidos logs a
warning for any other address. It processes as many requests at once as there
are CPUs. Processing stops when the client disconnects or the time limit
passes. Schemas may expand to at most 500,000 nodes, even if the config sets a
higher [`limits.max_schema_nodes`](#limits), and an `ir_preview` over 32 MiB is
left out with a warning. Logs are JSON on stderr; the access log has the remote
address, request and response sizes, and any error while sending the response.

Example request body:

```json
{
  "openapi": "3.0.3",
  "info": { "title": "MyCloud", "version": "1.0.0" },
  "servers": [{ "url": "https://api.mycloud.example/v1" }],
  "paths": {
    "/pets/{id}": {
      "get": {
        "operationId": "getPet",
        "parameters": [
          { "name": "id", "in": "path", "required": true, "schema": { "type": "string" } }
        ],
        "responses": {
          "200": {
            "description": "ok",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "id": { "type": "string" },
                    "name": { "type": "string" }
                  }
                }
              }
            }
          }
        }
      }
    }
  },
  "config": "provider:\n  name: mycloud\n  version: 0.1.0\n"
}
```

## `eidos mcp`

Start the Model Context Protocol server over stdio.

```bash
eidos mcp
```

The server advertises seven tools that let an MCP host (or an LLM without
codebase access) drive the whole workflow: inspect what a spec yields, run the
generator, check generated schemas for framework validity, preview the effect of
`generator.yaml` overrides, look up operations and schemas, and propose
non-inferred CRUD groupings as ready-to-paste `resource_overrides`.

Every tool takes a `spec`, and most take a `config`:

- `spec` is inline JSON or YAML, a JSON object, a local path, a `file://` URL,
  or an `https://` URL.
- `config` is inline YAML or JSON, a local path, or a `file://` URL.

This means that **the server reads local files and makes network requests on
behalf of whoever chooses the arguments**, usually a model, and that
`eidos_generate` writes to any directory your user can write to. Only regular
files are read. URLs get the [checks for remote
specs](#spec-path-resolution), and all [environment
variables](#environment-variables) apply. The default size limit is 10 MiB. The spec is processed exactly as given, also when
there is a `config`, so the tools produce the same provider as the CLI.

A call that cannot do what it was asked (a file that cannot be read, an invalid
config, a refused write, a failed build, no config for a spec with errors) has `isError: true`,
with the reason in `diagnostics`. A spec with errors is a normal result for the
tools that only report on specs.

One call at a time uses the generation pipeline, and others wait for it.
Canceling a call stops it. The server logs to stderr.

### `eidos_generate_config`

Generate a starter `generator.yaml` from a spec.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `spec` | `string` or `object` | **yes** | OpenAPI spec (see above). |
| `format` | `string` | no | `yaml` (default) or `json`. |
| `include_comments` | `boolean` | no | Add a leading comment to the generated YAML. |
| `skip_operations` | `string[]` | no | Operation IDs or name patterns to omit from generated resources and data sources. |
| `include_operations` | `string[]` | no | Operation IDs or name patterns that must be present for a resource or data source to be generated; when empty, all operations are candidates. |

Returns `valid` (`false` when the spec produced error-level diagnostics, in
which case `config` is empty), `config` (the generated `generator.yaml`
contents), and `diagnostics` (parse and generation messages). The config is the
one `eidos generate-config` writes, without the `spec` section. The operation
filters are recorded in it, and it has no overrides for operations they
exclude.

### `eidos_inspect`

Parse a spec and report what eidos would generate, before generating anything.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `spec` | `string` or `object` | **yes** | OpenAPI spec (see above). |
| `config` | `string` | no | `generator.yaml` (see above). |

Returns `valid`, `diagnostics`, per-entity summaries: `resources` (each with
its `create`/`read`/`update`/`delete` operation mapping and `wired` status,
which says whether the generated code calls the API),
`data_sources`, `actions`, `ephemeral_resources`, `list_resources`, and
`functions`, and an explicit `counts` block (`resources`/`data_sources`/
`actions`/`ephemeral_resources`/`list_resources`/`functions` plus a
`wired_resources`/`scaffolded_resources` split) so counts are surfaced reliably
rather than inferred from array lengths. Use this to decide what is
provisionable — and which operations need an override — before authoring a
config.

### `eidos_generate`

Run the full generation pipeline and return a manifest.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `spec` | `string` or `object` | **yes** | OpenAPI spec (see above). |
| `config` | `string` | no | `generator.yaml` (see above). |
| `output` | `string` | no | Optional directory to write the generated provider to. |
| `dry_run` | `boolean` | no | Collect the planned file list without writing (forces record mode even when `output` is set). |
| `force` | `boolean` | no | Like the CLI's `--force`: overwrite existing files, and delete the unmodified files of a previous run that are no longer generated. Without it, nothing is written if any of the files already exists. |
| `verify` | `boolean` | no | After writing, run `go mod tidy` + `go build ./...` in `output` and report success/failure. Requires `output`; needs the Go toolchain on PATH and network access to resolve provider dependencies. |

Returns `valid`, `diagnostics`, the generated `resources`/`data_sources`/
`actions` summaries, `file_count` (`output_dir` when `output` was set), and:

- `files` — one `FileSummary` per planned file (`path`, `reason`, `would_overwrite`). Populated in both dry-run and write modes; `would_overwrite` is only meaningful in dry-run (after a forced write the files already exist).
- `stale_files` — set by a dry run with `output`: files a previous eidos run generated there (according to `.eidos-generated.json`) that are still present but no longer generated. Other files in the directory are never listed. A write reports deleted and kept files in `diagnostics`.
- `verify_ok` / `verify_output` — only present when `verify` ran. On failure, `verify_ok` is false, the build output is in `verify_output` and `diagnostics`, and the call has `isError: true`. Other tool calls can run during verification.

When `output` is supplied (and `dry_run` is not), the provider files are written
to that directory (the server runs locally over stdio, so local writes are
allowed).

### `eidos_validate_schemas`

Report which generated schemas terraform-plugin-framework would reject, without
a Terraform round-trip.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `spec` | `string` or `object` | **yes** | OpenAPI spec (see above). |
| `config` | `string` | no | `generator.yaml` (see above). |

Returns `valid`, `diagnostics`, and an `issues` list covering the classes the
framework rejects: dynamic-element collections, a `DynamicAttribute` nested
inside a `NestedAttributeObject`, invalid attribute names, `Computed`+`Required`
flags, and reserved root names.

### `eidos_override_preview`

Given a spec and a `generator.yaml`, return the IR preview *after* overrides
plus a per-entry report of which `resource_overrides` matched.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `spec` | `string` or `object` | **yes** | OpenAPI spec (see above). |
| `config` | `string` | **yes** | `generator.yaml` (see above). |

Returns `valid`, `diagnostics`, the resulting `resources`, and `overrides` — one
entry per override with `matched` and a `note` explaining any that had no effect
(so a silent no-op, e.g. an override whose operation is not present, is visible).
An override that renames or skips its resource counts as matched. `overrides` is
empty when the spec is too broken to build an IR.

### `eidos_lookup`

Look up an OpenAPI operation by `operationId` (forward) and/or a schema by name
(reverse) over the raw spec. Overrides do not change operations or schemas, so
`config` is not accepted.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `spec` | `string` or `object` | **yes** | OpenAPI spec (see above). |
| `operation_id` | `string` | no* | Operation ID to look up (forward direction). |
| `schema` | `string` | no* | Schema name (the `$ref` final segment) to look up (reverse direction). |

\* At least one of `operation_id` or `schema` is required; both may be set to
answer the two directions in one call.

Returns `valid`, `diagnostics`, and:

- `operation` — the forward answer for the looked-up operation: `path`, `method`, `path_params` (name/required/type), `request_body_schema`, `request_media_type`, `response_schema`, `response_envelope`. `null` (with a warning diagnostic) when the operationId is not found.
- `schema_usage` — every operation whose request body (`role: "request"`) or success response (`role: "response"`) is or contains the schema, sorted by path and then method. `direct` is true when the body is the schema itself, and false when the schema is nested in it, for example as list items, an envelope property, or part of an `allOf`. Empty when the schema is not used, with a warning when the spec has no such schema.

### `eidos_suggest_resources`

Propose CRUD groupings that resource inference dropped — a collection POST +
instance GET with no DELETE-method delete on the instance — as ready-to-paste
`resource_overrides` entries. It scans for a near-miss delete: a non-DELETE verb
operation on a sub-path of the instance (e.g. `POST /my/ships/{id}/scrap`,
operationId `scrap-ship`), or one whose operationId is a delete verb (`scrap`,
`retire`, `cancel`, …) followed by the resource's own name, and wires it as
`delete_operation` with `delete_via_action: true`. A `config` declaring the resource (inferred or via
`resource_overrides`) suppresses its suggestion.

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `spec` | `string` or `object` | **yes** | OpenAPI spec (see above). |
| `config` | `string` | no | `generator.yaml` (see above). Resources already declared here are excluded from suggestions, and `use_put_as_create` is honored. |

Returns `valid`, `diagnostics`, and `suggestions` — one per candidate group, each
with `resource_name`, `collection_path`, `instance_path`, `create_operation`/
`read_operation`/`update_operation`/`delete_operation`, `delete_via_action`,
`completeness` (`create+read`, `create+read+update`, `create+read+delete`, …),
`reason`, and `override_yaml` (a ready-to-paste `resource_overrides:` snippet with
`generate_resource: true` and the CRUD operations). Operations are named by their
`operationId` or, if they have none of their own, as `METHOD /path`. Output is
deterministic (sorted by resource name).

## `generator.yaml` reference

`generator.yaml` controls how Eidos maps an OpenAPI spec to a Terraform
provider.

### Top-level fields

```yaml
provider:                 ProviderConfig
servers:                []ServerConfig
resource_overrides:     []ResourceOverride
datasource_overrides:   []DatasourceOverride
action_overrides:       []ActionOverride
ephemeral_resource_overrides: []EphemeralOverride
list_resource_overrides: []ListResourceOverride
function_overrides:     []FunctionOverride
logging:                LoggingConfig
client:                 ClientConfig
auth:                   []AuthConfig
security:               SecurityConfig
naming:                 NamingConfig
skip_operations:        []string
include_operations:    []string
global_timeouts:        TimeoutConfig
pagination:             PaginationConfig
polymorphism:           PolymorphismConfig
generate_terraform_tests: bool
use_put_as_create:      bool
sign_release:           bool
generation:             GenerationConfig
go_module:              GoModuleConfig
max_recursion_depth:    int
limits:                 LimitsConfig
spec:                   SpecConfig
```

Unknown keys and invalid values are errors. Eidos warns about settings that are
valid but have no effect.

`generate_terraform_tests: true` generates native `.tftest.hcl` suites, like the
`eidos generate --generate-terraform-tests` flag.

`sign_release` is **on by default**: the generated release workflow signs the
checksums file, which the Terraform Registry requires, and needs the repository
secrets `GPG_PRIVATE_KEY` and `GPG_PASSPHRASE`. Set it to `false` for unsigned
releases that need no secrets. Starter configs contain `sign_release: true`.

`use_put_as_create` is **on by default** for auto-generated providers (see
[PUT-as-create (upsert) inference](#put-as-create-upsert-inference)). It is a
tri-state key: absent (or `true`) enables the inference, and `false` is the
global kill-switch, with which such objects are no resources. A freshly
generated starter config records `use_put_as_create: true` so the default is
self-documenting and round-trips through `eidos generate --config`.

### `provider`

| Field | Type | Description |
|-------|------|-------------|
| `name` | string | **Required.** Short provider name, e.g. `mycloud`: lower-case letters and digits, with single hyphens between them. |
| `display_name` | string | Human-readable provider name, used as the title of the generated README. |
| `version` | string | **Required.** Provider version, e.g. `0.1.0`. Eidos warns if it is not a semantic version. |
| `description` | string | Provider description. Overrides the spec's `info.description` when set. |
| `author`, `contact_email` | string | Shown as the maintainer in the generated README. |
| `license` | string | License identifier, shown in the generated README. |
| `repository` | string | Provider repository URL. Its owner is the default for `namespace`. |
| `namespace` | string | Terraform Registry namespace in the generated README, module path and release files. Defaults to the owner in `repository`, or else the provider name. |
| `protocol_version` | int | `5` or `6`. Validated when set and re-emitted into starter configs. Generated providers only serve protocol 6, because their schemas use nested attributes, which protocol 5 does not have; `5` has no effect and is reported. |

### `servers`

```yaml
servers:
  - url: "https://api.mycloud.example/v1"
    description: Production
    variables:
      region:
        default: us-east-1
        enum: [us-east-1, eu-west-1]
```

| Field | Type | Description |
|-------|------|-------------|
| `url` | string | Server URL template. |
| `description` | string | Human-readable description. |
| `variables` | map | Per-template-variable defaults and allowed values. |

These servers replace the spec's. The first usable one is the provider's default
base URL: an absolute `http` or `https` URL after its variables are replaced by
their defaults (which is reported). A relative URL in the spec is usable when the
spec is fetched from a URL, and is resolved against that. Practitioners can set
the provider's `endpoint` argument to use another base URL; it is required, with
a generation-time warning, when no server is usable. Servers of individual
paths and operations are not supported: requests use the provider's base URL, and
each such operation is reported.

### `resource_overrides`

```yaml
resource_overrides:
  - operation: createPet
    resource_name: pet
    datasource_name: pet
    id_attribute: id
    import_format: "{id}"
    force_new: [species]
    computed_attributes: [created_at]
    use_state_for_unknown: [created_at]
    sensitive_attributes: [api_secret]
    exclude_attributes: [rules]
    include_create_response_attributes: [activation_id]
    path_params:
      read:
        entlItemId: eli_id
    # Rewrite an attribute value before it is substituted into a request path
    # (applies to every CRUD operation whose path contains the placeholder).
    # Supported transform: slash_to_underscore — for APIs whose path segments
    # document "/" as "_", e.g. GigaVUE-FM port "1/1/c4" → path "1_1_c4".
    path_param_transforms:
      portId: slash_to_underscore
    # ETag conditional requests (see "ETag conditional requests" below).
    conditional_delete: always   # also send an optional DELETE If-Match
    etag_tracking: true          # false: never store ETags; required If-Match sends "*"
    read_collection_path: "rules.*"
    write_only_attributes:
      - name: password
        path: password
        sensitive: true
    skip: false
    generate_datasource: true
    generate_resource: true
    # Promote an action to a managed resource and wire it to explicit
    # operations whose create path differs from the read/delete path (e.g.
    # MyCloud dashboards: create via POST /dashboards/db, read/delete via
    # /dashboards/uid/{uid}).
    create_operation: postDashboard
    read_operation: getDashboardByUID
    update_operation: postDashboard
    delete_operation: deleteDashboardByUID
    schema_version: 1
    state_upgrades:
      - from: 0
        renames:
          old_name: new_name
```

| Field | Type | Description |
|-------|------|-------------|
| `schema` | string | Name of the resource to match, such as `pet` (case and underscores do not matter). Ignored, with a warning, if `operation` is set too. |
| `operation` | string | The operation that creates the resource to match, as operationId or `"METHOD /path"`. Case and underscores do not matter. |
| `resource_name` | string | Generated resource name. |
| `datasource_name` | string | Generated data source name. |
| `id_attribute` | string | Name of the ID attribute (matched like the other attribute settings). It has to be a top-level string, number or bool; anything else is ignored with a warning. |
| `import_format` | string | Import ID format. Brace-enclosed attributes with a delimiter for composite IDs, e.g. `{alias}` or `{project_id}:{resource_id}`. Required read query parameters that map to a user-settable attribute and are not already in the format are appended automatically (e.g. `{alias}` → `{alias}/{cluster_id}` when the read requires `clusterId`), with an Info diagnostic. |
| `allow_computed_import` | bool | Whether the resource can be imported by a `Computed`-only (server-assigned) identifier, whose value the practitioner looks up in the API or its UI. Defaults to `true`. With `false`, a resource with no other identifier is not importable; an `id_attribute` or `import_format` that names such an attribute still applies, with a warning. |
| `timeouts` | TimeoutConfig | Per-resource CRUD timeouts. |
| `force_new` | []string | Attributes that trigger replacement on change. A bare name matches a **top-level** attribute only; address a nested attribute with a dotted path, optionally marking list/set/map element steps with `[]` (`items[].name` or `items.name`). An entry that matches no attribute is surfaced as a `Warning`. Schema properties can also declare `x-terraform-force-new: true`, which applies at exactly the property it is declared on. A write-only argument can be named by its property, its `<name>_wo` or its `<name>_wo_version`: Terraform plans no value for a write-only argument, so a change of its `<name>_wo_version` replaces the object. |
| `computed_attributes` | []string | Attributes forced to `Computed`. |
| `use_state_for_unknown` | []string | `Computed` attributes whose value does not change on an in-place update (e.g. `created_at`). They get `UseStateForUnknown()`, so updates plan the prior value instead of `(known after apply)`. Scoped like `force_new`: a bare name is top-level only, a nested attribute takes a path (`items[].id`). Do not list attributes the server changes on update (`version`, `updated_at`). A `Computed`-only resource identifier gets the modifier automatically. Entries that match nothing or name a non-`Computed` attribute are surfaced as a `Warning`. |
| `exclude_attributes` | []string | Attributes (and matching blocks) removed from the resource schema. A name matches at any nesting depth, case-insensitively and ignoring underscores; a path (`owner.email`) removes one attribute. An attribute that fills the URL or a required parameter of a request is kept, with a warning. Used when a child resource manages a nested collection separately (e.g. `port_filter_rule` owning `port_filter`'s `rules`). |
| `sensitive_attributes` | []string | Attributes forced to `Sensitive`: a name matches at any nesting depth, a path (`owner.pin`) one attribute. |
| `write_only_attributes` | []WriteOnlyAttribute | Attributes to make write-only arguments (`<name>_wo`, see [How generated resources behave](#how-generated-resources-behave)). Properties with `writeOnly: true` in the spec are write-only arguments without an entry here. |
| `skip` | bool | Skip this resource entirely (the per-resource opt-out — drops the resource from generation). |
| `generate_datasource` | bool | Emit a matching data source. |
| `generate_resource` | bool | **Opt-in only.** `true` (with the per-CRUD operation fields) promotes an operation that inference classified as an action into a wired managed resource. `false` has no effect, with a warning — it is **not** an opt-out; use `skip: true` to drop a resource. |
| `create_operation` | string | Create operation, as operationId or `"METHOD /path"` (which says which one is meant if several share the operationId). Also replaces the one that inference chose. |
| `read_operation` | string | Read operation, in the same form. |
| `update_operation` | string | Update operation, in the same form (optional). An operation that this replaces becomes a construct of its own. |
| `delete_operation` | string | Delete operation, in the same form. If any of these operations does not exist, there is a warning: an inferred resource keeps its own, and a resource that only the override creates is not generated. |
| `include_create_response_attributes` | []string | Create-response-only properties to include as `Computed` attributes (e.g. an activation id returned by POST but absent from the read). Each name must be a create response property; a missing property is surfaced fail-loud. |
| `path_params` | map | Per-CRUD-operation mapping of path placeholders to the schema attributes that supply their values (`read: { entlItemId: eli_id }`), overriding name-match and id-attribute fallbacks. |
| `path_param_transforms` | map | Placeholder → named rewrite applied to an attribute value before it is substituted into a request path, across every CRUD operation whose path contains the placeholder. Supported transform: `slash_to_underscore` (`"1/1/c4"` → `"1_1_c4"`) — for APIs, such as GigaVUE-FM, whose documented path segments replace `/` with `_` while bodies keep the slash form. Unknown transform names or placeholders that appear in no CRUD path are surfaced fail-loud. |
| `conditional_delete` | string | When the generated Delete sends the stored ETag as `If-Match`: `when_required` (default) only when the spec marks the DELETE `If-Match` header required; `always` also when it is optional. A stale ETag fails the delete with `412`, so optional conditional deletes are opt-in. Setting it on a resource whose delete declares no `If-Match` is a no-op surfaced with a `Warning`. See [ETag conditional requests](#etag-conditional-requests). |
| `etag_tracking` | bool | `false` turns off ETag tracking: no ETag is stored, a required `If-Match` is sent as `*`, and an optional one is omitted. The escape hatch for APIs whose ETags never satisfy their own `If-Match` comparison (e.g. weak ETags under strong comparison). Defaults to on wherever the spec declares `If-Match`. |
| `read_collection_path` | string | Dot-separated path into the read response (after envelope unwrap) locating the nested collection for a child resource whose read is a parent GET. A trailing `*` segment searches every array value at that level. Pairs with `generate_resource: true`; on an inferred resource it changes only the read selection (the state keeps the read-response shape) and emits a `Warning`. A malformed path (empty segment, wildcard mid-path) is dropped fail-loud. The acceptance tests of child resources have no import step. |
| `schema_version` | int | Schema version for state upgrades. |
| `state_upgrades` | []StateUpgradeConfig | State migrations. |
| `description` | string | Override the resource's description (replaces the spec-derived description). |
| `datasource_description` | string | Override the description of the data source `generate_datasource` emits. Defaults to the read operation's `description` (or `summary`). |

**Parent path parameters.** For a nested resource such as
`/v1/projects/{id}/members/{userId}`, every path parameter that is needed to
create it and does not identify it gets a `Required` attribute that forces
replacement. Generic names such as `id` and `name` belong to the resource
itself, so the parent's parameter is named after the preceding path segment:
`{id}` becomes `project_id`. A property with the attribute's name and the
parameter's type becomes that attribute: `projectId` for `{projectId}` and for
`{id}`, whether or not the resource has an `id` of its own. Otherwise an
attribute is added, which is left out of request bodies. These attributes fill
the parameter in every request, even where the paths name it differently, and
are part of the import ID (`{project_id}:{user_id}`). The last parameter is
filled from the attribute of its name, or else from the resource's identifier.
The data source for the same read gets the same `project_id` input. To bind a
placeholder to a different attribute, use `path_params`.

Either `schema` or `operation` is required. The per-CRUD operation fields
(`create_operation`/`read_operation`/`update_operation`/`delete_operation`) let
an override manage an entity whose create path does not match its read/delete
path — for example MyCloud dashboards (create on `POST /dashboards/db`, read/
delete on `/dashboards/uid/{uid}`). Without them, a promoted resource would have
its create wired but no read/delete (staying scaffolded).

Each `write_only_attributes` entry:

| Field | Type | Description |
|-------|------|-------------|
| `name` | string | **Required.** The attribute's own name, without the objects it is in. |
| `path` | string | Dotted location within the resource schema (e.g. `owner.password` for a nested attribute); for a top-level attribute `path` equals `name`. A nested attribute has to exist, and the objects it is in are then not `Computed` (a Terraform rule); it cannot be in a set. A top-level one that does not is added, with an `Info`. |
| `sensitive` | bool | Has no effect: write-only arguments are always sensitive. |
| `description` | string | Override the attribute's description. |

Each `state_upgrades` entry describes one step, from schema version `from` to `from + 1`, with the names that fields have in these two versions. The upgrader generated for a version combines all steps from there on, so states of every version keep their data. The practitioner's `timeouts` are kept too; write-only arguments start out as null. In addition to `from` and `renames`, an entry supports:

| Field | Type | Description |
|-------|------|-------------|
| `block_renames` | map | Block names before the step → after it. |
| `added_attributes` | []string | Attributes that only exist after the step (null after an upgrade). |
| `added_blocks` | []string | Blocks that only exist after the step. |
| `removed_attributes` | []string | Attributes that only exist before the step. What a state has for them is dropped, whatever its type is. |
| `removed_blocks` | []string | Blocks that only exist before the step. |

### `datasource_overrides`

```yaml
datasource_overrides:
  - operation: getPet
    datasource_name: pet
```

| Field | Type | Description |
|-------|------|-------------|
| `operation` | string | OpenAPI operationId, or a `"METHOD /path"` form (e.g. `GET /snmp/throttle`) matched against the data source's read method and path. The method+path form disambiguates operations that share an operationId. |
| `name` | string | Data source name/type name to match (alternative to `operation`). |
| `datasource_name` | string | Generated data source name. |
| `description` | string | Override the data source's description. Defaults to the read operation's `description` (or `summary`). |

Either `operation` or `name` is required to match a data source. If both are set,
`name` is ignored, with a warning.

### `action_overrides`

```yaml
action_overrides:
  - operation: rebootServer
    name: reboot_server
    description: Reboots a server.
    progress_messages: true
    modify_plan: false
    modify_plan_operation: POST /servers/{server_id}/reboot/preview
    validate_config_operation: POST /servers/{server_id}/reboot/validate
```

| Field | Type | Description |
|-------|------|-------------|
| `operation` | string | **Required.** OpenAPI operationId, or a `"METHOD /path"` form (e.g. `PUT /snmp/throttle`) matched against the action's invoke method and path. The method+path form disambiguates operations that share an operationId. |
| `name` | string | Generated action name. |
| `description` | string | Action description. |
| `progress_messages` | bool | Stream progress messages during invocation. |
| `modify_plan` | bool | Generate a `ModifyPlan` method. |
| `modify_plan_operation` | string | `"METHOD /path"` preflight endpoint. When set and its request can be sent, `ModifyPlan` is generated and wired to call it (a non-success status becomes an error diagnostic; the plan is left unchanged on success — the spec encodes no plan mutations). |
| `validate_config_operation` | string | `"METHOD /path"` server-side validation endpoint. When set, `ValidateConfig` is wired to call it (a non-success status becomes an error diagnostic). |

### `ephemeral_resource_overrides`

```yaml
ephemeral_resource_overrides:
  - operation: generateTemporaryCredentials
    name: temporary_credential
    open_mapping: "POST /credentials/temporary"
    close_mapping: "DELETE /credentials/temporary/{credentialId}"
    renew_mapping: "POST /credentials/temporary/{credentialId}/renew"
    result_fields:
      - name: access_key_id
        type: string
        sensitive: true
```

| Field | Type | Description |
|-------|------|-------------|
| `operation` | string | **Required.** OpenAPI operationId or `"METHOD /path"`. |
| `name` | string | Generated ephemeral resource name. |
| `description` | string | Description. |
| `open_mapping` | string | `METHOD /path` for the Open lifecycle call. |
| `close_mapping` | string | `METHOD /path` for the Close lifecycle call. |
| `renew_mapping` | string | `METHOD /path` for the Renew lifecycle call. |
| `result_fields` | []ResultField | Fields of the result: `name`, `type` (a primitive type, or a list, set or map of one, such as `list(string)`) and `sensitive`. An existing field is changed; a new one is added and read from the response property of that name. |

### `list_resource_overrides`

```yaml
list_resource_overrides:
  - operation: listPets
    config_schema:
      - name: status
        type: string
        optional: true
    pagination:
      style: offset
      page_param: page
      per_page_param: limit
```

| Field | Type | Description |
|-------|------|-------------|
| `resource` | string | Name of the managed resource whose instances are listed. Required unless `operation` is set. |
| `operation` | string | operationId or `"METHOD /path"` of the GET that lists. Only needed when it is not a GET on the collection path of `resource`. |
| `config_schema` | []ListConfigSchema | Filter/search arguments. |
| `pagination` | PaginationConfig | How to read the pages of this operation; same fields as [`pagination`](#pagination), whose settings apply to the fields left out here unless the `style` differs. |

Each `config_schema` entry:

| Field | Type | Description |
|-------|------|-------------|
| `name` | string | **Required.** Filter/search argument name. |
| `type` | string | Argument type (`string`, `integer`, `boolean`, …). |
| `optional` | bool | Whether the argument is optional. When omitted, an existing inferred argument keeps its spec-derived optionality; a brand-new argument defaults to Required. |
| `description` | string | Argument description. When omitted, an existing inferred argument keeps the spec's description. |

### `function_overrides`

```yaml
function_overrides:
  - operation: ipLookup
    name: ip_lookup
    type: lookup
    arguments:
      - name: ip
        type: string
    return_type: string
```

| Field | Type | Description |
|-------|------|-------------|
| `operation` | string | **Required.** OpenAPI operationId or `"METHOD /path"` of a GET. |
| `name` | string | Generated function name. |
| `type` | string | Function category. For your information only; it does not change the generated code. |
| `return_type` | string | Return type: a primitive type, or a list, set or map of one. Defaults to the type of the response. |
| `arguments` | []FunctionArgument | Input arguments. |

### `logging`

```yaml
logging:
  enabled: true
  file_path: /tmp/eidos-provider.log
  capture_request_headers: true
  capture_request_body: false
  capture_response_headers: true
  capture_response_body: false
  max_body_bytes: 4096
  redact_headers:
    - Authorization
    - X-API-Key
    - Cookie
```

These settings are baked into the generated provider as defaults for the
practitioner-facing `log_*` provider attributes (`log_file`,
`log_capture_request_headers`, `log_capture_request_body`,
`log_capture_response_headers`, `log_capture_response_body`,
`log_max_body_bytes`), which every generated provider schema exposes as
`Optional`. At `Configure` time the practitioner attributes override the baked
defaults; when a log file is configured (via `log_file` or a baked
`enabled` + `file_path`), the provider attaches the generated client's HTTP
trace round-tripper via `client.WithLogging`. `enabled` without `file_path`
has no effect — logging is active iff a log file path is set.

`redact_headers` adds to the headers that are always redacted: `Authorization`,
`Cookie`, `X-API-Key` and similar ones, the headers the spec's API keys are sent
in, and any header whose name contains a word such as `token` or `secret`. URLs
in the log have no user name, password or query values, and the bodies of OAuth2
token requests are never logged. With `TF_LOG=DEBUG`, the provider also logs the
method, URL, status and duration of every request.

### Provider configuration checks

When Terraform configures a generated provider, it reports:

- an error for an argument whose value is not known yet, such as an `endpoint`
  taken from a resource that has not been created;
- an error for an `endpoint` that is not an absolute `http` or `https` URL;
- an error when only some of the arguments a security scheme needs are set (a
  warning when another scheme uses the same arguments). For HTTP basic
  authentication, `username` and `password` can each be left out;
- a warning when the API's default security requires credentials and none of
  its alternatives is configured.

Every generated provider schema also exposes `tls_skip_verify` as an `Optional`
boolean (default `false`). Setting it to `true` disables TLS certificate and
hostname verification on the generated client's transport
(`client.WithTLSSkipVerify`) — enable it only against endpoints with
self-signed or otherwise untrusted certificates. If the spec already declares a
`tls_skip_verify` provider attribute, the generator keeps the spec's own.

### `client`

```yaml
client:
  base_url_template: https://api.mycloud.example/v2
  user_agent: mycloud-terraform-provider/1.0.0
  timeout: 45s
  retry_max: 4
  retry_wait_min: 500ms
  retry_wait_max: 20s
```

These settings are baked into the generated HTTP client. Every field is
optional; an unset field falls back to the generator's default (the base URL
described under [`servers`](#servers), `terraform-provider-<name>/<version>`, a 30s
timeout, 3 retries with 1s/30s backoff). Duration fields accept Go duration strings (`"30s"`, `"1m30s"`).

| Field | Type | Description |
|-------|------|-------------|
| `base_url_template` | string | Default base URL, used instead of the [servers](#servers). Variables of the first server can be used in it. |
| `user_agent` | string | `User-Agent` header sent on every request. `{version}` stands for the version of the provider build. |
| `timeout` | duration | Timeout of each attempt to send a request. `0s` disables it. |
| `retry_max` | int | Number of retries after the first attempt, so 3 means up to 4 attempts. `0` disables retries. |
| `retry_wait_min` | duration | Shortest wait between attempts. The wait grows exponentially from here, with some randomness. |
| `retry_wait_max` | duration | Longest wait between attempts. |

Requests are only retried when that cannot repeat their effect:

- `GET`, `HEAD`, `OPTIONS`, `PUT` and `DELETE` requests, and requests with an
  `Idempotency-Key` header, after a network error, a `429` or any `5xx` except
  `501`.
- Other requests (`POST`, `PATCH`) only when the API cannot have processed them:
  no connection could be made, or it answered `429` or `503` with a
  `Retry-After` header. A `POST` that fails in any other way may have created
  the object, so check for it before applying again.

A `Retry-After` longer than the computed wait is honored, up to 2 minutes (or
`retry_wait_max` if that is longer); if it asks for more, or the operation would
time out first, the response is reported at once. Timeouts, invalid
certificates and refused redirects are not retried.

Redirects to another origin (scheme, host or port) are followed without
credentials, and refused when they would send the request body there. Reading
more than 64 MiB of a response body is an error, and so is a request path with a
`.` or `..` segment, for example from an ID.

### `auth`

```yaml
auth:
  - name: apiKey                 # securitySchemes.apiKey in the spec
    scheme: apiKey
    env_var: MYCLOUD_API_KEY
  - scheme: oauth2               # the first oauth2 scheme
    flow: client_credentials
    token_url: https://api.mycloud.example/oauth/token
    client_id_env: MYCLOUD_CLIENT_ID
    client_secret_env: MYCLOUD_CLIENT_SECRET
```

| Field | Type | Description |
|-------|------|-------------|
| `name` | string | Name of the security scheme in the spec. Without it, the entry is for the first scheme of its type that no other entry is for. An entry that is for no scheme is reported and ignored. |
| `scheme` | string | **Required.** One of `apiKey`, `oauth2` (also for OpenID Connect), `basic`, `bearer`. |
| `header_name` | string | Header name for `apiKey`. |
| `env_var` | string | Environment variable for credentials. |
| `flow` | string | `client_credentials`, `password`, `authorization_code`, `implicit`, or `openIdConnect` for an OpenID Connect scheme. |
| `client_id_env` | string | Client ID environment variable. |
| `client_secret_env` | string | Client secret environment variable. |
| `token_url` | string | Token endpoint URL. |
| `discovery_url` | string | OIDC discovery URL (overrides the spec's `openIdConnectUrl`). |

An entry with a `name` only changes what it sets. One without a name has to
describe its scheme: `apiKey` needs `header_name` or `env_var`, and `oauth2`
needs `flow` and, unless that is `implicit` or `openIdConnect`, `token_url`.
`client_credentials` and `authorization_code` also need both `client_*_env` keys.

Generated providers wire interceptors for `apiKey`, HTTP `basic`/`bearer`,
OAuth2 `client_credentials` and `password` grants, OAuth2 `authorization_code`
(refresh-only: the practitioner supplies a `refresh_token` obtained out-of-band
and the provider refreshes it via `token_url`, handling rotation), and OpenID
Connect (discovery from the spec's `openIdConnectUrl`, or an `oidc_token_url`
override that skips discovery, then a client-credentials token fetch). The
OAuth2 `implicit` flow is intentionally not wired — it requires an interactive
browser redirect and is deprecated in OAuth 2.1 — and emits a runtime warning
when configured.

### `security`

```yaml
security:
  scheme: ApiKeyAuth
```

| Field | Type | Description |
|-------|------|-------------|
| `scheme` | string | The only security scheme to expose: its name in the spec, or its type (`apiKey`, `basic`, `bearer`, `oauth2`, `openIdConnect`) if it is the only scheme of that type. Anything else is an error. Its credentials are then used wherever the spec requires any. When unset, every declared scheme is exposed. |

Each request carries only the credentials it needs. The security requirements of
an operation (or, when it has none, of the spec) are alternatives, and the client
applies the schemes of the first one whose credentials are all configured. No
credentials are sent for `security: []` or `security: [{}]`. Alternatives that
name a scheme the spec does not declare are ignored with a warning. When neither
the spec nor any operation has a security requirement, every configured
credential is sent with every request.

### `naming`

```yaml
naming:
  resource_prefix: x_
  datasource_prefix: x_
  resource_suffix: ""
  transform: snake_case
```

The prefix goes after the provider's name, which every type name starts with:
with provider `mycloud`, `mycloud_pet` becomes `mycloud_x_pet`. Overrides still
find resources and data sources by their names without the prefix, and
`resource_name` and `datasource_name` replace the whole name. All names that
overrides set are written in snake_case (reported with an `Info` if that changes
them).

`transform` accepts only `snake_case` (the default). `camelCase` and `PascalCase` are rejected at validation time: inferred Terraform names are always normalized to snake_case, so no other transform is implemented.

### `skip_operations` / `include_operations`

```yaml
skip_operations:
  - deleteAdminPet
  - "DELETE /admin/*"
include_operations:
  - getPet
```

| Field | Type | Description |
|-------|------|-------------|
| `skip_operations` | []string | Operations to exclude from generation. |
| `include_operations` | []string | Operations to include; when non-empty, only matching operations are kept. |

Patterns use glob-style wildcards (`*` matches zero or more characters, `?`
matches exactly one) and are matched case-sensitively against the operation ID
and against the method and path, such as `DELETE /admin/*`. The latter is how to
match an operation without an operation ID: with `include_operations`, it is
excluded unless a pattern matches its method and path. A pattern that matches no
operation is reported.

Errors in the spec only block generation when they concern something the
provider is built from. Excluding an operation therefore also gets an error in
it, or in a component only it uses, out of the way: the error becomes a
warning. The same holds for parts of a spec that are never generated from, such
as examples, tags, webhooks, unused components and error responses. A path whose
operations cannot be read at all (a `$ref` that does not resolve, for example)
always blocks generation, because the filters cannot tell what it contains.

### `global_timeouts`

```yaml
global_timeouts:
  create: 20m
  read: 10m
  update: 20m
  delete: 10m
```

Durations are parsed by Go's `time.ParseDuration`, e.g. `30s`, `5m`, `1h`.

These values are the generator-side defaults. Each resource with a configured
timeout gets an optional `timeouts` block in its Terraform schema whose fields
(`create`, `read`, `update`, `delete`) take a plain number of **seconds** and
override the generator default for that operation:

```hcl
resource "mycloud_pet" "example" {
  # ...
  timeouts {
    create = 600
  }
}
```

### `pagination`

```yaml
pagination:
  style: offset
  page_param: page
  per_page_param: per_page
  page_size: 100
  total_count_header: X-Total-Count
```

How list data sources and list resources read all pages of a list operation.

| Field | Type | Description |
|-------|------|-------------|
| `style` | string | `offset` (a page number or item offset), `cursor` (a value from the previous page), `link_header` (the `Link` response header) or `none` (read one page). |
| `page_param` | string | `offset`: query parameter that selects the page. Defaults to the one the operation declares, or `page`. |
| `page_unit` | string | `offset`: what `page_param` counts, `page` or `item`. Defaults to `item` for names like `offset`, `skip` and `startIndex`, otherwise `page`. |
| `page_start` | int | `offset`: value of `page_param` for the first page. Defaults to the parameter's `default` in the spec, or 1 (0 when counting items). |
| `total_count_header` | string | `offset`: response header with the total number of items, which saves the request for the empty page after the last one. |
| `cursor_field` | string | `cursor`: response property with the next cursor, dotted when it is nested (`meta.next_cursor`). It can also hold the URL of the next page. Defaults to a declared property such as `next_cursor` or `nextPageToken`, or `cursor`. |
| `cursor_param` | string | `cursor`: query parameter the cursor is sent in. Defaults to the declared parameter with the same name as `cursor_field`, then to one such as `cursor` or `page_token`. |
| `next_link_header` | string | `link_header`: relation (`rel`) of the next page's link. Defaults to `next`, which is also what `Link` stands for. |
| `per_page_param`, `page_size` | string, int | Query parameter for the page size and the size to ask for. Both must be set. |

For each operation, settings come from, in this order: the
`list_resource_overrides` entry for the operation (which also applies to the data
source that reads it), the operation's `x-pagination` extension in the spec (a
`style`, or an object with the fields above), this section, and the spec's
description of the operation: a declared `Link` response header means
`link_header`, and a declared cursor property together with a cursor parameter
means `cursor`. A query parameter such as `page` alone does not say enough (the
first page can be 0 or 1), so only the first page is read and a warning lists
those operations. Arguments that practitioners set win: with `page = 3`, reading
starts at page 3.

Only an empty page or `total_count_header` ends `offset` pagination, because APIs
may return fewer items than asked for on any page. When an API returns the same
items for two pages in a row it ignores `page_param`: that is an error if the
spec declares the parameter, and otherwise means that the operation is not
paginated. A `cursor` needs a JSON object to be in, so operations that respond
with an array read one page, with a warning. An object response such as
`{"items": [...], "next_cursor": "..."}` becomes a list when this section, an
override or `x-pagination` says the operation is paginated.

URLs of next pages may be relative. They are only followed on the scheme, host
and port of the API's base URL, so that credentials are never sent elsewhere; any
other URL is an error. At most 1000 pages and 256 MiB are read.

### `polymorphism`

```yaml
polymorphism:
  strategy: dynamic_union
  oneOf:
    - schema: Pet
      variants:
        - schema: Cat
        - schema: Dog
```

Allowed `strategy` values: `dynamic_union`, `split_resources`. The strategy of a
`oneOf` entry applies to its schema and takes precedence over the global one.
When no strategy is configured, a resource whose schema is a `oneOf` of named
object schemas is split (reported with an `Info`) if the request that creates it
is such a union too; everything else defaults to `dynamic_union`.

The strategies are about unions that are the whole body of a request or response.
With `dynamic_union`, a discriminated union renders as a `SingleNestedAttribute`
merging all variant fields plus the discriminator attribute (identical shared
fields are deduped), guarded by a `DiscriminatorValidator`; a union without a
discriminator renders as a `DynamicAttribute`. Unions in properties and
collections are objects with one attribute per alternative (see [Current
limitations](#current-limitations)). With `split_resources`, each variant becomes its own
resource with the same operations. Its schema is that of the variant, without
the discriminator property, whose value every request body contains. Set
`resource_name` (or `datasource_name` for a data source named after the variant)
to control the names. If the global strategy is `split_resources`, every variant
in the list needs one of them. A `resource_overrides` entry that names a variant's
resource (`schema: cat`) applies to it, and one that names the union
(`schema: pet`, or its create operation) applies to all of its variants, except
for `resource_name`.

Each `oneOf` entry may declare a `discriminator` with `property_name` (the
discriminator property in the payload) and `mapping` (discriminator value →
variant schema name), for a spec that has none or a wrong one. A variant may
declare its own value instead (`discriminator: {mapping: {cat: Cat}}`). An entry
whose schema is not a union in the spec is reported.

### `generation`

```yaml
generation:
  resources:
    include: [pet, server]
    exclude: ["admin_*"]
  datasources:
    include: []
  skip_tests: false
  skip_docs: false
  skip_build: false
```

| Field | Type | Description |
|-------|------|-------------|
| `resources` | ResourceGenerationConfig | Include/exclude patterns and package splitting for managed resources. |
| `datasources` | ResourceGenerationConfig | Same for data sources. |
| `actions` | ResourceGenerationConfig | Same for actions. |
| `ephemeral_resources` | ResourceGenerationConfig | Same for ephemeral resources. |
| `list_resources` | ResourceGenerationConfig | Same for list resources. |
| `functions` | ResourceGenerationConfig | Same for functions. |
| `skip_tests` | bool | Omit generated `*_test.go` and coverage test files from the output. |
| `skip_docs` | bool | Omit generated `docs/` Markdown from the output. |
| `skip_build` | bool | Omit the build/CI/release files (`GNUmakefile`, `.goreleaser.yml`, `.github/workflows/release.yml`, `terraform-registry-manifest.json`) from the output. The `--skip-build` flag is the CLI equivalent and wins when both are set. |
| `dynamic_release` | DynamicReleaseConfig | Opt into generating `.github/workflows/regenerate-and-release.yml`, a manually-dispatched workflow that regenerates the provider from its spec and publishes a release using the eidos CI image. Off when absent. The `--dynamic-release` flag is the CLI equivalent and wins when both are set. |

`DynamicReleaseConfig`:

| Field | Type | Description |
|-------|------|-------------|
| `enabled` | bool | Turn on generation of the regenerate-and-release workflow. |
| `image` | string | eidos CI image reference the workflow runs in. Defaults to the image of the eidos release that generates the workflow (`ghcr.io/signalbreak-labs/eidos:vX.Y.Z`), so the same inputs give the same provider; development builds use `latest`. |
| `spec_path` | string | Path to the OpenAPI spec, relative to the provider repo root, that the workflow regenerates from, or a URL. When empty, the workflow uses `spec.path`, or else the spec that it was generated from if that is below the output directory or a URL (without a user name or a query, which may be credentials). Eidos warns when none of them can be found from the provider repository. |

Each `ResourceGenerationConfig`:

| Field | Type | Description |
|-------|------|-------------|
| `include` | []string | Allow-list of construct name patterns; when non-empty, only matching constructs are retained. |
| `exclude` | []string | Deny-list of construct name patterns; matching constructs are dropped regardless of the allow-list. A pattern in either list that matches nothing, and lists that exclude a whole family, are reported. So is a list resource whose managed resource is excluded: it cannot be registered without it. |
| `package` | string | Default sub-package for included constructs. *(Currently has no effect on generation output.)* |
| `packages` | []PackageRuleConfig | Per-pattern package overrides. *(Currently has no effect on generation output.)* |

### `go_module`

```yaml
go_module:
  go_version: "1.26.0"
  toolchain: go1.26.11
  require:
    google.golang.org/grpc: v1.85.0
    golang.org/x/crypto: v0.59.0
```

Tunes the generated `go.mod`. By default eidos writes `go 1.26.0`, whatever Go
version it was built with, pins the `terraform-plugin-*` modules that the
provider uses (`go mod tidy` leaves them unchanged), and adds `// indirect` floors for modules whose
transitively resolved versions trail their security releases
(`golang.org/x/net`, `golang.org/x/sys`, `golang.org/x/text`,
`google.golang.org/grpc`). `go mod tidy` never lowers a requirement, so the
floors hold. Because `generate --force` rewrites `go.mod`, set versions here
instead of patching the file after each generation.

| Field | Type | Description |
|-------|------|-------------|
| `go_version` | string | The `go` directive (`1.26` or `1.26.0`). |
| `toolchain` | string | Adds a `toolchain` line (`go1.26.11`), so the `go` command builds with at least that toolchain. Use it to pick up standard-library fixes. |
| `require` | map | Module path → version. Overrides eidos's pin for that module (direct or indirect); other modules are added as `// indirect` requirements. |

### `max_recursion_depth`

```yaml
max_recursion_depth: 3
```

How many times a recursive schema (an `Item` that contains `items`) is
expanded. The default is 2 and the maximum is 10. At the limit, the property
that would recurse further is left out of the generated schema and an `Info`
diagnostic names the schema, so values nested deeper are not managed by
Terraform. So is an alternative of a `oneOf` or `anyOf` that would recurse
further: the attribute keeps an attribute for each of the other alternatives,
so it has the same type at every level, and it is null when the API returns a
value of the left-out one. Each extra level adds another copy of the schema to
the provider.

### `limits`

```yaml
limits:
  max_description_bytes: 500
```

Size limits, based on those of Terraform and the Terraform Registry.

| Field | Default | Description |
|-------|---------|-------------|
| `max_schema_size_bytes` | 62914560 (60 MiB) | Generation fails when the estimated size of the provider schema reaches this limit, because Terraform rejects schemas over 64 MiB. The error lists the largest constructs and how much of the total is descriptions. A negative value turns the check and its warning off. |
| `warn_schema_size_bytes` | 80% of the limit | Eidos warns from this size on. A negative value turns only the warning off. |
| `max_description_bytes` | off | Shortens every description to this many bytes. |
| `max_docs_file_bytes` | 500000 | Writing fails when a documentation file is larger, because the Registry would cut it off. A negative value turns the check off. |
| `max_schema_nodes` | 3000000 | Generation fails when the request and response schemas together have more nodes than this, counted after every `$ref` is replaced by a copy of its target. This keeps specs whose schemas refer to each other many times from using up all memory. It cannot be turned off, and the HTTP API never allows more than 500,000. |

### `spec`

```yaml
spec:
  path: https://vendor.example/api/openapi.json
  auth:
    scheme: bearer
    token_env: VENDOR_SPEC_TOKEN
```

| Field | Type | Description |
|-------|------|-------------|
| `path` | string | Path or http(s) URL of the OpenAPI spec. A relative path is relative to the config file (see [Spec path resolution](#spec-path-resolution)). |
| `format` | string | Detected OpenAPI version (`openapi2`, `openapi3`, or `openapi31`) recorded in starter configs; not consumed by generation. |
| `auth` | SpecAuthConfig | Authentication for a remote spec fetch: `scheme`, `header_name`, `token_env`, `username_env`, `password_env`, `key_env`, `token_url`, `client_id_env` and `client_secret_env`, which are the same as the `--spec-*` flags (`scheme` is `--spec-auth-scheme`). The `*_env` fields are names of environment variables. |

### PUT-as-create (upsert) inference

Many APIs expose *upsert* resources — a `PUT` on an item path
(`PUT /alarms/{alarmId}`) with no collection `POST`. Eidos infers a managed
resource's Create mapping from a collection `POST` by default, so such objects
would otherwise not be resources. When `use_put_as_create` is on
(the default), Eidos instead uses the instance-path `PUT` as the resource's
Create mapping (an upsert) whenever a CRUD group has no collection `POST` but
its instance path has `PUT` (plus `GET`/`DELETE`). The same `PUT` remains the
Update mapping — Create and Update both issue the upsert, which is correct.
A collection `POST` still wins when present; a group without `GET` or `DELETE`
does not become a resource. One path with `GET`, `PUT` and `DELETE` that is not
a collection, such as `/buckets/{bucket}/policy`, is inferred the same way.

Because the practitioner must supply the ID in the request URI for a PUT create,
the inference forces the resource's identifier attribute to **Required**
(user-settable) so the wired Create body fills the path placeholder with a real
value rather than a null, Computed id.

When the inference fires, Eidos emits an `Info` diagnostic naming the resource
and the PUT path, e.g. `using PUT /alarms/{alarmId} as Create (upsert)` — an
inferred Create is a load-bearing assumption the user should see (fail loud,
never silently).

**Escape hatches:**

- `use_put_as_create: false` — global kill-switch. Such objects are then no
  resources: the `GET` becomes a data source, and the `PUT` and the `DELETE`
  become actions.
- `skip: true` on the resource (`resource_overrides`) — per-resource opt-out
  that drops the resource entirely:

  ```yaml
  resource_overrides:
    - operation: "PUT /alarms/{alarmId}"
      skip: true
  ```

  `generate_resource: false` is **not** an opt-out — `generate_resource` is
  opt-in only, so `false` has no effect, and eidos warns about it. Use
  `skip: true` to drop a resource.

`eidos generate-config` records `use_put_as_create: true` in the starter
config by default (so the default is self-documenting and round-trips through
`eidos generate --config`); pass `--no-use-put-as-create` to record the
kill-switch (`use_put_as_create: false`) instead.

### ETag conditional requests

When a managed resource's update or delete operation declares an `If-Match`
request header (inline, via `$ref`, or as a path-item parameter; matched
case-insensitively), the generated provider uses optimistic concurrency:

- The ETag returned by Create, Read, and Update (the `ETag` response header,
  whether or not the spec documents it) is stored in the resource's **private
  state** — never in the schema, so it causes no plan diffs. With no `ETag`
  header, a top-level string body property named `etag`, `_etag`, or
  `@odata.etag` is used instead. A response with neither clears the stored
  value, so a stale ETag is never sent. A collection read (or a child
  resource's parent GET) ignores the `ETag` header, which describes the
  collection, and uses only a body ETag on the selected element.
- Update sends the stored ETag as `If-Match`. With no stored ETag (state
  written by an older provider version, or an API that returned none) a
  required header is sent as `If-Match: *` and an optional one is omitted.
- Delete sends `If-Match` only when the spec marks it **required** (with the
  same `*` fallback), unless `conditional_delete: always` is set. Terraform
  refreshes before destroying, so the stored ETag is normally current; making
  optional conditional deletes opt-in keeps a stale ETag from blocking
  `terraform destroy`.
- A create operation declaring `If-None-Match` sends `If-None-Match: *`, so
  creating an object that already exists fails instead of overwriting it.
- `412 Precondition Failed` produces an actionable diagnostic: refresh with
  `terraform apply -refresh-only` and apply again (update/delete), or import
  the existing object (create). `428 Precondition Required` tells the
  practitioner to refresh so the ETag is recorded. Both include the API's
  error body and the spec's own description of the status, if any.
- ETags are sent back verbatim, including weak `W/"..."` validators; the API
  decides how to compare them. If an API's ETags never match its own
  `If-Match` check, set `etag_tracking: false`.

These headers are managed by the provider, so they no longer appear as an
`if_match` / `if_none_match` schema attribute on managed resources (data
sources, actions, ephemeral resources, and list resources still expose them
as ordinary header inputs: they have no stored state to take an ETag from).

Generation emits an `Info` diagnostic per resource describing what it sends,
and an `Info` (optional header) or `Warning` (required header) for each
declared conditional header the provider does not send: `If-Match` on Read or
Create, `If-None-Match` on Read, Update, or Delete, and an optional DELETE
`If-Match` without `conditional_delete: always`. The `etag-concurrency`
reference spec exercises every case, and the generated acceptance-test mock
server enforces `If-Match` so the lifecycle test proves the round trip.

## Specification extensions

Eidos honors these extensions in the specification:

| Extension | On | Effect |
|-----------|----|--------|
| `x-terraform-action`, `x-terraform-ephemeral`, `x-terraform-list`, `x-terraform-function` | Operations | `true` makes the operation an action, ephemeral resource, list resource or function. |
| `x-terraform-force-new` | Schema properties | `true` makes a change of this property replace the resource. |
| `x-terraform-sensitive` | Schema properties | `true` makes the attribute sensitive. `false` keeps its name or `format: password` from doing so. |
| `x-pagination` | Operations | How the results are paginated (see [`pagination`](#pagination)). |
| `x-nullable` | Swagger 2.0 schemas | `true` makes the value nullable. |

## Generated provider layout

The generated provider is a normal Go module with a standard Terraform provider
structure.

```text
<output-dir>/
├── main.go                         # provider server entrypoint
├── go.mod
├── GNUmakefile
├── .goreleaser.yml
├── .github/workflows/release.yml
├── terraform-registry-manifest.json
├── README.md
├── generator.yaml                  # the settings this provider was generated with
├── .eidos-generated.json           # what eidos wrote, for later runs with --force
├── internal/
│   ├── provider/
│   │   ├── provider.go             # provider schema and registration
│   │   ├── provider_test.go
│   │   ├── resource_<name>.go      # managed resources
│   │   ├── resource_<name>_test.go
│   │   ├── resource_<name>_acceptance_test.go
│   │   ├── mock_server_test.go     # API of the acceptance tests
│   │   ├── data_source_<name>.go
│   │   ├── data_source_<name>_test.go
│   │   ├── action_<name>.go
│   │   ├── ephemeral_<name>.go
│   │   ├── list_<name>.go
│   │   ├── function_<name>.go
│   │   ├── <kind>_<name>_remote_test.go # tests of the requests of a wired construct
│   │   ├── testing_helpers_test.go # with the *_remote_test.go files
│   │   ├── etag.go, etag_test.go   # when a wired resource uses ETags
│   │   ├── json_convert.go         # when any resource, data source, ephemeral or list resource, or action with a body is wired
│   │   ├── wire_names.go           # with json_convert.go
│   │   ├── xml_convert.go          # when a wired resource sends XML
│   │   ├── json_state.go           # when any resource is wired
│   │   ├── field_rules.go          # with json_state.go
│   │   ├── upload.go               # when a wired resource uploads files
│   │   ├── listed_objects.go       # when any list resource is wired
│   │   ├── model_values.go         # when any action with a body, ephemeral or list resource is wired
│   │   ├── opened_resource.go      # when any ephemeral Renew or Close needs values from Open
│   │   ├── response.go             # when any data source or ephemeral resource is wired
│   │   └── validators.go
│   └── client/
│       ├── client.go
│       ├── auth.go                 # when the spec declares security schemes
│       ├── errors.go
│       ├── retry.go
│       ├── pagination.go
│       ├── logging.go
│       └── *_test.go               # tests of the client
├── docs/
│   ├── index.md
│   ├── resources/<name>.md
│   ├── data-sources/<name>.md
│   ├── actions/<name>.md
│   ├── ephemeral-resources/<name>.md
│   ├── list-resources/<name>.md
│   └── functions/<name>.md
├── examples/
│   ├── resources/<name>/resource.tf
│   ├── data-sources/<name>/data-source.tf
│   ├── actions/<name>/action.tf
│   ├── ephemeral-resources/<name>/ephemeral-resource.tf
│   ├── list-resources/<name>/list.tfquery.hcl
│   └── functions/<name>/function.tf
└── tests/                          # only with --generate-terraform-tests
    ├── <name>.tftest.hcl
    └── modules/<name>/main.tf
```

Only the constructs of the provider have files (see [How operations become
constructs](#how-operations-become-constructs)), and the `generation` section can
exclude some of them, or all tests, documentation or build files.
`--dynamic-release` adds `.github/workflows/regenerate-and-release.yml` and
`.gitignore`.

A construct whose name ends in a word Go gives a meaning to in file names
(`test`, or an operating system or architecture such as `linux` or `arm64`), or
in `acceptance`, `remote` or `impl`, gets `_impl` appended to the `<name>` of
its Go files: the resource `load_test` is in `resource_load_test_impl.go` and its
unit tests are in `resource_load_test_impl_test.go`. The Go types of a construct
are changed in a similar way where they could be mistaken for those of another
one: the resource `ip_list` is `IpListImplResource`, because `IpListResource`
would be the list resource of `ip`. Terraform type names, docs and examples are
unaffected.

## Dry-run output

Use `--dry-run` to inspect what Eidos would generate before writing any files.

```bash
eidos generate --spec ./api.yaml --config ./generator.yaml --dry-run
```

A dry run renders every file, so it fails for every spec that generation fails
for. It does not look at the output directory.

The text summary includes:

- Detected provider name and OpenAPI version.
- Counts of resources, data sources, actions, ephemeral resources, list
  resources, functions, security schemes, and write-only attributes.
- A deterministic list of files that would be written.
- Diagnostics from the pipeline.

Writing the summary to a file:

```bash
# JSON
eidos generate --spec ./api.yaml --dry-run --dry-run-output summary.json

# Plain text
eidos generate --spec ./api.yaml --dry-run --dry-run-output summary.txt
```

The JSON shape is stable and can be consumed by other tooling:

```json
{
  "provider_name": "mycloud",
  "spec": "test/specs/mycloud.yaml",
  "spec_version": "3.0",
  "counts": {
    "resources": 7,
    "data_sources": 17,
    "actions": 4,
    "ephemeral_resources": 0,
    "list_resources": 7,
    "functions": 0,
    "security_schemes": 1,
    "write_only_attributes": 0
  },
  "files": [
    { "path": "internal/provider/provider.go", "reason": "provider schema and registration" }
  ],
  "written": false,
  "diagnostics": []
}
```

`config_path` is present only when a `generator.yaml` overrides file was
supplied; `written` is `false` for a dry-run and `true` after a full generation
run.

## Build/release files

A full generation run emits four build/CI/release scaffolding files alongside
the provider code: `GNUmakefile`, `.goreleaser.yml`,
`.github/workflows/release.yml`, and `terraform-registry-manifest.json`. They
are templated from the provider name and release settings (not the spec's
constructs), so they are independent of the generated provider code.

Releases have what the Terraform Registry needs: zip archives, the registry
manifest as a checksummed `<project>_<version>_manifest.json` asset, and, unless
`sign_release` is `false`, signed checksums. The workflows import the key from
the `GPG_PRIVATE_KEY` repository secret (armored or base64-encoded) and give
`GPG_PASSPHRASE` to `gpg-agent`, so no third-party action gets either and the
passphrase is never a command argument. Actions are pinned to commits and
GoReleaser to a version; generate the files again with a newer eidos to update
them.

### Omitting them — `--skip-build` / `skip_build`

To regenerate a provider without touching hand-managed release scaffolding
(for example, in a CI job that regenerates the provider into a fresh directory),
drop the four files with `--skip-build` or `generation.skip_build: true`:

```bash
eidos generate --spec ./api.yaml --output ./provider --skip-build
```

```yaml
generation:
  skip_build: true
```

### Generating only them — `--only-build`

`--only-build` inverts the selection: it emits exactly the four scaffolding files
(and with `--dynamic-release` also `.gitignore` and
`.github/workflows/regenerate-and-release.yml`) and nothing else — not even `go.mod`, `main.go`, or the provider/client packages.
This supports a workflow where the provider code is regenerated dynamically in
CI and never stored in git, while the release scaffolding is checked in once and
managed separately:

```bash
# Once: generate and commit just the release scaffolding.
eidos generate --spec ./api.yaml --only-build --output . --force

# In CI: regenerate the full provider (no build files) into a throwaway dir.
eidos generate --spec ./api.yaml --skip-build --output ./provider
```

`--only-build` and `--skip-build` are mutually exclusive. Like the normal write
path, `--only-build` requires `--output` unless `--dry-run` is set.

## CI image

Each eidos release publishes a container image to GHCR that bundles eidos, the
Go toolchain, and GoReleaser:

```text
ghcr.io/signalbreak-labs/eidos:vX.Y.Z    # the release vX.Y.Z
ghcr.io/signalbreak-labs/eidos:latest    # the newest stable release
```

It is a "generate-and-build" image: a CI job can run one container to regenerate
a provider from a spec and publish it, without installing Go, GoReleaser, or
eidos on the runner. The image is for the eidos *generator* (the tool). Generated
providers are still normal Go modules that GoReleaser cross-compiles into
Terraform plugin binaries via their own generated `.goreleaser.yml` — the image
supplies the tools to drive that pipeline.

### Dynamic regenerate-and-publish

The intended workflow pairs `--only-build` (commit the release scaffolding once)
with the image (regenerate and publish on every CI run, no provider code in git):

```yaml
# .github/workflows/release.yml in the provider repo
jobs:
  release:
    runs-on: ubuntu-latest
    permissions:
      contents: write
    container:
      image: ghcr.io/signalbreak-labs/eidos:vX.Y.Z
    steps:
      - uses: actions/checkout@v4
      # Regenerate the provider from the spec; --skip-build keeps the committed
      # scaffolding (GNUmakefile, .goreleaser.yml, release workflow, manifest).
      - run: eidos generate --spec ./api.yaml --skip-build --output .
      - run: go test ./...
      # Publish via the generated GoReleaser config.
      - run: goreleaser release --clean
        env:
          GITHUB_TOKEN: ${{ secrets.GITHUB_TOKEN }}
```

Run `eidos generate --spec ./api.yaml --only-build --output . --force` once and
commit the four scaffolding files; the CI job above regenerates everything else
on each release. The image carries Go, GoReleaser, `make`, and `eidos` on `PATH`.

### Generated regenerate-and-release workflow

Instead of hand-writing the job above, ask eidos to generate it into the provider
with `--dynamic-release` (or `generation.dynamic_release.enabled: true`). Run it in
the provider repository, with the spec in the repository or at a URL:

```bash
eidos generate --spec ./api.yaml --output . --force --dynamic-release
```

Commit the spec, `generator.yaml` and the other files that the header of the
workflow lists. The workflow regenerates from `spec_path` (see below), or else
from the spec of this run. The generated `generator.yaml` also names that spec,
unless it is outside the output directory, or its URL has a user name or a query,
which may be credentials.

This emits `.github/workflows/regenerate-and-release.yml` alongside the static
`release.yml`. The two coexist with non-overlapping triggers:

- `release.yml` fires on a `v*` tag push and builds *committed* code.
- `regenerate-and-release.yml` is manually dispatched (`workflow_dispatch` with a
  `version` input): it regenerates the provider from the spec with
  `eidos generate --skip-build` inside the CI image, builds, tests, commits the
  generated files that exist to a tag, and runs GoReleaser.

Because the tag is created with the default `GITHUB_TOKEN`, it does not re-trigger
`release.yml`, so the workflows never double-fire. Only the tag has the
regenerated code, keeping the default branch to just the spec, `generator.yaml`
and the committed build scaffolding. Configure the image and spec path:

```yaml
generation:
  dynamic_release:
    enabled: true
    image: ghcr.io/signalbreak-labs/eidos:vX.Y.Z
    spec_path: spec.yaml
```

The workflow is opt-in and off by default, so generation output (and golden
snapshots) are unchanged unless you turn it on.

## Examples

### Generate a starter config

```bash
eidos generate-config --spec ./mycloud.yaml --provider-name mycloud --output mycloud-generator.yaml
```

### Preview generation

```bash
eidos generate --spec ./mycloud.yaml --config ./mycloud-generator.yaml --dry-run
```

### Include Terraform test files

```bash
eidos generate --spec ./mycloud.yaml --config ./mycloud-generator.yaml --generate-terraform-tests --dry-run
```

### Run the validation API

```bash
# Terminal 1
eidos api --port 8080

# Terminal 2
curl -s -X POST http://127.0.0.1:8080/api/v1/validate \
  -H 'Content-Type: application/json' \
  -d @mycloud.json | jq .
```

### Use the MCP server

```bash
eidos mcp
```

Connect with any MCP host and invoke `eidos_generate_config` with a `spec`
argument.

## How operations become constructs

Eidos sorts every operation in this order. What `generator.yaml` asks for comes
first, then the `x-terraform-*` extensions in the spec, then these rules:

1. **Managed resources.** Operations are grouped by the shape of their paths:
   `/pets` and `/pets/{petId}` belong together. Names of parameters and response
   formats (`.json`, `.{format}`) do not matter. A group that can create, read and
   delete an object is a resource, whatever words its paths and operationIds
   contain.
   - The create is a `POST` on the collection, or else a `PUT` on the instance
     ([PUT-as-create](#put-as-create-upsert-inference)).
   - The update is a `PUT`, else a `PATCH`, else a `POST` on the instance that
     accepts properties of the object (with an `Info`). A `PATCH` next to a `PUT`
     is not used, with a `Warning`. Without an update, every change replaces the
     object.
   - If several paths extend the collection, the shortest one that can be read
     and deleted is the instance. One path with `GET`, `PUT` and `DELETE` that is
     not a collection is a resource too. If only the `DELETE` is missing, an
     `Info` says so.
   - If the schema is a `oneOf` of named objects, there is one resource for each
     of them by default (see [`polymorphism`](#polymorphism)).
2. **Functions.** A `GET` whose last path segment is `search`, `compute`,
   `calculate`, `convert`, `lookup` or `query`. An `Info` says so, because a
   function cannot call the API (see [Current
   limitations](#current-limitations)).
3. **Data sources.** Every other `GET`. A `GET` on a collection that also has an
   instance to read is a **list resource** too, but only if there is a managed
   resource for the instances.
4. **Ephemeral resources.** Terraform sends the request that opens an ephemeral
   resource in every plan and apply, so a word in a path is not enough. A `POST`
   is only an ephemeral resource if all of this is true, and an `Info` says so:
   - A path segment with no parameter after it ends in the word credential,
     token, session, lease or ticket (or its plural).
   - The response has a secret or an expiry, or there is an operation that renews
     or closes the object (`POST …/renew`, `DELETE …/close` or
     `DELETE …/revoke`).
   - No operation reads the object back.
5. **Actions.** Every other `POST`, `PUT`, `PATCH` and `DELETE`.

`HEAD`, `OPTIONS` and `TRACE` operations, webhooks, callbacks and links are
reported, and nothing is generated for them.

**Attributes.** A property that only responses have is computed. `readOnly`
properties are computed at every level and never sent, also if the spec lists
them as required. `writeOnly` properties of resources are write-only arguments.
Required properties and parameters of requests are required, and everything else
is optional and, if responses have it, computed. Attributes are sensitive if
their name says that they are secret (in any spelling, such as `apiKey` or
`client-secret`), if their format is `password`, or if the schema has
`x-terraform-sensitive: true`. `x-terraform-sensitive: false` says that the
value is not a secret, whatever its name or format says, so that plans show it.

**Names.** Constructs are named after the resource or the operationId, in
snake_case. An operation without one is named after its method and path, with a
parameter at the end (`GET /pets/{id}` is `get_pets_by_id`). So are the operations
of a path item that several paths refer to, except for the first path (with an
`Info`). The provider is named
after the spec's title, without a `terraform-provider-` prefix. Names that
Terraform reserves, such as `count`, get an underscore (`count_`).

**Import.** A resource can be imported by the attributes that its read needs, also
if the server assigns them. Several are separated by colons, for example
`{project_id}:{user_id}`. `import_format` sets another format. With
`allow_computed_import: false`, identifiers that the server assigns cannot be used.

## How generated resources behave

- **Apply**: values that are known in the plan stay as planned, at any depth, whatever the API returns, because Terraform rejects any other result. Unknown values come from the response, then from the prior state, and are null if neither has them. The next refresh shows a difference.
- **Failures after a create or update**: any 2xx status means that the API accepted the request. From then on the state is saved, even if the response cannot be used. After a create, the error taints the resource, so the next apply replaces the object instead of creating a second one. If the response does not identify the new object (an identifier can also come from the `Location` header), the resource stays in the state, and all its requests fail until you run `terraform state rm` and import the object.
- **Refresh**: a property that is missing from the response keeps its value, unless it has been removed from the object. Eidos concludes that only if all of these are true:
  - The spec declares the property in the read response.
  - The response is complete: it has the identifying properties and all properties that the spec requires in it, and it is not empty. Nested objects need their own required properties.
  - The attribute is neither required nor sensitive. APIs often hide secrets.
  - The current value is not empty (`false`, `0`, `""` or an empty collection). Many APIs leave out such values although they are set.

  Child resources with `read_collection_path` never clear a missing property. A resource that is read from a list needs its identifier: if it is null, the read is an error.
- **Requests**: a body has only what that operation's request schema accepts: no `readOnly` properties, and nothing that only supplies parameters. Null values are left out, except inside free-form values. Updates and deletes go to the object in the state. If an attribute in the path or for a required parameter has no value, no request is sent. So a `404` for a delete always means that the object is gone.
- **Replacement**: changing an attribute that addresses the object replaces it. If the API can also set an attribute that forces replacement, only a change in the configuration counts. A resource that the API cannot update is replaced by every change except one of its `timeouts`.
- **Write-only arguments**: a `writeOnly` property, or one in `write_only_attributes`, becomes `<name>_wo`. It needs Terraform 1.11. It is sent with every create and update, and is never in the plan or the state. Change `<name>_wo_version` to send a new value. This replaces the object if its update does not accept the property, or if the property is in `force_new` or has `x-terraform-force-new: true`. Where Terraform allows no write-only argument (in an object that the API also returns, in a set, or for something that identifies the object, supplies a parameter or is sent by the delete), it is a sensitive argument that is stored in the state, and eidos warns about it. Entries of `write_only_attributes` in such an object make the object configurable instead, with an `Info`. Other constructs have no write-only arguments: there, `writeOnly` makes an attribute sensitive if Terraform allows that.
- **Other inputs**: cookie parameters are attributes. Object query parameters with `style: deepObject`, or with `form` and `explode: true`, are maps of strings. Both are also true for data sources and list resources. `matrix` and `label` path parameters of resources have their prefix. A JSON body of a `DELETE` is sent, and properties that only it has are attributes, whose values come from the state. If operations declare a parameter with different types, its attribute is a string, with a warning. Other arrays and objects in parameters have to be written as text (warning), and other delete bodies are not sent (warning).

## Current limitations

- Relative file `$ref` values are resolved only when the entry spec is a local CLI or MCP file input. Nested refs are relative to the file containing them and may cross JSON/YAML documents. Inline/API bodies and remotely fetched entry specs have no trusted local base, and HTTP(S) or absolute `$ref` targets are never fetched; these cases emit error diagnostics, if something that is generated needs the reference. Local resolution is capped at 100 documents and 50 MiB total.
- A spec may only reference regular files in the **directory tree of the entry spec**. Symlinks are resolved before this is checked, and a path that leads outside (`../shared/pet.yaml`, or a symlink out of the tree) is rejected with a `Forbidden $ref path` error and never read: a spec may come from anywhere, so it must not be able to copy other files of your machine into the generated provider. If your entry spec sits next to its shared files instead of above them, either move it to their common parent directory, bundle the spec into one file, or set the `EIDOS_REF_ROOT` environment variable to a directory that contains both, for example `EIDOS_REF_ROOT=. eidos generate --spec api/openapi.yaml ...`. Every local spec the process loads from inside that directory may then read any file below it, so name the smallest directory that works. A spec outside `EIDOS_REF_ROOT` stays confined to its own directory. The variable can only be set in the environment of the `eidos` process, never by a spec or `generator.yaml`, and it has no effect on specs that are supplied inline (HTTP API, MCP) or fetched from a URL: those can never reference files.
- A `$ref` is resolved by its whole JSON Pointer, percent-decoded, so it may point at any object of the right kind (`#/components/schemas/Owner/properties/address`, `#/paths/~1pets/get/responses/200`, a 3.1 `$defs` entry). Plain-name fragments (`#pet`, 3.1 `$anchor`) are not supported and are reported. A `$ref` that points to the wrong kind of object, or is written where OpenAPI does not allow one (in place of a whole `content` or `properties` map, for example), is an error. A path item may combine a `$ref` with its own fields; an operation declared on both sides is taken from next to the `$ref`, with a warning. An empty `$ref` is an error, too. So are a parameter with an unknown location (`in`) and a Swagger 2.0 operation with two body parameters.
- Array query parameters are sent the way the spec declares: repeated (`form` with `explode: true`, the OpenAPI 3.x default, and 2.0 `multi`), or joined into one value with a comma (`explode: false`, and 2.0 `csv`, which is also the 2.0 default), a space, a pipe or a tab. A style that does not define how arrays are written, such as `deepObject`, is reported and sent as repeated values.
- In OpenAPI 3.1, keywords next to a schema's `$ref` apply together with the referenced schema (`readOnly`, `writeOnly`, descriptions, bounds, extra `properties`, ...). A pair with no common form, such as two different patterns, keeps the referenced schema's value and is reported. OpenAPI 2.0 and 3.0 ignore keywords next to a `$ref`. Eidos reports the ones that would have changed the provider (a `description` there still documents an attribute whose schema has none).
- Generated resource CRUD methods are wired to the generated API client when the resource has a complete create/read/delete operation mapping (and an update mapping for `Update`); the provider `Configure` method constructs the client and the `endpoint` provider attribute overrides the API base URL (and is required when the spec has no usable one). Resources with incomplete mappings emit clear runtime diagnostics instead.
- Data sources, actions, ephemeral resources and list resources are wired when their request can be sent: each required parameter has an attribute of a suitable type, and a request body is JSON (actions and ephemeral resources only). The body only has attributes that are not parameters. Any 2xx status is a success. A response that is not an object with known properties, such as a string, is the value of one attribute (`result`). An empty response is an error for data sources and ephemeral resources. Otherwise the construct is generated, but using it only returns an error. A generation-time `Warning` gives the reason.
- Provider-defined functions never call the API. Terraform requires functions to be pure: the same arguments must give the same result, without access to the network or the provider configuration. Generated functions return an error that says so until you write their `Run` method, and a generation-time `Warning` names each of them. To use such an operation, make it a data source.
- Ephemeral resources: `Renew` and `Close` take their values from the attributes of the configuration and the result, also for a JSON request body. A `Renew` or `Close` that cannot be sent is not implemented, and a `Warning` gives the reason. A closed resource that is already gone (404 or 410) is not an error. Terraform only renews an ephemeral resource if the provider says when. The provider takes that from the response: a number of seconds named `expires_in`, `expires_in_seconds`, `lease_duration`, `lease_duration_seconds`, `ttl`, `ttl_seconds` or `lifetime_seconds` (unless its description only names another unit), or a time (RFC 3339, or Unix seconds or milliseconds) named `expires_at`, `expire_at`, `expires_on`, `expires`, `expiry`, `expiration`, `valid_until`, `not_after`, or `expiry`, `expire` or `expiration` followed by `_time` or (except `expire`) `_date`. It renews 5 minutes before the expiry, or after half of the time if that is less than 10 minutes, and not at all if there are less than 10 seconds. If there is no such value, a `Warning` says that it is never renewed. The result keeps configured values that the API returns differently, because Terraform rejects other values.
- List resources request each page when Terraform needs its items, and stop at the limit. Identity attributes that are in the path of the list come from the arguments. Nothing is generated for a list operation without a managed resource, since Terraform requires a list resource to have the type name of a managed resource; a `Warning` names the operation. Its data source is generated as usual.
- Action `ModifyPlan` and `ValidateConfig` are only generated when `generator.yaml` declares `modify_plan_operation` or `validate_config_operation` and the request can be sent. They send no body. They do nothing while the provider is not configured, as in `terraform validate`, or while a value they need is unknown.
- Parser type-mismatch diagnostics are emitted for OpenAPI 3.0.x/3.1.x and for Swagger 2.0 scalar fields at every depth; any-value fields (default/example/const) are preserved without warning. A number or boolean where a string is expected (`version: 1.10`, or a member of a string schema's `enum`) is read as its source text. A numeric constraint with any other value, including a quoted number, `.inf`, or a size such as `maxLength` that is not a non-negative integer, is ignored with a warning.
- YAML specs are read as YAML 1.2, plus the merge key (`<<`). `yes`, `no`, `on`, `off` and dates are strings, and `0x10` and `0o17` are integers. Invalid YAML is an error with its line and column, for example tabs as indentation, or text with a colon and a space that is not quoted (`title: a: b`). Mapping keys must be scalars, a file must contain a single document, and YAML tags other than `!!str`, `!!int`, `!!float`, `!!bool`, `!!null`, `!!map`, `!!seq` and `!!timestamp` (read as a string) are errors. A document that starts with `{` or `[` and is declared to be JSON, by its Content-Type or its `.json` extension, must be strictly valid JSON. Files must be encoded as UTF-8.
- Reading a spec may use about 256 MiB of memory, which is far more than any known real-world spec needs. Set the environment variable `EIDOS_SPEC_MAX_MEMORY_MIB` to change that limit for all commands, including the API and MCP servers; `0` removes it. Nesting in a spec is limited to 1000 levels, and YAML aliases to 10000 uses and 64 MiB of copied nodes; these limits are fixed.
- `uniqueItems: true` is honored with Terraform Set attributes/blocks for managed resources, data sources (array responses), ephemerals, and actions. The one exception is list resources: the experimental Terraform `list/schema` package has no Set types, so a list endpoint whose response array declares `uniqueItems: true` is downgraded to a List and surfaced with a `diagnostics.Warning` at transform time (the downgrade is not silent).
- JSON Schema constraints (enum, const, `not` with either of them, minLength/maxLength in characters, pattern, all numeric bounds, multipleOf, minItems/maxItems, the same constraints of collection elements except booleans, minProperties/maxProperties and propertyNames of maps, patternProperties of closed maps, and dependentRequired) are enforced by validators on managed-resource attributes, and, where they apply, on provider-config attributes (see `PROJECT_DESIGN.md` §5.4). A declared bound of `0` is preserved (`minimum: 0` forbids negative values). A constraint that cannot be enforced is left out with a `Warning` that names its place: contradictory limits, a `pattern` that Go regular expressions do not support (such as a lookahead), an invalid `multipleOf`, or enum members of another type. Keywords that are never enforced (`if`/`then`/`else`, `dependentSchemas`, `prefixItems`, ...) get one `Warning` each.
- Properties or parameters that correspond to the same attribute name all keep an attribute: the one that is spelled like it (`foo_bar`) gets the name, and the others (`fooBar`) are numbered (`foo_bar_2`), with a `Warning`. Names that only differ by an underscore before a digit (`foo2` and `foo_2`) are numbered, too. Letters that Terraform does not allow in names are written without diacritics (`größe` → `grosse`) or as code points (`名` → `u21517`, `$` → `u36`). If a request and a response, or a parameter and a response property, have different types under one name, the attribute is for the input, and a computed attribute with the suffix `_response` has the value of the response (except for the identifier of a resource, which has the type of the response).
- An object with `properties` and a typed `additionalProperties` manages only its fixed properties. A schema with several types, an array without `items`, and a collection with elements of any type become dynamic attributes. All of these are reported.
- `x-terraform-sensitive: true` makes an attribute `Sensitive`. Terraform hides the value, but still stores it in the state; use `write_only_attributes` to avoid that. `x-terraform-sensitive: false` keeps an attribute whose name or format looks secret, such as `secretUris`, from being `Sensitive`. `deprecated: true` deprecates the attribute or, on the schema of a resource, the resource.
- A resource whose API has a property `timeouts` has no `timeouts` block. Timeouts in `generator.yaml` still apply, but cannot be changed in a configuration.
- Placeholder values in generated configuration text (docs examples, acceptance-test configs, `.tftest.hcl` modules) are only used if the validators generated from the same schema would accept them. That includes strings built from a `pattern`, and enough (in sets: different) elements for `minItems` and `minProperties`. If no value is found, for example for contradictory constraints, or if more than 100 elements are needed, the placeholder does not satisfy them and must be substituted by hand. Data sources, actions, ephemeral resources, list resources, and functions carry the constraints in the IR but do not yet emit validators; wiring them is follow-up work (see `PROJECT_DESIGN.md` §23.2).
- Auth interceptors are generated for API key, HTTP basic/bearer, OAuth2 `client_credentials` and `password` grants, OAuth2 `authorization_code` (refresh-only — the initial code exchange is interactive and must happen out-of-band; the practitioner supplies a `refresh_token` and the provider refreshes it, handling rotation), and OpenID Connect (discovery, or an `oidc_token_url` override, then a client-credentials token fetch). The OAuth2 `implicit` flow has no interceptor (interactive redirect; deprecated in OAuth 2.1) and warns at runtime when configured. A spec that declares more than one HTTP bearer scheme qualifies each scheme's provider attribute with the scheme name (`account_token`, `agent_token`, …) so distinct tokens can be set per scheme; a single bearer scheme keeps the canonical `bearer_token`.
- Wired create/update request bodies are encoded per the operation's selected media type (`transformer.RequestBodyKind`): JSON is the default (including JSON dialects ending in `+json`); primitive `in: formData` parameters are sent as `application/x-www-form-urlencoded`; a binary `formData` parameter (`type: string, format: binary`, including Swagger 2.0 `type: file`) selects `multipart/form-data` and is uploaded from the model field's file path; and `application/xml`/`text/xml` bodies are encoded with a best-effort element-per-field `mapToXML` (custom `xml` keyword names/attributes are out of scope). A media type the generator cannot encode (e.g. `application/octet-stream`) is surfaced with a fail-loud `Warning` and kept scaffolded. Swagger 2.0 `formData` parameters wire end to end: the v2 parser's request-body form schema is decomposed back into per-field parameters (`swagger-formdata` reference spec exercises both form-urlencoded and multipart).
- Polymorphism: top-level `oneOf`/`anyOf` reach the IR as unions (the `dynamic_union` strategy renders a discriminated union as a `SingleNestedAttribute` with a `DiscriminatorValidator`; `split_resources` replaces a top-level polymorphic resource with one resource per variant). Nested `oneOf`/`anyOf` (inside properties or collection elements) render as a typed object with one optional attribute per alternative — named for the alternative's `$ref`, or its kind (`string`, `integer`, `number`, `boolean`, `list`, `map`, `object`) — and a validator that requires exactly one to be set, also for each element of a collection. An alternative that is only `null` makes the value nullable instead, and a single remaining alternative is the value itself. Alternatives next to `properties` are merged into one object, or, if they only restrict it (`oneOf: [{required: [a]}, {required: [b]}]`), are not enforced; both are reported. For `items: [{ match: oneOf[string, MatchRule] }]` you write `match = { string = "x" }` or `match = { match_rule = { field = "f" } }`, and the API receives `"x"` or `{"field": "f"}`. This works inside lists, where a Dynamic attribute is not allowed. A response keeps the alternative that was configured if it can hold the value. Otherwise, for example after an import, the alternative that fits best is chosen. A discriminated union whose variants merge still renders as one object checked by `DiscriminatorValidator`. The OpenAPI `discriminator` is only a validator: create/update bodies use generic JSON↔model conversion and do not switch on the discriminator property when encoding/decoding a variant, so a discriminated union round-trip is generic JSON, not variant-aware. Its attribute only accepts the values of the `mapping`, including those of alternatives that the mapping does not list (their own `const` or `enum`, or else the schema name). Without a mapping, every value is accepted. If the alternatives cannot be merged, a `Warning` names the conflicting attribute.
- Path-level and operation-level `servers` are not supported: all requests use one base URL, and a generation-time `Warning` (`Operation server override not honored`) names each affected operation. Server variables take their defaults; they are not provider arguments.
- A provider cannot save a refresh token. If the server replaces the token with every use, the configured one only works once; the description of the argument says so. `refreshUrl` is not used: tokens are refreshed at the `tokenUrl`.
- Actions have no result surface: terraform-plugin-framework v1.19.0's `action.InvokeResponse` exposes only `Diagnostics` and `SendProgress` (no `Result` field), and `action/schema` attributes cannot be `Computed`, so a generated action that returns a value (e.g. an auth `register` action's token) reports success/failure but does not decode the response body. This is an upstream framework limitation, not a generator gap; no broken code is emitted.
- Secret-named attributes in action and list-resource schemas cannot be marked `Sensitive` (the framework's `action/schema` rejects it and the experimental `list/schema` has no Sensitive support), so their values surface in plain text. Eidos emits a fail-loud Warning per attribute at generation time and renders a practitioner-facing warning on the affected doc page naming the attributes. Managed resources, data sources, ephemeral resources, and the provider config do mark such attributes `Sensitive`.
- A resource whose read takes no path parameters and no required query/header parameters (a singleton, e.g. `GET /copilot/config`) is importable with any identifier: the import stores the raw ID in the identity attribute and the refresh that follows repopulates state from the response. The generation output notes this via an Info diagnostic.
- Security schemes of type `mutualTLS` and HTTP schemes other than `basic` and `bearer` (such as `digest`) are not supported. If a request of the provider has no other way to authenticate, that is an error; its operation can be excluded with `skip_operations`. Otherwise the scheme, and the alternatives that need it, are left out with a `Warning`.
- An override of any kind decides what is generated from the operation it names, also against inference. If an *inferred* resource uses the operation too, both are generated and an `Info` says so; `skip: true` drops the resource. If `resource_overrides` assigns the operation to a resource (`create_operation`, …), an override of another kind for it is skipped with a `Warning`. An override that matches nothing never creates a construct: it is reported, with the closest match. The exception is an `ephemeral_resource_overrides` entry whose `open_mapping` is an operation of the spec.
- ETag conditional requests cover managed resources only, and only the `If-Match` / `If-None-Match` headers: `If-Unmodified-Since` / `If-Modified-Since` (date-based preconditions) stay ordinary header attributes. Delete does not re-read the object after a `412`, so a delete of an object already removed outside Terraform with `-refresh=false` fails with the `412` diagnostic (a refresh drops it from state). See [ETag conditional requests](#etag-conditional-requests).
- Terraform State Stores (experimental in Terraform 1.15+) are not generated; eidos tracks the feature and waits for GA.
- The mock server of the generated acceptance tests is a deterministic stand-in for one resource with one object. It checks the method, path, credentials, required parameters and `If-Match` of requests, but not their bodies.
- Entities whose create path differs from their read/delete path (e.g. MyCloud dashboards: create on `POST /dashboards/db`, read/delete on `/dashboards/uid/{uid}`) are not inferred as managed resources. They are reachable via an explicit `resource_overrides` entry with `generate_resource: true` plus `create_operation`/`read_operation`/`update_operation`/`delete_operation` (see [§`resource_overrides`](#resource_overrides)). A unique primitive identity nested one response-object level deep (e.g. `dashboard.uid` or `metadata.name`) is promoted automatically for path substitution while unrelated wrapper fields remain nested.
- `eidos_suggest_resources` groups the unfiltered operations of the spec, so it may propose an operation that `skip_operations` or `include_operations` exclude. Generating with that override reports that the operation cannot be used, and does not create the resource. It also parses the spec twice, which takes time for very large specs.
- `eidos_generate` `verify` runs `go mod tidy` + `go build ./...` in `output` with a 5-minute timeout. It needs the Go toolchain on `PATH` and network access to resolve provider dependencies (terraform-plugin-framework et al.); without them, `verify_ok` is false with the build error in `diagnostics`.

- Errors in the spec that do not affect the provider are warnings (see [`skip_operations`](#skip_operations--include_operations)). So are some omissions that have only one safe meaning: a response without a `description`, an operation without `responses` (which OpenAPI 3.1 allows), a path parameter without `required: true`, an empty path item or component section, and a list of types (`type: [string, "null"]`) before OpenAPI 3.1. A Swagger 2.0 spec with a `host` but no `schemes` uses `https`.

See [`PROJECT_DESIGN.md`](PROJECT_DESIGN.md#11-implementation-status) for an overview of what is implemented, and
[`PROJECT_DESIGN.md`](PROJECT_DESIGN.md#23-remaining-gaps--accepted-limitations) §23 for the register of everything that is not supported.

## Environment variables

Eidos reads these variables, in addition to those that you name for credentials
of the spec (`--spec-*-env`) and the usual proxy variables. Specs and
`generator.yaml` cannot set them.

| Variable | Used by | Meaning |
|----------|---------|---------|
| `EIDOS_SPEC_ALLOW_HTTP` | CLI, MCP | `1` permits `http://` for specs and their OAuth2 token requests. Same as `--spec-allow-http`. |
| `EIDOS_SPEC_ALLOW_PRIVATE` | CLI, MCP | `1` permits a spec URL or token URL whose host is not public. Redirects to such hosts are still refused. |
| `EIDOS_SPEC_MAX_BYTES` | CLI, MCP | Maximum size of the entry spec in bytes. Same as `--spec-max-bytes`, which takes precedence. The default is 100 MiB for local files in the CLI, and 10 MiB otherwise. |
| `EIDOS_SPEC_MAX_MEMORY_MIB` | CLI, API, MCP | Memory for reading a spec, in MiB. The default is 256; `0` removes the limit. |
| `EIDOS_REF_ROOT` | CLI, MCP | A directory in whose tree local specs may refer to files (see [Current limitations](#current-limitations)). By default, a spec may only refer to files in its own directory tree. |

## Troubleshooting

### Dry-run output path rejected

`--dry-run-output` must be a relative path inside the current working directory.
Absolute paths or paths pointing outside the working directory are rejected to
keep previews self-contained.

### generate-config refuses to overwrite

Pass `--force` to replace an existing `generator.yaml`.

### Names that are used twice fail generation

Operations that share an `operationId`, or whose `operationId`s are the same in
snake_case, can give two constructs of the same kind the same name. Eidos reports
that as an error with both operations. (It renames resources instead, with an
`Info`.) A shared `operationId` is also a warning of its own. In `generator.yaml`,
an override for it applies to the constructs of all its operations, and settings
such as `read_operation` cannot use it. Name such operations by their method and
path.

Resolve the collision by renaming one `operationId` in the spec, or by adding a
`generator.yaml` override that matches the colliding operation by its
`METHOD /path` and renames it:

```yaml
action_overrides:
  - operation: "PUT /system/snmp/throttle"
    name: redefine_system_snmp_throttle_config
datasource_overrides:
  - operation: "GET /licensing/module/all/flat"
    datasource_name: get_all_cluster_licenses_flat
```

### Spec path resolution

A local `--spec` path is resolved to an absolute path before use. If the spec
file does not exist, the command returns a clear file-read error. A relative
`spec.path` in `generator.yaml` is relative to that file; if nothing exists
there, it is tried relative to the working directory. Starter configs record the
path relative to themselves, unless you gave an absolute path to a spec that is
not below the config's directory. A
`file:///absolute/path` URL also works; one that names another host is an error.
Reading from standard input with `-` is not supported, but a path such as
`/dev/stdin` is. Local specs are limited to 100 MiB; change this with
`--spec-max-bytes` or `EIDOS_SPEC_MAX_BYTES`.

A `--spec` value of the form `https://...` (or `http://...` with
`--spec-allow-http`) is fetched over HTTP with the same hardening eidos applies
to untrusted network input:

- **Scheme allowlist** — https is required; `http` is an explicit opt-in via
  `--spec-allow-http`. Any other scheme is rejected.
- **SSRF guard** — the host must be, or resolve to, an ordinary public address.
  Private, loopback, link-local, unspecified (`0.0.0.0`, `::`), carrier-grade
  NAT, and other special-purpose addresses are refused, including ones embedded
  in IPv6 (NAT64). eidos connects only to the addresses it checked. Every
  redirect target is re-checked against the same rules. Set
  `EIDOS_SPEC_ALLOW_PRIVATE=1` to permit an initial private host for local
  development (redirect targets stay guarded).
- **Proxies** — `HTTPS_PROXY`, `HTTP_PROXY` and `NO_PROXY` are honored. The
  proxy itself may have a private address. It also resolves the spec host, so
  eidos checks the host only as far as local DNS allows and cannot control which
  address the proxy connects to.
- **Size/timeout bounds** — 30 seconds for the whole fetch (DNS, token request
  and download), and a 10 MiB response cap. `--spec-max-bytes` changes the cap.
- **No URL-embedded credentials** — `https://user:pass@host/...` is rejected;
  use the `--spec-auth-*` flags naming environment variables instead.
- **Credentials stay with their host** — a redirect to another scheme, host or
  port continues without them (an upgrade from `http` to `https` on the default
  ports keeps them).
- **The OAuth2 token request follows the same rules** — scheme, SSRF guard,
  timeout and size cap. It follows no redirects, and unset credential variables
  are an error.
- **Credentials are never logged** — errors never include header values.

Optional authentication reuses the provider's auth schemes, with credentials
read from environment variables at fetch time:

```bash
export VENDOR_SPEC_TOKEN=...            # bearer
export VENDOR_SPEC_USER=... VENDOR_SPEC_PASS=...   # basic
export VENDOR_SPEC_KEY=...              # apiKey + --spec-header-name
export VENDOR_SPEC_CLIENT_ID=... VENDOR_SPEC_CLIENT_SECRET=...   # oauth2

eidos generate --spec https://vendor.example/api/openapi.json \
  --spec-auth-scheme bearer --spec-token-env VENDOR_SPEC_TOKEN --dry-run
```

The same `spec.auth` section can be declared in `generator.yaml`; CLI flags
override it:

```yaml
spec:
  path: https://vendor.example/api/openapi.json
  auth:
    scheme: bearer
    token_env: VENDOR_SPEC_TOKEN
```

A URL-fetched spec is not pinned across runs: two invocations against the same
URL can produce different output if the remote document changes. For
reproducible generation, commit the downloaded copy or use a versioned spec URL.
