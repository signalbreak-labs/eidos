# Eidos Audit Findings

Project-wide audit of gaps, bugs, issues and deficiencies.

**Status (2026-12-01): every finding has been addressed** in the working tree of
this branch. The entries describe the code at the audited revision below, so their
file names and line numbers no longer match. Some findings are resolved by a
diagnostic or documentation instead of full support, as a whole or in part:

- ARCH-01: JSON Schema keywords that Terraform cannot enforce (`if`/`then`/`else`,
  `dependentSchemas`, `unevaluated*`, ...) are reported.
- ADV-08: some `DELETE` bodies and parameter encodings are reported, not sent.
- ADV-09, XFC-25, XFF-20: schema shapes without a Terraform equivalent are reported.
- RES-24: a fixed path parameter with several values uses the first one, with a warning.
- DCS-19: per-operation `servers` are reported; requests use one base URL.
- DCS-16: `x-examples`, tag objects and non-scalar examples are documented as unused.
- PRV-28: a rotated OAuth2 refresh token cannot be saved by a provider (documented).
- BOD-13: functions cannot call an API in Terraform, which is reported.

CI-03, CI-04, CI-05, CI-06 and CI-11 change workflows or the Dockerfile and still
need a real CI run and release. Nothing was checked against the Terraform CLI.

- **Audited revision:** branch `audit/project-gap-review`, cut from
  `fix/v0.11-generation-gaps` at `ad51967` (15 commits ahead of `main`).
- **Dates:** 2026-11-28 to 2026-11-30.
- **Layout:** this file holds the summary, the coverage table, the cross-cutting
  findings (architecture, CI/release, test suite, documentation) and, at the end,
  an index of every finding. Per-area findings live in [`docs/audit/`](audit/),
  one file per reviewed area; index entries link straight to them.
- **Relationship to other registers:** `docs/PROJECT_DESIGN.md` §23 remains the
  project's register of *accepted* limitations. Items accurately documented there
  are not repeated here; an item appears here when §23 (or another doc) is wrong
  about it, understates it, or the limitation is silent at runtime.

## How to read this document

Each finding has a stable ID (`AREA-NN`), a severity, a category, the code
location, and an evidence line.

| Severity | Meaning |
|----------|---------|
| **Critical** | Generated providers are broken or unsafe for common inputs; data loss; exploitable security hole. |
| **High** | Wrong behavior or a hard-rule violation (`AGENTS.md`) on realistic inputs; a user following the docs gets broken or wrong results. |
| **Medium** | Wrong behavior on less common inputs, misleading docs, hardening gaps, structural problems that hide bugs. |
| **Low** | Cosmetic, stale references, minor hardening, small test gaps. |

| Evidence | Meaning |
|----------|---------|
| **Reproduced** | Demonstrated by running the code (command and output are given). |
| **Read** | Established by reading the code/config; not executed. |

Per-area entries additionally carry a `Confidence`, and a `Repro` or `Verification`
line where a second reviewer re-checked them. The header of each area file has a
`Lead check` line saying which of its entries the lead reviewer re-ran or
independently reproduced.

Categories: `bug`, `silent-drop` (fail-loud violation), `nondeterminism`,
`security`, `robustness`, `gap`, `docs`, `tests`, `maintainability`, `ci`.

## Baseline

Everything the project's own gates check is green at the audited revision:

| Check | Result |
|-------|--------|
| `go build ./...` | pass |
| `go vet ./...` | pass |
| `gofmt -l .` | clean |
| `go test ./...` (15 packages) | pass |
| `golangci-lint run ./...` (v2.12.2) | 0 issues |
| Statement coverage (`go test -coverprofile`) | 93.3% total |
| `examples/mycloud-provider` vs fresh `eidos generate` | byte-identical |
| `TF_ACC=1 go test ./testfixtures/live` | pass |
| `//nolint` directives (73) | all name a linter and carry a reason |
| `govulncheck ./...` | **fails** — see [CI-01](#ci-01) |

`-race` could not be run in the audit environment (no C compiler); CI runs it.

So the findings below are, almost by definition, things the current tests,
linters and golden snapshots do **not** catch.

## Summary

**353 distinct findings**: 2 critical, 80 high, 141 medium, 130 low.

| Area | Critical | High | Medium | Low | Total |
|------|---------:|-----:|-------:|----:|------:|
| Cross-cutting (this file) | 0 | 1 | 7 | 12 | 20 |
| Parser: YAML/JSON lexer | 0 | 6 | 7 | 18 | 31 |
| Parser: versions, refs, validation | 0 | 5 | 9 | 6 | 20 |
| Transformer: core | 0 | 9 | 11 | 6 | 26 |
| Transformer: overrides, security, inference | 0 | 6 | 12 | 2 | 20 |
| Generator: managed resources | 1 | 14 | 9 | 2 | 26 |
| Generator: schema, validators, astgen | 1 | 3 | 6 | 4 | 14 |
| Generator: provider, client, build files | 0 | 3 | 8 | 16 | 27 |
| Generator: data sources, lists, ephemerals, actions, functions | 0 | 5 | 11 | 6 | 22 |
| Generator: emitted tests, docs, examples, generate-config | 0 | 1 | 12 | 11 | 24 |
| CLI, config, spec fetch, IR, diagnostics | 0 | 1 | 8 | 9 | 18 |
| HTTP API, MCP server, pipeline orchestration | 0 | 7 | 14 | 18 | 39 |
| End-to-end: real-world specs | 0 | 9 | 8 | 2 | 19 |
| End-to-end: adversarial specs | 0 | 8 | 4 | 3 | 15 |
| Documentation accuracy | 0 | 2 | 15 | 15 | 32 |
| **All** | **2** | **80** | **141** | **130** | **353** |

Counts are of distinct findings: where two reviews hit the same root cause, the entry is kept in both area files (for its evidence) but counted and indexed once.

## Audit coverage

| Area | Scope | Review status | Findings |
|------|-------|---------------|---------:|
| Architecture / unwired code (`ARCH`), this file | whole module (`deadcode`, reachability of IR fields) | complete | 3 |
| CI, release, repo hygiene (`CI`), this file | `.github/`, `Dockerfile`, `.goreleaser.yml`, `Makefile`, `codecov.yml`, `.golangci.yml` | complete | 11 |
| Test-suite quality (`TEST`), this file | assertion scan, coverage, gating, golden design | complete | 3 |
| Cross-cutting documentation and design notes (`DOC`, `DESIGN`), this file | dangling references, leaked tracker IDs, import default | complete | 3 |
| [Parser: YAML/JSON lexer](audit/parser-lexer.md) (`LEX`) | `pkg/parser/lexer.go`, `spec.go`, `flow.go`, `helpers.go`, `version.go`, `limits.go` | complete | 31 |
| [Parser: versions, refs, validation](audit/parser-versions.md) (`PRS`) | `pkg/parser/v2.go`, `v30.go`, `v31.go`, `validate.go`, `circular.go`, `ref_file.go`, `ref_local.go` | complete | 20 |
| [Transformer: core](audit/transformer-core.md) (`XFC`) | `pkg/transformer/from_parser.go`, `resource_schema.go`, `crud.go`, `datasource.go`, `type_mapping.go`, `normalizer_*.go` | complete | 26 |
| [Transformer: overrides, security, inference](audit/transformer-features.md) (`XFF`) | `pkg/transformer/override.go`, `security.go`, `polymorphism.go`, `sensitive.go`, `writeonly.go`, `action.go`, `ephemeral.go`, `conditional.go`, `filter.go` | complete (two reviewers) | 20 |
| [Generator: managed resources](audit/gen-resource.md) (`RES`) | `pkg/generator/resource_crud.go`, `resource.go`, `import.go`, `state_upgrade.go`, `resource_etag.go`, `etag_helpers.go`, `json_convert.go` | complete | 26 |
| [Generator: schema, validators, astgen](audit/gen-schema.md) (`SCH`) | `pkg/generator/internal/schema/`, `pkg/generator/astgen/`, `pkg/generator/internal/naming/` | complete (two reviewers) | 14 |
| [Generator: provider, client, build files](audit/gen-provider.md) (`PRV`) | `pkg/generator/provider*.go`, `client.go`, `logging.go`, `size_limits.go`, `build_files.go`, `harness.go`, `recorder.go`, `formatter.go` | complete (first pass by one reviewer largely by reading, then every entry re-checked by a second) | 27 |
| [Generator: data sources, lists, ephemerals, actions, functions](audit/gen-bodies.md) (`BOD`) | `pkg/generator/datasource*.go`, `list*.go`, `ephemeral*.go`, `action*.go`, `function.go` | complete (first pass by one reviewer, then every by-reading entry re-checked at runtime by a second) | 22 |
| [Generator: emitted tests, docs, examples, generate-config](audit/gen-testsdocs.md) (`GTD`) | `pkg/generator/*_tests.go`, `tests.go`, `tftest.go`, `docs*.go`, `examples.go`, `example_values.go`, `readme.go`, `config_generator.go` | complete (first pass by one reviewer largely by reading, then every entry re-checked by a second); nothing was validated with a real Terraform CLI | 24 |
| [CLI, config, spec fetch, IR, diagnostics](audit/surface-cli.md) (`CLI`) | `cmd/eidos/`, `pkg/config/`, `pkg/specsource/`, `pkg/ir/`, `pkg/diagnostics/` | complete (first pass by one reviewer largely by reading, then every entry re-checked by a second) | 18 |
| [HTTP API, MCP server, pipeline orchestration](audit/surface-api.md) (`API`) | `pkg/api/`, `pkg/mcp/`, `cmd/eidos/api.go`, `cmd/eidos/mcp.go` | complete for the HTTP endpoint, most MCP tools and the inference logic in `handler.go` (two reviewers); a few MCP tools were not examined (listed at the end of the area file) | 39 |
| [End-to-end: real-world specs](audit/e2e-realworld.md) (`E2E`) | full pipeline on public OpenAPI documents | complete (two reviewers; 26 public specs: generate, gofmt, build, vet, unit tests and a second-run determinism diff for every spec that generates); acceptance tests and real API runs were not attempted | 19 |
| [End-to-end: adversarial specs](audit/e2e-adversarial.md) (`ADV`) | full pipeline on single-construct edge-case specs | complete (two reviewers; about 300 single-construct variants, each generated, built and vetted) | 15 |
| [Documentation accuracy](audit/docs.md) (`DCS`) | `README.md`, `AGENTS.md`, `CONTRIBUTING.md`, `SECURITY.md`, `CHANGELOG.md`, `docs/*.md`, CLI help | complete (two reviewers); a few sections of `docs/PROJECT_DESIGN.md` and behavior claims in `docs/usage.md` remain unchecked (listed at the end of the area file) | 32 |

Each area was reviewed by a separate reviewer reading every non-test file in scope and reproducing findings where practical; areas whose first pass was done mostly by reading were then re-checked entry by entry by a second reviewer, who reproduced, confirmed or refuted each one. The lead reviewer re-ran or independently reproduced the critical findings and most high findings before recording them (the `Lead check` line in each area file says which). "Not reviewed in this area" at the end of each area file lists what that review did not get to.

Limits of the audit environment: no Terraform CLI was installed, so generated providers were exercised mainly with `go build`/`go vet`/unit tests and through the plugin framework's in-process protocol-6 server (a few generated acceptance lifecycle tests ran where `terraform-plugin-testing` fetched the CLI itself), and emitted HCL was judged by reading; `-race` could not be run; everything ran on Linux only.

---

## Highlights

The findings cluster into a few themes. The most consequential, with entries to start from:

- **Spec text can inject code and reach outside its sandbox.** A backtick in a
  property name injects Go into the generated provider ([SCH-08](audit/gen-schema.md#sch-08)); a
  relative file `$ref` reads any readable file, device or FIFO ([PRS-05](audit/parser-versions.md#prs-05));
  `--force` deletes whatever paths a manifest in the output directory lists
  ([CLI-01](audit/surface-cli.md#cli-01)); the remote-spec SSRF guard misses
  `0.0.0.0`/`[::]` and the OAuth2 token request bypasses it
  ([CLI-03](audit/surface-cli.md#cli-03), [CLI-04](audit/surface-cli.md#cli-04)).
- **Generation exits 0 but the provider does not compile.** Name collisions and
  reserved file suffixes ([XFC-06](audit/transformer-core.md#xfc-06),
  [PRV-01](audit/gen-provider.md#prv-01), [PRV-02](audit/gen-provider.md#prv-02), [BOD-20](audit/gen-bodies.md#bod-20));
  int64-limit or fractional bounds ([XFC-07](audit/transformer-core.md#xfc-07)); a
  property named `timeouts` ([RES-15](audit/gen-resource.md#res-15)); multipart uploads
  ([RES-16](audit/gen-resource.md#res-16)); unused imports
  ([SCH-01](audit/gen-schema.md#sch-01), [E2E-20](audit/e2e-realworld.md#e2e-20));
  a path parameter shadowed by a response property
  ([E2E-21](audit/e2e-realworld.md#e2e-21)); a deprecated
  function parameter ([E2E-28](audit/e2e-realworld.md#e2e-28)). Of 23 public specs
  that generated, 10 built without intervention.
- **Generated CRUD does the wrong thing at runtime.** Write-only secrets are never
  sent ([RES-01](audit/gen-resource.md#res-01)); Update targets the planned
  path ([RES-02](audit/gen-resource.md#res-02)); a failure after a successful create orphans
  the object ([RES-03](audit/gen-resource.md#res-03)); create `POST`s are retried
  ([PRV-03](audit/gen-provider.md#prv-03)); request bodies carry read-only, query and header
  attributes ([RES-07](audit/gen-resource.md#res-07),
  [XFC-01](audit/transformer-core.md#xfc-01)), while `$ref`'d and path-level
  parameters are never sent at all ([API-31](audit/surface-api.md#api-31)); nested unknown/null handling breaks
  apply ([RES-04](audit/gen-resource.md#res-04),
  [RES-05](audit/gen-resource.md#res-05)); state upgrades lose or reject
  data ([RES-11](audit/gen-resource.md#res-11), [RES-10](audit/gen-resource.md#res-10)).
- **Valid specs are rejected or mis-read.** The in-house YAML lexer rejects common
  YAML ([LEX-01](audit/parser-lexer.md#lex-01), [LEX-02](audit/parser-lexer.md#lex-02),
  [E2E-06](audit/e2e-realworld.md#e2e-06), [LEX-05](audit/parser-lexer.md#lex-05)); the lexer review
  found 8 of 18 public specs rejected. `$ref` handling binds to the wrong schema
  or drops operations ([PRS-01](audit/parser-versions.md#prs-01),
  [PRS-02](audit/parser-versions.md#prs-02), [PRS-03](audit/parser-versions.md#prs-03));
  specs without `operationId`, or with only an OAuth2 implicit flow, fail
  ([XFC-09](audit/transformer-core.md#xfc-09), [E2E-01](audit/e2e-realworld.md#e2e-01)); `x-` extension
  keys under `paths` are treated as paths ([ADV-15](audit/e2e-adversarial.md#adv-15)).
- **Constructs are dropped or downgraded with no diagnostic** (the fail-loud hard
  rule): [ARCH-01](#arch-01); resources silently generated as always-failing
  scaffolds ([RES-12](audit/gen-resource.md#res-12),
  [XFC-02](audit/transformer-core.md#xfc-02)); `readOnly`, `allOf` metadata and
  `properties` + `oneOf` ([XFC-03](audit/transformer-core.md#xfc-03),
  [XFC-04](audit/transformer-core.md#xfc-04), [XFC-05](audit/transformer-core.md#xfc-05));
  path keywords and verb-prefixed operationIds silently reclassify resources as
  ephemerals, actions and data sources ([E2E-04](audit/e2e-realworld.md#e2e-04),
  [API-32](audit/surface-api.md#api-32)); `--dry-run` reports success where write
  mode fails ([ADV-02](audit/e2e-adversarial.md#adv-02)).
- **Authentication and secrets.** Capitalised `Bearer`/`Basic` schemes leave
  requests unauthenticated ([XFF-11](audit/transformer-features.md#xff-11)); camelCase `*Token`
  properties are not Sensitive ([XFF-01](audit/transformer-features.md#xff-01)); credentials follow
  server-supplied `Link` URLs and redirects
  ([BOD-12](audit/gen-bodies.md#bod-12), [PRV-23](audit/gen-provider.md#prv-23)).
- **Denial of service on the HTTP API and MCP server.** [API-01](audit/surface-api.md#api-01),
  [API-22](audit/surface-api.md#api-22), [LEX-14](audit/parser-lexer.md#lex-14), plus the
  vulnerable toolchain pin ([CI-01](#ci-01)).
- **Determinism (hard rule).**
  [XFC-08](audit/transformer-core.md#xfc-08),
  [XFC-18](audit/transformer-core.md#xfc-18),
  [API-20](audit/surface-api.md#api-20).
- **Structure and safety nets.** Unwired parallel implementations and the tests
  that vouch for them ([ARCH-02](#arch-02), [TEST-02](#test-02)); hash-only golden
  snapshots ([TEST-01](#test-01)); documentation that describes the unwired design
  ([DCS-04](audit/docs.md#dcs-04), [DCS-17](audit/docs.md#dcs-17)).

---

## Architecture and unwired code

<a id="arch-01"></a>

### ARCH-01 Constraint keywords are dropped silently; documented validators are never emitted

- Severity: **High** · Category: `silent-drop`, `docs`
- Location: `pkg/transformer/keywords_advanced.go` (whole file unreachable),
  `pkg/transformer/from_parser.go:779-830` (`applyConstraintsFromParser`, the
  live conversion, which copies only enum/const/pattern/length/bounds/items),
  `pkg/generator/internal/schema/validators.go:69-72,142,1284` (emitters that can
  never fire), `docs/PROJECT_DESIGN.md:353-361,1629-1630`
- Evidence: **Reproduced**

The live pipeline never populates these `ir.SchemaIR` fields: `Not`,
`IfSchema`/`ThenSchema`/`ElseSchema`, `DependentRequired`, `DependentSchemas`,
`PatternProperties`, `PropertyNames`, `UnevaluatedProperties`, `MinProperties`,
`MaxProperties`. The only code that sets them from a parsed spec is
`ApplyAdvancedKeywords` and its helpers in `keywords_advanced.go`, which nothing
outside tests calls (see [ARCH-02](#arch-02)).
`DependentRequired` is additionally copied IR→IR in `override.go:1159,1390` and
`writeonly.go:134`, but the source is always empty.

Consequences, each confirmed with a minimal OpenAPI 3.1 spec
(`eidos generate --spec spec.yaml --output out`; exit 0, the only diagnostic
printed is the unrelated import warning):

| Spec keyword | Generated attribute | Diagnostic |
|--------------|--------------------|------------|
| `not: {enum: [foo]}` | plain `StringAttribute`, no validator | none |
| `minProperties: 1`, `maxProperties: 3` on a map | `MapAttribute`, no validator | none |
| `dependentRequired: {fast_opt: [mode]}` | nothing (no `ConditionalValidator` anywhere in the output) | none |
| `if`/`then`/`else` | nothing | none |
| `patternProperties: {'^x-': {type: string}}` | `schema.DynamicAttribute`, no `PatternPropertiesValidator` | none |
| `propertyNames: {pattern: '^[a-z]+$'}` | `MapAttribute`, no validator | none |

This violates the `AGENTS.md` hard rule *"Unsupported or ambiguous OpenAPI
constructs must emit a diagnostic … never be dropped silently."*

The design doc is wrong in two directions:

- `docs/PROJECT_DESIGN.md:356,358` and `:1629-1630` state `dependentRequired` →
  *"Custom `ConditionalValidator` per trigger attribute"* and
  `patternProperties` → *"Custom `PatternPropertiesValidator`"*. The emitters
  exist (`generateConditionalValidator`, `generatePatternPropertiesValidator`)
  but their trigger conditions can never be true in the live pipeline.
- `:353-361` describe `not`, `if`/`then`/`else`, `dependentSchemas`,
  `minProperties`/`maxProperties`, `unevaluatedProperties` as *"Carried in the IR;
  no validator emitted"*. They are not carried in the IR at all.
- `:354` says `const` is *"Carried in the IR; no validator emitted"*, but the
  generator does emit `stringvalidator.OneOf("<const>")` for it
  (`test/specs/constraint-validators.yaml` → `tier`). The doc understates here.

Also observed in the same run: `format: email|uuid|uri|ipv4|date-time` produce
no validator and no diagnostic. The doc does say "No validator emitted" for
`uri`; `inferFormatValidators` (`validator_inference.go:169`) implements format
validators but is unreachable.

<a id="arch-02"></a>

### ARCH-02 Roughly 200 functions, including eleven whole files, are unreachable from the CLI

- Severity: **Medium** · Category: `maintainability`, `tests`
- Location: see table
- Evidence: **Reproduced** (`deadcode ./...` from `golang.org/x/tools`, rooted at
  `cmd/eidos`; spot-checked with `grep` for non-test callers)

`deadcode` reports 206 functions that no code path from `main` can reach. Most
are concentrated in files where **every** function is unreachable — complete,
unit-tested implementations that the product does not use:

| File | Unreachable / total funcs | Lines | What it implements |
|------|---------------------------|-------|--------------------|
| `pkg/generator/internal/schema/mapper.go` | 29 / 29 | 1744 | "value mapper" code generator (`GenerateValueMappersFile`) |
| `pkg/transformer/keywords_advanced.go` | 23 / 23 | 643 | `const`/`not`/`if`/`dependent*`/numeric/array/object keyword mapping |
| `pkg/transformer/validator_inference.go` | 14 / 14 | 494 | `InferValidators` / `ApplyValidators` |
| `pkg/transformer/normalizer_allof.go` | 15 / 15 | 388 | `FlattenAllOf` and merge helpers |
| `pkg/transformer/plan_modifier_inference.go` | 8 / 8 | 250 | `InferPlanModifiers` / `ApplyPlanModifiers` |
| `pkg/transformer/normalizer_polymorphism.go` | 8 / 8 | 249 | `NormalizeOneOf` / `NormalizeAnyOf` |
| `pkg/generator/internal/schema/model.go` | 11 / 11 | 218 | plain API model generator (`GenerateModelFile`) |
| `pkg/transformer/normalizer_params.go` | 5 / 5 | 114 | parameter `$ref` resolution / merge |
| `pkg/transformer/normalizer_security.go` | 1 / 1 | 34 | `NormalizeOperationSecurity` |
| `pkg/generator/model.go` | 2 / 2 | 29 | `ModelFile` / `ModelFiles` |
| `pkg/generator/mapper.go` | 1 / 1 | 17 | `ValueMappersFile` |

That is about 4,180 lines. Further partially-dead files include
`pkg/transformer/ephemeral.go` (12 of 16 functions: `InferEphemeralResources`
and helpers), `action.go` (`InferActions`), `datasource.go` (`InferDataSources`,
`InferListResources`), `filter.go` (`FilterResources`, `ShouldInclude`,
`PackageFor`), `pkg/parser/spec.go` (12 `MarshalJSON`/`UnmarshalJSON` methods),
`pkg/generator/tests.go` (mapper test emitters), and
`pkg/generator/astgen/astgen.go` (7 builders).

Why this matters beyond tidiness:

1. **The live pipeline does the same jobs elsewhere, differently.** Validators are
   emitted by the generator straight from `SchemaIR` constraint fields
   (`internal/schema/standard_validators.go`), allOf is merged by
   `mergeAllOfSchemaSpec` (`from_parser.go:1085-1217`, first-wins) rather than
   `FlattenAllOf`, and action/ephemeral/list classification is re-implemented
   in `pkg/api/handler.go` (which carries comments such as
   `handler.go:3766` "agrees with transformer.InferActions instead of running a
   parallel heuristic"). Two implementations of one rule drift; ARCH-01 is a
   drift that already happened.
2. **Tests and coverage vouch for code that does not run.** `pkg/transformer`
   reports 91.3% coverage and `internal/schema` 94.2%, a meaningful share of it
   earned by exercising these files. A green suite says little about the
   corresponding live behavior.
3. **Docs describe the dead API as the architecture.** `pkg/transformer/doc.go:26-54`
   lists `ApplyOverrides`, `InferActions`/`InferDataSources`/
   `InferEphemeralResources`, `InferValidators`/`ApplyValidators` as the package
   surface; `AGENTS.md` says operation inference "is unified with the
   transformer's inference layer".

Full list: run `go run golang.org/x/tools/cmd/deadcode@latest ./...`. Some entries
are harmless convenience wrappers (`ApplyOverrides` → the live
`ApplyOverridesWithDiagnostics`, `ManagedResourceSchema`, `config.Load`); the
whole-file cases above are not.

<a id="arch-03"></a>

### ARCH-03 The pipeline is orchestrated inside the HTTP handler package

- Severity: **Medium** · Category: `maintainability`
- Location: `pkg/api/handler.go` (4,872 lines, 165 functions),
  `cmd/eidos/generate.go:195`
- Evidence: **Read**

`eidos generate` builds the IR by calling `api.BuildProviderIRWithName`
(`cmd/eidos/generate.go:195`). `pkg/mcp` (4 source files), the generator's own
tests (`golden_test.go`, `compile_corpus_test.go`) and `testfixtures/live` also
import `pkg/api` to run the pipeline. `handler.go` therefore contains — next to
the one documented HTTP endpoint — CRUD grouping (`buildGroupedResources`),
import-format derivation, override pre-/post-processing, action/function/
ephemeral classification and a family of `warn*` diagnostics.

This contradicts the layering documented in `AGENTS.md` ("CLI → Parser →
Transformer → IR → Generator … each stage is testable independently"; `pkg/api`
is not in that diagram) and is the root cause of ARCH-02: the transformer's
inference entry points were superseded by logic that grew in `pkg/api`. A
4,872-line file is also exempted from nothing — `gocognit` stays on — but is
hard to review, and core generation semantics are owned by a package named for
a transport.

---

## CI, release and repository hygiene

<a id="ci-01"></a>

### CI-01 Pinned toolchain has a reachable net/http vulnerability; CI `vuln` job fails

- Severity: **Medium** · Category: `security`, `ci`
- Location: `go.mod` (`toolchain go1.26.10`), `pkg/api/handler.go:107`,
  `cmd/eidos/api.go:126`
- Evidence: **Reproduced**

```
$ govulncheck ./...
Vulnerability #1: GO-2026-6859
    HTTP/1 server crash due to MaxBytesReader header race in net/http
    Found in: net/http@go1.26.10      Fixed in: net/http@go1.26.11
    ... cmd/eidos/api.go:126:28: eidos.serveGracefully calls http.Server.Serve
Your code is affected by 1 vulnerability from the Go standard library.
(exit status 3)
```

`eidos api` is an HTTP/1 server that wraps request bodies in
`http.MaxBytesReader` (`handler.go:107`), which is the affected pattern. Release
binaries and the GHCR image are built from the `go.mod` toolchain, so they ship
it. The CI `vuln` job (`.github/workflows/ci.yml:254-279`) runs the same command
and fails on this revision. Default bind is `127.0.0.1`, which limits exposure.

The same scan reports `golang.org/x/sys@v0.41.0` — GO-2026-5024 (Windows-only,
fixed in v0.44.0) — as required but not called.

<a id="ci-02"></a>

### CI-02 Sample-provider drift check cannot see newly generated files

- Severity: **Medium** · Category: `ci`
- Location: `.github/workflows/ci.yml:95-99`
- Evidence: **Reproduced**

```yaml
rm -rf examples/mycloud-provider
go run ./cmd/eidos generate --spec test/specs/mycloud.yaml --output examples/mycloud-provider
git diff --exit-code -- examples/mycloud-provider/
```

`git diff` ignores untracked files. If the generator starts emitting a file that
was never committed to the sample, the step exits 0 and the checked-in sample
silently lacks it (demonstrated in a scratch repository: new untracked file,
`git diff --exit-code` → 0). Modified and deleted files are caught; additions
are not. `git status --porcelain` or `git add -N` first would see them.

<a id="ci-03"></a>

### CI-03 `release.yml` can publish `:latest` from a non-release ref

- Severity: **Medium** · Category: `ci`
- Location: `.github/workflows/release.yml:20-24,74-119`
- Evidence: **Read**

The `docker` job runs on `workflow_dispatch` as well as on `v*` tags, does not
depend on the `release` job, and always pushes
`ghcr.io/signalbreak-labs/eidos:${{ github.ref_name }}` **and** `:latest` with
`VERSION=${{ github.ref_name }}`. Dispatching the workflow from a branch
publishes that branch build as `:latest` (reporting `eidos version main`).
Pre-release tags (`v1.2.3-rc1`) also move `:latest`, while GoReleaser marks the
same tag as a prerelease (`.goreleaser.yml:62`).

<a id="ci-04"></a>

### CI-04 Unpinned tools and actions in otherwise SHA-pinned workflows

- Severity: **Low** · Category: `ci`, `security`
- Location: `.github/workflows/ci.yml:276`, `.github/workflows/release.yml:93-105`,
  `Dockerfile:20,39,55`
- Evidence: **Read**

- `go install golang.org/x/vuln/cmd/govulncheck@latest` — every other tool is
  version-pinned.
- `docker/setup-qemu-action@v4`, `docker/setup-buildx-action@v4`,
  `docker/login-action@v4`, `docker/build-push-action@v7` are tag-pinned in a job
  that holds `packages: write` (acknowledged by the comment at `:89-91`, still
  open).
- `Dockerfile`: `golang:1.26-bookworm` is a floating tag (no digest), and
  GoReleaser is installed with `curl -sfL https://goreleaser.com/static/install | sh`
  with no checksum verification.
- `.github/dependabot.yml` has no `docker` ecosystem entry, so base images are
  never proposed for update.

<a id="ci-05"></a>

### CI-05 Release artifacts are not signed or attested

- Severity: **Low** · Category: `gap`, `security`
- Location: `.goreleaser.yml` (no `signs:`/`sboms:` section),
  `.github/workflows/release.yml` (no provenance/attestation step)
- Evidence: **Read**

Binaries, archives and the container image ship with a SHA-256 checksum file
only. There is no signature on the checksum file, no SBOM, and no build
provenance, although the tool itself generates signing configuration for
downstream providers.

<a id="ci-06"></a>

### CI-06 Tests run on Linux only; Windows and macOS are compile-checked

- Severity: **Low** · Category: `ci`, `tests`
- Location: `.github/workflows/ci.yml:52-79,227-249`
- Evidence: **Read**

Windows and macOS are release targets (`.goreleaser.yml:28-37`) but the
`cross-build` job only compiles. Path handling in write mode, `--force` cleanup
and multi-file `$ref` resolution are never executed on a non-Linux filesystem
(case-insensitive, `\` separators).

<a id="ci-07"></a>

### CI-07 Codecov gate is far below actual coverage

- Severity: **Low** · Category: `ci`
- Location: `codecov.yml:6-8,19`
- Evidence: **Reproduced**

The file states "Measured aggregate coverage is ~80%" and gates at 78%. Measured
coverage at this revision is 93.3%, so total coverage could fall by fifteen
points before the project gate reacts.

<a id="ci-08"></a>

### CI-08 `eidos --version` reports `0.1.0-dev` outside GoReleaser/Docker builds

- Severity: **Low** · Category: `bug`
- Location: `cmd/eidos/root.go:10`
- Evidence: **Reproduced**

```
$ go build -o eidos ./cmd/eidos && ./eidos --version
eidos version 0.1.0-dev
```

The default is a hard-coded literal ten minor versions behind the released
`0.10.1` (`.release-please-manifest.json`). `go install …/cmd/eidos@v0.10.1` — the
documented Linux install path (`.goreleaser.yml:72-73`) — gets no ldflags and
reports the stale value; `debug.ReadBuildInfo` is not consulted.

<a id="ci-09"></a>

### CI-09 `make` targets write untracked files into the repository root

- Severity: **Low** · Category: `maintainability`
- Location: `Makefile:19,128-141`, `.gitignore`
- Evidence: **Read**

`make generate` writes `./generated/` and `make gen-config` writes
`./mycloud-generator.yaml`; neither path is in `.gitignore`.

<a id="ci-10"></a>

### CI-10 Dependabot auto-merge gates on `github.actor`

- Severity: **Low** · Category: `security`, `ci`
- Location: `.github/workflows/dependabot-auto-merge.yml:11,19`
- Evidence: **Read**

The job runs on `pull_request_target`, mints an app token that is on the `main`
ruleset bypass list, and is guarded by `github.actor == 'dependabot[bot]'`.
`github.actor` is the account that triggered the event, not the PR author; the
robust check is `github.event.pull_request.user.login`. The practical exposure is
limited because `dependabot/fetch-metadata` yields no `update-type` for PRs not
authored by Dependabot, which skips the merge step — but that is a property of
the action, not of this workflow's guard.

<a id="ci-11"></a>

### CI-11 Opt-in live acceptance test is not run by any CI job

- Severity: **Low** · Category: `ci`, `tests`
- Location: `testfixtures/live/live_test.go:36-39`, `.github/workflows/ci.yml`
- Evidence: **Reproduced** (passes locally in 6.7 s with `TF_ACC=1`)

`TestAccLiveProviders` skips unless `TF_ACC=1`; no workflow sets it. The
`mock-e2e` job runs three `pkg/generator` tests instead. The live test can rot
unnoticed.

---

## Test suite

<a id="test-01"></a>

### TEST-01 Golden snapshots record only a 64-bit hash of each file

- Severity: **Medium** · Category: `tests`
- Location: `pkg/generator/golden_test.go:90-120`, `testfixtures/golden/*.golden.json`
- Evidence: **Read**

Each golden entry is `{path, reason, body_hash}` with an FNV-1a 64-bit hash. A
change in generated content shows up in review as a changed hash with no diff.
Only `mycloud.yaml` has a full checked-in output (`examples/mycloud-provider/`);
for the other 19 reference specs a regression in emitted code is
indistinguishable from an intended change, and `EIDOS_UPDATE_GOLDEN=1` blesses
either. The compile corpus (`TestGoldenFiles_Compile`) catches non-compiling
output but not wrong output.

<a id="test-02"></a>

### TEST-02 Coverage is inflated by tests of unreachable code

- Severity: **Medium** · Category: `tests`
- Location: test files for the modules listed in ARCH-02; 23 files named
  `*coverage*_test.go` (9,004 lines)
- Evidence: **Read**

See ARCH-02 point 2. Roughly 4,000 lines of production code are executed only
by tests. File names such as `coverage_sub70_test.go` and
`coverage_mopup_test.go` indicate tests written to move the number; several
target the dead files directly (for example `coverage_mopup_test.go:62-66` calls
`warnIntRangeDropped` from `keywords_advanced.go`).

<a id="test-03"></a>

### TEST-03 Nine tests can only fail by panicking

- Severity: **Low** · Category: `tests`
- Location: `pkg/api/coverage_handler2_test.go:626`,
  `pkg/mcp/coverage2_test.go:578`, `pkg/parser/circular_test.go:559`,
  `pkg/parser/mark_test.go:175`, `pkg/specsource/specsource_test.go:522`,
  `pkg/transformer/coverage_mopup_test.go:62,114`,
  `pkg/transformer/from_parser_test.go:808`,
  `pkg/transformer/writeonly_test.go:11`
- Evidence: **Reproduced** (AST scan of all 2,271 `Test*` functions for bodies
  with no `t.Error*`/`t.Fatal*`/`t.Fail*` and no helper receiving `t`)

Most are deliberate nil-guard checks. Two deserve attention:
`TestSchemaSpecFromParserDepthCap` discards the result of a 5,000-level-deep
conversion, so it does not check where the cap truncates or that anything is
reported; `TestPinnerConcurrency` is meaningful only under `-race`.

---

## Documentation

<a id="doc-01"></a>

### DOC-01 Code and generated output cite a document that does not exist

- Severity: **Low** · Category: `docs`
- Location: 22 files, e.g. `pkg/generator/client.go:210,292,450`,
  `pkg/generator/resource_crud.go:88,115,438,481,553,682,794,1412`,
  `pkg/transformer/resource_schema.go:397,490,563,1309,1368,1598,1758,1904`,
  `pkg/ir/resource.go:237`, `pkg/ir/datasource.go:22`,
  `pkg/generator/compile_corpus_test.go:16`
- Evidence: **Reproduced** (`grep -rn REMAINING_GAPS`)

Comments reference `REMAINING_GAPS §1` … `§6`. No such file exists;
`docs/FINAL_GAPS.md` was removed and folded into `PROJECT_DESIGN.md` §23, whose
numbering differs. The reference also leaks into **generated** code:
`examples/mycloud-provider/internal/client/client.go:26,108,266` tells provider
authors to see "REMAINING_GAPS §1", a document they will never have.

<a id="doc-02"></a>

### DOC-02 User-facing text leaks internal tracker IDs

- Severity: **Low** · Category: `docs`
- Location: `cmd/eidos/mcp.go` (help text), assorted comments
- Evidence: **Reproduced**

`eidos mcp --help` ends its description with "(N-61)". Identifiers of the same
family (`M-13`, `M-18`, `M-41`, `M-60`, `N-47`, `N-49`, `G14`, `G18`, `G39`,
`L-14`) appear throughout comments and in `.golangci.yml` with no index that
resolves them.

---

## Design decisions worth revisiting

<a id="design-01"></a>

### DESIGN-01 Resources with a server-assigned ID are non-importable by default

- Severity: **Low** · Category: `gap`
- Location: `pkg/api/handler.go:2927-2941` (`warnNotImportable`),
  `docs/usage.md:495` (`allow_computed_import`)
- Evidence: **Reproduced**

For the most common REST shape — `POST /widgets` returns a server-generated,
`readOnly` `id` — the generated resource has no `ImportState` and the run prints
"import suppressed: import target is computed-only … the practitioner cannot know
the value before the first read, so an import referencing it cannot succeed."
Four of the twenty golden specs carry this warning. The stated rationale does
not hold for import: importing by a server-assigned ID looked up in the API or
its UI is the normal Terraform workflow, and
`resource.ImportStatePassthroughID` on a Computed attribute is the canonical
implementation. The behavior is documented and has an opt-in
(`allow_computed_import`), so this is a default-choice issue, not a silent one.

---

## Index of findings

Sorted by severity, then area. Each ID links to the full entry.

| ID | Severity | Category | Finding |
|----|----------|----------|---------|
| [RES-01](audit/gen-resource.md#res-01) | critical | bug | Write-only attributes are never sent to the API (Create/Update build the body from the plan, where write-only values… |
| [SCH-08](audit/gen-schema.md#sch-08) | critical | security | A backtick in a spec property name injects arbitrary Go code into the generated provider (struct-tag breakout) |
| [ARCH-01](#arch-01) | high | silent-drop, docs | Constraint keywords are dropped silently; documented validators are never emitted |
| [LEX-01](audit/parser-lexer.md#lex-01) | high | bug | A comment after a key that has a nested block value is rejected, or silently re-nests the children |
| [LEX-02](audit/parser-lexer.md#lex-02) | high | bug | Unquoted mapping keys that contain a colon are rejected (OAuth scopes `read:pets:`, custom-method paths `/v1/{name}:c… |
| [LEX-03](audit/parser-lexer.md#lex-03) | high | bug | A value placed on the line after its key is mis-read unless it is a simple colon-free plain scalar |
| [LEX-05](audit/parser-lexer.md#lex-05) | high | silent-drop | YAML merge keys (`<<: *anchor`) are kept as a literal key named `<<`; generated provider gets an attribute named `""` |
| [LEX-14](audit/parser-lexer.md#lex-14) | high | security | Quadratic-time parsing of multi-line quoted scalars and anchor chains (CPU DoS; an unbalanced quote makes a large spe… |
| [LEX-17](audit/parser-lexer.md#lex-17) | high | bug | All numbers are lexed as float64: `maximum: 9223372036854775807` generates a provider that does not compile; integers… |
| [PRS-01](audit/parser-versions.md#prs-01) | high | bug | Same-document `$ref` is resolved by its last path segment only, so nested JSON pointers bind to the wrong schema (or… |
| [PRS-02](audit/parser-versions.md#prs-02) | high | silent-drop | Same-document path-item `$ref` is never resolved: every operation behind it is silently dropped (incl. OpenAPI 3.1 `c… |
| [PRS-03](audit/parser-versions.md#prs-03) | high | bug | `validateRefs` counts DFS stack depth as "reference nesting": any spec whose schema graph has a simple path of more t… |
| [PRS-04](audit/parser-versions.md#prs-04) | high | bug | Swagger 2.0 `in: body` / `in: formData` parameters given as `$ref` are not turned into a request body: Create is wire… |
| [PRS-05](audit/parser-versions.md#prs-05) | high | security | Relative file `$ref` escapes the spec directory (`../` traversal, symlinks) and has no regular-file / read-size guard… |
| [XFC-01](audit/transformer-core.md#xfc-01) | high | bug | Query/header parameters folded into a resource schema are also serialized into the JSON request body |
| [XFC-02](audit/transformer-core.md#xfc-02) | high | gap + silent-drop | Canonical nested resource (`/orgs/{org}/repos/{repoId}`) is generated fully unwired, with no parent attribute and no… |
| [XFC-03](audit/transformer-core.md#xfc-03) | high | bug | `readOnly` is honored only at the top level: nested `readOnly` properties become Required / settable |
| [XFC-04](audit/transformer-core.md#xfc-04) | high | bug | Properties wrapped in `allOf: [{$ref: …}]` lose readOnly / enum / bounds / uniqueItems / description (a required+read… |
| [XFC-05](audit/transformer-core.md#xfc-05) | high | silent-drop | `properties` + `oneOf`/`anyOf` on the same schema: every declared property is silently dropped |
| [XFC-06](audit/transformer-core.md#xfc-06) | high | bug | Nested properties that collide after name sanitization produce duplicate map keys — generated provider does not compi… |
| [XFC-07](audit/transformer-core.md#xfc-07) | high | bug | Integer bounds are carried as `float64`: `maximum: 9223372036854775807` (MaxInt64), `format: uint64` maxima, or a fra… |
| [XFC-08](audit/transformer-core.md#xfc-08) | high | nondeterminism | Data source attributes: colliding response property names resolve by map-iteration order (nondeterministic output, no… |
| [XFC-09](audit/transformer-core.md#xfc-09) | high | bug | Specs without `operationId`: collection GET and instance GET derive the same name, so generation fails outright |
| [XFF-01](audit/transformer-features.md#xff-01) | high | security | camelCase `*Token` properties are not marked Sensitive (token rule only works on snake_case wire names) |
| [XFF-02](audit/transformer-features.md#xff-02) | high | silent-drop | `id_attribute` naming a missing (or camelCase-spelled) attribute silently un-wires the whole resource |
| [XFF-05](audit/transformer-features.md#xff-05) | high | bug | `naming.resource_prefix` / `datasource_prefix` / `resource_suffix` corrupt the Terraform type name and silently disab… |
| [XFF-06](audit/transformer-features.md#xff-06) | high | bug | `split_resources` emits variant resources whose every attribute is Computed-only and whose create body never carries… |
| [XFF-11](audit/transformer-features.md#xff-11) | high | bug | HTTP auth scheme names are matched case-sensitively by the interceptor generator: `scheme: Bearer` / `Basic` exposes… |
| [XFF-12](audit/transformer-features.md#xff-12) | high | silent-drop | `security.scheme` naming no declared scheme silently produces a provider with no authentication (and the documented e… |
| [RES-02](audit/gen-resource.md#res-02) | high | bug | Update builds its URL from the *planned* values of path-identity attributes, which carry no RequiresReplace — renamin… |
| [RES-03](audit/gen-resource.md#res-03) | high | robustness | Any failure after a successful create request orphans the remote object (no state is saved; re-apply creates a duplic… |
| [RES-04](audit/gen-resource.md#res-04) | high | bug | Create/Update leave unknown values in state when the response omits a nested object (or has no body) → "Provider retu… |
| [RES-05](audit/gen-resource.md#res-05) | high | bug | Nested attributes the API does not echo are nulled in state (write-only style nested secrets) → "Provider produced in… |
| [RES-06](audit/gen-resource.md#res-06) | high | bug | Null and unknown attributes nested inside an object are sent as explicit JSON `null` (top-level ones are omitted) |
| [RES-07](audit/gen-resource.md#res-07) | high | bug | Update request bodies carry every read-only / computed attribute (id, created_at, …) copied out of state |
| [RES-09](audit/gen-resource.md#res-09) | high | bug | Changing only the `timeouts` block of a resource without an Update operation plans a destroy/recreate (or fails with… |
| [RES-10](audit/gen-resource.md#res-10) | high | bug | `removed_attributes` / `removed_blocks` state upgrades fail on any non-null prior value (prior field typed Dynamic ca… |
| [RES-11](audit/gen-resource.md#res-11) | high | bug | Multi-step state upgrades silently lose data: each upgrader's prior schema reverses only its own step, but the framew… |
| [RES-12](audit/gen-resource.md#res-12) | high | silent-drop | A managed resource that cannot be wired degrades to a non-functional scaffold with no generation-time diagnostic; its… |
| [RES-13](audit/gen-resource.md#res-13) | high | silent-drop | Nested properties the renderer cannot express are dropped from the resource schema with no diagnostic (nested collect… |
| [RES-14](audit/gen-resource.md#res-14) | high | bug | A collection read whose response is a bare JSON array is wired with an object decoder — every Read fails at runtime |
| [RES-15](audit/gen-resource.md#res-15) | high | bug | Generated provider does not compile when a resource has a property named `timeouts` and timeouts are configured (`Tim… |
| [RES-16](audit/gen-resource.md#res-16) | high | bug | Multipart create/update with two or more required file parameters does not compile (`no new variables on left side of… |
| [SCH-01](audit/gen-schema.md#sch-01) | high | bug | Non-string element enum plus a size bound emits an unused `stringvalidator` import (provider does not compile) |
| [SCH-03](audit/gen-schema.md#sch-03) | high | robustness | One RE2-incompatible `pattern` (or fractional integer multipleOf/exclusive bound) aborts the whole generation; `--dry… |
| [SCH-09](audit/gen-schema.md#sch-09) | high | bug | oneOf/anyOf union values do not round-trip: the decoder picks the first alternative that accepts the JSON, not the on… |
| [PRV-01](audit/gen-provider.md#prv-01) | high | bug | Construct named `*_test` emits its implementation into a `_test.go` file; generated provider does not compile |
| [PRV-02](audit/gen-provider.md#prv-02) | high | bug | Construct names ending in a GOOS/GOARCH token get filename build constraints; provider fails to build on other platfo… |
| [PRV-03](audit/gen-provider.md#prv-03) | high | bug | Generated client retries every method, including non-idempotent POST, on any 5xx/429/transport error |
| [BOD-01](audit/gen-bodies.md#bod-01) | high | bug | Wired ephemeral Renew/Close makes Open fail: lifecycle params are stashed in private state as raw bytes, not JSON |
| [BOD-02](audit/gen-bodies.md#bod-02) | high | bug | Ephemeral with wired Open but unwired Close/Renew errors on every Close, with no generation-time diagnostic |
| [BOD-03](audit/gen-bodies.md#bod-03) | high | bug | List resource identity falls back to the item's `id` for every identity attribute, including parent path parameters |
| [BOD-12](audit/gen-bodies.md#bod-12) | high | security | Link-header pagination replaces the whole request URL with the server-supplied value |
| [BOD-20](audit/gen-bodies.md#bod-20) | high | bug | Resource `<x>_list` plus the list resource paired with resource `<x>` produce the same Go type: the generated provide… |
| [GTD-23](audit/gen-testsdocs.md#gtd-23) | high | bug | Starter-config `auth:` entries are all applied to the first scheme of each type, so a regenerated provider sends one… |
| [CLI-01](audit/surface-cli.md#cli-01) | high | security | `--force` stale-file cleanup deletes any path listed in `.eidos-generated.json`, including outside `--output` |
| [API-01](audit/surface-api.md#api-01) | high | security | API: a 3 KB spec makes one request burn 16 s CPU, 1.7 GB RSS and return an 88 MB body ($ref fan-out is expanded expon… |
| [API-10](audit/surface-api.md#api-10) | high | bug | MCP `eidos/generate`: a write refused for "would overwrite" still leaves generated files behind (incl. a GitHub Actio… |
| [API-12](audit/surface-api.md#api-12) | high | silent-drop | MCP: supplying `config` silently nulls every YAML alias in the spec, so MCP output diverges from the CLI for the same… |
| [API-19](audit/surface-api.md#api-19) | high | bug | Actions with a non-JSON, non-form request body (XML, octet-stream, ...) are wired to send JSON: the IR never carries… |
| [API-22](audit/surface-api.md#api-22) | high | security | Quadratic CRUD re-inference: a 378 KB spec takes 25 s, a 757 KB spec 86 s (response then undeliverable); the handler… |
| [API-31](audit/surface-api.md#api-31) | high | silent-drop | `$ref` parameters (`components/parameters`) and path-item-level query/header parameters are never sent: the practitio… |
| [API-32](audit/surface-api.md#api-32) | high | silent-drop | A collection-POST operationId that starts with an "action verb" (`sendMessage`, `submitOrder`, `scheduleJob`, `deploy… |
| [E2E-01](audit/e2e-realworld.md#e2e-01) | high | bug | Any spec whose OAuth2 scheme is `implicit`-only cannot be generated: `generate --output` and `generate-config` both f… |
| [E2E-04](audit/e2e-realworld.md#e2e-04) | high | bug | Path-keyword substring matching overrides CRUD inference: `/releases` becomes an ephemeral resource that POSTs on eve… |
| [E2E-06](audit/e2e-realworld.md#e2e-06) | high | bug | In-house YAML lexer cannot parse flow collections that span lines |
| [E2E-07](audit/e2e-realworld.md#e2e-07) | high | bug | A response with `description: ""` is rejected as "missing the required 'description' field" (blocks PagerDuty, Vercel… |
| [E2E-08](audit/e2e-realworld.md#e2e-08) | high | bug | A schema property named `$ref` is rejected as an invalid reference (blocks the Kubernetes spec) |
| [E2E-20](audit/e2e-realworld.md#e2e-20) | high | bug | Data source whose response is an array of a discriminated `oneOf` does not compile: `schema/validator` is imported bu… |
| [E2E-21](audit/e2e-realworld.md#e2e-21) | high | bug | A path parameter that shares its name with an object-typed response property is overwritten by it: ephemeral resource… |
| [E2E-25](audit/e2e-realworld.md#e2e-25) | high | silent-drop | A path parameter followed by a suffix in the same segment (`/Calls/{Sid}.json`) is not recognised as a parameter: CRU… |
| [E2E-28](audit/e2e-realworld.md#e2e-28) | high | bug | A deprecated parameter on an operation that becomes a provider function emits `DeprecationMessage` on a `function.*Pa… |
| [ADV-01](audit/e2e-adversarial.md#adv-01) | high | bug | Two properties that normalize to the same attribute name produce a non-compiling data source |
| [ADV-02](audit/e2e-adversarial.md#adv-02) | high | bug | `--dry-run` reports success (exit 0, no error diagnostic) for specs whose real generation fails |
| [ADV-05](audit/e2e-adversarial.md#adv-05) | high | bug | A `DynamicAttribute` configured with a list always fails apply ("wrong final value type: tuple required"); arrays of… |
| [ADV-08](audit/e2e-adversarial.md#adv-08) | high | silent-drop | Operation inputs silently dropped or mis-serialized on managed resources: cookie parameters, DELETE request bodies, p… |
| [ADV-15](audit/e2e-adversarial.md#adv-15) | high | bug | Specification extensions (`x-*`) on the Paths, Responses and Components objects are parsed as path items / responses… |
| [ADV-16](audit/e2e-adversarial.md#adv-16) | high | bug | Any spec with an `openIdConnect` security scheme cannot be generated: write mode fails on its own starter `generator.… |
| [ADV-17](audit/e2e-adversarial.md#adv-17) | high | bug | `x-terraform-force-new` (and `force_new`) on an Optional+Computed or read-only attribute makes every in-place update… |
| [ADV-18](audit/e2e-adversarial.md#adv-18) | high | bug | A `oneOf`/`anyOf` nested directly inside another union cannot be decoded: create succeeds remotely, then fails with "… |
| [DCS-02](audit/docs.md#dcs-02) | high | docs / silent-drop | Spec `writeOnly: true` is documented as auto-generating a `<name>_wo` write-only argument; it is silently rendered as… |
| [DCS-03](audit/docs.md#dcs-03) | high | docs / bug | Documented `--dynamic-release` flow produces a workflow that cannot regenerate: `spec_path` does not default to `spec… |
| [ARCH-02](#arch-02) | medium | maintainability, tests | Roughly 200 functions, including eleven whole files, are unreachable from the CLI |
| [ARCH-03](#arch-03) | medium | maintainability | The pipeline is orchestrated inside the HTTP handler package |
| [CI-01](#ci-01) | medium | security, ci | Pinned toolchain has a reachable net/http vulnerability; CI `vuln` job fails |
| [CI-02](#ci-02) | medium | ci | Sample-provider drift check cannot see newly generated files |
| [CI-03](#ci-03) | medium | ci | `release.yml` can publish `:latest` from a non-release ref |
| [TEST-01](#test-01) | medium | tests | Golden snapshots record only a 64-bit hash of each file |
| [TEST-02](#test-02) | medium | tests | Coverage is inflated by tests of unreachable code |
| [LEX-04](audit/parser-lexer.md#lex-04) | medium | silent-drop | Flow collections that the flow parser cannot parse silently become plain strings (trailing commas, `{a, b}`, `[k: v]`) |
| [LEX-06](audit/parser-lexer.md#lex-06) | medium | bug | Explicit keys (`? key` / `: value`) are only partly supported: first-entry blocks become one string, block values are… |
| [LEX-09](audit/parser-lexer.md#lex-09) | medium | bug | Folded block scalars (`>`) collapse multiple blank lines and drop blank lines around more-indented text |
| [LEX-18](audit/parser-lexer.md#lex-18) | medium | nondeterminism | `nodeInt` converts out-of-range floats with an unchecked `int(f)`: negative size bounds, architecture-dependent outpu… |
| [LEX-19](audit/parser-lexer.md#lex-19) | medium | gap | Unquoted numeric/boolean-looking text in string positions is typed by the lexer and then rejected or dropped; `info.v… |
| [LEX-20](audit/parser-lexer.md#lex-20) | medium | security | `MaxMemoryBytes` is only checked after the lexer has built the whole AST; a 10 MiB input retains ~0.5–0.7 GiB |
| [LEX-22](audit/parser-lexer.md#lex-22) | medium | tests | Lexer tests pin non-YAML behavior and there is no differential or fuzz test for the hand-written YAML parser |
| [PRS-07](audit/parser-versions.md#prs-07) | medium | silent-drop | Percent-encoded `$ref` fragments pass validation but are never resolved in the model |
| [PRS-08](audit/parser-versions.md#prs-08) | medium | bug | OpenAPI 3.1 required-field rules are inverted: an operation without `responses` is a hard error, a response without `… |
| [PRS-09](audit/parser-versions.md#prs-09) | medium | nondeterminism | Parser diagnostics are emitted in Go map-iteration order |
| [PRS-10](audit/parser-versions.md#prs-10) | medium | silent-drop | Swagger 2.0 `collectionFormat` is lost for `csv` (incl. the 2.0 default) and `tsv`: array query parameters are always… |
| [PRS-11](audit/parser-versions.md#prs-11) | medium | bug | Swagger 2.0 server URL synthesis emits unusable base URLs without a diagnostic (no `schemes` -> `//host/base`; `baseP… |
| [PRS-12](audit/parser-versions.md#prs-12) | medium | silent-drop | Keywords beside a `$ref` are dropped without a diagnostic, including in OpenAPI 3.1 where they must apply (`readOnly`… |
| [PRS-13](audit/parser-versions.md#prs-13) | medium | robustness | Circular-reference detection is roughly cubic in the number of mutually-referencing schemas (2 minutes of CPU for a 3… |
| [PRS-14](audit/parser-versions.md#prs-14) | medium | gap | Keyword/type validation never descends into response bodies, response headers or media-type examples |
| [PRS-15](audit/parser-versions.md#prs-15) | medium | bug | Swagger 2.0 body/formData parameters bypass required-field validation: a nameless formData parameter generates an att… |
| [XFC-10](audit/transformer-core.md#xfc-10) | medium | bug + silent-drop | Request/response type conflicts for the same property are resolved in favor of the response with no diagnostic (wrong… |
| [XFC-11](audit/transformer-core.md#xfc-11) | medium | bug | Response-envelope heuristic misfires: `$ref`-to-scalar counts as a payload, `{data: …}` is unwrapped even when the re… |
| [XFC-12](audit/transformer-core.md#xfc-12) | medium | bug | CRUD grouping picks the *deepest* parameterized path as the instance path: one extra sibling path silently destroys t… |
| [XFC-13](audit/transformer-core.md#xfc-13) | medium | silent-drop | Parameter `schema: {$ref: …}` and `content`-typed parameters are silently typed as String (arrays included) |
| [XFC-15](audit/transformer-core.md#xfc-15) | medium | gap + docs | Spec-driven pagination detection is computed and thrown away; list data sources read one page with no diagnostic (doc… |
| [XFC-16](audit/transformer-core.md#xfc-16) | medium | silent-drop | `allOf` member that is itself a `oneOf`/`anyOf` is silently discarded |
| [XFC-17](audit/transformer-core.md#xfc-17) | medium | bug | List-resource config schema emits duplicate attributes for parameters that sanitize to the same name — generated prov… |
| [XFC-18](audit/transformer-core.md#xfc-18) | medium | nondeterminism | Diagnostics are emitted in map-iteration order: dry-run summary / validate output differs between identical runs |
| [XFC-19](audit/transformer-core.md#xfc-19) | medium | bug | `ToSnakeCase`/`SanitizeAttributeName` emit names Terraform rejects: non-ASCII letters pass through (runtime panic), s… |
| [XFC-20](audit/transformer-core.md#xfc-20) | medium | gap | Collection and instance paths that name the same parent parameter differently are never paired (and the only diagnost… |
| [XFC-21](audit/transformer-core.md#xfc-21) | medium | bug + docs | Server templates are passed through untouched: variables are never substituted, relative URLs and "no servers" yield… |
| [XFF-04](audit/transformer-features.md#xff-04) | medium | bug | `resource_name` (and the other `*_name` overrides) are written into the Terraform type name unsanitized |
| [XFF-07](audit/transformer-features.md#xff-07) | medium | docs | `polymorphism` config surface: `discriminator` keys are parsed and ignored, per-schema `strategy` is documented but r… |
| [XFF-08](audit/transformer-features.md#xff-08) | medium | silent-drop | `sensitive_attributes` / `computed_attributes` / `exclude_attributes` entries and `datasource_overrides` that match n… |
| [XFF-09](audit/transformer-features.md#xff-09) | medium | silent-drop | A misspelled `operation` in action / ephemeral / list / function overrides fabricates a new, unwired construct instea… |
| [XFF-10](audit/transformer-features.md#xff-10) | medium | bug | `write_only_attributes[].path` is documented for nested attributes but never read: the nested secret stays in state a… |
| [XFF-13](audit/transformer-features.md#xff-13) | medium | gap | Declaring an unsupported security scheme (mutualTLS, HTTP digest/other) aborts generation even when no operation uses… |
| [XFF-14](audit/transformer-features.md#xff-14) | medium | security | Secret-named list/set/map-of-string attributes are never marked Sensitive and are not warned about |
| [XFF-16](audit/transformer-features.md#xff-16) | medium | silent-drop | Polymorphic split runs after every resource override: split resources cannot be targeted by `resource_overrides`, and… |
| [XFF-17](audit/transformer-features.md#xff-17) | medium | bug | `list_resource_overrides`: the documented-required `resource:` key never matches, so the override fabricates an unwir… |
| [XFF-18](audit/transformer-features.md#xff-18) | medium | bug | `include_operations` allow-list is bypassed by every operation without an `operationId` (and `skip_operations` cannot… |
| [XFF-19](audit/transformer-features.md#xff-19) | medium | silent-drop | `exclude_attributes` may remove the identifier (or a create-required body field) with no diagnostic; excluding the id… |
| [XFF-21](audit/transformer-features.md#xff-21) | medium | gap | Documented override keys that are parsed but never applied: `ephemeral_resource_overrides[].result_fields` (incl. `se… |
| [RES-17](audit/gen-resource.md#res-17) | medium | robustness | Null/unknown path-parameter values are substituted as an empty string; Delete then "succeeds" on the resulting 404 |
| [RES-18](audit/gen-resource.md#res-18) | medium | bug | Read never clears an attribute the API stops returning — out-of-band removal of an optional field is invisible (no dr… |
| [RES-19](audit/gen-resource.md#res-19) | medium | bug | Optional query/header/cookie/form parameters are gated on `IsNull()` only — an unknown (not yet computed) value is se… |
| [RES-20](audit/gen-resource.md#res-20) | medium | bug | A `%` in a spec error-response description is emitted as a `fmt.Sprintf` format string — generated provider fails `go… |
| [RES-21](audit/gen-resource.md#res-21) | medium | bug | `2XX` / `default`-only success responses are narrowed to a single hard-coded status; the generic-2xx branch of `succe… |
| [RES-22](audit/gen-resource.md#res-22) | medium | bug | ImportState ignores `req.Identity`: import-by-identity is advertised (`RequiredForImport: true`) but always fails or… |
| [RES-23](audit/gen-resource.md#res-23) | medium | robustness | `import_format` attributes are not validated against the schema — a typo or a non-primitive target generates an Impor… |
| [RES-24](audit/gen-resource.md#res-24) | medium | silent-drop | A path parameter with several enum values is silently pinned to the first one (no diagnostic, no attribute) |
| [RES-25](audit/gen-resource.md#res-25) | medium | bug | Scaffold Create fails *and* writes a fabricated object (`id = "generated"`, unknown values) into state; refresh and d… |
| [SCH-04](audit/gen-schema.md#sch-04) | medium | bug | `minLength`/`maxLength` are enforced in bytes, not characters |
| [SCH-07](audit/gen-schema.md#sch-07) | medium | bug | (cross-scope, parser) An unparseable numeric bound becomes a `0` bound and is emitted as a real validator |
| [SCH-10](audit/gen-schema.md#sch-10) | medium | bug | Discriminator with a partial `mapping` rejects the implicit (schema-name) discriminator values at plan time |
| [SCH-11](audit/gen-schema.md#sch-11) | medium | bug | `Float64MultipleOfValidator` rejects valid negative multiples and large values, and is a no-op for factors below 1e-9 |
| [SCH-12](audit/gen-schema.md#sch-12) | medium | robustness | Integer attributes fail Read/Create when the API returns an integral number in decimal or exponent form (`3.0`, `1e3`) |
| [SCH-15](audit/gen-schema.md#sch-15) | medium | silent-drop | Arrays of objects lose `minItems`/`maxItems`, and oneOf/anyOf array elements lose their `UnionVariantValidator` (both… |
| [PRV-05](audit/gen-provider.md#prv-05) | medium | bug | Unknown or unset credentials, and an unknown `endpoint`, are silently skipped in `Configure` |
| [PRV-06](audit/gen-provider.md#prv-06) | medium | bug | Registry manifest is embedded in each zip instead of being published as a release asset and checksummed |
| [PRV-07](audit/gen-provider.md#prv-07) | medium | security | Trace-log header redaction ignores the spec's own apiKey header name |
| [PRV-08](audit/gen-provider.md#prv-08) | medium | security | apiKey `in: query` credentials leak through transport errors |
| [PRV-09](audit/gen-provider.md#prv-09) | medium | bug | Filtering out a managed resource can leave its paired list resource registered; a filter that matches nothing is sile… |
| [PRV-10](audit/gen-provider.md#prv-10) | medium | bug | OAuth2 token source: token re-fetched on every request when `expires_in` is absent/small; string `expires_in` breaks… |
| [PRV-11](audit/gen-provider.md#prv-11) | medium | gap | `tls_skip_verify` (and trace logging) do not apply to OAuth2/OIDC token and discovery requests |
| [PRV-30](audit/gen-provider.md#prv-30) | medium | bug | apiKey `in: query` credential is dropped from every list request (list data sources and list resources) |
| [BOD-04](audit/gen-bodies.md#bod-04) | medium | gap | Generated Renew is never invoked: Open never sets `RenewAt` |
| [BOD-05](audit/gen-bodies.md#bod-05) | medium | bug | Required request-body input is demoted to Optional+Computed when the response echoes it |
| [BOD-06](audit/gen-bodies.md#bod-06) | medium | bug | Ephemeral whose open response is not a JSON object is wired but can never succeed; the generated happy-path test stil… |
| [BOD-07](audit/gen-bodies.md#bod-07) | medium | bug | List resources ignore the pagination configuration that list data sources honor |
| [BOD-08](audit/gen-bodies.md#bod-08) | medium | robustness | List resource ignores `req.Limit` and buffers every page before the first result; nothing is streamed |
| [BOD-09](audit/gen-bodies.md#bod-09) | medium | bug | `include_resource` decodes the raw API item against the resource schema, so wire-name mismatches drop the resource ob… |
| [BOD-10](audit/gen-bodies.md#bod-10) | medium | bug | Cursor pagination cannot advance on bare-array responses, and the request parameter is forced to equal the response f… |
| [BOD-11](audit/gen-bodies.md#bod-11) | medium | bug | "offset" pagination is page-number only |
| [BOD-13](audit/gen-bodies.md#bod-13) | medium | gap | Functions are generated, documented and exemplified but always error, with no generation-time diagnostic |
| [BOD-19](audit/gen-bodies.md#bod-19) | medium | silent-drop | Unrepresentable nested attributes are dropped from the schema, including under plain objects where Dynamic is valid |
| [BOD-21](audit/gen-bodies.md#bod-21) | medium | silent-drop | Unwired data sources, actions and list resources are emitted with no generation-time diagnostic; a scalar data-source… |
| [GTD-01](audit/gen-testsdocs.md#gtd-01) | medium | bug | Generated `.tftest.hcl` asserts the old stub ID placeholder and cannot pass for wired resources |
| [GTD-02](audit/gen-testsdocs.md#gtd-02) | medium | docs | Generated acceptance tests force `TF_ACC=1`, so plain `go test ./...` always runs them |
| [GTD-04](audit/gen-testsdocs.md#gtd-04) | medium | bug | `%` in spec-derived literals is embedded in a `fmt.Sprintf` format string in generated acceptance tests |
| [GTD-05](audit/gen-testsdocs.md#gtd-05) | medium | security | HCL string literals are produced with Go quoting, so `${` / `%{` and Go-only escapes are emitted unescaped |
| [GTD-06](audit/gen-testsdocs.md#gtd-06) | medium | bug | Placeholder values ignore validators the generator emits (minItems, exclusive float bounds, float multipleOf) |
| [GTD-07](audit/gen-testsdocs.md#gtd-07) | medium | tests | "Coverage" tests assert almost nothing on happy paths |
| [GTD-08](audit/gen-testsdocs.md#gtd-08) | medium | tests | Acceptance lifecycle has no `CheckDestroy` and no `ImportStateVerify`; the mock makes the import step nearly unfailab… |
| [GTD-09](audit/gen-testsdocs.md#gtd-09) | medium | bug | `.tftest.hcl` module renders required nested-object attributes with block syntax |
| [GTD-11](audit/gen-testsdocs.md#gtd-11) | medium | gap | `generate-config` always writes hard-coded global timeouts not derived from the IR |
| [GTD-22](audit/gen-testsdocs.md#gtd-22) | medium | tests | `generate-config` round-trip does not hold: the starter config changes the generated provider for 12 of 19 reference… |
| [GTD-24](audit/gen-testsdocs.md#gtd-24) | medium | bug | Starter-config `open_mapping` / `close_mapping` / `renew_mapping` strings replace the inferred ephemeral mappings, un… |
| [GTD-27](audit/gen-testsdocs.md#gtd-27) | medium | bug | Generated acceptance mock always JSON-decodes the request body, so the lifecycle test fails for form-encoded resources |
| [CLI-03](audit/surface-cli.md#cli-03) | medium | security | SSRF guard does not block the unspecified address (`0.0.0.0`, `[::]`) or CGNAT / other non-public ranges |
| [CLI-04](audit/surface-cli.md#cli-04) | medium | security | OAuth2 client-credentials token request bypasses every remote-fetch safeguard |
| [CLI-05](audit/surface-cli.md#cli-05) | medium | security | `apiKey` spec credential is forwarded to other hosts on redirect |
| [CLI-06](audit/surface-cli.md#cli-06) | medium | robustness | Remote spec fetch breaks behind a proxy named by hostname, and the DNS pin is meaningless behind any proxy |
| [CLI-08](audit/surface-cli.md#cli-08) | medium | robustness | Entry spec and config files are read fully into memory before (or without) the size cap |
| [CLI-09](audit/surface-cli.md#cli-09) | medium | bug | Starter configs record an absolute local spec path, which the dynamic-release workflow then inherits; the checked-in… |
| [CLI-10](audit/surface-cli.md#cli-10) | medium | gap | `generator.yaml` validation is shallow for values the pipeline later assumes are valid |
| [CLI-11](audit/surface-cli.md#cli-11) | medium | gap | Config keys that are parsed, documented as functional, and appear to have no consumer |
| [API-06](audit/surface-api.md#api-06) | medium | bug | MCP `eidos/override-preview` reports applied overrides as "matched: false" (skip: true, resource_name renames) |
| [API-07](audit/surface-api.md#api-07) | medium | bug | MCP `eidos/override-preview` panics (nil IR preview) when the spec does not convert, replacing every real diagnostic |
| [API-11](audit/surface-api.md#api-11) | medium | security | MCP `eidos/generate` dry_run recursively lists any directory on the host (unbounded `stale_files`), and one unreadabl… |
| [API-13](audit/surface-api.md#api-13) | medium | bug | MCP `eidos/suggest-resources`: "ready-to-paste" `override_yaml` is built by raw string concatenation — unusable for s… |
| [API-15](audit/surface-api.md#api-15) | medium | maintainability | Starter-config generation has drifted across the three entry points the docs say "never diverge" (CLI vs MCP vs API `… |
| [API-16](audit/surface-api.md#api-16) | medium | bug | MCP `eidos/generate-config`: `skip_operations` / `include_operations` do not filter the generated config; they leave… |
| [API-20](audit/surface-api.md#api-20) | medium | nondeterminism | Generation is nondeterministic when an override references a duplicated operationId (`resolveOperationByID` ranges ov… |
| [API-21](audit/surface-api.md#api-21) | medium | bug | MCP `eidos/inspect` reports `wired: true` for constructs the generator emits as "not wired" scaffolds |
| [API-25](audit/surface-api.md#api-25) | medium | bug | All seven MCP tool names (`eidos/...`) are invalid per the MCP SDK's own validator; the error is logged to a discarde… |
| [API-33](audit/surface-api.md#api-33) | medium | silent-drop | `resource_overrides` with a misspelled `read_operation` / `update_operation` / `delete_operation` silently produces a… |
| [API-34](audit/surface-api.md#api-34) | medium | bug | Import is suppressed for any resource whose path parameter is camelCase (`/users/{userName}`), even though the read s… |
| [API-35](audit/surface-api.md#api-35) | medium | bug | Operation-level `security: []` (the OpenAPI way to mark an endpoint public) is treated as "inherit the global require… |
| [API-36](audit/surface-api.md#api-36) | medium | silent-drop | `create_operation` / `read_operation` / `update_operation` / `delete_operation` are silently ignored when the overrid… |
| [API-37](audit/surface-api.md#api-37) | medium | bug | `groupIsResource` classifies a PUT-as-create Create as a POST on the collection path, so POST-only heuristics veto up… |
| [E2E-09](audit/e2e-realworld.md#e2e-09) | medium | bug | `$ref` keys inside `example` / `examples.*.value` payloads are resolved as references |
| [E2E-10](audit/e2e-realworld.md#e2e-10) | medium | silent-drop | HEAD, OPTIONS and TRACE operations are dropped without any diagnostic |
| [E2E-16](audit/e2e-realworld.md#e2e-16) | medium | gap | One invalid or unsupported detail anywhere in a spec aborts the whole generation, and `skip_operations` cannot route… |
| [E2E-17](audit/e2e-realworld.md#e2e-17) | medium | gap | Local spec files over 10 MiB are refused, with no override; GitHub, Vercel, Sentry and Cloudflare specs cannot be loa… |
| [E2E-19](audit/e2e-realworld.md#e2e-19) | medium | bug | CLI prints diagnostics without their source location; dry-run JSON has no location field either |
| [E2E-22](audit/e2e-realworld.md#e2e-22) | medium | tests | Generated unit tests fail out of the box for any resource whose Update succeeds with `204 No Content` (Netlify) |
| [E2E-24](audit/e2e-realworld.md#e2e-24) | medium | bug | When write mode fails at render time, every pipeline diagnostic is discarded: the user sees one line instead of 2,170… |
| [E2E-26](audit/e2e-realworld.md#e2e-26) | medium | gap | `POST` on the instance path is never taken as the Update: resources of APIs that update with POST (OpenAI, Stripe, Tw… |
| [ADV-07](audit/e2e-adversarial.md#adv-07) | medium | bug | A `number` enum is emitted as `float64validator.OneOf`, which rejects valid members such as `0.1` |
| [ADV-09](audit/e2e-adversarial.md#adv-09) | medium | silent-drop | Schema keywords `writeOnly`, `deprecated` and `additionalProperties` (next to `properties`) are dropped from managed… |
| [ADV-19](audit/e2e-adversarial.md#adv-19) | medium | bug | OpenAPI 3.1 nullable unions (`anyOf`/`oneOf: [T, {type: "null"}]`, the form FastAPI/pydantic emit for every optional… |
| [ADV-20](audit/e2e-adversarial.md#adv-20) | medium | tests | Generated acceptance test always fails for specs with OR'd global security requirements: the mock demands every schem… |
| [DCS-04](audit/docs.md#dcs-04) | medium | docs | Documented provider layout lists files the generator never emits (`model_<name>.go`, `internal/protocol/value_mappers… |
| [DCS-05](audit/docs.md#dcs-05) | medium | docs | `.eidos-generated.json` bookkeeping manifest and `--force` stale-file deletion are undocumented |
| [DCS-06](audit/docs.md#dcs-06) | medium | docs | `POST /api/v1/validate` example request in usage.md returns `valid: false` |
| [DCS-07](audit/docs.md#dcs-07) | medium | docs | Config keys the code accepts and acts on are missing from the `generator.yaml` reference (`sign_release`, `limits.*`,… |
| [DCS-09](audit/docs.md#dcs-09) | medium | docs | Root sample `generator.yaml` is stale: 19 config warnings when used, and a machine-specific absolute `spec.path` |
| [DCS-10](audit/docs.md#dcs-10) | medium | docs | PROJECT_DESIGN §5.4 says enum/length/range/pattern/items/const constraints emit no validators; they do |
| [DCS-11](audit/docs.md#dcs-11) | medium | docs | Three docs disagree on how nested `oneOf`/`anyOf` render |
| [DCS-12](audit/docs.md#dcs-12) | medium | docs | "Every IR node carries `SourceLocation`" — the IR has no such field |
| [DCS-13](audit/docs.md#dcs-13) | medium | docs | standards.md says every generated body carries the "not wired" scaffold marker; AGENTS.md/README say data sources, ac… |
| [DCS-15](audit/docs.md#dcs-15) | medium | docs | List resources with no paired managed resource are generated but never registered — absent from usage.md "Current lim… |
| [DCS-16](audit/docs.md#dcs-16) | medium | docs | `example`/`x-examples`, `externalDocs` and `tags` are documented as driving generated docs/examples but are parsed an… |
| [DCS-17](audit/docs.md#dcs-17) | medium | docs | AGENTS.md / standards.md hard rule "Go source is emitted only via `astgen`; `text/template` is for text files only" i… |
| [DCS-18](audit/docs.md#dcs-18) | medium | docs | MCP `eidos/generate` has an undocumented `force` argument; without it, writing into an existing directory fails |
| [DCS-19](audit/docs.md#dcs-19) | medium | docs | Per-operation / per-path `servers` overrides are dropped (single base URL), but PROJECT_DESIGN says they are composed… |
| [DCS-20](audit/docs.md#dcs-20) | medium | docs | PROJECT_DESIGN §18.6 says `generate_terraform_tests: true` in generator.yaml emits `.tftest.hcl` files; it does not (… |
| [CI-04](#ci-04) | low | ci, security | Unpinned tools and actions in otherwise SHA-pinned workflows |
| [CI-05](#ci-05) | low | gap, security | Release artifacts are not signed or attested |
| [CI-06](#ci-06) | low | ci, tests | Tests run on Linux only; Windows and macOS are compile-checked |
| [CI-07](#ci-07) | low | ci | Codecov gate is far below actual coverage |
| [CI-08](#ci-08) | low | bug | `eidos --version` reports `0.1.0-dev` outside GoReleaser/Docker builds |
| [CI-09](#ci-09) | low | maintainability | `make` targets write untracked files into the repository root |
| [CI-10](#ci-10) | low | security, ci | Dependabot auto-merge gates on `github.actor` |
| [CI-11](#ci-11) | low | ci, tests | Opt-in live acceptance test is not run by any CI job |
| [DESIGN-01](#design-01) | low | gap | Resources with a server-assigned ID are non-importable by default |
| [DOC-01](#doc-01) | low | docs | Code and generated output cite a document that does not exist |
| [DOC-02](#doc-02) | low | docs | User-facing text leaks internal tracker IDs |
| [TEST-03](#test-03) | low | tests | Nine tests can only fail by panicking |
| [LEX-07](audit/parser-lexer.md#lex-07) | low | silent-drop | YAML tags (`!!str`, `!!int`, custom `!tag`) are kept as literal text in the value |
| [LEX-08](audit/parser-lexer.md#lex-08) | low | bug | Document-start line with trailing content (`--- # comment`) and `%YAML` directives break the document |
| [LEX-10](audit/parser-lexer.md#lex-10) | low | bug | Explicit block-scalar indentation indicator is computed from the wrong base inside a sequence-item mapping and swallo… |
| [LEX-11](audit/parser-lexer.md#lex-11) | low | bug | Scalar typing differs from YAML: `0x`/`0o` integers stay strings, mixed-case `nUll`/`tRue` become null/bool, hex floa… |
| [LEX-13](audit/parser-lexer.md#lex-13) | low | robustness | An invalid escape in a double-quoted scalar is reported as an unterminated string / stray content on the next line |
| [LEX-15](audit/parser-lexer.md#lex-15) | low | bug | A JSON spec with a UTF-8 BOM is rejected with an unrelated YAML error |
| [LEX-16](audit/parser-lexer.md#lex-16) | low | bug | `detectOpenAPIVersion` accepts signed, zero-padded and negative-patch version strings |
| [LEX-21](audit/parser-lexer.md#lex-21) | low | bug | `nodeFloat` re-parses string scalars, re-admitting `NaN`/`Inf` (which `inferScalar` deliberately keeps as strings) an… |
| [LEX-23](audit/parser-lexer.md#lex-23) | low | maintainability | Doc comments attached to the wrong functions; package doc contradicts the code |
| [LEX-24](audit/parser-lexer.md#lex-24) | low | maintainability | Cross-scope note: MCP tools parse the same YAML spec with yaml.v3 when a `config` is supplied, and with the in-house… |
| [LEX-25](audit/parser-lexer.md#lex-25) | low | robustness | Tabs are accepted as indentation and several invalid YAML documents are accepted with invented values |
| [LEX-26](audit/parser-lexer.md#lex-26) | low | bug | Block-scalar edge cases differ from YAML (keep-chomping at EOF, whitespace-only lines, leading blank lines, tab-inden… |
| [LEX-27](audit/parser-lexer.md#lex-27) | low | bug | Plain-scalar continuation is rejected when the first line types as a number/bool/null; an anchor on its own line is n… |
| [LEX-28](audit/parser-lexer.md#lex-28) | low | silent-drop | Sequence-item / explicit-key sibling merge silently discards a block that is not a mapping |
| [LEX-29](audit/parser-lexer.md#lex-29) | low | robustness | Nil map keys are guarded in some helpers and dereferenced in others |
| [LEX-30](audit/parser-lexer.md#lex-30) | low | bug | `findMapEntry` and `forEachEntry` disagree on non-string keys from flow mappings |
| [LEX-31](audit/parser-lexer.md#lex-31) | low | robustness | YAML nesting-depth error carries no line/column; JSON number `1e400` silently becomes a string |
| [LEX-33](audit/parser-lexer.md#lex-33) | low | gap | `WithLimits` is never called outside tests, so parser limits are not configurable |
| [PRS-16](audit/parser-versions.md#prs-16) | low | silent-drop | Swagger 2.0 non-body parameters and headers lose every validation keyword except `enum`/`default` |
| [PRS-17](audit/parser-versions.md#prs-17) | low | silent-drop | Swagger 2.0 converter silently ignores wrong-typed `allOf`/`oneOf`/`anyOf`/`prefixItems` |
| [PRS-18](audit/parser-versions.md#prs-18) | low | gap | `Validate` accepts several invalid constructs that later stages silently mis-handle |
| [PRS-19](audit/parser-versions.md#prs-19) | low | silent-drop | Recursive schemas reached through a file `$ref` are truncated with no diagnostic |
| [PRS-20](audit/parser-versions.md#prs-20) | low | bug | The standard discriminator pattern is reported as a "Circular schema reference", depending on document order |
| [PRS-21](audit/parser-versions.md#prs-21) | low | robustness | Converter diagnostics identify neither the field path nor the location, and contradict themselves |
| [XFC-22](audit/transformer-core.md#xfc-22) | low | bug | List-resource dedup runs on the raw collection segment, so the list for a *renamed* CRUD group is dropped even though… |
| [XFC-23](audit/transformer-core.md#xfc-23) | low | bug | `singularize` mangles common collection names into nonsense resource type names |
| [XFC-24](audit/transformer-core.md#xfc-24) | low | bug | Word splitting mangles plural acronyms and mixed-case tokens (`userIDs` → `user_i_ds`, `APIs` → `ap_is`, `IPv4Address… |
| [XFC-25](audit/transformer-core.md#xfc-25) | low | silent-drop | Other schema shapes silently downgraded: `properties` + `additionalProperties: <schema>`, multi-type unions, item-les… |
| [XFC-26](audit/transformer-core.md#xfc-26) | low | gap | PUT-as-create is only recognized on paths that end in a parameter: upsert sub-resources and singletons are never infe… |
| [XFC-28](audit/transformer-core.md#xfc-28) | low | bug | CRUD name dedup compares un-normalized names; groups that only collide after snake-casing abort generation with advic… |
| [XFF-15](audit/transformer-features.md#xff-15) | low | nondeterminism | `path_params` / `path_param_transforms` warnings are emitted in random map-iteration order |
| [XFF-20](audit/transformer-features.md#xff-20) | low | silent-drop | Discriminated union whose variants declare the same property with different types is silently downgraded to a Dynamic… |
| [RES-28](audit/gen-resource.md#res-28) | low | silent-drop | The `import_format` / `id_attribute` override warning is written with `log.Printf`, not `pkg/diagnostics` |
| [RES-29](audit/gen-resource.md#res-29) | low | robustness / maintainability | Minor issues (read-only, not reproduced individually) |
| [SCH-05](audit/gen-schema.md#sch-05) | low | silent-drop | `const` on integer / number / boolean properties is silently dropped |
| [SCH-06](audit/gen-schema.md#sch-06) | low | silent-drop | Collection element constraints other than a string enum are silently dropped |
| [SCH-14](audit/gen-schema.md#sch-14) | low | silent-drop | Enum members whose YAML type differs from the schema type are dropped one-by-one, narrowing (or silently removing) th… |
| [SCH-16](audit/gen-schema.md#sch-16) | low | docs | docs/usage.md overstates union and constraint support |
| [PRV-12](audit/gen-provider.md#prv-12) | low | gap | Retry tuning: `Retry-After` ignored, `retry_wait_min` below 1s has no effect, wait can exceed `retry_wait_max`, retri… |
| [PRV-14](audit/gen-provider.md#prv-14) | low | bug | Emitted dynamic-release workflow: hard-coded `git add` paths, unpinned goreleaser/image, mutable action tags, unescap… |
| [PRV-15](audit/gen-provider.md#prv-15) | low | security | GPG passphrase is passed on the gpg command line in the emitted `.goreleaser.yml` |
| [PRV-17](audit/gen-provider.md#prv-17) | low | nondeterminism | Generated `go.mod` `go` directive depends on the Go version eidos was built with |
| [PRV-18](audit/gen-provider.md#prv-18) | low | gap | Provider version is never wired: `Metadata` omits `Version`, `provider.New` takes no version, User-Agent is a fixed s… |
| [PRV-19](audit/gen-provider.md#prv-19) | low | bug | `--protocol-version 5` path is not viable and ignores `--debug`; invalid values only log a warning |
| [PRV-20](audit/gen-provider.md#prv-20) | low | maintainability | Provider config schema: silent `StringAttribute{}` fallback, and blocks emitted with no model field (latent: unreacha… |
| [PRV-21](audit/gen-provider.md#prv-21) | low | bug | Description limit and docs cap: `MarkdownDescription` not truncated, off-by-one wording, Windows path check |
| [PRV-22](audit/gen-provider.md#prv-22) | low | security | Trace log keeps a userinfo password from the base URL |
| [PRV-23](audit/gen-provider.md#prv-23) | low | security | API-key and other custom auth headers follow cross-host redirects |
| [PRV-24](audit/gen-provider.md#prv-24) | low | robustness | `ListAllPages` reads bodies without a cap; pagination/model helpers may be unused |
| [PRV-25](audit/gen-provider.md#prv-25) | low | gap | Emitted `go.mod` is not tidy: unused direct requirements, and generated code never uses `tflog` |
| [PRV-26](audit/gen-provider.md#prv-26) | low | nondeterminism | Manifest and stale cleanup use OS-specific path separators |
| [PRV-27](audit/gen-provider.md#prv-27) | low | bug | With a single global security requirement, every configured scheme is applied |
| [PRV-28](audit/gen-provider.md#prv-28) | low | gap | Rotated refresh token is kept only in memory |
| [PRV-29](audit/gen-provider.md#prv-29) | low | bug | Unverified auth leads |
| [BOD-15](audit/gen-bodies.md#bod-15) | low | bug | "Single-page result" warning matches pagination parameters by substring |
| [BOD-16](audit/gen-bodies.md#bod-16) | low | robustness | Data source read with an empty 200 body succeeds with every output null |
| [BOD-17](audit/gen-bodies.md#bod-17) | low | maintainability | List-resource block emitter degrades unknown nesting silently and may emit a non-compiling `ListNestedBlock` |
| [BOD-18](audit/gen-bodies.md#bod-18) | low | robustness | Blocks are rendered in the schema but left out of the model struct for ephemerals, actions and list configs |
| [BOD-22](audit/gen-bodies.md#bod-22) | low | bug | Action and ephemeral JSON request bodies also carry the path/query parameter attributes |
| [BOD-23](audit/gen-bodies.md#bod-23) | low | robustness | Action success is an exact match on the declared status codes: an undocumented 200/204 is reported as failure after t… |
| [GTD-10](audit/gen-testsdocs.md#gtd-10) | low | silent-drop | `generate-config` silently rewrites auth schemes it does not recognise and gives every OAuth2 scheme the same env vars |
| [GTD-12](audit/gen-testsdocs.md#gtd-12) | low | robustness | `sanitizeEnvSuffix` reports problems with `log.Printf` instead of diagnostics |
| [GTD-13](audit/gen-testsdocs.md#gtd-13) | low | docs | Front-matter `description` carries Markdown backslash escapes on six page kinds |
| [GTD-14](audit/gen-testsdocs.md#gtd-14) | low | docs | `escapeDescription` does not neutralise `<`, `>`, `&` or backslash |
| [GTD-15](audit/gen-testsdocs.md#gtd-15) | low | gap | Schema docs rows never mark attributes Sensitive or write-only |
| [GTD-16](audit/gen-testsdocs.md#gtd-16) | low | docs | README makes inaccurate statements and references files that `--skip-build` omits |
| [GTD-17](audit/gen-testsdocs.md#gtd-17) | low | tests | Coverage happy bodies key the ID by tfsdk name and ignore response envelopes (tests pass via the tfsdk-name fallback;… |
| [GTD-19](audit/gen-testsdocs.md#gtd-19) | low | tests | Client test `TestOAuth2AuthorizationCodeRefresh_RotatesToken` does not test rotation |
| [GTD-20](audit/gen-testsdocs.md#gtd-20) | low | maintainability | `convertPolymorphism` looks up the discriminator mapping by variant schema name |
| [GTD-21](audit/gen-testsdocs.md#gtd-21) | low | robustness | Test, docs and example content is generated eagerly, outside the per-file render recovery |
| [GTD-26](audit/gen-testsdocs.md#gtd-26) | low | bug | Starter config's echoed `id_attribute` turns a suppressed import into an enabled one |
| [CLI-07](audit/surface-cli.md#cli-07) | low | gap | `ValidateProviderIR` checks flag copies nobody sets and misses the attribute-level invariants the generator relies on |
| [CLI-12](audit/surface-cli.md#cli-12) | low | maintainability | Half-implemented and dead IR fields |
| [CLI-14](audit/surface-cli.md#cli-14) | low | docs | The http-scheme error tells CLI users to set an environment variable the CLI does not read |
| [CLI-15](audit/surface-cli.md#cli-15) | low | robustness | No signal-aware context, and the DNS pre-flight is outside the fetch timeout, despite comments saying otherwise |
| [CLI-17](audit/surface-cli.md#cli-17) | low | docs | docs/usage.md says `--generate-config --dry-run` writes the starter config; the code only previews it |
| [CLI-18](audit/surface-cli.md#cli-18) | low | robustness | `generate` and `generate-config` silently ignore positional arguments |
| [CLI-19](audit/surface-cli.md#cli-19) | low | robustness | `--dry-run-output` overwrites without `--force`, and two path-containment checks are lexical only |
| [CLI-20](audit/surface-cli.md#cli-20) | low | maintainability | Small defects in `pkg/diagnostics` |
| [CLI-21](audit/surface-cli.md#cli-21) | low | gap | CLI input edge cases: API wording for an empty spec, `file://host/…` drops the host, no stdin |
| [API-02](audit/surface-api.md#api-02) | low | bug | API: `diagnostics` is serialized as `null` (not `[]`) when a spec has no diagnostics |
| [API-03](audit/surface-api.md#api-03) | low | bug | API: 404/405 responses are `text/plain`, and the handler's own JSON 405 branch is dead in production |
| [API-04](audit/surface-api.md#api-04) | low | bug | API: `detected` counters disagree with `ir_preview` (importable_resources always 0 without a config; 3.1 nullable not… |
| [API-05](audit/surface-api.md#api-05) | low | gap | API: every outcome that reaches the handler is HTTP 200, including an empty or unparseable body |
| [API-08](audit/surface-api.md#api-08) | low | gap | MCP tools never set `isError`; every tool-level failure is returned as a successful call |
| [API-09](audit/surface-api.md#api-09) | low | bug | MCP `eidos/lookup` and `eidos/suggest-resources` reject a spec passed as an object; the other five tools accept it |
| [API-14](audit/surface-api.md#api-14) | low | bug | MCP `eidos/suggest-resources` returns every parser/transformer diagnostic twice |
| [API-24](audit/surface-api.md#api-24) | low | docs | MCP tool calls run concurrently; the CLI help, the tool description and the code comments all state they are serializ… |
| [API-26](audit/surface-api.md#api-26) | low | gap | MCP `eidos/lookup` reverse lookup misses list/array uses and gives no signal for an unknown schema |
| [API-29](audit/surface-api.md#api-29) | low | gap | API server: unauthenticated by design but `--host` accepts any interface without warning; error logs bypass the struc… |
| [API-38](audit/surface-api.md#api-38) | low | bug | CRUD inference runs twice per build: every CRUD-group rename Info (and any other CRUD-inference diagnostic) is emitte… |
| [API-39](audit/surface-api.md#api-39) | low | gap | Providers without a managed resource get no `endpoint` attribute, so wired data sources / actions / ephemerals cannot… |
| [API-40](audit/surface-api.md#api-40) | low | silent-drop | Ephemeral lifecycle consumption swallows `DELETE <path>/revoke` (and `/close`, `/renew`) even when the ephemeral does… |
| [API-41](audit/surface-api.md#api-41) | low | silent-drop, nondeterminism | Undeclared security schemes: per-operation requirements are never validated (the operation is silently sent unauthent… |
| [API-42](audit/surface-api.md#api-42) | low | silent-drop | `generate_datasource: true` is silently skipped when its name collides with an existing data source |
| [API-43](audit/surface-api.md#api-43) | low | bug, maintainability | Two operationId matching rules disagree: `resolveOperationByID` is exact, every other override matcher ignores case a… |
| [API-44](audit/surface-api.md#api-44) | low | bug | `generate_datasource` cannot be combined with `resource_name` on a schema-matched override: it re-matches after the r… |
| [API-45](audit/surface-api.md#api-45) | low | bug | `checkDuplicateConstructNames` compares raw names, so names that differ only in case/format pass the check and fail l… |
| [E2E-23](audit/e2e-realworld.md#e2e-23) | low | robustness | Schema-size cap error omits the "largest constructs" that the warning and the config docs promise, and its suggested… |
| [E2E-27](audit/e2e-realworld.md#e2e-27) | low | robustness | Swagger 2.0 `schemes` on each operation, with none at document level, yields one warning per operation (Kubernetes: 1… |
| [ADV-21](audit/e2e-adversarial.md#adv-21) | low | silent-drop | Honored `x-terraform-*` extensions fail silently: non-boolean values, misspellings, conflicting markers and path-item… |
| [ADV-22](audit/e2e-adversarial.md#adv-22) | low | bug | Inverted or negative bounds (`minimum > maximum`, `minLength > maxLength`, `minItems > maxItems`, negative `minLength… |
| [ADV-23](audit/e2e-adversarial.md#adv-23) | low | bug | `info.title` starting with `terraform-provider-` yields a provider type Terraform rejects (`hashicorp/terraform-provi… |
| [DCS-21](audit/docs.md#dcs-21) | low | docs | Stale counts and sample output in README, PROJECT_DESIGN and usage.md |
| [DCS-22](audit/docs.md#dcs-22) | low | docs | CONTRIBUTING.md pins the wrong toolchain |
| [DCS-23](audit/docs.md#dcs-23) | low | docs | PROJECT_DESIGN §7.1.4 "Example generated config" no longer matches `generate-config` output |
| [DCS-24](audit/docs.md#dcs-24) | low | docs | PROJECT_DESIGN contradicts itself (and usage.md) on `readOnly`, `links`, and name collisions |
| [DCS-25](audit/docs.md#dcs-25) | low | docs | IR struct listings in PROJECT_DESIGN §6 have drifted from `pkg/ir` |
| [DCS-26](audit/docs.md#dcs-26) | low | docs | `pkg/transformer/doc.go` names symbols that do not exist and mislabels which variants are live |
| [DCS-28](audit/docs.md#dcs-28) | low | docs | Version strings are stale or inconsistent |
| [DCS-29](audit/docs.md#dcs-29) | low | docs | usage.md says `generate_resource: false` is "silently ignored"; the config layer now warns |
| [DCS-30](audit/docs.md#dcs-30) | low | docs | PROJECT_DESIGN §7.1.2–7.1.3 stale references |
| [DCS-31](audit/docs.md#dcs-31) | low | docs | Release-bump rules in CONTRIBUTING/workflow comment do not match `release-please-config.json` (breaking → minor pre-1… |
| [DCS-32](audit/docs.md#dcs-32) | low | docs | Minor wording and scope mismatches |
| [DCS-33](audit/docs.md#dcs-33) | low | docs | AGENTS.md says external `$ref`s are rejected; relative file refs are resolved |
| [DCS-34](audit/docs.md#dcs-34) | low | docs | §23 points to a `CHANGELOG.md [Unreleased]` record that is empty; CHANGELOG structure is broken |
| [DCS-35](audit/docs.md#dcs-35) | low | docs | `use_put_as_create: false` is documented as restoring a "scaffold" resource; it actually removes the resource and emi… |
| [DCS-37](audit/docs.md#dcs-37) | low | docs | PROJECT_DESIGN §10–§20 smaller stale statements |
