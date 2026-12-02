# Eidos Engineering Standards

This document is the canonical reference for the standards this project follows:
toolchain and build, lint and formatting, testing, and the generation principles
that govern generated output. It consolidates rules that are also enforced
mechanically by `.golangci.yml`, `go.mod`, CI workflows, and the test suite.

For project architecture, see [`PROJECT_DESIGN.md`](PROJECT_DESIGN.md).  
For using the CLI, see [`docs/usage.md`](usage.md).

## Toolchain and build

- `go.mod` declares `go 1.26.0` and `toolchain go1.26.11`. Do not manually change
  the `toolchain` line unless you intend to change the CI toolchain.
- CI reads the Go version from `go.mod` (`go-version-file: go.mod`), so build/test
  jobs resolve to Go 1.26.11 via the toolchain directive.
- `golangci-lint` is intentionally pinned to Go 1.26 by `.golangci.yml`
  (`run.go: "1.26"`), separate from the module file.
- With the default `GOTOOLCHAIN=auto`, `go mod tidy` respects the toolchain
  directive and does not change it. Review any automatic `toolchain` change
  before committing if you override `GOTOOLCHAIN` (e.g. `=local`).

## Lint

- Config: `.golangci.yml`, version `"2"`. Requires golangci-lint v2.x; an older
  binary will fail to parse the config. CI uses `golangci-lint-action@v9` with
  `version: v2.12.2` (built with Go 1.26; versions built with Go < the `go`
  directive in `go.mod`, e.g. v2.2.1, cannot load the config).
- Run: `golangci-lint run ./...`. Note `golangci-lint` is not assumed to be
  installed in local environments, so the lint suite is effectively enforced
  in CI.
- Enabled linters include `revive`, `gocritic`, `gosec`, `errorlint`,
  `gocognit`, `nolintlint`, `errcheck` (via the default standard set, with
  `check-type-assertions: true` and `check-blank: true`), `predeclared`,
  `unparam`, `usestdlibvars`, `copyloopvar`, `makezero`, `prealloc`, `bodyclose`,
  `noctx`, `misspell` (locale US), `whitespace`, `errname`, `reassign`,
  `unconvert`, `gocheckcompilerdirectives`, `gochecksumtype`, and
  `goprintffuncname`.
- `//nolint` directives are governed by `nolintlint`: `allow-unused: false`,
  `require-explanation: true`, `require-specific: true`. Every `//nolint` must
  name the specific linter and carry a reason comment. Review the per-path
  exclusions in `.golangci.yml` before adding a new `//nolint`.
- `errcheck` is **not** blanket-excluded for `*_test.go`; only unchecked type
  assertions are excluded (a wrong type fails loudly). Test code that
  intentionally ignores a function error must use `//nolint:errcheck // <reason>`.
- `gocognit` is enabled for production code. It is excluded only for `*_test.go`
  and for all of `pkg/config/config.go`, whose `Validate` is pending dedicated
  refactoring.

## Formatting

- `gofmt -s` and `goimports` are enforced via the `formatters` section of
  `.golangci.yml`.
- `goimports` local prefix is `github.com/signalbreak-labs/eidos`. Group imports so
  that local-prefixed packages come after third-party packages.
- Run `gofmt -w .` and `go vet ./...` locally before pushing.

## Testing

- Unit tests live next to the code they exercise (`*_test.go` alongside source).
- `go test ./...` is expected to pass locally. Match CI with:
  `go test -v -race -coverprofile=coverage.out ./...`.
- Golden regression tests live in `pkg/generator/golden_test.go`; specs are in
  `test/specs/` and checked-in snapshots in `testfixtures/golden/`. After
  intentionally changing generation output, update snapshots with:
  `EIDOS_UPDATE_GOLDEN=1 go test -run TestGoldenFiles ./pkg/generator`, then
  regenerate the sample provider with `make examples`. Review the changed
  content, not only the hashes. A snapshot consists of:
  - `<spec>.golden.json`: all generated files, each with its SHA-256 hash, and
    the spec's warnings.
  - `<spec>/<path>.golden`: the content of a file. Go tools ignore these files
    because of their extension, so they are not built, linted or used by
    `go mod tidy`.
  - A file is not stored again if it only differs from the file with the same
    path of an earlier spec in the provider's name and server URLs. Its
    `same_as` in the list names that spec, and the hash still covers every byte.
  - The content for the first spec, mycloud, is `examples/mycloud-provider/`,
    which `TestSampleProvider` compares.

  `.gitattributes` keeps the line endings of all of these files. To add a
  reference spec, put it at the end of `goldenCases`: files are compared with
  those of the specs before it.
- Live end-to-end tests are in `testfixtures/live/live_test.go`; they require
  `TF_ACC=1`. The tests that run generated acceptance tests or `terraform test`
  require `EIDOS_RUN_NETWORK_TESTS=1`. Generated code never sets `TF_ACC`, so
  `go test ./...` in a generated provider skips its acceptance tests
  (`TestGeneratedCode_LeavesTFACCToTheUser`). GoReleaser snapshot tests require the `goreleaser` binary.
- Golden tests enforce two generation invariants that must be preserved:
  - Every generated resource, data source, action, ephemeral resource, list
    resource and function file either calls the generated API client or carries
    the honest "is not wired to a remote API endpoint" scaffold marker. A file
    with neither is a test failure.
  - No stale `TODO` or `panic` markers remain in generated output.

## Generation principles

These principles (from `PROJECT_DESIGN.md` §3) are binding on the generator:

1. **Idempotent builds** — identical inputs (spec + config) produce identical
   output. No timestamps, random IDs, or nondeterministic ordering in generated
   code. The `Harness` writes files deterministically (lexicographic order,
   duplicate-path detection, all-or-nothing writes).
2. **Fail loud, never silently** — unsupported or ambiguous OpenAPI constructs
   produce warnings or errors via `pkg/diagnostics`, never silent drops.
3. **Spec-version parity** — OpenAPI 2.0, 3.0, and 3.1 normalize into a single IR;
   the generator never branches on spec version.
4. **Layered generation** — parsing (`pkg/parser`), transformation
   (`pkg/transformer`) and emission (`pkg/generator`) are separate so each layer
   can be tested independently. `pkg/pipeline` runs them for every entry point.
5. **Human-readable output** — generated Go follows `terraform-plugin-framework`
   conventions, idiomatic naming, and includes comments derived from spec
   descriptions.

## Code generation standard

- All generated `.go` files are emitted via `pkg/generator/astgen`, the
  standard-library Go source builder (`go/ast`, `go/token`, `go/format`). The
  external `github.com/dave/jennifer` dependency and the vendored jennifer fork
  have been removed; `astgen` is the sole Go-source emission path.
  - `GoCodeAST` is for files that are built as syntax trees.
  - `GoSource` is for files that are the same for every provider, such as the
    HTTP client. Their source is an `astgen.Source` constant that is parsed into
    a syntax tree. What differs between providers is passed as declarations that
    are built with `astgen` and replace the ones of the same names; it is never
    inserted as text.
  - The `Harness` refuses any other `.go` file.
- `text/template` is used only for text files, such as Markdown docs, README,
  `go.mod`, and release configuration.
- Generated bodies that are not yet wired to a real API must emit a clear runtime
  diagnostic (`resp.Diagnostics.AddError`/`AddWarning`) — never an unconditional
  `TODO` stub, `panic`, or `NewFuncError("not implemented")`.
- Generator panics on unexpected IR shapes are recovered by `renderFileSafely`
  (`pkg/generator/harness.go`) and returned as render errors rather than crashing
  the run.

## Release

- Release artifacts are produced by GoReleaser (`.goreleaser.yml`). Versioning
  and changelog generation are handled by the `release-please` GitHub Actions
  workflow (Google's release-please), which runs as the `signalbreak-release-bot`
  GitHub App so its PRs trigger CI and its tag pushes re-trigger `release.yml`.
  `release.yml` handles all `v*` tag pushes (human or bot) and, via GoReleaser's
  `homebrew_casks:` block, publishes the Homebrew cask to `signalbreak-labs/tap`.
- Releases have SBOMs and a build-provenance attestation (check a file with
  `gh attestation verify <file> --repo signalbreak-labs/eidos`). The CI image is
  published after the release, and its `latest` tag is the newest stable release.
- Generated providers ship with a registry manifest, GoReleaser config, and
  release workflow as scaffolding. This project does **not** publish to the real
  Terraform Registry.