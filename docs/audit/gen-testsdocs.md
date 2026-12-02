# Audit findings — Generator — emitted tests, docs, examples, and `generate-config`

Part of the [Eidos audit register](../AUDIT_FINDINGS.md) (summary, index and cross-cutting findings live there). Tracking only — nothing here has been fixed.

- Scope: `pkg/generator/*_tests.go`, `tests.go`, `tftest.go`, `docs*.go`, `examples.go`, `example_values.go`, `readme.go`, `config_generator.go`
- Review status: complete (first pass by one reviewer largely by reading, then every entry re-checked by a second); nothing was validated with a real Terraform CLI
- Lead check: The second reviewer reproduced 15 of the 23 original entries, confirmed 4 by reading, refuted 1, corrected 4 and settled the `generate-config` round-trip. Lead independently reproduced the starter-config auth mix-up: with two apiKey schemes, the provider regenerated from the starter config sends both credentials under the second scheme's header.
- Findings: 24 (plus 3 recorded here that duplicate a finding in another area)

Paths such as `$S/...` and `$W/...` in reproductions are the reviewer's throwaway work directories, not part of the repository; the triggering spec fragment and the observed output are quoted inline.

## Reviewer's method notes

Scope: `pkg/generator/{acceptance_tests,client_tests,coverage_tests,coverage_etag,tests,tftest,docs,docs_advanced,docs_notes,examples,example_values,readme,config_generator}.go`.

First-pass status (superseded by the verification pass, whose results are recorded per entry): **wrap-up before the audit was finished.** All 13 scope files were read in full. Dynamic verification was only partly done, so many findings below are `read-only`. Nothing in the repo was modified.

Verification pass (second reviewer): every entry was re-checked against the code and, where practical, reproduced with a minimal spec. Each entry carries a `Verification:` bullet or updated Evidence/Confidence. One entry is marked `[REFUTED]` (provider-name split at underscore); four are partly refuted or downgraded (coverage ID keying, `convertPolymorphism`, eager construction outside render recovery, the unknown-HTTP-scheme half of the auth entry); five `[NEW]` findings were appended before `## Not covered` (one high: starter-config auth entries applied to the wrong scheme). The `generate-config` round-trip is settled: it does not hold. No Terraform CLI was used.

What was actually run:

- `eidos generate --spec test/specs/<s>.yaml --output <scratch>/out/<s> --generate-terraform-tests` for all 19 specs: exit 0 for every spec.
- `go mod tidy && go build ./... && go vet ./... && go test ./...` in the generated providers. Results seen before the stop:
  - `all-of-nesting`, `callback-example`, `circular-references`, `complex-polymorphism`, `constraint-validators`, `ephemeral-resources`: tidy/build/vet/test all rc=0.
  - `mycloud-pets`: tidy/build/vet rc=0; `internal/client` and `internal/provider` tests pass.
  - `put-as-create`: tidy/build/vet rc=0; test result not seen with the socket workaround below.
  - The other 11 specs were still running in a background batch; their results are in the scratch log listed under "Scratch artifacts" and were **not** read.
- `eidos generate-config` for all 19 specs: exit 0. The round-trip comparison is **inconclusive** (see the last finding).

Environment note for anyone re-running the generated acceptance tests in this sandbox: they fail with `unable to serve provider "...": timeout waiting on reattach config`. That is a sandbox artifact, not an Eidos bug: `TMPDIR` is so long that go-plugin's unix socket path exceeds 108 bytes (`bind: invalid argument`). Workaround used: run from a shell whose cwd is a scratch dir with `export PLUGIN_UNIX_SOCKET_DIR=/proc/$$/cwd`, then `(cd <out> && go test ./...)`.

Checked with no finding: I found no map iteration reaching output unsorted in these files (`mockRoutes` sorts keys, `mockAuthCheckStmts` sorts by scheme name, discriminator keys are sorted, `coverageErrorStatus` uses its map only as a ban set, `warnEnvVarCollisions` sorts, `yaml.Marshal` sorts map keys). The client tests are httptest-based, use zero backoff, have no fixed ports or long sleeps, and cover error, retry and pagination-bound paths. No byte-for-byte double-run comparison was done.

## Findings

<a id="gtd-01"></a>

### GTD-01 Generated `.tftest.hcl` asserts the old stub ID placeholder and cannot pass for wired resources
- Severity: medium
- Category: bug
- Location: pkg/generator/tftest.go:44-85 (`generateTerraformTestHCL`, assert at line 76), :148-158 (`writeTerraformTestProviderConfig`), :392-398 (`terraformTestExpectedIDValue`); pkg/generator/resource.go:564-582 (`idPlaceholders`, `createIDPlaceholder`)
- Evidence: reproduced     Confidence: confirmed
- What: The run block asserts `condition = output.<id> == <createIDPlaceholder>`, which is `"generated"` for string IDs (`1`, `1.0`, `true`, `null` for other types). The file's comments still describe "the generated provider's stub Create implementation" (tftest.go:14-16, 145-147, 392-395). Wired resources now make real HTTP calls and take the ID from the API response (the acceptance mock and coverage tests use `"example-id"`), so the assertion is false for any wired resource. The test module also configures only `Required` provider attributes (`if !attr.Required { continue }`), so an optional `endpoint` is left unset and the provider falls back to the spec's server URL.
- Trigger: `eidos generate --generate-terraform-tests` on any spec with a wired resource, then `terraform test`. Expected result: real requests go to the spec's server URL with placeholder values, and the assertion fails even if the create succeeds. README.md:57 advertises these files as a feature.
- Repro: (verification pass; emitted file inspected, no Terraform CLI run) spec `work/gen-testsdocs-2/h/spec.yaml`: one fully wired CRUD resource `Widget` (POST /widgets, GET/PUT/DELETE /widgets/{widgetId}, `widgetId` readOnly), bearer auth. `eidos generate --spec spec.yaml --output out --generate-terraform-tests`. The emitted `resource_widget.go` makes real HTTP calls (`createRemote` → POST `/widgets`, id from the response body or `Location`), yet `out/tests/widget.tftest.hcl` contains:
  ```
  assert {
    condition     = output.widget_id == "generated"
    error_message = "unexpected widget_id"
  }
  ```
  and `out/tests/modules/widget/main.tf` has an empty `provider "hostile" {\n}` block (no `endpoint`, no `bearer_token`), so `terraform test` would send real requests to `https://api.example.com` unauthenticated. An API-assigned id can never equal `"generated"`.

<a id="gtd-02"></a>

### GTD-02 Generated acceptance tests force `TF_ACC=1`, so plain `go test ./...` always runs them
- Severity: medium
- Category: docs
- Location: pkg/generator/acceptance_tests.go:165 (`generateResourceAcceptanceTestFile`); docs/PROJECT_DESIGN.md:2986; generated `GNUmakefile` (`test` / `testacc` targets, owned by another reviewer)
- Evidence: reproduced     Confidence: confirmed
- What: Every lifecycle test starts with `t.Setenv("TF_ACC", "1")`, so the conventional gate is bypassed. PROJECT_DESIGN.md:2986 says "`TF_ACC=1` gates them out of the default `go test ./...` run". The generated Makefile labels `test` as "Run unit tests" (`go test -v -cover -timeout=120s -parallel=10 ./...`) and `testacc` as "Run acceptance tests (requires TF_ACC=1)". Both statements are untrue for the generated provider.
- Trigger: `go test ./...` or `make test` in any generated provider with a wired resource. Every `TestAcc*Lifecycle` runs a full `resource.Test` and needs a Terraform CLI.
- Repro: `cd <scratch>/out/mycloud-pets && GOFLAGS=-mod=mod go test ./...` with no `TF_*` variable set:
  ```
  --- FAIL: TestAccPetResourceLifecycle (8.91s)
      resource_pet_acceptance_test.go:89: TestCase error running init: unable to serve provider "mycloud-pets": timeout waiting on reattach config
  ```
  The failure itself is the sandbox socket artifact, but it shows the acceptance test ran ungated. With the workaround: `ok  .../internal/provider 6.445s`.
- Unverified consequences:
  - No `terraform` is on PATH here and the test still passed, so terraform-plugin-testing must have obtained a CLI itself (hc-install v0.9.4 is in the module graph). I did not trace the download. If so, offline CI fails.
  - `t.Setenv` prevents `t.Parallel`, and one resource took about 6 s, so `make test` with `-timeout=120s` probably times out on providers with a few dozen resources. Not measured.
- Also observed as: [E2E-18](e2e-realworld.md#e2e-18).

<a id="gtd-03"></a>

### GTD-03 Hard-rule violation: client test Go source is emitted with `text/template`
- Severity: medium
- Category: maintainability
- Location: pkg/generator/client_tests.go:19-37 (`clientTestGoFile`, `authTestGoFile`, `loggingTestGoFile`); pkg/generator/harness.go:244-275 (`Template`)
- Evidence: read-only     Confidence: confirmed
- What: `internal/client/client_test.go`, `auth_test.go` and `logging_test.go` are produced by `Template("internal/client/…_test.go", <const template>, cfg)`, which is `text/template` followed by `format.Source` for `.go` paths. AGENTS.md says Go source is emitted only via `pkg/generator/astgen` and `text/template` is for text files only. docs/standards.md:95-100 says astgen "is the sole Go-source emission path".
- Trigger: every generation run. The sibling non-test files use the same path (client.go:158-178, logging.go:6, json_convert.go:23); those are outside my scope and mentioned only for context.
- Repro: read-only. Spec-derived values reach these templates through `goString` (`strconv.Quote`) in `clientConfigFromIR`, so I saw no injection, only the rule violation.
- Verification: independently confirmed by reading pkg/generator/client_tests.go (`Template("internal/client/…_test.go", …)`) and pkg/generator/harness.go `Template`. This is one of the facts already known to the lead reviewer (the three `internal/client/*_test.go` files and `json_convert.go` are emitted via `text/template`); kept here for completeness, not as a new item.
- Duplicate of: [DCS-17](docs.md#dcs-17) — same root cause; kept here for its additional evidence, not counted separately.

<a id="gtd-04"></a>

### GTD-04 `%` in spec-derived literals is embedded in a `fmt.Sprintf` format string in generated acceptance tests
- Severity: medium
- Category: bug
- Location: pkg/generator/acceptance_tests.go:364-397 (`generateAcceptanceConfigFunction`, Sprintf at 384-388), :483-543 (`writeHCLAcceptanceAttribute`, line 542), :555, :570
- Evidence: reproduced     Confidence: confirmed
- What: When the config helper has any argument (endpoint, token URLs, or the varied attribute), the HCL config is emitted as `fmt.Sprintf(<template>, serverURL, …)`. The template is built by concatenating spec-derived literals verbatim, e.g. `h.writeLinef("%s = %s", attr.Name, schemaExampleLiteral(s))`. Only the generator's own placeholders are written as `%%s`. A `%` inside a const, enum member, discriminator key or pattern candidate is not doubled.
- Trigger: a provider with an `endpoint` attribute and a resource attribute (other than the one chosen as the varied parameter) whose const or first enum member contains `%`, for example `enum: ["100%", "50%"]` on a second string attribute. Expected result: `go vet` printf check fails on the generated test, and the rendered config contains `%!…` noise or consumes the `serverURL` argument, so the lifecycle test fails.
- Repro: spec `work/gen-testsdocs-2/h/spec.yaml` (wired resource with required `name: {type: string}` and `ratio: {type: string, enum: ["100%", "50%"]}`, bearer auth). `eidos generate --spec spec.yaml --output out --generate-terraform-tests`, then `cd out && GOFLAGS=-mod=mod go mod tidy && go build ./... && go vet ./...`: build rc=0, vet rc=1:
  ```
  internal/provider/resource_widget_acceptance_test.go:20:247: fmt.Sprintf format %" has unknown verb "
  ```
  The emitted helper is `fmt.Sprintf("provider \"hostile\" {\n  endpoint = \"%s\"\n ... ratio = \"100%\"\n ...", serverURL, name)`. So a spec enum containing `%` makes the generated provider fail `go vet` (and `go test`, which runs vet's printf check by default). Note this is distinct from the already-known `%` in error-response descriptions in CRUD code.

<a id="gtd-05"></a>

### GTD-05 HCL string literals are produced with Go quoting, so `${` / `%{` and Go-only escapes are emitted unescaped
- Severity: medium
- Category: security
- Location: pkg/generator/example_values.go:38 (`schemaExampleLiteral` uses `strconv.Quote`); pkg/generator/examples.go:453, :455, :498, :505, :544 (`%q`)
- Evidence: reproduced     Confidence: confirmed
- What: Spec const/enum strings and discriminator mapping keys are quoted with `strconv.Quote` / `%q`. Go quoting does not escape HCL template sequences (`${` must be `$${`, `%{` must be `%%{`), and it emits escapes HCL does not accept (`\x1b`, `\a`, `\v`). The result goes into `examples/**/*.tf`, the docs "Example Usage" blocks, `tests/modules/*/main.tf`, `.tftest.hcl` variables and the acceptance-test config.
- Trigger: `enum: ["${var.x}"]`, or a const containing `%{`, or a control character. Expected result: the emitted example is an interpolation or template directive, giving "Invalid reference" or a parse error. In the acceptance config a spec-controlled HCL expression is evaluated by Terraform during `go test`.
- Repro: spec `work/gen-testsdocs-2/h/spec.yaml` with required `tmpl: {type: string, enum: ["${var.x}", "%{if true}y%{endif}"]}`. `eidos generate --spec spec.yaml --output out --generate-terraform-tests`. The literal is emitted unescaped everywhere:
  ```
  examples/resources/widget/resource.tf:   tmpl = "${var.x}"
  docs/resources/widget.md (Example Usage): tmpl = "${var.x}"
  tests/widget.tftest.hcl (variables {}):   tmpl = "${var.x}"
  resource_widget_acceptance_test.go:20:    ... tmpl = \"${var.x}\"\n ...
  ```
  By HCL syntax this is an interpolation of an undeclared `var.x` (the module/test declares no `x` variable), so `terraform validate`/`plan` would fail with "Reference to undeclared input variable"; the correct literal is `"$${var.x}"`. Not run through a real Terraform CLI (none available). The schema's own `OneOf("${var.x}", ...)` validator is fine because it is Go, so only the HCL side is wrong. Go-only escapes (`\x1b`, `\a`) were not separately exercised.
- Also observed as: [ADV-11](e2e-adversarial.md#adv-11).

<a id="gtd-06"></a>

### GTD-06 Placeholder values ignore validators the generator emits (minItems, exclusive float bounds, float multipleOf)
- Severity: medium
- Category: bug
- Location: pkg/generator/example_values.go:130-169 (`floatConstraintExample`); pkg/generator/examples.go:351, :486-490; pkg/generator/acceptance_tests.go:555-563; pkg/generator/tftest.go:270-279; validators at pkg/generator/internal/schema/standard_validators.go:233-246 and pkg/generator/internal/schema/validators.go:1224-1237
- Evidence: reproduced     Confidence: confirmed
- What: example_values.go states its purpose is that "a generated config can never violate a validator generated from the same schema". Three gaps:
  1. Collection placeholders always have exactly one element, but `collectionStandardValidatorExprs` emits `SizeAtLeast` / `SizeBetween` from `minItems`.
  2. `floatConstraintExample` with `exclusiveMinimum: 0, exclusiveMaximum: 1`: the default 1.0 is `>= 1`, so it becomes `1 - 1 = 0.0`. The final checks compare only against `Minimum` / `Maximum`, so it returns `0.0, ok=true`, which `Float64ExclusiveMinimumValidator(0)` rejects.
  3. The comment at example_values.go:136-138 says float `multipleOf` "produces no validator", but `Float64ValidatorExprs` emits `Float64MultipleOfValidator(*s.MultipleOf)`. The float path never snaps to a multiple.
- Trigger: a required array with `minItems: 2`; a required `number` with exclusive (0,1) bounds; a required `number` with `multipleOf: 5`. Expected result: the provider's own acceptance config fails validation at plan, and the docs example is invalid.
- Repro: spec `work/gen-testsdocs-2/h/spec.yaml`, required properties `tags: {type: array, minItems: 2, items: {type: string}}`, `frac: {type: number, exclusiveMinimum: true, minimum: 0, exclusiveMaximum: true, maximum: 1}` (OAS 3.0 boolean form), `step: {type: number, multipleOf: 5}`. `eidos generate --spec spec.yaml --output out --generate-terraform-tests`. The emitted schema carries the validators:
  ```
  "frac": schema.Float64Attribute{Required: true, Validators: []validator.Float64{Float64ExclusiveMinimumValidator(0.0), Float64ExclusiveMaximumValidator(1.0)}}
  "step": schema.Float64Attribute{Required: true, Validators: []validator.Float64{Float64MultipleOfValidator(5.0)}}
  "tags": schema.ListAttribute{Required: true, ElementType: types.StringType, Validators: []validator.List{listvalidator.SizeAtLeast(2)}}
  ```
  while every emitted config (`examples/resources/widget/resource.tf`, docs Example Usage, `tests/widget.tftest.hcl`, the acceptance config) uses `frac = 0.0`, `step = 1.0`, `tags = ["example"]`. All three violate their validator, so all three items are confirmed (float `multipleOf` does reach the IR). Not run through Terraform.
  - Also seen: an optional `code: {type: string, pattern: "^[A-Z]{3}-[0-9]{2}$"}` gets `code = "example"` against its `RegexMatches` validator. example_values.go:32-34 calls an unmatched pattern an accepted limitation; no diagnostic is emitted when it happens. The map-key lead was not tested.
- Also observed as: [ADV-10](e2e-adversarial.md#adv-10).

<a id="gtd-07"></a>

### GTD-07 "Coverage" tests assert almost nothing on happy paths
- Severity: medium
- Category: tests
- Location: pkg/generator/coverage_tests.go:86-102 (`newMockClientStatus`), :304-336 (`mockStatusHandlerLit`), :441-446, :524-531, :583-587, :632-636, :902-906, :1011-1015, :1108-1112, :1221-1225 (happy cases), :677-717 (`coverageTestDecl`); pkg/generator/tests.go:324-370
- Evidence: reproduced     Confidence: confirmed
- What: Every happy case builds a zero-value model, points the client at a mock that returns a fixed status and body "for every request, ignoring method/path/body", calls the `*Remote` helper and asserts only `requireNoErrors`. Method, path, query, headers, request body and response-to-state mapping are never checked. The only happy-path value assertions are `Create_LocationFallback` and the ETag cases.
- Trigger: a regression in the generated create/read/update/delete that sends the wrong method or path, omits the body, or maps no response field still passes all `*_Happy` tests.
- Overall assessment of the generated Go tests:
  - Meaningful: unhappy-path coverage cases (each asserts a specific diagnostic substring); ETag cases in coverage_etag.go (assert `If-Match` / `If-None-Match` sent and ETag captured); client, auth and logging tests; schema `ValidateImplementation` and `TypeName` tests in tests.go.
  - Weak: all `*_Happy` coverage cases. They exercise lines without verifying behaviour.
  - The acceptance lifecycle is the only test of real request and mapping behaviour, and it has the gaps in the next finding.
- Repro: read-only. Emitted `*_remote_test.go` files were not opened.
- Verification (reproduced on emitted output): `work/gen-testsdocs-2/h/out/internal/provider/resource_widget_remote_test.go:10-17`:
  ```
  r := &WidgetResource{client: newMockClientStatus(t, 201, "{\"widget_id\":\"example-id\"}")}
  m := WidgetResourceModel{}
  resp := &resource.CreateResponse{}
  r.createRemote(context.Background(), &m, resp)
  requireNoErrors(t, resp.Diagnostics)
  ```
  The Create happy test sends a zero-value model (so the required `name`, `ratio`, … are null) and checks only for no errors; method, path and body are not inspected. Evidence is now reproduced.

<a id="gtd-08"></a>

### GTD-08 Acceptance lifecycle has no `CheckDestroy` and no `ImportStateVerify`; the mock makes the import step nearly unfailable
- Severity: medium
- Category: tests
- Location: pkg/generator/acceptance_tests.go:171-175 (TestCase literal), :309-316 (`importTestStep`), :1645-1656 (read fallback to `lastKey`), :1768-1778 (delete branch)
- Evidence: reproduced     Confidence: confirmed
- What: The `resource.TestCase` sets only `ProtoV6ProviderFactories` and `Steps`. The import step sets `ResourceName`, `ImportState: true` and `ImportStateId`, without `ImportStateVerify`. The mock's GET branch falls back to the most recently written body when the looked-up id is unknown (`if !ok && lastKey != "" { body = state[lastKey] }`), so any import ID resolves to the created resource. Create and update checks are limited to "id is set" plus one varied attribute.
- Trigger: an `ImportState` that parses the ID into the wrong attributes, a Read that drops attributes after import, or a Delete that never reaches the API (or hits the wrong path) all pass.
- Repro: read-only.
- Verification (reproduced on emitted output): across all 19 generated providers in `work/gen-testsdocs/out/*/internal/provider/*acceptance_test.go` there are 0 occurrences of `CheckDestroy` or `ImportStateVerify`. Example import step (mycloud): `resource.TestStep{ResourceName: "mycloud_network.example", ImportState: true, ImportStateId: "imported-workspace:imported-name"}`. The `lastKey` fallback is present in the emitted mock (`h/out/.../resource_widget_acceptance_test.go:60-61`: `if !ok && lastKey0 != "" { body = state0[lastKey0] }`), so the fabricated import id `imported-…` resolves to the created object. Evidence is now reproduced.

<a id="gtd-09"></a>

### GTD-09 `.tftest.hcl` module renders required nested-object attributes with block syntax
- Severity: medium
- Category: bug
- Location: pkg/generator/tftest.go:233-252 (`writeTerraformTestResourceAttribute`, line 242), :210-231, :317-334
- Evidence: reproduced     Confidence: confirmed
- What: For an object-like required attribute the module writes `h.writeLinef("%s {", attr.Name)`, which is block syntax. examples.go:313-318 states object-like attributes are `SingleNestedAttribute` and "must use assignment syntax (`name = { ... }`), never block syntax". The provider-config writer in the same file (line 169) and the acceptance writer both use `= {`.
- Trigger: `--generate-terraform-tests` on a resource with a required nested object. Expected result: Terraform rejects the module with "Unsupported block type".
- Repro: spec `work/gen-testsdocs-2/h/spec.yaml` with required `settings: {type: object, required: [mode], properties: {mode: {type: string}, level: {type: integer}}}`. `eidos generate --spec spec.yaml --output out --generate-terraform-tests`. The schema is `"settings": schema.SingleNestedAttribute{Required: true, ...}` but `out/tests/modules/widget/main.tf` contains:
  ```
  resource "hostile_widget" "example" {
    ...
    settings {
      mode = "example"
    }
  ```
  while `examples/resources/widget/resource.tf` correctly uses `settings = {`. Block syntax for a nested *attribute* is a Terraform "Unsupported block type" error (judged by the HCL/framework rules; no Terraform CLI run). The same module also hard-codes `tags = ["example"]` instead of `var.tags`, though it declares `variable "tags"` (an unused variable, minor).
- Further unverified leads in the same function (Confidence: uncertain):
  - A required non-collection, non-object attribute is written as `var.<name>`, but variables are declared only when `schema.IsPrimitiveSchema` holds. A required union or dynamic attribute may reference an undeclared variable.
  - A required variant-union object is rendered through a Required-only filter, so no alternative is set and `UnionVariantValidator` would report "0 are set".
  - Verification of these two leads (`work/gen-testsdocs-2/u/spec.yaml`: required `dyn: {anyOf: [string, integer]}` and required `choice: {oneOf: [A, B]}`, both emitted as `SingleNestedAttribute{Required: true}`): both leads are refuted. Neither becomes `var.<name>`; the module writes `choice { a { a = "example" } }` and `dyn { string = "example" }`, so one alternative *is* set. But this reproduces the main finding again at two nesting levels (block syntax for nested attributes), while `examples/resources/thing/resource.tf` correctly writes `choice = { a = { ... } }`.

<a id="gtd-10"></a>

### GTD-10 `generate-config` silently rewrites auth schemes it does not recognise and gives every OAuth2 scheme the same env vars
- Severity: low
- Category: silent-drop
- Location: pkg/generator/config_generator.go:482-564 (`convertSecurityScheme`; unknown HTTP scheme at 516-522, unknown type at 558-562, OAuth2 env names at 535/539/552), :448-471 (`warnEnvVarCollisions`)
- Evidence: reproduced     Confidence: confirmed (OAuth2 env-var sharing reproduced; unknown-HTTP-scheme path confirmed by reading only)
- What: An HTTP scheme other than basic or bearer is emitted as `scheme: bearer` ("Treat unknown HTTP schemes as bearer with an env hint"). An unknown scheme type is emitted as `scheme: apiKey`. Neither produces a diagnostic or a `cfg.Warnings` entry. Emitted `auth:` entries carry no scheme name. Every OAuth2 and OIDC scheme gets `<PREFIX>_CLIENT_ID` / `<PREFIX>_CLIENT_SECRET` with no per-scheme suffix, and `warnEnvVarCollisions` only compares scheme-name suffixes, so two OAuth2 schemes share env vars without a warning.
- Trigger: a spec with `type: http, scheme: digest`, or with two OAuth2 schemes, then `eidos generate-config`.
- Repro: not run. The effect on a provider regenerated from the emitted config is unverified.
- Verification (partly reproduced): the shared OAuth2 env vars are real. `eidos generate-config --spec test/specs/oauth2-security.yaml --provider-name o-auth2-security-api --output o.yaml` emits two `scheme: oauth2` entries (flows `authorization_code` and `client_credentials`), both with `client_id_env: O_AUTH2_SECURITY_API_CLIENT_ID` / `client_secret_env: O_AUTH2_SECURITY_API_CLIENT_SECRET`, and `generate-config` prints no collision warning. The more serious consequence, that the unnamed entries are then applied to the wrong scheme, is recorded as a new finding below ("Starter-config `auth:` entries are all applied to the first scheme of each type"). The "unknown HTTP scheme silently becomes bearer" half is refuted for the stated trigger: with `aKey: {type: http, scheme: digest}` (`work/gen-testsdocs-2/k2/dig.yaml`), `eidos generate-config` prints `error: Failed to map security scheme to provider config: scheme "aKey": unsupported HTTP security scheme "digest"` and `refusing to write starter config: spec has error-severity diagnostics` (plain `generate` fails the same way). So the fallback branches at config_generator.go:516-522 and :558-562 look unreachable from a parsed spec (dead code), not a silent rewrite. Severity of what remains (shared OAuth2 env vars) stays low.

<a id="gtd-11"></a>

### GTD-11 `generate-config` always writes hard-coded global timeouts not derived from the IR
- Severity: medium (raised from low by the verification pass: it changes every managed resource's schema)
- Category: gap
- Location: pkg/generator/config_generator.go:56, :159-166 (`defaultGlobalTimeouts`)
- Evidence: reproduced     Confidence: confirmed
- What: `GlobalTimeouts: defaultGlobalTimeouts()` (20m/10m/20m/10m) is set unconditionally. `convertLogging` in the same file returns nil when nothing is configured so the file "stays honest", but timeouts are not treated that way.
- Trigger: any `generate-config` run. If a global `timeouts:` section makes the generator add a `timeouts` block to every resource, then generating with the starter config differs from generating without it. That is the round-trip property I was asked to check and could not (see last finding).
- Repro: for every spec in `test/specs/` with a managed resource: `eidos generate-config --spec S --provider-name <same name plain generation uses> --output named/S.yaml`, then `eidos generate --spec S --output p/S` vs `eidos generate --spec S --config named/S.yaml --output c3/S`, `diff -r -x generator.yaml`. Every managed resource gains a `timeouts` block it did not have before (mycloud-pets `resource_pet.go`):
  ```
  > 	Timeouts *PetTimeoutsModel `tfsdk:"timeouts"`
  > ... Blocks: map[string]schema.Block{"timeouts": schema.SingleNestedBlock{Attributes: map[string]schema.Attribute{"create": schema.Int64Attribute{MarkdownDescription: "Maximum time in seconds for the create operation. Defaults to 1200.", ...
  > 	timeout := 20 * time.Minute
  > 	ctx, cancel := context.WithTimeout(ctx, timeout)
  ```
  plus a "### Nested Blocks" docs section. Seen on constraint-validators, etag-concurrency, mycloud-pets, mycloud (7 resources), nested-unions, put-as-create(-composite), swagger-formdata. So the starter config is not neutral: adopting it adds a schema block and 10-20 minute operation deadlines that plain generation does not have. (Separately, the starter's `timeouts` attributes are Int64 seconds while the config uses duration strings; not a bug, just noted.)

<a id="gtd-12"></a>

### GTD-12 `sanitizeEnvSuffix` reports problems with `log.Printf` instead of diagnostics
- Severity: low
- Category: robustness
- Location: pkg/generator/config_generator.go:1104-1119
- Evidence: read-only     Confidence: likely
- What: An empty sanitised name falls back to `"UNKNOWN"` and a suffix over 64 characters is truncated. Both are reported only through the global `log.Printf`. No `pkg/diagnostics` entry and no `cfg.Warnings` entry is produced, so API and MCP callers never see it.
- Trigger: a provider or security-scheme name with no ASCII letters or digits (for example a non-Latin title), or a name longer than 64 characters. The env var becomes `UNKNOWN_…` or is truncated, possibly colliding.
- Repro: read-only.
- Verification: independently confirmed by reading pkg/generator/config_generator.go:1104-1119 (`log.Printf("sanitizeEnvSuffix: input %q sanitized to empty string, falling back to UNKNOWN", …)` and the truncation `log.Printf`); no diagnostics or `cfg.Warnings` path. Not run.

<a id="gtd-13"></a>

### GTD-13 Front-matter `description` carries Markdown backslash escapes on six page kinds
- Severity: low
- Category: docs
- Location: pkg/generator/docs.go:78, :154, :281-286, :337-342, :840-854 (`escapeDescription`); pkg/generator/docs_advanced.go:20, :52, :83, :120
- Evidence: reproduced     Confidence: confirmed
- What: Resource, data source, action, ephemeral, list-resource and function pages put `escapeDescription(...)` into the YAML block scalar `description: |-`. That function backslash-escapes `# * _ [ ] \` |`. YAML block scalars are literal, so the Registry subtitle shows the backslashes. The index page was moved to `plainTextSummary` for exactly this reason (comment at docs.go:808-814) but the other pages were not.
- Trigger: any description containing an underscore or the other listed characters, for example "Create a user_group" becomes `Create a user\_group`.
- Repro: `work/gen-testsdocs-2/h/spec3.yaml` (createWidget `summary: "Create a user_group [beta] `x`"`), `eidos generate --spec spec3.yaml --output o3 --skip-build`; `o3/docs/resources/widget.md`:
  ```
  description: |-
    Create a user\_group \[beta\] \`x\`
  ---
  # hostile_widget Resource
  Create a user_group [beta] `x`
  ```
  The front matter is a literal block scalar, so the backslashes are part of the subtitle string; the page body (correctly) has none. Only the resource page kind was exercised.

<a id="gtd-14"></a>

### GTD-14 `escapeDescription` does not neutralise `<`, `>`, `&` or backslash
- Severity: low
- Category: docs
- Location: pkg/generator/docs.go:840-854 (`escapeDescription`), :741-744 (`bodyDescription`)
- Evidence: reproduced     Confidence: confirmed
- What: The function treats attribute descriptions as plain text but leaves HTML-significant characters and existing backslashes alone. `bodyDescription` emits the spec description verbatim as the page body, by design.
- Trigger: a description such as `Format: <region>-<zone>` renders as unknown HTML tags and the placeholder text disappears. An unclosed `<!--` or `<details>` swallows the rest of the page. `C:\*` becomes `C:\\*`, which un-escapes the asterisk.
- Repro: read-only. Rendering on the Registry was not checked.
- Verification (emitted output inspected, so Evidence is now effectively reproduced for the emitted text; rendering still unchecked): `work/gen-testsdocs-2/h/spec.yaml` property `name: {description: "Name | piped <region>-<zone> C:\\*"}` yields the row `` * `name` (String, required) - Name \| piped <region>-<zone> C:\\* `` in `out/docs/resources/widget.md`, and the provider `info.description` containing `<script>alert(1)</script>` is copied verbatim into the `docs/index.md` body. `<region>`/`<zone>` and the `<script>` tag reach the Markdown unescaped, as described.

<a id="gtd-15"></a>

### GTD-15 Schema docs rows never mark attributes Sensitive or write-only
- Severity: low
- Category: gap
- Location: pkg/generator/docs.go:471-489 (`writeDocsAttributeRow`), :610-627 (`writeDocsNestedChildAttr`)
- Evidence: reproduced     Confidence: confirmed
- What: Rows print name, type label, Required/Optional/Computed and description only. `AttributeIR.Sensitive` and `AttributeIR.WriteOnly` exist (both are read in config_generator.go) but never reach the docs. The only secrecy note in docs_notes.go is the "unmarkable secret" warning for actions and list resources.
- Trigger: any resource with a sensitive or write-only attribute. Its page does not say so. I did not check whether the IR carries deprecation.
- Repro: read-only.
- Verification (reproduced; Evidence: reproduced, Confidence: confirmed): `work/gen-testsdocs-2/h/spec.yaml` property `secret: {type: string, writeOnly: true, format: password}` becomes `"secret": schema.StringAttribute{Optional: true, Computed: true, Sensitive: true}` in `resource_widget.go`, but its docs row is just `` * `secret` (String, optional) `` with no Sensitive marker. Same for the provider's `bearer_token` (`Sensitive: true`) in `docs/index.md`.

<a id="gtd-16"></a>

### GTD-16 README makes inaccurate statements and references files that `--skip-build` omits
- Severity: low
- Category: docs
- Location: pkg/generator/readme.go:15-51; pkg/generator/build_files.go ~915-920
- Evidence: reproduced     Confidence: confirmed
- What:
  1. "The `X` Terraform provider is used to manage resources on `registry.terraform.io/ns/X`" names the registry source address as the managed platform. This is visible in the checked-in `examples/mycloud-provider/README.md`.
  2. `Readme(cfg)` is always emitted, but it instructs `make install` and refers to "the generated release workflow and `.goreleaser.yml`". Those files are appended only under `opts.IncludeBuild`.
  3. The README has no provider configuration, authentication or environment-variable documentation.
- Trigger: any generation for item 1; `eidos generate --skip-build` for item 2.
- Repro: item 2 was not run.
- Verification (item 2 reproduced; Evidence: reproduced, Confidence: confirmed): `eidos generate --spec work/gen-testsdocs-2/h/spec3.yaml --output o3 --skip-build` writes `README.md docs examples generator.yaml go.mod internal main.go` (no `GNUmakefile`, `.goreleaser.yml`, `.github/`), yet `o3/README.md` still says "Build and install the provider locally: `make install`" and "The generated release workflow and `.goreleaser.yml` produce Terraform Registry-compatible artifacts". Item 1 is visible in the same file ("The `hostile` Terraform provider is used to manage resources on `registry.terraform.io/hostile/hostile`"). Item 3 confirmed by reading the file.

<a id="gtd-17"></a>

### GTD-17 Coverage happy bodies key the ID by tfsdk name and ignore response envelopes (tests pass via the tfsdk-name fallback; wire-name path untested)
- Severity: low
- Category: tests
- Location: pkg/generator/coverage_tests.go:761-793 (`idBodyJSON`, `mapErrBody`), :440-446, :526, :585; contrast pkg/generator/acceptance_tests.go:899-907
- Evidence: reproduced     Confidence: confirmed (predicted failure refuted; coverage gap remains)
- What: `idBodyJSON` builds `{"<info.attr>": …}`, documented as "keyed by the identifier's tfsdk attribute name". The acceptance mock in the same package keys by `idInfo.wire` and comments that "a presence check on the snake_case tfsdk name always misses". Separately, list data-source and list-resource happy bodies honour `responseEnvelope`, but resource happy bodies do not.
- Trigger (unverified): a resource whose ID wire name differs from its attribute name (`petId` vs `pet_id`), or one with a response envelope. If decoding is by wire name, `Create_Happy` would report "did not contain an identifier" and `*_MapError` would not trigger.
- Repro: not attempted. Needs a spec with a camelCase ID property.
- Verification (predicted failure refuted; downgraded to a test-coverage gap): with `widgetId` (tfsdk `widget_id`) in `work/gen-testsdocs-2/h/spec.yaml`, `resource_widget_remote_test.go` uses `newMockClientStatus(t, 201, "{\"widget_id\":\"example-id\"}")` and `go test -vet=off -run 'TestWidgetResource_' ./internal/provider/` passes (`ok`). The generated `applyJSONToModel` (json_convert.go) looks up `data[name]` (tfsdk) first and falls back to `data[wire]`, so the tfsdk-keyed body decodes. The real remaining issue is that the happy/MapError tests only exercise the tfsdk-name fallback, never the wire-name path a real API uses (`widgetId`), so a regression in wire-name decoding would not be caught. The response-envelope half was not tested.

<a id="gtd-18"></a>

### GTD-18 Dead emitters: mapper test files and `AcceptanceTestFiles`
- Severity: low
- Category: maintainability
- Location: pkg/generator/tests.go:249-382 (`MapperTestFile`, `DataSourceMapperTestFile`, `generateMapperModelTests`); pkg/generator/acceptance_tests.go:83-87 (`AcceptanceTestFiles`)
- Evidence: reproduced     Confidence: confirmed
- What: A grep over `pkg/` and `cmd/` excluding `_test.go` found no caller of these functions. `TestFiles` and `build_files.go` never reference them. About 130 lines emit tests for `internal/protocol/value_mappers.go`, which another reviewer has recorded as never generated. The round-trip test they would emit only round-trips an empty model.
- Trigger: none at runtime.
- Repro: `grep -rn "MapperTestFile\|AcceptanceTestFiles(" pkg cmd --include=*.go | grep -v _test.go` returned only the definitions.
- Verification: independently confirmed. `grep -rn "MapperTestFile\|DataSourceMapperTestFile\|AcceptanceTestFiles(" pkg cmd --include=*.go | grep -v _test.go` shows only the definitions (tests.go:252, :275; acceptance_tests.go:85) plus `ResourceAcceptanceTestFiles`, which *is* called (tests.go:392) and is what `AcceptanceTestFiles` wraps. So `AcceptanceTestFiles` is a dead 1-line alias and the mapper emitters are dead.
- Duplicate of: [ARCH-02](../AUDIT_FINDINGS.md#arch-02) — same root cause; kept here for its additional evidence, not counted separately.

<a id="gtd-19"></a>

### GTD-19 Client test `TestOAuth2AuthorizationCodeRefresh_RotatesToken` does not test rotation
- Severity: low
- Category: tests
- Location: pkg/generator/client_tests.go:1105-1126
- Evidence: read-only     Confidence: likely
- What: The stub returns `"refresh_token":"rotated"`, but the test applies the interceptor once and asserts only that the first request sent `initial-rt`. Nothing forces a second refresh or checks that `rotated` is used.
- Trigger: a client that ignores rotated refresh tokens passes.
- Repro: read-only.
- Verification: independently confirmed by reading pkg/generator/client_tests.go:1105-1126: one `applyInterceptor` call, then assertions only on `grant_type` and `refresh_token == "initial-rt"`; `rotated` is never asserted.

<a id="gtd-20"></a>

### GTD-20 `convertPolymorphism` looks up the discriminator mapping by variant schema name
- Severity: low
- Category: maintainability (was bug; see Verification)
- Location: pkg/generator/config_generator.go:1040-1096 (lines 1056 and 1064)
- Evidence: reproduced     Confidence: confirmed (lookup miss real; no effect on generation)
- What: `ObjectValidatorExprs` uses the keys of `Discriminator.Mapping` as allowed discriminator values, so the map is value to schema. `convertPolymorphism` does `mapped, ok := d.Discriminator.Mapping[v.Name]` with `v.Name` being the variant schema name, then emits `Mapping: {mapped: v.Name}`. That hits only when a discriminator value equals a schema name, and it emits the pair inverted relative to the union-level mapping written a few lines later.
- Trigger: a discriminated `oneOf` with a mapping, then `generate-config`. Per-variant discriminator entries would be missing or inverted.
- Repro: not checked. I did not confirm the IR's mapping orientation or how `pkg/config` consumes the per-variant field. The emitted `<scratch>/rt/complex-polymorphism.gen.yaml` can be read to settle it.
- Verification (lookup miss reproduced, impact refuted; downgrade to maintainability/dead output): `eidos generate-config --spec test/specs/complex-polymorphism.yaml` emits `variants: [{schema: Cat}, {schema: Dog}]` with no per-variant `discriminator`, because the mapping keys are `cat`/`dog`, not `Cat`/`Dog`; the union-level `discriminator.mapping` is emitted correctly. However nothing consumes either field: `toPolymorphismConfig` (pkg/transformer/override.go:1915-1937) copies only `Schema`, `ResourceName` and `DatasourceName` from each variant and ignores `Discriminator` at both levels. So the lookup bug changes no generated output; the real issue is that `polymorphism.oneOf[].discriminator` and `variants[].discriminator` are accepted config keys that are silently ignored (not separately reported elsewhere as far as I know).

<a id="gtd-21"></a>

### GTD-21 Test, docs and example content is generated eagerly, outside the per-file render recovery
- Severity: low
- Category: robustness
- Location: pkg/generator/acceptance_tests.go:31-41; pkg/generator/coverage_tests.go:346-354; pkg/generator/tests.go:17-20, :87-90; pkg/generator/docs.go:67-90; pkg/generator/examples.go:17-20; pkg/generator/config_generator.go:138-150
- Evidence: read-only     Confidence: likely (but see Verification: overstated)
- What: These constructors build the AST or text while the file list is assembled (`GoCodeAST(path, generateX(...))`, `staticFile(path, generateY(...))`), not inside `File.Render`. AGENTS.md requires generator panics to be returned as render errors via `renderFileSafely`. That can only protect work done inside `Render`.
- Trigger: a panic on an unexpected IR shape in any of these builders would propagate from file-list assembly. I did not read `harness.go` or the `build_files.go` callers to see whether a recover exists higher up, and I found no concrete panicking input in my files.
- Repro: none.
- Verification (overstated; impact downgraded): entity files use `renderEntitySafely` (pkg/generator/harness.go:196-211) to turn construction panics into an ErrorFile, and these test/doc/example builders do not, so the per-file contract is indeed not applied to them. But there are outer recovers on every entry point: `recoverCommand` in cmd/eidos/generate.go:137-151 (CLI exits non-zero with an "internal error" message), cmd/eidos/api.go:169, pkg/mcp/tool.go:162 and pkg/mcp/tools.go:1251. So a panic here fails the whole run cleanly rather than crashing the process; the remaining issue is only that it is not isolated to one file. No panicking input was found.

<a id="gtd-22"></a>

### GTD-22 `generate-config` round-trip does not hold: the starter config changes the generated provider for 12 of 19 reference specs (all 19 with default flags)
- Severity: medium (raised from low by the verification pass; the round-trip fails on 19/19 specs, see Verification)
- Category: tests
- Location: pkg/generator/config_generator.go (whole file)
- Evidence: reproduced     Confidence: confirmed
- What was run, per spec:
  ```
  eidos generate-config --spec S --output rt/S.gen.yaml --force
  eidos generate --spec S --dry-run --dry-run-output rt/S.plain.json
  eidos generate --spec S --config rt/S.gen.yaml --dry-run --dry-run-output rt/S.cfg.json
  ```
- Result: `generate-config` exited 0 for all 19 specs. Both `generate --dry-run --dry-run-output …` invocations exited 1 for all 19 specs, with and without the config, and wrote no summary file. Because the no-config run failed identically, the failure is in my invocation or in `--dry-run-output` handling, not in the emitted config. I was stopped before reading the logs. **No round-trip conclusion can be drawn.**
- Other observations: lines matching "warn" in `generate-config` output were 0 for 9 specs, and 1 (callback-example, constraint-validators, mycloud-pets, parameter-types, webhooks), 2 (etag-concurrency, link-example, swagger-formdata), 4 (oauth2-security) and 16 (mycloud) for the rest. I did not check whether these are the same warnings plain generation prints. YAML escaping relies on `yaml.Marshal` and was not probed with hostile names. Default overwrite refusal was not tested (I always passed `--force`).
- Pick-up: read `<scratch>/rt/mycloud-pets.plain.log` for the rc=1 cause, then compare the two dry-run summaries or two `--output` trees per spec.
- Verification (settled; Evidence: reproduced, Confidence: confirmed): the rc=1 was the reviewer's invocation. `.plain.log` says `dry-run output path ".../rt/mycloud-pets.plain.json" must be a relative path inside the current working directory`; `--dry-run-output` only accepts a relative path. Re-run from the scratch dir (`work/gen-testsdocs-2/rt`) with relative paths, for all 19 top-level specs:
  ```
  eidos generate-config --spec S --output n.yaml
  eidos generate --spec S --dry-run --dry-run-output n.plain.txt
  eidos generate --spec S --config n.yaml --dry-run --dry-run-output n.cfg.txt
  ```
  All three exit 0 for all 19 specs, and every emitted key is accepted by `pkg/config` (it decodes with `KnownFields(true)`, config.go:869, and no load error occurred). **The round-trip does not hold.** Differences:
  1. All 19 specs: the provider is renamed to `generated` (see new finding "`eidos generate-config` defaults the provider name to `generated`").
  2. With the name corrected (`--provider-name` set to the name plain generation uses; `work/gen-testsdocs-2/rtout`, `diff -r -x generator.yaml p/S c3/S`), 7 specs are byte-identical (all-of-nesting, callback-example, circular-references, link-example, mycloud-data, parameter-types, webhooks) and 12 differ:
     - every spec with a managed resource gains a `timeouts` block (finding "always writes hard-coded global timeouts", now reproduced);
     - complex-polymorphism, mycloud-pets, mycloud, oauth2-security, ephemeral-resources: the emitted `auth:` entries add `os.Getenv(...)` fallbacks to `Configure` and "May also be set with the `X` environment variable" to the docs, which plain generation does not have;
     - ephemeral-resources: the wired `create_token` ephemeral resource becomes an unwired scaffold, `ephemeral_create_token_remote_test.go` disappears, a new "is not wired to a remote API endpoint" warning appears, and `issue_credentials` loses its spec status codes (new finding);
     - oauth2-security: a new warning `auth override names an undeclared OAuth2 flow ... flow "client_credentials" for scheme "oauth2_authorizationCode"` (new finding on auth matching);
     - swagger-formdata: the starter's echoed `id_attribute` turns "import suppressed: import target is computed-only" into an *enabled* `ImportState` on `note` and `upload` (`resource.ResourceWithImportState` added, new acceptance import step);
     - provider-functions: function `Summary` changes from `search-api_lookup_tags` to `Lookup Tags`.
  - YAML escaping: the emitted file is produced by `yaml.Marshal`; values from a spec description containing `:`, `#`, `"` and newlines were quoted correctly (e.g. ephemeral-resources' long description is emitted single-quoted and reloads). An operationId `"*create: #Widget"` is emitted as `- operation: '*create: #Widget'` and the config reloads and matches (`work/gen-testsdocs-2/h/spec2.yaml`, `y.yaml`); a multi-line description with `"`, `#`, `|` and `<script>` is emitted as a `|-` block scalar and reloads. No escaping bug found.

<a id="gtd-23"></a>

### GTD-23 Starter-config `auth:` entries are all applied to the first scheme of each type, so a regenerated provider sends one credential under another scheme's header
- Severity: high
- Category: bug
- Location: pkg/generator/config_generator.go:433-440 (`convertAuth`, entries carry no scheme name), :482-503 (`convertSecurityScheme`); pkg/transformer/security.go:370-439 (`ApplyAuthOverrides`, `findSchemeByAuthConfig` returns the first scheme of the matching type and never skips one already matched)
- Evidence: reproduced     Confidence: confirmed
- What: `generate-config` emits one `auth:` entry per security scheme without any scheme name. On reload, `findSchemeByAuthConfig` matches "by scheme type; when the spec declares several schemes of a type, the first in the supplied order receives the override". So with two schemes of the same type, every entry lands on the first scheme, in order, and the last one wins: its `header_name`, `env_var`, `flow`, `token_url` overwrite the first scheme's values; the second scheme gets nothing. No warning is produced for apiKey; for OAuth2 only an "undeclared OAuth2 flow" warning appears.
- Trigger: any spec with two apiKey (or two OAuth2, two bearer) schemes, then `generate --config <starter>`; the same applies to the `generator.yaml` that `generate --generate-config` writes into the output directory.
- Repro: `work/gen-testsdocs-2/k2/spec.yaml`: `aKey: {type: apiKey, in: header, name: X-A-Key}`, `bKey: {type: apiKey, in: header, name: X-B-Key}`, global `security: [{aKey: [], bKey: []}]`, one CRUD resource.
  ```
  eidos generate-config --spec spec.yaml --provider-name keys --output g.yaml
  eidos generate --spec spec.yaml --output p
  eidos generate --spec spec.yaml --config g.yaml --output c
  grep -rn 'APIKeyAuth(' p/internal/provider c/internal/provider
  p/.../provider.go:68: client.WithSchemeInterceptor("aKey", client.APIKeyAuth(config.AKey.ValueString(), "header", "X-A-Key"))
  p/.../provider.go:71: client.WithSchemeInterceptor("bKey", client.APIKeyAuth(config.BKey.ValueString(), "header", "X-B-Key"))
  c/.../provider.go:76: client.WithSchemeInterceptor("aKey", client.APIKeyAuth(config.AKey.ValueString(), "header", "X-B-Key"))
  c/.../provider.go:79: client.WithSchemeInterceptor("bKey", client.APIKeyAuth(config.BKey.ValueString(), "header", "X-B-Key"))
  ```
  `a_key` is now sent as `X-B-Key` and falls back to env var `KEYS_BKEY`; the docs say "Sent in the header as "X-B-Key"". Both `generate` runs print the same warnings (none about auth). On `test/specs/oauth2-security.yaml` the same mechanism puts the `client_credentials` entry on `oauth2_authorizationCode` (`warning: auth override names an undeclared OAuth2 flow: ... flow "client_credentials" for scheme "oauth2_authorizationCode"`).

<a id="gtd-24"></a>

### GTD-24 Starter-config `open_mapping` / `close_mapping` / `renew_mapping` strings replace the inferred ephemeral mappings, unwiring a wired ephemeral resource
- Severity: medium
- Category: bug
- Location: pkg/generator/config_generator.go:362-380 (`convertEphemeralResources`, `mappingString`); pkg/api/handler.go:1338-1354 (`applyEphemeralOverrideExtras`), :1940-1950 (`operationMappingFromString`)
- Evidence: reproduced     Confidence: confirmed
- What: `generate-config` echoes each ephemeral resource's inferred mappings as `"POST /path"` strings. On reload, `applyEphemeralOverrideExtras` replaces the inferred `OperationMappingIR` with `operationMappingFromString`, which keeps only method, path and `defaultSuccessCodes(method)`. The request body, parameters and the spec's success codes are lost.
- Trigger: `test/specs/ephemeral-resources.yaml`, generated with and without its own starter config.
- Repro (`work/gen-testsdocs-2/rtout`): `eidos generate-config --spec test/specs/ephemeral-resources.yaml --provider-name token-api --output named/ephemeral-resources.yaml`, then `generate` with and without `--config`:
  ```
  warning: Ephemeral resource "token-api_create_token" is not wired to a remote API endpoint: The generated Open body is an honest scaffold ... its required config attribute "name" is not referenced by any Open parameter (a bodiless open only sends declared parameters).
  ```
  Only with the config. `ephemeral_create_token.go` loses its `openRemote` (JSON body POST to `/tokens/create`) and becomes a scaffold; `ephemeral_create_token_remote_test.go` is no longer emitted; `ephemeral_issue_credentials.go` changes `httpResp.StatusCode == 200` to `== 201 || == 200` (open/renew) and `== 204` to `== 204 || == 200` (close). The project's own reference spec for ephemeral wiring is broken by its own starter config.
- Also observed as: [E2E-13](e2e-realworld.md#e2e-13).

<a id="gtd-25"></a>

### GTD-25 `eidos generate-config` defaults the provider name to `generated`, unlike `eidos generate --generate-config`
- Severity: medium
- Category: bug
- Location: cmd/eidos/generate_config.go:43 (`--provider-name` default `"generated"`); cmd/eidos/generate.go:102 (same flag, default "spec title"); pkg/api/handler.go:1952-1964 (`providerName`); docs/usage.md:100 vs :138
- Evidence: reproduced     Confidence: confirmed
- What: The standalone command writes `provider: {name: generated, display_name: terraform-provider-generated}` unless `--provider-name` is passed, whereas `generate --generate-config` and plain `generate` derive the name from `info.title`. usage.md documents both defaults, so the behaviour is documented, but the starter config is then not a starter for the same provider: generating with it renames every resource/data source type (`mycloud-pets_pet` → `generated_pet`), the registry address, the module path and all derived env vars (`GENERATED_API_KEY`).
- Trigger: `eidos generate-config --spec S --output g.yaml` without `--provider-name`, then `eidos generate --spec S --config g.yaml`.
- Repro: all 19 `test/specs/*.yaml` (`work/gen-testsdocs-2/rt`): dry-run summary header changes from e.g. `Eidos dry-run summary for provider "all-of-nesting-api"` to `... provider "generated"`; diagnostics mention `generated_pet`, `generated_widget`, etc.
- Duplicate of: [API-15](surface-api.md#api-15) — same root cause; kept here for its additional evidence, not counted separately.

<a id="gtd-26"></a>

### GTD-26 Starter config's echoed `id_attribute` turns a suppressed import into an enabled one
- Severity: low
- Category: bug
- Location: pkg/generator/config_generator.go:236 (`convertResources`, `IDAttribute: r.IDAttribute` echoed for every resource)
- Evidence: reproduced     Confidence: confirmed
- What: Plain generation suppresses import when the inferred identifier is Computed-only ("import suppressed: import target is computed-only ... stays non-importable"). The starter config writes the inferred id back as an explicit `id_attribute`, which the transformer treats as a user choice and enables `ImportState` with a different warning ("import target is computed-only: The import format "{note_id}" ..."). So adopting the starter config silently flips the importability decision the generator made.
- Trigger: `test/specs/swagger-formdata.yaml` (`note`, `upload`), or `work/gen-testsdocs-2/h/spec2.yaml` (`widget`).
- Repro: `diff p/swagger-formdata/internal/provider/resource_note.go c3/swagger-formdata/internal/provider/resource_note.go` (work/gen-testsdocs-2/rtout) adds `_ resource.ResourceWithImportState = (*NoteResource)(nil)` and an import step to `resource_note_acceptance_test.go`.

<a id="gtd-27"></a>

### GTD-27 Generated acceptance mock always JSON-decodes the request body, so the lifecycle test fails for form-encoded resources
- Severity: medium
- Category: bug
- Location: pkg/generator/acceptance_tests.go:1560-1569 and :1683-1692 (mock handlers emitted with `json.NewDecoder(r.Body).Decode(&body)` → `http.StatusBadRequest`); generated `resource_note.go` sends `application/x-www-form-urlencoded`
- Evidence: reproduced     Confidence: confirmed
- What: The emitted mock server decodes every create body as JSON and returns 400 on failure, but resources whose create consumes `application/x-www-form-urlencoded` send `url.Values`. The test generated for the project's own `swagger-formdata` reference spec therefore cannot pass.
- Trigger: `test/specs/swagger-formdata.yaml` (`createNote` consumes form-urlencoded).
- Repro: from the first reviewer's run (`work/gen-testsdocs/logs/test-swagger-formdata.log`; `go test ./...` in the generated provider, with the socket workaround, Terraform CLI fetched by terraform-plugin-testing):
  ```
  --- FAIL: TestAccNoteResourceLifecycle (5.73s)
      resource_note_acceptance_test.go:85: Step 1/1 error: Error running apply: exit status 1
      Error: Error creating form-data-api_note
      API error status=400 body=invalid character 'b' looking for beginning of value
  ```
  Confirmed by reading the emitted files: `resource_note_acceptance_test.go:40-41` `json.NewDecoder(r.Body).Decode(&body)` / `http.Error(w, err.Error(), http.StatusBadRequest)` versus `resource_note.go:69-81` `form := url.Values{}` ... `Content-Type: application/x-www-form-urlencoded`. The other 18 specs' generated providers passed `go test ./...` in that run. I did not re-run acceptance tests myself (no Terraform CLI here).


## Checked and refuted

Claims raised during the review that a second reviewer could not confirm. Listed so they are not re-investigated.

**Docs derive the provider name by splitting the type name at the first underscore**

- Severity: low
- Category: docs
- Location: pkg/generator/docs.go:185-219 (`providerDocsPrefix` and callers); pkg/generator/docs_advanced.go:147-177
- Evidence: reproduced     Confidence: confirmed (refuted)
- What: `page_title: "<type> Resource - <provider>"` uses `strings.SplitN(typeName, "_", 2)[0]` as the provider name. The function comment admits callers must follow the convention.
- Trigger: a provider whose Terraform type name contains an underscore. The page title names only the first segment. Whether hyphenated names seen in test specs (`mycloud-pets`, `upsert-api`) become underscore type names was not checked. `<scratch>/out/mycloud-pets/docs/resources/pet.md` would show it.
- Repro: not checked.
- Verification: the trigger cannot occur in a written provider. Default names come from `transformer.ToProviderTypeName` (kebab-case, pkg/api/handler.go:1957-1961), and an explicit `provider.name: my_cloud` in `generator.yaml` is rejected in write mode: `generation failed: prepare files for write mode: invalid BuildConfig: ProviderName "my_cloud" must match "^[a-zA-Z0-9][a-zA-Z0-9-]*$"`. Since provider names cannot contain `_`, the first underscore always separates the provider from the resource name, and hyphenated names are fine (`mycloud-pets_pet` → `mycloud-pets`). Side observation (outside this scope): the same `my_cloud` config passes `eidos generate --dry-run` with exit 0 and a normal summary, so dry-run does not run the BuildConfig validation that write mode does.

## Not reviewed in this area

Updated by the verification pass (second reviewer). All 13 scope files were read in full by the first reviewer; the second reviewer re-read the code paths behind each entry.

**Nothing was validated with a real Terraform or OpenTofu CLI.** Every HCL / `.tftest.hcl` / validator judgement above ("Unsupported block type", "undeclared input variable", "validator rejects the placeholder") comes from reading the emitted text against HCL and plugin-framework rules. `terraform fmt`, `validate`, `plan` and `test` were never run. The only Terraform-driven evidence is the first reviewer's acceptance-test run (terraform-plugin-testing obtained a CLI by itself; the download was not traced).

Done in the verification pass:

- All 23 original entries were re-checked; results are recorded inline under each entry as `Verification:`.
- `generate-config` round-trip settled for all 19 top-level `test/specs/*.yaml` (dry-run summaries and full `--output` trees, with and without a matching `--provider-name`).
- Custom specs written: `%`/`${`/`%{`/quotes/newline in enums, `minItems: 2`, exclusive (0,1) float, float `multipleOf`, `pattern`, required nested object, required `anyOf`/`oneOf`, camelCase id, writeOnly/password, description with `|`, `<…>`, `<script>`, `_`, `:` `#` `"`, operationIds with leading `*`/`&` and `: #`, two apiKey schemes, `scheme: digest`, `--skip-build`, underscore provider name.
- Generated provider for the hostile spec built and vetted (`go build` ok, `go vet` fails as recorded); its non-acceptance `TestWidgetResource_*` tests pass.
- Determinism: `eidos generate --generate-terraform-tests` and `eidos generate-config` on `test/specs/mycloud.yaml`, run twice: byte-identical trees and configs.
- Build/vet/test results for all 19 reference providers were read from the first reviewer's `logs/buildall.out`: 18/19 rc=0 throughout; swagger-formdata fails `go test` (new finding).

Still not done:

- **Terraform CLI**: see above. Also not checked: whether the Registry renders the escaped front matter / raw HTML the way the docs findings predict.
- `generate-config` overwrite refusal without `--force` was not tested.
- Docs accuracy against the generated provider (import ID format vs `ImportState`, list-resource and function pages) was not compared systematically; only resource and index pages were opened.
- Response-envelope half of the coverage-ID entry; map-key placeholder vs `PatternPropertiesValidator`; Go-only escapes (`\x1b`, `\a`) in HCL literals; OIDC scheme in `generate-config`; two-OAuth2 round-trip beyond `oauth2-security.yaml`.
- Whether the other ephemeral mapping consumers (`pkg/api/handler.go:1837-1838`, the "new ephemeral from config" path) and action mapping strings echoed by `generate-config` lose request bodies the same way. Only the ephemeral override path was traced.
- The first reviewer's unverified TF_ACC side effects (offline CI download, `make test` 120 s timeout) were not measured.

Scratch artifacts from the verification pass, all under `$S/work/gen-testsdocs-2/`:

- `rt/` — round-trip with default name: `<spec>.yaml` (starter config), `<spec>.plain.txt` / `<spec>.cfg.txt` (dry-run summaries), `.gc.log` / `.plain.log` / `.cfg.log`.
- `rtout/` — full trees: `p/<spec>` (no config), `c/<spec>` (default-name starter config), `c3/<spec>` (starter config generated with the matching `--provider-name`, configs in `named/`).
- `h/` — hostile spec (`spec.yaml`, `spec2.yaml` hostile operationIds, `spec3.yaml` summary with `_`), output in `h/out` (with `--generate-terraform-tests`) and `h/o3` (`--skip-build`).
- `u/` — required union attributes in `.tftest.hcl`.
- `k2/` — two apiKey schemes (`spec.yaml`, outputs `p/`, `c/`), digest scheme (`dig.yaml`).
- `det/` — double-run determinism outputs.

Scratch artifacts from the first reviewer remain under `.../scratchpad/work/gen-testsdocs/` (`out/<spec>/`, `logs/`, `buildall.sh`, `rt/`, `sock/`).
