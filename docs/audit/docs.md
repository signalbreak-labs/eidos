# Audit findings — Documentation accuracy

Part of the [Eidos audit register](../AUDIT_FINDINGS.md) (summary, index and cross-cutting findings live there). Tracking only — nothing here has been fixed.

- Scope: `README.md`, `AGENTS.md`, `CONTRIBUTING.md`, `SECURITY.md`, `CHANGELOG.md`, `docs/*.md`, CLI help
- Review status: complete (two reviewers); a few sections of `docs/PROJECT_DESIGN.md` and behavior claims in `docs/usage.md` remain unchecked (listed at the end of the area file)
- Lead check: Every entry the first reviewer had left as likely/uncertain was settled by the second. Lead independently reproduced the `writeOnly` documentation mismatch (a `writeOnly: true` property is generated as an ordinary Optional+Computed attribute, with no `_wo` argument).
- Findings: 32 (plus 5 recorded here that duplicate a finding in another area)

Paths such as `$S/...` and `$W/...` in reproductions are the reviewer's throwaway work directories, not part of the repository; the triggering spec fragment and the observed output are quoted inline.

## Reviewer's method notes

Scope: prose documentation (`README.md`, `AGENTS.md`, `CONTRIBUTING.md`, `SECURITY.md`, `docs/usage.md`, `docs/PROJECT_DESIGN.md`, `docs/standards.md`, root `generator.yaml`, templates, `pkg/*/doc.go`, CLI help).

**Status: complete for the assigned scope (two passes).** Pass 1 (`work/docs`) was stopped early; pass 2 (`work/docs-2`) settled every `likely`/`uncertain` entry (each now carries a `Verification (docs-2):` bullet; refuted parts are marked REFUTED), read PROJECT_DESIGN.md 1400–3337 including §23 and §1.1, CHANGELOG.md, and the remaining usage.md sections, and added new findings (merged into the severity sections below). The final "Not covered" section lists what is still unchecked.

Conventions: `$E` = the prebuilt CLI (`scratchpad/bin/eidos`), `$W` = the scratch dir (`scratchpad/work/docs` for pass 1, `scratchpad/work/docs-2` for pass 2). All commands were run from the repo root; nothing in the repo was modified.

Counts: 0 critical, 3 high, 17 medium, 17 low.

---

**High**

**Medium**
**Low**
**Verified accurate (no finding)**

## Findings

<a id="dcs-01"></a>

### DCS-01 `ephemeral_resource_overrides.result_fields` is documented as "Output fields exposed by the ephemeral resource" but is never read by generation (silent no-op); overrides naming a non-existent operation silently create dead scaffolded actions/functions
- Severity: high
- Category: docs / silent-drop
- Location: docs/usage.md:599-620 (example with `result_fields: [{name: access_key_id, type: string, sensitive: true}]`; ":620 `result_fields` | Output fields exposed by the ephemeral resource"); docs/PROJECT_DESIGN.md:1796-1815 (§8.8 "Explicit configuration" example declaring four `result_fields`); code `pkg/config/config.go:494` (field), only other non-test reference `pkg/generator/config_generator.go:376/682` (the starter-config *writer*)
- Evidence: reproduced     Confidence: confirmed
- Verification (docs-2): `grep -rn ResultFields --include=*.go pkg cmd | grep -v _test` → only the struct field and `config_generator.go` (which emits it). Nothing in `pkg/api` or `pkg/transformer` consumes it. Repro with a **matching** operation:
  ```
  # eph.yaml: provider {name: mycloud, version: 0.1.0}
  # ephemeral_resource_overrides: [{operation: createToken, name: temporary_credential,
  #   result_fields: [{name: access_key_id, type: string, sensitive: true}]}]
  $E generate --spec test/specs/ephemeral-resources.yaml --config eph.yaml --output $W/eph-out   # no warnings
  grep -n access_key_id $W/eph-out/internal/provider/ephemeral_temporary_credential.go           # nothing
  → schema is {"expires_in","name","token","ttl_seconds"} — spec-derived only; the declared field is silently dropped
  ```
  With a non-matching operation the override creates a new ephemeral whose result schema is empty (hence the original "declares no attributes" warning): `result_fields` cannot rescue it. A user following the docs to expose an output gets no attribute and no diagnostic — a fail-loud violation as well as a docs error.
- Same run family — **original lead REFUTED in part, corrected by docs-2:** `action_overrides` (`operation: rebootServer`) and `function_overrides` (`operation: ipLookup`) entries whose operation is absent from the spec are *not* ignored. `pkg/api/handler.go:1060-1100` appends a fresh construct (`actionFromOverride`/`functionFromOverride`), and `$E generate --spec test/specs/mycloud-pets.yaml --config act.yaml --output $W/act-out` produces `action_reboot_server.go` (Invoke → `AddError("Generated provider scaffold", "Invoke is not wired to a remote API endpoint.")`) and `function_ip_lookup.go` (scaffold). What remains true: this happens with **no generation-time diagnostic** (stderr shows only the unrelated import/list-pairing lines), unlike the ephemeral case above (Warning) and an unmatched `resource_overrides` entry (Warning "did not match"). A typo in an action override's `operation` silently yields a dead action in the provider. The previous reviewer's "silent no-op" reading came from filtering indented summary lines out of the dry-run output.
- Original lead text (kept for history):
- What: running the documented block produced an ephemeral resource whose open is scaffolded "because its result schema declares no attributes". Either `result_fields` does not populate the result schema, or it is dropped when the override's `operation` (`generateTemporaryCredentials`) is absent from the spec — I ran it against `mycloud-pets.yaml`, which has no such operation.
- Repro: usage.md:599 block + minimal provider header, `$E generate --spec test/specs/mycloud-pets.yaml --config <snippet> --dry-run`
  ```
  warning: Ephemeral resource "mycloud_temporary_credential" is not wired to a remote API endpoint: The generated Open body is an honest scaffold … because its result schema declares no attributes, so the open response would populate no ephemeral outputs…
  ```
- Follow-up: rerun against `test/specs/ephemeral-resources.yaml` with a matching operationId. Adjacent observation from the same run: the `action_overrides` (usage.md:576, `rebootServer`) and `function_overrides` (:656, `ipLookup`) examples, whose operations also do not exist in that spec, produced **no** "did not match" warning, whereas the `resource_overrides` one did ("resource override did not match any generated resource"). Possible silent no-op for unmatched action/function overrides; not investigated.
- Duplicate of: [XFF-21](transformer-features.md#xff-21) — same root cause; kept here for its additional evidence, not counted separately.

<a id="dcs-02"></a>

### DCS-02 Spec `writeOnly: true` is documented as auto-generating a `<name>_wo` write-only argument; it is silently rendered as a plain, non-sensitive attribute persisted in state
- Severity: high
- Category: docs / silent-drop (security-relevant)
- Location: docs/PROJECT_DESIGN.md:329 (§5.x: "`writeOnly: true` | `WriteOnly: true` + `Sensitive: true` (Terraform 1.10+) | Renamed to `<name>_wo` with a companion `<name>_wo_version` Int64 attribute"), :1389 (§7.4: "`writeOnly: true` → `WriteOnly: true` + `Sensitive: true` (renamed to `<name>_wo` …)"), :2000-2003 (§8.10 "**Automatic detection**: Any request body property with `writeOnly: true` → Write-only argument on the resource"). Code: `pkg/transformer/from_parser.go:967` copies `writeOnly` into `SchemaSpec.WriteOnly`, but nothing turns it into `ir.AttributeIR.WriteOnly` — the only setters are the `write_only_attributes` override (`pkg/transformer/override.go:1475, :1490`) and `writeonly.go:50`, which runs only on attributes already flagged (`isWriteOnly` returns `attr.WriteOnly`, `writeonly.go:115-119`). `SchemaSpec.WriteOnly` is otherwise read only for the `detected` count (`pkg/api/handler.go:697`) and ephemeral heuristics.
- Evidence: reproduced     Confidence: confirmed
- Repro (minimal CRUD spec in `$W/wo2.yaml`; request schema has `note: {type: string, writeOnly: true}`):
  ```
  $E generate --spec $W/wo2.yaml --output $W/wo2-out        # no diagnostic about write-only
  grep -o '"note[a-z_]*": schema.StringAttribute{[^}]*}' $W/wo2-out/internal/provider/resource_thing.go
  → "note": schema.StringAttribute{Optional: true, PlanModifiers: …}        # not WriteOnly, not Sensitive, not renamed
  $E generate --spec $W/wo2.yaml --dry-run | grep -i write  → "Write-only attributes:0"
  # Same attribute via the override path works:
  resource_overrides: [{operation: createThing, write_only_attributes: [{name: note}]}]
  → "note_wo": schema.StringAttribute{Optional: true, Sensitive: true, WriteOnly: true, …}
  ```
  `test/specs/complex-polymorphism.yaml` (the only reference spec with `writeOnly: true`, property `secret`) also yields no `_wo`/`WriteOnly` attribute. Impact: an API field the spec marks as never-returned (typically a password/secret) is stored in Terraform state and plan output in plain text unless its name happens to trip the secret-name heuristic, while the design doc tells users it is handled as a Terraform 1.10 write-only argument. This also violates the AGENTS.md fail-loud rule (no diagnostic). usage.md documents only the override path (`:502`), so it is not wrong, but it does not warn that the spec keyword is ignored.
- Related, same table (low): PROJECT_DESIGN.md:340 says `format: "password"` sets `Sensitive: true` only for ephemeral-resource and write-only attributes, "not for regular resource attributes"; in the same repro a managed-resource property `pw: {type: string, format: password}` renders `Sensitive: true`. And `deprecated: true` (documented at :282/:348 as `DeprecationMessage`) produced no `DeprecationMessage` on the managed-resource attribute `old` in the same run.

<a id="dcs-03"></a>

### DCS-03 Documented `--dynamic-release` flow produces a workflow that cannot regenerate: `spec_path` does not default to `spec.yaml`, and the written `generator.yaml` has no `spec.path`
- Severity: high
- Category: docs / bug
- Location: docs/usage.md:915 (`spec_path` "… (defaults to `spec.yaml` when empty)"), :1280-1310 ("ask eidos to generate it … `eidos generate --spec ./api.yaml --output . --force --dynamic-release`"; "keeping the default branch to just the spec and the committed build scaffolding"); `pkg/config/config.go:715-718` (struct comment repeats "Defaults to spec.yaml when empty"). Code: `pkg/generator/build_files.go:627-635, :709` (`run: eidos generate --config generator.yaml --skip-build --output . --force[[ if .SpecPath ]] --spec [[ .SpecPath ]][[ end ]]` — an empty `spec_path` appends **no** `--spec`, it does not default to `spec.yaml`).
- Evidence: reproduced     Confidence: confirmed
- What: with `spec_path` unset (the documented default), the generated workflow relies on `spec.path` inside `generator.yaml`. But the `generator.yaml` that `eidos generate` writes contains no `spec:` section, and the one `eidos generate-config` writes records the **absolute local path** of the spec (e.g. `path: /Users/<user>/…/mycloud-pets.yaml`), which does not exist on the CI runner. Either way the workflow's regenerate step fails on its first run.
- Repro (scratch dir, spec placed at the documented default name):
  ```
  cp test/specs/mycloud-pets.yaml $W/dyn3/spec.yaml; cd $W/dyn3
  $E generate --spec ./spec.yaml --output . --force --dynamic-release        # rc=0
  grep -n '^spec:' generator.yaml                                           # nothing
  grep -n 'eidos generate' .github/workflows/regenerate-and-release.yml
  → 70: run: eidos generate --config generator.yaml --skip-build --output . --force
  rm -rf internal docs examples      # simulate the clean default branch the workflow expects
  $E generate --config generator.yaml --skip-build --output . --force
  → --spec is required (or set spec.path in the generator.yaml passed via --config)
  $E generate-config --spec test/specs/mycloud-pets.yaml --output gc.yaml; grep -A1 '^spec:' gc.yaml
  → path: test/specs/mycloud-pets.yaml
  ```
  (The same absolute-path behaviour explains the root sample `generator.yaml:231` noted above.) Related: `--only-build --dynamic-release` also emits a `.gitignore` (6 files, not the "exactly the four scaffolding files" of usage.md:1215), which the workflow's own header lists among the files to commit.


<a id="dcs-04"></a>

### DCS-04 Documented provider layout lists files the generator never emits (`model_<name>.go`, `internal/protocol/value_mappers*.go`), and the "explicit protocol layer" claim has nothing behind it
- Severity: medium
- Category: docs
- Location: docs/usage.md:1099, 1110-1112 (layout tree); docs/PROJECT_DESIGN.md:937-938, 941 (dry-run sample), 1416, 1426-1427, 1436, 2138, 2705, 2717-2718; docs/PROJECT_DESIGN.md:102 ("the gRPC-based protocol layer (Protocol v6 / v5)"), :173 (principle 3: "generate explicit gRPC protocol layer code (not just framework delegation)"), :236-237 (architecture diagram: "Protocol", "Models")
- Evidence: reproduced     Confidence: confirmed
- Verification (docs-2): `examples/mycloud-provider/main.go` only parses `--debug/--protocol-version/--version` and calls `tf5server.Serve(address, providerserver.NewProtocol5(provider.New()))` / the v6 equivalent — pure framework delegation; no package under `internal/` implements `tfprotov5`/`tfprotov6` server interfaces. The "explicit gRPC protocol layer" claim is confirmed false.
- What: the docs describe `internal/provider/model_<name>.go`, `internal/protocol/value_mappers.go` and `internal/protocol/value_mappers_test.go` as part of every generated provider. The generators exist (`pkg/generator/model.go:16` `ModelFile`, `pkg/generator/mapper.go:14` `ValueMappersFile`) but their only callers are tests (`pkg/generator/tests_test.go:449-450`, `mapper_test.go`, `model_test.go`). The production file set never includes them.
- Trigger: a user or contributor reading the layout looks for the model/protocol packages, or relies on the "self-contained, auditable protocol layer" claim.
- Repro:
  ```
  $E generate --spec test/specs/mycloud.yaml --output $W/out
  find $W/out -type f | grep -c 'model_'     # 0
  find $W/out -type f | grep -c 'protocol'   # 0
  grep -rn 'ModelFile(\|ValueMappersFile(' --include=*.go . | grep -v 'func '   # only *_test.go
  ```
  The same holds for the checked-in `examples/mycloud-provider/` (file list identical to the fresh output).
- Also in the same layout tree (usage.md:1076-1129), files that **are** emitted but are not listed: `.eidos-generated.json`, `internal/provider/*_remote_test.go` (resources, data sources, actions, list resources), `internal/provider/testing_helpers_test.go`, `internal/client/{auth,client,logging}_test.go`, `examples/list-resources/<name>/list.tfquery.hcl`.
- Also observed as: [RES-26](gen-resource.md#res-26).

<a id="dcs-05"></a>

### DCS-05 `.eidos-generated.json` bookkeeping manifest and `--force` stale-file deletion are undocumented
- Severity: medium
- Category: docs
- Location: docs/usage.md:101 (`--force` row: "Overwrite an existing `generator.yaml` … or overwrite generated provider files in write mode"), :118-121, :1076-1129; code `pkg/generator/recorder.go:70-75`, `:699` (`manifestName = ".eidos-generated.json"`)
- Evidence: reproduced (file is written) / read-only (deletion behavior)     Confidence: confirmed that it is undocumented in usage.md, PROJECT_DESIGN.md lines 1–1400, README, AGENTS; the string `eidos-generated.json` appears in none of `docs/*.md`, `README.md`, `AGENTS.md`, `CHANGELOG.md`
- What: write mode drops a manifest at the output root, and per `recorder.go:70-75` "when opts.Force is set, deletes the files a previous write-mode run recorded that the current run no longer produces". The docs describe `--force` only as "overwrite". A user is not told that `--force` can delete files, nor that the manifest must be kept/committed for that cleanup to work. It is also absent from the dry-run list (205 planned vs 206 written), which the code comment says is deliberate but the docs do not.
- Repro: `diff <(dry-run file list) <(find $W/out -type f)` → the only extra file is `.eidos-generated.json`.

<a id="dcs-06"></a>

### DCS-06 `POST /api/v1/validate` example request in usage.md returns `valid: false`
- Severity: medium
- Category: docs
- Location: docs/usage.md:183-214 (`"config": "provider:\n  name: mycloud\n"`); code `pkg/config/config.go` `Validate` ("provider.version is required")
- Evidence: reproduced     Confidence: confirmed
- What: the example body's embedded config omits `provider.version`, which `Validate` requires (usage.md:410 itself marks `version` as "**Required.**").
- Repro:
  ```
  $E api --port 18431 &
  curl -s -X POST http://127.0.0.1:18431/api/v1/validate -H 'Content-Type: application/json' -d @req_usage.json
  → "valid": false,
    "diagnostics": [{"severity":"error","summary":"Invalid generator.yaml config","detail":"provider.version is required"}]
  ```
  The equivalent example in PROJECT_DESIGN.md:1038 includes `version: 0.1.0` and returns `valid: true`.
- Also observed as: [API-17](surface-api.md#api-17).

<a id="dcs-07"></a>

### DCS-07 Config keys the code accepts and acts on are missing from the `generator.yaml` reference (`sign_release`, `limits.*`, `provider.namespace`); the "Top-level fields" list is incomplete
- Severity: medium
- Category: docs
- Location: docs/usage.md:366-391 (top-level field list), :404-416 (`provider` table); code `pkg/config/config.go:73` (`sign_release`), `:80` (`go_module`), `:85` (`max_recursion_depth`), `:89` (`limits`), `:203` (`provider.namespace`), `pkg/config/limits.go:15-37`
- Evidence: read-only (grep counts) + reproduced (starter config emits `sign_release: true`)     Confidence: confirmed
- What:
  - `sign_release` — 0 mentions in usage.md. Per the struct comment it is **default-on** GPG signing of release artifacts ("Operators enabling signed releases must configure GPG_PRIVATE_KEY and GPG_PASSPHRASE repository secrets"; `false` is the opt-out). `eidos generate-config` writes `sign_release: true` into every starter config, so users see a key the reference does not explain.
  - `limits.max_schema_size_bytes`, `limits.warn_schema_size_bytes`, `limits.max_description_bytes`, `limits.max_docs_file_bytes` — 0 mentions in usage.md or PROJECT_DESIGN.md. These make generation **fail** (schema over 60 MiB default; docs file over 500000 bytes in write mode) and can truncate descriptions.
  - `provider.namespace` — 0 mentions in usage.md; controls the registry address in the generated README/build scaffolding, falling back to the owner segment of `provider.repository`.
  - `go_module` and `max_recursion_depth` have their own sections (usage.md:926, :952) but are absent from the top-level list at :368-391. Decoding is strict (`KnownFields(true)`), so readers treat that list as the complete key set.
- Repro: `$E generate-config --spec test/specs/mycloud.yaml --provider-name mycloud --output $W/mycloud-generator.yaml; grep -n '^[a-z_]*:' $W/mycloud-generator.yaml` → includes `sign_release: true`.
- Also observed as: [CLI-13](surface-cli.md#cli-13).

<a id="dcs-08"></a>

### DCS-08 `list_resource_overrides.resource` is documented as Required, but the code ignores it whenever `operation` is set — and the doc's own examples trigger the "ignored" warnings
- Severity: medium
- Category: docs
- Location: docs/usage.md:624-636 (example sets both `resource: pet` and `operation: listPets`), :640 ("`resource` | string | **Required.** Type name of the matching managed resource."), :438-442 (`resource_overrides` example sets both `schema: Pet` and `operation: createPet`), :531 ("Either `schema` or `operation` is required."); code `pkg/config/config.go` `Validate` (list loop ~L1060-1080: "either operation or resource is required" / "both operation and resource are set; operation takes precedence and resource is ignored"; resource loop ~L975: "both schema %q and operation %q are set; operation takes precedence and schema is ignored")
- Evidence: reproduced     Confidence: confirmed
- What: `resource` is not required (either key suffices; the starter config emits `resource: ""`), and when both are present the documented key is discarded with a warning. The reference never states the precedence for either override kind.
- Repro (each usage.md YAML block prefixed with a minimal `provider:` and run via `$E generate --spec test/specs/mycloud-pets.yaml --config <snippet> --dry-run`):
  ```
  usage.md:624 → warning: list_resource_overrides[0]: both operation and resource are set; operation takes precedence and resource is ignored
  usage.md:438 → warning: resource_overrides[0]: both schema "Pet" and operation "createPet" are set; operation takes precedence and schema is ignored
  ```
- Related lead (code, not verified further): the generator's own diagnostic for unregistered list resources advises "declare the list via a generator.yaml list_resource_overrides entry whose resource names a managed resource", which sits awkwardly next to "resource is ignored" when an operation is also given.
- Duplicate of: [XFF-17](transformer-features.md#xff-17) — same root cause; kept here for its additional evidence, not counted separately.

<a id="dcs-09"></a>

### DCS-09 Root sample `generator.yaml` is stale: 19 config warnings when used, and a machine-specific absolute `spec.path`
- Severity: medium
- Category: docs
- Location: generator.yaml:10-102 (`schema:` + `operation:` on all 7 resource overrides), :151-213 (`resource:` + `operation:` on all 12 list overrides), :231 (`spec.path: test/specs/mycloud.yaml`), :5 (description citing "a documented follow-up in PROJECT_DESIGN §23")
- Evidence: reproduced     Confidence: confirmed (file is tracked: `git ls-files generator.yaml`)
- What: the checked-in sample was written by an older starter generator. Against the current CLI it emits 7 "schema … is ignored" + 12 "resource is ignored" warnings. Its `spec.path` is an absolute path on one developer's machine, so `eidos generate --config generator.yaml` (spec taken from config, as the generate-config hint suggests) breaks on any other checkout. It also differs from current `generate-config` output: current output has no `schema:` on resource overrides, emits `resource: ""`, has no `logging:` block, and adds `sign_release: true`; the spec description text has since changed.
- Repro:
  ```
  $E generate --spec test/specs/mycloud.yaml --config generator.yaml --dry-run 2>&1 >/dev/null | grep -c 'is ignored'   # 19
  ```

<a id="dcs-10"></a>

### DCS-10 PROJECT_DESIGN §5.4 says enum/length/range/pattern/items/const constraints emit no validators; they do
- Severity: medium
- Category: docs
- Location: docs/PROJECT_DESIGN.md:322 ("Enum values are carried in the IR but no enum validator is emitted"), :332-335 (`minLength`/`maxLength`, `minimum`/`maximum` "Only the exclusive forms emit validators", `pattern`, `minItems`/`maxItems` — all "no validator emitted"), :354 (`const`); contradicted by docs/usage.md:1360 and `pkg/generator/internal/schema/standard_validators.go:35-190`
- Evidence: reproduced     Confidence: confirmed
- What: the feature matrix (declared the map of "every major OpenAPI construct") is out of date and contradicts usage.md's Current limitations.
- Repro:
  ```
  $E generate --spec test/specs/constraint-validators.yaml --output $W/cv
  grep -rho '[a-z0-9]*validator\.[A-Z][A-Za-z]*' $W/cv/internal/provider/resource_*.go | sort | uniq -c
  → stringvalidator.OneOf ×4, stringvalidator.LengthBetween, stringvalidator.RegexMatches,
    int64validator.Between ×2, float64validator.Between, listvalidator.SizeBetween,
    listvalidator.ValueStringsAre, boolvalidator.Equals
  ```
- Not checked: PROJECT_DESIGN §8.3 (Plan Modifiers & Validators, line 1593+) probably repeats the stale claim.
- Verification (docs-2): the §8.1 schema-emission table repeats it and adds a second stale row: PROJECT_DESIGN.md:1555 (`Validators` → "custom validators only (see §8.3)") and :1556 (`PlanModifiers` → "Not emitted (see §8.3)"). Plan modifiers are emitted — `examples/mycloud-provider/internal/provider/resource_*.go` carry `stringplanmodifier.UseStateForUnknown` (5 files), and §8.3 itself (:1597-1614) describes `RequiresReplace`/`UseStateForUnknown` emission. (§8.3's own `dependentRequired`/`patternProperties` claims are already recorded by another reviewer.)

<a id="dcs-11"></a>

### DCS-11 Three docs disagree on how nested `oneOf`/`anyOf` render
- Severity: medium
- Category: docs
- Location: docs/usage.md:874-875 ("Nested `oneOf`/`anyOf` compositions … render as Dynamic attributes and emit a warning."); docs/PROJECT_DESIGN.md:133 ("Nested unions render as Dynamic attributes with a fail-loud warning"); versus docs/usage.md:1363 ("render as a typed object with one optional attribute per alternative … and a validator that requires exactly one to be set … This works inside lists, where a Dynamic attribute is not allowed.")
- Evidence: reproduced     Confidence: confirmed
- Verification (docs-2): `$E generate --spec test/specs/nested-unions.yaml --output $W/nested-unions` exits 0 with **no** warning on stderr; `grep -rl DynamicAttribute $W/nested-unions/internal/provider` → nothing; the output instead contains `validators.go` with `UnionVariantValidator` ("exactly one alternative must be set"). So usage.md:1363 and PROJECT_DESIGN.md:2423 are current; usage.md:874-875 and the §1.1 status row at PROJECT_DESIGN.md:133 ("Nested unions render as Dynamic attributes with a fail-loud warning") are stale. Also stale in the same direction: PROJECT_DESIGN.md:2408-2409 (table: `oneOf` inside a request/response body → "Dynamic union").
- What: usage.md contradicts itself within the same file, and the canonical §1.1 status row carries the old behavior.
- Trigger: a user reading the `polymorphism` reference expects `Dynamic` and writes HCL accordingly; the limitations section tells them to write `match = { string = "x" }`.
- Follow-up: `$E generate --spec test/specs/nested-unions.yaml --output …` and inspect the schema.

<a id="dcs-12"></a>

### DCS-12 "Every IR node carries `SourceLocation`" — the IR has no such field
- Severity: medium
- Category: docs
- Location: docs/PROJECT_DESIGN.md:471 (`SourceLocation *SourceLocation` in `SchemaIR`), :474-478 (`type SourceLocation struct`), :841 ("Traceability: every IR node carries `SourceLocation` (file:line) back to the original spec"), :2156 (same claim; line seen via grep only); code `pkg/ir/schema.go:168-169`
- Evidence: read-only (scripted struct diff + grep)     Confidence: confirmed
- What: `grep -rn SourceLocation pkg/ir` finds only a comment at `pkg/ir/schema.go:168-169` explaining the field was removed ("…ever set SourceLocation, and its JSON tag diverged from diagnostics.SourceLocation"). No `ir` type has the field; source locations exist only in `pkg/parser`/`pkg/diagnostics`. One of the five stated reasons for having an IR (§6.11 item 5) is not true of the code.

<a id="dcs-13"></a>

### DCS-13 standards.md says every generated body carries the "not wired" scaffold marker; AGENTS.md/README say data sources, actions, ephemerals and list resources are unwired — all are wired today
- Severity: medium
- Category: docs
- Location: docs/standards.md:69-72 ("Golden tests enforce two generation invariants … Every generated CRUD/action/ephemeral/list/data-source/function body carries an honest "is not wired to a remote API endpoint" scaffold marker. A regression that drops or silently changes this marker is a test failure."); versus AGENTS.md Hard rules ("Resource CRUD bodies with a complete create/read/delete mapping are wired … and make real HTTP calls. Bodies not yet wired … carry the … scaffold marker"), README.md:52-55, docs/usage.md:1357
- Evidence: reproduced     Confidence: confirmed
- Verification (docs-2): `golden_test.go:497-545` explicitly exempts any construct file containing a `.client.<Method>(` call from the marker requirement ("wired to the generated API client, and so legitimately drops the 'not wired' scaffold marker"), so standards.md:69-72 misstates the invariant. Per-file census of `examples/mycloud-provider/internal/provider/` (`.client.` calls vs marker): resources 7/7 wired, data sources 17/17 wired, actions 4/4 wired, list resources 12/12 wired, 0 files with the marker. Fresh runs: `ephemeral-resources.yaml` → both ephemerals wired (0 markers); `provider-functions.yaml` → both functions carry the marker, 0 client calls.
- **Also stale, and worse because it is the canonical hard-rule file:** AGENTS.md:27-33 lists "Bodies not yet wired (data sources, actions, ephemeral resources, list resources, functions, and resources with incomplete mappings)". Only functions and incomplete-mapping resources (plus ephemerals whose open cannot be wired) are unwired today. README.md:52-55 likewise says only "resources with a complete create/read/delete mapping are wired" and lumps the rest under "constructs not yet wired". docs/usage.md:1357 is the only accurate statement.
- What: taken literally, standards.md describes the pre-wiring state where nothing made HTTP calls. A contributor following it would treat a wired body without the marker as a regression.
- Also observed as: [BOD-14](gen-bodies.md#bod-14).

<a id="dcs-14"></a>

### DCS-14 Repo-layout docs omit `pkg/api`, which is the production orchestrator and hosts construct classification
- Severity: medium
- Category: docs
- Location: AGENTS.md "Repo layout" (pipeline diagram `CLI → Parser → Transformer → IR → Generator` and the package bullet list — no `pkg/api`, `pkg/mcp`, `pkg/specsource` entries); docs/PROJECT_DESIGN.md:886-890, :1351-1375 (§7.4 attributes action/ephemeral/list inference to the transformer); code `pkg/transformer/doc.go` ("The production generation path (pkg/api/handler.go, pkg/generator)…"; "the api package classifies these constructs inline in addPathOperations"), `pkg/api/handler.go:3792-3795` (`x-terraform-action`/`-ephemeral`/`-list`/`-function` handling)
- Evidence: read-only     Confidence: confirmed (AGENTS.md omission; location of the extension handling); likely (extent of the §7.4 misattribution — I did not read `handler.go`)
- What: the IR is built in `pkg/api/handler.go` (a file with code past line 4100), not by the CLI calling the transformer directly; the transformer's own package doc says `InferActions`, `InferDataSources`, `InferEphemeralResources` are not on the production path. A contributor following AGENTS.md's layering to change inference would edit the wrong package.
- Verification (docs-2): `pkg/api/handler.go` is 4872 lines and calls ~40 distinct `transformer.*` helpers (e.g. `InferResourceCRUDWithDiagnostics`, `InferListResourcesWithDiagnostics`, `ApplyOverridesWithDiagnostics`, `InferActions`), i.e. it is the orchestrator; action/ephemeral/function classification and per-operation security (`securityRequirementsFromOp`, handler.go:3281-3300) live there. Confidence for the §7.4 misattribution is now confirmed.
- Sub-lead resolved: `NormalizeOperationServers` **is** live (called from `pkg/transformer/from_parser.go:222-223`), so the "no non-test callers" statement in `transformer/doc.go` is wrong for it. `NormalizeOperationSecurity` has only test callers; per-operation security is instead resolved in `pkg/api/handler.go:3281` (`securityRequirementsFromOp`) and `:1612`. So PROJECT_DESIGN.md:1346 ("Security resolution" in `pkg/transformer` `normalizer_*.go`) names dead code as the live implementation.
- Original sub-lead text: PROJECT_DESIGN.md:1347-1348 lists per-operation "Security resolution" and "Server composition (global → path-item → operation) into final `ServerIR` list per operation" as normalizer responsibilities, while `transformer/doc.go` lists `NormalizeOperationSecurity` / `NormalizeOperationServers` as having no non-test callers outside the package (my grep agrees: 0). I did not check for callers inside `pkg/transformer`, so whether those capabilities are live is open.
- Duplicate of: [ARCH-03](../AUDIT_FINDINGS.md#arch-03) — same root cause; kept here for its additional evidence, not counted separately.

<a id="dcs-15"></a>

### DCS-15 List resources with no paired managed resource are generated but never registered — absent from usage.md "Current limitations"
- Severity: medium
- Category: docs
- Location: docs/usage.md:1354-1375 (Current limitations — read in full, no such bullet); docs/PROJECT_DESIGN.md:373, :656-659, :1373-1375 (collection `GET` → list resource, stated unconditionally); README.md:85 ("List resources: 12")
- Evidence: reproduced     Confidence: confirmed
- Verification (docs-2): PROJECT_DESIGN §23 (3202-3337) read in full — no mention of unregistered list resources (`grep -ci 'register'` over §23 → 0). Worse, §23.1 row "Reference corpus barely wired" (PROJECT_DESIGN.md:3218) claims "The mycloud spec wires … 12 list resources; the corpus-wide wired share went … 1→12 list resources" — 5 of those 12 are generated-but-unregistered (diagnostic at `pkg/api/handler.go:4334`), so Terraform can reach only 7.
- What: for the reference spec, 5 of the 12 counted list resources are dead on arrival.
- Repro:
  ```
  $E generate --spec test/specs/mycloud.yaml --dry-run 2>&1 | grep -c 'cannot be registered'   # 5 on stderr (list_members, list_branches, list_commits, list_pull_requests, list_tasks)
  → "…The list resource list_members is still generated, but the provider does not register it and its documentation is suppressed."
  ```
- Same pattern, lower impact: "PATCH … is shadowed by the sibling PUT and not generated" and the `body_`-prefix renaming on path-param/body name collisions are surfaced by diagnostics but not mentioned in usage.md limitations.

<a id="dcs-16"></a>

### DCS-16 `example`/`x-examples`, `externalDocs` and `tags` are documented as driving generated docs/examples but are parsed and discarded; honored extensions are not listed in usage.md
- Severity: medium (raised from low by docs-2)
- Category: docs
- Location: docs/PROJECT_DESIGN.md:349 ("`example` / `x-examples` | Documentation defaults, acceptance test fixtures"), :1467 ("`schema.example` / `x-examples` → example HCL")
- Evidence: read-only (grep)     Confidence: confirmed
- Extension (docs-2), same pattern, confirmed by grep: `externalDocs` and `tags` are documented as driving docs output — PROJECT_DESIGN.md:259-260 ("`tags` … Documentation sections"; "`externalDocs` … Provider/resource documentation links"), :351-352, :1468-1469 ("`externalDocs.url` → 'See Also' sections"; "`tags` → documentation grouping") — but no code outside `pkg/parser` reads `ExternalDocs` or `Tags` (`grep -rn 'ExternalDocs\|\.Tags\b' --include=*.go pkg | grep -v _test | grep -v pkg/parser` → nothing), and every doc template hard-codes `subcategory: ""` (`pkg/generator/docs.go:245,283,339`, `docs_advanced.go:188,228,278,326`). Together with `example`/`x-examples` this is four OpenAPI constructs the §5 feature matrix ("every major OpenAPI construct") presents as mapped that are parsed and discarded with no diagnostic. Severity raised to medium on that basis.
- Also in §7.8 (PROJECT_DESIGN.md, "Timeouts"/"User-Agent" bullets): "The client uses a fixed 30-second default HTTP client timeout" — the 30s/`eidos-generated-client`/3-retry values are only defaults; `client.timeout`/`user_agent`/`retry_max` in generator.yaml override them (`pkg/generator/client.go:92-99`), as usage.md:723-727 says.
- Verification (docs-2): plain `example` is no better: the parser stores it (`pkg/parser/spec.go:530` `Schema.Example`, plus parameter/header/media-type `Example`), but `grep -rn Example --include=*.go pkg/transformer pkg/ir pkg/api pkg/generator` finds no field or read of it outside comments. Example HCL values come from `pkg/generator/example_values.go` (`stringConstraintExample` etc.), which synthesizes placeholders from constraints. So PROJECT_DESIGN.md:349 and :1467 are wrong for both `example` and `x-examples`.
- What: extension literals that do appear in non-test code include `x-terraform-action`, `x-terraform-ephemeral`, `x-terraform-list`, `x-terraform-function`, `x-terraform-force-new`, `x-pagination`, `x-nullable`, `x-collectionFormat`. usage.md documents only `x-terraform-force-new` (:497); the four classification extensions and `x-pagination` appear only in PROJECT_DESIGN; `x-nullable` and `x-collectionFormat` are in no doc. I did not verify how `example` itself is consumed.

<a id="dcs-17"></a>

### DCS-17 AGENTS.md / standards.md hard rule "Go source is emitted only via `astgen`; `text/template` is for text files only" is false: 11 generated Go files come from `text/template`
- Severity: medium
- Category: docs (hard-rule violation by the repo itself)
- Location: AGENTS.md:35-37 ("**Do not reintroduce jennifer.** Go source is emitted only via `pkg/generator/astgen` … `text/template` is for text files only (docs, README, examples, `.tftest.hcl`)"); docs/standards.md:94-100 ("`astgen` is the sole Go-source emission path"; "`text/template` is used only for text files"); docs/PROJECT_DESIGN.md:1398, :2771. Code: `pkg/generator/harness.go:235-260` (`Template` → `text/template`), callers:
  - `pkg/generator/client.go:158-178` → `internal/client/client.go`, `auth.go`, `models.go`, `errors.go`, `retry.go`, `pagination.go` (Go source in `const …GoTemplate = \`package client …\``)
  - `pkg/generator/logging.go:6` → `internal/client/logging.go`
  - `pkg/generator/json_convert.go:23` → `internal/provider/json_convert.go` (`schema.JSONConvertTemplate`, `pkg/generator/internal/schema/json_convert.go:7`)
  - `pkg/generator/client_tests.go:20/28/36` → `internal/client/client_test.go`, `auth_test.go`, `logging_test.go`
- Evidence: read-only (grep)     Confidence: confirmed
- What: the whole generated HTTP client package plus the JSON conversion runtime — the code every wired body depends on — is Go source produced by `text/template`; only `go/format` in the harness keeps it formatted. The rule is stated as a hard rule in the canonical agent file and as a "standard" in standards.md, so either the docs must carve out the client templates or the code violates its own rule. (`json_convert.go` alone was noted in the lead's own audit notes; the six `internal/client/*.go` files and three client test files are not.) No jennifer import remains (only historical comments in `pkg/generator/astgen/astgen.go:3,303`), and every `//nolint` in the repo names a linter and carries a reason (`grep -rn '//nolint' --include=*.go . | grep -v '//nolint:[a-z0-9,]* *// *[^ ]'` → empty).
- Also observed as: [GTD-03](gen-testsdocs.md#gtd-03), [RES-27](gen-resource.md#res-27).

<a id="dcs-18"></a>

### DCS-18 MCP `eidos/generate` has an undocumented `force` argument; without it, writing into an existing directory fails
- Severity: medium
- Category: docs
- Location: docs/usage.md:270-279 (`eidos/generate` parameter table: `spec`, `config`, `output`, `dry_run`, `verify` only); code `pkg/mcp/tools.go:204-209, :274` (`"force": … "Overwrite existing files in output (default false). Without force, a write that would overwrite an existing file fails with a diagnostic"`), `:1006-1017` (`writeProvider(…, force, …)`)
- Evidence: reproduced (`tools/list` over stdio)     Confidence: confirmed
- What: `tools/list` advertises `eidos/generate` with properties `['config','dry_run','force','output','spec','verify']`. usage.md omits `force`, while its own return-value bullet (":282 `would_overwrite` is only meaningful in dry-run (after a forced write the files already exist)") references a forced write the table never explains. An MCP host following the table to regenerate into the same `output` gets a failure and no documented way out. Also: PROJECT_DESIGN.md:1143 says `verify` "runs `go build ./...`"; code (`tools.go:1128-1138`) and usage.md run `go mod tidy` + `go build ./...`. PROJECT_DESIGN.md:1180-1185 output schema for `generate-config` omits `valid`; :1196 "The other four tools" (seven exist).
- Repro:
  ```
  (printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize",…}' '{"jsonrpc":"2.0","method":"notifications/initialized"}' '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'; sleep 3) | $E mcp
  → eidos/generate ['config','dry_run','force','output','spec','verify'] req=['spec']
    eidos/generate-config ['format','include_comments','include_operations','skip_operations','spec']
    eidos/inspect ['config','spec']   eidos/lookup ['operation_id','schema','spec']
    eidos/override-preview ['config','spec'] req=['spec','config']
    eidos/suggest-resources ['config','spec']   eidos/validate-schemas ['config','spec']
  ```
  The other six tools' arguments and required sets match usage.md exactly; `eidos/inspect` actually returns `ephemeral_resources`/`list_resources`/`functions` arrays and the `counts` block as documented (checked with `ephemeral-resources.yaml` and `provider-functions.yaml`).
- Side observation (robustness, not docs): if stdin reaches EOF right after the requests (plain `printf … | eidos mcp`), the server exits without answering any of them — output was empty until stdin was held open.
- Also observed as: [API-28](surface-api.md#api-28).

<a id="dcs-19"></a>

### DCS-19 Per-operation / per-path `servers` overrides are dropped (single base URL), but PROJECT_DESIGN says they are composed "per operation"; the limitation is absent from §23 and usage.md
- Severity: medium
- Category: docs
- Location: docs/PROJECT_DESIGN.md:1348 (§7.3 item 6: "**Server composition**: Compose `servers` hierarchy (global → path-item → operation) into final `ServerIR` list per operation."), :502 (`Servers []ServerIR` in the operation IR listing); absent from §23.2 (3234-3319) and docs/usage.md §Current limitations (1354-1378). Code: `pkg/transformer/from_parser.go:214-236` (`warnOperationServerOverride`)
- Evidence: read-only     Confidence: confirmed
- What: the code computes the effective servers only to *warn* that they are ignored: "The generated provider uses a single base URL from the spec-level servers, so this per-operation/per-path server override is dropped. Move the override to the spec-level servers list…" (Warning "Operation server override not honored"). The design doc describes it as a working feature and neither limitation register lists it.
- Same pattern (diagnostic exists in code, no entry in §23 or usage.md limitations; other locations describe the constructs):
  - Swagger 2.0 operation-level `schemes` — `pkg/parser/v2.go:378` "Operation-level schemes not honored".
  - Out-of-range integers dropped — "integer %s dropped: out of int64 range"; `multipleOf` dropped for integer schemas — "multipleOf value dropped for integer schema"; `minProperties`/`maxProperties` ignored on fixed-schema objects (`grep -rn 'Summary:' --include=*.go pkg | grep -i 'dropped\|ignored'`).
  - Optional data-source parameter dropped when it collides with a required one — `pkg/transformer/resource_schema.go:1851`; request-body property dropped on a name collision — `pkg/transformer/action.go:243`.
  These are all fail-loud at generation time (no hard-rule violation), but §23 calls itself "the canonical register" and usage.md says "detailed per-construct limitation text lives in" its limitations section; neither is complete.

<a id="dcs-20"></a>

### DCS-20 PROJECT_DESIGN §18.6 says `generate_terraform_tests: true` in generator.yaml emits `.tftest.hcl` files; it does not (silently)
- Severity: medium
- Category: docs
- Location: docs/PROJECT_DESIGN.md §18.6 (~:3060-3066: "`.tftest.hcl` files are generated only when `eidos generate` is invoked with `--generate-terraform-tests` or when `generator.yaml` contains: `generate_terraform_tests: true`"); contradicted by docs/usage.md:393-395 ("The config key is surfaced in the API `detected` summary but does not yet control generation output") and code (`GenerateTerraformTests` is read only by `pkg/api/handler.go:614` for the `detected` summary and by the starter-config writer)
- Evidence: reproduced     Confidence: confirmed
- Repro:
  ```
  printf 'provider:\n  name: mycloud\n  version: 0.1.0\ngenerate_terraform_tests: true\n' > gtt.yaml
  $E generate --spec test/specs/mycloud-pets.yaml --config gtt.yaml --dry-run | grep -c tftest     # 0, no diagnostic
  $E generate --spec test/specs/mycloud-pets.yaml --generate-terraform-tests --dry-run | grep tests/
  → tests/modules/pet/main.tf, tests/pet.tftest.hcl
  ```
  Also note `eidos generate-config` writes `generate_terraform_tests: …` into every starter config, so users see a key that looks effective. Minor in the same section: the sample asserts `output.id == "generated"`; the real file asserts `output.id == 1`.


<a id="dcs-21"></a>

### DCS-21 Stale counts and sample output in README, PROJECT_DESIGN and usage.md
- Severity: low
- Category: docs
- Location: README.md:68 ("180 files"), :74-103 ("Here is the `--dry-run` summary it was generated from" … "Files that would be written (203)"; listing jumps from `README.md` straight to `docs/data-sources/get_branch.md`); docs/PROJECT_DESIGN.md:904-954 (Resources 11, Actions 0, "Files that would be written (180)", "Diagnostics: none"), :965-987; docs/usage.md:1163-1184 (`"resources": 11`, `"actions": 0`)
- Evidence: reproduced     Confidence: confirmed
- What: actual output for `test/specs/mycloud.yaml`: Resources 7, Data sources 17, Actions 4, List resources 12; 205 planned files (206 on disk including `.eidos-generated.json`); 23 diagnostics (17 warnings, 6 info). The real list has four `docs/actions/*.md` entries before `docs/data-sources/`. The PROJECT_DESIGN sample also lists the non-existent `internal/protocol/value_mappers*.go` and `internal/provider/model_config.go`, and `docs/list-resources/list_branches.md` (likely absent: the diagnostic says docs for unregistered list resources are suppressed — not directly checked).
- Repro: `$E generate --spec test/specs/mycloud.yaml --dry-run | sed -n 1,15p`; `git ls-files examples/mycloud-provider | wc -l` → 206.

<a id="dcs-22"></a>

### DCS-22 CONTRIBUTING.md pins the wrong toolchain
- Severity: low
- Category: docs
- Location: CONTRIBUTING.md:10 ("the module pins `go 1.26.0` with `toolchain go1.26.5`"); go.mod:5 (`toolchain go1.26.10`); AGENTS.md, README.md:150, docs/standards.md:13 all say `go1.26.10`
- Evidence: read-only     Confidence: confirmed

<a id="dcs-23"></a>

### DCS-23 PROJECT_DESIGN §7.1.4 "Example generated config" no longer matches `generate-config` output
- Severity: low
- Category: docs
- Location: docs/PROJECT_DESIGN.md:1213-1220 (claimed contents: "Detected polymorphism strategies", "Suggested `global_timeouts`, `pagination`, and `logging` blocks"), :1226-1288 (example), :1183-1191 (same list for the MCP tool)
- Evidence: reproduced (mycloud spec)     Confidence: confirmed for the example; likely for the general "pagination/logging/polymorphism blocks" claim (only checked against one spec)
- What: actual top-level keys for mycloud with `--provider-name mycloud`: `provider, servers, resource_overrides, datasource_overrides, action_overrides, list_resource_overrides, auth, global_timeouts, generate_terraform_tests, use_put_as_create, sign_release, spec`. The doc example shows `schema:` + `operation:` pairs (current output emits only `operation:`), `datasource_overrides.operation: get_branch` (actual: operationIds such as `getMember`, plus a `description`), `list_resource_overrides.resource: list_branches` (actual: `resource: ""`), a `logging:` block (actual: none), and omits `action_overrides`, `use_put_as_create: true`, `sign_release: true`.

<a id="dcs-24"></a>

### DCS-24 PROJECT_DESIGN contradicts itself (and usage.md) on `readOnly`, `links`, and name collisions
- Severity: low
- Category: docs
- Location and claims:
  - `readOnly`: docs/PROJECT_DESIGN.md:281 and :328 ("`readOnly` is parsed but not mapped (Computed-ness derives from request/response membership)") vs :1381-1384 ("`readOnly: true` request-body properties are not practitioner inputs → `Computed: true`"). HEAD~3 is `aefd3a5 fix: stop warning on valid import and required readOnly configs`.
  - `links`: :278 ("Import hints, data source relations, or Action") vs :370 ("The link object itself maps to no construct").
  - Collisions: :1393 ("Resolve collisions (e.g., two operations producing the same resource name) by appending HTTP method or path segments") vs docs/usage.md:1392-1398 ("Duplicate operationIds fail generation … Eidos fails loud with an error diagnostic naming both source operations").
- Evidence: read-only     Confidence: confirmed (readOnly, links); collisions item REFUTED
- Verification (docs-2):
  - `readOnly`: mapped. `pkg/transformer/resource_schema.go:1417` skips readOnly request properties ("readOnly request fields are not practitioner inputs") and `:655` treats readOnly response properties as server-assigned. So PROJECT_DESIGN.md:281 and :328 ("parsed but not mapped") are stale; :1381-1384 is current.
  - `links`: `pkg/transformer/from_parser.go:181-204` emits a diagnostic "response links are not mapped to a Terraform construct". So :370 is current and :278 ("Import hints, data source relations, or Action") is stale.
  - Collisions: **not a contradiction** — two different cases. Resource-*name* collisions are renamed (`pkg/transformer/crud.go:334`, diagnostic "resource name collision %q: CRUD group at %s renamed to %q"), matching :1393; *duplicate operationIds* fail, matching usage.md:1392-1398. Only the readOnly/links halves of this finding stand.

<a id="dcs-25"></a>

### DCS-25 IR struct listings in PROJECT_DESIGN §6 have drifted from `pkg/ir`
- Severity: low
- Category: docs
- Location: docs/PROJECT_DESIGN.md:384-833; code `pkg/ir/*.go`
- Evidence: read-only (regex-based struct diff script, `$W/tools/irdiff.py`)     Confidence: confirmed (after docs-2 spot-check, see Verification)
- Verification (docs-2): spot-checked by grep — `pkg/ir/function.go:22` `Arguments []FunctionParamIR` vs PROJECT_DESIGN.md:797 `Arguments []AttributeIR`; `AllowComputedImport`, `ConditionalDelete`, `ETagTrackingDisabled`, `ResponseETag`, `IfMatch`, `RequestInput`, `EnvVar`, `SelectedFlow`, `Registerable`, `VariantUnion` are struct fields in `pkg/ir` and appear 0 times anywhere in PROJECT_DESIGN.md. Confidence: confirmed.
- What:
  - Wrong type: `FunctionIR.Arguments` is `[]AttributeIR` in the doc (:797), `[]FunctionParamIR` in code.
  - Doc-only: `SchemaIR.SourceLocation` and `type SourceLocation` (see the medium finding).
  - In code, missing from doc: `ResourceIR` {IdentitySchema, AllowComputedImport, OverrideCreated, CollectionPath, IncludeCreateResponseAttributes, PathParamOverrides, PathParamTransforms, ExcludedAttributes, ConditionalDelete, ETagTrackingDisabled}; `OperationMappingIR` {OperationID, ResponseEnvelope, ResponseInnerPath, ResponseIsCollection, NestedCollectionPath, IfMatch, IfNoneMatch, ResponseETag}; `AttributeIR` {WirePath, RequestInput, PathParam, PathPlaceholder}; `SecuritySchemeIR` {EnvVar, ClientIDEnv, ClientSecretEnv, SelectedFlow}; `ListResourceIR` {CollectionPath, Registerable, UnmarkableSensitiveAttrs}; `ActionIR` {UnmarkableSensitiveAttrs}; `SchemaIR` {VariantUnion}.

<a id="dcs-26"></a>

### DCS-26 `pkg/transformer/doc.go` names symbols that do not exist and mislabels which variants are live
- Severity: low
- Category: docs
- Location: pkg/transformer/doc.go (sections "Live exported API" and "Test-only exported API"; :60 for the validator-expr names)
- Evidence: read-only (grep)     Confidence: confirmed
- What:
  - `InferFunctions` is listed as an exported test-only symbol; no such function exists anywhere in the repo.
  - "The generator renders validators … via int64ValidatorExprs/float64ValidatorExprs" — no such identifiers; the real ones are exported `Int64ValidatorExprs` / `Float64ValidatorExprs` at `pkg/generator/internal/schema/validators.go:1245`/`:1224`, alongside `standardValidatorExprs` in `standard_validators.go:35`.
  - "Live" list names `InferListResources`, `ManagedResourceSchema`, `ObjectSchemaFromSpec`, `ObjectSchemaFromOperation`, `ResultSchemaFromResponse`; production (`pkg/api/handler.go`) calls only the `…WithDiagnostics` variants. The plain variants have no callers outside the transformer package.

<a id="dcs-27"></a>

### DCS-27 Internal ticket identifiers leak into user-facing text; code comments cite a "§3.9" that does not correspond to anything in the docs
- Severity: low
- Category: docs
- Location: `eidos mcp --help` (last sentence ends "(N-61)"); docs/usage.md:792 ("…so no other transform is implemented (N-46)."); `pkg/config/config.go` (`RegistryNamespace` comment "(§3.9)") and `pkg/generator/recorder.go` ("(§3.9)" in `Run`)
- Evidence: reproduced (help output) / read-only     Confidence: confirmed
- Verification (docs-2): `grep -n '3\.9' docs/PROJECT_DESIGN.md` → no match; there is no §3.9 heading or numbered item about registry namespaces in any doc. (N-61 itself is already recorded by another reviewer; this entry's remaining value is N-46 in usage.md:792 and the §3.9 pointers.)
- What: `N-61`/`N-46` mean nothing to a user. Code comments are also dense with tracker ids (`N-30`, `N-70`, `M-3`, `M-78`, `G39`, `L-51`, `M-60`) with no in-repo key. The requested census of `REMAINING_GAPS §N` references in code and generated output was **not** done — see Not covered.
- Cosmetic, same output: the `eidos mcp --help` long text has stray leading spaces on its continuation lines.
- Duplicate of: [DOC-02](../AUDIT_FINDINGS.md#doc-02) — same root cause; kept here for its additional evidence, not counted separately.

<a id="dcs-28"></a>

### DCS-28 Version strings are stale or inconsistent
- Severity: low
- Category: docs
- Location: README.md:112 ("or pin a release: @v0.3.0"); docs/usage.md:1238, :1262 (`ghcr.io/signalbreak-labs/eidos:v0.4.0`); `.release-please-manifest.json` (`0.10.1`); `git tag` (latest `v0.10.1`, plus a stray `eidos-v0.2.0`)
- Evidence: reproduced / read-only     Confidence: confirmed
- Verification (docs-2): `cmd/eidos/root.go:7-10` — `var version = "0.1.0-dev"`, set only via `-ldflags -X main.version=…` (`.goreleaser.yml:26-27`, `Dockerfile:36`); there is no `debug.ReadBuildInfo` fallback anywhere in `cmd/eidos`. So every `go install github.com/signalbreak-labs/eidos/cmd/eidos@…` build (README's and usage.md's documented path) reports `eidos version 0.1.0-dev` regardless of the tag, and the bug-report template's version field is useless for those users.
- What: examples pin releases seven minor versions behind. A source build reports `eidos version 0.1.0-dev`, which is lower than every release since v0.2.0; if `go install …@latest` builds also print this (not checked — depends on whether `cmd/eidos/root.go` falls back to build info), the bug-report template's "eidos version (`eidos --version`)" field is useless for that install path, which README and usage.md both recommend.

<a id="dcs-29"></a>

### DCS-29 usage.md says `generate_resource: false` is "silently ignored"; the config layer now warns
- Severity: low
- Category: docs
- Location: docs/usage.md:505 ("`false` is silently ignored"), :1016-1017; code `pkg/config/config.go` `Validate` (~L990: `"resource_overrides[%d]: generate_resource: false is a no-op; use skip: true to exclude this resource"`); the stale wording is also in the struct comment at config.go:61-62
- Evidence: reproduced     Confidence: confirmed
- Verification (docs-2): config `resource_overrides: [{operation: createPet, generate_resource: false}]` + `$E generate --spec test/specs/mycloud-pets.yaml --config gr.yaml --dry-run` → stderr `warning: resource_overrides[0]: generate_resource: false is a no-op; use skip: true to exclude this resource`. Not silent.

<a id="dcs-30"></a>

### DCS-30 PROJECT_DESIGN §7.1.2–7.1.3 stale references
- Severity: low
- Category: docs
- Location: docs/PROJECT_DESIGN.md:995 and :1132 ("implemented as a normal `net/http` handler in `cmd/eidos/api.go`"); :1193 ("The other four tools reuse the same `pkg/api` validation/IR-preview path"); :1048-1072 (sample `detected` block)
- Evidence: read-only / reproduced (response shape)     Confidence: confirmed for "the other four" and the sample `detected` block; handler-location sub-claim REFUTED
- Verification (docs-2): `cmd/eidos/api.go:149` `handleValidate()` and `:158-160` `mux.HandleFunc("POST /api/v1/validate", handleValidate())` — the route *is* a plain `net/http` handler in `cmd/eidos/api.go` (it delegates the work to `pkg/api`). PROJECT_DESIGN.md:995/:1132 are accurate on that point; drop it from this finding.
- What: seven tools are advertised, so "the other four" should be six. The real response omits zero-valued `actions`, `ephemeral_resources`, `list_resources`, `functions` keys that the sample shows as `0`.

<a id="dcs-31"></a>

### DCS-31 Release-bump rules in CONTRIBUTING/workflow comment do not match `release-please-config.json` (breaking → minor pre-1.0; `docs` section visible); §23.1 misplaces GoReleaser
- Severity: low
- Category: docs
- Location: CONTRIBUTING.md:67-70 ("`docs` / `test` / `style` / `refactor` / `build` / `ci` / untyped → no release"; "`chore(...)` → patch"); `.github/workflows/release-please.yml` header comment (same mapping); `release-please-config.json` `changelog-sections` (lists `docs` as a visible "Documentation" section, and `revert`)
- Evidence: read-only     Confidence: confirmed for the breaking-change and GoReleaser items (docs-2); uncertain only for the `docs`-releasable sub-claim (rests on my understanding that release-please opens a release PR whenever the changelog is non-empty, so a visible `docs` section makes `docs:` commits release-triggering; not verified against CHANGELOG.md, which I did not read)
- Follow-up: check whether any tagged release in CHANGELOG.md contains only a "Documentation" section.
- Additional confirmed item (docs-2): CONTRIBUTING.md:69 ("`BREAKING CHANGE` footer or `<type>!` → major") and the `.github/workflows/release-please.yml:16` header ("BREAKING CHANGE footer / <type>! -> major (X.0.0)") ignore `release-please-config.json` `"bump-minor-pre-major": true`, under which a breaking change on a 0.x version bumps the **minor** version (0.10.1 → 0.11.0), not major. Confidence: confirmed (config key read; this is that option's documented purpose).
- Additional confirmed item (docs-2): PROJECT_DESIGN.md:3222 (§23.1 "Release-please migration": "GoReleaser runs in the release-please workflow") — `release-please.yml` contains no GoReleaser step; its own header says the bot's tag push "re-triggers release.yml …, which runs GoReleaser". The two workflow headers also disagree: release-please.yml:12-13 says "release.yml remains for human-pushed v* tags", release.yml:11-16 says it fires for both human and release-please tags.
- Verification (docs-2): CHANGELOG.md read in full. No release consists of only a Documentation section (the only two with one, 0.2.0 and 0.3.0, also have feat/fix), so the CHANGELOG neither confirms nor refutes the claim. Still uncertain; not settleable without running release-please.

<a id="dcs-32"></a>

### DCS-32 Minor wording and scope mismatches
- Severity: low
- Category: docs
- Evidence: read-only / reproduced     Confidence: confirmed unless noted
- Items:
  - docs/usage.md:60-61 command overview shows "…from an OpenAPI spec"; actual `eidos --help` says "…from an OpenAPI specification" for both `generate` and `generate-config`.
  - docs/usage.md:105 and :1215 ("emits exactly the four scaffolding files and nothing else"); `--only-build --help` says `--dynamic-release` adds a fifth (`regenerate-and-release.yml`).
  - docs/usage.md:1085 ("`generator.yaml` # written in write mode") — it is also in the dry-run plan.
  - README.md:108 / docs/usage.md:26 present Homebrew as the recommended install with no platform caveat; `.goreleaser.yml` (comment above `homebrew_casks`, ~L68-73) says casks are macOS-only and Linux users should use `go install` or release binaries.
  - docs/standards.md:46-48 says gocognit is excluded "for `pkg/config/config.go` `Validate`"; the `.golangci.yml` rule is path-wide for the whole file.
  - docs/usage.md:872-873 says to "declare a `resource_name` or `datasource_name` per variant to control the emitted names" under `split_resources`; `Validate` makes one of them mandatory for every listed variant in that strategy.
  - docs/PROJECT_DESIGN.md:162-163 comparison table names `hashicorp/terraform-provider-openapi` and `hashicorp/terraform-plugin-code-generation` (Confidence: likely, from memory, not checked online — the runtime OpenAPI provider is a community project, and HashiCorp's codegen tooling includes an OpenAPI front end, which the "N/A (operates on Terraform schemas, not OpenAPI)" cell denies).

<a id="dcs-33"></a>

### DCS-33 AGENTS.md says external `$ref`s are rejected; relative file refs are resolved
- Severity: low
- Category: docs
- Location: AGENTS.md:115-117 ("`pkg/parser/` — … local `$ref` resolution (external/remote refs are rejected with a diagnostic, not fetched)"); vs docs/usage.md:1356 and PROJECT_DESIGN.md:121 (relative JSON/YAML file refs resolve when the entry spec is a local file)
- Evidence: reproduced     Confidence: confirmed
- What: `test/specs/multi-file/openapi.yaml` uses `$ref: ./paths/pets.yaml` and `./profile.json#/$defs/Profile`; `$E generate --spec test/specs/multi-file/openapi.yaml --dry-run` succeeds with 1 resource and no error. Only remote/absolute refs, and relative refs from inline/remote entries, are rejected. A contributor reading AGENTS.md would believe multi-file specs are unsupported.

<a id="dcs-34"></a>

### DCS-34 §23 points to a `CHANGELOG.md [Unreleased]` record that is empty; CHANGELOG structure is broken
- Severity: low
- Category: docs
- Location: docs/PROJECT_DESIGN.md:3208-3209 ("the history of what was closed is in `CHANGELOG.md` [Unreleased]"), :3213-3214 ("`CHANGELOG.md` [Unreleased] records the detail"); CHANGELOG.md:311 (`## [Unreleased]` — last line of the file, empty), :5-6 (claims Keep a Changelog format), :292 (`compare/eidos-v0.1.0...eidos-v0.2.0`), :288-290 and :307-309 (commit `ade480b` listed under both 0.3.0 and 0.2.0)
- Evidence: read-only (`git tag`, `.release-please-manifest.json`)     Confidence: confirmed
- What: the §23.1 "Resolved" table defers all detail to a CHANGELOG section that has no content and sits at the bottom of the file below the oldest release (release-please prepends above it). The 0.2.0 compare link uses tag `eidos-v0.1.0`, which does not exist (`git tag -l eidos-v0.1.0` → empty; only a stray `eidos-v0.2.0` exists alongside `v0.2.0`-less `v0.3.0…`). Release headings otherwise match `git tag` (v0.3.0–v0.10.1) and `.release-please-manifest.json` (`0.10.1`). 17 commits since v0.10.1 (7 `feat`) are unreleased, which is expected with release-please, but it means none of the latest work (e.g. nested-union typing, `d9b4142`) is in any changelog the §23 text points to.

<a id="dcs-35"></a>

### DCS-35 `use_put_as_create: false` is documented as restoring a "scaffold" resource; it actually removes the resource and emits an action instead
- Severity: low
- Category: docs
- Location: docs/usage.md:984-991 ("such resources would otherwise stay permanently scaffolded"), :1005-1006 ("`use_put_as_create: false` — global kill-switch that restores the legacy scaffold behavior for every resource at once"), :400 (same wording in the field table)
- Evidence: reproduced     Confidence: confirmed
- What: with the kill-switch on, the upsert group yields no managed resource at all; the instance `PUT` is classified as an action.
- Repro:
  ```
  $E generate --spec test/specs/put-as-create.yaml --output $W/pac            # default: resource_alarm.go, Info "using PUT /alarms/{alarmId} as Create (upsert)", id Required — all as documented
  $E generate --spec test/specs/put-as-create.yaml --config <(printf 'provider:\n  name: x\n  version: 0.1.0\nuse_put_as_create: false\n') --dry-run
  → Resources: 0 … internal/provider/action_upsert_alarm.go, docs/actions/upsert_alarm.md
  ```
  A user flipping the switch to get the "legacy" scaffolded resource (and write its Create by hand) instead loses the resource from the provider and gains an `upsert_alarm` action. The rest of the PUT-as-create section (Info diagnostic text, Required identifier, collection-POST precedence) and the whole ETag section (private-state storage, `If-Match: *` fallback, `If-None-Match: *` on create, 412/428 diagnostics, Info per resource and for unsent optional DELETE `If-Match`) were checked against `test/specs/etag-concurrency.yaml` output and are accurate.

<a id="dcs-36"></a>

### DCS-36 `provider.display_name`, `author`, `contact_email` are parsed but affect nothing; the reference presents them as working fields
- Severity: low
- Category: docs (parsed-but-ignored config keys)
- Location: docs/usage.md:409 (`display_name` "Human-readable provider name."), :412-413 (`author`, `contact_email`); code `pkg/config/config.go` (fields), only other non-test reference `pkg/generator/config_generator.go:96-97` (copied into starter configs)
- Evidence: reproduced     Confidence: confirmed
- What: a scripted scan of every `yaml:` field in `pkg/config/config.go` for reads outside `pkg/config` and the starter-config writer found these three (plus `result_fields`, reported above, and `protocol_version`/`naming.transform`, whose no-op status usage.md already states). Setting them has no effect on any generated file.
- Repro: `provider: {name: mycloud, version: 0.1.0, display_name: ZZDisplayZZ, author: ZZAuthorZZ, contact_email: zz@zz.example}` → `$E generate --spec test/specs/mycloud-pets.yaml --config meta.yaml --output $W/meta; grep -rl 'ZZDisplayZZ\|ZZAuthorZZ\|zz@zz.example' $W/meta` → only the echoed `generator.yaml`. Unlike `protocol_version` (usage.md:416 says "does not currently change generated output"), these rows give no hint.
- Duplicate of: [CLI-11](surface-cli.md#cli-11) — same root cause; kept here for its additional evidence, not counted separately.

<a id="dcs-37"></a>

### DCS-37 PROJECT_DESIGN §10–§20 smaller stale statements
- Severity: low
- Category: docs
- Evidence: reproduced / read-only     Confidence: confirmed
- Items:
  - §13 (Error Handling): "The retry count and wait windows come from the `global_timeouts`/retry configuration in `generator.yaml`" — they come from `client.retry_max`/`retry_wait_min`/`retry_wait_max` (`pkg/api/handler.go:1555` `out.RetryMax = cfg.Client.RetryMax`); `global_timeouts` is resource CRUD timeouts. Same section: "There is no per-status-code diagnostic wording" — ETag-enabled resources emit dedicated 412/428 diagnostics (see the ETag verification above).
  - §14 full `generator.yaml` example: `transform: "snake_case"  # snake_case, camelCase, PascalCase` — usage.md:790-792 and `pkg/config/config.go:932-937` reject anything but `snake_case`. The same example's `logging` comment says omitted `file_path` sends logs "to the standard Terraform provider log (terraform-plugin-log)", which the generated code does not use (see the §16/§17.4 item below). Run as a config, the block (PROJECT_DESIGN.md:2493+) also triggers `generate_resource: false is a no-op` and `force_new entry matched no attribute` warnings.
  - §10 type table rows for `oneOf`/`anyOf` (:2251-2252, "`SingleNestedAttribute` (discriminated union) or `schema.DynamicAttribute`") and §12.2 Strategy A (:2352-2354) omit the typed variant object that nested unions now render as (see the nested-union finding).
  - §16 table ("Logging | `terraform-plugin-log` | Provider trace logging") and §17.4 ("The generated provider uses `terraform-plugin-log` for structured logging"): no generated `.go` file imports it (`grep -rl terraform-plugin-log examples/mycloud-provider --include=*.go` → none); trace logging is the in-house `internal/client/logging.go`. The generated `go.mod` nevertheless lists `github.com/hashicorp/terraform-plugin-log v0.10.0` as a direct requirement, which `go mod tidy` removes.
  - §17.1 shows the generated `GNUmakefile` with `default: fmt lint install generate`; the real file (`examples/mycloud-provider/GNUmakefile`) has `default: help`, an `all:` target for that chain, and a `help` target.
  - §15 tree annotates `.github/workflows/release.yml` as "CD: goreleaser + registry publish"; §1.1 (:137) and standards.md:117 say the project does not publish to the Terraform Registry. (§15 also lists `model_<name>.go` and `internal/protocol/` — already recorded.)
  - §18.4 / §18.5: "reference corpus in `test/specs/` (14 specs)", "Golden snapshots … (14 total)"; actual: 19 `test/specs/*.yaml` plus `test/specs/multi-file/`, and 20 files in `testfixtures/golden/`.
  - §20 Roadmap lists "Heuristic auto-detection — extend … so that ephemeral resources and functions are inferred …" as future work, while §23.1 ("Ephemeral/function inference") and §8.6/§8.8 describe it as done (and `ephemeral-resources.yaml`/`provider-functions.yaml` infer both with no config).


## Not reviewed in this area

Still unchecked after pass 2:

- **PROJECT_DESIGN.md**: §6 IR listings beyond the spot-checked fields; §7.2 parser table and §9.5 parser internals (2142-2225); §7.3 `allOf` "conflicting types → error"; §7.4 inference keyword lists (1364-1376) and §8.6-§8.9 detection keyword lists (only exercised indirectly through the reference specs); §11 per-scheme provider attribute names (e.g. `scopes`, `auth_url`) against generated `provider.go`; §12.1-12.3 strategy details beyond nested unions; §17.3/§17.5/§17.8/§17.9 (Terraform-side behavior, not code claims); §21/§22 (risk table, glossary); §5.1-5.3 rows for collection formats and `default`.
- **usage.md**: per-field behavior of `naming` prefixes/suffix, `skip_operations` glob semantics, `global_timeouts` units, `pagination`, `polymorphism`, `generation.skip_tests/skip_docs`, `package`/`packages`, `go_module` defaults, `auth`/`security.scheme` interplay — keys were confirmed to be read by code (scripted scan) but behavior was not exercised. The "Current limitations" bullets on formData/XML encoding, singleton import, and Swagger 2.0 type-mismatch diagnostics were not exercised.
- `SECURITY.md`: whether GitHub private vulnerability reporting is actually enabled (no `gh` CLI in this environment); `CODE_OF_CONDUCT.md` not read.
- README badges and external URLs; the PROJECT_DESIGN.md:162-163 comparison-table claims about third-party projects (needs network lookups; still `likely`).
- Census of `REMAINING_GAPS §N` / `FINAL_GAPS` / tracker-id references in code comments and generated output (another reviewer owns the `REMAINING_GAPS` item).
- `eidos completion`; live `--spec` URL fetching (only the constants and error strings were checked).
- Whether release-please treats `docs:` commits as releasable under this config (cannot be settled without running release-please).
