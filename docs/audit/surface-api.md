# Audit findings — HTTP API, MCP server, and pipeline orchestration (`pkg/api/handler.go`)

Part of the [Eidos audit register](../AUDIT_FINDINGS.md) (summary, index and cross-cutting findings live there). Tracking only — nothing here has been fixed.

- Scope: `pkg/api/`, `pkg/mcp/`, `cmd/eidos/api.go`, `cmd/eidos/mcp.go`
- Review status: complete for the HTTP endpoint, most MCP tools and the inference logic in `handler.go` (two reviewers); a few MCP tools were not examined (listed at the end of the area file)
- Lead check: Re-ran through the CLI: a refused overwrite leaves the first files written; `$ref` fan-out cost grows by the fan-out factor per level (2.8 KB spec: 1.7 s, 240 MB). Independently reproduced with fresh specs: a `$ref`'d query parameter becomes a Required attribute that is never sent; a create operationId beginning with an action verb (`sendMessage`) silently turns the resource into two actions and a data source.
- Findings: 39 (plus 6 recorded here that duplicate a finding in another area)

Paths such as `$S/...` and `$W/...` in reproductions are the reviewer's throwaway work directories, not part of the repository; the triggering spec fragment and the observed output are quoted inline.

## Reviewer's method notes

Scope: `pkg/api/handler.go`, `pkg/api/duplicates.go`, `pkg/mcp/*.go` (non-test),
`cmd/eidos/api.go`, `cmd/eidos/mcp.go`, the API/MCP sections of `docs/usage.md`,
`README.md`, `docs/PROJECT_DESIGN.md` §7.1.2/§7.1.3, and the `Dockerfile`.

Conventions used in repros:
- `EIDOS=<scratchpad>/bin/eidos` (prebuilt CLI from the current tree).
- `W=<scratchpad>/work/surface-api` (my scratch dir). Helper scripts:
  `$W/tools/hostile.py` (hostile spec generator), `$W/tools/mcpcall.py`
  (stdio JSON-RPC driver: initialize -> tools/call).
- API server started as `eidos api --port 48731` from `$W`.

## Findings

<a id="api-01"></a>

### API-01 API: a 3 KB spec makes one request burn 16 s CPU, 1.7 GB RSS and return an 88 MB body ($ref fan-out is expanded exponentially, nothing bounds it)
- Severity: high
- Category: security
- Location: pkg/api/handler.go:202 (`validateContext`, no ctx check inside/after `buildIRPreview` at :310), pkg/api/handler.go:129 (`json.Marshal(resp)` of the whole `ir_preview`), cmd/eidos/api.go:99-107 (server: no per-request deadline, no concurrency limit); expansion itself happens in `transformer.OperationsFromSpecWithOptions` (pkg/transformer/from_parser.go:37) which inlines every `$ref` use.
- Evidence: reproduced     Confidence: confirmed
- What: A schema DAG with `n` levels where each level has `m` properties that all `$ref` the next level is inlined once per use, so the IR (and the JSON response, which embeds the full `ir_preview`) is O(m^n) in size for an O(n*m) request. `maxRequestBodySize` (10 MiB) bounds only the input. `checkCtx()` is called between stages but the last call is *before* `buildIRPreview`; nothing checks the context during or after the expensive stage, and `http.Server.WriteTimeout` does not cancel a running handler (the comment at handler.go:181-182 "a client disconnect or the server's WriteTimeout aborts the pipeline" is wrong on both counts for this stage). There is no limit on concurrent requests, no cap on IR/response size, and the Go heap is not returned afterwards (RSS stayed at 1.69 GB a minute after the request finished).
- Trigger: `POST /api/v1/validate` with a ~3 KB JSON body (8 schema levels x 6 refs). Each extra level multiplies cost by `m`: n=6 -> 0.7 s / 2.4 MB, n=7 -> 3.8 s / 14.8 MB / 293 MB RSS, n=8 -> 16.3 s / 88.7 MB / 1.69 GB RSS. n=9 or m=10 extrapolates to minutes and many GB, i.e. one unauthenticated request OOM-kills the server; a handful of n=8 requests in parallel do the same. The same spec passed to any MCP tool (`eidos/inspect` etc.) or `eidos generate` hits the same expansion.
- Repro:
  ```
  python3 $W/tools/hostile.py dag 8 6 > dag_8_6.json      # 3054 bytes
  # generator: schemas L0..L7; Li = {type: object, properties: {p0..p5: {$ref: L(i+1)}}}; L7 = {id, v};
  # paths: POST /things (body+201 -> L0), GET/DELETE /things/{id} (200 -> L0)
  curl -s -o /dev/null -w 'http=%{http_code} time=%{time_total}s resp_bytes=%{size_download}\n' \
    -X POST http://127.0.0.1:48731/api/v1/validate -H 'Content-Type: application/json' --data-binary @dag_8_6.json
  # dag 6 6 (2454 B): http=200 time=0.738s  resp_bytes=2465294
  # dag 7 6 (2754 B): http=200 time=3.822s  resp_bytes=14782478   VmHWM 292704 kB
  # dag 8 6 (3054 B): http=200 time=16.253s resp_bytes=88685582   VmRSS 1686708 kB (still 1686708 kB 45 s later)
   # client gives up after 0.5 s; the handler still runs the whole pipeline and logs a 200:
  curl --max-time 0.5 ... --data-binary @dag_7_6.json   -> client: http=000 time=0.50s
  server log: {"msg":"request handled","method":"POST","path":"/api/v1/validate","status":200,"duration":1653436338}
  ```

<a id="api-02"></a>

### API-02 API: `diagnostics` is serialized as `null` (not `[]`) when a spec has no diagnostics
- Severity: low
- Category: bug
- Location: pkg/api/handler.go:79-85 (`ValidateResponse.Diagnostics []DiagnosticJSON`), :203 (`var resp ValidateResponse`), :129 (`json.Marshal(resp)`)
- Evidence: reproduced     Confidence: confirmed
- What: `resp.Diagnostics` is a nil slice until something is appended, so a clean spec returns `"diagnostics":null`. docs/usage.md §`POST /api/v1/validate` documents `diagnostics` as a list of messages. The MCP side knows about this hazard and normalizes with `nonNilDiags` (pkg/mcp/tools.go:1161); the HTTP handler does not, so the response shape differs between "has diagnostics" and "clean".
- Trigger: any spec that yields zero diagnostics; a client doing `for d in resp.diagnostics` / `jq '.diagnostics[]'` fails exactly on valid specs.
- Repro:
  ```
  curl -s -X POST http://127.0.0.1:48731/api/v1/validate -H 'Content-Type: application/json' \
    --data-binary @dag_4_6.json | jq -c '{valid, diagnostics}'
  {"valid":true,"diagnostics":null}
  ```

<a id="api-03"></a>

### API-03 API: 404/405 responses are `text/plain`, and the handler's own JSON 405 branch is dead in production
- Severity: low
- Category: bug
- Location: cmd/eidos/api.go:158-162 (`newAPIHandler`: `mux.HandleFunc("POST /api/v1/validate", ...)`), pkg/api/handler.go:96-105 (method check), pkg/api/handler.go:145-149 (`WriteJSONError` doc: "used for all handler-level errors so clients always receive application/json responses")
- Evidence: reproduced     Confidence: confirmed
- What: The route is registered with a method-qualified `ServeMux` pattern, so wrong-method and unknown-path requests are answered by `net/http` itself with a plain-text body. The `r.Method != http.MethodPost` branch in `NewValidateHandler` (which would emit the JSON `{"error","code"}` shape) can never run behind this mux. The error contract is therefore mixed: 413/400/500 are JSON, 404/405 are text.
- Trigger: `GET /api/v1/validate`, `POST /api/v1/validate/`, `GET /`.
- Repro:
  ```
  $ curl -s -i http://127.0.0.1:48731/api/v1/validate
  HTTP/1.1 405 Method Not Allowed
  Allow: POST
  Content-Type: text/plain; charset=utf-8
  Method Not Allowed
  $ curl -s -i -X POST http://127.0.0.1:48731/api/v1/validate/ -d '{}'
  HTTP/1.1 404 Not Found
  Content-Type: text/plain; charset=utf-8
  404 page not found
  ```

<a id="api-04"></a>

### API-04 API: `detected` counters disagree with `ir_preview` (importable_resources always 0 without a config; 3.1 nullable not counted)
- Severity: low
- Category: bug
- Location: pkg/api/handler.go:602-609 (`buildDetectedSummary`: `ImportableResources` only counts `cfg.ResourceOverrides[].ImportFormat`), pkg/api/handler.go:688-733 (`analyzeSchema`: only `s.Nullable`, no `additionalProperties` descent)
- Evidence: reproduced     Confidence: confirmed
- What: `detected.importable_resources` is derived solely from generator.yaml `import_format` overrides, so a spec whose resources are all inferred importable reports 0 while every `ir_preview.resources[i].importable` is `true`. docs/usage.md describes `detected` as "Counts of ... importable resources" and PROJECT_DESIGN §7.1.2 says the endpoint "Reports importable resources and import formats". The struct comment (handler.go:44-49) claims `detected` and `ir_preview` are consistent. Similarly `nullable_attributes` only counts the 3.0 `nullable: true` keyword, so an OpenAPI 3.1 `type: [string, "null"]` property is not counted, and schemas under `additionalProperties` are never visited.
- Trigger: `test/specs/mycloud.yaml` with no config; any 3.1 spec using type arrays.
- Repro:
  ```
  curl -s -X POST http://127.0.0.1:48731/api/v1/validate -H 'Content-Type: application/yaml' \
    --data-binary @test/specs/mycloud.yaml > mycloud.json
  jq '.detected.importable_resources, (.ir_preview.resources|map(select(.importable==true))|length)' mycloud.json
  0
  7
  # 3.1 spec with components.schemas.Thing.properties.note: {type: [string, "null"]}:
  #   "nullable_attributes":0
  ```

<a id="api-05"></a>

### API-05 API: every outcome that reaches the handler is HTTP 200, including an empty or unparseable body
- Severity: low
- Category: gap
- Location: pkg/api/handler.go:127-141 (`NewValidateHandler` always `WriteHeader(http.StatusOK)` after `ValidateContextWithContentType`), :235-243 ("Failed to parse request body")
- Evidence: reproduced     Confidence: confirmed
- What: A request with no body, or a body that is not JSON/YAML at all, is a client error but is answered `200 OK` with `valid:false`. Only "body too large" (413) and a transport read error (400) get a non-2xx status. Neither docs/usage.md nor PROJECT_DESIGN §7.1.2 documents the status-code contract, so a client cannot distinguish "your spec has errors" from "you sent nothing/garbage" without string-matching `diagnostics[].summary`. The request `Content-Type` is likewise never enforced (it is only a parser hint).
- Trigger: `curl -X POST http://127.0.0.1:48731/api/v1/validate` (no body).
- Repro:
  ```
  $ curl -s -i -X POST http://127.0.0.1:48731/api/v1/validate
  HTTP/1.1 200 OK
  Content-Type: application/json
  {"valid":false,"diagnostics":[{"severity":"error","summary":"Failed to parse request body","detail":"empty request body"}],"detected":{"version":"","paths":0,...}}
  ```

<a id="api-06"></a>

### API-06 MCP `eidos/override-preview` reports applied overrides as "matched: false" (skip: true, resource_name renames)
- Severity: medium
- Category: bug
- Location: pkg/mcp/tools.go:829-847 (`reportOverrides`, the `matched` closure)
- Evidence: reproduced     Confidence: confirmed
- What: The match report re-implements matching against the *post-override* IR instead of using the transformer's matcher (`transformer.ResourceOverrideMatches`, which `pkg/api` uses):
  ```go
  for _, r := range preview.Resources {
      if ro.Operation != "" && strings.EqualFold(strings.ReplaceAll(r.SourceOperation, "_", ""), ...) { return true }
      if ro.Schema != "" && strings.EqualFold(strings.ReplaceAll(r.Name, "_", ""), strings.ReplaceAll(ro.Schema, "_", "")) { return true }
  }
  ```
  After overrides run, a `skip: true` override has removed its resource and a `resource_name:` override has renamed it, so `r.Name` no longer equals `ro.Schema`. Both are reported `matched: false` with the note "no generated resource matched this override; ... set generate_resource ..." — byte-for-byte the same report a typo'd `schema:` gets. The tool exists to make silent no-ops visible (tool description, docs/usage.md §`eidos/override-preview`); it instead labels working overrides as no-ops, and the pipeline's own diagnostics (which correctly warn only for the typo) contradict the report in the same response.
- Trigger: any `resource_overrides` entry keyed by `schema:` that sets `skip: true` or `resource_name:`.
- Repro:
  ```
  # spec: $W/specs/pets.yaml (POST /pets, GET+DELETE /pets/{id} -> resource "pet")
  config: "provider:\n  name: pets\n  version: 0.1.0\nresource_overrides:\n  - schema: pet\n    resource_name: animal\n"
  python3 $W/tools/mcpcall.py $W/calls/b_rename.json
   "resources": [ { "name": "animal", "type_name": "pets_animal", "wired": true, ... } ],      <- override applied
   "overrides": [ { "schema": "pet", "matched": false, "note": "no generated resource matched this override; ..." } ]
  # skip: true  ->  "resources": [], "overrides": [{"schema":"pet","matched":false, ...}]       <- override applied
  # schema: pett (typo) -> identical "matched": false entry (plus the pipeline's own
  #   "resource override did not match any generated resource" warning, absent in the two cases above)
  ```

<a id="api-07"></a>

### API-07 MCP `eidos/override-preview` panics (nil IR preview) when the spec does not convert, replacing every real diagnostic
- Severity: medium
- Category: bug
- Location: pkg/mcp/tools.go:621 (`reportOverrides(configYAML, resp.IRPreview)`), pkg/mcp/tools.go:830 (`for _, r := range preview.Resources` with `preview == nil`)
- Evidence: reproduced     Confidence: confirmed
- What: `HandleOverridePreview` guards `resp.IRPreview != nil` for the resource summary (line 618) but passes it unguarded to `reportOverrides`, whose `matched` closure dereferences it for every `resource_overrides` entry. `api.validateContext` leaves `IRPreview` nil whenever conversion fails (unknown/unsupported `openapi` version, missing version key, ...). `recoverHandler` turns the panic into a result, but it *replaces* `out`, so the caller loses the actual cause ("Unsupported OpenAPI version ...") and sees only a Go runtime error.
- Trigger: `eidos/override-preview` with a spec whose version is unsupported/missing plus a valid config containing at least one `resource_overrides` entry.
- Repro:
  ```
  {"name":"eidos/override-preview","arguments":{
    "spec":"openapi: 4.0.0\ninfo: {title: X, version: '1'}\npaths: {}\n",
    "config":"provider:\n  name: pets\n  version: 0.1.0\nresource_overrides:\n  - schema: pet\n    skip: true\n"}}
  -> {"valid": false, "diagnostics": [{"severity": "error",
       "summary": "panic in eidos/override-preview handler: runtime error: invalid memory address or nil pointer dereference"}],
      "resources": [], "overrides": []}
  stderr: panic ... pkg/mcp.reportOverrides.func1(...) tools.go:830 / reportOverrides tools.go:841 / HandleOverridePreview tools.go:621
  # same spec without resource_overrides correctly returns "Unsupported OpenAPI version" + "Failed to convert OpenAPI document".
  ```

<a id="api-08"></a>

### API-08 MCP tools never set `isError`; every tool-level failure is returned as a successful call
- Severity: low
- Category: gap
- Location: pkg/mcp/tools.go:1226-1234 (`marshalToolResult`), pkg/mcp/tool.go:514-542 (`resultFromError`), pkg/mcp/tools.go:1250-1261 (`recoverHandler`)
- Evidence: reproduced     Confidence: confirmed
- What: No code path in `pkg/mcp` sets `CallToolResult.IsError`. A missing spec file, an unreadable config, a failed write, a failed `verify`, and even a recovered handler panic all come back with `isError` unset and the failure only in-band (`valid:false` + a diagnostic). The only `isError: true` a client ever sees is the SDK's own input-schema rejection. MCP hosts and LLM clients use `isError` to decide whether a call failed; here a panicked call is indistinguishable at the protocol level from a clean one.
- Trigger: any failing tool call.
- Repro:
  ```
  {"name":"eidos/inspect","arguments":{"spec":"/nonexistent/spec.yaml"}}
  -> isError=None  {"valid": false, "diagnostics": [{"severity":"error","summary":"failed to read spec file \"/nonexistent/spec.yaml\": open /nonexistent/spec.yaml: no such file or directory"}], ...}
  # the override-preview panic above: isError=None as well.
  # only the SDK's argument validation sets it:  eidos/lookup with spec as an object -> isError=True
  ```

<a id="api-09"></a>

### API-09 MCP `eidos/lookup` and `eidos/suggest-resources` reject a spec passed as an object; the other five tools accept it
- Severity: low
- Category: bug
- Location: pkg/mcp/lookup.go:23-27 and :73 (`Spec string`, `{Type: "string"}`), pkg/mcp/suggest.go:23-26 and :60; contrast pkg/mcp/tools.go:40-48 (`specInputSchema`, comment "M-83")
- Evidence: reproduced     Confidence: confirmed
- What: `specInputSchema()` was introduced because "LLM clients commonly pass the spec as a decoded JSON object ... Without the object branch, the MCP SDK's input validation rejects the call with 'has type object, want string'". The two newer tools declare `Spec string` and a string-only schema, so they still fail exactly that way. (`normalizeSpecSource` already handles `map[string]any`; only the arg type/schema block it.)
- Trigger: call `eidos/lookup` or `eidos/suggest-resources` with `spec` as a JSON object.
- Repro:
  ```
  {"name":"eidos/lookup","arguments":{"spec":{"openapi":"3.0.3","info":{"title":"x","version":"1"},"paths":{}},"operation_id":"x"}}
  -> isError=True  validating "arguments": validating root: validating /properties/spec: type: map[info:map[title:x version:1] openapi:3.0.3 paths:map[]] has type "object", want "string"
  # identical arguments.spec to eidos/inspect -> {"valid": true, ...}
  ```

<a id="api-10"></a>

### API-10 MCP `eidos/generate`: a write refused for "would overwrite" still leaves generated files behind (incl. a GitHub Actions workflow)
- Severity: high
- Category: bug
- Location: pkg/mcp/tools.go:398-402 (`writeProvider` error path), root cause pkg/generator/harness.go:135-151 (existence is checked per file inside the write loop, not before the first write)
- Evidence: reproduced     Confidence: confirmed
- What: The tool's `force` parameter is documented as "Without force, a write that would overwrite an existing file fails with a diagnostic" and the code comment (tools.go:204-209) says a write "never silently clobbers a hand-edited provider directory". The refusal is real, but it is raised mid-loop: entries are written in lexicographic order and the check `refusing to overwrite existing file %q` only fires when the loop reaches the first pre-existing path. Everything that sorts earlier is already on disk. For the default file set that is `.github/workflows/release.yml`, `.goreleaser.yml` and `GNUmakefile` (dot-files and upper-case sort before `README.md`/`go.mod`/`main.go`). The tool result reports only the error (`file_count: 0`, `files: []`), so the caller is told nothing was generated. AGENTS.md describes the harness as "all-or-nothing". Because `output` is an arbitrary caller-chosen path (absolute, or relative with `..` — resolved against the server's cwd, no root confinement), an LLM/prompt-injected call pointing `output` at any existing repo that has a `README.md` plants a release workflow + Makefile there while reporting failure. The CLI (`eidos generate --output`) shows the identical partial write.
- Trigger: `eidos/generate` (no `force`, no `dry_run`) with `output` = a directory that already contains any file the generator emits other than the first three in sort order (e.g. `README.md`, `go.mod`, `main.go`).
- Repro:
  ```
  mkdir -p victim cwd/deep/er; echo "my readme" > victim/README.md; echo "package main" > victim/main.go
  python3 $W/tools/mcpcall.py --cwd $W/cwd/deep/er $W/calls/w_noforce.json
  #   {"name":"eidos/generate","arguments":{"spec":"<specs/pets.yaml>","output":"../../../victim"}}
  -> "severity": "error", "summary": "Provider generation failed",
     "detail": "write generated files: refusing to overwrite existing file \"README.md\" (use --force to override)"
     "files": [], "file_count": 0
  $ find victim -type f | sort
  victim/.github/workflows/release.yml      <- created by the "refused" call
  victim/.goreleaser.yml                    <- created
  victim/GNUmakefile                        <- created
  victim/README.md                          (untouched)
  victim/main.go                            (untouched)
  # CLI: mkdir v2; echo x > v2/README.md; eidos generate --spec specs/pets.yaml --output v2  -> same error, same 3 files written
  ```
- Also observed as: [CLI-02](surface-cli.md#cli-02), [PRV-13](gen-provider.md#prv-13).

<a id="api-11"></a>

### API-11 MCP `eidos/generate` dry_run recursively lists any directory on the host (unbounded `stale_files`), and one unreadable subdirectory discards the whole analysis
- Severity: medium
- Category: security
- Location: pkg/mcp/tools.go:371-396 (dry-run branch), pkg/mcp/tools.go:1064-1122 (`staleFilesInOutput`)
- Evidence: reproduced     Confidence: confirmed
- What: `dry_run` is described as "Collect and return the planned file list without writing", but when `output` is set it also `filepath.WalkDir`s the whole `output` tree and returns every non-dot entry that the plan would not produce as `stale_files`. `output` is not confined to any root and nothing caps depth, entry count or response size, so the "plan only" mode is a recursive directory-listing primitive over the server user's filesystem, and the response is emitted twice per call (text content + `structuredContent`). Separately, any `WalkDir` error aborts the walk and the partial list is thrown away (`sErr != nil` -> warning, `stale_files: []`), so a single unreadable subdirectory silently yields "nothing stale". The comment says "regular files" but symlinks and other non-directories are listed too (`d.IsDir()` is the only filter; 30,375 entries vs 25,502 regular files below).
- Trigger: `eidos/generate` with `dry_run: true` and `output` set to any large or sensitive directory (`/usr/share`, `$HOME`, a monorepo root).
- Repro:
  ```
  {"name":"eidos/generate","arguments":{"spec":"<specs/pets.yaml>","dry_run":true,"output":"/usr/share"}}
  -> [0.96s] len(text)=1003167   valid=True file_count=36 output_dir=/usr/share stale_files=30375
     sample: ['ModemManager/connection.available.d/99-log-event', 'ModemManager/fcc-unlock.available.d/03f0:4e1d', ...]
  {"name":"eidos/generate","arguments":{"spec":"<specs/pets.yaml>","dry_run":true,"output":"/etc"}}
  -> stale_files=0, diagnostics: "Could not scan output directory for stale files :: open /etc/credstore: permission denied"
  ```

<a id="api-12"></a>

### API-12 MCP: supplying `config` silently nulls every YAML alias in the spec, so MCP output diverges from the CLI for the same spec + config
- Severity: high
- Category: silent-drop
- Location: pkg/mcp/tools.go:855-865 (`mergeConfigIntoSpec`), pkg/mcp/tools.go:916-935 (`nodeToAny`: `default: return nil` — no `yaml.AliasNode` case); callers: `HandleInspect` :155, `HandleGenerate` :318, `HandleValidateSchemas` :509, `HandleOverridePreview` :605, pkg/mcp/suggest.go:108
- Evidence: reproduced     Confidence: confirmed
- What: To pass a generator.yaml to `pkg/api`, every config-taking MCP tool decodes the whole spec with yaml.v3 into a `map[string]any`, adds a `config` key and re-serializes it as JSON. `nodeToAny` handles Mapping/Sequence/Scalar nodes only; a `yaml.AliasNode` (`*anchor`) falls into `default` and becomes `nil`. The spec handed to the parser therefore has `null` wherever the author used an alias. The in-house parser (used directly when no config is given, and by `eidos generate --config`) resolves aliases correctly, so the same spec gives different IR depending on whether `config` is set and on which entry point is used — contradicting the claim (tools.go:324-331, PROJECT_DESIGN §7.1.3) that MCP generate "emits the same complete provider as the CLI". The only signal is a generic `warning: response has unexpected type: expected a mapping or sequence, got *parser.ScalarNode`; `valid` stays `true` and the provider is written. As a side effect of the same round-trip, every diagnostic `source_location` becomes `line 1, column N` of the re-serialized JSON, attributed to the user's real file name when the spec was passed by path.
- Trigger: any YAML spec that uses anchors/aliases (shared responses, parameters, schemas) + a non-empty `config` argument on `eidos/inspect`, `eidos/generate`, `eidos/validate-schemas`, `eidos/override-preview` or `eidos/suggest-resources`.
- Repro:
  ```
  # $W/specs/alias.yaml (excerpt)
  x-common:
    petResp: &petResp
      description: ok
      content: {application/json: {schema: {$ref: '#/components/schemas/PetOut'}}}   # PetOut adds created_at, status
  paths:
    /pets:      {post: {operationId: createPet, requestBody: {...Pet...}, responses: {"201": *petResp}}}
    /pets/{id}: {get: {operationId: getPet, responses: {"200": *petResp}}, delete: {...}}
  # $W/specs/min-config.yaml:  provider: {name: pets, version: 0.1.0}

  MCP: {"name":"eidos/generate","arguments":{"spec":"$W/specs/alias.yaml","config":"$W/specs/min-config.yaml","output":"$W/out/alias_mcp"}}
    valid=True file_count=27
    warning | response has unexpected type | expected a mapping or sequence, got *parser.ScalarNode | {file: '.../specs/alias.yaml', line: 1, column: 463}
    warning | response has unexpected type | ... | {line: 1, column: 614}
  CLI: eidos generate --spec specs/alias.yaml --config specs/min-config.yaml --output out/alias_cli      (no such warnings)

  $ diff <(grep 'tfsdk:"' out/alias_mcp/internal/provider/resource_pet.go) <(grep 'tfsdk:"' out/alias_cli/internal/provider/resource_pet.go)
  < Alpha, Id, Name, Zeta                                   (MCP: response-only attributes gone)
  > Alpha, CreatedAt `tfsdk:"created_at"`, Id, Name, Status `tfsdk:"status"`, Zeta
  # eidos/inspect with the same spec and NO config: no warnings (aliases resolved); adding config: the warnings appear.
  ```

<a id="api-13"></a>

### API-13 MCP `eidos/suggest-resources`: "ready-to-paste" `override_yaml` is built by raw string concatenation — unusable for specs without operationIds and injectable via operationId
- Severity: medium
- Category: bug
- Location: pkg/mcp/suggest.go:328-346 (`buildOverrideYAML`), pkg/mcp/suggest.go:179-219 (`buildSuggestion` uses `g.Create.OperationID` / `g.Read.OperationID` unconditionally)
- Evidence: reproduced     Confidence: confirmed
- What: `buildOverrideYAML` writes `operation: <createID>`, `read_operation: <readID>` etc. with `strings.Builder` and no YAML quoting/escaping, and never checks the IDs are non-empty.
  1. Specs whose operations have no `operationId` (common) yield `operation: ` and `read_operation: ` (YAML null). Pasting that entry makes the config fail to load (`resource_overrides[0]: either schema or operation is required`). The suggestion is still emitted with `completeness: "create+read"` and no diagnostic saying it cannot be expressed.
  2. operationId is spec-controlled text. An ID containing `: `, `#`, or a newline changes the structure of the emitted YAML: a hostile spec can make the suggested snippet carry extra keys/entries (e.g. `skip: true` on another operation), or simply be invalid (`read_operation: get: ship`). The tool description promises "ready-to-paste resource_overrides entries" and the consumer is an LLM that will paste it.
- Trigger: `eidos/suggest-resources` on (1) any spec with a POST collection + GET instance and no operationIds, (2) a spec whose operationId contains YAML metacharacters.
- Repro:
  ```
  # (1) $W/specs/ships_noid.yaml: POST /ships, GET /ships/{id}, no operationId anywhere
  -> suggestions[0]: {"resource_name":"ship","create_operation":"","read_operation":"","completeness":"create+read", ...}
     override_yaml:
       resource_overrides:
         - operation: 
           generate_resource: true
           resource_name: ship
           read_operation: 
  $ eidos generate --spec specs/ships_noid.yaml --config <that yaml + provider block> --dry-run
  failed to load config: resource_overrides[0]: either schema or operation is required
  resource_overrides[0]: generate_resource: true requires an operation (or create_operation) to build the resource from

  # (2) $W/specs/ships_inj.yaml: operationId: "createShip\n    skip: true\n  - operation: other #", GET operationId: "get: ship"
  -> override_yaml:
       resource_overrides:
         - operation: createShip
           skip: true                 <- injected key
         - operation: other #         <- injected entry; the real fields land on it
           generate_resource: true
           resource_name: ship
           read_operation: get: ship  <- invalid YAML
           delete_operation: removeCargo
  ```
  (Same run also shows the near-miss-delete heuristic proposing `DELETE /ships/{id}/cargo` (`removeCargo`) as the *ship's* `delete_operation`, with `reason: "... (delete via action)"` while `delete_via_action` is `false`: `isNearMissDelete` accepts any direct sub-path operation whose operationId starts with a delete verb, regardless of what it deletes — pkg/mcp/suggest.go:263-280.)

<a id="api-14"></a>

### API-14 MCP `eidos/suggest-resources` returns every parser/transformer diagnostic twice
- Severity: low
- Category: bug
- Location: pkg/mcp/suggest.go:114-115 (`resp := validateSpecContext(...)`; `result.Diagnostics = append(..., resp.Diagnostics...)`), :140-153 (`parseNormalizedSpec` again + `apiDiags(parseDiags)` + `apiDiags(opDiags)`)
- Evidence: reproduced     Confidence: confirmed
- What: The handler runs the full validate pipeline (which already includes parser, validation and transformer diagnostics) and then parses the spec a second time and appends the parse diagnostics and the `OperationsFromSpec`/CRUD-inference diagnostics again. Every such diagnostic appears twice (and an error is counted twice toward `valid`). The spec is also parsed and transformed twice per call.
- Trigger: any spec that produces at least one parser diagnostic.
- Repro:
  ```
  # spec with `info: {title: Ships, version: 1.0.0, bogusField: 1}`
  eidos/suggest-resources -> x2 ('info', 'Unsupported keyword', 'info object does not support "bogusField".')
  eidos/inspect           -> x1 (same diagnostic)
  ```

<a id="api-15"></a>

### API-15 Starter-config generation has drifted across the three entry points the docs say "never diverge" (CLI vs MCP vs API `suggested_config`)
- Severity: medium
- Category: maintainability
- Location: pkg/mcp/tool.go:192-201 (`HandleGenerateConfig` calls `generator.GenerateConfig` directly), pkg/api/handler.go:4598-4634 (`generateStarterConfig`, CLI path: adds `use_put_as_create`, `sign_release`), pkg/api/handler.go:4657-4688 (`buildSuggestedConfig`, API path: hand-built provider/auth/pagination stub), docs/PROJECT_DESIGN.md:1195 and :1296-1304
- Evidence: reproduced     Confidence: confirmed
- What: PROJECT_DESIGN states the CLI `generate-config`, the MCP `eidos/generate-config` tool and the `/api/v1/validate` `suggested_config` "build the config from the IR via `generator.GenerateConfig` ... (the CLI and MCP tool both call it through `pkg/api`), so behavior never diverges". In the code: the CLI goes through `api.GenerateStarterConfigWithName`, which post-processes the config (`cfg.UsePutAsCreate`, `cfg.SignRelease`, and the CLI adds a `spec:` block and defaults the provider name to the `--provider-name` default `generated`); the MCP tool bypasses `pkg/api` and calls `generator.GenerateConfig` itself, so it omits those keys and names the provider from `info.title`; the API does not call `generator.GenerateConfig` at all — `buildSuggestedConfig` emits only `provider.{name,version,description}` plus guessed `auth`/`pagination`, with no overrides. docs/usage.md describes `suggested_config` as "A starter `generator.yaml` derived from the spec".
- Trigger: generate a starter config for the same spec through each entry point.
- Repro:
  ```
  # same spec ($W/specs/pets.yaml, info.title "Pets")
  MCP  eidos/generate-config            -> 581 bytes: provider.name: pets, resource_overrides, datasource_overrides, list_resource_overrides, global_timeouts, ...
  CLI  eidos generate-config --spec ... -> same body but:
       <     name: pets                         >     name: generated
       <     display_name: terraform-provider-pets   >     display_name: terraform-provider-generated
                                                 > use_put_as_create: true
                                                 > sign_release: true
                                                 > spec: {path: .../specs/pets.yaml, format: openapi3}
  API  .suggested_config                -> "provider:\n    name: pets\n    version: 0.1.0\n"        (nothing else)
  ```
- Also observed as: [CLI-16](surface-cli.md#cli-16), [GTD-25](gen-testsdocs.md#gtd-25).

<a id="api-16"></a>

### API-16 MCP `eidos/generate-config`: `skip_operations` / `include_operations` do not filter the generated config; they leave overrides for the filtered operations behind
- Severity: medium
- Category: bug
- Location: pkg/mcp/tool.go:193-201 (config generated from the unfiltered IR, then `applyOperationFilters`), pkg/mcp/tool.go:405-419 (`applyOperationFilters` only appends the two lists)
- Evidence: reproduced     Confidence: confirmed
- What: The tool schema/docs say `skip_operations` are "Operation IDs or name patterns to omit from generated resources and data sources" and `include_operations` "must be present for a resource or data source to be generated". The handler builds the starter config from the full, unfiltered IR and then merely copies the two lists into `cfg.SkipOperations`/`cfg.IncludeOperations`. The returned config therefore still contains `resource_overrides` / `datasource_overrides` / `list_resource_overrides` entries for operations it simultaneously tells the generator to skip. Feeding the tool's own output to `eidos generate` produces "resource override did not match any generated resource" warnings and, for a skipped list operation, a phantom list resource created from the leftover `list_resource_overrides` entry (operation filtered out, override still declares it).
- Trigger: `eidos/generate-config` with any non-empty `skip_operations` or `include_operations`.
- Repro:
  ```
  {"name":"eidos/generate-config","arguments":{"spec":"<specs/pets.yaml>","skip_operations":["listPets"],"include_operations":["nope*"]}}
  -> config still has: resource_overrides: [{operation: createPet,...}], datasource_overrides: [{operation: listPets,...}],
     list_resource_overrides: [{resource: "", operation: listPets}], plus skip_operations: [listPets], include_operations: [nope*]
  $ eidos generate --spec specs/pets.yaml --config <that config> --dry-run
  info: Operations excluded by generator.yaml filters: ... dropped 4 operation(s) ...
  warning: resource override did not match any generated resource: resource_overrides entry operation=createPet matched no resource; it is ignored...
  warning: list resource "list_pets" cannot be registered; terraform query will not expose it ...
    Resources: 0   Data sources: 0   List resources: 1      <- phantom list resource for the skipped listPets
  ```

<a id="api-17"></a>

### API-17 Docs: the documented `POST /api/v1/validate` example request is rejected (`valid:false`) by the server
- Severity: low
- Category: docs
- Location: docs/usage.md:181-212 (example request body, `"config": "provider:\n  name: mycloud\n"`); pkg/api/handler.go:281-288 (`config.LoadBytes` error -> "Invalid generator.yaml config")
- Evidence: reproduced     Confidence: confirmed
- What: The only example request in the API reference embeds a config that omits `provider.version`, which `config.LoadBytes` requires. Posting the documented body verbatim returns an error diagnostic and `valid:false`, so the first thing a reader tries fails.
- Trigger: copy the example from docs/usage.md §`POST /api/v1/validate`.
- Repro:
  ```
  curl -s -X POST http://127.0.0.1:48732/api/v1/validate -H 'Content-Type: application/json' --data-binary @docs_example.json | jq -c '{valid, diagnostics}'
  {"valid":false,"diagnostics":[{"severity":"error","summary":"Invalid generator.yaml config","detail":"provider.version is required"}]}
  ```
- Duplicate of: [DCS-06](docs.md#dcs-06) — same root cause; kept here for its additional evidence, not counted separately.

<a id="api-18"></a>

### API-18 MCP: `spec` / `config` pointing at an unbounded file (`/dev/zero`) crashes the server with a fatal out-of-memory
- Severity: medium
- Category: security
- Location: pkg/mcp/tool.go:314 (`loadSpecRef`) and :347 (size check only after the load), pkg/mcp/tool.go:397 (`loadConfigRef`); root cause pkg/specsource/specsource.go:236-245 (`readSpecFile`: `os.ReadFile` then `len(data) > maxBytes`) and :249-255 (`readConfigFile`: no cap at all)
- Evidence: reproduced     Confidence: confirmed
- What: Every MCP tool treats a string `spec` (and `config`) that starts with `/`, `./`, `../`, `~/` or `file://`, or names an existing file, as a path and reads it with `os.ReadFile` before any size check. The 10 MiB `maxSpecSize`/`DefaultMaxBytes` limits are applied to the already-read buffer; `readConfigFile` has no limit. A path to a device or other endless/huge file therefore grows the heap until the Go runtime aborts with `fatal error: out of memory` — a process-level crash that `recoverHandler` cannot intercept, killing the stdio server (and, without an rlimit, pressuring the whole host first). A FIFO path blocks the call forever instead. The tool argument is model-supplied, i.e. untrusted.
- Trigger: any `eidos/*` tool with `"spec": "/dev/zero"` or `"config": "/dev/zero"`.
- Repro:
  ```
  # run under a 2 GB address-space limit so the test machine survives
  echo '{"name":"eidos/inspect","arguments":{"spec":"/dev/zero"}}' > z_spec.json
  { printf '%s\n' '<initialize>' '<notifications/initialized>'; printf '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":%s}\n' "$(cat z_spec.json)"; sleep 8; } \
    | prlimit --as=2000000000 eidos mcp
  {"jsonrpc":"2.0","id":1,"result":{...initialize ok...}}
  runtime: out of memory: cannot allocate 192937984-byte block (523698176 in use)
  fatal error: out of memory
  goroutine 18 [running]: ... runtime.mallocgc(0xb796000, ...)           <- server process exits (status 2), no tools/call response
  # identical crash with {"spec":"<inline valid spec>","config":"/dev/zero"} (578158592 in use)
  ```
- Duplicate of: [CLI-08](surface-cli.md#cli-08) — same root cause; kept here for its additional evidence, not counted separately.

<a id="api-19"></a>

### API-19 Actions with a non-JSON, non-form request body (XML, octet-stream, ...) are wired to send JSON: the IR never carries the media type for non-resource constructs
- Severity: high
- Category: bug
- Location: pkg/api/handler.go:3250-3279 (`operationMapping`: sets `BodySchema` marker but never `MediaType`), :3961-3984 (`actionFromOperation`: `InvokeMapping: operationMapping(...)`), :4096-4105 (`ephemeralFromOperation`), contrast :2149/:2152/:2169/:2174 (resource mappings do `x.MediaType = mediaTypeOf(...)`); consumer gate pkg/generator/action_crud.go:173 (`transformer.RequestBodyKind(op.MediaType) != "json"`) and pkg/generator/ephemeral_crud.go:306
- Evidence: reproduced     Confidence: confirmed
- What: The generator decides whether an action/ephemeral body can be wired by checking the mapping's `MediaType`. Only managed-resource CRUD mappings get `MediaType` assigned in `pkg/api`; `operationMapping`, which builds the mapping for inferred actions, ephemerals, data sources and lists, leaves it empty, and empty is treated as JSON. So the generator's non-JSON gate is dead for every inferred action: an operation whose only request body is `application/xml` (or `application/octet-stream`, `text/plain`, ...) is generated as a *wired* Invoke that does `json.Marshal(body)` and `Content-Type: application/json`. This is a wrong HTTP call in generated code and violates the "generated bodies must be honest" hard rule. For `application/octet-stream` the pipeline additionally emits the warning "...other media types leave the operation honestly scaffolded (not wired to a remote API endpoint)", which is false; for `application/xml` there is no diagnostic at all. (Form-encoded bodies escape only because `v2FormDataParams` populates `FormDataParams`, which trips a different gate.)
- Trigger: any POST classified as an action whose requestBody content is not JSON/form, e.g. `application/xml`.
- Repro:
  ```
  # $W/specs/mediatype.yaml
  /servers/{id}/import:
    post:
      operationId: importServer
      parameters: [{name: id, in: path, required: true, schema: {type: string}}]
      requestBody: {content: {application/xml: {schema: {type: object, properties: {payload: {type: string}}}}}}
      responses: {"200": {description: ok}}
  $ eidos generate --spec specs/mediatype.yaml --output out/media        (no warning/error for importServer)
  $ grep -c 'is not wired to a remote API endpoint' out/media/internal/provider/action_import_server.go
  0
  $ grep -n 'json.Marshal(body)\|Content-Type' out/media/internal/provider/action_import_server.go
  payload, err := json.Marshal(body)
  httpReq.Header.Set("Content-Type", "application/json")
  # API ir_preview: {"name":"import_server","mt":null,"body":true}   <- invoke_mapping.media_type absent
  # same with application/octet-stream ($W/specs/wired.yaml, uploadBlob): wired JSON POST + warning claiming it is scaffolded
  ```

<a id="api-20"></a>

### API-20 Generation is nondeterministic when an override references a duplicated operationId (`resolveOperationByID` ranges over Go maps); duplicate operationIds are not diagnosed
- Severity: medium
- Category: nondeterminism
- Location: pkg/api/handler.go:2334-2347 (`resolveOperationByID`), callers :1275 (`overrideOperationDoubleClaimed`), :2386-2397 (`applyResourceCreationOverride`)
- Evidence: reproduced     Confidence: confirmed
- What:
  ```go
  for path, ops := range pathOps {
      for method, op := range ops {
          if op.OperationID == operationID { cp := op; return path, string(method), &cp }
  ```
  Both loops range over maps, so when two operations share an operationId the one returned differs from run to run. Nothing in the parser/validator/IR assembly reports duplicate operationIds (OpenAPI requires them to be unique), so the spec is accepted and a `resource_overrides` entry (`operation:`, `create_operation`, `read_operation`, `update_operation`, `delete_operation`) or an action/ephemeral/list/function override naming that id binds to a random operation. `eidos generate` exits 0 with different file sets and different wired endpoints for identical inputs — a direct violation of the "generation must stay deterministic" hard rule. (pkg/mcp/lookup.go:148 solves the same lookup deterministically with sorted keys; this copy was not.)
- Trigger: a spec with a repeated operationId + a generator.yaml override that references it.
- Repro:
  ```
  # $W/specs/dupop2.yaml: GET /alpha/{id} (operationId: thing), POST /beta/run (operationId: thing),
  #                        GET+DELETE /widgets/{id} (readWidget/deleteWidget)
  # $W/specs/dupop2-config.yaml:
  resource_overrides:
    - {operation: thing, generate_resource: true, resource_name: widget, read_operation: readWidget, delete_operation: deleteWidget}
  $ for i in $(seq 12); do eidos generate --spec specs/dupop2.yaml --config specs/dupop2-config.yaml --output out/dup_$i; done   # all exit 0
  11 runs: 33 files, internal/provider/action_thing.go,       resource_widget.go create reqPath := "/alpha/{id}"   (Create wired to the GET)
   1 run : 34 files, internal/provider/data_source_thing.go,  resource_widget.go create reqPath := "/beta/run"
  # API, 12 identical POSTs of a 3-way duplicate: create path /alpha/run x6, /beta/run x2, /gamma/run x4
  ```

<a id="api-21"></a>

### API-21 MCP `eidos/inspect` reports `wired: true` for constructs the generator emits as "not wired" scaffolds
- Severity: medium
- Category: bug
- Location: pkg/mcp/tools.go:671 (`summarizeResources`), :681, :690, :699, :708, :717 (`summarize*`: `Wired` = "mapping path is non-empty", functions: `SourceOperation != ""`)
- Evidence: reproduced     Confidence: confirmed
- What: The tool description promises "wired-vs-scaffolded status" so a caller can "decide what is provisionable before generating". `Wired` is computed from whether the IR mapping has a path template (for functions: whether a source operation exists), not from the generator's wiring decisions (`planActionWiring`, `planEphemeralWiring`, `planListWiring`, path-substitution resolution, ...). Inferred constructs always have a path, so everything except an incomplete resource is reported `wired: true`. Provider-defined functions are *never* wired (docs/usage.md "Current limitations": "provider-defined functions emit clear runtime diagnostics ... but they are not wired"), yet every inferred function is reported `wired: true`. In the repro the same response that says the ephemeral is `wired: true` also carries the pipeline warning that it "is not wired to a remote API endpoint".
- Trigger: `eidos/inspect` on any spec with a function-classified GET, or an ephemeral/action/list the generator cannot wire.
- Repro:
  ```
  # $W/specs/wired.yaml: GET /search (searchThings -> function), POST /auth/token with a 204 and no body (issueToken -> ephemeral)
  eidos/inspect ->
    "ephemeral_resources": [{"name": "issue_token", "type_name": "wired_issue_token", "wired": true}],
    "functions":           [{"name": "search_things", "type_name": "search_things", "wired": true}],
    "diagnostics": [..., {"severity":"warning","summary":"Ephemeral resource \"wired_issue_token\" is not wired to a remote API endpoint"}]
  eidos/generate (output=out/wired), then:
  $ grep -l "is not wired to a remote API endpoint" -r out/wired/internal/provider
  internal/provider/ephemeral_issue_token.go
  internal/provider/function_search_things.go
  ```

<a id="api-22"></a>

### API-22 Quadratic CRUD re-inference: a 378 KB spec takes 25 s, a 757 KB spec 86 s (response then undeliverable); the handler cannot be cancelled and blocks graceful shutdown
- Severity: high
- Category: security
- Location: pkg/api/handler.go:3013-3039 (`groupEmitsFullCRUDResource` re-runs `transformer.InferResourceCRUD(pathOps, false)` over the whole spec), called per operation from `methodKind` :3875/:3881/:3890 via `classifyOperation` in `addPathOperations` :1994; no cancellation: pkg/api/handler.go:303-311 (last `checkCtx` precedes `buildIRPreview`); cmd/eidos/api.go:99-107, :129-135 (WriteTimeout 30 s, shutdown grace 10 s)
- Evidence: reproduced     Confidence: confirmed
- What: For every POST/PUT/PATCH/DELETE that is not consumed by a complete CRUD group, `classifyOperation` calls `groupEmitsFullCRUDResource`, which runs full CRUD inference over *all* paths again just to answer "is this one operation in a complete group?". Cost is O(operations x spec size). Because the pipeline ignores the request context once `buildIRPreview` starts, three things follow on the HTTP API: (1) a sub-megabyte body pins a core for minutes; (2) once the handler exceeds `WriteTimeout` (30 s) the response can no longer be written, so the work is pure waste, yet the access log records `status: 200`; (3) the handler keeps running after the client disconnects, and SIGTERM cannot stop it — `server.Shutdown` waits the 10 s grace period and the process exits with `api server graceful shutdown failed: context deadline exceeded`. There is no concurrency cap, so a few such requests occupy every core. The same cost applies to `eidos generate` and every MCP tool for large legitimate specs with many incomplete CRUD groups.
- Trigger: a spec with N collection POSTs each paired with an instance PUT+PATCH but no GET/DELETE (incomplete groups). N=500 is 378 KB; the 10 MiB body limit admits N ~ 13,000.
- Repro:
  ```
  python3 $W/tools/hostile.py partial 500  > partial_500.json     # 378146 bytes
  python3 $W/tools/hostile.py partial 1000 > partial_1000.json    # 756646 bytes
  # generator: for i in 0..N-1:  POST /r{i} (create{i}, JSON body);  PUT+PATCH /r{i}/{id} (put{i}, patch{i})
  curl ... --max-time 120 --data-binary @partial_500.json   -> http=200 time=25.42s resp_bytes=1198994
  curl ... --max-time 120 --data-binary @partial_1000.json  -> http=000 time=85.28s resp_bytes=0
  server log:
    ERROR api: failed to write response body error="write tcp 127.0.0.1:48733->127.0.0.1:40500: i/o timeout"
    {"msg":"request handled","method":"POST","path":"/api/v1/validate","status":200,"duration":85651521702}
  # partial 2000 (1.5 MB): client killed after 120 s; with no client connected the server still showed 27-60 % CPU;
  # kill -TERM <pid> -> process lingered 10 s, then: "api server graceful shutdown failed: context deadline exceeded"
  ```

<a id="api-23"></a>

### API-23 MCP `spec` URL: the SSRF guard does not block `0.0.0.0` / `[::]` (and CGNAT, 192.0.0.0/24, NAT64), so a caller-chosen URL reaches loopback services
- Severity: medium
- Category: security
- Location: pkg/mcp/specsource.go:39-52 (`loadSpecRef` -> `specsource.LoadSpec` with the caller's string), root cause pkg/specsource/specsource.go:285-287 (`isPrivateOrLocalIP`: `IsPrivate || IsLoopback || IsLinkLocalUnicast || IsLinkLocalMulticast` — no `IsUnspecified`), used by pkg/specsource/fetch.go `guardHost`
- Evidence: reproduced     Confidence: confirmed
- What: Every MCP tool accepts an `http(s)://` `spec` and the docs/tool descriptions promise "an SSRF guard rejects private/loopback/link-local hosts". The unspecified address is not in the deny set; on Linux and macOS connecting to `0.0.0.0:<port>` / `[::]:<port>` connects to the local host, so the guard is bypassed for exactly the loopback case it exists to stop. Carrier-grade NAT (100.64.0.0/10), 192.0.0.0/24 and the NAT64 prefix (64:ff9b::/96 embedding a private IPv4) are likewise dialed. With the default https-only setting the result is a loopback port/TLS oracle (distinct error texts for closed, open-non-TLS and TLS ports, echoed to the model) and full read access to any loopback HTTPS service whose certificate verifies; with the documented `EIDOS_SPEC_ALLOW_HTTP=1` opt-in (which is about scheme, not about private hosts) any loopback HTTP service is readable. The CLI `--spec` path shares the guard.
- Trigger: `spec: "https://0.0.0.0:<port>/..."` on any `eidos/*` tool.
- Repro:
  ```
  # a listener bound to 127.0.0.1 only:  (cd www && python3 -m http.server 48741 --bind 127.0.0.1)   serving internal-spec.yaml
  EIDOS_SPEC_ALLOW_HTTP=1 eidos mcp, tools/call eidos/lookup {"operation_id":"createPet","spec": ...}
   spec=http://127.0.0.1:48741/internal-spec.yaml -> "spec URL host \"127.0.0.1\" is a private/local IP 127.0.0.1, which is blocked (SSRF guard)"
   spec=http://0.0.0.0:48741/internal-spec.yaml   -> {"valid": true, "operation": {"operation_id": "createPet", "path": "/pets", "method": "POST", ...}}   <- fetched from loopback
  default settings (https only):
   spec=https://0.0.0.0:48741/internal-spec.yaml  -> "failed to fetch spec URL: ... tls: first record does not look like a TLS handshake"   (port open)
   spec=https://0.0.0.0:48742/closed              -> "failed to fetch spec URL: ... dial tcp 0.0.0.0:48742: connect: connection refused"   (port closed)
   spec=https://100.64.0.1:1/x.yaml, https://192.0.0.1:1/x -> dial attempted (hangs until timeout); https://[64:ff9b::7f00:1]:1/x -> "dial tcp ...: network is unreachable"
  ```
- Duplicate of: [CLI-03](surface-cli.md#cli-03) — same root cause; kept here for its additional evidence, not counted separately.

<a id="api-24"></a>

### API-24 MCP tool calls run concurrently; the CLI help, the tool description and the code comments all state they are serialized (and cancellation does not stop a running call)
- Severity: low
- Category: docs
- Location: cmd/eidos/mcp.go:25-29 (command `Long`), pkg/mcp/tools.go:273 (`verify` description: "the MCP server serializes handler invocation, so no other tool call is serviced while it runs (N-61)"), pkg/mcp/tools.go:418-422
- Evidence: reproduced     Confidence: confirmed
- What: With go-sdk v1.8.0 over stdio, a second `tools/call` sent while the first is still running is answered first; calls are not serialized per connection. The documented guarantee (and the advice built on it: "callers should treat verify as an explicitly-slow operation" that blocks the connection) is wrong, and nothing in `pkg/mcp` limits concurrency, so two `eidos/generate` calls with the same `output` can interleave their writes and an LLM can stack up several multi-GB `inspect` calls (see the fan-out finding). A `notifications/cancelled` for the running call did not abort it either — the pipeline never looks at `ctx` after it starts, so the full result was still computed and returned.
- Trigger: issue two tool calls back-to-back on one stdio session.
- Repro:
  ```
  python3 $W/tools/mcp_order.py
  # t=0     id 10: tools/call eidos/inspect (spec = dag_7_6.json, ~2 s of work)
  # t=0.2s  id 11: tools/call eidos/inspect (spec = "/nonexistent.yaml"), id 12: ping, then notifications/cancelled {requestId: 10}
  responses in arrival order (id, seconds, error): [(12, 0.21, False), (11, 0.21, False), (10, 1.96, False)]
  ```

<a id="api-25"></a>

### API-25 All seven MCP tool names (`eidos/...`) are invalid per the MCP SDK's own validator; the error is logged to a discarded logger
- Severity: medium
- Category: bug
- Location: pkg/mcp/tools.go:109, :264, :467, :563; pkg/mcp/tool.go:59; pkg/mcp/lookup.go:68; pkg/mcp/suggest.go:55 (tool `Name`s); pkg/mcp/server.go:12-15 (`sdkmcp.NewServer(impl, nil)` — no `ServerOptions.Logger`)
- Evidence: reproduced     Confidence: confirmed (that the names are flagged invalid) / likely (client impact)
- What: go-sdk v1.8.0 `validateToolName` (mcp/tool.go:163-193) allows only `[A-Za-z0-9_.-]`, matching the MCP specification's tool-name rule; `AddTool` reports a violation with `Logger.Error("AddTool: invalid tool name ...")` and continues. Every eidos tool name contains `/`. Because `NewServer` passes `nil` options, the SDK's logger is the discard logger and the seven errors are never seen. Hosts that validate names against the spec, or that forward the name unchanged to a model API (tool/function names there are typically restricted to `^[a-zA-Z0-9_-]{1,64}$`), will reject or mangle these tools. The same `nil` options also mean no SDK-level diagnostics (session errors, failed notifications) are ever logged by `eidos mcp`.
- Trigger: start `eidos mcp` (silent); or construct the same server with a logger.
- Repro:
  ```
  # throwaway test in a scratch copy of the repo (pkg/mcp/zz_audit_toolname_test.go):
  server := sdkmcp.NewServer(impl, &sdkmcp.ServerOptions{Logger: slog.New(slog.NewTextHandler(&buf, nil))})
  sdkmcp.AddTool(server, GenerateConfigTool(), HandleGenerateConfig) ...
  $ go test -run TestAuditToolNames -v ./pkg/mcp
  level=ERROR msg="AddTool: invalid tool name \"eidos/generate-config\": tool name contains invalid characters: \"/\""
  level=ERROR msg="AddTool: invalid tool name \"eidos/inspect\": tool name contains invalid characters: \"/\""
  level=ERROR msg="AddTool: invalid tool name \"eidos/lookup\": tool name contains invalid characters: \"/\""
  # production: `echo '' | eidos mcp` prints nothing on stderr.
  ```

<a id="api-26"></a>

### API-26 MCP `eidos/lookup` reverse lookup misses list/array uses and gives no signal for an unknown schema
- Severity: low
- Category: gap
- Location: pkg/mcp/lookup.go:174-192 (`lookupSchemaUsage`: exact match on the top-level `RequestSchema.RefName` / `ResponseSchema.RefName` only), :137-139
- Evidence: reproduced     Confidence: confirmed
- What: The tool promises "every operation that accepts it as a request body or returns it as a response". Only operations whose body/response schema *is* a `$ref` to the schema are matched; an operation returning `type: array, items: {$ref: Pet}` (the normal list endpoint), or wrapping it in an envelope/`allOf`, is not reported. A schema name that does not exist in the spec returns the same empty `schema_usage: []` with `valid: true` and no diagnostic, whereas an unknown `operation_id` gets a "not found" warning — so a typo is indistinguishable from "unused".
- Trigger: `eidos/lookup` with `schema` on a spec with a list endpoint; or with a misspelled schema name.
- Repro:
  ```
  # $W/specs/pets.yaml: GET /pets (listPets) returns {type: array, items: {$ref: Pet}}
  {"name":"eidos/lookup","arguments":{"spec":"<pets.yaml>","schema":"Pet"}}
  -> schema_usage: createPet/request, createPet/response, getPet/response          (listPets missing)
  {"name":"eidos/lookup","arguments":{"spec":"<pets.yaml>","schema":"NoSuchSchema","operation_id":"noSuchOp"}}
  -> {"valid": true, "diagnostics": [{"severity":"warning","summary":"operation \"noSuchOp\" not found in spec"}], "operation": null, "schema_usage": []}
  ```

<a id="api-27"></a>

### API-27 MCP/CLI local-path specs: relative `$ref` can climb out of the spec's directory (`../..`) and pull any readable YAML/JSON into the generated provider
- Severity: low
- Category: security
- Location: pkg/api/handler.go:486-495 (`enableLocalReferences`: enabled whenever `name` is an existing file), pkg/mcp/tool.go:259-264 (`validateSpecContext` passes the caller-chosen path as `name`); resolution in pkg/parser/ref_file.go (other reviewer's scope)
- Evidence: reproduced     Confidence: confirmed
- What: When an MCP tool (or the CLI) is given a spec by local path, file `$ref`s are resolved relative to the referencing file with no confinement to the entry spec's directory tree; only absolute and URL refs are refused. A spec file from an untrusted source (downloaded bundle, cloned repo) can therefore reference `../../<anything>.yaml#/pointer` and have that document's content copied into the IR, the tool results and the generated docs/code. The documented caps (100 documents / 50 MiB / 100 levels) bound size, not location. The HTTP API is not affected (inline bodies never enable file refs — verified: `file://`, `../` and `https://` refs all yield "Non-local $ref" errors there).
- Trigger: `eidos/generate` (or `inspect`/`lookup`) with `spec` = path of a spec containing `$ref: '../../outside/secret.yaml#/components/schemas/Secret'`.
- Repro:
  ```
  reftest/outside/secret.yaml : components.schemas.Secret {description: "TOP-SECRET-VALUE-12345 ...", properties: {id, leaked_field}}
  reftest/proj/api/spec.yaml  : GET /things/{id} 200 schema: {$ref: '../../outside/secret.yaml#/components/schemas/Secret'}
  {"name":"eidos/generate","arguments":{"spec":"$W/reftest/proj/api/spec.yaml","output":"$W/out/reftest"}}   -> valid, files written
  $ grep -rl "TOP-SECRET-VALUE-12345\|leaked_field" out/reftest
  docs/data-sources/get_thing.md
  internal/provider/data_source_get_thing.go
  ```
- Duplicate of: [PRS-05](parser-versions.md#prs-05) — same root cause; kept here for its additional evidence, not counted separately.

<a id="api-28"></a>

### API-28 Docs drift for the MCP tools (undocumented `force`, undocumented file/URL resolution of `spec`/`config`, `verify_ok` semantics, stale counts)
- Severity: low
- Category: docs
- Location: docs/usage.md:262-286 (`eidos/generate` table and return description), :236-240, :251-254, :295-298, :308-311, :323-326, :347-350 (parameter tables), docs/PROJECT_DESIGN.md:1193 ("The other four tools", "registered on the server by `cmd/eidos/mcp.go`"), :1170-1176 (output example without `valid`)
- Evidence: read-only (cross-checked against the live `tools/list` output and the calls above)     Confidence: confirmed
- What:
  - `eidos/generate` has a `force` input (pkg/mcp/tools.go:274) that changes write behaviour (default: refuse to overwrite); docs/usage.md's parameter table lists only spec/config/output/dry_run/verify.
  - Every parameter table describes `spec` as "OpenAPI spec as a JSON/YAML string" and `config` as "`generator.yaml` contents". In reality any string is first tried as a local file path, `file://` URL or (spec only) `https://` URL and read/fetched (pkg/mcp/tool.go:303-320, :393-403). That the server reads arbitrary local files and makes outbound requests on a tool argument is security-relevant and appears only in the tool descriptions, not in the user docs. `eidos/suggest-resources`' own tool description also still says config is "generator.yaml content" although it resolves paths (pkg/mcp/suggest.go:61 vs :93-97).
  - "`verify_ok` / `verify_output` — present when `verify` is set": `verify_ok` is a required output field and is always present; it is `false` whenever verify was not requested (or dry-run), which reads as a failed verification.
  - PROJECT_DESIGN §7.1.3 says "The other four tools reuse the same `pkg/api` ... path" (there are six others) and that the tool is registered by `cmd/eidos/mcp.go` (registration is in pkg/mcp/server.go); its `eidos/generate-config` output example omits the required `valid` field.
- Trigger: n/a (documentation).
- Duplicate of: [DCS-18](docs.md#dcs-18) — same root cause; kept here for its additional evidence, not counted separately.

<a id="api-29"></a>

### API-29 API server: unauthenticated by design but `--host` accepts any interface without warning; error logs bypass the structured logger; access log cannot attribute requests
- Severity: low
- Category: gap
- Location: cmd/eidos/api.go:74 (`--host`), :85-86 and :202-213 (`accessLogMiddleware` logs method/path/status/duration only), pkg/api/handler.go:102, :117, :122, :132, :140 (`slog.Default()` instead of the server's JSON logger)
- Evidence: reproduced (log format) / read-only (rest)     Confidence: confirmed
- What: The server has no authentication, TLS, CORS policy, rate limiting or concurrency cap. The default bind is loopback, which is the only protection; `--host 0.0.0.0` is accepted silently and neither the help text nor docs/usage.md warns that the endpoint is unauthenticated and (per the two DoS findings above) expensive. The access log omits remote address, request size and response size, so abusive callers cannot be identified, and it reports the handler's intended status even when the response could not be written. Handler-level errors are logged through `slog.Default()` (plain text) rather than the JSON logger `runAPI` builds, so stderr mixes two formats.
- Trigger: `eidos api --host 0.0.0.0`; any write failure.
- Repro:
  ```
  # stderr of one server run (two formats interleaved):
  2026/11/28 09:21:46 ERROR api: failed to write response body error="write tcp 127.0.0.1:48733->127.0.0.1:40500: i/o timeout"
  {"time":"2026-11-28T09:21:46.32-06:00","level":"INFO","msg":"request handled","method":"POST","path":"/api/v1/validate","status":200,"duration":85651521702}
  ```

<a id="api-30"></a>

### API-30 Dockerfile: unpinned base images and an unpinned `curl | sh` installer in the release image
- Severity: low
- Category: security
- Location: Dockerfile:20, :39 (`FROM golang:1.26-bookworm`), :55 (`RUN curl -sfL https://goreleaser.com/static/install | VERSION=${GORELEASER_VERSION} sh`)
- Evidence: read-only     Confidence: confirmed (as written) / likely (impact)
- What: Both stages use the floating `golang:1.26-bookworm` tag (no digest, no patch version), so the binary shipped in `ghcr.io/signalbreak-labs/eidos` is built with whatever 1.26.x the tag points to on release day, not the `toolchain go1.26.10` that `go.mod` pins for CI (the official golang images set `GOTOOLCHAIN=local`, so the `toolchain` line is not honoured there). The runtime stage pipes a remotely hosted, mutable install script into `sh` as root; only the GoReleaser *version* is pinned, not the script or a checksum. The image has no `USER` (runs as root; acceptable for a GitHub Actions `container:` job, but it is also the documented `docker run ... eidos ...` image), no `EXPOSE`/`HEALTHCHECK` (it is not an API image; `eidos api` in a container additionally needs `--host 0.0.0.0`, which nothing documents).
- Trigger: any release build of the image.
- Duplicate of: [CI-04](../AUDIT_FINDINGS.md#ci-04) — same root cause; kept here for its additional evidence, not counted separately.

<a id="api-31"></a>

### API-31 `$ref` parameters (`components/parameters`) and path-item-level query/header parameters are never sent: the practitioner must set a Required attribute that the generated request ignores
- Severity: high
- Category: silent-drop
- Location: pkg/api/handler.go:3250-3262 (`operationMapping` → `paramsFromOperation(op)`), :3360-3385 (`paramsFromOperation` switches on `p.In` of the *unresolved* parameter — a `$ref` parameter has `In == ""` and falls through every case), :2147-2172 (`buildGroupedResources` passes `parserOp(spec, path, method)` — the raw operation, without `mergePathParams` — so path-item `parameters:` never reach `QueryParams`/`HeaderParams` of a managed resource); compare :3465-3475 (`resolveParamRef`) which `pathParamIRs` and `applyConditionalHeaders` do use, and :2001 (`mergePathParams`, applied only on the per-operation path).
- Evidence: reproduced     Confidence: confirmed
- What: the schema side (`pkg/transformer`) resolves `$ref` parameters and merges path-item parameters, so the attribute is created (often `Required: true`, with `RequiresReplace`), but the IR mapping built here — which is what the generator uses to emit `query.Set(...)` / `httpReq.Header.Set(...)` — never contains them. Two independent causes: (1) `paramsFromOperation` never resolves `$ref`, so every referenced query/header/cookie parameter is dropped from every construct kind (resource, data source, action, ephemeral, list); (2) grouped managed resources and override-created resources build their mappings from `parserOp`, which ignores path-level parameters. The generated provider compiles, demands the value from the practitioner, and sends a request without it — the API answers 4xx (missing tenant header / required filter), or silently ignores a filter. No diagnostic at any stage. Shared `components/parameters` (`$ref: '#/components/parameters/PageSize'`, tenant / API-version headers) and path-item parameters are both very common.
- Trigger / Repro:
  ```
  # s/pparams.yaml: /widgets (path-item param X-Tenant header, required) POST createWidget with
  #   parameters: [$ref: '#/components/parameters/DryRun']  (DryRun = {name: dry_run, in: query});
  #   /widgets/{name} (path-item params: name, X-Tenant) GET/DELETE
  $EIDOS generate --spec s/pparams.yaml --output o-pp --skip-build      # no diagnostics
  grep -o '"x_tenant": schema.StringAttribute{[^}]*}' o-pp/internal/provider/resource_widget.go
    "x_tenant": schema.StringAttribute{Required: true, PlanModifiers: ...RequiresReplace()
  grep -c 'X-Tenant"\|"dry_run"' o-pp/internal/provider/resource_widget.go   # only the struct tags / schema; no Header.Set / query.Set anywhere
  # same spec with both params declared inline on each operation (s/pparams2.yaml):
    94:  query.Set("dry_run", strconv.FormatBool(plan.DryRun.ValueBool()))
    97:  httpReq.Header.Set("X-Tenant", plan.XTenant.ValueString())   (+ Read :172, Delete :248)

  # data source: s/dsref.yaml  GET /regions  parameters: [$ref: Zone (query, required), {name: kind, in: query}]
  $EIDOS generate --spec s/dsref.yaml --output o-ds --skip-build
  "zone": schema.StringAttribute{Required: true}      # attribute exists
  74:  params.Set("kind", config.Kind.ValueString())     # only the inline param is sent; "zone" never is
  ```

<a id="api-32"></a>

### API-32 A collection-POST operationId that starts with an "action verb" (`sendMessage`, `submitOrder`, `scheduleJob`, `deployApp`, `importKey`, `runPipeline`, …) silently dissolves the whole managed resource into actions + a data source
- Severity: high
- Category: silent-drop
- Location: pkg/api/handler.go:3863-3866 (`methodKind`, POST: `if operationIDVerb(op) != "" { return kindAction }`, evaluated before the CRUD-create check), :3950-3959 (`operationIDVerb`: first snake-case token of the operationId looked up in `verbPathSegments` :3930-3939 — `send`, `submit`, `schedule`, `deploy`, `import`, `export`, `run`, `start`, `publish`, `check`, `sync`, `trigger`, `clone`, `move`, `scale`, `upgrade`, `restore`, `verify`, `validate`, …), reached from :2989-2995 (`groupIsResource` → `classifyOperation(..., checkFullCRUD=false)` → reject the group) and :2115 (`buildGroupedResources` skips the group)
- Evidence: reproduced     Confidence: confirmed
- What: the operationId-verb rule is meant to catch RPC-style POSTs (`rebootServer`), but it is applied to every POST, including the Create of a complete CRUD group. `groupIsResource` then vetoes the group because its Create "is an action", so `buildGroupedResources` emits nothing; the per-operation pass turns the POST into an action, the instance GET into a data source and the instance DELETE into an action (`groupEmitsFullCRUDResource` is false). The managed resource — the main thing a Terraform provider is for — disappears without any diagnostic. Many real APIs name creates this way (`POST /messages` `sendMessage`, `POST /orders` `submitOrder`, `POST /deployments` `deployApp`, `POST /certificates` `importCertificate`, `POST /schedules` `scheduleJob`). The path-keyword half of this classifier (`/releases`, `/search`) is E2E-04; this is the operationId half, which E2E-04 does not cover.
- Trigger: `POST /jobs` + `GET|DELETE /jobs/{id}`, `J = {id, cron}`; only the POST's operationId differs between the two runs.
- Repro (`s/verb-createSchedule.yaml` vs `s/verb-scheduleJob.yaml`):
  ```
  $EIDOS generate --spec s/verb-createSchedule.yaml --dry-run   -> Resources: 1, Data sources: 0, Actions: 0, Diagnostics: none
  $EIDOS generate --spec s/verb-scheduleJob.yaml   --dry-run   -> Resources: 0, Data sources: 1, Actions: 2, Diagnostics: none
     internal/provider/action_delete_job.go
     internal/provider/action_schedule_job.go
     internal/provider/data_source_get_job.go
  ```

<a id="api-33"></a>

### API-33 `resource_overrides` with a misspelled `read_operation` / `update_operation` / `delete_operation` silently produces a fully unwired resource (no diagnostic)
- Severity: medium
- Category: silent-drop
- Location: pkg/api/handler.go:2394-2396 (`applyResourceCreationOverride`: `readPath, _, readOp := resolveOperationByID(pathOps, ro.ReadOperation)` etc. — a nil result is never checked), :2398-2406 (the group is built with `Read: nil` / `Delete: nil`), :2532-2569 (`resourceFromOverrideCRUD` simply skips the nil step); the seed case at :2387-2389 (`if createOp == nil { return }`) is caught only by the generic "did not match any generated resource" pre-scan.
- Evidence: reproduced     Confidence: confirmed
- What: when a `generate_resource`/explicit-CRUD override names a read, update or delete operationId that does not exist, `resolveOperationByID` returns `nil` and the resource is assembled without that step. Nothing reports the unresolved name. Because the generator wires a resource only when Create, Read and Delete all resolve, one typo in `read_operation` turns *every* CRUD body (including the Create and Delete that did resolve) into the "is not wired to a remote API endpoint" scaffold; the intended read operation is not consumed and is emitted as a stray data source instead. The pre-scan warning does not fire because the resource does exist and matches the override. This is the root cause of one RES-12 trigger and the resource-override counterpart of XFF-09 (which covers action/ephemeral/list/function overrides only).
- Trigger: `s/ovr.yaml` = `POST /dashboards/db` (`createDashboard`), `GET|DELETE /dashboards/uid/{uid}` (`getDashboard`, `deleteDashboard`); config:
  ```yaml
  resource_overrides:
    - operation: createDashboard
      generate_resource: true
      read_operation: getDashbaord      # typo
      delete_operation: deleteDashboard
  ```
- Repro:
  ```
  $EIDOS generate --spec s/ovr.yaml --config s/ovr-gen.yaml --dry-run | sed -n '/Diagnostics:/,$p'
  Diagnostics:
    none
  $EIDOS generate --spec s/ovr.yaml --config s/ovr-gen.yaml --output out1 --skip-build
  grep -c 'is not wired to a remote API endpoint' out1/internal/provider/resource_db.go   -> 4 (Create, Read, Update, Delete)
  ls out1/internal/provider | grep data_source_get_dashboard.go                          -> present (read op not consumed)
  ```

<a id="api-34"></a>

### API-34 Import is suppressed for any resource whose path parameter is camelCase (`/users/{userName}`), even though the read substitutes a Required, user-settable attribute
- Severity: medium
- Category: bug
- Location: pkg/api/handler.go:2818-2840 (`simpleImportBase`: `if _, ok := findAttr(g.ID.ParameterNames[0]); ok { base = g.ID.ParameterNames[0] }` compares the *raw* path-parameter name against snake_case schema attribute names); contrast :2741-2748 (`placeholderAttr`, used only for composite IDs, which does snake-case / `PathPlaceholder` matching)
- Evidence: reproduced     Confidence: confirmed
- What: schema attribute names are snake_case, so `findAttr("userName")` never matches attribute `user_name`; `simpleImportBase` then falls back to the resolved `idAttr`, which for a typical spec is the server-assigned, readOnly `id`. The resource is declared non-importable with the warning "identifier attribute \"id\" is Computed-only", although the generated Read substitutes `{userName}` from `state.UserName` — a Required attribute the practitioner knows. Renaming the path parameter to `{user_name}` (nothing else changed) makes the same resource importable with `ImportStatePassthroughID` onto `user_name`. camelCase path parameters are the norm in real specs (`{petId}`, `{userName}`, `{projectKey}`), so most of them hit this. The warning text is also misleading: it tells the user to make `id` user-settable, when the identifier the read actually uses is already user-settable.
- Trigger: `POST /users`, `GET|DELETE /users/{userName}`, schema `U = {id (readOnly), userName, email}`, `required: [userName]`.
- Repro (`s/imp-userName.yaml` vs `s/imp-user_name.yaml`, identical except the parameter/property spelling):
  ```
  $EIDOS generate --spec s/imp-userName.yaml --dry-run
  warning: import suppressed: import target is computed-only: Resource "user" stays non-importable because its identifier attribute "id" is Computed-only ...
  $EIDOS generate --spec s/imp-userName.yaml --output o-userName --skip-build
  grep -c ImportState o-userName/internal/provider/resource_user.go   -> 0
  grep -n reqPath o-userName/internal/provider/resource_user.go       -> reqPath = strings.ReplaceAll(reqPath, "{userName}", url.PathEscape(state.UserName.ValueString()))
  # same spec spelled {user_name}: no warning, ResourceWithImportState, SetAttribute(path.Root("user_name"), req.ID)
  ```

<a id="api-35"></a>

### API-35 Operation-level `security: []` (the OpenAPI way to mark an endpoint public) is treated as "inherit the global requirement": credentials are sent anyway
- Severity: medium
- Category: bug
- Location: pkg/api/handler.go:3289-3291 (`securityRequirementsFromOp`: `if op == nil || len(op.Security) == 0 { return nil }`), consumed by pkg/generator/resource_crud.go:573-576 (`applySecurityRequirements`: `case 0: // Inherit the global default`)
- Evidence: reproduced     Confidence: confirmed
- What: OpenAPI 3.x: "To remove a top-level security declaration, an empty array can be used" on the operation. The parser keeps the distinction (`convertSecurityRequirements` returns a non-nil empty slice, pkg/parser/v30.go:1038), but `securityRequirementsFromOp` collapses "absent" and "empty list" into `nil`, which the generator renders as "apply the global default". The equivalent `security: [{}]` is handled correctly (`client.WithSchemes()`, no credentials), so two spellings of the same thing produce different HTTP behaviour. Effect: the provider attaches the bearer token / API key / basic credentials to endpoints the spec declares as unauthenticated (health/status, login, token-exchange, public catalog endpoints); some such endpoints reject an unexpected `Authorization` header, and it needlessly discloses the credential. No diagnostic.
- Trigger: global `security: [{bearer: []}]`, `GET /status` with `security: []`.
- Repro (`s/sec.yaml`):
  ```
  $EIDOS generate --spec s/sec.yaml --output o-sec --skip-build
  grep -n NewRequest o-sec/internal/provider/data_source_get_status.go
  69:	httpReq, err := d.client.NewRequest(ctx, http.MethodGet, reqPath, nil)                       # security: []   -> global bearer applied
  # same spec with security: [{}]:
  69:	httpReq, err := d.client.NewRequest(ctx, http.MethodGet, reqPath, nil, client.WithSchemes())  # no credentials
  ```

<a id="api-36"></a>

### API-36 `create_operation` / `read_operation` / `update_operation` / `delete_operation` are silently ignored when the override matches an *inferred* resource
- Severity: medium
- Category: silent-drop
- Location: pkg/api/handler.go:2390-2394 (`applyResourceCreationOverride`: `if isConsumed(consumed, createPath, createMethod) { return }` — the comment says "the existing applyResourceOverrides mutates those", but nothing in `pkg/transformer` reads these four fields: `grep -n 'ReadOperation\|UpdateOperation\|DeleteOperation\|CreateOperation' pkg/transformer/*.go` → no non-test hit); docs/usage.md:506-509, :531-536
- Evidence: reproduced     Confidence: confirmed
- What: the per-CRUD operation fields are honoured only when the override *creates* a resource from an operation inference did not group. If the seed operation already belongs to an inferred CRUD group, the function returns early and the explicit operations are dropped. There is no diagnostic: the "resource override did not match any generated resource" pre-scan is satisfied (the override does match), and `config.Validate` accepts the keys. The documentation presents the fields generically ("OpenAPI operationId for Update"), and the most natural use — choosing the PATCH over the PUT, which the "PATCH … is shadowed by the sibling PUT" warning makes users want to do — has no effect.
- Trigger: `POST /pets`, `GET|PUT|PATCH|DELETE /pets/{id}`; config `resource_overrides: [{operation: createPet, update_operation: patchPet}]`.
- Repro (`s/upd.yaml`, `s/upd-gen.yaml`):
  ```
  $EIDOS generate --spec s/upd.yaml --config s/upd-gen.yaml --dry-run
  warning: PATCH "patchPet" is shadowed by the sibling PUT and not generated: ...    # the only diagnostic
  $EIDOS generate --spec s/upd.yaml --config s/upd-gen.yaml --output o-upd --skip-build
  grep -n 'http.MethodP' o-upd/internal/provider/resource_pet.go
  80:   ... http.MethodPost ...
  233:  ... http.MethodPut ...      # Update still PUT; patchPet appears nowhere
  ```

<a id="api-37"></a>

### API-37 `groupIsResource` classifies a PUT-as-create Create as a POST on the collection path, so POST-only heuristics veto upsert resources (e.g. any PUT-upsert under `/tickets`, `/sessions`, `/leases`, or with a verb-led operationId)
- Severity: medium
- Category: bug
- Location: pkg/api/handler.go:2989 (`groupIsResource`: `add(g.CollectionPath, "POST", g.Create)` — hard-codes method POST and the collection path even when `g.Create` is the instance-path PUT chosen by PUT-as-create, see :2140-2146 which correctly uses `g.Create.Method`/`g.Create.Path`), then :3822-3836 (`keywordKind`: ephemeral keywords apply to `method == "POST"` only) and :3863-3866 (operationId-verb rule, POST only)
- Evidence: reproduced     Confidence: confirmed
- What: for a PUT-as-create group the real Create is `PUT /x/{id}`, which none of the POST rules should touch, but `groupIsResource` re-classifies it as `POST /x`. If the collection path contains an ephemeral keyword substring (`ticket`, `session`, `token`, `lease`, `credentials` — including `/releases`) or the PUT's operationId starts with an action verb, the synthetic POST classifies as ephemeral/action and the whole upsert resource is rejected. The ops then fall to the per-operation pass: GET → data source, PUT and DELETE → actions. No diagnostic; the PUT-as-create Info is not emitted either, since no resource survives. Unlike E2E-04 (a real POST misclassified), the operation that triggers the veto here is not even a POST.
- Trigger: `GET|PUT|DELETE /tickets/{name}` (no collection path) vs the identical spec under `/widgets/{name}`.
- Repro (`s/pac-widgets.yaml`, `s/pac-tickets.yaml`):
  ```
  $EIDOS generate --spec s/pac-widgets.yaml --dry-run
    info: using PUT /widgets/{name} as Create (upsert) ...   Resources: 1  Data sources: 0  Actions: 0
  $EIDOS generate --spec s/pac-tickets.yaml --dry-run
    Resources: 0  Data sources: 1  Actions: 2    (no PUT-as-create info, nothing explains the missing resource)
  ```

<a id="api-38"></a>

### API-38 CRUD inference runs twice per build: every CRUD-group rename Info (and any other CRUD-inference diagnostic) is emitted twice
- Severity: low
- Category: bug
- Location: pkg/api/handler.go:837 (`buildIRPreview` → `buildGroupedResources` → `transformer.InferResourceCRUDWithDiagnostics(pathOps, usePutAsCreate, diags)` at :2102) and pkg/api/handler.go:870-875 (second call `transformer.InferListResourcesWithDiagnostics(transformer.InferResourceCRUDWithDiagnostics(pathOps, usePutAsCreate, &previewDiags), &previewDiags)`)
- Evidence: reproduced     Confidence: confirmed
- What: `buildIRPreview` re-runs the whole CRUD inference to compute `listPaths`, passing the same `previewDiags` sink both times, so every diagnostic `InferResourceCRUDWithDiagnostics` produces (today: the `dedupCRUDByName` rename Info) lands in the output twice. It also doubles the cost of the quadratic CRUD inference already reported in API-22.
- Trigger: any spec with two CRUD groups that infer the same name (e.g. `/v1/pets` and `/v2/pets`).
- Repro: `s/dup.yaml` = `/v1/pets` (POST, GET) + `/v1/pets/{id}` (GET, DELETE) + `/v2/pets` (POST) + `/v2/pets/{id}` (GET, DELETE), all `$ref: Pet`.
  ```
  $EIDOS generate --spec s/dup.yaml --dry-run 2>&1 | grep -c 'resource name collision "pet"'
  2
  ```

<a id="api-39"></a>

### API-39 Providers without a managed resource get no `endpoint` attribute, so wired data sources / actions / ephemerals cannot be pointed at another base URL (and are unusable when the spec has no absolute server)
- Severity: low
- Category: gap
- Location: pkg/api/handler.go:877-888 (`buildIRPreview`: `if len(preview.Resources) > 0 { … append "endpoint" … }`)
- Evidence: reproduced     Confidence: confirmed
- What: the `endpoint` override is added only when at least one managed resource exists. Data sources, actions, ephemeral resources and list resources are also wired to the generated client and make real HTTP calls against the same base URL, but a provider whose spec yields only those (read-only / status / reporting APIs, or any spec where every CRUD group is rejected — see the operationId-verb finding above) gets no way to target a staging, self-hosted or regional instance. When the spec has no absolute `servers` URL (relative URL or none, cf. XFC-21) the generated provider has no base URL at all and every call fails, with no config knob to fix it. The comment justifies the attribute with acceptance tests against a mock server, which equally applies to data sources.
- Trigger: `s/dsref.yaml` (a single `GET /regions` list data source).
- Repro:
  ```
  $EIDOS generate --spec s/dsref.yaml --output o-ds --skip-build
  grep -c '"endpoint"' o-ds/internal/provider/provider.go   -> 0   (only log_* and tls_skip_verify attributes)
  ```

<a id="api-40"></a>

### API-40 Ephemeral lifecycle consumption swallows `DELETE <path>/revoke` (and `/close`, `/renew`) even when the ephemeral does not use it — the operation vanishes without a diagnostic
- Severity: low
- Category: silent-drop
- Location: pkg/api/handler.go:3122-3126 (`consumeEphemeralLifecycleOps` marks `POST <path>/renew`, `DELETE <path>/close` **and** `DELETE <path>/revoke` consumed unconditionally), vs :4127-4144 (`ephemeralFromOperation` uses `/revoke` only `if !er.HasClose`)
- Evidence: reproduced     Confidence: confirmed
- What: after an ephemeral is inferred at `<path>`, all three sibling lifecycle paths are marked consumed regardless of which one the ephemeral actually wired. When a spec declares both `DELETE <path>/close` and `DELETE <path>/revoke`, the close is wired and the revoke is consumed but used by nothing: no action, no construct, no warning. (The consumption also only works because `addSpecPathOperations` visits paths in sorted order, so `<path>` is reached before `<path>/…`; that ordering dependency is load-bearing but implicit.)
- Trigger / Repro (`s/eph.yaml`: `POST /sessions` `openSession`, `DELETE /sessions/close` `closeSession`, `DELETE /sessions/revoke` `revokeAllSessions`):
  ```
  $EIDOS generate --spec s/eph.yaml --dry-run
    Actions: 0   Ephemeral resources: 1   (ephemeral_open_session.go only)   Diagnostics: none
  # revokeAllSessions appears nowhere in the output
  ```

<a id="api-41"></a>

### API-41 Undeclared security schemes: per-operation requirements are never validated (the operation is silently sent unauthenticated), and the global-requirement warnings come out in map order
- Severity: low
- Category: silent-drop, nondeterminism
- Location: pkg/api/handler.go:1653-1688 (`warnUndeclaredSecuritySchemes` walks only `spec.Security`; `for schemeName := range req.Requirements` emits in Go map order), :3289-3307 (`securityRequirementsFromOp` copies per-operation scheme names unchecked)
- Evidence: reproduced     Confidence: confirmed
- What: (1) A per-operation `security` entry naming a scheme that is not in `components.securitySchemes` is carried into the IR verbatim and rendered as `client.WithSchemes("oauth")`; the generated client has no such interceptor, so the request goes out with **no** credentials (the global scheme is not applied either, because the operation's own requirement replaces it). The equivalent global requirement gets a "Security requirement references undeclared scheme … is dropped" warning; the per-operation one gets nothing. (2) When one global requirement object names several undeclared schemes, the warnings are appended in map-iteration order, so the dry-run / validate output differs between identical runs (same class as XFC-18, different location).
- Trigger / Repro:
  ```
  # s/opundecl.yaml: global security [{key: []}] (apiKey declared); GET /status has security: [{oauth: [read]}], oauth undeclared
  $EIDOS generate --spec s/opundecl.yaml --output o-ou --skip-build   -> Diagnostics: none
  69:	httpReq, err := d.client.NewRequest(ctx, http.MethodGet, reqPath, nil, client.WithSchemes("oauth"))

  # s/undecl.yaml: security: [{alpha: [], beta: [], gamma: [], delta: []}], no schemes declared
  for i in 1..6: $EIDOS generate --spec s/undecl.yaml --dry-run 2>/dev/null | grep -o 'references scheme "[a-z]*"'
    alpha beta gamma delta / beta gamma delta alpha / gamma delta alpha beta / ...   (order varies run to run)
  ```

<a id="api-42"></a>

### API-42 `generate_datasource: true` is silently skipped when its name collides with an existing data source
- Severity: low
- Category: silent-drop
- Location: pkg/api/handler.go:1172-1174 (`applyGenerateDatasourceOverrides`: `if dataSourceAlreadyExists(preview.DataSources, *ds) { continue }`), :1251-1264 (`dataSourceAlreadyExists` returns true on a bare name match)
- Evidence: reproduced     Confidence: confirmed
- What: the duplicate guard was added to avoid double-emitting the same read, but it also matches an *unrelated* data source that merely has the same name (an inferred list data source, or another override's `datasource_name`). The requested data source is then dropped with no diagnostic — unlike every other failure branch of this function, which warns. The user sees the pre-existing data source and may assume it is the one they asked for, although it reads a different endpoint with a different schema.
- Trigger: `s/dup.yaml` (inferred data source `list_pets_v1` from `GET /v1/pets`) with `resource_overrides: [{operation: createPetV1, generate_datasource: true, datasource_name: list_pets_v1}]`.
- Repro:
  ```
  $EIDOS generate --spec s/dup.yaml --config s/gds-gen.yaml --dry-run
    Data sources: 1   (data_source_list_pets_v1.go = the inferred collection read)   # no warning about generate_datasource
  ```

<a id="api-43"></a>

### API-43 Two operationId matching rules disagree: `resolveOperationByID` is exact, every other override matcher ignores case and underscores — the double-claim guard and `generate_resource` miss what the rest of the override layer accepts
- Severity: low
- Category: bug, maintainability
- Location: pkg/api/handler.go:2334-2348 (`resolveOperationByID`: `if op.OperationID == operationID`), used by :1274-1280 (`overrideOperationDoubleClaimed`) and :2385-2397 (`applyResourceCreationOverride`); vs pkg/transformer/override.go:182-212 (`normalizeName` / `sourceOperationMatches`: trim, strip `_`, lowercase), used by `ResourceOverrideMatches`, `OverrideMatchesEntity` and therefore `matchingActionIndex` etc.
- Evidence: reproduced     Confidence: confirmed
- What: the override layer documents and implements tolerant matching (`delete_pet` matches operationId `deletePet`), but the two handler-side checks that look an operation up in the spec use strict equality. Consequences: (1) an action/ephemeral/list/function override written as `delete_pet` for an operation a resource already consumes slips past the "already claimed by a resource" guard and fabricates an empty, unwired scaffold action (with `deletePet` the guard fires and the override is skipped with a warning); (2) `generate_resource` / explicit CRUD fields written in the tolerant form never resolve (the generic "matched no resource" warning fires, but nothing says the operationId exists under a different spelling). Same function as API-20 (map-order nondeterminism), different defect.
- Trigger: `s/upd.yaml` (resource `pet` consumes `DELETE /pets/{id}` `deletePet`) with `action_overrides: [{operation: delete_pet}]`.
- Repro:
  ```
  $EIDOS generate --spec s/upd.yaml --config s/act-deletePet.yaml --dry-run
    warning: Action override references an operation already claimed by a resource ...   Actions: 0
  $EIDOS generate --spec s/upd.yaml --config s/act-delete_pet.yaml --dry-run
    Actions: 1  internal/provider/action_delete_pet.go       # no warning
  grep -n 'not wired' o-act/internal/provider/action_delete_pet.go
    43:	resp.Diagnostics.AddError("Generated provider scaffold", "Invoke is not wired to a remote API endpoint.")
  ```

<a id="api-44"></a>

### API-44 `generate_datasource` cannot be combined with `resource_name` on a schema-matched override: it re-matches after the rename and reports the resource as missing
- Severity: low
- Category: bug
- Location: pkg/api/handler.go:1121-1126 (`applyGenerateDatasourceOverrides` deliberately runs after `transformer.ApplyOverridesWithDiagnostics`), :1140-1146 (re-matches with `transformer.ResourceOverrideMatches(preview.Resources[i], ro)`, which compares `schema:` with the resource's — now renamed — name)
- Evidence: reproduced     Confidence: confirmed
- What: the comment says the pass runs after `ApplyOverrides` "so renames … are authoritative", but the override that performed the rename no longer matches the renamed resource (`schema: pet` vs `Name: animal`). The data source is not emitted and the warning says the entry "matched no generated resource", although the same entry just renamed that resource (and the earlier pre-scan accepted it). Overrides keyed by `operation:` are unaffected. Same root cause as API-06 (MCP override-preview re-matching after renames), here in the CLI generation path.
- Trigger: `s/upd.yaml` with `resource_overrides: [{schema: pet, resource_name: animal, generate_datasource: true}]`.
- Repro:
  ```
  $EIDOS generate --spec s/upd.yaml --config s/ren-gen.yaml --dry-run
  warning: generate_datasource: true did not match a resource: resource_overrides entry "schema=pet" matched no generated resource; no data source was emitted
    Resources: 1 (resource_animal.go)   Data sources: 0
  ```

<a id="api-45"></a>

### API-45 `checkDuplicateConstructNames` compares raw names, so names that differ only in case/format pass the check and fail later as "duplicate output path" (dry-run still reports success)
- Severity: low
- Category: bug
- Location: pkg/api/duplicates.go:25-79 (`checkDuplicateConstructNames` groups on the exact `Name` string)
- Evidence: reproduced     Confidence: confirmed
- What: the check exists precisely to turn the generator's "duplicate output path" failure into an actionable diagnostic, but generated file paths and Go identifiers are derived from a *normalized* name (`naming.SnakeCase` / `PascalCase`), while the check groups on the raw `Name`. Names that only differ in case or separators — typically an override `resource_name`/`name` (`Pet`) next to an inferred `pet`, or `pet-v1` vs `pet_v1` — are not detected. `--dry-run` then prints a clean summary with no error, and write mode aborts with the bare `duplicate output path` message the check was meant to replace. Related to XFF-04 (override names unsanitized), XFC-28 (the same un-normalized comparison in CRUD dedup) and ADV-02 (dry-run success vs write failure); this is the missing normalization in the last-line guard itself.
- Trigger: `s/dup.yaml` (resources `pet` and `v2_pet`) with `resource_overrides: [{operation: createPetV2, resource_name: Pet}]`.
- Repro:
  ```
  $EIDOS generate --spec s/dup.yaml --config s/case-gen.yaml --dry-run      -> Resources: 2, no error diagnostic
  $EIDOS generate --spec s/dup.yaml --config s/case-gen.yaml --output o-case --skip-build
  generation failed: write generated files: duplicate output path: "docs/resources/pet.md"
  ```


## Not reviewed in this area

**Part 2 reviewer (`pkg/api/handler.go` / `duplicates.go` as inference logic):**

- Read in full and probed: `buildIRPreview` orchestration and ordering, `buildGroupedResources`, `applyResourceCreationOverride(s)` / `resourceFromOverrideCRUD`, `applyConfigOverrides` and its helpers, `applyGenerateDatasourceOverrides`, the import-format family (`groupedImportFormat*`, `compositeImportParts`, `simpleImportBase`, `singletonImportBase`, `appendRequiredReadParams`), `groupIsResource` / `groupEmitsFullCRUDResource`, `classifyOperation` / `extensionKind` / `keywordKind` / `methodKind` / `operationIDVerb`, `addPathOperations` and the per-kind `*FromOperation` builders, `operationMapping` / `paramsFromOperation` / `pathParamIRs` / `applyConditionalHeaders` / `securityRequirementsFromOp`, success/error code derivation, the security IR assembly, list-resource pairing, and `duplicates.go`. Dry-run output of all `test/specs/*` reference specs was run 4x each and was byte-identical.
- Read but not probed beyond the code: `functionReturnSchema` / `functionFromOverride` (functions are never wired, BOD-13), `suggestPagination` (only feeds the API's `suggested_config`; note in passing that it maps an `offset` query parameter to `page_param`, which compounds BOD-11), `operationMappingFromString` (override mappings carry no params/success codes/security from the spec — GTD-24 covers the ephemeral case), `mergePathParams` (de-duplicates by name only, not name+location), `extensionBool` (no `TrimSpace`, minor drift from `transformer.extensionTruthy`).
- Not re-reviewed (covered by part 1 or other reports): `NewValidateHandler`, `validateContext`, `loadRequestBody*`, `extractConfig`, `buildDetectedSummary`/`analyzeSchemas`/`countOperations`, `buildSuggestedConfig`/`suggestAuth`, `generateStarterConfig`; `providerServersIR` (null-variable panic already in transformer-core finding 21 / XFC-21). The transformer functions the handler delegates to (`ManagedResourceSchemaWithDiagnostics`, `DataSourceSchema`, `InferResourceCRUD*`, `ApplyOverridesWithDiagnostics`, media-type and envelope selection) were only followed far enough to confirm handler-side defects; they belong to the transformer reports.
- Not checked: cancellation/latency of the inference layer on large specs beyond what API-22 already measured; whether `resourceFromOperation` (per-operation partial resource) is reachable at all after the `groupEmitsFullCRUDResource` gate (it appears to be dead in practice, not proven).

**Original scope items with no finding or note in part 1 — review status unknown:**

- `eidos/validate-schemas` MCP tool (`pkg/mcp/tools.go` ~:467-560: `ValidateSchemasTool`, `handleValidate`, `schemaIssues` / `walkSchemaIssues` / `attributeSchemaIssues` / `collectionSchemaIssues`): not mentioned by any part-1 finding.
- `eidos/generate` `verify` path (`runVerify`: runs `go mod tidy` / `go build` in a caller-chosen output directory): only mentioned for docs drift (`verify_ok`) and concurrency (API-24); its execution/sandboxing behaviour was not reported on.
- `pkg/mcp/tool.go` `eidos/generate-config` handler internals (`marshalConfig`, `marshalConfigWithComments`, format handling) beyond API-15/API-16.
- `pkg/mcp/lookup.go` forward lookup (`lookupOperation`) beyond API-09/API-26.
- `cmd/eidos/api.go` server plumbing (`serveGracefully`, `recoveryMiddleware`, server timeouts) beyond API-01/API-03/API-29; `cmd/eidos/mcp.go` beyond the help text (API-24).
- `README.md` and `docs/PROJECT_DESIGN.md` §7.1.2/§7.1.3 API/MCP passages: only spot-checked via API-17/API-28; not read line by line against the code.
