# Audit findings — Parser — version converters, `$ref` resolution, validation

Part of the [Eidos audit register](../AUDIT_FINDINGS.md) (summary, index and cross-cutting findings live there). Tracking only — nothing here has been fixed.

- Scope: `pkg/parser/v2.go`, `v30.go`, `v31.go`, `validate.go`, `circular.go`, `ref_file.go`, `ref_local.go`
- Review status: complete
- Lead check: All five high findings re-run and reproduced.
- Findings: 20 (plus 1 recorded here that duplicate a finding in another area)

Paths such as `$S/...` and `$W/...` in reproductions are the reviewer's throwaway work directories, not part of the repository; the triggering spec fragment and the observed output are quoted inline.

## Reviewer's method notes

Status: COMPLETE. 21 findings: 5 high, 10 medium, 6 low. Every finding was reproduced (CLI, or a throwaway test in a scratch copy of the repo where noted). I did not modify the repo working tree (the untracked `docs/AUDIT_FINDINGS.md` seen in `git status` is not mine).

Repro conventions: `E=$S/bin/eidos`.
All probe specs live under
`$S/work/parser-versions/`
(sub-dirs `ref/`, `rob/`, `rob2/`, `rob3/`, `t/`, `v2/`, `v3/`, `val/`, `trav/`, `mf/`; generated output in `out/`; the scratch repo copy with throwaway tests `pkg/parser/zz_audit*_test.go` in `repo/`). Paths below such as `ref/nested_ptr.yaml` are relative to that directory.

Note that applies to every "silent" finding: `eidos generate` exits 1 on any Error-severity
parser diagnostic, and prints Warning/Info diagnostics without any source location
(`cmd/eidos/generate.go` `printDiagnostic` never reads `SourceLocation`; the `--dry-run-output`
JSON has only `severity/message/detail`).

---


**Minor observations (reproduced or read from code; not written up as full findings)**
**Cross-scope observations (outside my files; reproduced while probing, for whoever owns transformer/generator/CLI)**

## Findings

<a id="prs-01"></a>

### PRS-01 Same-document `$ref` is resolved by its last path segment only, so nested JSON pointers bind to the wrong schema (or to nothing)
- Severity: high
- Category: bug
- Location: pkg/parser/ref_file.go:85-102 (`ResolveSchemaReference`), :439-445 (`referenceBaseName`); same pattern in `ResolveParameterReference` (:126-128), `ResolveRequestBodyReference` (:159-161), `ResolveResponseReference` (:192-194), `ResolveSecuritySchemeReference` (:250-252)
- Evidence: reproduced     Confidence: confirmed
- What: for any `#...` ref inside the entry document, `shouldResolve` is false and the model lookup is
  ```go
  if resolved := spec.Components.Schemas[referenceBaseName(schema.Ref)]; resolved != nil {
  ```
  `referenceBaseName` keeps only the text after the last `/`. The pointer's actual location is ignored, so
  `#/components/schemas/Owner/properties/address` is looked up as the top-level component schema named `address`.
  `parser.Validate` resolves the same ref correctly against the raw AST (`ResolveLocalRef`), so it reports nothing: the two
  resolvers disagree about one document.
- Trigger: any ref that is not exactly `#/components/<kind>/<Name>` (or `#/definitions/<Name>` etc. in 2.0):
  (a) a schema with the same name as the last segment exists -> the wrong schema is substituted, no diagnostic;
  (b) no such schema -> the ref stays unresolved and the attribute silently degrades to `DynamicAttribute`;
  (c) a ref into `#/paths/...` -> the whole request/response schema is lost.
- Repro (a) `ref/nested_ptr.yaml` — `Pet.home: {$ref: '#/components/schemas/Owner/properties/address'}` where `Owner.properties.address` is an object `{street, zip}` and an unrelated `components.schemas.address` is `type: boolean`:
  ```
  $ $E generate --spec ref/nested_ptr.yaml --output out/nested_ptr     # rc=0, "Diagnostics:" empty
  $ grep -o '"home": schema.[A-Za-z]*' out/nested_ptr/internal/provider/resource_pet.go
  "home": schema.BoolAttribute            # should be SingleNestedAttribute{street, zip}
  ```
  Repro (b) `ref/nested_ptr2.yaml` (same spec without the `address` schema): rc=0, no diagnostics, `"home": schema.DynamicAttribute{Optional: true, Computed: true, ...}`.
  The same root cause makes OpenAPI 3.1 `$defs` targets unreachable: in `v3/v31features.yaml`, `tag: {$ref: '#/components/schemas/Pet/$defs/Tag'}` becomes `DynamicAttribute` with only an Info `schema object does not support "$defs"` (the converter has no `$defs` case, v30.go:1142-1265). Wrong-kind refs are not diagnosed either: `requestBody: {$ref: '#/components/schemas/Pet'}` (`rob2/rb_ref_wrongkind_30.yaml`) is looked up as `RequestBodies["Pet"]`, silently treated as "declares no request body".
  Repro (c) `ref/path_ptr.yaml` — responses use `$ref: '#/paths/~1pets/post/requestBody/content/application~1json/schema'` (valid, resolvable pointer): rc=0, the generated resource has **no attributes at all** (`resp.Schema = schema.Schema{MarkdownDescription: "Manages the pet resource."}`) and the only diagnostic is the misleading `Managed resource has no writable attributes ... verify the spec's create operation declares its inputs`.
- Also observed as: [E2E-02](e2e-realworld.md#e2e-02).

<a id="prs-02"></a>

### PRS-02 Same-document path-item `$ref` is never resolved: every operation behind it is silently dropped (incl. OpenAPI 3.1 `components/pathItems`)
- Severity: high
- Category: silent-drop
- Location: pkg/parser/ref_file.go:204-226 (`ResolvePathItemReference`: returns the item unchanged when `spec.localRefs == nil` or `!shouldResolve`, i.e. for every `#...` ref in the entry document); pkg/parser/v30.go:837-868 (`convertComponents` has no `pathItems` case); pkg/parser/validate.go:1412-1418 (3.1 `components` allowed keys omit `pathItems`); docs/PROJECT_DESIGN.md §5.3 ("`pathItems` in components | Reusable path items | Parsed but not mapped")
- Evidence: reproduced     Confidence: confirmed
- What: `convertPathItem` stores `pi.Ref`, but the only resolver, `ResolvePathItemReference`, handles file refs exclusively:
  ```go
  for current.Ref != "" && spec.localRefs.shouldResolve(current.Ref, current.SourceLocation) {
  ```
  A local pointer (`#/components/pathItems/X`, `#/paths/~1other`, `#/x-path-items/X`) leaves a PathItem with no operations. `components.pathItems` is not converted at all, contradicting the design doc, and the validator labels the valid 3.1 key as unsupported (Info).
- Trigger: a 3.1 spec that factors path items into `components/pathItems` (the reason the keyword exists), or a 3.0 spec aliasing one path to another. Result: zero constructs for those paths, exit 0, no Warning/Error.
- Repro: `ref/pathitem_ref.yaml` (3.1; both paths are `$ref: '#/components/pathItems/...'` with full create/read/delete):
  ```
  $ $E generate --spec ref/pathitem_ref.yaml --dry-run      # rc=0
  Resources: 0  Data sources: 0  Actions: 0 ...
  Diagnostics:
    [info] Unsupported keyword: components object does not support "pathItems".
  ```
  `ref/pathitem_ref30.yaml` (3.0; `/pets: {$ref: '#/x-path-items/PetsCollection'}` holding the POST create, `/v2/pets/{id}: {$ref: '#/paths/~1pets~1{id}'}`): rc=0, `Diagnostics:` empty, the create operation is gone (`Resources: 0`, the resource degrades to a data source + an action).

<a id="prs-03"></a>

### PRS-03 `validateRefs` counts DFS stack depth as "reference nesting": any spec whose schema graph has a simple path of more than 100 refs is rejected
- Severity: high
- Category: bug
- Location: pkg/parser/validate.go:341-387 (`refValidator.checkRef`, `depth >= maxReferenceDepth` then `rv.walk(target, depth+1)`); pkg/parser/ref_file.go:14 (`maxReferenceDepth = 100`)
- Evidence: reproduced     Confidence: confirmed
- What: the validator walks the document depth-first and, on each not-yet-seen `$ref`, recurses into the target with `depth+1`. Because visited targets are memoised (`rv.seen`, `rv.walked`), `depth` is the length of the current DFS stack through the *whole* reference graph, not the nesting of any one schema. On a connected graph the DFS stack routinely grows to a large fraction of the node count, so the "100 levels" limit fires on perfectly ordinary large specs. It is an Error, so `eidos generate` exits 1.
  ```go
  if depth >= maxReferenceDepth {
      ... Summary: "Reference depth limit exceeded", Detail: "Local references may be nested at most 100 levels."
  ```
- Trigger: (a) an acyclic chain of 101 schemas; (b) more realistically, any domain model with a few hundred mutually-referencing schemas (GitHub/Stripe/Kubernetes-sized specs).
- Repro: `val/chain100.yaml` (S0 -> S1 -> ... -> S99, each `next: {$ref: S(i+1)}`) generates; `val/chain101.yaml` does not:
  ```
  $ $E generate --spec val/chain101.yaml --dry-run ; echo rc=$?
  error: Reference depth limit exceeded: Local references may be nested at most 100 levels.
  spec cannot be generated: the provider IR contains error diagnostics (see above)
  rc=1
  ```
  `val/dense400.yaml` (400 object schemas, each with three `$ref` properties to pseudo-random other schemas; nothing is nested more than one level): rc=1 with the same error repeated many times.

<a id="prs-04"></a>

### PRS-04 Swagger 2.0 `in: body` / `in: formData` parameters given as `$ref` are not turned into a request body: Create is wired as a POST with no body
- Severity: high
- Category: bug
- Location: pkg/parser/v2.go:385-404 (`parseOperation`: the body/formData split tests `p.In` on the unresolved parameter), :674-677 and :684-686 (`parseParameter` returns a ref-only `Parameter` with empty `In`); same omission for path-item-level parameters at :302-306 (`parsePathItem` never extracts body/formData)
- Evidence: reproduced     Confidence: confirmed
- What: the request body is synthesised while converting the operation, before any `$ref` is resolved:
  ```go
  if p.In == "body" || p.In == "formData" {
      bodyOrFormData = append(bodyOrFormData, *p)
  } else {
      op.Parameters = append(op.Parameters, *p)
  }
  ```
  A parameter written as `- $ref: '#/parameters/PetBody'` has `In == ""`, so it stays in `op.Parameters`, `op.RequestBody` is nil, and nothing later converts it. Sharing body parameters through the top-level `parameters` section is a standard Swagger 2.0 idiom.
- Trigger: any 2.0 operation whose body (or form field) parameter is a reference.
- Repro: `v2/bodyref.yaml` (POST /pets with `parameters: [{$ref: '#/parameters/PetBody'}]`, `PetBody` = `{name: body, in: body, required: true, schema: {$ref: '#/definitions/Pet'}}`) versus the control `v2/bodyinline.yaml` (identical, parameter inlined):
  ```
  $ $E generate --spec v2/bodyref.yaml --output out/bodyref      # rc=0
  Diagnostics:
    [warning] Managed resource has no writable attributes: ... (operation createPet declares no request body) ...
  $ grep -n 'NewRequest' out/bodyref/internal/provider/resource_pet.go
  70:  httpReq, err := r.client.NewRequest(ctx, http.MethodPost, reqPath, nil)        # body dropped
  # schema: "age": Int64Attribute{Computed: true}, "name": StringAttribute{Computed: true}  (all Computed-only)

  $ grep -n 'NewRequest' out/bodyinline/internal/provider/resource_pet.go
  82:  httpReq, err := r.client.NewRequest(ctx, http.MethodPost, reqPath, bytes.NewReader(payload))
  # schema: "name": StringAttribute{Required: true}, "age": Int64Attribute{Optional: true, Computed: true}
  ```
  The warning's claim that the operation "declares no request body" is false, so the user is pointed at the wrong fix.

<a id="prs-05"></a>

### PRS-05 Relative file `$ref` escapes the spec directory (`../` traversal, symlinks) and has no regular-file / read-size guard: arbitrary local YAML/JSON is embedded in the generated provider, `/dev/zero` exhausts memory, a FIFO hangs
- Severity: high
- Category: security
- Location: pkg/parser/ref_file.go:291-301 (`resolve`: only `filepath.IsAbs` is rejected; `filepath.Join(filepath.Dir(current), u.Path)` is never checked against the entry document's directory), :324-354 (`loadDocument`: `os.Stat` size check then unbounded `os.ReadFile`, no `info.Mode().IsRegular()`), :428-437 (`canonicalReferencePath` follows symlinks)
- Evidence: reproduced     Confidence: confirmed
- What: the code rejects absolute paths and URLs ("must use a path relative to the document containing it"), and the `//nolint:gosec` comment says the entry spec "authorizes its relative sibling references", but nothing confines the target to the entry spec's directory tree. Any `../../..` path or symlink is followed. The 50 MiB cap relies on `info.Size()`, which is 0 for character devices and FIFOs, and the subsequent `os.ReadFile(path)` is unbounded:
  ```go
  if info.Size() > maxReferenceBytes-r.totalBytes { ... }
  //nolint:gosec // A local entry spec explicitly authorizes its relative sibling references.
  data, err := os.ReadFile(path)
  ```
- Trigger: running `eidos generate` / the MCP server on an untrusted or third-party spec file (a spec is data, yet it can direct reads anywhere the user can read).
- Repro 1 (content exfiltration into generated code). `trav/proj/api/openapi.yaml` uses `schema: {$ref: '../../secret/creds.yaml#/aws'}`; `trav/secret/creds.yaml` is outside the spec's directory and holds marker strings:
  ```
  $ $E generate --spec trav/proj/api/openapi.yaml --output out/openapi     # rc=0, "Diagnostics:" empty
  $ grep -rl "AKIA-SECRET\|s3cr3t" out/openapi
  out/openapi/internal/provider/resource_pet_acceptance_test.go
  out/openapi/internal/provider/resource_pet.go
  out/openapi/examples/resources/pet/resource.tf
  out/openapi/docs/resources/pet.md
  ```
  For comparison `$ref: '/etc/hostname#/x'` is rejected (`Unsupported absolute $ref`), while `'../../../../../../../../../../etc/passwd#/x'` is opened and parsed (`Could not parse referenced file "/etc/passwd": /etc/passwd:1:1: invalid mapping entry`), and a symlink `link.yaml -> /etc/hostname` is followed.
- Repro 2 (memory exhaustion). `trav/proj/api/devzero.yaml` uses `$ref: '../../../../../../../../../../dev/zero#/x'`:
  ```
  $ ( ulimit -v 4000000; timeout 20 $E generate --spec trav/proj/api/devzero.yaml --dry-run )
  runtime: out of memory: cannot allocate 918552576-byte block (2641952768 in use)
  fatal error: out of memory            # 2.5 GB RSS in ~5 s; unbounded without the ulimit
  ```
- Repro 3 (hang). `mkfifo trav/proj/api/fifo.yaml`, spec refs `./fifo.yaml#/x`: `timeout 10 $E generate --spec trav/proj/api/fifo_ref.yaml --dry-run` never returns (killed by the timeout; there is no context/deadline on the read).
- Also observed as: [API-27](surface-api.md#api-27).

<a id="prs-06"></a>

### PRS-06 A schema property literally named `$ref` (or `$ref` inside `example`/literal data) aborts generation with a hard error
- Severity: medium
- Category: bug
- Location: pkg/parser/validate.go:316-339 (`refValidator.walk` treats every mapping key `$ref` as a Reference Object regardless of position), :341-355 (`checkRef` "Invalid $ref" Error)
- Evidence: reproduced     Confidence: confirmed
- What: the ref validator walks the raw AST with no notion of where it is:
  ```go
  key, _ := asString(e.Key)
  if key == "$ref" {
      rv.checkRef(e.Value, depth)
  ```
  so a name inside a named map (`properties`, `patternProperties`, ...) and any `$ref` key inside literal data (`example`, `default`, `enum`, `const`, `examples.*.value`, `x-*`) are validated as references. Both produce Error diagnostics, and the CLI exits 1 on any parser Error.
- Trigger: (a) a schema that models JSON Schema / JSON Reference objects, e.g. Kubernetes `JSONSchemaProps` which declares `properties: {"$ref": {type: string}, "$schema": {type: string}}`; (b) an example payload that contains a `$ref` member.
- Repro (a) `rob/prop_named_ref_30.yaml` (`Pet.properties: {id: {type: string}, $ref: {type: string}, $schema: {type: string}}`):
  ```
  $ $E generate --spec rob/prop_named_ref_30.yaml --dry-run ; echo rc=$?
  error: Invalid $ref: $ref must be a string containing a JSON Pointer reference.
  rc=1
  ```
  Repro (b) `rob/example_ref_30.yaml` (`Pet.example: {$ref: '#/nope'}`):
  ```
  error: Unresolvable $ref: Could not resolve token "nope" at position 1 in "#/nope".
  rc=1
  ```
  Repro (c) vendor extension / default: `val/ext_ref.yaml` (`x-docs: {$ref: 'https://example.com/docs.yaml#/pet'}` on a schema) and `val/default_ref.yaml` (`default: {$ref: 'urn:none'}`) both fail with `error: Unsupported remote $ref: ...`, rc=1.
  (`circular.go` has the same blind spot — `detectWithKey` checks `key == "$ref"` before the `literalDataKey` guard, which only covers bare scalars — but there it only yields a spurious marking, not an abort: `val/example_selfref.yaml` (`Pet.example: {link: {$ref: '#/components/schemas/Pet'}}`, no real recursion) reports `[info] Circular schema reference: Schema $ref "#/components/schemas/Pet" ... forming a cycle` and marks every holder of that ref `Opaque`.)
- Duplicate of: [E2E-08](e2e-realworld.md#e2e-08) — same root cause; kept here for its additional evidence, not counted separately.

<a id="prs-07"></a>

### PRS-07 Percent-encoded `$ref` fragments pass validation but are never resolved in the model
- Severity: medium
- Category: silent-drop
- Location: pkg/parser/ref_file.go:279-310 (`resolve` uses `url.Parse`, whose `Fragment` is percent-decoded) vs. :97 / :439-445 (`referenceBaseName` only undoes `~0`/`~1`) vs. pkg/parser/ref_local.go:40-45 (`ResolveLocalRef` does no percent-decoding at all)
- Evidence: reproduced (CLI path, and the inline path via a throwaway test calling ConvertV30 + Validate without a resolver)     Confidence: confirmed
- What: three resolvers treat the fragment three ways. With a local file (`localRefs` set) `validateRefs` decodes `%20` and finds the target; the model lookup uses the raw last segment (`My%20Pet`) and finds nothing; with inline input (`/api/v1/validate`, no resolver) `ResolveLocalRef` does not decode either and reports the same ref as unresolvable.
- Trigger: a ref whose target name needs URI escaping (RFC 6901 §6 requires percent-encoding in the fragment form) — common in Swagger 2.0 exports with generic type names (`#/definitions/Page%5BPet%5D`, Springfox `«»`).
- Repro: `ref/pct.yaml` — schema key `My Pet`, all bodies `$ref: '#/components/schemas/My%20Pet'`:
  ```
  $ $E generate --spec ref/pct.yaml --output out/pct      # rc=0
  Diagnostics:
    [warning] Managed resource has no writable attributes: ...
  $ grep -o 'resp.Schema = .*' out/pct/internal/provider/resource_pet.go
  resp.Schema = schema.Schema{MarkdownDescription: "Manages the pet resource."}
  ```
  The ref is accepted, the schema is dropped, and the only diagnostic blames the spec's create operation.
  Inline (no resolver, as used by `POST /api/v1/validate`): the same document yields `[error] Unresolvable $ref: Could not resolve token "My%20Pet" at position 3 in "#/components/schemas/My%20Pet"` — the CLI and the API disagree on whether the spec is valid.
- Also observed as: [E2E-11](e2e-realworld.md#e2e-11).

<a id="prs-08"></a>

### PRS-08 OpenAPI 3.1 required-field rules are inverted: an operation without `responses` is a hard error, a response without `description` is accepted
- Severity: medium
- Category: bug
- Location: pkg/parser/validate.go:126-137 (`checkOperation`, unconditional "missing the required 'responses' object" Error), :110-124 (`checkResponse`, `v.version != Version3_1` exemption and its comment)
- Evidence: reproduced     Confidence: confirmed (spec reading: OAS 3.1.0 dropped REQUIRED from Operation.responses; Response.description is still REQUIRED in 3.1.x and only became optional in 3.2)
- What: `checkOperation` errors on empty `responses` for every version, while the comment "OpenAPI 3.1 (JSON Schema 2020-12) made response description optional" relaxes the wrong field.
- Trigger: a valid 3.1 operation that omits `responses` (typical for webhooks and fire-and-forget POSTs).
- Repro: `val/v31_responses.yaml` (3.1.0, `POST /ping` with a requestBody and no `responses`):
  ```
  error: Missing required field: Operation POST /ping is missing the required 'responses' object.
  spec cannot be generated: the provider IR contains error diagnostics (see above)      # rc=1
  ```
  `val/v31_nodesc.yaml` (3.1.0, `responses: {'200': {}}`): rc=0, no diagnostic.
- Also observed as: [E2E-15](e2e-realworld.md#e2e-15).

<a id="prs-09"></a>

### PRS-09 Parser diagnostics are emitted in Go map-iteration order
- Severity: medium
- Category: nondeterminism
- Location: pkg/parser/validate.go:170-187 (`validateNestedRequired`: `for path, pi := range spec.Paths`, `range spec.Webhooks`, `range spec.Components.Parameters`, `range spec.Components.Responses`), :141-143 (`checkOperation`: `for _, r := range op.Responses`)
- Evidence: reproduced     Confidence: confirmed
- What: the nested-required validator ranges over maps and appends diagnostics as it goes; nothing sorts them afterwards. The diagnostics list (CLI output, `--dry-run-output` JSON, `/api/v1/validate`, MCP results) differs between runs on identical input. The messages also do not name the response code (`Response in GET /r4 is missing ...` twice for two different responses), so the duplicates cannot be told apart.
- Trigger: a spec with missing required fields in more than one path/response.
- Repro: `val/nondet.yaml` (8 paths, each with two description-less responses):
  ```
  $ for i in 1 2 3 4 5 6; do $E generate --spec val/nondet.yaml --dry-run 2>&1 | grep '^error' | md5sum; done | sort | uniq -c
  # 6 runs -> 6 different checksums (first lines: "GET /r4 ..." in one run, "GET /r1 ..." in the next)
  ```

<a id="prs-10"></a>

### PRS-10 Swagger 2.0 `collectionFormat` is lost for `csv` (incl. the 2.0 default) and `tsv`: array query parameters are always sent as repeated values, with no diagnostic
- Severity: medium
- Category: silent-drop
- Location: pkg/parser/v2.go:722-752 (`applyCollectionFormat`: `csv` -> `Style="form", Explode=false`; `tsv`/unknown -> `x-collectionFormat` extension; an omitted `collectionFormat`, which means `csv` in 2.0, sets nothing); pkg/parser/spec.go `Parameter.Explode bool` (cannot represent "unspecified"); consumer pkg/transformer/from_parser.go:282 + pkg/transformer/resource_schema.go:2015 (only `Style` is read; a warning fires only when `style != "" && style != "form"`)
- Evidence: reproduced     Confidence: confirmed
- What: the parser encodes "comma-separated" as `style: form` + `explode: false`, but `Explode` is never read by any later stage (`grep -rn '\.Explode' pkg/transformer pkg/generator pkg/ir` has no hits) and `x-collectionFormat` is written but never read anywhere in the repo. The transformer warns for `pipe`/`space` styles only, so `csv`, the implicit default, and `tsv` reach the generator indistinguishable from `multi`. docs/PROJECT_DESIGN.md §5.1 lists "Collection formats (`csv`, `ssv`, `tsv`, `pipes`, `multi`) -> Query parameter encoding in client". The same applies to 3.x `style: form, explode: false`.
- Trigger: a 2.0 array query parameter with `collectionFormat: csv`, no `collectionFormat`, or `collectionFormat: tsv`.
- Repro: `v2/collfmt.yaml` (GET /pets/{id} with query arrays `csvids` (csv), `defids` (none), `tsvids` (tsv), `pipeids` (pipes), `multiids` (multi)):
  ```
  $ $E generate --spec v2/collfmt.yaml --output out/collfmt
  Diagnostics:
    [warning] array query parameter serialized as repeated form values regardless of declared style: The query parameter "pipeids" declares serialization style "pipe", ...
  $ grep -n 'query.Add("\(csv\|def\|tsv\)ids"' out/collfmt/internal/provider/data_source_get_pet.go
  86:  query.Add("csvids", elem.(types.String).ValueString())     # per element -> ?csvids=a&csvids=b, API expects ?csvids=a,b
  91:  query.Add("defids", elem.(types.String).ValueString())
  96:  query.Add("tsvids", elem.(types.String).ValueString())
  ```
  Only `pipeids` is diagnosed; the csv/default/tsv parameters produce a wrong request silently.

<a id="prs-11"></a>

### PRS-11 Swagger 2.0 server URL synthesis emits unusable base URLs without a diagnostic (no `schemes` -> `//host/base`; `basePath` without a leading slash -> `hostbase`)
- Severity: medium
- Category: bug
- Location: pkg/parser/v2.go:163-166 (`buildServers`, `len(schemes) == 0` branch), :197-209 (`composeServerURL`)
- Evidence: reproduced (generated base URL literal); the runtime failure of the generated client is inferred     Confidence: confirmed for the output, likely for the runtime effect
- What: when `host` is set and `schemes` is absent — legal and common in 2.0, where the scheme defaults to the one used to fetch the spec — `composeServerURL` returns a protocol-relative URL (`"//" + host + basePath`). A warning exists for the opposite case (schemes without host) but not this one. `basePath` is concatenated verbatim, so `basePath: v1` gives `api.example.comv1`. The value becomes the generated client's default `baseURL`, which `net/http` cannot dial (empty scheme).
- Trigger / Repro: `v2/noscheme.yaml` (`host: api.example.com`, `basePath: /v1`, no `schemes`):
  ```
  $ $E generate --spec v2/noscheme.yaml --output out/noscheme       # "Diagnostics:" empty
  $ grep -n 'baseURL: ' out/noscheme/internal/client/client.go
  188:  baseURL:     "//api.example.com/v1",
  ```
  `v2/scalars.yaml` (`basePath: v1`, `schemes: https` as a scalar): `baseURL: "//api.example.comv1"`; the only diagnostics are two identical `Invalid schemes value` warnings (the key is read twice, v2.go:61 and :139), nothing about the URL.

<a id="prs-12"></a>

### PRS-12 Keywords beside a `$ref` are dropped without a diagnostic, including in OpenAPI 3.1 where they must apply (`readOnly`, `writeOnly`, bounds, `deprecated`, extra `properties`)
- Severity: medium
- Category: silent-drop
- Location: pkg/parser/v30.go:1142-1265 (`convertSchema` stores `Ref` and all siblings side by side, for 3.0 and 3.1 alike); pkg/parser/validate.go (no sibling check in any validator); consumer pkg/transformer/from_parser.go:421-460 (`resolveSchemaRef` replaces the holder by the target; only `mergeSiblingDescription` carries anything over, and only when the target has no description)
- Evidence: reproduced     Confidence: confirmed
- What: neither version-specific behaviour is implemented or surfaced. In 3.0 siblings are formally ignored, so dropping is permitted but should be diagnosed under the fail-loud rule; in 3.1 (JSON Schema 2020-12) siblings are ordinary constraints and `{$ref: X, readOnly: true}` / `{$ref: X, description: ...}` is the idiomatic replacement for the 3.0 `allOf: [{$ref: X}]` wrapper. `ConvertV31` reuses the 3.0 converter and the output is byte-identical between the two versions.
- Trigger: any 3.1 property written as `$ref` plus constraints.
- Repro: `v3/siblings.yaml` (3.1.0). `Pet.properties` includes
  `plain_ro: {type: string, readOnly: true}`, `owner_id: {$ref: '#/components/schemas/Name', readOnly: true}`, `name: {$ref: Name, description: sibling desc, minLength: 3, maxLength: 5}`, `legs: {$ref: Count, minimum: 1, maximum: 8, deprecated: true}`, `home: {$ref: Address, properties: {zip: {type: string}}, required: [street]}`:
  ```
  $ $E generate --spec v3/siblings.yaml --output out/siblings        # rc=0, "Diagnostics:" empty
  "plain_ro": schema.StringAttribute{Computed: true}
  "owner_id": schema.StringAttribute{MarkdownDescription: "target desc", Optional: true, Computed: true, PlanModifiers: ...RequiresReplace()}   # readOnly lost: writable + sent on create
  "name":     schema.StringAttribute{MarkdownDescription: "target desc", Required: true, ...}        # no LengthBetween(3,5); sibling description lost
  "legs":     schema.Int64Attribute{Optional: true, Computed: true, ...}                             # no Between(1,8), no DeprecationMessage
  "home":     SingleNestedAttribute{... "street" ...}                                                # "zip" missing
  ```
  `v3/siblings30.yaml` (same file with `openapi: 3.0.3`) produces the identical schema, also with no diagnostic.

<a id="prs-13"></a>

### PRS-13 Circular-reference detection is roughly cubic in the number of mutually-referencing schemas (2 minutes of CPU for a 320 KB spec)
- Severity: medium
- Category: robustness
- Location: pkg/parser/circular.go:123-172 (`checkRef`: a fresh `canReach` walk, plus `targetIsCyclic`, for every distinct ref string), :247-281 (`reachState.walkChildren` calls `ResolveLocalRef` for every `$ref` edge it crosses); pkg/parser/version.go:223-235 (`findMapEntry` is a linear scan, so each resolution into `components.schemas` costs O(#schemas)); invoked unconditionally from `ConvertV2`/`ConvertV30`/`ConvertV31`
- Evidence: reproduced     Confidence: confirmed
- What: the `nonCircular` cache only helps acyclic targets ("Cache the ref as non-circular only when its target is acyclic"); for a strongly connected schema graph every one of the N refs triggers an O(N)-node walk whose every edge performs an O(N) key scan. There is no time budget or context cancellation, and `Limits` (MaxDepth/MaxMemoryBytes) do not bound it.
- Trigger: a large domain model in which most schemas reach each other (Stripe/GitHub/MS-Graph-style specs), or a hostile spec — a few hundred KB is enough to pin a CPU for minutes; ~1 MB for roughly an hour by extrapolation.
- Repro: synthetic specs `val/perf{250,500,1000}.yaml` (N object schemas, each with three `$ref` properties to pseudo-random other schemas, N/2 GET operations). Stage timings from a throwaway test in a scratch copy of the repo (`LoadFile` -> `DetectCircularSchemaRefs` -> `ConvertV30` -> `Validate`):
  ```
  N=250  load=8.7ms  detectCircular=2.04s   convert(incl. its own detect)=2.10s   validate=24ms
  N=500  load=39ms   detectCircular=16.8s   convert(incl. its own detect)=22.1s   validate=83ms
  ```
  (x8 per doubling), and end to end:
  ```
  $ /usr/bin/time -f '%es %MKB' $E generate --spec val/perf1000.yaml --dry-run >/dev/null
  122.39s 61364KB          # 1000 schemas, 321 KB of YAML
  ```

<a id="prs-14"></a>

### PRS-14 Keyword/type validation never descends into response bodies, response headers or media-type examples
- Severity: medium
- Category: gap
- Location: pkg/parser/validate.go:549-552 (`add("response", key, key, named)` registers the child object type as `"content"`, `"headers"`, `"links"` instead of `mediaType`/`header`/`link`), :546-548 (`mediaType|examples` -> `"examples"` instead of `example`); compare :525 (`requestBody|content` -> `mediaType`) and :541-545
- Evidence: reproduced     Confidence: confirmed
- What: `childDescTable` gives response children object-type names that exist neither in `knownKeys` nor as parents in the table, so `validateUnsupportedKeywords` and `validateSchemaTypes` stop at the response. An unknown `type`, a 3.0 `type: [..]` array, or an unknown keyword is reported in a request body but not in a response body, although response schemas are what most generated attributes come from. The Swagger 2.0 non-body parameter `type` is likewise never checked (object type `parameter`, not `schema`).
- Trigger / Repro: `val/resp_schema.yaml` has the same typo'd schema (`type: strng`, `bogusKeyword: 1`) in the request body and in the 200 response body, plus `X-Rate: {schema: {type: intger}, bogusHeaderKey: 1}` and `bogusMediaKey: 1` in the response:
  ```
  Diagnostics:
    [info] Unsupported keyword: schema object does not support "bogusKeyword".
    [warning] Unsupported schema type: schema type "strng" is not a recognized JSON Schema primitive type.
  ```
  Exactly one of each (the request-body occurrence); the response body, header and media-type occurrences are silent.

<a id="prs-15"></a>

### PRS-15 Swagger 2.0 body/formData parameters bypass required-field validation: a nameless formData parameter generates an attribute named `""`
- Severity: medium
- Category: bug
- Location: pkg/parser/v2.go:390-403 (`parseOperation` moves body/formData parameters out of `op.Parameters` into a synthesized `RequestBody`), :521-533 (`buildFormDataContent`: `formSchema.Properties[p.Name] = schema` with no check on `p.Name`); pkg/parser/validate.go:138-140 (`checkOperation` validates `op.Parameters` only)
- Evidence: reproduced     Confidence: confirmed
- What: `checkParameter` ("Parameter ... is missing the required 'name' field") runs over `op.Parameters`, which by then no longer contains the body/formData parameters. A formData parameter without `name` therefore becomes the form-schema property `""` and nothing reports it. The same blind spot lets a second `in: body` parameter be dropped silently (`buildBodyContent` takes the first one with a schema and `break`s).
- Trigger / Repro: `rob3/form_noname.yaml` (POST /pets with `parameters: [{in: formData, type: string}, {name: f, in: formData, type: file}, {name: g, in: formData}]`):
  ```
  $ $E generate --spec rob3/form_noname.yaml --output out/form_noname      # rc=0; only an unrelated warning about "g"
  $ grep -o 'Attributes: map\[string\]schema.Attribute{"": schema.StringAttri' out/form_noname/internal/provider/resource_pet.go
  Attributes: map[string]schema.Attribute{"": schema.StringAttri
  $ cd out/form_noname && GOFLAGS=-mod=mod go mod tidy && go build ./... && go test ./internal/provider/ -run Schema
  --- FAIL: TestPetResourceSchemaValidation
      "" at schema path "" is an invalid attribute/block name. Names must only contain lowercase alphanumeric characters ...
  ```
  `rob3/two_bodies.yaml` (two `in: body` parameters): rc=0, zero diagnostics, the second body is discarded.

<a id="prs-16"></a>

### PRS-16 Swagger 2.0 non-body parameters and headers lose every validation keyword except `enum`/`default`
- Severity: low
- Category: silent-drop
- Location: pkg/parser/v2.go:765-790 (`parameterSchemaFromType`, used by `parseParameter` :700 and `parseHeader` :1152)
- Evidence: reproduced (throwaway test in a scratch copy of the repo)     Confidence: confirmed
- What: 2.0 puts `minimum`, `maximum`, `exclusiveMinimum/Maximum`, `multipleOf`, `minLength`, `maxLength`, `pattern`, `minItems`, `maxItems`, `uniqueItems` directly on the parameter object. `parameterSchemaFromType` copies only `type`, `format`, `items`, `enum`, `default`; the rest never reach `Parameter.Schema`, and because `knownKeys[Version2_0]["parameter"]` whitelists those keys there is no "unsupported keyword" diagnostic either. The 3.x converter keeps the same constraints (they sit under `schema`). Impact is currently masked because the transformer reads only type/items/style from parameters, which is why this is low.
- Trigger / Repro: `{name: region, in: query, type: string, minLength: 2, maxLength: 8, pattern: '^[a-z]+$'}`, `{name: weight, in: query, type: integer, minimum: 1, maximum: 50, multipleOf: 5}`, `{name: tags, in: query, type: array, items: {type: string}, minItems: 1, maxItems: 3, uniqueItems: true}` through `ConvertV2` + `Validate`: zero diagnostics, and
  ```
  param region: minLength=<nil> maxLength=<nil> pattern="" ...
  param weight: min=<nil> max=<nil> multipleOf=<nil> ...
  param tags:   minItems=<nil> maxItems=<nil> unique=false
  ```

<a id="prs-17"></a>

### PRS-17 Swagger 2.0 converter silently ignores wrong-typed `allOf`/`oneOf`/`anyOf`/`prefixItems`
- Severity: low
- Category: silent-drop
- Location: pkg/parser/v2.go:888-908 (`parseSchemaComposite`, `forEachSeq` only acts when the node is a `*SequenceNode`); also :923-931 (`unevaluatedProperties` of any other shape is dropped)
- Evidence: reproduced (throwaway test in a scratch copy)     Confidence: confirmed
- What: a non-sequence composition keyword is skipped with no diagnostic in the 2.0 path, whereas the 3.x path warns (`schema list has unexpected type`, v30.go:1361). `Validate` has no check for it either.
- Trigger / Repro: `definitions: {D: {type: object, allOf: {type: object}, properties: {kind: {type: string}}}}` through `ConvertV2` + `Validate`: `len(D.AllOf) == 0`, zero diagnostics mentioning `allOf`.

<a id="prs-18"></a>

### PRS-18 `Validate` accepts several invalid constructs that later stages silently mis-handle
- Severity: low
- Category: gap
- Location: pkg/parser/validate.go:80-108 (`checkParameter`: only presence of `name`/`in` and `required` for path params), :126-144 (`checkOperation`), :47-63 (`Validate`: no operationId, response-code or path-template checks)
- Evidence: reproduced     Confidence: confirmed
- What / Repro (each exits 0 with no parser diagnostic):
  - duplicate `operationId` (`val/dup_opid.yaml`: `GET /pets/{id}` and `GET /owners/{id}` both `getPet`) — operationId is the naming key for every construct;
  - an `in` value outside `path|query|header|cookie` (`rob2/param_in_bad_30.yaml`: `in: body` in a 3.0 spec) — the `{id}` template parameter is then undeclared, which is not checked either;
  - response keys that are not a status code, range or `default` (`rob2/resp_code_weird_30.yaml`: `999`, `abc`);
  - an empty `$ref: ''` (`rob/ref_empty_30.yaml`) resolves to the document root in `localRefResolver.resolve` and is accepted;
  - `$anchor`-style refs (`$ref: '#pet'`, valid 3.1) are the opposite case: rejected with the misleading `Invalid JSON Pointer: JSON Pointer must be empty or start with '/', got "pet"` rather than an "anchors are not supported" message.

<a id="prs-19"></a>

### PRS-19 Recursive schemas reached through a file `$ref` are truncated with no diagnostic
- Severity: low
- Category: silent-drop
- Location: pkg/parser/circular.go:186-204 (`DetectCircularSchemaRefs` scans only the entry document root), :206-211 (`isLocalSchemaRef` accepts only `#/components/schemas/` and `#/definitions/` prefixes); pkg/parser/ref_file.go:261-273 (`resolveTyped` never runs cycle detection / `markCircularSchemaRefs` on referenced documents)
- Evidence: reproduced     Confidence: confirmed
- What: for a same-document cycle the pipeline reports `[info] Circular schema reference` and `[info] recursive schema truncated: Schema "Pet" is recursive. It is expanded 2 level(s) deep ...` (`rob/ref_self_30.yaml`). The identical recursion inside a referenced file is cut the same way but nothing is reported, so the user is not told that nested levels are unmanaged.
- Trigger / Repro: `mf/openapi.yaml` + `mf/sub/schemas.yaml` (`Pet.parent: {$ref: '#/Pet'}`, `Pet.friends.items: {$ref: 'schemas.yaml#/Pet'}`, `Owner.pets.items: {$ref: '#/Pet'}`):
  ```
  $ $E generate --spec mf/openapi.yaml --dry-run | grep -c 'recursive\|Circular'
  0
  ```
  while the generated `parent` attribute is expanded a fixed number of levels and `friends` degrades to `DynamicAttribute`.

<a id="prs-20"></a>

### PRS-20 The standard discriminator pattern is reported as a "Circular schema reference", depending on document order
- Severity: low
- Category: bug
- Location: pkg/parser/circular.go:61-64 and :82-88 (`isBareRef`: any scalar that looks like `#/components/schemas/X` is a ref unless its key is in `literalSchemaScalarKeys`; `discriminator.mapping` values are keyed by arbitrary discriminator values, so they always qualify), :133-139 (ref-string caches make the outcome depend on which occurrence is visited first)
- Evidence: reproduced     Confidence: confirmed
- What: `Pet.discriminator.mapping: {dog: '#/components/schemas/Dog'}` with `Dog: {allOf: [{$ref: Pet}, ...]}` is not a recursive data structure, but the detector treats the mapping value as a `$ref` edge from `Pet` to `Dog`, finds the way back through `allOf`, emits the Info and puts `#/components/schemas/Dog` in the circular set, so every `$ref` to `Dog` is marked `Opaque`. If a genuine `$ref` to `Dog` is visited first it is cached as non-circular and the mapping occurrence is skipped, so the same spec with sections reordered gives a different diagnostics list and different `Opaque` flags.
- Trigger / Repro: `v3/discmap.yaml` (paths, then `Kennel {resident: {$ref: Dog}}`, `Pet` with mapping, `Dog`): no "Circular" diagnostic. `v3/discmap_reordered.yaml` (identical content, `components` before `paths`, `Kennel` last):
  ```
  [info] Circular schema reference: Schema $ref "#/components/schemas/Dog" resolves back to itself or an ancestor schema, forming a cycle.
  ```
  (No change in the generated schema was observed in this small case; the impact seen is the misleading, order-dependent diagnostic and marking.)

<a id="prs-21"></a>

### PRS-21 Converter diagnostics identify neither the field path nor the location, and contradict themselves
- Severity: low
- Category: robustness
- Location: pkg/parser/v30.go:38-41 (`warnTypeMismatch`), :1137, :1361; callers pass only a generic field word ("schema", "schema list", "schemas")
- Evidence: reproduced     Confidence: confirmed
- What: `warnTypeMismatch` always prints `expected a mapping or sequence, got %T` whatever was actually expected, leaks Go type names, and names the field only generically. Since the CLI drops `SourceLocation`, the user cannot find the offending node.
- Trigger / Repro: `rob/items_seq_30.yaml` (`tags: {type: array, items: [{type: string}]}`):
  ```
  [warning] schema has unexpected type: expected a mapping or sequence, got *parser.SequenceNode
  ```
  ("expected ... a sequence, got a sequence"; no property name, no line). `rob/allof_map_30.yaml` (`allOf: {type: object}`): `schema list has unexpected type: expected a mapping or sequence, got *parser.MapNode`.


## Not reviewed in this area

- All seven assigned files were read in full (`v2.go`, `v30.go`, `v31.go`, `validate.go`, `circular.go`, `ref_file.go`, `ref_local.go`).
- Not exercised by experiment (read only, nothing suspicious found): OAuth flow conversion details (v2 `parseOAuthFlows`, v30 `convertOAuthFlows`), `links`/`callbacks` conversion beyond malformed-input panics, `xml` objects, the `Budget`/`Limits` paths (depth/memory exhaustion diagnostics), JSON-format entry specs (all probes were YAML), Windows-style paths in file refs (Linux host: a backslash path is just an unknown file name and is reported), the 100-document and 50 MiB caps of the file resolver (only the missing regular-file/read-size guard was tested).
- The `/api/v1/validate` HTTP endpoint and the MCP server were not driven directly; the inline (no-resolver) code path was exercised through `ConvertV30` + `Validate` in a throwaway test instead.
- Robustness: about 230 malformed-spec variants (wrong-typed/null nodes across schemas, parameters, request bodies, responses, components, security, servers, tags; 2.0, 3.0 and 3.1) were run through `eidos generate --dry-run`; none panicked.
- Out of scope by assignment and not audited: the YAML/JSON lexer (`lexer.go`, `spec.go`, `flow.go`, `helpers.go`, `version.go`, `limits.go`). One thing noticed in passing for that reviewer: a flow sequence on the line after a key (`Pet:\n      [a, b]`) reached the converter as a `*parser.ScalarNode` (`rob/schema_seq_30.yaml`).
