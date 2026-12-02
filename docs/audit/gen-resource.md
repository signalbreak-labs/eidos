# Audit findings — Generator — managed resources (CRUD, import, state upgrade, ETag)

Part of the [Eidos audit register](../AUDIT_FINDINGS.md) (summary, index and cross-cutting findings live there). Tracking only — nothing here has been fixed.

- Scope: `pkg/generator/resource_crud.go`, `resource.go`, `import.go`, `state_upgrade.go`, `resource_etag.go`, `etag_helpers.go`, `json_convert.go`
- Review status: complete
- Lead check: The critical finding and 13 of the 15 high findings re-run and reproduced (three non-compiling outputs, write-only flow, update path, state upgrades, request bodies, orphaned creates, scaffold state, bare-array read, timeouts replace). Not re-run: nested collections dropped, enum path parameter.
- Findings: 26 (plus 3 recorded here that duplicate a finding in another area)

Paths such as `$S/...` and `$W/...` in reproductions are the reviewer's throwaway work directories, not part of the repository; the triggering spec fragment and the observed output are quoted inline.

## Reviewer's method notes

Scope: `resource_crud.go`, `resource.go`, `import.go`, `state_upgrade.go`, `resource_etag.go`,
`etag_helpers.go`, `json_convert.go`, `model.go`, `mapper.go`, `validators.go`, `helpers.go`
(all read line by line), judged mainly by generating providers and exercising the generated code.

**Totals: 29 findings — 1 critical, 15 high, 10 medium, 3 low.** Ordered most severe first.
Two "addendum" blocks carry extra framework-level evidence for the finding(s) directly above them.

**How the findings were reproduced**

- `S` = `$S`,
  `W` = `$S/work/gen-resource`. Nothing inside the repository was modified.
- Probe specs / configs (each generated with `$S/bin/eidos generate … --output $W/<dir>/out`):
  `s1` widgets/gadgets/parts (plain REST), `s2` = s1 + `generator.yaml` (write-only, state upgrades, timeouts),
  `s3`/`s3b` jobs (timeouts property, `%` descriptions, `2XX`), `s4` collection reads, `s5` enum path segment +
  optional query, `s6` Swagger 2 multipart, `s7` nested collections, `s8`/`s9` import formats,
  `mycloud` = scratch copy of the checked-in `examples/mycloud-provider`, `etag` = `test/specs/etag-concurrency.yaml`.
- Helper-level probes (`zz_probe*_test.go`) call the generated `createRemote`/`readRemote`/`updateRemote`/`deleteRemote`
  against an `httptest` server that records the request.
- Framework-level probes (`zz_flow*_test.go`) use `$W/harness/zz_harness_test.go`, which drives the generated provider
  through the real `terraform-plugin-framework` protocol-6 server in-process (`ValidateResourceConfig` →
  `PlanResourceChange` → `ApplyResourceChange`, `ReadResource`, `ImportResourceState`, `UpgradeResourceState`),
  computing `ProposedNewState` the way Terraform core does, plus `$W/harness/zz_mock_test.go` (a small stateful REST mock).
  Lines prefixed `CORE ERROR` are the harness applying Terraform core's two post-apply rules (result wholly known;
  planned-known values unchanged). No `terraform` binary was available, so nothing was run through the real CLI;
  where a consequence depends on core behaviour rather than on the provider's response this is stated in the finding.
- All generated providers other than those reported as non-compiling build and pass `go vet`; generation of `s2` twice
  produced byte-identical trees.

## Findings

<a id="res-01"></a>

### RES-01 Write-only attributes are never sent to the API (Create/Update build the body from the plan, where write-only values are always null) — and the synthetic `*_wo_version` attribute is sent instead
- Severity: critical
- Category: bug
- Location: `pkg/generator/resource_crud.go:2548-2584` (`wiredCreateBody`: `req.Plan.Get(ctx, &plan)` is the only input), `resource_crud.go:2810-2868` (`wiredUpdateBody`: plan + state only), `resource_crud.go:2263-2284` (`jsonBodyStmts`: body = `modelToJSONMap(&plan)`); schema side `pkg/generator/resource.go:1293-1295` (`WriteOnly: true` emitted)
- Evidence: reproduced (through the real framework server)     Confidence: confirmed
- What: the generator emits `WriteOnly: true` attributes (from `write_only_attributes` overrides; documented in `docs/PROJECT_DESIGN.md` §8.10 and `docs/usage.md`), but the generated Create/Update never read `req.Config`. In terraform-plugin-framework the planned and prior state values of a write-only attribute are always null — the value is only available from the configuration — so `plan.PasswordWo` is null, `modelToJSONMap` omits it, and the secret never reaches the API. No diagnostic is raised: the apply "succeeds" and the remote object is created without (or keeps its old) password. Rotating via `password_wo_version` issues an update that again contains no password. Meanwhile the companion `password_wo_version` attribute, which exists only for Terraform, has no body-omit entry and is sent to the API as a JSON property.
- Trigger: any resource with a `write_only_attributes` override, on every create and update.
- Repro: `$W/s2/gen.yaml` adds to probe spec 1
  ```yaml
  resource_overrides:
    - operation: createWidget
      write_only_attributes: [{name: password, path: password, sensitive: true}]
  ```
  `$S/bin/eidos generate --config $W/s2/gen.yaml --output $W/s2/out`; generated schema has `"password_wo": schema.StringAttribute{Optional: true, Sensitive: true, WriteOnly: true}`. Then `cd $W/s2/out && go test ./internal/provider -run TestFlow2_WriteOnly -v` (config `name="w", password_wo="hunter2", password_wo_version=1`, client capability `WriteOnlyAttributesAllowed`):
  ```
  [plan] planned = {..., name="w", password_wo_version=1, ...}
  HTTP> POST /widgets {"name":"w","password_wo_version":1}
  --- rotate: password_wo_version 1 -> 2   (password_wo="hunter3")
  HTTP> PUT /widgets/id-1 {"id":"id-1","name":"w","password_wo_version":2}
  ```
- Note (cross-scope): a spec property with `writeOnly: true` is *not* turned into a write-only attribute automatically, although `docs/PROJECT_DESIGN.md` §8.10 says it is — in probe spec 1 `Widget.password` (`writeOnly: true`) is emitted as `Optional+Computed+Sensitive`, stored in state, and the summary prints `Write-only attributes: 0`. Only the `write_only_attributes` override reaches this code path.

<a id="res-02"></a>

### RES-02 Update builds its URL from the *planned* values of path-identity attributes, which carry no RequiresReplace — renaming a resource overwrites a different remote object and orphans the original
- Severity: high
- Category: bug
- Location: `pkg/generator/resource_crud.go:2884` (`wiredUpdateHelperBody`: `requestPathStmts(plan.updateOp, "plan")`), `resource_crud.go:1121-1137` (`requestPathStmts`), `pkg/generator/resource.go:66-77` (`generateResourceFile`: the only plan-modifier injections are `resourceWithUnwiredUpdateRequiresReplace` and `resourceWithStableIDUseStateForUnknown`; nothing marks attributes that fill read/update/delete path placeholders as immutable)
- Evidence: reproduced (through the real framework server, on a scratch copy of the checked-in `examples/mycloud-provider`)     Confidence: confirmed
- What: for resources addressed by practitioner-set path attributes (`/workspaces/{workspace}/configs/{name}`: `name`, `workspace` are `Required`, no plan modifiers), a change to such an attribute is planned as an in-place update. The generated `updateRemote` substitutes the **new** values into the path, so the request targets a different object than the one in state. If that object does not exist the update fails; if it does, it is overwritten with this resource's configuration (plus whatever `preserveStateIntoPlan` copied from the old object's state), Terraform's state silently switches to it, and the originally managed object is left behind untracked. Either the path must come from prior state or these attributes must force replacement.
- Trigger: `mycloud_config` with `name = "a"` in state; configuration changed to `name = "b"`; an unrelated config `b` already exists.
- Repro: `cd $W/mycloud/out && go test ./internal/provider -run TestFlow9 -v`:
  ```
  [plan] planned = {api_version=(unknown), data=(unknown), kind=(unknown), name="b", workspace="ws"}     # in-place, requires replace: []
  HTTP> PUT /workspaces/ws/configs/b {"kind":"Config","name":"b","workspace":"ws"}
  remote workspaces/ws/configs/a = map[kind:Config name:a workspace:ws]            # still there, no longer tracked
  remote workspaces/ws/configs/b = map[kind:Config name:b workspace:ws]            # was kind:SomebodyElses — overwritten
  ```

<a id="res-03"></a>

### RES-03 Any failure after a successful create request orphans the remote object (no state is saved; re-apply creates a duplicate)
- Severity: high
- Category: robustness
- Location: `pkg/generator/resource_crud.go:2590-2609` (`wiredCreateHelperBody`: decode → `applyJSONToModel` → `createIDFallbackStmts`, each ending in `AddError; return`), `resource_crud.go:2571-2579` (`wiredCreateBody`: `if resp.Diagnostics.HasError() { return }` before `stateSetStmt`), `resource_crud.go:2678-2683` (non-string identifier: no `Location` fallback at all)
- Evidence: reproduced (through the real framework server)     Confidence: confirmed
- What: once the API has answered the create with a success status, the object exists remotely. The generated code then (a) decodes the body, (b) type-strictly maps *every* attribute (`expected JSON number, got string` on any single mismatching property aborts), and (c) requires an identifier in the body (or, for string ids only, a `Location` header). Each of those failure paths returns before `resp.State.Set`, so Terraform records nothing — not even the identifier that was successfully decoded. The practitioner sees an error, re-runs `apply`, and a second object is created; the first can no longer be destroyed by Terraform. Typical triggers are entirely on the response side: a `201`/`202` with an empty body and an integer id, or one property whose runtime JSON type differs from the spec.
- Trigger: `POST /widgets` → `201 {"id":"id-1","name":"w","count":"3"}` where `count` is declared `integer`.
- Repro: `cd $W/s1/out && go test ./internal/provider -run TestFlow4 -v`:
  ```
  HTTP> POST /widgets {"name":"w"}
  [apply] ERROR: Error creating probe_widget — Could not map response to state: attribute "count_": expected JSON number, got string
  [apply] new state = null
  remote objects after failed apply: 1; state null: true
  --- practitioner re-runs apply
  remote objects after second apply: 2
  ...
  HTTP> POST /gadgets {"name":"g"}          # 201, empty body, integer id
  [apply] ERROR: Error creating probe_gadget — The create response did not contain an identifier for this resource.
  remote objects after failed apply: 1; state null: true
  ```

<a id="res-04"></a>

### RES-04 Create/Update leave unknown values in state when the response omits a nested object (or has no body) → "Provider returned invalid result object after apply"
- Severity: high
- Category: bug
- Location: `pkg/generator/resource_crud.go:1537-1676` (`decodeAndApplyStmts`), `resource_crud.go:2602` / `2886` (callers), `resource_crud.go:2579` / `2863` (`stateSetStmt("plan")`); runtime helper `pkg/generator/internal/schema/json_convert.go:162-177` (null-defaulting loop in `applyJSONToModel`)
- Evidence: reproduced (helper level)     Confidence: confirmed for the model contents; likely for the Terraform-core error (core rejects any unknown in the post-apply object)
- What: after the HTTP call the plan model is patched from the response and written to state verbatim. `applyJSONToModel` null-defaults only **top-level** fields that are themselves unknown (`!current.IsUnknown() → continue`). A known object that *contains* unknown children (e.g. `settings = { mode = "fast", retries = (unknown) }`) is not unknown, so if the response does not carry that key — an empty body (`204`, `202`, empty `200`, tolerated via `err != io.EOF`), or a response that simply omits the object — the nested unknowns are written to state. There is no read-after-write to fill them in.
- Trigger: update (or create) against an API that returns no body / a partial body, with a nested object in which at least one `Optional+Computed` child is not configured. `PUT`/`PATCH` returning `204 No Content` is very common.
- Repro (`TestProbe_UpdateBody`, server answers `200` with an empty body):
  ```
  after update w/ empty 200 body: settings={"api_secret":"s3cr3t","computed_val":<unknown>,"mode":"fast","retries":<unknown>}
  ```
  That model is what `resp.State.Set(ctx, &plan)` stores.

<a id="res-05"></a>

### RES-05 Nested attributes the API does not echo are nulled in state (write-only style nested secrets) → "Provider produced inconsistent result after apply"
- Severity: high
- Category: bug
- Location: runtime helper `pkg/generator/internal/schema/json_convert.go:400-432` (`jsonToAttrValue`, `case types.Object`: a missing key yields `raw == nil` → null), rendered by `pkg/generator/json_convert.go:22`; reached from `resource_crud.go:1664-1673`
- Evidence: reproduced (helper level)     Confidence: confirmed for the model contents; likely for the core error
- What: `applyJSONToModel` is documented as "Keys absent from data leave the corresponding fields untouched, so attributes the API does not return keep their current values". That holds only at the top level. When the response contains an object, the object is rebuilt from scratch and every nested attribute missing from the response becomes null, discarding the planned/prior value.
- Trigger: a nested property the API accepts but never returns (password/secret/token inside a nested `credentials`/`settings` object — the generator itself marks such nested attributes `Sensitive`). After Create the state has `settings.api_secret = null` while the plan had a known value, which Terraform core rejects; on Read the stored secret is wiped, producing a diff on every plan.
- Repro (`TestProbe_CreateBody`; response `{"id":"w1","name":"w","enabled":false,"settings":{"mode":"fast","computedVal":"cv"}}`):
  ```
  after create: settings={"api_secret":<null>,"computed_val":"cv","mode":"fast","retries":<null>} password="hunter2"
  ```
  (top-level `password`, also not echoed, is preserved — the two levels behave differently.)

<a id="res-06"></a>

### RES-06 Null and unknown attributes nested inside an object are sent as explicit JSON `null` (top-level ones are omitted)
- Severity: high
- Category: bug
- Location: runtime helper rendered by `pkg/generator/json_convert.go:22-29` (`JSONConvertFile`) from `pkg/generator/internal/schema/json_convert.go:288-306` (`stringMapToJSON`, `if !keep { converted = nil }; out[wire] = converted`), same pattern at `:276-280` (`elementsToJSON`) and `:319-323` (`mapToJSON`); used by `resource_crud.go:2263` (`jsonBodyStmts`)
- Evidence: reproduced     Confidence: confirmed
- What: `modelToJSONMap` documents "Null and unknown attribute values are omitted so optional attributes are not sent to the API", and does that for top-level fields (`if keep { out[wire] = converted }`). For nested object attributes the same "do not keep" signal is turned into an explicit `null` member. Unknown (to-be-computed) nested values — including nested `readOnly` properties — are sent as `null` too.
- Trigger: any `SingleNestedAttribute` (or list/map of objects) where the practitioner sets only some nested attributes — the normal case, since nested attributes are emitted `Optional+Computed`. The create/update body then contains `"<nested>": null` for each unset sibling; APIs commonly reject `null` for typed optional fields or interpret it as "clear this field".
- Repro (`TestProbe_CreateBody`; plan has `settings = { mode = "fast", api_secret = "s3cr3t" }`, `retries`/`computed_val` unknown):
  ```
  CREATE POST /widgets body={...,"settings":{"apiSecret":"s3cr3t","computedVal":null,"mode":"fast","retries":null}}
  ```

<a id="res-07"></a>

### RES-07 Update request bodies carry every read-only / computed attribute (id, created_at, …) copied out of state
- Severity: high
- Category: bug
- Location: `pkg/generator/resource_crud.go:2847-2851` (`wiredUpdateBody` → `preserveStateIntoPlan`), `resource_crud.go:2263-2284` (`jsonBodyStmts`); runtime helper `pkg/generator/internal/schema/json_convert.go:845` (`preserveStateIntoPlan`) and `:40` (`modelToJSONMap`)
- Evidence: reproduced     Confidence: confirmed
- What: every wired Update unconditionally runs `preserveStateIntoPlan(&plan, &state)`, which copies **every** known state value over an unknown plan value, and the body builder then serializes the whole model with no notion of which attributes belong to the request schema. Computed-only attributes (`readOnly: true` in the spec) are therefore sent back on every PUT/PATCH. The generator has the information needed to exclude them (`attr.Computed && !attr.Optional && !attr.Required`, and the operation's `BodySchema`) but never uses it; `planOperation` only checks `op.BodySchema != nil`.
- Trigger: any resource with a `readOnly` property and an update operation. Strict APIs answer 400/422 ("id is read-only", unknown property) on every update; PATCH (merge) APIs are sent stale server-managed values (`updated_at`, `status`, `version` …) as if the practitioner asked for them.
- Repro (`TestProbe_UpdateBody`; `id` and `created_at` are `readOnly: true` in the spec, and rendered `Computed: true` only):
  ```
  UPDATE PUT /widgets/w1 body={"count":3,"created_at":"2020-01-01T00:00:00Z","enabled":false,"force":true,"id":"w1","name":"w","password":"hunter2","settings":{"apiSecret":"s3cr3t","computedVal":null,"mode":"fast","retries":null}}
  ```

<a id="res-08"></a>

### RES-08 Attributes that exist only to feed a query/header parameter are also serialized into every Create/Update JSON body
- Severity: high
- Category: bug
- Location: `pkg/generator/resource_crud.go:2291-2305` (`pathParamBodyOmitKeys`), `resource_crud.go:2263-2284` (`jsonBodyStmts`), `resource_crud.go:2594-2596` / `2878-2880` (callers)
- Evidence: reproduced     Confidence: confirmed
- What: the JSON/XML request body is `modelToJSONMap(&plan)` — the *entire* model — minus `bodyOmitKeys`. The omit list is built only from `attr.PathParam`:
  ```go
  for _, attr := range r.Schema.Attributes {
      if !attr.PathParam { continue }
  ```
  Attributes that were folded into the schema from a **query**, **header** or **cookie** parameter (of any CRUD operation, including Delete) are not in the list, so they are sent as body properties the API never declared, in addition to being sent as the query/header value.
- Trigger: any resource whose operations declare a non-path parameter. In probe spec 1, `DELETE /widgets/{id}` declares an optional query parameter `force` (boolean). It becomes the `force` schema attribute, and both `POST /widgets` and `PUT /widgets/{id}` then carry `"force": true` in the JSON body. APIs with `additionalProperties: false` / strict decoders reject the request; lenient ones may persist a bogus field.
- Repro (`TestProbe_CreateBody`, `TestProbe_UpdateBody`):
  ```
  CREATE POST /widgets body={"enabled":false,"force":true,"name":"w","password":"hunter2","settings":{...}}
  UPDATE PUT /widgets/w1 body={"count":3,"created_at":"2020-01-01T00:00:00Z","enabled":false,"force":true,"id":"w1",...}
  ```
  Spec snippet: `delete: parameters: [{name: force, in: query, required: false, schema: {type: boolean}}]`.

**Framework-level confirmation of the three body/state findings above (addendum)**
The nested-`null` body, the unknown-after-apply and the nested-secret findings were re-run through the
real `terraform-plugin-framework` protocol-6 server in-process (`$W/harness/zz_harness_test.go`: builds
`ProposedNewState` the way Terraform core does, calls `PlanResourceChange` + `ApplyResourceChange`, then applies
core's two post-apply rules). `cd $W/s1/out && go test ./internal/provider -run TestFlow -v`:
```
--- create   (config: name="w", settings={mode="fast"})
HTTP> POST /widgets {"name":"w","settings":{"apiSecret":null,"computedVal":null,"mode":"fast","retries":null}}
--- update name, API answers with an empty body
HTTP> PUT /widgets/id-1 {"id":"id-1","name":"w2","settings":{"apiSecret":null,"computedVal":null,"mode":"slow","retries":null}}
[apply] new state = {id="id-1", name="w2", settings={api_secret=(unknown), computed_val=(unknown), mode="slow", retries=(unknown)}}
CORE ERROR: Provider returned invalid result object after apply: the provider still indicated an unknown value for AttributeName("settings").AttributeName("api_secret")
...
--- nested secret not echoed by the create response
[plan] planned = {..., settings={api_secret="s3cr3t", computed_val=(unknown), mode="fast", retries=(unknown)}, ...}
[apply] new state = {id="id-1", name="w", settings={mode="fast"}}
CORE ERROR: Provider produced inconsistent result after apply: AttributeName("settings").AttributeName("api_secret"): was "s3cr3t", but now null
```
("CORE ERROR" lines are the harness's emulation of Terraform core's checks; no `terraform` binary was available.)
- Duplicate of: [XFC-01](transformer-core.md#xfc-01) — same root cause; kept here for its additional evidence, not counted separately.

<a id="res-09"></a>

### RES-09 Changing only the `timeouts` block of a resource without an Update operation plans a destroy/recreate (or fails with "Update is not wired")
- Severity: high
- Category: bug
- Location: `pkg/generator/resource.go:737-743` (`resourceWithUnwiredUpdateRequiresReplace` — rewrites `r.Schema` only), `resource.go:866-887` (`resourceSchemaValues` appends the synthesized `timeouts` block afterwards via `resourceTimeoutsBlock`), `resource.go:806-821` (`attrWithRequiresReplace` puts `RequiresReplace` on Optional+Computed attributes), `resource_crud.go:3071-3107` (`scaffoldUpdateBody`)
- Evidence: reproduced (through the real framework server)     Confidence: confirmed
- What: for a wired resource with no usable Update, every config-settable attribute gets `RequiresReplace` so that "any configuration change proposes replacement". The `timeouts` block is synthesized outside `r.Schema` and is the one practitioner-settable thing that can still change in place. Two outcomes, both wrong for a purely client-side setting:
  1. If the resource has any Optional+Computed attribute the practitioner left unset (the common shape), the timeouts diff makes the framework mark it unknown, the plain `RequiresReplace()` modifier sees `unknown != state` and the plan becomes a **replacement** of the remote object.
  2. Otherwise Terraform plans an in-place update and apply fails with `Generated provider scaffold: Update is not wired to a remote API endpoint.` (this second outcome follows from the emitted `scaffoldUpdateBody` and was not run; outcome 1 is the one reproduced below).
  `eidos generate-config` writes `global_timeouts` into the starter `generator.yaml`, so every resource generated from a starter config carries the block.
- Trigger: resource with create/read/delete only (probe `gadget`: `POST /gadgets`, `GET|DELETE /gadgets/{gadgetId}`), `global_timeouts` configured, practitioner adds or edits `timeouts { delete = 30 }`.
- Repro: `cd $W/s2/out && go test ./internal/provider -run TestFlow2_GadgetTimeoutsNoUpdate -v`:
  ```
  HTTP> POST /gadgets {"name":"g"}
  --- add timeouts { delete = 30 }
  [plan] requires replace: [AttributeName("size")]
  ```
  (`size` is `Optional: true, Computed: true, PlanModifiers: …RequiresReplace()` and was never configured.)

<a id="res-10"></a>

### RES-10 `removed_attributes` / `removed_blocks` state upgrades fail on any non-null prior value (prior field typed Dynamic cannot decode stored JSON)
- Severity: high
- Category: bug
- Location: `pkg/generator/state_upgrade.go:558-565` and `585-596` (`priorSchemaForUpgrade`, `removedFieldAttribute`: `Schema: ir.SchemaIR{Type: ir.TypeDynamic}`)
- Evidence: reproduced (through the real framework server)     Confidence: confirmed
- What: a removed attribute/block is added to the upgrader's `PriorSchema` as a `DynamicAttribute` on the stated assumption that "Dynamic accepts any prior value, so historical state decodes regardless of the dropped field's original shape". It does not: the stored state JSON holds the value in its *original* static encoding (`"legacy":"x"`, or a list/object for a block), while tftypes decodes a `DynamicPseudoType` only from the `{"type":…,"value":…}` envelope — the same limitation this repo documents in the generated `json_convert.go` (`dynamicValueFromRaw`). The framework therefore fails the whole `UpgradeResourceState` call, so every instance with a non-null value in the removed field becomes unreadable after the provider upgrade. Because the framework already ignores state attributes that are absent from `PriorSchema`, simply omitting removed fields would work; the Dynamic placeholder is what breaks it.
- Trigger: `state_upgrades: [{from: N, removed_attributes: [legacy]}]` and a stored state where `legacy` is not null.
- Repro: `$W/s2/gen.yaml` (`state_upgrades: [{from: 0, renames: {title: name}}, {from: 1, renames: {desc: description}, removed_attributes: [legacy]}]`, `schema_version: 2`); `cd $W/s2/out && go test ./internal/provider -run TestFlow2_StateUpgrade -v`:
  ```
  v1 {"id":"w1","name":"my title","desc":"my description","legacy":null}  -> upgraded = {description="my description", id="w1", name="my title"}
  v1 {"id":"w1","name":"my title","desc":"my description","legacy":"x"}
  [upgrade] ERROR: Unable to Read Previously Saved State for UpgradeResourceState — ... AttributeName("legacy"): invalid JSON, expected "{", got "x"
  ```

<a id="res-11"></a>

### RES-11 Multi-step state upgrades silently lose data: each upgrader's prior schema reverses only its own step, but the framework runs exactly one upgrader (prior version → current)
- Severity: high
- Category: bug
- Location: `pkg/generator/state_upgrade.go:543-583` (`priorSchemaForUpgrade(r, upgrade)` — derived from the *current* schema and this one `upgrade` only), `state_upgrade.go:611-739` (`stateUpgraderFunc`), `state_upgrade.go:450-463` (`stateUpgraderMap`)
- Evidence: reproduced (through the real framework server)     Confidence: confirmed
- What: terraform-plugin-framework does not chain upgraders; the upgrader registered for version N must turn version-N state directly into the current schema. The generator builds the version-N prior schema as "current schema with step N's renames/additions/removals undone", ignoring every later step. With two or more `state_upgrades`, the schema emitted for an older version therefore names attributes by their *current* names where a later step renamed them (and lacks fields a later step removed). The framework decodes prior state with `IgnoreUndefinedAttributes`, so the mismatching stored attribute is dropped without any diagnostic and the renamed attribute comes out null. `validateStateUpgrades` accepts the configuration (it only checks a contiguous `from` chain and per-step name consistency).
- Trigger: `schema_version: 2`, `state_upgrades: [{from: 0, renames: {title: name}}, {from: 1, renames: {desc: description}}]`, and a state file still at version 0 (a user who skipped a provider release). The v0 upgrader's `PriorSchema` contains `title` and `description`; the stored `desc` value is discarded. If the later-renamed attribute is the identifier or a path-parameter attribute, the upgraded resource can no longer be read or deleted.
- Repro (`TestFlow2_StateUpgrade`, same setup as above):
  ```
  v0 {"id":"w1","title":"my title","desc":"my description","legacy":"x"}
        -> upgraded = {id="w1", name="my title"}          # description lost, no diagnostic
  ```

<a id="res-12"></a>

### RES-12 A managed resource that cannot be wired degrades to a non-functional scaffold with no generation-time diagnostic; its docs page points at warnings that do not exist
- Severity: high
- Category: silent-drop
- Location: `pkg/generator/resource_crud.go:277-341` (`planResourceWiring` returns `plan` with `wired=false` and no reason on every failure path, lines 281-291), `resource_crud.go:419-557` (`planOperation`, ten bare `return crudOperationPlan{}, false`), `pkg/generator/docs_notes.go:19-21` (`docsNotWired`: "consult the eidos generation warnings for the exact cause")
- Evidence: reproduced     Confidence: confirmed
- What: whether a resource makes real HTTP calls or is an always-failing scaffold is decided inside the generator by `planResourceWiring`, which records no reason and emits nothing through `pkg/diagnostics`. Ephemeral resources have `generator.UnwiredEphemeralDiagnostics` (wired in at `pkg/api/handler.go:931`) for exactly this purpose; managed resources have no counterpart (`grep -rn "Unwired.*Diagnostics" pkg` → ephemeral only). The provider is generated "successfully", the resource is registered, and every Create/Read/Update/Delete fails at apply time.
- Trigger: any unresolvable placeholder / required param / unsupported media type. Minimal and very common case: a child resource whose path has a parent placeholder the response schema does not echo — `POST /widgets/{widgetId}/parts`, `GET|PATCH|DELETE /widgets/{widgetId}/parts/{partId}` with `Part = {id (readOnly), name, weight}` (probe spec 1). `probe_part` is emitted with all four bodies `"... is not wired to a remote API endpoint."`, its schema has no `widget_id` attribute at all, and generation prints only an unrelated (and inaccurate — it names an attribute `widget_id` that is not in the schema) "import suppressed" warning.
- Repro:
  ```
  $ $S/bin/eidos generate --spec $W/s1/spec.yaml --dry-run | grep -i -c "wired\|scaffold"
  0
  $ grep -c "is not wired to a remote API endpoint" $W/s1/out/internal/provider/resource_part.go
  4
  $ sed -n 11p $W/s1/out/docs/resources/part.md
  ~> **Note:** This resource is not yet wired to a remote API endpoint. ... consult the eidos generation warnings for the exact cause.
  ```

<a id="res-13"></a>

### RES-13 Nested properties the renderer cannot express are dropped from the resource schema with no diagnostic (nested collections, nested free-form maps)
- Severity: high
- Category: silent-drop
- Location: `pkg/generator/resource.go:1307-1326` (`nestedResourceAttributesMap`: `if expr == nil { continue }`), `resource.go:1039-1046` (`frameworkResourceAttributeExpr`: `if strings.Contains(attrPath, ".") { return nil }`), `resource.go:1100-1153` (`resourceListElementAttributeExpr` / `resourceMapElementAttributeExpr` return nil for any element that is neither primitive nor object-like)
- Evidence: reproduced     Confidence: confirmed
- What: any nested attribute whose shape is a collection of collections (`array<array<string>>`, `map<string, array<string>>`, `map<string, map<string,int>>`) is omitted from the generated schema. These shapes are representable in terraform-plugin-framework (`ListAttribute{ElementType: types.ListType{…}}`), and for an attribute nested in a *single object* even a `DynamicAttribute` would be legal, so this is broader than the "dropped when nested inside a collection, where the framework rejects Dynamic" case mentioned in `docs/PROJECT_DESIGN.md` §23.1. No `pkg/diagnostics` entry is produced anywhere (the renderer has no diagnostics channel), contrary to the fail-loud hard rule. Consequences at runtime: the practitioner cannot configure the property, responses carrying it are ignored, and a full-body `PUT` built from the model omits it (which a replace-semantics API treats as "clear").
- Trigger: `$W/s7/spec.yaml` — `Policy.rules[].matrix` (array of array of string), `Policy.rules[].tagsByGroup` (map of array), `Policy.limits.perUser` (map of map of integer).
- Repro:
  ```
  $ $S/bin/eidos generate --spec $W/s7/spec.yaml --output $W/s7/out      # only an unrelated "import suppressed" warning
  $ grep -n "resp.Schema = " $W/s7/out/internal/provider/resource_policy.go
  ... "limits": schema.SingleNestedAttribute{Optional: true, Computed: true, Attributes: map[string]schema.Attribute{}},
      "rules": schema.ListNestedAttribute{Required: true, NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{"action": schema.StringAttribute{Required: true}}}}
  ```
  (`matrix`, `tags_by_group`, `per_user` are gone; `limits` is an object with zero attributes.)

<a id="res-14"></a>

### RES-14 A collection read whose response is a bare JSON array is wired with an object decoder — every Read fails at runtime
- Severity: high
- Category: bug
- Location: `pkg/generator/resource_crud.go:2779-2786` (`wiredReadHelperBody` switch: the collection branch requires `plan.read.responseEnvelope != ""`, everything else falls to `decodeAndApplyStmts`), `resource_crud.go:1539-1563` (`var data map[string]any` + `decoder.Decode(&data)`)
- Evidence: reproduced     Confidence: confirmed
- What: `responseIsCollection` reads select the matching element only when the array is wrapped in an envelope property. For the plainest list shape — `GET /rules` returning `[{…},{…}]` — the generator still wires the resource (no diagnostic) but emits the single-object decoder, which cannot decode an array. The resource can be created, and then every refresh/plan fails with a decode error.
- Trigger: a resource whose read operation is a placeholder-free collection GET returning `type: array` (here selected with `read_operation: listRules`; `$W/s4/spec.yaml` + `$W/s4/gen.yaml`). The enveloped twin (`zone`, `{zones: [...]}`) in the same spec gets the selecting code.
- Repro: `$S/bin/eidos generate --config $W/s4/gen.yaml --output $W/s4/out` (no warning about `rule`), then `cd $W/s4/out && go test ./internal/provider -run TestProbe4 -v` (server returns `[{"id":"r1","name":"a"},{"id":"r2","name":"b"}]`, state id `r2`):
  ```
  removed=false diags=[{Could not decode response body: json: cannot unmarshal array into Go value of type map[string]interface {} Error reading probe_rule}]
  ```

<a id="res-15"></a>

### RES-15 Generated provider does not compile when a resource has a property named `timeouts` and timeouts are configured (`Timeouts redeclared`)
- Severity: high
- Category: bug
- Location: `pkg/generator/resource.go:116-125` (`generateResourceFile` appends a `Timeouts *<Name>TimeoutsModel` model field unconditionally), `resource.go:866-887` (`resourceSchemaValues` adds a `"timeouts"` block next to a `"timeouts"` attribute), `resource_crud.go:2505-2540` (`resourceTimeoutWiringStmts` dereferences `plan.Timeouts`)
- Evidence: reproduced     Confidence: confirmed
- What: the synthesized timeouts block/model field use the fixed names `timeouts` / `Timeouts` with no collision check against the resource's own attributes or blocks. A spec property called `timeouts` yields two struct fields named `Timeouts` and code that treats the `types.String` field as the timeouts model; the schema would also declare `timeouts` both as attribute and block. Neither generation nor any diagnostic catches it. `eidos generate-config` writes `global_timeouts` into every starter `generator.yaml`, so the only precondition is the property name.
- Trigger: `global_timeouts` (or per-resource timeouts) configured + a request/response property named `timeouts`.
- Repro: `$W/s3/spec.yaml` (`Job` has `timeouts: {type: string}`) with `$W/s3/gen.yaml` (`global_timeouts: {create: 20m, delete: 10m}`):
  ```
  $ $S/bin/eidos generate --config $W/s3/gen.yaml --output $W/s3/out   # no error, no warning about it
  $ cd $W/s3/out && GOFLAGS=-mod=mod go mod tidy && go build ./...
  internal/provider/resource_job.go:42:2: Timeouts redeclared
  	internal/provider/resource_job.go:41:2: other declaration of Timeouts
  internal/provider/resource_job.go:69:22: invalid operation: plan.Timeouts != nil (mismatched types types.String and untyped nil)
  internal/provider/resource_job.go:69:44: plan.Timeouts.Create undefined (type types.String has no field or method Create)
  ```
- Also observed as: [SCH-17](gen-schema.md#sch-17).

<a id="res-16"></a>

### RES-16 Multipart create/update with two or more required file parameters does not compile (`no new variables on left side of :=`)
- Severity: high
- Category: bug
- Location: `pkg/generator/resource_crud.go:2361-2420` (`multipartBodyStmts`: per binary parameter `astgen.Assign([file, err], os.Open(...))` and `astgen.Assign([part, err], …CreateFormFile(...))`, both `:=`), `resource_crud.go:1244-1251` (`gateParamStmts`: required parameters are emitted un-nested, so the statements share one scope)
- Evidence: reproduced     Confidence: confirmed
- What: each binary formData parameter declares `file, err :=` and `part, err :=`. An optional parameter is wrapped in `if !plan.X.IsNull() { … }`, which hides the redeclaration; **required** parameters are emitted at the top level of `createRemote`, so the second required file parameter redeclares both variables. Generation reports success; the provider does not build. (Separately, on the `CreateFormFile` and `io.Copy` error paths the opened `file` is returned without being closed.)
- Trigger: a Swagger 2.0 `multipart/form-data` operation with ≥ 2 required `type: file` parameters (e.g. front/back of a document, cert + key).
- Repro: `$W/s6/spec.yaml` (`createDoc`: formData `title` string, `front` file required, `back` file required):
  ```
  $ $S/bin/eidos generate --spec $W/s6/spec.yaml --output $W/s6/out && cd $W/s6/out && GOFLAGS=-mod=mod go mod tidy && go build ./...
  internal/provider/resource_doc.go:94:12: no new variables on left side of :=
  internal/provider/resource_doc.go:99:12: no new variables on left side of :=
  ```

<a id="res-17"></a>

### RES-17 Null/unknown path-parameter values are substituted as an empty string; Delete then "succeeds" on the resulting 404
- Severity: medium
- Category: robustness
- Location: `pkg/generator/resource_crud.go:1121-1137` (`requestPathStmts`), `resource_crud.go:1259-1277` (`scalarValueExpr` / `modelFieldStringExpr`), `resource_crud.go:2945-2947` (Delete: 404 → `return`)
- Evidence: reproduced     Confidence: confirmed
- What: path placeholders are filled with `url.PathEscape(model.Field.ValueString())` (or `strconv.FormatInt(…ValueInt64(), 10)` → `"0"`) with no null/unknown/empty check. A null or unknown value silently becomes `""` (or `0`), so the request goes to a different URL: `/widgets/{id}` becomes the collection path `/widgets/`. In Delete, a 404 from that wrong URL is treated as "already deleted" and the resource is dropped from state although the remote object still exists; in Create a not-yet-known path attribute (path attributes are frequently emitted `Optional+Computed`, e.g. `organization`/`project` on the checked-in `examples/mycloud-provider/internal/provider/resource_project.go`) produces `POST /organizations//projects`, which the generated client's `url.JoinPath` then collapses to `/organizations/projects`.
  `url.PathEscape` also leaves `.`/`..` untouched and the client cleans dot segments, so an identifier of `..` addresses the parent path.
- Trigger: any path-substituted attribute that is null in state (attribute not echoed by the create response, import with an empty segment — see import finding) or unknown at create time.
- Repro (`TestProbe_DeleteNullID`; server always answers 404):
  ```
  DELETE DELETE /widgets/?force=true  diags=[] (404 => treated as deleted)
  DELETE id='..' -> DELETE / diags=[]
  DELETE id='a/b c' -> DELETE /widgets/a%2Fb%20c        (normal escaping is correct)
  ```

**Framework-level confirmation of the empty-path-parameter finding on the checked-in reference provider (addendum)**
A scratch copy of `examples/mycloud-provider` (`$W/mycloud/out`, harness added, `go test ./internal/provider -run TestFlow3_ProjectPathAttrs -v`) — `mycloud_project` has `organization`/`project` as `Optional+Computed` attributes that fill `/organizations/{organization}/projects/{project}`:
```
--- create with organization unset
HTTP> POST /organizations/projects {"name":"web"}                 # {organization} was unknown → "" → segment collapsed
--- create with organization set, API does not echo a 'project' property
[apply] new state = {id=2, name="web", organization="acme"}
--- refresh
HTTP> GET /organizations/acme/projects/                           # 404 → resource silently dropped from state
--- destroy
HTTP> DELETE /organizations/acme/projects/                        # 404 → reported as destroyed; remote object orphaned
```

<a id="res-18"></a>

### RES-18 Read never clears an attribute the API stops returning — out-of-band removal of an optional field is invisible (no drift detection)
- Severity: medium
- Category: bug
- Location: `pkg/generator/resource_crud.go:2785` (`wiredReadHelperBody` → `decodeAndApplyStmts(..., "state", ...)`); runtime helper `pkg/generator/internal/schema/json_convert.go:143-150` (`if !ok { continue }`)
- Evidence: reproduced     Confidence: confirmed
- What: Read applies the response onto the *prior state* model and skips every key the response does not contain. For APIs that omit null/empty properties (the usual `omitempty` behaviour), a field that was cleared or removed remotely keeps its old value in state indefinitely, so Terraform reports "no changes" while the remote object differs. The same merge-onto-prior-state approach is what protects top-level write-only values, but it is applied to every attribute rather than only to those the API is known not to return.
- Trigger: `description = "old description"`, `tags = ["a"]` in state; the remote object is edited so both are unset; `GET` returns `{"id":"w1","name":"w"}`.
- Repro (`TestProbe_ReadDriftOmitted`):
  ```
  READ GET /widgets/w1
  after read (API omitted description+tags): description="old description" tags=["a"]
  ```

<a id="res-19"></a>

### RES-19 Optional query/header/cookie/form parameters are gated on `IsNull()` only — an unknown (not yet computed) value is sent as an empty string
- Severity: medium
- Category: bug
- Location: `pkg/generator/resource_crud.go:1244-1251` (`gateParamStmts`: `if !<model>.<field>.IsNull()`), used by `paramSetStmts` (1308-1331), `requestHeaderStmts` (1182-1196), `requestCookieStmts` (1202-1219), `formBodyStmts` (2312-2332), `multipartBodyStmts` (2419)
- Evidence: reproduced (through the real framework server)     Confidence: confirmed
- What: the helper's comment asserts that "user-supplied optional parameters are either set (known) or null at apply time, so IsNull is the correct gate". That is false for `Optional+Computed` attributes — which is what a parameter becomes whenever a response/body property has the same name: unconfigured, it is *unknown* during Create. `IsNull()` is false for an unknown value and `ValueString()` returns `""` (`ValueInt64()` → `0`, `ValueBool()` → `false`), so the request carries `?region=` / `X-Header:` / `count=0` instead of omitting the parameter.
- Trigger: `POST /{apiVersion}/things?region=…` (optional query `region`) whose body schema also has a `region` property; practitioner does not set `region`.
- Repro: `$W/s5/spec.yaml`; `cd $W/s5/out && go test ./internal/provider -run TestFlow5 -v` (config: `name = "t"` only):
  ```
  [plan] planned = {id=(unknown), name="t", region=(unknown)}
  HTTP> POST /v4/things?region= {"name":"t"}
  ```

<a id="res-20"></a>

### RES-20 A `%` in a spec error-response description is emitted as a `fmt.Sprintf` format string — generated provider fails `go vet` (and therefore `go test`) and prints garbled diagnostics
- Severity: medium
- Category: bug
- Location: `pkg/generator/resource_crud.go:1502-1510` (`apiErrorDetailStmts`: `astgen.Lit(description+": %s")` passed to `fmt.Sprintf`); contrast `pkg/generator/resource_etag.go:109-111` (`addConditionalErrorMapping`), which does escape `%` → `%%` for the same text
- Evidence: reproduced     Confidence: confirmed
- What: the OpenAPI response `description` of every documented 4xx/5xx code is concatenated verbatim into a Sprintf format. Any literal `%` becomes a verb: the real API error is swallowed as the argument of the wrong verb, or the message contains `%!d(MISSING)`. `go vet`'s printf check — which `go test` runs by default — rejects the package, so the generated provider's own test suite cannot run.
- Trigger: e.g. `"409": {description: "Quota exceeded: 100% of the job limit is used"}` on any wired CRUD operation.
- Repro: `$W/s3b/spec.yaml`; `$S/bin/eidos generate --spec $W/s3b/spec.yaml --output $W/s3b/out && cd $W/s3b/out && GOFLAGS=-mod=mod go mod tidy && go vet ./...`:
  ```
  internal/provider/resource_job.go:103:91: fmt.Sprintf format % o has arg apiErr.Error() of wrong type string
  internal/provider/resource_job.go:111:98: fmt.Sprintf format %d reads arg #2, but call has 1 arg
  ```
  generated line 103: `resp.Diagnostics.AddError("Error creating probe3_job", fmt.Sprintf("Quota exceeded: 100% of the job limit is used: %s", apiErr.Error()))`

<a id="res-21"></a>

### RES-21 `2XX` / `default`-only success responses are narrowed to a single hard-coded status; the generic-2xx branch of `successCondition` is unreachable
- Severity: medium
- Category: bug (cross-scope: the narrowing is in `pkg/api`, the emitted check is in scope)
- Location: `pkg/generator/resource_crud.go:1446-1460` (`successCondition`: `len(sc) == 0` → `>= 200 && < 300` fallback); `pkg/api/handler.go:3687-3703` (`successCodesFromResponses`) + `handler.go:3733-3739` (`parseStatusCode` rejects `2XX`) + `handler.go:3310-3319` (`defaultSuccessCodes`)
- Evidence: reproduced     Confidence: confirmed
- What: the emitter compares the response status for exact equality with the IR's `SuccessCodes` and only falls back to "any 2xx" when the list is empty. The list is never empty: when an operation declares its success as the OpenAPI range `2XX` (or only `default`), `successCodesFromResponses` discards the key and substitutes method defaults (`PUT/PATCH/GET → 200`, `POST → 201|200`, `DELETE → 204|200`). An API documented as "any 2xx" that answers `204` to a PUT is therefore reported as `Error updating …` after the update has already been applied remotely (state is left at the prior values), and a `202` to a DELETE documented with `default` only is an error.
- Trigger: `put: responses: {"2XX": …}` in `$W/s3b/spec.yaml`.
- Repro: generated `$W/s3b/out/internal/provider/resource_job.go:257`: `if !(httpResp.StatusCode == 200) {` for the update whose only declared response is `2XX`.

<a id="res-22"></a>

### RES-22 ImportState ignores `req.Identity`: import-by-identity is advertised (`RequiredForImport: true`) but always fails or imports an empty ID
- Severity: medium
- Category: bug
- Location: `pkg/generator/import.go:24-83` (`importStateBody` — only ever reads `req.ID`), `pkg/generator/resource.go:680-719` (`resourceIdentitySchemaValues` / `resourceIdentityAttributeExpr`: every identity attribute `RequiredForImport: true`)
- Evidence: reproduced (through the real framework server)     Confidence: confirmed
- What: resources paired with a list resource implement `ResourceWithIdentity` and declare all identity attributes `RequiredForImport`, which is the framework's contract for `import { identity = { … } }` (Terraform 1.12+). When Terraform imports by identity, `req.ID` is empty and the values arrive in `req.Identity`. The generated `ImportState` never looks at it: a composite format does `strings.Split(req.ID, ":")` and reports `Unexpected Import Identifier … Got ""`; a simple format does `resp.State.SetAttribute(ctx, path.Root("id"), req.ID)`, storing an empty string and letting the follow-up Read hit the collection URL (see the path-parameter finding).
- Trigger: any generated resource with an identity schema (all seven resources in `examples/mycloud-provider`), imported with an `identity` block.
- Repro (`$W/mycloud/out`, `go test ./internal/provider -run TestFlow3_ImportByIdentity -v`; request carries `Identity = {organization="acme", project="web"}` and no ID):
  ```
  [import-by-identity] ERROR: Unexpected Import Identifier — Expected import identifier with format "{organization}:{project}". Got "".
  imported resources: 0
  ```

<a id="res-23"></a>

### RES-23 `import_format` attributes are not validated against the schema — a typo or a non-primitive target generates an ImportState that always fails at runtime
- Severity: medium
- Category: robustness
- Location: `pkg/generator/import.go:351-363` (`validateImportIDFormat`: only checks that the format parses), `import.go:105-112` (`importAttributeType`: "Unknown attribute names default to TypeString"), `import.go:133-148` (`importSetStmts`: anything not int/float/bool is stored verbatim)
- Evidence: reproduced (through the real framework server)     Confidence: confirmed
- What: the file states "Malformed import formats are rejected by validateImportIDFormat at generation time", but the validation never checks that each `{name}` is an attribute of the resource, nor that it is a scalar. Unknown names are assumed to be strings; list/map/object attributes have an empty `Schema.Type` and take the same verbatim path. Generation succeeds without a diagnostic and the emitted `resp.State.SetAttribute(ctx, path.Root("<name>"), …)` fails for every import.
- Trigger: `import_format: "{nme}:{id}"` (typo for `name`) or `import_format: "{tags}"` (a list attribute) in `resource_overrides` (`$W/s8/gen.yaml`).
- Repro: `$S/bin/eidos generate --config $W/s8/gen.yaml --output $W/s8/out` (no error), `cd $W/s8/out && go test ./internal/provider -run TestFlow8 -v`:
  ```
  [import probe_gadget] ERROR: State Write Error — ... AttributeName("nme") still remains in the path: could not find attribute or block "nme" in schema
  [import probe_widget] ERROR: Value Conversion Error — ... can't use tftypes.String<"w1"> as value of List with ElementType basetypes.StringType
  ```
- Also observed as: [XFF-03](transformer-features.md#xff-03).

<a id="res-24"></a>

### RES-24 A path parameter with several enum values is silently pinned to the first one (no diagnostic, no attribute)
- Severity: medium
- Category: silent-drop
- Location: `pkg/generator/resource_crud.go:883-885` (`resolvePathSubstitution` → `staticPathValue`), `resource_crud.go:906-930` (`staticPathValue`: const → default → `EnumValues[0]`)
- Evidence: reproduced     Confidence: confirmed
- What: when a placeholder matches no attribute, the generator hard-codes `url.PathEscape("<first enum value>")` into every CRUD path. For a multi-valued enum this is an arbitrary choice between documented alternatives made inside the emitter; nothing is reported through `pkg/diagnostics`, the value is not configurable, and the docs do not mention it. The only output for the resource is an unrelated "import suppressed" warning that names a non-existent `api_version` attribute.
- Trigger: `/{apiVersion}/things` with `apiVersion: {type: string, enum: [v4, v4beta]}`.
- Repro: `$S/bin/eidos generate --spec $W/s5/spec.yaml --dry-run | grep -ic "apiVersion\|v4"` → `0`; generated `$W/s5/out/internal/provider/resource_thing.go:81`: `reqPath = strings.ReplaceAll(reqPath, "{apiVersion}", url.PathEscape("v4"))`.

<a id="res-25"></a>

### RES-25 Scaffold Create fails *and* writes a fabricated object (`id = "generated"`, unknown values) into state; refresh and destroy of that object then fail forever
- Severity: medium
- Category: bug
- Location: `pkg/generator/resource_crud.go:3014-3039` (`scaffoldCreateBody`: `AddError(...)`, then `createIDInitialization`, then `stateSetStmt("plan")`), `pkg/generator/resource.go:564-629` (`idPlaceholders`, `createIDInitialization`), `resource_crud.go:3043-3065` (`scaffoldReadBody`), `3111-3132` (`scaffoldDeleteBody`)
- Evidence: reproduced at the provider protocol level     Confidence: confirmed for the provider response; likely for the Terraform-core consequence (core persists a non-null state returned alongside create errors as a tainted object)
- What: the "honest scaffold" Create reports "Create is not wired to a remote API endpoint" but still returns a new state built from the plan with an invented identifier (`"generated"`, `1`, `1.0`, `true`) and the plan's unknown values left in place. No remote object exists. Once that object is in state, every plan fails in refresh (`Read is not wired…`) and `terraform destroy` fails (`Delete is not wired…`), so one attempted apply of a scaffolded resource blocks the whole workspace until `terraform state rm`. Returning the error without touching `resp.State` would keep the failure contained.
- Trigger: applying any resource that was generated unwired (see the "no generation-time diagnostic" finding — the practitioner may not know it is a scaffold).
- Repro: `cd $W/s1/out && go test ./internal/provider -run TestFlow6 -v` (`probe_part`):
  ```
  [apply] ERROR: Generated provider scaffold — Create is not wired to a remote API endpoint.
  [apply] new state = {id="generated", name="p", weight=(unknown)}
  --- refresh
  [read] ERROR: Generated provider scaffold — Read is not wired to a remote API endpoint.
  --- destroy
  [apply] ERROR: Generated provider scaffold — Delete is not wired to a remote API endpoint.
  ```

<a id="res-26"></a>

### RES-26 `ModelFile` / `ValueMappersFile` (`model.go`, `mapper.go`) are never called: documented output files `internal/provider/model_<name>.go` and `internal/protocol/value_mappers.go` are not generated
- Severity: medium
- Category: docs (+ dead code)
- Location: `pkg/generator/model.go:15-28` (`ModelFile`, `ModelFiles`), `pkg/generator/mapper.go:14-17` (`ValueMappersFile`); backing emitters `pkg/generator/internal/schema/model.go` (218 lines) and `internal/schema/mapper.go` (1744 lines); docs: `docs/usage.md:1099,1111-1112`, `docs/PROJECT_DESIGN.md:937-938,1416,1426-1427,1436,2138,2705,2717`
- Evidence: reproduced     Confidence: confirmed
- What: `grep -rn "ModelFiles(\|ModelFile(\|ValueMappersFile(" pkg cmd` finds callers only in `*_test.go`; `build_files.go` assembles the provider from `JSONConvertFile`, `ETagHelpersFile`, `ValidatorsFile`, resource files etc. and never adds these. Yet both docs list the files in the generated layout and PROJECT_DESIGN §7.5/§9.4 describes "State conversion … handled by generated `XxxModelFromValue()` / `XxxModelToValue()` value mappers in `internal/protocol/value_mappers.go`" as how the provider works. About 2,000 lines of emitter (with their own tests, e.g. `TestModelFile_NameCollisionsCompiles`) are maintained for output no provider contains.
- Trigger / Repro: `$S/bin/eidos generate --spec $W/s1/spec.yaml --output $W/s1/out; ls $W/s1/out/internal` → `client  provider` (no `protocol/`, no `model_*.go`).
- Duplicate of: [DCS-04](docs.md#dcs-04) — same root cause; kept here for its additional evidence, not counted separately.

<a id="res-27"></a>

### RES-27 `json_convert.go` (Go source) is emitted with `text/template` + hand-formatted `%q` strings, not `astgen`
- Severity: low
- Category: maintainability (hard-rule violation: "Go source is emitted only via `pkg/generator/astgen` … `text/template` is for text files only")
- Location: `pkg/generator/json_convert.go:22-29` (`JSONConvertFile` → `Template("internal/provider/json_convert.go", schema.JSONConvertTemplate, …)`), `json_convert.go:45-82` (`renderWireNames` builds Go map-literal source with `fmt.Fprintf(&b, "\t%q: {\n", m)`); also `pkg/generator/validators.go:23-31` (`noValidatorsFile` writes Go source as a raw byte string)
- Evidence: read-only     Confidence: confirmed
- What: the ~870-line runtime conversion file that every wired CRUD body depends on is a `text/template` whose `{{.WireNamesBody}}` is a pre-rendered Go source fragment, and feature toggles (`IncludeXML`, `IncludeWirePath`, `IncludeUnion`) are template conditionals. `IncludeUnion` is derived by string-searching the rendered Go text: `strings.Contains(renderWireNames(provider), "#union")` — which also renders the whole map twice and would be true for any spec property whose wire name merely contains `#union`. This is the pattern AGENTS.md forbids for Go output; the code is only kept compiling by `format.Source` in `harness.go`.
- Trigger: n/a (structural). Output is currently valid Go because `%q` yields Go string literals.
- Duplicate of: [DCS-17](docs.md#dcs-17) — same root cause; kept here for its additional evidence, not counted separately.

<a id="res-28"></a>

### RES-28 The `import_format` / `id_attribute` override warning is written with `log.Printf`, not `pkg/diagnostics`
- Severity: low
- Category: silent-drop (fail-loud channel)
- Location: `pkg/generator/import.go:356-361` (`validateImportIDFormat`: `log.Printf("resource %q: %s", r.Name, parsed.warning)`), produced at `import.go:253-270`
- Evidence: reproduced     Confidence: confirmed
- What: the "(L-44) surface it so a config mistake here is visible" warning goes to the process's standard logger. It is absent from the `Diagnostics:` section of the CLI summary, from `--dry-run-output`, and from the `eidos api` / `eidos mcp` responses (which only carry `diagnostics.Diagnostics`), and it is printed from inside `ResourceFile` rendering, i.e. as a side effect of code generation.
- Trigger: `id_attribute: id` together with `import_format: "{gadgetId}"` (`$W/s9/gen.yaml`).
- Repro: `$S/bin/eidos generate --config $W/s9/gen.yaml --output $W/s9/out >stdout.txt 2>stderr.txt` →
  `stderr.txt: 2026/11/28 09:22:14 resource "gadget": import id format "{gadgetId}" names attribute "gadgetId", but id_attribute "id" overrides it; importing into "id"`; `grep -c gadgetId stdout.txt` → `0`.

<a id="res-29"></a>

### RES-29 Minor issues (read-only, not reproduced individually)
- Severity: low
- Category: robustness / maintainability
- Evidence: read-only     Confidence: likely
- Items:
  1. **Unbounded success-body decode** — `pkg/generator/resource_crud.go:1544-1563` (`decodeAndApplyStmts`, and the two collection variants at 1721-1740 / 1941-1960) emit `json.NewDecoder(httpResp.Body)` straight on the response; only error bodies are capped (`client.NewAPIError`, 1 MiB). A misbehaving or hostile endpoint can make the provider buffer an arbitrarily large document.
  2. **ETag capture decides "is this an update" from the HTTP verb** — `pkg/generator/resource_etag.go:204-206` (`isUpdate := op.method == "PUT" || op.method == "PATCH"`; `if bodyField == "" || (isUpdate && !op.ifMatchParam) { return stmts }`). A put-as-create Create (method PUT, never has `ifMatchParam`) therefore skips the body-ETag fallback, and an Update mapped to POST skips the "differs from the If-Match just sent" guard that protects against re-storing the stale ETag after a body-less response. The role (create vs update) is known to the callers but not passed.
  3. **`read_collection_path` wildcard iterates a Go map at provider runtime** — `resource_crud.go:2070-2092` (`finalCollectionSegmentStmts`, `for _, val := range data`): the order in which sibling arrays are concatenated is random per call; combined with the "identifier is null → fall back to the first element" branch (`resource_crud.go:1889-1911`) the provider can track a different object on each refresh.
  4. **Stale / contradictory comments in `state_upgrade.go`** — `state_upgrade.go:25-35` (`stateUpgradeNeedsAttr`: "priorSchemaForUpgrade currently copies every current attribute … this returns false for every production resource") and `state_upgrade.go:655-664` ("attribute additions are NOT modeled") describe the code before `added_attributes` existed; `priorSchemaForUpgrade` (543-557) now omits added attributes, so both comments are wrong about when the null-initialisation branch and the `attr` import fire.
  5. **Error selection in `validateStateUpgrades` depends on map iteration order** — `state_upgrade.go:196-219`, `225-239`, `260-282` range over `upgrade.Renames` / `BlockRenames` and return the first violation found, so a config with two mistakes reports a different one from run to run (generation-time message only, not generated code).
  6. **`Location`-header id fallback keeps any query string/fragment** — `resource_crud.go:2649-2669` trims trailing `/` and takes everything after the last `/`; `Location: /widgets/123?expand=all` yields the id `123?expand=all`.

## Not reviewed in this area

- **XML request bodies** (`xmlBodyStmts`, `mapToXML` path) and **`application/x-www-form-urlencoded` bodies**
  (`formBodyStmts`) were read but not generated/executed; only the multipart branch was exercised.
- **Per-operation security selection** (`applySecurityRequirements`, `newRequestCall`, `WithSchemes` /
  `WithSecurityAlternatives`) was read only; the generated client that interprets it belongs to another reviewer.
- **Nested collection reads** (`read_collection_path`, `decodeAndApplyNestedCollectionReadStmts`,
  `collectionPathStmts`) and the **response envelope / inner-path unwrapping** were read only (the direct collection
  read was generated and run). **Path-parameter overrides/transforms** (`path_params`, `path_param_transforms`,
  `enumEquivalentAttribute`, UID placeholder preference) were read only.
- **ETag flows** (`resource_etag.go`, `etag_helpers.go`): generated from `test/specs/etag-concurrency.yaml` and the
  emitted Create/Read/Update/Delete + private-state code was reviewed, but 412/428 handling, weak ETags and missing
  headers were not driven through the harness; only one low-severity read-only issue is reported.
- **State upgrades involving blocks** (`block_renames`, `added_blocks`, `removed_blocks`) and the
  null-initialisation branch for `added_attributes` were read only; attribute renames/removals were executed.
- **Resource identity** (`identitySetStmts`, `identityPathParamField`) was only exercised via the checked-in mycloud
  provider (import by identity); identity population after Create/Read/Update was not separately probed.
- **Discriminated-union / `VariantUnion` attribute rendering** and the validator/plan-modifier emission that
  `resource.go` delegates to `internal/schema` were not audited (owned by another reviewer); likewise the runtime
  helper template `internal/schema/json_convert.go` was read only as far as needed to explain the CRUD findings.
- Several root causes sit partly outside this scope and are flagged as such in the findings (`pkg/api` success-code
  narrowing; the transformer's Optional+Computed flagging of path attributes; `writeOnly: true` auto-detection).
  They were not investigated beyond confirming the generated behaviour.
- No end-to-end run with a real `terraform` binary (see "How the findings were reproduced").
