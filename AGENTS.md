# AGENTS.md

Instructions for any AI coding agent working in this repository. This is the
canonical instruction file; vendor-specific files (e.g. `CLAUDE.md`) import it.

For full detail, see the linked docs in [Further reading](#further-reading).

## Project overview

Eidos is a Go CLI that generates Terraform providers from OpenAPI 2.0 / 3.0.x /
3.1.x specs. It parses a spec, normalizes and transforms it into an intermediate
representation (IR), and emits Terraform Plugin Framework code, documentation,
tests, and release tooling. Under active development; `eidos generate --dry-run`
and `eidos generate --output <dir>` are both usable (write mode refuses to
overwrite existing files unless `--force` is supplied).

## Hard rules

- **Never run `go mod tidy` without reviewing the `toolchain` line.** `go.mod`
  pins `go 1.26.0` + `toolchain go1.26.11`; CI resolves the toolchain from it.
  Do not change the `toolchain` line unless you intend to change the CI toolchain.
- **Generation must stay deterministic.** Identical spec + config must produce
  byte-identical output: no timestamps, random IDs, or nondeterministic
  ordering in generated code.
- **Fail loud, never silently.** Unsupported or ambiguous OpenAPI constructs must
  emit a diagnostic via `pkg/diagnostics`, never be dropped silently.
- **Generated bodies must be honest.** Resource CRUD bodies with a complete
  create/read/delete mapping, and the bodies of data sources, actions, ephemeral
  resources and list resources whose request can be sent, are wired to the
  generated API client and make real HTTP calls. Other bodies, and those of all
  functions (Terraform requires them to be pure), emit a clear runtime
  diagnostic (`resp.Diagnostics.AddError`/`AddWarning`) and carry the "is not
  wired to a remote API endpoint" scaffold marker — never an unconditional
  `TODO` stub, `panic`, or `NewFuncError("not implemented")`. Everything
  that is not wired also gets a generation-time Warning with the reason
  (`generator.UnwiredDiagnostics`).
- **Do not reintroduce jennifer.** Go source is emitted only via
  `pkg/generator/astgen` (`go/ast`, `go/token`, `go/format`). `text/template` is
  for text files only (docs, README, examples, `.tftest.hcl`).
- **Every `//nolint` must name the specific linter and carry a reason.** Review
  `.golangci.yml` per-path exclusions before adding one.
- **Golden snapshots are not edited by hand.** Regenerate with
  `EIDOS_UPDATE_GOLDEN=1 go test -run TestGoldenFiles ./pkg/generator` only when
  intentionally changing generation output, for all specs at once (no subtest
  filter). Also regenerate `examples/mycloud-provider` (`make examples`), which
  has the content for the mycloud spec. Review the changes of the
  `testfixtures/golden/<spec>/**/*.golden` files: they are the generated content.

## Common commands

Build the CLI:

```bash
go build -o eidos ./cmd/eidos
```

Run all tests:

```bash
go test ./...
```

Run tests with race detection and coverage, matching CI:

```bash
go test -v -race -coverprofile=coverage.out ./...
```

Run a single package or test:

```bash
go test ./pkg/generator
go test -run TestGoldenFiles ./pkg/generator
go test -run 'TestGoldenFiles/mycloud-pets' ./pkg/generator
```

Update checked-in golden snapshots after changing generation output:

```bash
EIDOS_UPDATE_GOLDEN=1 go test -run TestGoldenFiles ./pkg/generator
```

Lint (requires golangci-lint v2.x; config is `.golangci.yml` version `"2"`):

```bash
golangci-lint run ./...
```

Format and vet:

```bash
gofmt -w .
go vet ./...
```

Run the CLI locally after building:

```bash
./eidos generate --spec test/specs/mycloud.yaml --dry-run
./eidos generate-config --spec test/specs/mycloud.yaml --output mycloud-generator.yaml
./eidos api --port 8080
./eidos mcp
```

`go test ./...` is expected to pass locally; skipped tests require optional
tooling (`goreleaser`), `EIDOS_RUN_NETWORK_TESTS=1` or `TF_ACC=1`. The last two
run Terraform (and download it if necessary); generated code never sets `TF_ACC`.

## Repo layout

Every entry point runs the same pipeline, which is layered so each stage is
testable independently:

```
CLI (cmd/eidos/), HTTP API (pkg/api/), MCP server (pkg/mcp/)
  → Pipeline (pkg/pipeline/): Parser (pkg/parser/) → Transformer (pkg/transformer/)
  → IR (pkg/ir/) → Generator (pkg/generator/) → files on disk / dry-run summary
```

- `cmd/eidos/` — Cobra CLI (`root.go`): `generate`, `generate-config`, `api`
  (HTTP `POST /api/v1/validate`), `mcp` (MCP server over stdio). Tests build
  synthetic commands via `helpers_test.go` to avoid mutating global `os.Args`.
- `pkg/pipeline/` — turns a spec and an optional `generator.yaml` into the
  `ProviderIR` for all entry points: loads and validates the spec, filters
  operations, groups CRUD operations into resources, sorts the others into
  actions, ephemeral resources, list resources and functions (`classify.go`),
  applies the overrides, and runs the checks of the whole IR. It also builds
  starter configs (`starter.go`). To change how a construct is inferred, start
  here.
- `pkg/api/` — only the HTTP endpoint on top of the pipeline: limits, the
  response, its `detected` summary and the suggested config.
- `pkg/mcp/` — the tools of the MCP server.
- `pkg/specsource/` — loads specs and `generator.yaml` from files and URLs for
  all entry points, with size limits and the SSRF guard.
- `pkg/parser/` — in-house JSON and YAML 1.2 parser (`lexer.go`, `json.go`,
  `yaml.go`, `flow.go`, `scalar.go`; yaml.v3 is only its test reference) and
  parsers for 2.0 (`v2.go`), 3.0.x (`v30.go`), 3.1.x
  (`v31.go`); version detection, `$ref` resolution (within a document, and to
  files in the directory tree of a local spec; URLs, and files referenced by
  remote or inline specs, are rejected with a diagnostic and never read),
  validation, circular-ref handling.
- `pkg/transformer/` — the steps that `pkg/pipeline` combines: parser output →
  schemas (`allOf` flattening, polymorphism, type mapping), operations, CRUD
  groups, IDs, security, servers, params, naming, pagination, sensitive and
  write-only attributes, and the mechanics of overrides.
- `pkg/ir/` — pure data structs decoupling parser/transformer from generation
  (`ProviderIR`, `ResourceIR`, `DataSourceIR`, `ActionIR`, `EphemeralResourceIR`,
  `ListResourceIR`, `FunctionIR`, …). `server.go` defines `ServerIR`/
  `ServerVariableIR` for the OpenAPI `servers` URL template.
- `pkg/generator/` — emits the provider, all Go files via
  `pkg/generator/astgen`: `GoCodeAST` for files built as syntax trees, and
  `GoSource` for fixed source (a constant; what varies is passed as built
  declarations). `Harness` (`harness.go`) refuses Go files made in any other
  way and writes deterministically (lexicographic order,
  duplicate-path detection, all-or-nothing writes). `recorder.go` does record
  (`--dry-run`) and write modes. `golden_test.go` runs parse→transform→generate
  against `test/specs/` and compares to `testfixtures/golden/` (see
  `golden_store_test.go`), and enforces the scaffold-marker / no-stale-TODO
  invariants.
- `pkg/config/` — parses and validates `generator.yaml` (`config.go`,
  `values.go`); `generator.go` writes starter configs to disk.
- `pkg/diagnostics/` — typed `Error`/`Warning`/`Info` with source locations.
- `test/specs/` — reference OpenAPI specs; `testfixtures/golden/` — snapshots (a
  list with hashes per spec, and the content of files as `*.golden`, which Go
  tools ignore); `testfixtures/live/live_test.go` — live e2e tests.

See `docs/PROJECT_DESIGN.md` for the full architecture and IR design.

## Conventions

- Write Go that reads like the surrounding code: match comment density, naming,
  and idiom. `goimports` local prefix is `github.com/signalbreak-labs/eidos`
  (local-prefixed imports group after third-party).
- Generated Go follows `terraform-plugin-framework` conventions with comments
  derived from spec descriptions.
- Generator panics on unexpected IR shapes must be returned as render errors via
  `renderFileSafely` (`pkg/generator/harness.go`), not crashed.
- Unit tests live next to the code they exercise (`*_test.go` alongside source).
  `errcheck` stays active for unchecked function calls in tests; intentionally
  ignored errors need `//nolint:errcheck // <reason>`.

## Toolchain & lint

- `go.mod`: `go 1.26.0`, `toolchain go1.26.11`. CI uses `go-version-file: go.mod`.
- `.golangci.yml` is a v2 config, lint Go version pinned to `1.26`. CI uses
  `golangci-lint-action@v9` (`v2.12.2`). An older binary will fail to parse it
  (and versions built with Go < the `go` directive in `go.mod`, e.g. v2.2.1,
  cannot load the config).
- Enabled linters include `revive`, `gocritic`, `gosec`, `errorlint`, `gocognit`,
  `nolintlint`, `errcheck` (type-assertions + blank assignments), `predeclared`,
  `unparam`, `copyloopvar`, `makezero`, `prealloc`, `bodyclose`, `noctx`,
  `misspell` (US).

See `docs/standards.md` for the full standards reference.

## Current limitations

- Optional methods that Terraform calls on its own (ephemeral `Renew`/`Close`,
  action `ModifyPlan`/`ValidateConfig`) are not generated when they cannot be
  wired, and a generation-time Warning says so. A body that only reports an error
  would make every use of the ephemeral resource or action fail.
- `uniqueItems: true` is honored with Set attributes for managed resources, data
  sources (array responses), ephemerals, and actions. The one exception is list
  resources: the experimental `list/schema` package has no Set types, so a list
  endpoint whose response array declares `uniqueItems: true` is downgraded to
  List and surfaced with a fail-loud `diagnostics.Warning` at transform time.
- Operations are sorted into constructs by structure first. A complete CRUD
  group is a managed resource whatever its names say. Of the rest, a POST, PUT,
  PATCH or DELETE becomes an action, and a collection GET also becomes a list
  resource if there is a managed resource for its objects. Words in names are
  only a hint for the others: a POST is an ephemeral resource only if its
  response also has a secret or an expiry, or there is a lifecycle operation,
  and nothing reads the object back. A GET is a function only if the word is the
  last segment of its path. `x-terraform-*` extensions and `generator.yaml`
  overrides decide the other cases.

See `docs/PROJECT_DESIGN.md` §1.1 (Implementation Status), §23 (Remaining Gaps &
Accepted Limitations), and `docs/usage.md` §Current limitations for the detailed
register.

## Further reading

- `docs/PROJECT_DESIGN.md` — architecture, IR design, OpenAPI coverage, component
  design, plugin-framework/protocol integration, implementation status, and the
  canonical register of remaining gaps and accepted limitations (§23).
- `docs/standards.md` — consolidated engineering standards (toolchain, lint,
  formatting, testing, generation principles, release).
- `docs/usage.md` — CLI usage, `generator.yaml` reference, generated layout,
  troubleshooting.
- `CHANGELOG.md` — notable changes.