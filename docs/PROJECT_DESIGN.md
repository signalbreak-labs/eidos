# Eidos — OpenAPI to Terraform Provider Generator

## Table of Contents

1. [Project Overview](#1-project-overview)
   - 1.1 [Implementation Status](#11-implementation-status)
2. [Problem Statement & Motivation](#2-problem-statement--motivation)
3. [Design Principles](#3-design-principles)
4. [High-Level Architecture](#4-high-level-architecture)
5. [OpenAPI Specification Coverage](#5-openapi-specification-coverage)
   - 5.1 [Swagger / OpenAPI 2.0](#51-swagger--openapi-20)
   - 5.2 [OpenAPI 3.0.x](#52-openapi-30x)
   - 5.3 [OpenAPI 3.1.x](#53-openapi-31x)
   - 5.4 [Feature Mapping Matrix](#54-feature-mapping-matrix)
6. [Intermediate Representation (IR)](#6-intermediate-representation-ir)
   - 6.1 [IR Type System](#61-ir-type-system)
   - 6.2 [Provider IR](#62-provider-ir)
   - 6.3 [Resource IR](#63-resource-ir)
   - 6.4 [Data Source IR](#64-data-source-ir)
   - 6.5 [Action IR](#65-action-ir)
   - 6.6 [Ephemeral Resource IR](#66-ephemeral-resource-ir)
   - 6.7 [List Resource IR](#67-list-resource-ir)
   - 6.8 [Schema IR](#68-schema-ir)
   - 6.9 [Security IR](#69-security-ir)
   - 6.10 [Operation IR](#610-operation-ir)
   - 6.11 [Why an IR?](#611-why-an-ir)
7. [Component Design](#7-component-design)
   - 7.1 [CLI (`cmd/eidos/`)](#71-cli)
     - 7.1.1 [Dry-Run Mode](#711-dry-run-mode)
     - 7.1.2 [Feature Validation Endpoint](#712-feature-validation-endpoint)
     - 7.1.3 [MCP Server](#713-mcp-server)
     - 7.1.4 [Config File Generation from Detected Spec](#714-config-file-generation-from-detected-spec)
   - 7.2 [Parser (`pkg/parser/`)](#72-parser)
   - 7.3 [Pipeline (`pkg/pipeline/`)](#73-pipeline)
   - 7.4 [Transformer (`pkg/transformer/`)](#74-transformer)
   - 7.5 [Code Generator (`pkg/generator/`)](#75-code-generator)
   - 7.6 [Framework Integration (`pkg/generator/`)](#76-framework-integration)
   - 7.7 [Documentation Generator (`pkg/generator/`)](#77-documentation-generator)
   - 7.8 [HTTP Client Generator (`pkg/generator/`)](#78-http-client-generator)
   - 7.9 [Test Generator (`pkg/generator/`)](#79-test-generator)
   - 7.10 [Support Packages](#710-support-packages)
8. [Terraform Plugin Framework Integration](#8-terraform-plugin-framework-integration)
   - 8.1 [Schema Generation](#81-schema-generation)
   - 8.2 [CRUD Mapping](#82-crud-mapping)
   - 8.3 [Plan Modifiers & Validators](#83-plan-modifiers--validators)
   - 8.4 [State Upgraders](#84-state-upgraders)
   - 8.5 [Import Support](#85-import-support)
   - 8.6 [Provider-Defined Functions](#86-provider-defined-functions)
   - 8.7 [Actions (Invoke Actions)](#87-actions-invoke-actions)
   - 8.8 [Ephemeral Resources](#88-ephemeral-resources)
   - 8.9 [List Resources (tfquery)](#89-list-resources-tfquery)
   - 8.10 [Write-Only Arguments on Managed Resources](#810-write-only-arguments-on-managed-resources)
9. [Terraform Plugin Protocol Details](#9-terraform-plugin-protocol-details)
   - 9.1 [Protocol Version 6 (Primary)](#91-protocol-version-6-primary)
   - 9.2 [Protocol Version 5 (Not Supported)](#92-protocol-version-5-not-supported)
   - 9.3 [gRPC Server Lifecycle](#93-grpc-server-lifecycle)
   - 9.4 [DynamicValue Serialization](#94-dynamicvalue-serialization)
   - 9.5 [Dedicated OpenAPI Parser](#95-dedicated-openapi-parser)
10. [OpenAPI-to-Terraform Type Mapping](#10-openapi-to-terraform-type-mapping)
11. [Security Scheme Handling](#11-security-scheme-handling)
12. [Polymorphism & Complex Schemas](#12-polymorphism--complex-schemas)
   - 12.1 [allOf (Composition)](#121-allof-composition)
   - 12.2 [oneOf (Exclusive Union)](#122-oneof-exclusive-union)
   - 12.3 [anyOf (Inclusive Union)](#123-anyof-inclusive-union)
   - 12.4 [Circular References](#124-circular-references)
13. [Error Handling & Diagnostics](#13-error-handling--diagnostics)
14. [Configuration & Overrides System](#14-configuration--overrides-system)
15. [Output Directory Structure](#15-output-directory-structure)
16. [Technology Stack](#16-technology-stack)
17. [Provider Development Workflow](#17-provider-development-workflow)
   - 17.1 [Build & Install](#171-build--install)
   - 17.2 [Version Injection](#172-version-injection)
   - 17.3 [Local Development Overrides](#173-local-development-overrides)
   - 17.4 [Provider Logging](#174-provider-logging)
   - 17.5 [Debugging with Delve](#175-debugging-with-delve)
   - 17.6 [go generate Integration](#176-go-generate-integration)
   - 17.7 [Multi-Platform Builds](#177-multi-platform-builds)
   - 17.8 [Provider Source Address](#178-provider-source-address)
   - 17.9 [Terraform Lifecycle & Meta-Arguments](#179-terraform-lifecycle--meta-arguments)
18. [Testing Strategy](#18-testing-strategy)
   - 18.1 [Unit Tests](#181-unit-tests)
   - 18.2 [Acceptance Tests](#182-acceptance-tests)
   - 18.3 [Protocol Compliance Tests](#183-protocol-compliance-tests)
   - 18.4 [End-to-End Integration Tests](#184-end-to-end-integration-tests)
   - 18.5 [Test Infrastructure](#185-test-infrastructure)
   - 18.6 [terraform test Framework](#186-terraform-test-framework)
19. [Terraform Registry Publishing](#19-terraform-registry-publishing)
20. [Roadmap](#20-roadmap)
21. [Risks & Mitigations](#21-risks--mitigations)
22. [Glossary](#22-glossary)
23. [Remaining Gaps & Accepted Limitations](#23-remaining-gaps--accepted-limitations)

---

## 1. Project Overview

**Eidos** is a code-generation toolchain that ingests **OpenAPI 2.0 (Swagger)**, **OpenAPI 3.0.x**, and **OpenAPI 3.1.x** specification files and emits a complete **Terraform provider** — including all Go source code, an HTTP client, documentation, tests, and release tooling.

### Goals

- **Exhaustive spec coverage**: read every valid OpenAPI construct across all three major spec versions, map those that have a Terraform counterpart, and report the others (see [Section 5](#5-openapi-specification-coverage)).
- **Self-contained output**: the generated provider includes all Go source code (the Terraform Plugin Framework serves Protocol v6), a generated HTTP API client with auth middleware, registry-ready Markdown documentation, acceptance tests, CI/CD tooling, and support for the **full Terraform Plugin Framework surface** — Resources, Data Sources, Actions (invoke actions), Ephemeral Resources, List Resources (tfquery), and Provider-Defined Functions.
- **Minimal manual intervention**: users run a single CLI command and receive a provider ready for `go build`, `go test`, `goreleaser`, and the Terraform Registry.
- **Extensibility**: every generated decision can be overridden via a declarative configuration file; generated code is idiomatic Go that humans can read, extend, and maintain.
- **Idempotent generation**: running the generator twice with the same spec and config produces byte-identical output.

### Non-Goals

- Generating Terraform Cloud/Enterprise integration code.
- Generating provider SDKs in languages other than Go.
- Replacing hand-written providers where complex lifecycle management (e.g., create-or-update patterns, drift correction heuristics) is required beyond what the spec describes.
- Providing a runtime server that proxies Terraform calls to an API.

### 1.1 Implementation Status

Eidos is under active development. The architecture, intermediate representation, parser, transformer, and generator scaffolds are in place and the test suite is green. The following table distinguishes features that are currently usable from features that are defined in the design but not yet fully wired or functional.

| Capability | Status | Notes |
|------------|--------|-------|
| OpenAPI 2.0 / 3.0.x / 3.1 parsing | Implemented | All three versions are parsed. Scalar type-mismatch diagnostics are emitted for OpenAPI 3.0.x/3.1.x and for Swagger 2.0 scalar fields at every depth (response `$ref`/description, `collectionFormat`, `externalDocs` description/URL, `additionalProperties` boolean, and the schema string/bool keywords). Any-value fields (`default`/`example`/`const`) are preserved without warning, avoiding false positives on legitimate array/object values. A number or boolean where a string is expected (such as `version: 1.10`) is read as its source text. |
| `$ref` resolution (local) | Implemented | Same-document JSON Pointers and relative JSON/YAML file references resolve when the entry spec came from a local path. Nested refs are relative to their containing document, canonical-path cached, cycle-safe, confined to the entry spec's directory tree (or `EIDOS_REF_ROOT`), and bounded by document-count and byte limits. Remote/absolute refs and relative file refs from inline or remotely fetched entries fail loud. |
| Transformation into the IR | Implemented | Type mapping, CRUD inference, classification of the other operations, overrides, security mapping, pagination, and validators are functional. `pkg/pipeline` runs all steps for the CLI, the HTTP API and the MCP server. |
| `eidos generate --dry-run` | Implemented | Produces a file list and summary from the real parsed `ProviderIR`. |
| `eidos generate` (write mode) | Implemented | Writes generated files to `--output`, with overwrite guards controlled by `--force`. |
| `eidos generate-config` | Implemented | Emits a starter `generator.yaml` from a spec. |
| `eidos api` / `eidos mcp` | Implemented | Validation API and MCP server are functional; the MCP server advertises seven tools (`eidos_generate_config`, `eidos_inspect`, `eidos_generate`, `eidos_validate_schemas`, `eidos_override_preview`, `eidos_lookup`, `eidos_suggest_resources`); the API server uses `MaxHeaderBytes`, access logging, and panic recovery. |
| Generated provider file list | Implemented | The generator records and writes the full set of files a provider needs. |
| Generated resource CRUD bodies | Implemented | `Create`/`Read`/`Update`/`Delete` are wired to the generated API client when the resource has a complete create/read/delete operation mapping (update optional); the provider `Configure` method constructs the client and the `endpoint` provider attribute overrides the API base URL (it is required when the spec has no usable one). A resource without an update is replaced by a change. Resources with incomplete mappings keep honest runtime diagnostics, and a generation-time Warning gives the reason. Requests and responses are converted generically between models and JSON; path, query, header and cookie parameters are wired. `docs/usage.md` §How generated resources behave has the rules. Request bodies are encoded per the selected media type — JSON (default), `application/x-www-form-urlencoded` (primitive `formData`), `multipart/form-data` (binary `formData`, read from the model field's path), and `application/xml` (`mapToXML`, best-effort element-per-field) — via `transformer.RequestBodyKind`; unsupported media types stay honestly scaffolded. |
| ETag conditional requests | Implemented | Managed resources whose update/delete declares `If-Match` store the API's ETag (response header, else a body `etag`/`_etag`/`@odata.etag` property) in private state and send it back as `If-Match` (required headers fall back to `*`); delete sends it only when required unless `conditional_delete: always`; a create declaring `If-None-Match` sends `*`. 412/428 get dedicated diagnostics, `etag_tracking: false` is the escape hatch, and the conditional headers never become schema attributes. See `docs/usage.md` §ETag conditional requests. |
| Generated data source / action / ephemeral / list bodies | Implemented | Data sources are wired when their read can be sent. Ephemeral `Open` is wired, and `Renew`/`Close` are implemented when their requests can be sent (Open passes them the values they need as JSON in private state; `RenewAt` comes from the expiry in the response). Action `Invoke` is wired, and `ModifyPlan`/`ValidateConfig` wire when an explicit `modify_plan_operation`/`validate_config_operation` mapping is declared in `generator.yaml`. List resources wire when the list mapping resolves (identity from the list's arguments for parent path parameters, else from the item), requesting each page when Terraform needs its results. Provider-defined functions stay honestly scaffolded by design, because Terraform requires functions to be pure. Unresolvable mappings keep honest runtime diagnostics, and a generation-time Warning gives the reason. |
| Provider-defined functions | Signature only | Functions have to be pure, so generated bodies never call the API: they always return an error that explains this, and a generation-time Warning names each function. Its `Run` method has to be written by hand. |
| Write-only arguments | Implemented | `writeOnly: true` properties of resources and `write_only_attributes` become `<name>_wo` arguments with a version argument (Terraform 1.11+). Where Terraform allows no write-only argument, the attribute is `Sensitive` and a Warning says so. See §8.10. |
| Import | Implemented | Resources are importable by the attributes that address them, also if the server assigns them. See §8.5. |
| Construct include/exclude filtering | Implemented | `generator.yaml` `generation.*.include`/`exclude` patterns are applied to the provider IR before file generation. |
| Polymorphism | Implemented | `dynamic_union` renders a discriminated union as a `SingleNestedAttribute` merging variant fields plus the discriminator, with a `DiscriminatorValidator` (shared identical fields deduped), and other top-level unions as Dynamic. `split_resources` replaces a polymorphic managed resource with one resource per variant; it is the default for a `oneOf` of named objects. Other nested unions render as an object with one attribute per alternative (see §12). |
| `uniqueItems` → Set attributes | Implemented | `uniqueItems: true` is honored with `Set*` attributes/blocks for managed resources, data sources (array responses), ephemerals, and actions. The single remaining limitation is list resources: the experimental `list/schema` package has no Set types, so a list endpoint whose response array declares `uniqueItems: true` is downgraded to List and surfaced with a fail-loud `diagnostics.Warning` at transform time (the downgrade is not silent). |
| State upgrader generation | Implemented | State upgrades are generated for attribute renames and block-level changes (block renames, added/removed attributes and blocks). The upgrader of each version combines all later steps. Removed fields are left out of the prior schemas, whatever their type was; added fields start out as null. |
| HTTP trace logging in generated provider | Implemented | The generated provider schema carries `log_*` attributes (`log_file`, `log_capture_request_headers`, `log_capture_request_body`, `log_capture_response_headers`, `log_capture_response_body`, `log_max_body_bytes`); `Configure` builds a `client.LoggingConfig` from them — seeded with `generator.yaml` `logging` defaults baked via `ClientIR.Logging` — and appends `client.WithLogging` when a log file is configured, attaching the generated client's trace round-tripper. |
| Terraform Registry publishing artifacts | Implemented (scaffold) | Registry manifest, GoReleaser config, and release workflow are emitted. This project does **not** publish to the real Terraform Registry. |
| Live-API end-to-end validation | Validated | Generated providers from the reference Mycloud spec build, load their schemas, and pass a full connectivity/CRUD lifecycle against a local deterministic mock server (`testfixtures/live`, `TF_ACC=1`); no external system is involved. See §18.4. |

The limitations of these features are listed in [Section 23](#23-remaining-gaps--accepted-limitations) and in `docs/usage.md` §Current limitations.

---

## 2. Problem Statement & Motivation

Building a Terraform provider from scratch is a significant engineering effort. A typical provider requires:

1. **Schema definition** — mapping API types to Terraform attribute types.
2. **CRUD implementation** — Create, Read, Update, Delete, and Import for every resource.
3. **HTTP client** — authentication, retries, error handling, request/response marshalling.
4. **Terraform rules** — results that match the plan, state upgraders, plan modifiers, and import.
5. **Documentation** — index page, per-resource and per-data-source Markdown files with examples.
6. **Testing** — unit tests, acceptance tests against mock HTTP servers.
7. **Release** — `goreleaser` config, registry manifest, GPG signing.

For APIs that already publish OpenAPI specs, most of this work is mechanical and repetitive. Eidos automates it: the OpenAPI spec becomes the single source of truth, and the provider is generated from it deterministically.

### Comparison with Existing Tools

Other tools cover parts of this: some interpret an OpenAPI document while Terraform runs, HashiCorp's code generation tools turn specifications into schemas and scaffolding for a hand-written provider, and SDK generators produce API clients without a provider. Eidos generates the complete provider from OpenAPI 2.0, 3.0 and 3.1: schemas, request code, API client, documentation, tests and release files, for Protocol v6.

---

## 3. Design Principles

1. **Spec completeness over convenience**: every OpenAPI feature with a counterpart in Terraform has a deterministic mapping, even if the mapping is verbose or requires generated validators. This includes non-CRUD operations mapped to Actions, credential endpoints mapped to Ephemeral Resources, and collection endpoints mapped to List Resources.
2. **Layered generation**: separate parsing, normalization, IR transformation, and emission phases so that each layer can be tested independently.
3. **Framework for the protocol, generated code for the API**: the Terraform Plugin Framework speaks the plugin protocol. Everything that talks to the API is generated into the provider and can be read there: the client, the conversions and the request code.
4. **Idempotent builds**: identical inputs (spec + config) produce identical outputs; no timestamps, random IDs, or nondeterministic ordering in generated code.
5. **Extensible mappings**: users can override naming, type coercion, computed fields, and CRUD behavior via a declarative `generator.yaml`. Users can also explicitly promote operations to Actions, Ephemeral Resources, or List Resources.
6. **Spec-version parity**: OpenAPI 2.0, 3.0, and 3.1 are normalized into a single IR; the generator never needs to know which version the original spec was.
7. **Human-readable output**: generated Go code follows the conventions of `terraform-plugin-framework`, uses idiomatic naming, and includes comments derived from spec descriptions.
8. **Fail loud, never silently**: unsupported or ambiguous OpenAPI constructs produce warnings or errors — never silently dropped.
9. **Full Terraform surface**: Eidos targets every Terraform Plugin Framework construct it generates — Resources, Data Sources, Actions, Ephemeral Resources, List Resources, and Provider-Defined Functions — not just CRUD resources. Experimental constructs it does not generate (e.g. Terraform State Stores, §23.2) are tracked as limitations rather than targets.

---

## 4. High-Level Architecture

```text
┌──────────────────┐   ┌──────────────────┐   ┌──────────────────┐
│  CLI             │   │  HTTP API        │   │  MCP server      │
│  cmd/eidos/      │   │  pkg/api/        │   │  pkg/mcp/        │
└────────┬─────────┘   └────────┬─────────┘   └────────┬─────────┘
         └──────────────────────┼──────────────────────┘
                                │ spec, generator.yaml (pkg/specsource, pkg/config)
┌───────────────────────────────▼────────────────────────────────┐
│  Pipeline (pkg/pipeline/)                                      │
│                                                                │
│   Parser (pkg/parser/)            2.0 / 3.0 / 3.1 → one model, │
│        │                          $ref resolution, validation  │
│        ▼                                                       │
│   Operation filters, CRUD groups, classification of the rest   │
│        │                                                       │
│        ▼                                                       │
│   Transformer (pkg/transformer/)  schemas, polymorphism,       │
│        │                          IDs, security, pagination    │
│        ▼                                                       │
│   Overrides, checks of the whole provider                      │
└───────────────────────────────┬────────────────────────────────┘
                                │ ProviderIR (pkg/ir/)
┌───────────────────────────────▼────────────────────────────────┐
│  Generator (pkg/generator/)                                    │
│   Go files (astgen): provider, resources, data sources,        │
│     actions, ephemeral and list resources, functions,          │
│     API client, tests                                          │
│   Text files: documentation, examples, go.mod, release files   │
└───────────────────────────────┬────────────────────────────────┘
                                │ Harness
                  files on disk, or a dry-run summary
```

`pkg/pipeline` is the only place that puts the stages together, so all entry points give the same result. `pkg/api` is only the HTTP endpoint on top of it: `api.ValidateSpec` adds the report (`detected`, `ir_preview`, `suggested_config`) to the result of the pipeline. `pkg/mcp` has the MCP tools, most of which use that function too. `pkg/diagnostics` carries errors, warnings and notes with their source locations through all stages.

---

## 5. OpenAPI Specification Coverage

### 5.1 Swagger / OpenAPI 2.0

OpenAPI 2.0 (Swagger) introduces the foundational concepts that Eidos must handle:

| Feature | Description | Terraform Mapping |
|---------|-------------|-------------------|
| `swagger` | Version identifier (`"2.0"`) | Version detection in parser |
| `host`, `basePath`, `schemes` | Server URL composition | Default API base URL (`https` if there are no schemes), overridable via the `endpoint` provider attribute |
| `paths` + Operations | HTTP endpoints | Resource/Data Source CRUD methods |
| `definitions` | Reusable schemas | `SchemaIR` → nested attributes/blocks |
| `parameters` (path, query, header, body, formData) | Input parameters | Resource arguments, data source arguments |
| `responses` | Output schemas | Resource attributes (computed) |
| `securityDefinitions` | Auth schemes | Provider auth config attributes |
| `security` | Per-operation security | Applied to generated client requests |
| `tags` | Grouping metadata | The first tag of an operation is the `subcategory` of its documentation page |
| `externalDocs` | External URLs | "See also" links on the pages of the provider and of the operation's construct (http and https URLs only) |
| `produces` / `consumes` | Content types | Client `Accept` / `Content-Type` headers |
| `x-*` extensions | Vendor extensions | Ignored, except for the ones listed in `docs/usage.md` |
| Collection formats (`csv`, `ssv`, `tsv`, `pipes`, `multi`) | Array parameter serialization | Query parameter encoding in client |
| `$ref` (JSON Pointer) | References within the document, and to files next to it | Resolved and inlined |

### 5.2 OpenAPI 3.0.x

OpenAPI 3.0 introduced significant structural changes over 2.0:

| Feature | Description | Terraform Mapping |
|---------|-------------|-------------------|
| `openapi: "3.0.x"` | Version identifier | Version detection in parser |
| `servers` / `serverVariables` | Replaces `host` + `basePath` + `schemes` | Default API base URL with variable substitution, overridable via the `endpoint` provider attribute |
| `components` | Replaces top-level `definitions`, `parameters`, `responses`, `securitySchemes` | Unified component resolution |
| `paths` + `operationId` | Uniquely identifies operations | Resource/data source name inference |
| `requestBody` + `content` + `schema` | Replaces `body` / `formData` parameters | Resource Create/Update argument schemas |
| `callbacks` | Out-of-band requests the API may make | Reported; not mapped to a Terraform construct |
| `links` | Response-linked operations | Reported; not mapped to a Terraform construct |
| `components/securitySchemes` | Replaces `securityDefinitions` | Provider auth config; adds `http` (Basic/Bearer), `oauth2` flows, `openIdConnect` |
| `nullable: true` | Explicit nullability | No effect of its own: null is the value of every attribute that is not set. A null member of a union or enum is dropped |
| `readOnly: true` / `writeOnly: true` | Field directionality | `readOnly` properties are `Computed` at every level and never sent; `writeOnly` properties of resources become write-only `<name>_wo` arguments |
| `deprecated: true` | Deprecation markers | Attribute deprecation messages |
| `oneOf` / `anyOf` / `allOf` | Schema composition | See [Section 12](#12-polymorphism--complex-schemas) |
| `discriminator` | Polymorphic type switching | See [Section 12](#12-polymorphism--complex-schemas) |

### 5.3 OpenAPI 3.1.x

OpenAPI 3.1 aligns with JSON Schema Draft 2020-12 and introduces:

| Feature | Description | Terraform Mapping |
|---------|-------------|-------------------|
| `jsonSchemaDialect` | Default `$schema` for Schema Objects | Validated but not directly mapped |
| `type` arrays (e.g., `["string", "null"]`) | Union types at the schema level | `null` is dropped. Several other types become a dynamic attribute, with a Warning |
| Noncanonical `type` spellings (`String`, `BOOLEAN`, `long`) | Capitalization variants and the informal 64-bit integer alias, common in vendor specs | Normalized to the canonical primitive (`string`, `boolean`, `integer`) at parse time, surfaced as an Info diagnostic instead of an unsupported-type Warning; unrecognized spellings still warn and degrade to Dynamic |
| `prefixItems` | Ordered tuple validation | Reported; not enforced |
| `contentMediaType` / `contentEncoding` | Binary data description | Parsed but not mapped; no format validators are emitted |
| `$id` and `$ref` in Schema Objects | JSON Schema Draft 2020-12 reference resolution | `$ref` is dereferenced; `$id` is not used for base-URI resolution |
| `webhooks` | Incoming webhook descriptions | Reported; not mapped to a Terraform construct |
| `pathItems` in components | Reusable path items | Resolved where a path references them; never mapped on their own |
| `not` / `const` / `if`-`then`-`else` | JSON Schema 2020-12 keywords | See [Section 5.4 Feature Mapping Matrix](#54-feature-mapping-matrix) |
| `dependentRequired` / `dependentSchemas` | Conditional constraints | See [Section 5.4 Feature Mapping Matrix](#54-feature-mapping-matrix) |
| `patternProperties` / `propertyNames` | Pattern-based property constraints | See [Section 5.4 Feature Mapping Matrix](#54-feature-mapping-matrix) |
| `minProperties` / `maxProperties` | Object property count limits | See [Section 5.4 Feature Mapping Matrix](#54-feature-mapping-matrix) |
| `exclusiveMinimum` / `exclusiveMaximum` | Strict numeric bounds (changed from boolean to number in 3.1) | See [Section 5.4 Feature Mapping Matrix](#54-feature-mapping-matrix) |
| `multipleOf` | Numeric multiple constraint | See [Section 5.4 Feature Mapping Matrix](#54-feature-mapping-matrix) |
| `unevaluatedProperties` | Controls unevaluated properties | See [Section 5.4 Feature Mapping Matrix](#54-feature-mapping-matrix) |

### 5.4 Feature Mapping Matrix

The following matrix maps every major OpenAPI construct to its Terraform provider equivalent:

| OpenAPI Construct | Terraform Plugin Framework Mapping | Notes |
|-------------------|-----------------------------------|-------|
| `object` (with `properties`) | `SingleNestedAttribute` or `ListNestedAttribute` | Depends on cardinality |
| `object` (with `additionalProperties`) | `MapAttribute` or `MapNestedAttribute` | `MapAttribute` for string→primitive, `MapNestedAttribute` for string→object |
| `array` (of primitives) | `ListAttribute` or `SetAttribute` | `SetAttribute` when `uniqueItems: true` |
| `array` (of objects) | `ListNestedAttribute` or `SetNestedAttribute` | `SetNestedAttribute` when `uniqueItems: true` |
| `string` | `StringAttribute` | `format` is preserved as metadata; no format validators are emitted |
| `number` | `Float64Attribute` | |
| `integer` | `Int64Attribute` | |
| `boolean` | `BoolAttribute` | |
| `enum`, `const` | `OneOf` (strings, integers), `Float64OneOfValidator` (numbers), `Equals` (booleans with one value) | Members of another type are reported. A string `enum` with other members is not enforced |
| `oneOf` | Nested: an object with one attribute per alternative, or a merged object for a discriminated union. Top-level: a merged object, a dynamic attribute, or one resource per alternative | Configurable per schema; see Section 12 |
| `anyOf` | Like `oneOf`, but never split into resources by default | See Section 12 |
| `allOf` | Flattened merged object | All properties merged into one `SingleNestedAttribute` |
| `discriminator` | `SingleNestedAttribute` merging variant fields + `DiscriminatorValidator` (allowed-keys check) | See Section 12 |
| `$ref` | Dereferenced and inlined | Circular refs are expanded up to `max_recursion_depth` levels; the property that would recurse further is left out (Info) |
| `readOnly: true` | `Computed`, at every level | Never an input, even if the request lists or requires it |
| `writeOnly: true` | `WriteOnly: true` + `Sensitive: true` (Terraform 1.11+) | Renamed to `<name>_wo` with a companion `<name>_wo_version` Int64 attribute. Where Terraform allows no write-only argument: `Sensitive: true` and a warning (see usage.md, "How generated resources behave") |
| `nullable` / `type: ["string", "null"]` | No effect of its own | An attribute that is not set is null |
| `default` | Carried in the IR; no `Default` schema field emitted | |
| `minLength`, `maxLength` | `stringvalidator.UTF8Length*` | Counts characters |
| `minimum`, `maximum` | `Between` / `AtLeast` / `AtMost` | Exact. Integers get the equivalent range of int64 values, so bounds may be fractional. Contradictory bounds and those beyond 64 bits are reported |
| `pattern` | `stringvalidator.RegexMatches` | `\u` escapes are translated. A pattern that Go cannot compile, such as one with a lookahead, is reported and left out |
| `minItems`, `maxItems` | `SizeBetween` / `SizeAtLeast` / `SizeAtMost` | Constraints of the items are checked too, except for booleans |
| `uniqueItems` | Use `SetAttribute` / `SetNestedAttribute` | |
| `format: "date-time"` | `StringAttribute` | No validator emitted |
| `format: "email"` | `StringAttribute` | No validator emitted |
| `format: "uuid"` | `StringAttribute` | No validator emitted |
| `format: "uri"` | `StringAttribute` | No validator emitted |
| `format: "password"` | `StringAttribute` | `Sensitive: true`, where the framework allows it |
| `format: "byte"` | `StringAttribute` | No base64 encoding is applied |
| `format: "binary"` | `StringAttribute` | In a multipart request of a resource, the value is the path of the file to upload. Elsewhere it is sent as it is |
| `format: "int32"` | `Int64Attribute` | Terraform only has Int64 |
| `format: "int64"` | `Int64Attribute` | |
| `format: "float"` | `Float64Attribute` | |
| `format: "double"` | `Float64Attribute` | |
| `deprecated: true` | `DeprecationMessage: "..."` schema field | On the schema of a resource, the resource is deprecated |
| `example` / `examples` of schemas and parameters | Placeholders in documentation, examples and tests | The first scalar value, if the validators accept it and it has at most 200 bytes. `x-examples` and examples of objects, arrays, media types and headers are not used |
| `description` | `MarkdownDescription: "..."` | CommonMark support in Framework |
| `externalDocs` | Documentation links in Markdown | Of the specification and of operations |
| `tags` | Documentation subcategories | Tag objects are not used |
| `not` | `NoneOf` (strings, integers), `Float64NoneOfValidator`, `Equals` (booleans) | Only with `enum` or `const`; anything else is reported |
| `if`/`then`/`else` | Not enforced, reported | |
| `dependentRequired` | `AlsoRequires` on the attribute that needs the others | |
| `dependentSchemas` | Not enforced, reported | |
| `patternProperties` | `MapAttribute` with `mapvalidator.KeysAre` | Only for an object with `additionalProperties: false`, no `properties`, and one schema for all patterns; otherwise reported |
| `minProperties`/`maxProperties` | `mapvalidator.Size*` | Only for maps; otherwise reported |
| `exclusiveMinimum`/`exclusiveMaximum` | Part of the int64 range for integers; custom `Float64ExclusiveMinimumValidator` / `Float64ExclusiveMaximumValidator` for numbers | 3.0 boolean form normalized to 3.1 number form |
| `multipleOf` | Custom `Int64MultipleOfValidator` / `Float64MultipleOfValidator` | No built-in validator. Compares the decimal numbers exactly |
| `unevaluatedProperties`, `unevaluatedItems`, `prefixItems`, `contains`, `contentSchema` | Not enforced, reported | One diagnostic for each keyword, with its first place |
| `propertyNames` | `mapvalidator.KeysAre` | Only for maps; otherwise reported |
| `securitySchemes` (apiKey) | Provider attribute `api_key` (Sensitive) | Header, query, or cookie placement |
| `securitySchemes` (http Basic/Bearer) | Provider attributes `username`/`password` or `bearer_token` | |
| `securitySchemes` (oauth2) | Provider attributes for each flow | `client_id`, `client_secret`, `token_url`, etc. |
| `securitySchemes` (openIdConnect) | Provider attributes `client_id`, `client_secret`, `scopes` and `oidc_token_url` | |
| `servers` / `serverVariables` | Default API base URL, overridable via the `endpoint` provider attribute | Variables take their defaults. Servers of paths and operations are reported and not used |
| `callbacks` | Reported; not mapped to a Terraform construct | The operation that declares them is treated like any other |
| `links` | Reported; not mapped to a Terraform construct | The linked operations are treated like any others |
| `webhooks` (3.1) | Reported; not mapped to a Terraform construct | |
| `HEAD`, `OPTIONS`, `TRACE` operations | Not generated | One Warning lists them |
| Non-CRUD operations (e.g., `POST /servers/{id}/reboot`) | **Action** (invoke action) | See Section 8.7 |
| Collection `GET` endpoints of a managed resource (e.g., `GET /pets`) | **List Resource** (tfquery) | See Section 8.9 |
| Token/credential endpoints (e.g., `POST /credentials/temporary`) | **Ephemeral resource** | See Section 8.8 |

---

## 6. Intermediate Representation (IR)

The IR is a normalized model that decouples OpenAPI semantics from Terraform Plugin Framework specifics. It is the single data structure that the generator consumes. It is plain data, defined in `pkg/ir/`, and its JSON form is the `ir_preview` of the validation API. This section describes the types; the comments in `pkg/ir/` document every field.

`ir.ValidateProviderIR` checks the finished IR: names that are missing or used twice, contradictory flags, and schemas with more than one shape are errors, because they would give code that does not compile or that Terraform rejects.

### 6.1 IR Type System

`SchemaIR` describes a value. It has exactly one of these shapes:

| Shape | Field | Meaning |
|-------|-------|---------|
| Primitive | `Type` | `string`, `integer`, `number`, `boolean`, or `dynamic` |
| Collection | `Collection` | A list, set or map (`CollectionKind`) with an `ElementType` |
| Union | `Union` | A `oneOf` or `anyOf` (`UnionKind`) with its variants and the `DiscriminatorIR` |
| Object | `Attributes`, `Blocks` | An object. `VariantUnion` marks one that stands for a union, with one attribute per alternative |

It also has the constraints that validators are made of, such as `EnumValues`, `Pattern`, `MinLength` and `Minimum`. Numeric bounds are `json.Number`, so they are exact.

### 6.2 Provider IR

`ProviderIR` (`provider.go`) is the root. It has the provider's names, version, description and configuration schema, the lists of resources, data sources, actions, ephemeral resources, list resources and functions, and the settings for the client (`ClientIR`), security (`SecurityIR`) and servers.

### 6.3 Resource IR

`ResourceIR` (`resource.go`) describes a managed resource:

| Fields | Meaning |
|--------|---------|
| `Schema`, `IDAttribute`, `IdentitySchema` | The attributes, the one that identifies an instance, and the identity that the resource shares with its list resource |
| `CRUDMapping` | One `OperationMappingIR` each for create, read, update (optional) and delete |
| `Importable`, `ImportIDFormat`, `AllowComputedImport` | Import support (§8.5) |
| `Timeouts`, `SchemaVersion`, `StateUpgrades` | Timeouts and state upgrades. Each `StateUpgradeIR` is one step, from its `FromVersion` to the next version (§8.4) |
| `VariantOf` | The name of the polymorphic resource that this one was split off from (§12.2) |
| `ConditionalDelete`, `ETagTrackingDisabled` | Settings for ETags |
| `PathParamOverrides`, `PathParamTransforms`, `OverrideCreated`, … | Overrides that the generator needs, or that a new `generator.yaml` has to repeat |

### 6.4 Data Source IR

`DataSourceIR` (`datasource.go`) has a schema and the operation that reads it. `IsList` marks a data source that returns all items of a list; `Pagination` says how its pages are read.

### 6.5 Action IR

Actions (Terraform 1.14+) are operations with side effects that do not manage an object, such as rebooting a server. `ActionIR` (`action.go`) has the schema of the configuration, the `InvokeMapping`, and optional mappings for `ModifyPlan` and `ValidateConfig`, which only `generator.yaml` can set. `ProgressMessages` makes `Invoke` send progress messages. Section 8.7 explains which operations become actions.

### 6.6 Ephemeral Resource IR

Ephemeral resources (Terraform 1.10+) return temporary data that Terraform keeps out of plans and state. `EphemeralResourceIR` (`ephemeral.go`) has one schema for the configuration and one for the result, the `OpenMapping`, and optional mappings for renewing and closing. Section 8.8 explains which operations become ephemeral resources.

### 6.7 List Resource IR

List resources (Terraform 1.14+) let `terraform query` search for the instances of a managed resource. `ListResourceIR` (`list.go`) has the schema of the search arguments, the operation that lists, the identity and optionally the full schema of a result, and the pagination. `Registerable` is only set if there is a managed resource of the same type; nothing is generated otherwise. Section 8.9 explains which operations become list resources.

### 6.8 Schema IR

`ObjectSchemaIR` (`schema.go`) is the schema of a construct: attributes, blocks (`BlockIR`, with a single, list or set nesting mode), and the attributes that need others (`DependentRequired`). `AttributeIR` has the name, the flags that Terraform knows (`Required`, `Optional`, `Computed`, `Sensitive`, `WriteOnly`), `ForceNew`, the deprecation, plan modifiers, and how the attribute relates to the API:

| Fields | Meaning |
|--------|---------|
| `WireName`, `WirePath` | The name of the property in the API if it differs, or its path if the attribute is nested there |
| `WireDirection` | Whether only requests or only responses have the property |
| `Parameter`, `PathParam`, `PathPlaceholder` | The parameter that the attribute was created for. Attributes are linked to parameters by these fields, not by similar names |
| `ReadPresence` | Whether read responses always have the property, which tells a removed value from one that is not returned |
| `VersionOf` | For the version argument of a write-only argument: the argument it belongs to |
| `WholeBody` | The attribute is the whole request or response body |

### 6.9 Security IR

`SecurityIR` (`security.go`) has the security schemes and the default requirements, which are alternatives (OR) of scheme names that belong together (AND). `SecuritySchemeIR` covers API keys, HTTP basic and bearer, OAuth2 with its flows, and OpenID Connect, plus what the `auth` section of `generator.yaml` sets, such as names of environment variables. `ServerIR` (`server.go`) is a server URL with its variables.

### 6.10 Operation IR

`OperationMappingIR` (`resource.go`) binds a construct to a request:

| Fields | Meaning |
|--------|---------|
| `Method`, `PathTemplate`, `PathBindings` | The request line, and the attributes that fill the placeholders of the path |
| `PathParams`, `QueryParams`, `HeaderParams`, `CookieParams`, `FormDataParams` | Parameters (`ParamIR`), including how arrays and objects are written |
| `MediaType`, `BodySchema`, `BodyParams`, `BodyOmit`, `BodyConstants` | The request body, the properties it must not have, and those with a fixed value |
| `ResponseSchema`, `ResponseEnvelope`, `ResponseInnerPath`, `ResponseIsCollection`, `NestedCollectionPath` | Where the object is in the response |
| `SuccessCodes`, `ErrorMappings` | The documented statuses. `ErrorMappingIR` has the description of an error status |
| `IfMatch`, `IfNoneMatch`, `ResponseETag` | Conditional requests |
| `SecurityRequirements` | The alternatives for authenticating this request; nil stands for the default |

The remaining types are `FunctionIR` (a function's arguments and return type), `ClientIR` and `LoggingIR` (defaults of the API client), `PaginationIR` and `TimeoutConfigIR`.

### 6.11 Why an IR?

1. **Multi-version normalization**: OpenAPI 2.0, 3.0, and 3.1 funnel into one IR — downstream generators never need to know the original spec version.
2. **Testability**: unit tests assert on IR nodes rather than generated Go strings, making the transformation pipeline deterministic and easy to validate.
3. **Extensibility**: future output targets (Pulumi provider, CDK constructs, REST client SDK) can reuse the same IR.
4. **Override injection**: user-supplied `generator.yaml` overrides are applied to the IR before emission, not during parsing.

The IR has no source locations. Diagnostics get theirs from the parser's model, which keeps the position of every object, while the IR is built.

---

## 7. Component Design

### 7.1 CLI

**Package**: `cmd/eidos/`
**Library**: `spf13/cobra`

```bash
eidos generate \
  --spec ./api.yaml \
  --output ./terraform-provider-mycloud \
  --config ./generator.yaml \
  --dry-run
```

| Flag | Description | Default |
|------|-------------|---------|
| `--spec` | Path to OpenAPI spec file (JSON or YAML), or an http(s) URL to fetch | Optional when `--config` supplies `spec.path` |
| `--output` | Output directory for generated provider | Required for full generation |
| `--config` | Path to `generator.yaml` overrides file | None |
| `--dry-run` | Run the full pipeline without writing files; print a summary | `false` |
| `--dry-run-output` | Path to write the dry-run summary (JSON or text) | stdout |
| `--generate-config` | Write a starter `generator.yaml` into the output directory | `false` |
| `--force` | Overwrite an existing `generator.yaml` (with `--generate-config`), or existing generated provider files (write mode). Write mode also deletes unmodified files of the previous run that are no longer generated | `false` |
| `--provider-name` | Provider name for the starter config when used with `--generate-config` | Spec title |
| `--generate-terraform-tests` | Generate native Terraform `.tftest.hcl` files | `false` |
| `--no-use-put-as-create` | With `--generate-config`, record `use_put_as_create: false` (the kill-switch) in the starter config | `false` |
| `--skip-build` | Omit the build/CI/release files (`GNUmakefile`, `.goreleaser.yml`, `.github/workflows/release.yml`, `terraform-registry-manifest.json`) from the output. Mirrors `generation.skip_build`; the flag wins when both are set | `false` |
| `--only-build` | Emit only the build/CI/release files. Mutually exclusive with `--skip-build`; requires `--output` unless `--dry-run` | `false` |
| `--dynamic-release` | Also generate `.github/workflows/regenerate-and-release.yml`, a manually-dispatched workflow that regenerates the provider from its spec and publishes a release using the eidos CI image. Mirrors `generation.dynamic_release.enabled`; the flag wins when both are set | `false` |
| `--spec-allow-http` | Permit `http://` spec and token URLs (https is the default) | `false` |
| `--spec-max-bytes` | Maximum size of the entry spec in bytes | 100 MiB local, 10 MiB remote |
| `--spec-auth-scheme` | Authenticate a remote spec fetch: `bearer`, `basic`, `apiKey`, or `oauth2-client-credentials` | None |
| `--spec-token-env` | Env var holding the bearer token for `--spec-auth-scheme bearer` | None |
| `--spec-username-env` | Env var holding the username for `--spec-auth-scheme basic` | None |
| `--spec-password-env` | Env var holding the password for `--spec-auth-scheme basic` | None |
| `--spec-key-env` | Env var holding the API key for `--spec-auth-scheme apiKey` | None |
| `--spec-header-name` | Header name the apiKey scheme sends the key in | None |
| `--spec-token-url` | OAuth2 token endpoint for `--spec-auth-scheme oauth2-client-credentials` | None |
| `--spec-client-id-env` | Env var holding the OAuth2 client ID | None |
| `--spec-client-secret-env` | Env var holding the OAuth2 client secret | None |

The CLI loads the spec (`pkg/specsource`) and `generator.yaml` (`pkg/config`), and then calls:
1. `pipeline.BuildProviderIRContext` → `ProviderIR` and diagnostics. It parses the document for its version (2.0 / 3.0.x / 3.1.x), validates it, and builds the IR (`pipeline.BuildIR`).
2. `generator.Run` → file tree (record mode for `--dry-run`, write mode otherwise)

### 7.1.1 Dry-Run Mode

The `--dry-run` flag runs the full generation pipeline without writing any files to disk. It is useful for reviewing what Eidos would generate before committing to an output directory.

When `--dry-run` is set, the CLI:

1. Runs the same pipeline as normal generation to produce the `ProviderIR`.
2. Runs the generator in **record mode**, which renders every file, so that it fails whenever generation would, and lists the files with the reasons for each.
3. Prints a structured summary to stdout (or to a file via `--dry-run-output`).
4. Exits with code `0` on success or a non-zero code if the spec cannot be processed.

**Summary output** (from the reference `test/specs/mycloud.yaml`; `...` stands for lines left out here):

```text
Eidos dry-run summary for provider "mycloud"
Spec: test/specs/mycloud.yaml (OpenAPI 3.0)

Generated constructs:
  Resources:            7
  Data sources:         17
  Actions:              4
  Ephemeral resources:  0
  List resources:       7
  Functions:            0
  Security schemes:     1
  Write-only attributes:0

  ...
  .github/workflows/release.yml
  .goreleaser.yml
  GNUmakefile
  README.md
  ...
  docs/data-sources/get_branch.md
  ...
  docs/list-resources/config.md
  ...
  internal/client/client.go
  ...
  internal/provider/data_source_get_branch.go
  ...
  internal/provider/json_state.go
  ...
  internal/provider/resource_config.go
  internal/provider/resource_config_acceptance_test.go
  ...
  main.go
  terraform-registry-manifest.json

Diagnostics:
  ...
```

**Flags**:

| Flag | Description | Default |
|------|-------------|---------|
| `--dry-run` | Run pipeline without writing files | `false` |
| `--dry-run-output` | Path to write the dry-run summary (JSON or text, inferred from extension) | stdout |

**JSON dry-run output**:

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
    { "path": "internal/provider/provider.go", "reason": "provider schema and registration" },
    { "path": "internal/provider/resource_config.go", "reason": "resource config" }
  ],
  "written": false,
  "diagnostics": []
}
```

`config_path` is present only when a `generator.yaml` overrides file was supplied; `written` is `false` for a dry-run and `true` after a full generation run.

The recorder lists the files separately from the code that renders them. Tests check that both agree for every reference spec. The list does not have `.eidos-generated.json`, the record of a write (see usage.md, "Behavior").

### 7.1.2 Feature Validation Endpoint

Eidos includes a small built-in HTTP API with a single endpoint: `cmd/eidos/api.go` is the server, and `pkg/api` processes the requests. Spec authors can use it to check that Eidos will handle their constructs correctly.

**Route**: `POST /api/v1/validate`

**Purpose**: Accept an OpenAPI document (or fragment) plus an optional `generator.yaml`, run the pipeline without generating files, and return a structured report of what Eidos detected and how it would map it to Terraform.

**Request body**:

```json
{
  "openapi": "3.0.3",
  "info": { "title": "Feature Test", "version": "1.0.0" },
  "servers": [{ "url": "https://api.example.com" }],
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
                  "oneOf": [
                    { "$ref": "#/components/schemas/Cat" },
                    { "$ref": "#/components/schemas/Dog" }
                  ],
                  "discriminator": {
                    "propertyName": "petType"
                  }
                }
              }
            }
          }
        }
      }
    }
  },
  "components": {
    "schemas": {
      "Cat": { "type": "object", "properties": { "name": { "type": "string" } } },
      "Dog": { "type": "object", "properties": { "breed": { "type": "string" } } }
    }
  },
  "config": "provider:\n  name: featuretest\n  version: 0.1.0\n"
}
```

**Response** (abridged — `ir_preview` is the full `ProviderIR`):

```json
{
  "valid": true,
  "diagnostics": [],
  "detected": {
    "version": "3.0.3",
    "title": "Feature Test",
    "info_version": "1.0.0",
    "paths": 1,
    "schemas": 2,
    "operations": 1,
    "resources": 0,
    "data_sources": 1,
    "security_schemes": 0,
    "schemas_with_oneOf": 0,
    "schemas_with_allOf": 0,
    "schemas_with_anyOf": 0,
    "write_only_attributes": 0,
    "read_only_attributes": 0,
    "nullable_attributes": 0,
    "importable_resources": 0,
    "state_upgraders": 0,
    "generate_terraform_tests": false,
    "logging_enabled": false
  },
  "ir_preview": {
    "name": "featuretest",
    "type_name": "featuretest",
    "version": "0.1.0",
    "source_spec_version": "3.0",
    "data_sources": [
      {
        "name": "get_pet",
        "type_name": "featuretest_get_pet",
        "schema": {
          "attributes": [
            { "name": "id", "wire_name": "id", "schema": { "type": "string" }, "required": true, "parameter": "id" },
            {
              "name": "value",
              "schema": {
                "union": {
                  "kind": "oneOf",
                  "variants": [
                    { "name": "Cat", "attributes": [ { "name": "name", "schema": { "type": "string" }, "computed": true } ] },
                    { "name": "Dog", "attributes": [ { "name": "breed", "schema": { "type": "string" }, "computed": true } ] }
                  ],
                  "discriminator": { "property_name": "petType", "mapping": null }
                },
                "computed": true
              },
              "computed": true,
              "whole_body": true
            }
          ]
        },
        "read_mapping": { "method": "GET", "path_template": "/pets/{id}", "success_codes": [200] }
      }
    ],
    "client": { "base_url": "https://api.example.com" },
    "security": {}
  },
  "suggested_config": "provider:\n    name: featuretest\n    version: 0.1.0\n..."
}
```

`detected` counts what is in the spec and what would be generated. The counts of actions, ephemeral resources, list resources and functions are left out when they are zero. `ir_preview` has every construct with its schema and requests, and `suggested_config` is a starter `generator.yaml`. `docs/usage.md` describes all fields.

Start the server with `eidos api --port 8080`. It runs the same pipeline as the CLI, so its results are those of real generation. Because anyone who can reach the server can send a spec, it bounds the request body, the schema expansion, the processing time, the number of concurrent requests, and the size of `ir_preview`; `docs/usage.md` lists the limits and the status codes.

### 7.1.3 MCP Server

Eidos exposes a **Model Context Protocol (MCP) server** over stdio that lets an
MCP-compatible agent or IDE drive the whole workflow without codebase access
(live in `pkg/mcp`, wired by `cmd/eidos/mcp.go`). It advertises seven tools:

| Tool | Purpose |
|------|---------|
| `eidos_generate_config` | Scaffold a `generator.yaml` from a supplied OpenAPI spec (or spec fragment) without invoking the full CLI pipeline. |
| `eidos_inspect` | Report what eidos would generate — every resource with its CRUD mapping completeness and wired-vs-scaffolded status, plus data sources, actions, ephemeral resources, list resources, and functions, and an explicit `counts` block. |
| `eidos_generate` | Run parse → transform → generate and return a manifest; optionally writes the provider files to a caller-supplied output directory. `dry_run` returns the planned file list (with would-overwrite and stale-file analysis) without writing; `verify` runs `go mod tidy` and `go build ./...` in the output after writing. |
| `eidos_validate_schemas` | Report which generated schemas terraform-plugin-framework would reject (dynamic-element collections, a nested `DynamicAttribute`, invalid attribute names, `Computed`+`Required`, reserved root names). |
| `eidos_override_preview` | Return the IR preview *after* `generator.yaml` overrides plus a per-entry report of which `resource_overrides` matched (surfacing silent no-ops). |
| `eidos_lookup` | Look up an operation by `operationId` (forward: path, method, path params, request/response schema names) and/or a schema by name (reverse: every operation that accepts/returns it) over the raw spec. |
| `eidos_suggest_resources` | Propose CRUD groupings inference dropped (collection POST + instance GET, no DELETE on the instance) as ready-to-paste `resource_overrides` entries, scanning for a near-miss delete (a non-DELETE verb op on a sub-path of the instance) to wire as `delete_operation`. |

The full reference (parameters and return shapes) is in
`docs/usage.md` §`eidos mcp`. Tool names use only characters the MCP
specification allows, and they cannot have aliases with other characters: the
SDK reports every invalid name. The config-scaffolding tool works as follows:

**Tool name**: `eidos_generate_config`

Parameters:

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `spec` | `string` or `object` | Yes | The OpenAPI spec: JSON or YAML, a parsed object, a local path, or a URL |
| `format` | `string` | No | Output format: `yaml` (default) or `json` |
| `include_comments` | `boolean` | No | Include explanatory comments in the generated YAML |
| `skip_operations` / `include_operations` | `string[]` | No | Operation filters, applied to the overrides and recorded in the config |

**Output schema**:

```json
{
  "valid": true,
  "config": "provider:\n  name: mycloud\n  version: 0.1.0\n...",
  "diagnostics": []
}
```

The config is the one of `eidos generate-config` (see the next section), without `spec`.

**Implementation**: the tools live in `pkg/mcp`, and `pkg/mcp/server.go` registers them. `eidos_generate_config` calls `pipeline.GenerateStarterConfig`, like the `eidos generate-config` command. `eidos_suggest_resources` also runs the transformer's CRUD grouping on the unfiltered operations. The tools that take a config pass the spec bytes as given, plus the parsed config, to `api.ValidateSpec`. They apply the same construct filters and file options as the CLI (`generator.FilterFromConfig`, `generator.CollectOptionsFromConfig`). `eidos_lookup` reads the parsed spec directly.

### 7.1.4 Config File Generation from Detected Spec

In addition to accepting a user-authored `generator.yaml`, Eidos can **generate a starter config file** from the detected contents of the OpenAPI spec. This lets users take the generated config as a base and then add custom overrides, rename resources, fix ambiguous mappings, etc.

**CLI command**:

```bash
eidos generate-config \
  --spec ./api.yaml \
  --output ./generator.yaml
```

**Behavior**:

1. Run the pipeline to build the `ProviderIR`, without a config.
2. Emit a `generator.yaml` containing:
   - Detected `provider.name`, `provider.version`, and `provider.description`.
   - Detected `servers`.
   - Detected security schemes as `auth` entries with their names.
   - Inferred `resource_overrides`, `datasource_overrides`, `action_overrides`, `ephemeral_resource_overrides`, `list_resource_overrides`, and `function_overrides`.
   - Detected polymorphism strategies (`dynamic_union` or `split_resources`) and variant names.
   - Suggested `pagination` blocks.
   - A `spec` block recording the source spec path and detected format (`openapi2`, `openapi3`, or `openapi31`).

The CLI does not emit explanatory comments; the MCP `eidos_generate_config` tool accepts an `include_comments` parameter for that.

**Example**: the `generator.yaml` in the root of this repository is the output of

```bash
eidos generate-config --spec test/specs/mycloud.yaml --provider-name mycloud --output generator.yaml --force
```

A test checks that generating with this file gives the same result as generating without it (`TestDocs_SampleConfig`).

**Integration with `eidos generate`**:

- `eidos generate --generate-config` writes the same starter config into the output directory, and no provider. With `--dry-run`, it prints where the config would go, followed by the dry-run summary.
- A normal run writes a `generator.yaml` with the settings it used into the generated provider.

**MCP and API integration**:

The same config-generation logic is exposed through:

- The `eidos generate-config` CLI command.
- The `/api/v1/validate` endpoint (returns the config in `suggested_config`).
- The `eidos_generate_config` MCP tool.

All three use `pipeline.StarterConfigFromIR`, which calls `generator.GenerateConfig` (`pkg/generator/config_generator.go`); the CLI and the MCP tool get there through `pipeline.GenerateStarterConfig`. There are two intended differences: the CLI adds the `spec` section, and `suggested_config` adds a `pagination` section guessed from parameter names.

### 7.2 Parser

**Package**: `pkg/parser/`
**Type**: Dedicated in-house parser (no external OpenAPI library dependency)

**Responsibilities**:
- Detect spec version (`swagger: "2.0"`, `openapi: "3.0.x"`, `openapi: "3.1.x"`).
- Parse JSON or YAML input into a thin, version-specific AST, then convert to a generic internal model.
- Validate structural correctness (missing required fields, invalid `$ref` targets) with source-location diagnostics.
- Resolve same-document JSON Pointers and, for local specs, relative file `$ref` values below the directory of the spec, with canonical-path caching, cycle detection, source-located diagnostics, and resource limits; remote and absolute references are rejected rather than fetched.
- Return a version-agnostic intermediate model consumed by the transformer.

**Version-specific handling**:

| Version | Key Differences | Parser Handling |
|---------|----------------|-----------------|
| 2.0 | `host` + `basePath` + `schemes` instead of `servers` | Convert to servers; `https` if there are no schemes |
| 2.0 | `definitions` instead of `components/schemas` | Map to `components.schemas` internally |
| 2.0 | `parameters` in body/formData instead of `requestBody` | Convert to a request body |
| 2.0 | `securityDefinitions` instead of `components/securitySchemes` | Map to `components.securitySchemes` |
| 2.0 | `produces`/`consumes` at top-level and operation-level | Media types of the responses and the request body |
| 3.0 | `servers` with variables | Direct mapping |
| 3.0 | `components/*` | Direct mapping |
| 3.0 | `requestBody` with `content` | Direct mapping |
| 3.0 | `nullable: true` | Direct mapping; it does not change the attribute, because every attribute can be null |
| 3.1 | `type` arrays (`["string", "null"]`) | Map to nullable schema |
| 3.1 | `webhooks` | Parsed; `pkg/pipeline` reports each one |
| 3.1 | `prefixItems` | Parsed; the transformer reports it |
| 3.1 | `contentMediaType`/`contentEncoding` | Parsed but not mapped; no format validators are emitted |

**No external OpenAPI parser dependency**: Eidos deliberately avoids `libopenapi`, `kin-openapi`, or any other third-party OpenAPI parser. All parsing, validation, and resolution logic lives in `pkg/parser/` and its version-specific files.

### 7.3 Pipeline

**Package**: `pkg/pipeline/`

`BuildProviderIRContext` loads a document, and `BuildIR` turns it into the `ProviderIR`. All entry points use these two functions. They run these steps:

1. **Load** (`load.go`): parse JSON or YAML within the size, memory and nesting limits, convert the version to the common model, resolve references, and validate.
2. **Servers, filters and security** (`servers.go`, `build.go`, `security.go`): pick the base URL, which is the first usable server of `generator.yaml` or the spec (servers of paths and operations are reported and not used); apply `skip_operations` and `include_operations`; and resolve the security requirements. Errors in parts of the spec that the remaining operations do not use become warnings in the end.
3. **Extract operations** (`transformer.OperationsFromSpecWithOptions`): each has its effective parameters (those of the path included) and converted schemas. This stops with an error when the schemas would expand to more nodes than `limits.max_schema_nodes`.
4. **Group** (`index.go`, `transformer.InferResourceCRUDWithDiagnostics`): find the operations that make up managed resources (§7.4). The groups are computed once (`inference`) and used by all later steps. `index.go` also resolves the references to operations in `generator.yaml`, which are operationIds or `METHOD /path`.
5. **Build resources** (`resources.go`, `import.go`): also those that `resource_overrides` creates and the ones that a polymorphic resource is split into.
6. **Classify** (`classify.go`): every other operation becomes a data source, action, ephemeral resource, list resource or function. What `generator.yaml` asks for comes first, then the `x-terraform-*` extensions, then inference. Extensions that have no effect are reported.
   `constructs.go` then builds it.
7. **Apply overrides** (`overrides.go`, `transformer.ApplyOverridesWithDiagnostics`): see [Section 14](#14-configuration--overrides-system). Overrides that match nothing are reported.
8. **Finish the provider** (`pagination.go`, `lists.go`, `auth_support.go`, `duplicates.go`): pagination, write-only and sensitive attributes, the pairing of list resources with managed resources, and unsupported security schemes. Then the whole provider is checked: what will not be wired and why, names that are used twice, and the rules of the IR (`ir.ValidateProviderIR`).

`starter.go` builds starter configs (§7.1.4).

### 7.4 Transformer

**Package**: `pkg/transformer/`

This package has the mechanics of the steps above:

1. **Type mapping**: Convert OpenAPI types to Terraform Plugin Framework types (see [Section 10](#10-openapi-to-terraform-type-mapping)), and report constraints that cannot be enforced.
2. **Composition**: merge `allOf` members into one object and refine their common properties; when two members contradict each other, the first value is used, with a Warning. In OpenAPI 3.1, the keywords next to a `$ref` are combined with its target in the same way. `oneOf` and `anyOf` become unions (see [Section 12](#12-polymorphism--complex-schemas)). Recursive schemas are expanded to a fixed depth (§12.4).
3. **CRUD inference**: Analyze path patterns and HTTP methods to infer Create/Read/Update/Delete operations:
   - `POST /pets` → Create
   - `GET /pets/{petId}` → Read
   - `GET /pets` → List (data source) or List Resource (tfquery)
   - `PUT /pets/{petId}` → Full Update
   - `PATCH /pets/{petId}` → Partial Update
   - `DELETE /pets/{petId}` → Delete

   Paths are grouped by shape: parameter names and response formats (`/calls/{sid}.json`) do not matter. A group with create, read and delete is a managed resource, whatever words its paths and operationIds contain. If several paths extend the collection with parameters, the shortest one that can be read and deleted is the instance path. `GET`, `PUT` and `DELETE` on one path that is not a collection (`/buckets/{bucket}/policy`) are a group too. With `use_put_as_create` (the default), a `PUT` on the instance path is the create if there is no `POST`.
4. **ID attribute detection**: Identify the primary identifier attribute from path parameters or response schema (e.g., `id`, `petId`). Path parameters of parents become required attributes that force replacement. `PathBindings` records which attribute fills which placeholder of each request.
5. **Computed/Required/Optional/WriteOnly inference**: Apply rules:
   - Response-only attributes → `Computed: true`
   - Attributes present in both request and response → `Optional: true` + `Computed: true`
   - `required: true` request attributes → `Required: true`
   - `readOnly: true` properties are not practitioner inputs, at any level →
     `Computed: true` (not `Optional+Computed`), and requests never contain
     them; a property that is both `required` and `readOnly` is valid ("always
     present in responses") and is Computed without a diagnostic. Objects that
     only requests have leave them out
   - Required query/header parameters on create/read/update/delete fold into
     the schema as `Required` (they win over a readOnly body echo of the same
     name) so the generated request does not send an empty required parameter
   - `writeOnly: true` properties of resources → write-only arguments (§8.10).
     In other constructs they are sensitive where the framework allows it
   - A request and a response that declare a property with different types give
     two attributes: the input keeps the name, and the computed one has the
     suffix `_response`
   - Default values are carried in the IR; no `Default` schema field is emitted
6. **Security mapping**: Convert security schemes to provider config attributes.
7. **Override mechanics**: match `generator.yaml` overrides to constructs and attributes, and change them.
8. **Naming**: names are in snake_case and only have the characters that Terraform allows (other letters are transliterated or written as code points). An operation without an `operationId` is named after its method and path, including a parameter at the end (`get_pets_by_id`). If two properties or parameters give the same attribute name, the one that is spelled like it keeps the name and the others are numbered, with a Warning. If two CRUD groups give the same resource name, one of them is qualified with words of its path, with an Info. For other constructs, a name that is used twice is an error; an override that names the operation by `METHOD /path` can change it.

### 7.5 Code Generator

**Package**: `pkg/generator/`
**Go files**: all come from the in-tree `pkg/generator/astgen` package (`go/ast` + `go/token` + `go/format`). `GoCodeAST` is for files that are built as syntax trees. `GoSource` is for files that are the same for every provider: their source is a constant that is parsed into a syntax tree, and what differs between providers (such as the client's default base URL) is passed as declarations that are built with `astgen` and replace the ones of the same names. The `Harness` refuses any other Go file, so text of a spec can never become code. `astgen` also refuses identifiers, literals and comments that would not be exactly one token.
**Text files**: `text/template`, for example for documentation, `README.md`, `go.mod` and release files.

**Responsibilities** — emit the following Go source files:

| File | Purpose |
|------|---------|
| `main.go` | Provider server entrypoint serving via `providerserver.Serve` (Protocol v6) |
| `internal/provider/provider.go` | Provider struct, `Metadata`, `Schema`, `Configure`, `Resources`, `DataSources`, `Actions`, `EphemeralResources`, `ListResources`, `Functions` |
| `internal/provider/provider_test.go` | Provider-level unit tests |
| `internal/provider/resource_<name>.go` | Resource implementation: `Create`, `Read`, `Update`, `Delete`, `ImportState`, `Schema` |
| `internal/provider/resource_<name>_test.go` | Resource unit tests |
| `internal/provider/resource_<name>_acceptance_test.go` | Resource acceptance tests |
| `internal/provider/*_remote_test.go`, `testing_helpers_test.go` | Tests of the requests of wired constructs, and the helpers they share |
| `internal/provider/data_source_<name>.go` | Data source implementation: `Read`, `Schema` |
| `internal/provider/data_source_<name>_test.go` | Data source unit tests |
| `internal/provider/action_<name>.go` | Action implementation: `Invoke`, `Schema`, `ModifyPlan`, `ValidateConfig` |
| `internal/provider/ephemeral_<name>.go` | Ephemeral resource: `Open`, `Renew`, `Close`, `Schema` |
| `internal/provider/list_<name>.go` | List resource: `List`, `ListResourceConfigSchema` |
| `internal/provider/function_<name>.go` | Provider-defined function (optional) |
| `internal/provider/validators.go` | The custom validators that the schemas use (§8.3) |
| `internal/provider/json_convert.go`, `wire_names.go` | Conversions between models and JSON, and the API names they use (emitted when any resource, data source, ephemeral or list resource, or action with a body is wired) |
| `internal/provider/xml_convert.go` | XML request bodies (emitted when a wired resource sends any) |
| `internal/provider/json_state.go`, `field_rules.go` | Request and state rules of resources, and the attributes with special treatment (emitted when any resource is wired) |
| `internal/provider/upload.go` | File uploads (emitted when a wired resource has any) |
| `internal/provider/etag.go` | ETags in private state, with a test (emitted when a wired resource uses them) |
| `internal/provider/model_values.go`, `response.go`, `opened_resource.go`, `listed_objects.go` | What data sources, actions, ephemeral resources and list resources need for their requests and responses (each is emitted when something uses it) |
| `internal/client/client.go` | Generated HTTP client |
| `internal/client/auth.go` | Authentication middleware (emitted when the spec declares security schemes) |
| `internal/client/errors.go` | Typed API error helpers |
| `internal/client/retry.go` | Retry logic with exponential backoff |
| `internal/client/pagination.go` | Pagination helpers |
| `internal/client/logging.go` | Request/response trace logging |
| `internal/client/*_test.go` | Tests of the client |

### 7.6 Framework Integration

**Package**: `pkg/generator/`

The generated provider uses `terraform-plugin-framework` which abstracts the gRPC protocol. What eidos generates on top of it:

1. **Schema descriptors** are correctly defined via `schema.Schema` for every resource, data source, and the provider.
2. **State conversion** between `tftypes.Value` and the generated model structs is done by the framework. Tags of the model fields say how they relate to the API: `jsonname` has the property's name if it differs from the attribute's (`tfsdk`), `jsonpath` its path if it is nested, and `jsondir` is `request` or `response` if only one of them has it. The names of nested properties are in `wire_names.go`. With these, `modelToJSONMap()` builds request bodies from a model. Responses are applied by `applyJSONToModel()` in data sources and ephemeral resources, and by `settleModel()` and `readModel()` in resources (see usage.md, "How generated resources behave").
3. **Diagnostics**: errors of requests become `diag.Diagnostics` (§13).
4. **State upgraders** are generated when `generator.yaml` declares state upgrades.
5. **Import state** handlers parse composite IDs from `ImportStateRequest.ID`.

The provider binary is served via `providerserver.Serve` (Protocol v6).

### 7.7 Documentation Generator

**Package**: `pkg/generator/`

Generates Markdown files compatible with `terraform-plugin-docs` and the Terraform Registry:

| File | Content |
|------|---------|
| `docs/index.md` | Provider overview, authentication guide, example HCL |
| `docs/resources/<name>.md` | Argument reference, attribute reference, import syntax, timeout info, example HCL |
| `docs/data-sources/<name>.md` | Argument reference, attribute reference, example HCL |
| `docs/actions/<name>.md` | Action argument reference, example HCL invocation |
| `docs/ephemeral-resources/<name>.md` | Configuration reference, result attributes, ephemeral context restrictions, example HCL |
| `docs/list-resources/<name>.md` | List resource configuration, identity, and result attributes, example HCL |
| `docs/functions/<name>.md` | Arguments, return type, example HCL |
| `examples/resources/<name>/resource.tf` | Minimal HCL example for `terraform apply` |
| `examples/data-sources/<name>/data-source.tf` | Minimal HCL example for data source |
| `examples/actions/<name>/action.tf` | Minimal HCL example for action invocation |
| `examples/ephemeral-resources/<name>/ephemeral-resource.tf` | Minimal HCL example for ephemeral resource |
| `examples/list-resources/<name>/list.tfquery.hcl` | Minimal query for `terraform query` |
| `examples/functions/<name>/function.tf` | Minimal HCL example of a function call |

Content is derived from:
- `info.title` and `info.description` → `index.md`
- `operation.summary` and `operation.description` → resource/data-source descriptions
- `schema.description` → attribute descriptions (rendered as Markdown)
- `example` / `examples` of schemas and parameters → placeholders in example HCL
- `externalDocs` of the specification and of operations → "See also" links
- the first of an operation's `tags` → the page's `subcategory`

Frontmatter for `terraform-plugin-docs`:

```yaml
---
page_title: "mycloud_pet Resource - mycloud"
subcategory: ""
description: |-
  Manages a Pet resource.
---
```

### 7.8 HTTP Client Generator

**Package**: `pkg/generator/`

Generates a Go HTTP client using `net/http`:

**Features**:
- **Request construction**: `NewRequest` adds the base URL, the `User-Agent`, and the credentials that the request needs. It refuses paths with `.` or `..` segments.
- **Responses**: error responses are captured by `NewAPIError` into an `APIError` (status code, headers, and body capped at 1 MiB) rather than decoded into typed error structs. Reading more than 64 MiB of any response body fails.
- **Redirects**: to another origin, they are followed without credentials, and refused if they would resend the body.
- **Authentication middleware**: Pluggable auth handlers for each `SecuritySchemeIR` type:
  - `apiKey` → inject header/query/cookie
  - `http/basic` → `Authorization: Basic <encoded>`
  - `http/bearer` → `Authorization: Bearer <token>`
  - `oauth2/client_credentials` → token exchange with `client_id`, `client_secret`, `token_url`
  - `oauth2/authorization_code` → `OAuth2AuthorizationCodeRefresh` exercises the non-interactive refresh path against the token endpoint; the initial authorization-code exchange requires an interactive browser redirect and must happen out-of-band
  - `openIdConnect` → `OpenIDConnect` performs OIDC discovery (token endpoint resolved from the discovery document, cached on first use) and acquires tokens via the client-credentials flow
- **Retry logic**: Randomized exponential backoff within the configured bounds, or `Retry-After`. Only requests that can be repeated safely are retried (see the `client` section of `usage.md`); `POST` and `PATCH` only when the API cannot have processed them.
- **Pagination**: `pipeline.resolvePagination` combines generator.yaml with what `transformer.DetectPagination` finds in the spec (the `x-pagination` extension, a declared `Link` response header, or a cursor property with a parameter to send it in; other parameter names only produce a warning). The generated code passes the result to the client, which walks the pages (`ListAllPages` for data sources, `ListPages` for list resources, which only need some of them) and follows server-supplied URLs only on the API's own origin.
- **Timeouts**: The HTTP client timeout is 30 seconds, or `client.timeout` from `generator.yaml`; there is no per-request timeout derived from Terraform resource timeouts.
- **Logging**: requests are logged with `tflog` (method, URL without credentials and query values, status and duration) and optionally traced to a file (§11.1).
- **User-Agent**: The provider sends `terraform-provider-<name>/<version>`, or `client.user_agent` from `generator.yaml`.

### 7.9 Test Generator

**Package**: `pkg/generator/`

Generates:

1. **Unit tests** (`internal/provider/resource_<name>_test.go`): Schema validation via `ValidateImplementation` and metadata/type-name checks. The `*_remote_test.go` files call the helper that sends each request. The successful case checks the method, path, parameters and body that it sends, and the scalar values that it takes from the response; the others check the errors.
2. **Acceptance tests** (`internal/provider/resource_<name>_acceptance_test.go`): Full `terraform-plugin-testing` acceptance tests using `httptest.NewServer()` as a mock API server. Tests cover:
   - Create + Read
   - Update + Read
   - Delete (resource disappears)
   - Import (by the ID in the state, which can be composite), which has to restore the state
3. **Mock HTTP server** (`internal/provider/mock_server_test.go`): An `httptest` API that stores one object the way the requests describe it, only answers requests for that object, and needs the credentials of one of the operation's security alternatives.

### 7.10 Support Packages

The following support packages are shared by multiple stages of the generation pipeline and do not map one-to-one to the CLI or generator subpackages above:

**Package**: `pkg/ir/`

Defines the intermediate representation (`ProviderIR`, `ResourceIR`, `DataSourceIR`, etc.) consumed by the transformer and generator packages. See [Section 6](#6-intermediate-representation-ir) for the IR type system.

**Package**: `pkg/config/`

Loads and validates the `generator.yaml` configuration file for all entry points. Invalid values are errors, and settings that have no effect are reported.

**Package**: `pkg/specsource/`

Loads specs and configs from files and URLs for the CLI and the MCP server, with size limits. Fetching a URL is limited to public hosts and keeps credentials on their origin (see usage.md, "Spec path resolution").

**Package**: `pkg/diagnostics/`

Collects, formats, and reports errors and warnings with source locations for the CLI, HTTP API, and MCP tool.

---

## 8. Terraform Plugin Framework Integration

### 8.1 Schema Generation

The Terraform Plugin Framework (v1.x) is the primary target. Each `SchemaIR` node maps to a Framework schema attribute:

| IR Construct | Framework Code |
|-------------|---------------|
| `AttributeIR` (primitive) | `schema.StringAttribute{}`, `schema.Int64Attribute{}`, etc. |
| `AttributeIR` (collection) | `schema.ListAttribute{}`, `schema.SetAttribute{}`, `schema.MapAttribute{}` |
| `BlockIR` (single) | `schema.SingleNestedAttribute{}` or `schema.SingleNestedBlock{}` |
| `BlockIR` (list) | `schema.ListNestedAttribute{}` or `schema.ListNestedBlock{}` |
| `BlockIR` (set) | `schema.SetNestedAttribute{}` or `schema.SetNestedBlock{}` |
| `Required` | Not `Optional`, not `Computed` |
| `Optional` | `schema.Attribute{Optional: true}` |
| `Computed` | `schema.Attribute{Computed: true}` |
| `Sensitive` | `schema.Attribute{Sensitive: true}` |
| `WriteOnly` | `schema.Attribute{WriteOnly: true}` (Terraform 1.11+) |
| `Deprecated` | `schema.Attribute{DeprecationMessage: "..."}` |
| Constraints of `SchemaIR` | `schema.Attribute{Validators: ...}`, in resources and the provider configuration (see §8.3) |
| `PlanModifiers`, `ForceNew` | `schema.Attribute{PlanModifiers: ...}`, in resources (see §8.3) |
| `Default` | Not emitted (see §8.3) |

### 8.2 CRUD Mapping

| Terraform Operation | OpenAPI Pattern | HTTP Method |
|--------------------|----------------|-------------|
| `Create` | `POST /collection` | POST |
| `Read` | `GET /collection/{id}` | GET |
| `Update` (full) | `PUT /collection/{id}` | PUT |
| `Update` (partial) | `PATCH /collection/{id}` | PATCH |
| `Create` and `Update` (upsert) | `PUT /collection/{id}`, if there is no `POST` | PUT |
| `Delete` | `DELETE /collection/{id}` | DELETE |
| `Import` | Same as Read | GET |

**Create flow**:
1. Terraform calls `Create(ctx, req, resp)`.
2. Provider decodes `req.Plan` into the model via `req.Plan.Get(ctx, &plan)`.
3. Provider adds the write-only values, which are only in `req.Config`, checks that everything the request needs has a value, and builds the request body from the model. The body only has what this operation accepts.
4. Client sends HTTP request to API.
5. Any 2xx status means success. From then on, the state is saved even if a later step fails, and an error taints the resource.
6. `settleModel` fills the unknown values from the response (an identifier also from the `Location` header). Planned values stay as they are.
7. Provider stores the model in state via `resp.State.Set(ctx, &plan)`.
8. Any other status is an error in `resp.Diagnostics`.

**Update flow**:
- If `PUT` is available → full replacement of all modifiable fields.
- If only `PATCH` is available → the generated `Update` sends the full model body via PATCH (no diff is computed).
- If both are available → `PUT` wins over `PATCH`. `update_operation` in `resource_overrides` selects another operation.
- If there is neither, a `POST /collection/{id}` that accepts properties of the resource is the update (reported with an Info diagnostic).
- If nothing can update the object, every change replaces it, except one of the `timeouts`.
- The request addresses the object in the state. A change of an attribute that addresses it replaces it.

**Delete flow**:
1. Terraform calls `Delete(ctx, req, resp)`.
2. Provider takes the values for the path and the required parameters from `req.State`. If one is missing, it returns an error and sends nothing.
3. Client sends `DELETE /collection/{id}`.
4. On success (any 2xx), provider removes resource from state.
5. On 404, provider removes resource from state (already deleted).
6. On other errors, provider returns diagnostics.

`docs/usage.md` §How generated resources behave describes the behavior in full, including when a refresh removes a value.

### 8.3 Plan Modifiers & Validators

**Plan modifiers**: The framework's plan modifiers are typed by attribute kind,
and so are the ones that the generator emits (for example,
`stringplanmodifier.RequiresReplace`). A modifier whose package does not match
the attribute kind is a render error. These are emitted in resources:

- `RequiresReplace` for required attributes that force replacement, and
  `RequiresReplaceIfConfigured` for optional computed ones, where a change that
  only comes from the API must not replace the object. They are for
  attributes with `x-terraform-force-new: true` or in `force_new`, attributes
  that address the object, all attributes of a resource that cannot be
  updated, and the version of a write-only value that the update does not
  accept.
- `UseStateForUnknown` for a computed identifier, for the attributes in
  `use_state_for_unknown`, and for computed attributes whose value is stable
  because they force replacement or because the resource cannot be updated. The
  generated `keepComputed` modifier does the same for the computed values
  inside of objects. Other computed attributes do not get one, because values
  such as `version` or `updated_at` do change. Both come before
  `RequiresReplace`, which would otherwise take an unknown value for a change.

Attribute defaults are carried on the IR but are not rendered as `Default`
schema fields.

**Validators emitted by the generator**: The generator renders validators
directly from schema constraints, for resources and the provider configuration.
These constraints need custom validators:

| OpenAPI Indicator | Generated Validator |
|-------------------|-------------------|
| `exclusiveMinimum` / `exclusiveMaximum` (float) | Custom `Float64ExclusiveMinimumValidator` / `Float64ExclusiveMaximumValidator` |
| `multipleOf` | Custom `Int64MultipleOfValidator` / `Float64MultipleOfValidator` |
| `enum` / `const` (float), `not` with either (float) | Custom `Float64OneOfValidator` / `Float64NoneOfValidator` |
| `discriminator` | Custom `DiscriminatorValidator` |
| Nested `oneOf` / `anyOf` | Custom `UnionVariantValidator`, also for elements of collections |

These custom validators are emitted into `internal/provider/validators.go` and
attached to the matching attributes, but only those that some schema uses. All
other constraints use the validators of `terraform-plugin-framework-validators`,
as listed in [Section 5.4](#54-feature-mapping-matrix). `format` is not checked.
`finishSchema` (`pkg/transformer/schema_finish.go`) leaves only constraints that
a validator can check and reports the others, and the imports of a generated
file follow from its rendered schema.

### 8.4 State Upgraders

When a provider's schema evolves, Terraform requires state upgraders to migrate existing state. Eidos generates:

1. The schema version, which is the number of `state_upgrades` entries.
2. One state upgrader for each earlier version, which converts its attribute and block names to the current ones.

The framework runs exactly one upgrader, which turns a state of its version into a current one. Each `state_upgrades` entry in `generator.yaml` describes a single step, so the generator computes the prior schema of a version by undoing all the steps from the current version down to it (`priorVersions`). An entry may declare, with the names that the fields have before and after the step:

- `renames` and `block_renames`: old name → new name. Renames in several steps can form chains. Block renames assume shape invariance (the block's nested schema is unchanged); the generated upgrader emits a warning reminding the author to verify it.
- `added_attributes` / `added_blocks`: fields that only exist after the step. They are null after an upgrade.
- `removed_attributes` / `removed_blocks`: fields that only exist before the step. They are left out of the prior schemas: the framework skips stored values that the schema does not have, whatever their type is.

Write-only arguments are not part of any prior schema, so that an old plain value never gets into one. The `timeouts` block is part of all of them. Validation checks that every name in a step exists, or does not, in the version on that side of the step, and that the names of each version are unique.

This is opt-in: the `generator.yaml` must declare schema version changes.

### 8.5 Import Support

Eidos generates an `ImportState` handler for a resource if attributes fill all path parameters and required query and header parameters of its read. The import ID has the values of these attributes, separated by colons, for example `{project_id}:{user_id}`. `import_format` in `generator.yaml` declares another format, with the attributes in braces. A name in it that is neither an attribute nor a path parameter is reported, and the format is ignored. Attributes that the server assigns can be part of the ID, because practitioners find their values in the API or its UI; `allow_computed_import: false` turns that off. A resource without parameters in its read (a singleton) accepts any ID. A Warning names resources that cannot be imported and the reason.

For composite import IDs, the handler splits the import string on the delimiter between brace-enclosed attributes and maps each segment to the corresponding attribute; IDs with an empty part are rejected. Unbraced composite formats such as `project_id:resource_id` are rejected during generation; existing `generator.yaml` entries must be updated to use braces.

Two behaviors refine explicit import formats at generation time (both surfaced as diagnostics, never silent):

- **Required read parameters are auto-appended.** The refresh that follows an import sends the read operation's required query parameters from state, so a format that omits one would leave the read sending an empty value the API rejects. When an explicit `import_format` does not populate a required read query parameter and the parameter maps to a user-settable schema attribute, the format is extended with that attribute (e.g. `{alias}` → `{alias}/{cluster_id}` for GigaVUE-FM's required `clusterId`) and an Info diagnostic reports the extension. Parameters with no matching user-settable attribute remain a fail-loud Warning, because they need a config decision rather than an invented attribute.
- **A superseded synthetic identifier is dropped.** When an explicit `id_attribute` names a real, user-settable attribute, the Computed-only placeholder that inference derived from the path parameter name (e.g. `{serverAlias}` → `server_alias`, never populated because the response does not echo that name) is removed from the schema instead of lingering as a dead, always-null attribute. Response-derived attributes always carry a `WireName`, so a genuine echo is never mistaken for the placeholder.

### 8.6 Provider-Defined Functions

OpenAPI specs can define utility endpoints that don't map naturally to resources or data sources. Eidos can generate provider-defined functions for read-only compute/query endpoints:

- `GET /utils/lookup`
- `GET /utils/search`

**Automatic detection**: GET operations whose last path segment is `search`, `compute`, `calculate`, `convert`, `lookup` or `query` (an Info diagnostic reports them; a `datasource_overrides` entry makes them data sources) or that are annotated with `x-terraform-function: true` are inferred as functions. No other GET becomes a function. The function signature is derived from the operation's path/query/header/cookie parameters (arguments) and the resolved response schema (return type). The generated `Run` method does not call the API, because Terraform requires functions to be pure. It returns an error until it is written by hand.

**Explicit configuration** (`generator.yaml`): `function_overrides` entries create or rename functions:

```yaml
function_overrides:
  - operation: "ipLookup"
    name: "lookup_ip"
    arguments:
      - name: "ip"
        type: "string"
```

### 8.7 Actions (Invoke Actions)

**Actions** are a first-class Terraform Plugin Framework abstraction introduced in Terraform 1.14. They represent side-effects that interact with remote systems but do not manage CRUD lifecycle state. Actions are invoked with `terraform apply -invoke=action.<type>.<name>` or by an `action_trigger` in the lifecycle of a resource, and they do not produce output data that can be referenced by other parts of a Terraform configuration.

Actions are a **critical** mapping target for OpenAPI because many API operations are inherently action-oriented rather than resource-oriented — e.g., "reboot server", "rotate credentials", "send notification", "run backup".

#### How Actions Map from OpenAPI

Not every HTTP operation maps to a resource CRUD method. Eidos uses the following heuristics and explicit configuration to identify actions:

**Automatic detection**:
- POST, PUT, PATCH and DELETE operations that no managed resource uses and that do not open an ephemeral resource → Action (e.g., `POST /servers/{id}/reboot`)
- Operations annotated with `x-terraform-action: true` → Action

**Explicit configuration** (`generator.yaml`):
```yaml
action_overrides:
  - operation: "rebootServer"
    name: "reboot_server"
    description: "Reboots the specified server"
    progress_messages: true   # Send a progress message during invocation
    modify_plan_operation: "POST /servers/{server_id}/reboot/preview"
  - operation: "rotateDatabaseCredentials"
    name: "rotate_database_credentials"
    description: "Rotates database credentials immediately"
```

#### Generated Code Structure

```go
// internal/provider/action_reboot_server.go

type RebootServerAction struct {
    client *client.Client
}

func (r *RebootServerAction) Metadata(ctx context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
    resp.TypeName = req.ProviderTypeName + "_reboot_server"
}

func (r *RebootServerAction) Schema(ctx context.Context, req action.SchemaRequest, resp *action.SchemaResponse) {
    resp.Schema = schema.Schema{
        Attributes: map[string]schema.Attribute{
            "server_id": schema.StringAttribute{
                Required:    true,
                Description: "The ID of the server to reboot.",
            },
            "force": schema.BoolAttribute{
                Optional:    true,
                Description: "Force a hard reboot.",
            },
        },
    }
}

func (r *RebootServerAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
    var config RebootServerActionModel
    resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
    if resp.Diagnostics.HasError() {
        return
    }
    // ... POST /servers/{server_id}/reboot through r.client,
    // with the progress message and error handling ...
}
```

The code in this section and the next ones is shortened to show the structure. See `examples/mycloud-provider/` for complete generated files.

#### Action Lifecycle Methods

| Method | Purpose | OpenAPI Mapping |
|--------|---------|----------------|
| `Metadata` | Define action type name | Derived from `operationId` or path |
| `Schema` | Define input parameters | Derived from operation parameters + request body |
| `Configure` | Receive provider client | Same as resources/data sources |
| `Invoke` | Execute the action | The mapped HTTP operation |
| `ValidateConfig` | Validate configuration with API access | Only generated for an explicit `validate_config_operation` mapping; does nothing while the provider is not configured |
| `ModifyPlan` | Validate with API access | Only generated for an explicit `modify_plan_operation` mapping |

#### Progress Messages

With `progress_messages: true` in `action_overrides`, the action calls `resp.SendProgress(action.InvokeProgressEvent{Message: "Invoking <action>"})` before it sends the request.

### 8.8 Ephemeral Resources

**Ephemeral resources** (Terraform 1.10+) are resources whose data is guaranteed NOT to be persisted in state or plan files. They follow an Open → (Renew) → Close lifecycle and can only be referenced in ephemeral contexts (e.g., write-only arguments on managed resources, which need Terraform 1.11).

This is the natural Terraform mapping for OpenAPI operations that produce short-lived, sensitive, or temporary data — credentials, tokens, signed URLs, temporary access grants.

#### How Ephemeral Resources Map from OpenAPI

**Automatic detection**:
- A POST that no managed resource uses → Ephemeral resource, if all of these hold: a path segment ends in the word credential, token, session, lease or ticket (singular or plural) with no parameter after it; the response has a secret or an expiry, or there is a lifecycle operation; and no operation reads the object back. Terraform repeats the request in every plan, so a word alone is not enough. An Info diagnostic reports it.
- Operations annotated with `x-terraform-ephemeral: true` → Ephemeral resource
- The sibling lifecycle operations that an ephemeral open uses as its Renew (`POST …/renew`) and Close (`DELETE …/close`, else `DELETE …/revoke`) are not emitted as separate constructs

**Explicit configuration** (`generator.yaml`):
```yaml
ephemeral_resource_overrides:
  - operation: "generateTemporaryCredentials"
    name: "temporary_credential"
    description: "Generates short-lived credentials"
    open_mapping: "POST /credentials/temporary"
    close_mapping: "DELETE /credentials/temporary/{credentialId}"
    renew_mapping: "POST /credentials/temporary/{credentialId}/renew"
    result_fields:
      - name: "access_key_id"
        type: "string"
        sensitive: true
      - name: "secret_access_key"
        type: "string"
        sensitive: true
      - name: "session_token"
        type: "string"
        sensitive: true
      - name: "expiration"
        type: "string"
```

#### Ephemeral Resource Lifecycle

| Lifecycle Phase | Method | OpenAPI Mapping |
|----------------|--------|----------------|
| **Open** | `Open(ctx, req, resp)` | Mapped to a `POST` or `GET` operation that produces temporary data |
| **Renew** | `Renew(ctx, req, resp)` | Mapped to a `POST /.../renew` or token-refresh operation (optional) |
| **Close** | `Close(ctx, req, resp)` | Mapped to a `DELETE` or revocation operation (optional) |

`Renew` and `Close` get neither the configuration nor the result, so `Open` saves the attributes they need (of either) as JSON in the private data. A method whose request cannot be sent is not implemented: Terraform calls `Close` after every use, so a scaffold that returns an error would make a working `Open` useless. Terraform calls `Renew` at the `RenewAt` time that `Open` derives from the expiry in the response, with a margin. See `usage.md` (Current limitations) for the recognized names.

#### Generated Code Structure

```go
// internal/provider/ephemeral_temporary_credential.go

type TemporaryCredentialEphemeralResource struct {
    client *client.Client
}

func (e *TemporaryCredentialEphemeralResource) Metadata(ctx context.Context, req ephemeral.MetadataRequest, resp *ephemeral.MetadataResponse) {
    resp.TypeName = req.ProviderTypeName + "_temporary_credential"
}

func (e *TemporaryCredentialEphemeralResource) Schema(ctx context.Context, req ephemeral.SchemaRequest, resp *ephemeral.SchemaResponse) {
    resp.Schema = schema.Schema{
        Attributes: map[string]schema.Attribute{
            "role": schema.StringAttribute{
                Required:    true,
                Description:  "The IAM role to assume.",
            },
            "ttl": schema.StringAttribute{
                Optional:    true,
                Description:  "Time-to-live for the credential (e.g., '3600s').",
            },
            // Result attributes (not stored in state)
            "access_key_id": schema.StringAttribute{
                Computed:    true,
                Sensitive:   true,
                Description:  "The access key ID.",
            },
            "secret_access_key": schema.StringAttribute{
                Computed:    true,
                Sensitive:   true,
                Description:  "The secret access key.",
            },
            "session_token": schema.StringAttribute{
                Computed:    true,
                Sensitive:   true,
                Description:  "The session token.",
            },
            "expiration": schema.StringAttribute{
                Computed:    true,
                Description:  "The expiration time of the credential.",
            },
        },
    }
}

func (e *TemporaryCredentialEphemeralResource) Open(ctx context.Context, req ephemeral.OpenRequest, resp *ephemeral.OpenResponse) {
    var data TemporaryCredentialModel
    resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
    // POST /credentials/temporary with role and ttl
    // Populate result with access_key_id, secret_access_key, session_token, expiration
}

func (e *TemporaryCredentialEphemeralResource) Close(ctx context.Context, req ephemeral.CloseRequest, resp *ephemeral.CloseResponse) {
    // DELETE /credentials/temporary/{credentialId}
    // Best-effort cleanup
}
```

#### Ephemeral Context Restrictions

Ephemeral resource results can only be used in:
- Write-only arguments on managed resources (e.g., `password_wo`, `secret_string_wo`)
- Other ephemeral blocks
- Provider configuration (with `ephemeral` blocks)

They **cannot** be stored in state or referenced in non-ephemeral contexts. Eidos documents these restrictions in the generated documentation.

### 8.9 List Resources (tfquery)

**List resources** (Terraform 1.14+) enable `terraform query` operations that search for resources within a scope. They stream results back to Terraform and can optionally include full resource data. List resources require a corresponding managed resource implementation (they share the same type name and identity schema). Nothing is generated for a list operation without one, and a Warning names the operation.

Each page is requested when Terraform needs its results, up to the limit of the query; results before an error are kept. Identity attributes for path parameters of the collection come from the list's arguments, the others from the item. `include_resource` converts an item like the resource's `Read` converts a response. The display name is the item's name or title, or else its ID.

This is the natural Terraform mapping for OpenAPI `GET` collection endpoints — the same endpoints that also power data sources, but with a focus on listing/scanning rather than reading a single known instance.

Collection responses wrapped as `{<items>: [...], context: {...}}` (`meta`/
`links` companions are also allowed) are unwrapped to the item array so the
list resource's identity, item schema, and `List` wiring populate. The config
(filter) schema is built from the collection operation's path/query/header
parameters independently of the response shape, so a required query or header
parameter is not dropped when the response is an envelope rather than a bare
array.

#### How List Resources Map from OpenAPI

**Automatic detection**:
- A collection `GET` (`GET /pets`) with a corresponding instance read (`GET /pets/{petId}`) → List resource, in addition to the data source. Its path, query and header parameters are the search arguments
- Operations annotated with `x-terraform-list: true` → List resource
- Code is only generated if the list belongs to a managed resource; a Warning names the others

**Explicit configuration** (`generator.yaml`):
```yaml
list_resource_overrides:
  - resource: "pet"                    # The managed resource whose instances are listed
    operation: "listPets"              # Only needed if it is not the GET on the resource's collection
    config_schema:
      - name: "status"
        type: "string"
        optional: true
        description: "Filter pets by status"
      - name: "tags"
        type: "list(string)"
        optional: true
        description: "Filter pets by tags"
    pagination:
      style: "offset"
      page_param: "page"
      per_page_param: "limit"
```

#### Generated Code Structure

```go
// internal/provider/list_pet.go

type PetListResource struct {
    client *client.Client
}

func (l *PetListResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
    resp.TypeName = req.ProviderTypeName + "_pet"  // Must match the resource type name
}

func (l *PetListResource) ListResourceConfigSchema(ctx context.Context, req list.ListResourceSchemaRequest, resp *list.ListResourceSchemaResponse) {
    resp.Schema = listschema.Schema{
        Attributes: map[string]listschema.Attribute{
            "status": listschema.StringAttribute{
                Optional:    true,
                Description: "Filter pets by status.",
            },
            "tags": listschema.ListAttribute{
                ElementType: types.StringType,
                Optional:    true,
                Description: "Filter pets by tags.",
            },
        },
    }
}

func (l *PetListResource) List(ctx context.Context, req list.ListRequest, stream *list.ListResultsStream) {
    var data PetListConfigModel
    diags := req.Config.Get(ctx, &data)
    // ... build query parameters from config ...
    // GET /pets?status={status}&page={page}&limit={limit}

    stream.Results = func(push func(list.ListResult) bool) {
        for _, pet := range pets {
            result := req.NewListResult(ctx)
            result.DisplayName = pet.Name
            result.Diagnostics.Append(result.Identity.Set(ctx, PetIdentityModel{
                PetId: types.StringValue(pet.ID),
            }))
            if req.IncludeResource {
                result.Diagnostics.Append(result.Resource.Set(ctx, PetResourceModel{
                    ID:     types.StringValue(pet.ID),
                    Name:   types.StringValue(pet.Name),
                    Status: types.StringValue(pet.Status),
                }))
            }
            if !push(result) {
                return
            }
        }
    }
}
```

### 8.10 Write-Only Arguments on Managed Resources

**Write-only arguments** (Terraform 1.11+) are arguments of managed resources whose values Terraform keeps out of plans and states. They are the natural mapping for OpenAPI properties with `writeOnly: true`, which the API accepts but never returns. Unlike ephemeral resources, they belong to normal `resource` blocks, and they accept values from ephemeral resources.

#### How Write-Only Arguments Map from OpenAPI

These attributes of resources become write-only arguments, at any depth:
- `writeOnly: true` properties of the spec
- The entries of `write_only_attributes` in `resource_overrides`

```yaml
resource_overrides:
  - schema: "DatabaseInstance"
    write_only_attributes:
      - name: "password"
        description: "The database master password. Not stored in state."
        sensitive: true
      - name: "initial_snapshot_id"
        description: "Snapshot to restore from. Only used on create."
```

Terraform does not allow a write-only argument everywhere. An attribute becomes a sensitive argument instead, which is stored in the state, and a Warning says so, if it is in an object that the API also returns or in a set, or if it identifies the object, supplies a parameter, or is sent by the delete. For `write_only_attributes`, the objects around an attribute are made configurable instead. In data sources, ephemeral resources, actions and list resources, `writeOnly` only makes an attribute sensitive where the framework allows that.

#### Write-Only Argument Mechanics

1. The attribute is renamed to `<name>_wo` and gets `WriteOnly: true` and `Sensitive: true`. Requests still use the API's name for it.
2. A companion `<name>_wo_version` attribute (Int64) is stored in the state. Terraform cannot see that a write-only value has changed, so the practitioner changes the version to send a new one. If the update does not accept the property, changing the version replaces the object.
3. The plan has no value for the argument, so create and update read it from `req.Config`. The version is never sent.
4. The value is never part of the state, and the prior schemas of state upgrades do not have it.

```go
"password_wo": schema.StringAttribute{Optional: true, Sensitive: true, WriteOnly: true},
"password_wo_version": schema.Int64Attribute{
    MarkdownDescription: "Increment this value when password_wo changes.",
    Optional:            true,
},
```

#### Write-Only vs Ephemeral Resources

| Feature | Write-Only Arguments | Ephemeral Resources |
|---------|---------------------|---------------------|
| Lives on | `resource` block | `ephemeral` block |
| Stored in state? | No | No (entire resource) |
| Lifecycle | Create + Update | Open → Renew → Close |
| Referenced by | Nothing | Write-only arguments, other ephemeral blocks, provider config |
| OpenAPI mapping | `writeOnly: true` properties of resources | POST operations that return secrets or expiring values (§8.8) |
| Terraform version | 1.11+ | 1.10+ |

---

## 9. Terraform Plugin Protocol Details

### 9.1 Protocol Version 6 (Primary)

Protocol v6 is the default and recommended target. It is compatible with Terraform CLI >= 1.0.

**Key capabilities**:
- **Nested Attributes**: Define `SchemaAttribute` with `NestedType` field, enabling argument syntax instead of block syntax.
- **Provider-Defined Functions**: Custom functions callable from HCL.
- **Ephemeral Resources**: Short-lived resources whose data is never persisted in state (Terraform 1.10+).
- **Write-Only Arguments**: Arguments that are never persisted in plans or states (Terraform 1.11+).
- **Actions**: Side-effect operations that don't produce persistent state (Terraform 1.14+).
- **List Resources**: `terraform query` search operations that stream results and can include resource data (Terraform 1.14+).
- **State Stores**: Pluggable state persistence via providers (experimental, Terraform 1.15+).

**Generated server setup** (from the reference `test/specs/mycloud.yaml`):

```go
func main() {
	var debug bool
	flag.BoolVar(&debug, "debug", false, "Set to true to run the provider with support for debuggers like delve")
	var printVersion bool
	flag.BoolVar(&printVersion, "version", false, "Print version information and exit")
	flag.Parse()
	if printVersion {
		fmt.Printf("version=%s\ncommit=%s\ndate=%s\n", version, commit, date)
		return
	}
	address := "registry.terraform.io/mycloud/mycloud"
	opts := providerserver.ServeOpts{Address: address, Debug: debug}
	err := providerserver.Serve(context.Background(), provider.New(version), opts)
	if err != nil {
		log.Fatal(err)
	}
}
```

### 9.2 Protocol Version 5 (Not Supported)

Protocol v5 has no nested attributes, which generated schemas use, so the framework cannot serve a generated provider over it. The generated `main.go` only serves Protocol v6, and `provider.protocol_version: 5` in `generator.yaml` is reported as having no effect.

---

### 9.3 gRPC Server Lifecycle

The generated provider binary:
1. Starts a gRPC server listening on a Unix domain socket (or named pipe on Windows).
2. Terraform installs the binary during `terraform init` and starts it for each command that needs it.
3. Terraform sends `ConfigureProvider`, `ValidateProviderConfig`, and then CRUD RPCs.
4. The provider processes each RPC, calls the generated HTTP client, and returns results.
5. On `SIGINT`, the provider gracefully shuts down.

The generated `main.go` handles debug mode via a `-debug` flag passed to `providerserver.ServeOpts{Debug: ...}` for development.

### 9.4 DynamicValue Serialization

Terraform transmits resource state between CLI and provider as `DynamicValue` — MessagePack or JSON encoded `tftypes.Value`. The framework converts it to and from the generated models:

- **Plan → Model**: `req.Plan.Get(ctx, &model)` — Framework handles this natively.
- **Model → State**: `resp.State.Set(ctx, &model)` — Framework handles this natively.
- String-typed attributes (including `format: byte` / `format: binary`) are `types.String`; no base64 encoding is applied.

---

### 9.5 Dedicated OpenAPI Parser

§7.2 introduces the parser's role in the pipeline; this section details the
design. Eidos does **not** depend on third-party OpenAPI parsing libraries such
as `libopenapi` or `kin-openapi`. Instead, it ships a purpose-built parser
inside `pkg/parser/` that is tailored to the needs of Terraform provider
generation.

#### Why a dedicated parser?

| Concern | Dedicated parser approach |
|---------|---------------------------|
| Spec-version parity | Single codebase normalizes 2.0, 3.0.x, and 3.1.x into the same internal model |
| Dependency surface | No external OpenAPI parser in `go.mod`; fewer breaking changes from upstream |
| Error context | Every object of the document model carries its position for precise diagnostics |
| Feature control | Add support for new JSON Schema / OpenAPI keywords on Eidos's own schedule |
| Performance | Single-pass, linear-time YAML/JSON parsing; the memory budget and nesting limits are enforced while the AST is built |

#### Parser structure

```text
pkg/parser/
├── doc.go              # Package documentation
├── lexer.go            # Generic AST with source locations; shared cursor and limits
├── json.go             # Strict JSON (RFC 8259) → AST
├── yaml.go             # YAML 1.2 block style, anchors, merge keys and directives → AST
├── flow.go             # YAML flow style → AST
├── scalar.go           # YAML scalars, aliases and core-schema types
├── spec.go             # Generic OpenAPI document model (version-agnostic Spec)
├── version.go          # Version detection (2.0 / 3.0.x / 3.1.x) and diagnostics types
├── ref_*.go            # $ref resolution: JSON Pointers, kinds of objects, files, path items
├── circular.go         # Circular schema $ref cycle detection; marks participants Opaque
├── validate*.go        # Structural validation and semantic checks
├── scope.go            # Which errors concern the generated operations
├── limits.go           # Resource usage guardrails (recursion/memory limits)
├── helpers.go          # Generic AST node helpers
├── v2.go               # Swagger 2.0 → generic spec model
├── v30.go              # OpenAPI 3.0.x → generic spec model (shared converter state)
└── v31.go              # OpenAPI 3.1.x → generic spec model
```

#### Parsing pipeline

1. **Detect version** from `swagger` (2.0) or `openapi` (3.0.x / 3.1.x).
2. **Decode raw bytes** into a thin, typed YAML/JSON AST.
3. **Version-specific conversion** maps raw AST nodes to the generic `Spec` model.
4. **Generic resolution** dereferences same-document and eligible relative-file `$ref` values, detects circular schema refs across all readable documents (marking the references that close a cycle `Opaque`), and validates structural correctness. `allOf` merging and polymorphism resolution happen later in the transformer, not in the parser.
5. **Return normalized model** to the transformer.

#### Supported inputs

| Format | Detection |
|--------|-----------|
| JSON | File extension `.json`, a JSON `Content-Type`, or a leading `{`/`[` |
| YAML | Everything else. YAML in flow style may also start with `{`/`[`, unless the extension or the `Content-Type` says that it is JSON |

#### `$ref` resolution

- Local JSON Pointers (`#/components/schemas/Pet`, `#/paths/~1pets/get/responses/200`) are percent-decoded and resolved in full against the raw document. A pointer to a component yields the component's own model object; any other target is converted on demand and cached. The resolver also knows what kind of object each location holds, so a reference to the wrong kind is an error, and a key named `$ref` counts as a reference only where OpenAPI allows one.
- Relative file references (`./models.yaml#/Pet`) resolve for CLI and MCP inputs loaded from local files. Nested refs use the directory of the document containing the ref; JSON and YAML may be mixed.
- Remote references (`https://example.com/spec.yaml#/Pet`) are rejected with a fail-loud error diagnostic rather than fetched.
- Inline/API inputs and remotely fetched entry specs have no filesystem base, so relative file references are rejected fail-loud.
- Referenced files must be regular files below the entry spec's directory. The check is made on the path as written, again after resolving symlinks, and enforced a third time by opening the file through `os.Root`. The `EIDOS_REF_ROOT` environment variable widens the tree for specs inside it; neither a spec nor `generator.yaml` can, and it never applies to inline or remote specs.
- Resolution is capped at 100 documents and 50 MiB total. Cycles are the strongly connected components of the schema reference graph, computed in one linear pass over all readable documents; every reference that closes a cycle, in any file, is marked `Opaque`.

#### Validation

The parser reports diagnostics at the source location rather than failing silently:

| Issue | Diagnostic |
|-------|------------|
| Missing required field | Error, or Warning when the omission has a safe reading (a response `description`, `responses`, a path parameter's `required: true`), with file:line and JSON Pointer |
| Invalid `$ref` target | Error with ref path and location |
| Type mismatch | Warning that names the expected and the actual type |
| Unsupported keyword | Info: the parser ignores the keyword, so the diagnostic only notes an uninterpreted vendor extension |
| Any error outside the generated operations | Warning. `Spec.ScopeDiagnostics` runs after the operation filters and keeps as errors only those in what the remaining operations use (following references), those that hide operations, and those without a known position |
| Circular `$ref` | Info; ref holder marked Opaque, and the transformer expands it `max_recursion_depth` times (default 2) |

#### Technology stack update

Because the parser is dedicated, Eidos has no third-party OpenAPI parsing
dependency: `github.com/pb33f/libopenapi` and `github.com/getkin/kin-openapi`
are not part of the technology stack (see §16). They are replaced by the
in-house parser packages. YAML is parsed in-house, too: `gopkg.in/yaml.v3`
reports errors without a column and often on the wrong line, implements YAML
1.1 types, and builds its whole node tree (up to 168 times the input size)
before any limit can be applied. The tests use it as the reference instead: the
differential tests and `FuzzYAMLMatchesReference` in
`pkg/parser/yaml_reference_test.go` check that both parsers agree. Set
`EIDOS_REFERENCE_SPECS` to a directory to compare them on the documents in it.
Parser unit tests use embedded fixtures in
`pkg/parser/testdata/`; the reference specs in `test/specs/` drive the
end-to-end golden tests in `pkg/generator/golden_test.go`, which check the
generated files and their content.

---

## 10. OpenAPI-to-Terraform Type Mapping

| OpenAPI `type` | OpenAPI `format` | Terraform Framework Type | Go Model Type |
|----------------|-------------------|------------------------|----------------|
| `string` | (none) | `schema.StringAttribute` | `types.String` |
| `string` | `date-time` | `schema.StringAttribute` | `types.String` |
| `string` | `date` | `schema.StringAttribute` | `types.String` |
| `string` | `email` | `schema.StringAttribute` | `types.String` |
| `string` | `uuid` | `schema.StringAttribute` | `types.String` |
| `string` | `uri` | `schema.StringAttribute` | `types.String` |
| `string` | `password` | `schema.StringAttribute` | `types.String` (`Sensitive: true` where the framework allows it) |
| `string` | `byte` | `schema.StringAttribute` | `types.String` |
| `string` | `binary` | `schema.StringAttribute` | `types.String` |
| `integer` | (none) | `schema.Int64Attribute` | `types.Int64` |
| `integer` | `int32` | `schema.Int64Attribute` | `types.Int64` |
| `integer` | `int64` | `schema.Int64Attribute` | `types.Int64` |
| `number` | (none) | `schema.Float64Attribute` | `types.Float64` |
| `number` | `float` | `schema.Float64Attribute` | `types.Float64` |
| `number` | `double` | `schema.Float64Attribute` | `types.Float64` |
| `boolean` | (none) | `schema.BoolAttribute` | `types.Bool` |
| `array` | (of primitives) | `schema.ListAttribute` / `schema.SetAttribute` | `types.List` / `types.Set` |
| `array` | (of objects) | `schema.ListNestedAttribute` / `schema.SetNestedAttribute` | `types.List` / `types.Set` |
| `array` | (of values of any type) | `schema.DynamicAttribute`, reported | `types.Dynamic` |
| `object` | (with properties) | `schema.SingleNestedAttribute` | `types.Object` |
| `object` | (with additionalProperties) | `schema.MapAttribute` or `schema.MapNestedAttribute` | `types.Map` |
| `null` (in type array) | — | The `"null"` entry is dropped and the remaining type maps normally; a lone `"null"` or a multi-type array falls back to `schema.DynamicAttribute` | `types.String` / `types.Dynamic` |
| `oneOf`, `anyOf` (in a property or collection) | — | `schema.SingleNestedAttribute`, with one attribute per alternative or, for a discriminated union, the merged attributes | `types.Object` |
| `oneOf`, `anyOf` (whole body) | — | `schema.SingleNestedAttribute` (discriminated union) or `schema.DynamicAttribute`; see Section 12 | `types.Object` / `types.Dynamic` |
| `allOf` | — | Merged into a single object schema | `types.Object` |
| `$ref` | — | Resolved inline | Dereferenced schema |
| (absent type) | — | `schema.DynamicAttribute` | `types.Dynamic` |

---

## 11. Security Scheme Handling

Each OpenAPI security scheme maps to provider-level configuration attributes and client auth middleware:

| Security Scheme | Provider Config Attributes | Client Auth Behavior |
|----------------|---------------------------|---------------------|
| `apiKey` (header) | `api_key` (Sensitive, String) | Inject `X-API-Key: <value>` header |
| `apiKey` (query) | `api_key` (Sensitive, String) | Append `?api_key=<value>` to URL |
| `apiKey` (cookie) | `api_key` (Sensitive, String) | Inject `Cookie: api_key=<value>` header |
| `http/basic` | `username` (String), `password` (Sensitive, String) | `Authorization: Basic <base64(user:pass)>` |
| `http/bearer` | `bearer_token` (Sensitive, String) — qualified to `<scheme>_token` when the spec declares several bearer schemes | `Authorization: Bearer <token>` |
| `oauth2/client_credentials` | `client_id`, `client_secret` (Sensitive), `token_url`, `scopes` | Token exchange at `token_url`, cache token, inject `Authorization: Bearer <token>` |
| `oauth2/authorization_code` | `client_id`, `client_secret` (Sensitive), `auth_url`, `token_url`, `refresh_token` (Sensitive), `scopes` | Refresh-only: the initial code exchange is interactive and happens out-of-band; the provider refreshes the supplied `refresh_token` at `token_url` (handling rotation) and injects `Authorization: Bearer <token>` |
| `oauth2/implicit` | `auth_url`, `scopes` | No interceptor (interactive redirect; deprecated in OAuth 2.1); fail-loud runtime warning |
| `oauth2/password` | `username`, `password` (Sensitive), `client_id`, `client_secret` (Sensitive), `token_url`, `scopes` | Password-grant token exchange at `token_url`, cache token, inject Bearer |
| `openIdConnect` | `oidc_token_url`, `client_id`, `client_secret` (Sensitive), `scopes` | Token endpoint from `oidc_token_url` override, else OIDC discovery (cached); client-credentials token fetch, inject Bearer |

Security requirements follow OpenAPI semantics: the schemes inside one requirement are AND'd, and several requirements are OR'd alternatives (any one suffices). An operation declaring exactly one requirement authenticates with exactly that requirement's schemes via `client.WithSchemes(...)`. An operation declaring **more than one requirement** passes them to `client.WithSecurityAlternatives(...)`: the generated client applies the first alternative whose schemes all have a configured credential (a scheme interceptor is registered only when its credential is set), and only that alternative's schemes; an empty alternative (`{}`) allows unauthenticated access and is used only when no other alternative is configured; when none is satisfied, the first alternative's configured schemes are applied so the API reports the missing credential. An operation declaring no `security` inherits the global default, which the provider hands to the client via `client.WithDefaultSecurity(...)` and which is resolved the same way. `security: []` and `security: [{}]` mean that no credentials are sent. If neither the spec nor any operation requires security, every configured credential is sent with every request, with an Info. Alternatives with schemes that the spec does not declare are dropped with a Warning. So are those with unsupported schemes (`mutualTLS`, and HTTP schemes other than basic and bearer), unless a request has no other way to authenticate, which is an error.

A spec declaring **more than one bearer scheme** qualifies each scheme's provider attribute with the scheme name (`account_token`, `agent_token`, …) via `transformer.BearerTokenAttributeName`, so each interceptor reads its own token and per-operation `WithSchemes(...)` selection is meaningful. A single bearer scheme keeps the canonical `bearer_token`. Both the config-schema mapping (`applySecurityConfigAttributes`) and the generated Configure wiring (`pkg/generator/provider_auth.go`) resolve the same helper, so the attribute a practitioner sets is the attribute the interceptor reads.

### 11.1 Provider-Level HTTP Trace Logging

In addition to the `terraform-plugin-log` logging (§17.4), the generated provider supports **optional request/response trace logging to a file**. This is configured at the provider level in the generated `provider.go` schema and in `generator.yaml`:

```go
"log_file": schema.StringAttribute{
    Optional:    true,
    Description: "Path to a file where HTTP request/response traces are appended.",
},
"log_capture_request_headers": schema.BoolAttribute{
    Optional:    true,
    Description: "Capture request headers in the log file (sensitive headers redacted).",
},
"log_capture_request_body": schema.BoolAttribute{
    Optional:    true,
    Description: "Capture request bodies in the log file.",
},
"log_capture_response_headers": schema.BoolAttribute{
    Optional:    true,
    Description: "Capture response headers in the log file (sensitive headers redacted).",
},
"log_capture_response_body": schema.BoolAttribute{
    Optional:    true,
    Description: "Capture response bodies in the log file.",
},
"log_max_body_bytes": schema.Int64Attribute{
    Optional:    true,
    Description: "Maximum number of body bytes to write per log entry.",
},
```

All six attributes are emitted for every provider (all `Optional`, so existing practitioner configs are unaffected). In the wired-client branch of `Configure`, the provider builds a `client.LoggingConfig` from these attributes — seeded with any `generator.yaml` `logging` defaults carried on `ClientIR.Logging` — and appends `client.WithLogging(...)` when a log file is configured, so the generated client's `New` attaches the trace round-tripper. Capture flags default to *not* capturing bodies, so sensitive payloads are never written to disk unless explicitly enabled.

When `log_file` is set, the generated client wraps the underlying `http.Transport` with a logging round-tripper that:

1. Records the timestamp, the method, the URL without credentials and query values, and sanitized headers.
2. Optionally records request/response body snippets up to `log_max_body_bytes`.
3. Redacts known sensitive headers (`Authorization`, `Cookie`, `X-API-Key`, etc.), those that the spec's API keys are sent in, those with a word such as `token` or `secret` in their name, and `redact_headers` from `generator.yaml`. Bodies of OAuth2 token requests are never logged.
4. Appends one structured line per request/response to the configured file.
5. Is safe for concurrent use across resources, data sources, and actions.

This logging is **not** a replacement for `terraform-plugin-log`; it is an additional trace facility intended for debugging what the provider actually sends to the API. It is off by default and must be explicitly enabled by the practitioner.

---

## 12. Polymorphism & Complex Schemas

OpenAPI models polymorphic types with `allOf` (composition), `oneOf`
(exclusive union), and `anyOf` (inclusive union), plus `discriminator` for
variant switching. This section covers how each maps into the IR and generated
Terraform attributes; the `generator.yaml` `polymorphism` settings that control
these mappings are documented in `docs/usage.md` §`polymorphism`.

### 12.1 `allOf` (Composition)

All schemas in `allOf` are merged into a single flat object. Required fields from any subschema are combined. A property that several members declare gets the constraints of all of them. If these contradict each other, the first value is used, and a Warning names the conflict.

```yaml
allOf:
  - $ref: '#/components/schemas/BasePet'
  - type: object
    properties:
      status:
        type: string
```

→ A single flat object schema with all properties from `BasePet` plus `status`.

### 12.2 `oneOf` (Exclusive Union)

`oneOf` is the most polymorphic OpenAPI construct and has no single Terraform equivalent. Eidos supports **two generation strategies** that the user can control globally or per-schema via `generator.yaml`.

A `oneOf` in a property or a collection becomes an object with one optional attribute per alternative, unless it is a discriminated union whose variants can be merged (see below). The attributes are named after the `$ref` of the alternative, or its kind (`string`, `integer`, …). The generated `UnionVariantValidator` requires exactly one of them, and requests contain only its value. An alternative that is only `null` makes the value nullable, and a single remaining alternative is the value itself. Alternatives next to `properties` are merged into one object, or not enforced if they only restrict it; both are reported. `docs/usage.md` (Current limitations) has examples.

The strategies are about unions that are the whole body of a request or response:

#### Strategy A: Preserve as a dynamic union

Without a `discriminator`: mapped to a `DynamicAttribute` (Terraform can hold any shape).

With a `discriminator`, in any position: mapped to a `SingleNestedAttribute` if the variants can be merged. Otherwise, a Warning names the conflicting attribute:

```yaml
oneOf:
  - $ref: '#/components/schemas/Cat'
  - $ref: '#/components/schemas/Dog'
discriminator:
  propertyName: petType
  mapping:
    cat: '#/components/schemas/Cat'
    dog: '#/components/schemas/Dog'
```

→ Generated as a `SingleNestedAttribute` containing all variant fields, with a `pet_type` `StringAttribute` . The custom `DiscriminatorValidator` checks that its value is one of the mapping, if there is one.

#### Strategy B: Split into separate Terraform resource types

For APIs where each `oneOf` variant models a logically distinct entity, Eidos can generate **one resource per variant** instead of a single union attribute. Each variant becomes a first-class Terraform resource with its own schema, CRUD methods, and documentation.

Example:

```yaml
oneOf:
  - $ref: '#/components/schemas/Cat'
  - $ref: '#/components/schemas/Dog'
```

with generator configuration:

```yaml
polymorphism:
  strategy: "split_resources"
  oneOf:
    - schema: "Pet"
      variants:
        - schema: "Cat"
          resource_name: "cat"
          datasource_name: "cat"
        - schema: "Dog"
          resource_name: "dog"
          datasource_name: "dog"
```

→ Generates the resources `mycloud_cat` and `mycloud_dog`. With the global strategy `split_resources`, every variant in the list needs a `resource_name` or a `datasource_name`.

#### Strategy selection rules

| Union | Default strategy | Rationale |
|-------|------------------|-----------|
| The resource's schema is a `oneOf` of named objects, and so is the body of the request that creates it | Split resources | Each variant is effectively a different kind of resource |
| Any other union that is a whole body | Dynamic union | The variants cannot be told apart by their resource type |

Strategy selection precedence is: a per-schema `polymorphism.oneOf[i].strategy` override, then the global `polymorphism.strategy` default, then the heuristics above. There is no `x-terraform-polymorphism` spec extension — split/union is chosen via `generator.yaml` or the heuristics.

With `split_resources`, there are:
- Create and update requests that always contain the discriminator value of the variant.
- No attribute for the discriminator in the schemas of the variants, because the Terraform resource type itself encodes the variant.

The split happens when the resources are built (`transformer.SplitCRUD`), before any override is applied, so each variant's schema is derived from its own request and response schemas and `resource_overrides` can address variants.

### 12.3 `anyOf` (Inclusive Union)

A top-level `anyOf` reaches the IR as a union (kind `AnyOf`) and renders with the same `dynamic_union` strategy as `oneOf`: a discriminated `anyOf` renders as a `SingleNestedAttribute` with a `DiscriminatorValidator`, and an undiscriminated one renders as a `DynamicAttribute`. Nested `anyOf` (inside properties, collection elements) renders like nested `oneOf`: a typed variant object with one optional attribute per alternative and a `UnionVariantValidator` (exactly one set). No `AnyOfValidator` is emitted — the `DiscriminatorValidator` (allowed-keys check) is the only validator produced for a discriminated union.

### 12.4 Circular References

When `$ref` forms a cycle (e.g., `Person` → `children: Person[]`), the parser's
`DetectCircularSchemaRefs` detects it and emits an `Info` diagnostic (a
recursive schema is valid OpenAPI) ("Circular schema reference" — the ref "resolves back to itself or an ancestor
schema, forming a cycle"). Every schema whose `$ref` participates in a cycle is
then marked `Opaque` (`markCircularSchemaRefs`); the parser marks the *ref
holder* (the property/inline schema carrying the cyclic `$ref`), not the
referenced component.

The transformer (`schemaSpecFromParserDepth` in `pkg/transformer/from_parser.go`)
expands a cyclic ref a bounded number of levels before cutting it, rather than
treating the first entry as an opaque boundary. `cycleDepth` counts how many
cyclic (Opaque) `$ref` edges have been descended on the current path; a cyclic
ref is expanded up to `max_recursion_depth` levels (generator.yaml; default
`maxCyclicDepth`, 2) — preserving the first-entry properties of the circular
schema so the generated attribute is a concrete object, not
`DynamicAttribute`. At the cut the recursing property (or the array/map of
it) is left out of the schema, reported once with an `Info` diagnostic
("recursive schema truncated"). An empty placeholder would render as Dynamic,
which the plugin framework rejects inside a collection, so it degraded the
whole enclosing list. This keeps the IR finite and shallow: a dense cyclic
component graph is expanded a fixed number of levels per operation instead of
re-expanding the whole graph, so generation terminates on specs that previously
hung. Because cyclic refs are not added to the path-local `visited` set,
`cycleDepth` is the only path-varying dimension for an Opaque ref, so the
conversion of a schema at a given `cycleDepth` is path-independent and memoizing
on `(schema, cycleDepth)` is sound (the previous schema-pointer-only memo could
conflate the expanded and cut forms). The `visited` set remains as a backstop
for cycles the parser did not mark Opaque (a synthetic or malformed spec).

---

## 13. Error Handling & Diagnostics

The generated client turns an unsuccessful response into a `client.APIError`
(`NewAPIError`), and the generated methods report it as a Terraform error:

| What happens | Behavior |
|--------------|----------|
| Unsuccessful status | `AddError("Error <verb>ing <resource>", …)` with the status and the body (at most 1 MiB is kept and 1 KiB shown). If the spec describes the status, its description is added |
| `412` or `428` in a request with an ETag | An error that says how to refresh or import the object |
| `404` in Read | The resource is removed from the state |
| `404` in Delete, or `404`/`410` in an ephemeral `Close` | Success, because the object is gone |
| Transport error | An error that does not contain credentials or query values |
| Missing value for the path or a required parameter | An error; no request is sent |
| Response that cannot be used | An error. After a create or update, the state is saved first (see `docs/usage.md` §How generated resources behave) |

`client.Do` retries requests according to `DefaultRetryPolicy`: those that can
be repeated safely, after network errors, `429` and most `5xx` statuses, and
`POST` and `PATCH` only when the API cannot have processed them. The wait is
`Retry-After` or `DefaultBackoff`, which grows exponentially with some
randomness. The number of retries and the waits come from `client.retry_max`,
`client.retry_wait_min` and `client.retry_wait_max` in `generator.yaml` (3
retries, 1s and 30s by default). The `client` section of `docs/usage.md`
has all rules.

---

## 14. Configuration & Overrides System

A `generator.yaml` customizes generation (`--config`). `docs/usage.md` describes every setting; this example shows most of them:

```yaml
provider:
  name: "mycloud"
  display_name: "MyCloud Provider"
  version: "0.1.0"
  description: "A Terraform provider for MyCloud"
  author: "MyCloud Team"
  contact_email: "terraform@mycloud.io"
  license: "MPL-2.0"
  repository: "https://github.com/mycloud/terraform-provider-mycloud"
  protocol_version: 6

servers:
  - url: "https://api.mycloud.io/v1"
    description: "Production"
  - url: "https://staging-api.mycloud.io/v1"
    description: "Staging"

resource_overrides:
  - schema: "Pet"
    resource_name: "pet"
    id_attribute: "petId"
    import_format: "{petId}"
    timeouts:
      create: 30m
      read: 10m
      update: 30m
      delete: 10m
    force_new:
      - "name"
      - "species"
    computed_attributes:
      - "createdAt"
      - "updatedAt"
    sensitive_attributes:
      - "ownerSecret"
    write_only_attributes:
      - name: "password"
        description: "The pet's secret password. Not stored in state."
        sensitive: true
      - name: "initial_config"
        description: "One-time configuration applied on create."
    skip: false

  - operation: "createStore"
    generate_datasource: true
    datasource_name: "store"

  # Promote an operation inference classified as an action into a managed
  # resource, wiring each CRUD method to an explicit operation. This is the
  # escape hatch for entities whose create path differs from their read/delete
  # path (e.g. MyCloud dashboards: create on POST /dashboards/db, read/delete
  # on /dashboards/uid/{uid}). Operations can also be named by their method and
  # path, like "POST /dashboards/db".
  - operation: "postDashboard"
    resource_name: "dashboard"
    id_attribute: "uid"
    generate_resource: true
    create_operation: "postDashboard"
    read_operation: "getDashboardByUID"
    update_operation: "postDashboard"     # MyCloud updates via POST + overwrite
    delete_operation: "deleteDashboardByUID"

datasource_overrides:
  - operation: "getPetById"
    datasource_name: "pet"

action_overrides:
  - operation: "rebootServer"
    name: "reboot_server"
    description: "Reboots the specified server"
    progress_messages: true
    # Optional preflight endpoints (never auto-inferred — the spec encodes no
    # preflight semantics). Each is a "METHOD /path" string. When set, the
    # generated ModifyPlan/ValidateConfig body calls the endpoint and surfaces
    # a non-success status as an error diagnostic; on success ModifyPlan leaves
    # the plan unchanged (the spec encodes no plan mutations) and
    # ValidateConfig simply returns.
    modify_plan_operation: "POST /servers/{server_id}/reboot/preview"
    validate_config_operation: "POST /servers/{server_id}/reboot/validate"
  - operation: "rotateDatabaseCredentials"
    name: "rotate_database_credentials"
    description: "Rotates database credentials immediately"

ephemeral_resource_overrides:
  - operation: "generateTemporaryCredentials"
    name: "temporary_credential"
    description: "Generates short-lived credentials"
    open_mapping: "POST /credentials/temporary"
    close_mapping: "DELETE /credentials/temporary/{credentialId}"
    renew_mapping: "POST /credentials/temporary/{credentialId}/renew"
    result_fields:
      - name: "access_key_id"
        type: "string"
        sensitive: true
      - name: "secret_access_key"
        type: "string"
        sensitive: true
      - name: "session_token"
        type: "string"
        sensitive: true
      - name: "expiration"
        type: "string"

list_resource_overrides:
  - resource: "pet"
    operation: "listPets"
    config_schema:
      - name: "status"
        type: "string"
        optional: true
        description: "Filter pets by status"
      - name: "tags"
        type: "list(string)"
        optional: true
        description: "Filter pets by tags"
    pagination:
      style: "offset"
      page_param: "page"
      per_page_param: "limit"

function_overrides:
  - operation: "ipLookup"
    name: "lookup_ip"
    arguments:
      - name: "ip"
        type: "string"
    return_type: "string"

logging:
  enabled: true
  # Every HTTP request/response is appended to this file, in the generated
  # provider's own trace format (see section 11.1). Without it, "enabled" has no
  # effect: requests are then only in Terraform's log (TF_LOG=DEBUG).
  file_path: "./provider.log"
  # What to capture per request/response.
  capture_request_headers: true
  capture_request_body: true
  capture_response_headers: true
  capture_response_body: true
  # Maximum body bytes to log (avoid writing huge payloads).
  max_body_bytes: 4096
  # Headers to redact in addition to the usual ones (case-insensitive).
  redact_headers:
    - "Authorization"
    - "X-API-Key"
    - "Cookie"

auth:
  - scheme: "apiKey"
    header_name: "X-API-Key"
    env_var: "MYCLOUD_API_KEY"
  - scheme: "oauth2"
    flow: "client_credentials"
    client_id_env: "MYCLOUD_CLIENT_ID"
    client_secret_env: "MYCLOUD_CLIENT_SECRET"
    token_url: "https://auth.mycloud.io/oauth2/token"

naming:
  resource_prefix: "x_"            # mycloud_pet → mycloud_x_pet
  datasource_prefix: ""
  resource_suffix: ""              # Appended to all resource names
  transform: "snake_case"          # The only supported value

skip_operations:
  - "deleteAdminPet"               # Generate nothing from this operation
  - "DELETE /admin/*"

global_timeouts:
  create: 20m
  read: 10m
  update: 20m
  delete: 10m

pagination:
  style: "offset"                  # offset, cursor, link_header or none
  page_param: "page"
  per_page_param: "per_page"
  page_size: 100
  total_count_header: "X-Total-Count"
```

---

## 15. Output Directory Structure

`docs/usage.md` §Generated provider layout shows the complete layout, and `examples/mycloud-provider/` is a generated provider. In short:

```text
terraform-provider-mycloud/
├── main.go, go.mod, README.md
├── generator.yaml                 # The settings that this provider was generated with
├── .eidos-generated.json          # What eidos wrote, for later runs with --force
├── GNUmakefile, .goreleaser.yml, terraform-registry-manifest.json
├── .github/workflows/release.yml  # Builds a GitHub release for a v* tag
├── internal/provider/             # The provider, its constructs and their tests
├── internal/client/               # The API client and its tests
├── docs/, examples/               # Registry documentation and its examples
└── tests/                         # Only with --generate-terraform-tests
```

`go.sum`, `.golangci.yml`, a `Makefile` symlink, `templates/`, `tools/`, and `examples/provider/` are **not** generated; they are created by the operator (e.g. `go mod tidy` produces `go.sum`).

---

## 16. Technology Stack

| Layer | Technology | Purpose |
|-------|-----------|---------|
| Language | Go 1.26+ | Provider code generation |
| OpenAPI Parsing | In-house `pkg/parser/` | Dedicated 2.0/3.0/3.1 parser with source-location diagnostics |
| YAML/JSON Parsing | In-house `pkg/parser/` for specs; `gopkg.in/yaml.v3` for `generator.yaml` | Parse raw spec bytes into an AST with source locations |
| Terraform SDK | [`terraform-plugin-framework`](https://github.com/hashicorp/terraform-plugin-framework) v1.x | Schema, CRUD, validators, plan modifiers |
| Protocol | [`terraform-plugin-go`](https://github.com/hashicorp/terraform-plugin-go) | Protocol v6 server, used by the framework |
| Logging | [`terraform-plugin-log`](https://github.com/hashicorp/terraform-plugin-log) | Terraform's log (`tflog`) in generated providers |
| Testing | [`terraform-plugin-testing`](https://github.com/hashicorp/terraform-plugin-testing) | Acceptance tests |
| Documentation | In-house Markdown generation (`pkg/generator/docs.go`) | Registry-compatible Markdown, no `terraform-plugin-docs` dependency |
| CLI | [`spf13/cobra`](https://github.com/spf13/cobra) v1.x | Command-line interface |
| Generation | `pkg/generator/astgen` (`go/ast` + `go/format`) for Go files; [`text/template`](https://pkg.go.dev/text/template) for text files | Files of the generated provider |
| HTTP Client | [`net/http`](https://pkg.go.dev/net/http) | Generated API client |
| Retry | In-house retry logic in the generated `internal/client/retry.go` | Exponential backoff with jitter (no `go-retryablehttp` dependency) |
| Release | [`goreleaser/goreleaser`](https://goreleaser.com) | Multi-platform binary builds, signing, GitHub release |
| Linting | [`golangci-lint`](https://golangci-lint.run) | Code quality |

---

## 17. Provider Development Workflow

Eidos generates a complete development workflow for the generated provider, including build tooling, debugging support, and CI/CD.

### 17.1 Build & Install

**Generated `GNUmakefile` targets**:

```makefile
default: help

all: fmt lint install generate

build:
    go build -v ./...

install: build
    go install -v ./...

lint:
    golangci-lint run

generate:
    @if [ -d tools ]; then cd tools && go generate ./...; fi

fmt:
    gofmt -s -w -e .

test:
    go test -v -cover -timeout=120s -parallel=10 ./...

testacc:
    TF_ACC=1 go test -v -cover -timeout 120m ./...

help:
    # prints the targets

.PHONY: default all help build install fmt lint generate test testacc
```

### 17.2 Version Injection

The generated `main.go` includes package-level `version`, `commit`, and `date`
variables that are injected at build time via `ldflags`:

```go
// main.go
var (
    version string = "dev"
    commit  string = "none"
    date    string = "unknown"
)
```

**GoReleaser ldflags**:
```yaml
ldflags:
  - -s -w -X main.version={{ .Version }} -X main.commit={{ .Commit }} -X main.date={{ .CommitDate }}
```

| Flag | Purpose |
|------|---------|
| `-s` | Omit symbol table (reduces binary size) |
| `-w` | Omit DWARF debug info |
| `-X main.version={{ .Version }}` | Inject release tag (e.g., `1.2.3`) |
| `-X main.commit={{ .Commit }}` | Inject short commit SHA |
| `-X main.date={{ .CommitDate }}` | Inject build date |

### 17.3 Local Development Overrides

For local provider testing without publishing, users configure `dev_overrides` in `~/.terraformrc`:

```hcl
provider_installation {
  dev_overrides {
    "mycloud/mycloud" = "/home/dev/go/bin"
  }
  direct {}
}
```

- The path is a **directory** containing the provider binary.
- Skips version constraints and checksum verification.
- `terraform init` is not required (and will warn about the override).
- Requires Terraform >= 0.14.

### 17.4 Provider Logging

The generated provider uses `terraform-plugin-log`: with `TF_LOG=DEBUG`, it logs the method, URL (without credentials and query values), status and duration of every request. For the content of requests and responses, see §11.1. Key environment variables:

| Variable | Scope |
|----------|-------|
| `TF_LOG` | All loggers (core + SDKs + providers) |
| `TF_LOG_PATH` | Redirect log output to a file |
| `TF_LOG_PROVIDER` | All providers during the run |
| `TF_LOG_PROVIDER_{NAME}` | Specific named provider (e.g., `TF_LOG_PROVIDER_MYCLOUD=DEBUG`) |
| `TF_LOG_SDK_FRAMEWORK` | `terraform-plugin-framework` only |
| `TF_LOG_SDK_PROTO` | Protocol (gRPC) layer only |
| `TF_LOG_SDK_PROTO_DATA_DIR` | Write raw gRPC payload files to disk for wire-level debugging |

**Log levels** (least → most verbose): `OFF`, `ERROR`, `WARN`, `INFO`, `DEBUG`, `TRACE`.

### 17.5 Debugging with Delve

The generated `main.go` supports debug mode via a `-debug` flag (see §9.1 for
the full generated `main.go`):

```go
var debug bool
flag.BoolVar(&debug, "debug", false, "Set to true to run the provider with support for debuggers like delve")
// ...
opts := providerserver.ServeOpts{Address: address, Debug: debug}
err := providerserver.Serve(context.Background(), provider.New(version), opts)
```

**Debug workflow**:
1. Build without optimization: `go build -gcflags="all=-N -l" -o ./terraform-provider-mycloud .`
2. Start via Delve: `dlv exec --accept-multiclient --continue --headless ./terraform-provider-mycloud -- -debug`
3. Provider prints a `TF_REATTACH_PROVIDERS` JSON string to stdout.
4. Run Terraform with that env var: `TF_REATTACH_PROVIDERS='...' terraform apply`
5. Terraform reattaches to the already-running provider process (breakpoints work).

### 17.6 `go generate` Integration

Eidos does **not** emit a `tools/` directory. The generated `GNUmakefile` `generate` target is a conditional no-op that runs `go generate` only when the operator has added a `tools/` directory:

```make
generate:
	@if [ -d tools ]; then cd tools && go generate ./...; fi
```

Operators who want `go generate` integration (e.g. `copywrite` headers, `tfplugindocs` documentation) add their own `tools/tools.go` with the appropriate `//go:generate` directives; the generated `GNUmakefile` picks it up automatically.

### 17.7 Multi-Platform Builds

The generated `.goreleaser.yml` builds for every GOOS/GOARCH combination in the
matrix below (the `ignore` list removes the unsupported pairs):

| GOOS | GOARCH |
|------|--------|
| linux | amd64, arm, arm64, 386 |
| darwin | amd64, arm64 |
| windows | amd64, arm, 386 |
| freebsd | amd64, arm, arm64, 386 |
| openbsd | amd64, 386 |
| solaris | amd64 |

`CGO_ENABLED=0` is set for all targets. The explicitly excluded pairs are
`darwin/386`, `darwin/arm`, `openbsd/arm`, `openbsd/arm64`, `solaris/386`,
`solaris/arm`, `solaris/arm64`, and `windows/arm64`. The binary is named
`terraform-provider-<name>_v{{ .Version }}` and archives use the
`{{ .ProjectName }}_{{ .Version }}_{{ .Os }}_{{ .Arch }}` template. Every
archive is a zip (the Terraform Registry refuses to install anything else), and
the generated `terraform-registry-manifest.json` is published as the checksummed
release asset `{{ .ProjectName }}_{{ .Version }}_manifest.json`, from which the
Registry learns the provider's protocol versions.

### 17.8 Provider Source Address

The provider's full source address follows the format `registry.terraform.io/<namespace>/<type>`:
- **Namespace** = GitHub organization or username that owns the provider repository.
- **Type** = provider name (e.g., `mycloud`).
- The `registry.terraform.io/` prefix can be omitted in HCL as shorthand (e.g., `mycloud/mycloud`).
- The GitHub repo must be named `terraform-provider-{NAME}` and be public.

### 17.9 Terraform Lifecycle & Meta-Arguments

The generated provider is compatible with all standard Terraform meta-arguments:

| Meta-Argument | Provider Impact |
|---------------|----------------|
| `lifecycle.prevent_destroy` | Terraform Core enforces; no provider code needed |
| `lifecycle.ignore_changes` | Terraform Core enforces; provider receives the ignored values as prior state |
| `lifecycle.replace_triggered_by` | Terraform Core triggers destroy+create; provider handles normally |
| `lifecycle.create_before_destroy` | Terraform Core manages ordering; provider must handle two simultaneous instances |
| `for_each` / `count` | Terraform Core manages multiple instances; provider receives one instance per CRUD call |
| `depends_on` | Terraform Core manages ordering; no provider code needed |
| `provider` alias | Multiple provider instances with different configs; provider handles normally |
| `required_providers` | User declares provider source and version constraint in HCL |
| `.terraform.lock.hcl` | Terraform Core manages; provider must be signed for checksum verification |
| `terraform_data` | Can trigger actions via `replace_triggered_by` |
| `terraform import` | Provider's `ImportState` method handles ID parsing |
| `terraform state mv`/`rm`/`list`/`show` | Terraform Core manages; no provider code needed |
| `terraform console` | Provider's Read/DataSource methods are called for evaluation |
| `terraform graph` | Terraform Core manages; provider resources appear as nodes |
| `terraform providers schema` | Terraform Core extracts schema from provider; works automatically |
| `terraform providers lock`/`mirror` | Terraform Core manages; provider must be published with checksums |

---

## 18. Testing Strategy

### 18.1 Unit Tests

- **IR assertions**: The tests of the parser, the transformer and the pipeline check the resulting models and diagnostics.
- **Differential tests**: The YAML and JSON parsers are compared with `gopkg.in/yaml.v3` and `encoding/json`, also by fuzz tests.
- **Golden file tests**: Run the generator against every reference spec and compare the list of files, a hash of each file's content, and the warnings with checked-in snapshots.
- **Documentation tests**: The examples, settings, flags, environment variables, MCP tools, dry-run samples and links in the documentation are compared with what eidos does (`cmd/eidos/docs_test.go`).
- **Type mapping tests**: Verify OpenAPI → IR → Terraform type conversions.

### 18.2 Acceptance Tests

- Each wired resource gets one lifecycle test, which creates, updates (if the API can), imports and destroys an object. It uses `terraform-plugin-testing` with a mock API in the same process.
- Errors, retries and timeouts are covered by the unit tests of the generated client and of the generated requests instead.

### 18.3 Protocol Compliance Tests

- **Schema validation**: Generated unit tests check every schema with the framework's `ValidateImplementation`.
- **Behavior tests**: Eidos's own tests generate and compile providers, and run them with the framework's protocol 6 server in the same process, without Terraform (`pkg/generator/generated_module_test.go` and `pkg/generator/testdata/behavior/`). They check the requests that reach a test API, plans, states, imports and state upgrades against Terraform's rules.

### 18.4 End-to-End Integration Tests

- **Acceptance tests** (opt-in): each wired resource gets a `TestAcc…` lifecycle test against an in-process mock API; no external API is involved. Like all Terraform acceptance tests, they are skipped unless `TF_ACC` is set, and generated code never sets it: `go test ./...` and `make test` do not run them, `make testacc` sets `TF_ACC=1` and does. They run the `terraform` on `PATH`, or download one. Eidos's own tests that run them need `EIDOS_RUN_NETWORK_TESTS=1` (the `mock-e2e` CI job sets it) or, in `testfixtures/live`, `TF_ACC=1`.
- **Multi-spec regression**: Run the generator against every spec in `test/specs/` and compile the generated code, including its tests (`TestGoldenFiles_Compile`).
- **Reference live e2e (Mycloud)**: the strongest validation case run so far. Eidos generates a provider from the reference Mycloud spec (`test/specs/mycloud.yaml`), injects a live connectivity test, and runs the generated acceptance suite with `TF_ACC=1` against a local deterministic mock server that validates the generated client's auth plumbing (`testfixtures/live`). No external system is involved.

### 18.5 Test Infrastructure

```text
test/
└── specs/                    # Reference OpenAPI specs
    ├── mycloud.yaml
    ├── multi-file/           # A spec in several files
    └── ...

testfixtures/
├── golden/                   # Golden snapshots, one per reference spec
│   ├── mycloud.golden.json   # List of files with hashes; the content is in examples/mycloud-provider
│   ├── mycloud-pets.golden.json
│   ├── mycloud-pets/         # Content that no earlier spec has, as <path>.golden
│   └── ...
└── live/                     # Live e2e tests (TF_ACC=1, local mock server)
    └── live_test.go

pkg/generator/golden_test.go       # Parse→transform→generate integration tests
pkg/generator/testdata/behavior/   # Specs and tests for behavior tests of generated providers
```

### 18.6 `terraform test` Framework

Terraform 1.6+ introduced a native testing framework using `.tftest.hcl` files. Eidos generates them alongside the provider. For each managed resource it emits a test file plus a supporting module. The tests only plan: they check that the configuration fits the provider's schema and validators, and never call the API with placeholder values:

```hcl
# tests/pet.tftest.hcl
run "plan_pet" {
  command = plan

  variables {
    name = "example"
  }

  module {
    source = "./tests/modules/pet"
  }

  assert {
    condition     = output.name == var.name
    error_message = "unexpected name"
  }
}
```

```hcl
# tests/modules/pet/main.tf
terraform {
  required_providers {
    mycloud = {
      source = "mycloud/mycloud"
    }
  }
}

provider "mycloud" {
  api_key = "example"
}

variable "name" {
  type = string
}

resource "mycloud_pet" "example" {
  name = var.name
}

output "name" {
  value = mycloud_pet.example.name
}
```

**Generation trigger**: `.tftest.hcl` files are generated only when `eidos generate` is invoked with `--generate-terraform-tests` or when `generator.yaml` contains:

```yaml
generate_terraform_tests: true
```

When disabled (the default), no `tests/` directory is emitted, keeping the output minimal.

**Generated test coverage**:
- One `run` block per resource (`plan_<name>`) with `command = plan`. To create the resource, change it to `apply` and configure the provider in the module for an API to test with.
- A `variables` block populated from the resource's required top-level primitive attributes (and collections of primitives), using placeholder values that satisfy the generated validators.
- A `module` block referencing the supporting `tests/modules/<name>` module.
- An `assert` block that compares the first of these values that is not sensitive with the planned one.
- The supporting module declares `required_providers`, configures the provider with placeholder values for its required attributes, declares the variables, and emits the resource plus an `output` for the checked value. A variable whose name Terraform reserves, such as `version`, gets the prefix `example_`.

---

## 19. Terraform Registry Publishing

Eidos generates all artifacts required for Terraform Registry publishing:

| Artifact | Purpose |
|----------|---------|
| `terraform-registry-manifest.json` | Registry metadata (`protocol_versions: ["6.0"]`; the `ProtocolVersions` build field can override it) |
| `.goreleaser.yml` | Multi-OS/arch binary builds and SHA256SUMS; GPG signing is emitted only when `SignRelease` is enabled |
| `.github/workflows/release.yml` | CI/CD: tag → build → publish; GPG key import/signing steps only when `SignRelease` is enabled |
| `docs/` | Registry-rendered documentation |
| `examples/` | Registry-rendered examples |
| `README.md` | Provider overview with installation instructions |

**Registry naming requirement**: The GitHub repository must be named `terraform-provider-<NAME>`, where `<NAME>` matches the provider type name.

**Signing**: GPG signing is default-on. The generator's `.goreleaser.yml` and
release-workflow templates include a `signs:` block and GPG key-import step
(which requires configuring `GPG_PRIVATE_KEY` and `GPG_PASSPHRASE` repository
secrets and uploading the public key to the Registry). Set `sign_release: false`
in `generator.yaml` to opt out and produce unsigned releases without GPG secrets.

---

## 20. Roadmap

Eidos is developed incrementally against the design in this document. What is usable today is listed in
[§1.1 Implementation Status](#11-implementation-status), and what is not supported in
[§23](#23-remaining-gaps--accepted-limitations). In broad strokes, the focus is:

- **Validators in more constructs** — constraints are only enforced in managed
  resources and the provider configuration.
- **Schema completeness** — the remaining JSON Schema 2020-12 keywords, which
  are only reported now.
- **End-to-end validation** — compile-checking generated providers against a
  growing corpus of real-world specs, and live API tests under `TF_ACC=1`.

---

## 21. Risks & Mitigations

| # | Risk | Likelihood | Impact | Mitigation |
|---|------|-----------|--------|------------|
| 1 | OpenAPI feature explosion (`oneOf` with deeply nested `$ref`) | High | High | Strict IR normalization; emit warnings with file:line for unsupported constructs rather than fail silently. Recursive depth limit with clear error. |
| 2 | Terraform type system mismatch (OpenAPI `any`, `oneOf` without discriminator) | High | Medium | Objects with one attribute per alternative, or `DynamicAttribute` where a value can be anything. Report what cannot be represented. |
| 3 | Large spec → huge generated provider (1000+ resources) | Medium | Medium | Support filtering via `generator.yaml`; one file per construct; limits for the expanded schemas and the size of the provider's schema, with errors that name the largest constructs. |
| 4 | Breaking changes in `terraform-plugin-framework` | Low | High | Pin framework version in generated `go.mod`; compile and run generated providers in the tests. |
| 5 | Security scheme complexity (OAuth2 authorization code, OIDC) | Medium | Medium | Generate provider arguments for tokens and token endpoints. Interactive flows are not supported: the practitioner supplies a refresh token. |
| 6 | Circular `$ref` in specs | Medium | Low | Detect cycles during parsing; mark cyclic ref holders `Opaque` and report them; the transformer expands a cyclic ref up to `max_recursion_depth` levels, so the IR stays finite. |
| 7 | Ambiguous CRUD inference (multiple POST endpoints for same resource) | Medium | Medium | Group operations by the structure of their paths; `resource_overrides` can name every operation. Operations that are not part of a resource become other constructs, so none is lost. |
| 8 | Non-RESTful APIs (GraphQL, gRPC, WebSocket) | Low | Low | Document that Eidos targets REST/HTTP APIs only. |
| 9 | Spec version incompatibilities (2.0 vs 3.0 vs 3.1 edge cases) | Medium | Medium | Dedicated in-house parser with a comprehensive version-specific test suite; no reliance on third-party parser behavior. |
| 10 | Terraform state drift for PATCH-only APIs | Medium | Medium | Updates send all planned values that the operation accepts. Unknown values are settled from the response and then from the prior state, and the next refresh shows any difference. |
| 11 | Generated code readability and maintainability | Medium | High | Use `pkg/generator/astgen` (`go/ast` + `go/format`) for programmatic Go generation; follow HashiCorp's provider conventions; add comments from the descriptions in the spec. |
| 12 | Multi-file specs (`$ref` to external files/URLs) | Medium | Medium | A local spec can refer to files in its own directory tree (or `EIDOS_REF_ROOT`), within resource limits. Everything else is rejected and never read, so a spec cannot copy other files into the provider. |
| 13 | State Stores (experimental Terraform 1.15+) | Low | Low | State Stores are currently experimental and offered without compatibility promises. Eidos tracks the feature but does not generate State Store implementations until GA. Document as a future milestone. |
| 14 | Functions, ephemeral resources, write-only arguments, actions and list resources need Terraform 1.8, 1.10, 1.11, 1.14 and 1.14 | Low | Medium | The README of the generated provider states the lowest Terraform version that its constructs need. Nothing enforces it, and `generation.*.exclude` can leave constructs out. |

---

## 22. Glossary

| Term | Definition |
|------|-----------|
| **Eidos** | The name of this project; from Greek ἰδέα (form, pattern) |
| **OpenAPI** | A specification for describing RESTful APIs (versions 2.0, 3.0, 3.1) |
| **Swagger** | The original name for OpenAPI 2.0 |
| **IR** | Intermediate Representation — the normalized model between OpenAPI and Terraform |
| **Provider** | A Terraform plugin that manages a specific API/service |
| **Action** | A Terraform Plugin Framework abstraction for side-effect operations that don't manage CRUD lifecycle state. Invoked directly via CLI or during `terraform apply`. Maps to non-CRUD OpenAPI operations. |
| **Ephemeral Resource** | A Terraform resource type (1.10+) whose data is guaranteed not to persist in state or plan files. Follows an Open → Renew → Close lifecycle. Maps to credential/token/temporary-data API operations. |
| **List Resource** | A Terraform resource type (1.14+) that enables `terraform query` search operations. Streams results and can optionally include full resource data. Maps to OpenAPI collection GET endpoints. |
| **State Store** | A Terraform concept (experimental, 1.15+) for pluggable state persistence via providers. Not generated by Eidos currently. |
| **Write-Only Argument** | A resource argument (1.11+) that Terraform does not store in state or plan. Used with ephemeral resources to pass sensitive data without persistence. OpenAPI `writeOnly: true` properties of resources become write-only arguments (§8.10). |
| **WriteOnly** | The Terraform Plugin Framework attribute flag of write-only arguments. Eidos adds a companion `_wo_version` attribute. |
| **JSON Schema 2020-12** | The JSON Schema specification version that OpenAPI 3.1 aligns with. Introduces `not`, `const`, `if`/`then`/`else`, `dependentRequired`, `dependentSchemas`, `patternProperties`, `propertyNames`, `minProperties`/`maxProperties`, `exclusiveMinimum`/`exclusiveMaximum` (as numbers), `multipleOf`, and `unevaluatedProperties`. |
| **tfquery** | The `terraform query` CLI command (1.14+) that uses List Resources to search for resources within a scope. |
| **`.tftest.hcl`** | Terraform's native testing framework (1.6+) using HCL-based test files with `run` and `assert` blocks. |
| **`dev_overrides`** | A Terraform CLI configuration in `~/.terraformrc` that redirects provider resolution to a local binary directory for development. |
| **`TF_REATTACH_PROVIDERS`** | An environment variable used for debugging providers with Delve; contains a JSON string with the provider's gRPC connection details. |
| **`go generate`** | A Go toolchain command that runs directives embedded in Go source files. Eidos does not emit `//go:generate` directives; the generated `GNUmakefile` `generate` target runs `go generate` only when the operator adds a `tools/` directory (see §17.6). |
| **`ldflags`** | Go linker flags used to inject version and commit information at build time via `-X main.version=...`. |
| **Resource** | A Terraform construct representing an infrastructure object that can be created, read, updated, and deleted |
| **Data Source** | A Terraform construct representing a read-only reference to external data |
| **CRUD** | Create, Read, Update, Delete — the four primary resource operations |
| **Plan Modifier** | A Terraform Plugin Framework concept that modifies the planned state of a resource |
| **Validator** | A Terraform Plugin Framework concept that validates attribute values at plan time |
| **DynamicValue** | The serialized representation of Terraform state, transmitted via gRPC |
| **tftypes** | The Go package in `terraform-plugin-go` that defines Terraform's type system |
| **tfprotov6** | Protocol version 6 — the gRPC protocol between Terraform CLI and providers |
| **tfprotov5** | Protocol version 5 — legacy protocol (SDKv2 compatible) |
| **Framework** | `terraform-plugin-framework` — the recommended SDK for building providers |
| **SDKv2** | `terraform-plugin-sdk/v2` — the legacy SDK for building providers |
| **$ref** | JSON Pointer reference in OpenAPI specs, used for schema reuse |
| **discriminator** | An OpenAPI 3.0 construct for polymorphic type switching |
| **allOf/oneOf/anyOf** | OpenAPI composition keywords for merging, selecting, or combining schemas |
| **GoReleaser** | A tool for automating Go binary releases across multiple platforms |

---

## 23. Remaining Gaps & Accepted Limitations

This section is the canonical register of the generator's limitations. The
details of each construct are in [`docs/usage.md`](usage.md#current-limitations)
§Current limitations. `CHANGELOG.md` lists the changes of each release;
release-please writes it from the commit messages, so changes since the last
release are only in the Git history.

### 23.1 Not supported

Eidos reports each of these constructs when it finds one in a spec, unless the
table says otherwise.

| Area | Not supported |
|------|---------------|
| Operations | Webhooks, callbacks and links; `HEAD`, `OPTIONS` and `TRACE`; `servers` of paths and operations |
| Functions | Functions that call the API, because Terraform requires them to be pure. Their `Run` method has to be written by hand |
| References | Files of specs from URLs, API requests or inline MCP arguments; files outside the directory tree of the spec (`EIDOS_REF_ROOT` widens it); URLs; `$anchor`. `$id` does not change how references are resolved |
| Schemas | Values below the maximum depth of recursive schemas (`max_recursion_depth`); additional properties of objects with fixed properties; typed schemas for several types, or for collections of any type (they are dynamic) |
| Constraints | `if`/`then`/`else`, `dependentSchemas`, `prefixItems`, `contains`, `contentSchema`, `unevaluatedProperties`, `unevaluatedItems`, and combinations of other keywords that no validator can check (§5.4). `format` is not checked, and `default` is not applied (neither is reported) |
| Parameters | Arrays and objects in a style that has no defined form; other than in queries, they have to be written as text |
| Request bodies | Types other than JSON, forms, multipart and XML; XML names and attributes (not reported); types other than JSON for data sources, actions and ephemeral resources; types other than JSON for deletes |
| Authentication | `mutualTLS`; HTTP schemes other than basic and bearer; the OAuth2 implicit flow (reported when the provider is configured). `refreshUrl` is not used, and a provider cannot save a refresh token that the server rotates; its argument's description says so |
| Pagination | Lists whose pagination only shows in the names of parameters: only the first page is read. Page objects need `x-pagination`, or settings in `generator.yaml`, to become lists |
| `generator.yaml` | Protocol 5 (`provider.protocol_version`); several Go packages (`generation.*.package` and `packages`) |

### 23.2 Accepted limitations (by design)

These are genuine, accepted limitations. They are documented here and in
`docs/usage.md` §Current limitations; none require work unless the stated
upstream constraint changes or a product decision is made.

- **Discriminated request/response payload switching is not implemented.** The
  OpenAPI `discriminator` is only a validator (an allowed-keys check via
  `DiscriminatorValidator`); create/update bodies use generic
  `applyJSONToModel` / `modelToJSONMap` JSON conversion that does not switch on
  the discriminator property when encoding/decoding a variant. A discriminated
  union round-trip is generic JSON, not variant-aware.
- **A discriminator property's `EnumValues` is not rendered as a
  `stringvalidator`.** The allowed-keys check is covered by
  `DiscriminatorValidator` instead. (Attribute-level enums elsewhere do render
  `stringvalidator.OneOf`.)
- **Standard validators are wired for managed resources and the provider
  config schema only.** The `terraform-plugin-framework-validators` calls
  (enum/const `OneOf`, length, pattern, numeric bounds, collection size)
  derived from spec constraints are emitted by the managed-resource and
  provider-config attribute renderers. Data sources, actions, ephemerals,
  list resources, and functions carry the constraints in the IR but their
  schema emitters do not call `AddValidators`, so no validators are emitted
  there yet; the constraints are not dropped silently at the IR level and the
  wiring is additive follow-up work.
- **Some placeholders do not satisfy their constraints.** Placeholder values in
  generated configuration text (docs examples, acceptance-test configs,
  `.tftest.hcl` modules) are only used if the generated validators would accept
  them. They come from const, enum, the bounds, the length and the pattern,
  including strings that are built from the pattern; lists, sets and maps get
  as many elements (different ones in sets) as they need. What is left is a
  value for which none is found, such as a pattern with `\b` that nothing
  simple matches or contradictory constraints, and a collection that needs more
  than 100 elements. An acceptance-test update step never varies an attribute
  for which there are not two such values.
- **Nested `oneOf`/`anyOf`** (inside properties, collection elements) that are
  not mergeable discriminated unions render as a typed variant object: one
  optional attribute per alternative (named for its `$ref`, or its kind:
  `string`, `integer`, `number`, `boolean`, `list`, `map`, `object`), with a
  `UnionVariantValidator` requiring exactly one. On the wire the object is the
  set alternative's value. A response keeps the alternative that was configured
  if it can hold the value; otherwise the one that fits best is chosen, which
  can be a different one than the API means (for example after an import).
- **OAuth2 `implicit` flow has no interceptor.** The flow is interactive
  (browser redirect) and deprecated in OAuth 2.1; `Configure` emits an
  `AddWarning` for every scheme that exposes config attributes but has no
  generated interceptor.
- **Actions have no result surface (upstream framework limit).**
  terraform-plugin-framework v1.19.0's `action.InvokeResponse` exposes only
  `Diagnostics` and `SendProgress` — there is no `Result` field, and every
  `action/schema` attribute rejects `Computed` — so a generated action that
  returns a value (e.g. SpaceTraders `register`'s token) cannot surface it. No
  broken code is emitted: the action reports success/failure and the response
  body is intentionally not decoded. Revisit when the framework adds an action
  output API.
- **List-resource `uniqueItems: true` falls back to List.** The experimental
  `list/schema` package has no Set types, so a list endpoint whose response
  array declares `uniqueItems: true` is downgraded to List with a fail-loud
  `diagnostics.Warning` at transform time. Managed resources, data sources,
  ephemerals, and actions honor Set.
- **Secret-named attributes in action and list schemas cannot be marked
  Sensitive (upstream framework limit).** terraform-plugin-framework v1.19.0's
  `action/schema` attributes reject `Sensitive` (`IsSensitive` always returns
  false) and the experimental `list/schema` package has no Sensitive support,
  so a secret-named string attribute (`password`, `api_key`, a `token`
  suffix, …) on an action or list resource cannot be redacted. Eidos emits a
  fail-loud Warning per attribute at generation time, records the wire names
  in the IR (`ActionIR`/`ListResourceIR.UnmarkableSensitiveAttrs`), and
  renders a practitioner-facing admonition on the affected doc page naming
  the attributes and their plain-text exposure. Managed resources, data
  sources, ephemerals, and the provider config do mark such attributes
  Sensitive.
- **One base URL per provider.** `servers` of path items and operations are
  not used: every request goes to the provider's base URL. Each operation whose
  effective servers differ from the spec's gets an `Operation server override
  not honored` Warning. Server variables take their defaults and are not
  provider arguments; practitioners override the whole URL with `endpoint`.
- **Terraform State Stores (1.15+) are not generated.** State Stores are
  experimental and offered without compatibility promises; eidos tracks the
  feature but waits for GA.
- **Mock-server and live-test breadth is intentionally scoped.** The generated
  mock server (`mock_server_test.go`) is a deterministic stand-in for one
  resource with one object. It only accepts the resource's own operations, for
  that object, with the credentials of one of the operation's security
  alternatives, but it does not check request bodies against the spec. The live
  acceptance tests (`testfixtures/live`, `TF_ACC=1`) run against a local
  deterministic mock server.
- **`eidos_suggest_resources` ignores `skip_operations`/`include_operations` when it groups operations.** It groups the unfiltered operations of the spec, and only leaves out the resources that the config already has. It may therefore propose an operation that the config excludes. Generating with that override reports that the operation cannot be used, and does not create the resource.
- **`eidos_suggest_resources` parses the spec twice**, once for these groups and once for the config. This costs time for very large specs and does not change the result.
- **`eidos_generate` `verify` is network- and toolchain-bound.** It runs `go mod tidy` + `go build ./...` in `output` (5-minute timeout) to confirm the generated provider compiles, which needs the Go toolchain on `PATH` and network access to resolve provider dependencies. On failure `verify_ok` is false with the build output surfaced in `diagnostics`; it never touches the eidos repo's `go.mod`/`toolchain` line (it runs only in the generated `output` directory).

### 23.3 Residual risk & investigation areas

These are not confirmed gaps and not accepted limitations; they are areas flagged
for verification that have not yet been broadly exercised against real specs.

- **Construct-name quality on specs that omit `operationId`.** Resource,
  data-source, and action inference relies on `operationId` for naming; when an
  operation omits it, eidos falls back to a `METHOD /path`-derived name
  (`GET /pets/{id}` is `get_pets_by_id`). An operation whose derived name is
  taken gets one with all of its path parameters, so such names never collide.
  Name quality on a spec that omits `operationId` extensively has not been
  broadly verified. (`generator.yaml` overrides can always pin a
  name via the `METHOD /path` form.)
- **Golden snapshots do not repeat content.** A file that only differs from the
  one of an earlier reference spec in the provider's name and server URLs has
  its SHA-256 hash in the snapshot, but not its content. A change to it shows up
  in the content of the spec that `same_as` names. If only the name or a URL in
  it changes, only the hash does (see `docs/standards.md`, Testing).
