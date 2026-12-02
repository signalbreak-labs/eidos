# Audit findings — Generator — data sources, list resources, ephemeral resources, actions, functions

Part of the [Eidos audit register](../AUDIT_FINDINGS.md) (summary, index and cross-cutting findings live there). Tracking only — nothing here has been fixed.

- Scope: `pkg/generator/datasource*.go`, `list*.go`, `ephemeral*.go`, `action*.go`, `function.go`
- Review status: complete (first pass by one reviewer, then every by-reading entry re-checked at runtime by a second)
- Lead check: Ten of the thirteen entries first recorded from reading were reproduced by the second reviewer against an in-process protocol-6 server; none was refuted; two were raised in severity. Lead re-ran the `<x>_list` name collision (provider does not build).
- Findings: 22 (plus 1 recorded here that duplicate a finding in another area)

Paths such as `$S/...` and `$W/...` in reproductions are the reviewer's throwaway work directories, not part of the repository; the triggering spec fragment and the observed output are quoted inline.

## Reviewer's method notes

Scope: `pkg/generator/{datasource,datasource_crud,ephemeral,ephemeral_crud,list,list_crud,action,action_crud,function}.go` plus the IR they consume.

Status of this report: first pass cut short; a second verification pass (below) reproduced or re-read every read-only finding and added findings 20-23.

Original first-pass status: the audit was cut short. All nine generator files and the six IR files were read in full. Only the ephemeral findings were exercised at runtime (generated provider built, vetted, and driven through the real framework protocol-6 server). Everything else is from reading the emitters and the checked-in generated example, and is marked `read-only`. Nothing in the repo was modified.

Repro environment used below:

```
S=$S
W=$S/work/gen-bodies
W2=$S/work/gen-bodies-2
source $S/env.sh
```

Second pass (verification): every read-only finding was re-checked against the code and, where practical, reproduced by generating a provider into `$W2/out-*` and driving it through the framework's protocol-6 server in-process (`$W2/harness/zz_audit_harness_test.go.tmpl` + `$W2/harness/zz_audit2_test.go`, installed into each `out-*/internal/provider/`). Specs: `$W2/specs/shop.yaml` (nested list resource `/teams/{team}/widgets`, data source `/reports/{report_id}`, action `/teams/{team}/widgets/{widget_id}/restart`, list data source `/gadgets`), plus `dyn.yaml`, `fn.yaml`, `fn2.yaml`, `coll.yaml`, `iplist.yaml`, `env.yaml`. Pagination variants use `$W2/{link,cursor,offset,lro}.yaml` as `--config`, output in `$W2/out-{link,cursor,offset,lro}`. Generic runner:

```
cd $W2/out-<variant> && GOFLAGS=-mod=mod go mod tidy && go test ./internal/provider -run <Test> -v
```

**Wired vs scaffolded today, per construct kind**

| Kind | Wired when | Otherwise | Generation-time notice when unwired |
|------|-----------|-----------|-------------------------------------|
| Data source `Read` | Schema has at least one Computed attribute, method and path are set, every path placeholder resolves to a primitive attribute, no formData, every required query/header/cookie param resolves (`planDataSourceWiring`, `datasource_crud.go:59-164`). Top-level array responses use the paginated list variant. | `AddError("Generated provider scaffold", "Read is not wired to a remote API endpoint.")`, then `State.Set(config)` (`datasource.go:284-314`). It is an error, not a warning. A 404 on a wired read is also an error. | None (finding 21). |
| Ephemeral `Open` | Result schema has attributes, mapping resolves, body is absent or JSON, and (bodiless only) every required config attribute is referenced (`planEphemeralOpen`, `ephemeral_crud.go:282-353`). | `AddError` scaffold (`ephemeral_crud.go:411-444`). | Yes, a Warning from `UnwiredEphemeralDiagnostics`. |
| Ephemeral `Renew` / `Close` | Only if Open is wired, the operation is bodiless, and its params resolve against the **config** schema (`planEphemeralLifecycle`, `ephemeral_crud.go:188-225`). | `AddError("… is not wired to a remote API endpoint.")` on every call (`ephemeral.go:315-321`). | **None** (see finding 2). |
| List resource `List` | Identity schema non-empty, bodiless, params resolve against the config schema (`planListResourceWiring`, `list_crud.go:62-129`). | Error result via `ListResultsStreamDiagnostics` (`list.go:378-401`). | None (finding 21). |
| Action `Invoke` | Mapping resolves; JSON body allowed; a bodiless invoke must reference every required config attribute (`planActionOperation`, `action_crud.go:152-216`). No 202/polling, response body not decoded (documented limit). `ModifyPlan`/`ValidateConfig` are emitted only when wired. | `AddError` scaffold (`action_crud.go:222-243`). | None (finding 21). |
| Function `Run` | Never. | Always `function.NewFuncError("Run is not wired to a remote API endpoint.")` (`function.go:119-139`). No HTTP call, so functions stay pure. | **None** (see finding 13). |

Doc accuracy: `docs/usage.md:1357` describes this correctly. `AGENTS.md` (hard rule "Generated bodies must be honest") and `README.md:52-55` are stale (finding 14).

Also established by reading: all five `*File` entry points route through `renderEntitySafely` (`datasource.go:31`, `ephemeral.go:32`, `list.go:34`, `action.go:23`, `function.go:23`), and no map iteration reaches emitted order in these nine files (the only maps are sorted afterwards or used for lookup).

---


**Unverified leads**

## Findings

<a id="bod-01"></a>

### BOD-01 Wired ephemeral Renew/Close makes Open fail: lifecycle params are stashed in private state as raw bytes, not JSON
- Severity: high
- Category: bug
- Location: `pkg/generator/ephemeral_crud.go:550-574` (`privateParamStashStmts`), value built at `:562-565`; read side `:580-600`, `:654-686`
- Evidence: reproduced     Confidence: confirmed
- What: Open stashes each lifecycle parameter with `resp.Private.SetKey(ctx, "eidos.param.<Field>", []byte(<string value>))`. The framework requires private-state values to be valid JSON (`terraform-plugin-framework@v1.19.0/internal/privatestate/data.go:355`, `json.Valid(value)`), so any ordinary string fails. Emitted line: `resp.Diagnostics.Append(resp.Private.SetKey(ctx, "eidos.param.Role", []byte(config.Role.ValueString()))...)`.
- Trigger: any ephemeral resource whose renew/close path (or query/header/cookie) uses a config attribute, e.g. `POST /roles/{role}/credentials` with `DELETE /roles/{role}/credentials/close`. With `role = "admin"` the open HTTP call succeeds and the credential is issued, then Open returns an error and the result is discarded. It only works when the value happens to be a JSON literal (`12345`, `true`).
- Related: there is no check for a missing key on the read side. In the failing case, Close with empty private state sent `DELETE /roles/credentials/close` (placeholder replaced by an empty string). A null optional parameter stashes as zero bytes, which `SetKey` treats as a delete, so Renew/Close would send it as an empty value (reasoned, not run).
- Repro:
  ```
  cd $W && $S/bin/eidos generate --spec specs/eph-life.yaml --output out-eph-life
  $W/harness/install.sh $W/out-eph-life
  cd $W/out-eph-life && GOFLAGS=-mod=mod go mod tidy && go build ./... && go vet ./... \
    && go test ./internal/provider -run TestAuditEphemeralPrivateState -v
  ```
  ```
  (role=admin) Open DIAG [ERROR] JSON Invalid: Values stored in private state must be valid JSON.
      The value being supplied for key "eidos.param.Role" is invalid.
  Open result=…<"access_key":String<null>, "role":String<"admin">, "secret_key":String<null>> private=""
  requests: [POST /roles/admin/credentials DELETE /roles/credentials/close]
  (role=12345) Open: no diagnostics … private="{\"eidos.param.Role\":\"MTIzNDU=\"}"
  requests: [POST /roles/12345/credentials DELETE /roles/12345/credentials/close]
  ```

<a id="bod-02"></a>

### BOD-02 Ephemeral with wired Open but unwired Close/Renew errors on every Close, with no generation-time diagnostic
- Severity: high
- Category: bug
- Location: `pkg/generator/ephemeral.go:308-335` (`ephemeralLifecycleMethodDecl`, scaffold at `:315-321`); `pkg/generator/ephemeral_crud.go:134-143` and `:188-225` (lifecycle params resolved only against `er.ConfigSchema.Attributes`; any body rejected at `:197`); `:85-104` (`UnwiredEphemeralDiagnostics` checks only `plan.wired`, i.e. Open)
- Evidence: reproduced     Confidence: confirmed for the provider behavior; likely for the effect on a Terraform run (core not executed)
- What: when the spec declares a renew/close operation that cannot be wired, the generator still asserts `EphemeralResourceWithRenew`/`WithClose` and emits a method that unconditionally calls `AddError`. Close is called by Terraform after every use, so a resource whose Open works still ends every run with an error. The common shape cannot be wired at all: a lifecycle operation keyed by a server-assigned id (`lease_id` exists only in the result schema) never resolves, because resolution looks only at config attributes, even though the stash comment at `ephemeral_crud.go:452-454` says it runs after decode "so server-assigned identifiers are what Renew/Close use". A body-bearing renew (`POST /leases/renew` with `{lease_id}`) is rejected too. Nothing is reported at generation time.
- Trigger: `POST /leases` (open) + `DELETE /leases/revoke?lease_id=` (close) + `POST /leases/renew` with a JSON body.
- Repro: same build as finding 1, `-run TestAuditEphemeralLeaseCloseScaffold`.
  ```
  Open: no diagnostics
  Open result=…<"lease_id":String<"l-1">, "role":String<"admin">, "secret":String<"s3cr3t">, "ttl":Number<"60">>
  Close DIAG [ERROR] Generated provider scaffold: Close is not wired to a remote API endpoint.
  requests: [POST /leases]
  ```
  Generation output for the spec listed only `[info] resource name collision …` lines; no warning about `create_lease` Renew/Close.

<a id="bod-03"></a>

### BOD-03 List resource identity falls back to the item's `id` for every identity attribute, including parent path parameters
- Severity: high
- Category: bug
- Location: `pkg/generator/list_crud.go:140-157` (`listIdentityKeys` always appends `"id"`), `:550-623` (probe loop, fallback at `:591-600`); identity attributes come from the instance path's parameters in `pkg/api/handler.go:4152` (`listResourceFromOperation`)
- Evidence: reproduced     Confidence: confirmed
- What: each identity attribute is probed as item[wire name], then `item.metadata[...]`, then item[attr name], then item[`"id"`]. For a nested collection such as `/workspaces/{workspace}/instances`, the identity is `{workspace, name}`. If items do not echo `workspace`, the generated code takes the item's own `id` as the workspace. The correct source is the list config, which already holds the value used to build the request path. Checked-in output: `examples/mycloud-provider/internal/provider/list_instance.go:79-98` (`workspaceValue, ok = itemMap["id"]`) and `list_list_tasks.go:80-119` (`organization`, `project`). The reference spec hides this because every item schema echoes its parent path parameters.
- Trigger: any child collection whose items carry `id` but not the parent path parameter (the usual REST shape). `terraform query` would return identities with the wrong parent value, or a per-item "missing identity attribute" error when there is no `id` either. Whether a numeric `id` is coerced or rejected for a string identity attribute was not verified.
- Repro: `$S/bin/eidos generate --spec $W2/specs/shop.yaml --output $W2/out-shop`, then `go test ./internal/provider -run TestAuditListIdentity -v` (config `team = "acme"`, server returns `[{"id":"w1","name":"alpha","apiVersion":"v1"}, …]`, items do not echo `team`):
  ```
  result 1: display="" identity=…<"team":tftypes.String<"w1">, "widget_id":tftypes.String<"w1">>
  result 2: display="" identity=…<"team":tftypes.String<"w2">, "widget_id":tftypes.String<"w2">>
  requests: [GET /teams/acme/widgets]
  ```
  The request went to team `acme`; every identity says `team = "w<n>"` (the item's own id), so importing from these identities targets the wrong parent.
- Verification: independently confirmed by reading `pkg/generator/list_crud.go:140-157` (`listIdentityKeys` always appends `"id"`) and `:550-610`; `config` (which holds `Team`) is never consulted when building the identity.

<a id="bod-04"></a>

### BOD-04 Generated Renew is never invoked: Open never sets `RenewAt`
- Severity: medium
- Category: gap
- Location: `pkg/generator/ephemeral_crud.go:464-494` (`wiredEphemeralOpenBody`), comment at `:619-625` ("RenewAt is left unset")
- Evidence: reproduced (`renewAt=0001-01-01 00:00:00 +0000 UTC` in every Open response of the finding 1 and 2 runs)     Confidence: confirmed that it is unset; likely that Terraform therefore never calls Renew (per the framework doc on `OpenResponse.RenewAt`, `ephemeral/open.go:58-65`)
- What: the provider implements `EphemeralResourceWithRenew` and emits a wired Renew body, but Terraform schedules Renew only from `RenewAt`. A credential with a TTL shorter than the run expires even though the spec declared a renew endpoint. `docs/PROJECT_DESIGN.md:130` and `docs/usage.md:1357` say Renew "wires" and do not mention this.
- Trigger: any ephemeral with a renew operation.

<a id="bod-05"></a>

### BOD-05 Required request-body input is demoted to Optional+Computed when the response echoes it
- Severity: medium
- Category: bug
- Location: `pkg/generator/ephemeral.go:421-470` (`ephemeralMergedAttributes`; demotion at `:442-446` and `:452-457`)
- Evidence: reproduced     Confidence: confirmed
- What: an attribute present in both config and result has `Required` cleared and becomes `Optional: true, Computed: true`. Validation then accepts a config that omits a field the API requires, and Open sends the request without it.
- Trigger: request body `required: [role]`, response also has `role`. Emitted schema: `"role": ephemeralschema.StringAttribute{Optional: true, Computed: true}`.
- Repro: `-run TestAuditEphemeralLeaseCloseScaffold` → `Validate(no role): no diagnostics`, then `POST /leases` is sent with no `role`.

<a id="bod-06"></a>

### BOD-06 Ephemeral whose open response is not a JSON object is wired but can never succeed; the generated happy-path test still passes
- Severity: medium
- Category: bug
- Location: `pkg/transformer/ephemeral.go:355-366` (non-object response becomes a single Computed `result` attribute); `pkg/generator/ephemeral_crud.go:116-121` (that attribute satisfies the "has result output" gate) and `:519` (`decodeAndApplyStmts` decodes into `map[string]any`)
- Evidence: reproduced     Confidence: confirmed
- What: a response declared as `type: string` (or array, number) produces a wired Open that decodes the body as an object and fails. The generated `ephemeral_create_session_remote_test.go` happy path feeds `"{}"` and asserts only "no errors", so it passes. The `result` attribute is also never marked Sensitive in this branch. Whether single-object data sources have the same gap was not checked.
- Trigger: `POST /session` returning `"sess-abc123"`.
- Repro: `-run TestAuditEphemeralScalarResponse`
  ```
  Open DIAG [ERROR] Error opening ephemeral resource vaulty_create_session: Could not decode response body:
    json: cannot unmarshal string into Go value of type map[string]interface {}
  ```

<a id="bod-07"></a>

### BOD-07 List resources ignore the pagination configuration that list data sources honor
- Severity: medium
- Category: bug
- Location: `pkg/generator/list_crud.go:417-423` (`params.Set("page", "1")`, unconditional), `:432` (`listNextAssign(style, "page", "cursor", "next", …)`); `pkg/ir/list.go:20` (only a style string); `pkg/api/handler.go:1861-1863` (override copies only `.Style`), `:1998` (global pagination passed to data sources only)
- Evidence: reproduced     Confidence: confirmed
- What: this is separate from the already-recorded "detection is discarded" issue. (a) The global `pagination:` block never reaches list resources, so an inferred list resource reads one page while the list data source for the same endpoint paginates. (b) `list_resource_overrides[].pagination` documents `page_param`/`per_page_param` (`docs/usage.md:632-643`), but only `style` is used; the emitter hard-codes `page`, `cursor`, `next`. (c) The offset seed overwrites a practitioner-supplied `page`; the data-source emitter guards this (`datasource_crud.go:386-407`, tagged N-21) and the list emitter did not get the fix.
- Trigger: override with `style: offset, page_param: pageNumber`. The API ignores `page`, returns the same page each time, and the loop runs to the client's `maxPages = 1000` before failing with "pagination exceeded 1000 pages".
- Repro: (a) `$S/bin/eidos generate --spec $W2/specs/shop.yaml --config $W2/link.yaml --output $W2/out-link` (global `pagination: {style: link_header}`): `listRemote` in `out-link/internal/provider/list_widget.go` is byte-identical to the one generated without config (`ListAllPages(ctx, params, fetch, nil)`), while `data_source_list_gadgets.go` in the same output gets a Link-header `next`. (b)/(c) `$W2/lro.yaml` (`list_resource_overrides: [{operation: listWidgets, pagination: {style: offset, page_param: pageNumber}}]`) emits `params.Set("page", "1")` and `p.Set("page", …)`; `go test ./internal/provider -run TestAuditWidgetPaging -v` in `$W2/out-lro` with a server that only honors `pageNumber`:
  ```
  result 1 DIAG [ERROR] Error listing shop_widget: Could not read list response: pagination exceeded 1000 pages; the server keeps returning a next page
  requests: 1000 requests, first: [GET /teams/acme/widgets?page=1 GET /teams/acme/widgets?page=2 …] ... last: [… ?page=999 … ?page=1000]
  ```
  Side note: the documented example at `docs/usage.md:624-635` sets both `resource` and `operation`, which itself produces `warning: list_resource_overrides[0]: both operation and resource are set; operation takes precedence and resource is ignored`.

<a id="bod-08"></a>

### BOD-08 List resource ignores `req.Limit` and buffers every page before the first result; nothing is streamed
- Severity: medium
- Category: robustness
- Location: `pkg/generator/list_crud.go:274-335` (`wiredListBody`), `:367-483` (`wiredListHelperBody`, accumulation at `:464-480`)
- Evidence: reproduced     Confidence: confirmed
- What: `listRemote` fetches all pages into memory and returns them; only then does the iterator push results. `req.Limit` is never read, and the framework does not enforce it (`internal/fwserver/server_listresource.go`, `processListResults`). A query with a small limit against a large collection downloads the whole collection. A failure on page N discards pages 1..N-1. `docs/PROJECT_DESIGN.md:130` describes this as "streaming results … with pagination". `DisplayName` is never set on results.
- Trigger: `terraform query` against a large paginated collection.
- Repro: `TestAuditListIdentity` in `$W2/out-shop` sends `ListResourceRequest{Limit: 1}`; the server returns 3 items: `total results: 3 (limit 1)`, every result has `display=""`. The emitter never reads `req.Limit` (`grep -n Limit pkg/generator/list_crud.go` finds nothing).

<a id="bod-09"></a>

### BOD-09 `include_resource` decodes the raw API item against the resource schema, so wire-name mismatches drop the resource object
- Severity: medium
- Category: bug
- Location: `pkg/generator/list_crud.go:684-715`
- Evidence: reproduced     Confidence: confirmed
- What: `tftypes.ValueFromJSON(item, req.ResourceSchema.Type().TerraformType(ctx))` is given the item exactly as the API returned it. Resource schema attributes are snake_case Terraform names; items use wire names (`apiVersion` vs `api_version`; the generated `wireNames` map in `json_convert.go` exists for this translation and is not used here). Any item with a camelCase key, or a key the schema dropped, fails. The code turns that into a per-item warning and leaves `Resource` unset, and the framework adds its own "Incomplete List Result" warning.
- Trigger: the checked-in mycloud example itself: `Instance` items carry `apiVersion`, so `InstanceListResource` with `include_resource = true` would warn on every item and return no resource data.
- Repro: `TestAuditListIdentity` in `$W2/out-shop` (`IncludeResource: true`, items `{"id":"w1","name":"alpha","apiVersion":"v1"}`, resource schema attribute `api_version`):
  ```
  result 1: … resource=tftypes.Object["api_version":…, "id":…, "name":…]<null>
  result 1 DIAG [WARNING] Error listing shop_widget: Could not decode list item into the resource schema: AttributeName("apiVersion"): unsupported attribute "apiVersion"
  result 1 DIAG [WARNING] Incomplete List Result: … The "IncludeResource" field in the ListRequest is true, but the "Resource" field in the ListResult is nil.
  ```

<a id="bod-10"></a>

### BOD-10 Cursor pagination cannot advance on bare-array responses, and the request parameter is forced to equal the response field name
- Severity: medium
- Category: bug
- Location: `pkg/generator/datasource_crud.go:694-765` (`listCursorNextBody`; object decode at `:696-706`, `p.Set(cursorField, cursor)` at `:757-761`)
- Evidence: reproduced     Confidence: confirmed
- What: the callback unmarshals the page into `map[string]any` and returns false on error. A list data source without an envelope has a top-level array body, so the decode always fails and iteration stops after page one with no diagnostic. Separately, the cursor read from response field X is sent back as query parameter X. The documented example `cursor_field: next_cursor` (`docs/usage.md:841-847`) would send `?next_cursor=…`; there is no way to express "read `next_cursor`, send `cursor`".
- Trigger: `pagination: {style: cursor}` with a bare-array list endpoint returns one page silently.
- Repro: `$W2/cursor.yaml` (`pagination: {style: cursor, cursor_field: next_cursor}`) → `$W2/out-cursor/internal/provider/data_source_list_gadgets.go` emits `page := map[string]any{}; if json.Unmarshal(body, &page) != nil { return false }` … `p.Set("next_cursor", cursor)`. `TestAuditGadgetsPaging` there: `read shop_list_gadgets: no diagnostics`, `requests: [GET /gadgets]`.
- Verification: the other shape is no better. With the same config, an enveloped endpoint (`$W2/specs/env.yaml`, `GET /things` → `{items: [...], next_cursor}`) is generated as a single-object data source with a `cursor` input and a `next_cursor` output, a "Single-page result" warning, and no `next` callback at all (`$W2/out-env/internal/provider/data_source_list_things.go:62-81`). So `style: cursor` cannot paginate any data source shape: bare arrays have nowhere to carry a cursor and envelopes are not treated as lists. (Related to, but broader than, the known "spec-driven pagination detection is discarded for list data sources".)

<a id="bod-11"></a>

### BOD-11 "offset" pagination is page-number only
- Severity: medium
- Category: bug
- Location: `pkg/generator/datasource_crud.go:386-407` (seeds `"1"`), `:599-685` (`listOffsetNextBody`, `page+1`); `:465-486` (`listPaginationConfig` never reads `PerPageParam` or `TotalCountHeader`); style documented as "offset/limit or page/per_page" in `pkg/ir/pagination.go:28-29`
- Evidence: reproduced     Confidence: confirmed
- What: the callback always starts at 1 and adds 1. With a real offset API (`page_param: offset`) the requests are `offset=1, 2, 3…`: item 0 is never fetched and every page overlaps the previous one, so `items` contains duplicates until the offset passes the total or the 1000-page cap errors. `per_page_param` and `total_count_header` are accepted in config and not consumed here.
- Trigger: `pagination: {style: offset, page_param: offset, per_page_param: limit}`.
- Repro: `$W2/offset.yaml` → `$W2/out-offset`, `TestAuditGadgetsPaging` (server returns one item for offsets 0-2, `[]` after):
  ```
  requests: [GET /gadgets?offset=1 GET /gadgets?offset=2 GET /gadgets?offset=3]
  ```
  `offset=0` is never requested (item at offset 0 lost) and `limit` is never sent.

<a id="bod-12"></a>

### BOD-12 Link-header pagination replaces the whole request URL with the server-supplied value
- Severity: high
- Category: security
- Location: `pkg/generator/datasource_crud.go:498-555` (`listFetchAssign`, `httpReq.URL = parsed` at `:508-524`); shared by list resources
- Evidence: reproduced     Confidence: confirmed
- What: the `next` target is parsed and assigned as the request URL with no resolution against the base URL and no same-origin check. A relative reference (allowed by RFC 8288, e.g. `</items?page=2>; rel="next"`) yields a URL with no scheme or host and the request fails. An absolute URL on another host is followed as-is; if authentication is applied at send time, credentials go to that host.
- Trigger: API returning `Link: </v1/items?page=2>; rel="next"`.
- Repro: `$W2/link.yaml` (`pagination: {style: link_header}`) → `$W2/out-link`, `TestAuditGadgetsPaging`; the client is built with an interceptor that sets `Authorization: Bearer SECRET` (the same mechanism the generated provider's security wiring uses: interceptors run in `client.NewRequest`, which sets headers before the generated code swaps `httpReq.URL`).
  ```
  relative-link:  DIAG [ERROR] Error reading shop_list_gadgets: Could not read list response: Get "/gadgets?p=2": unsupported protocol scheme ""
  absolute-other-host-link:  read shop_list_gadgets: no diagnostics
                  other host requests: [GET 127.0.0.1:38263/steal?p=2 auth=Bearer SECRET]
  ```
  The bearer token is sent to whatever host the API names in `Link`, and that host's items are merged into state. Severity raised to high: credential disclosure on a server-controlled value (compromised/misconfigured API, proxy, or an API that links to a third-party CDN). Note that Go's own redirect handling strips `Authorization` on cross-host redirects; this code bypasses that.
- Also observed as: [PRV-31](gen-provider.md#prv-31).

<a id="bod-13"></a>

### BOD-13 Functions are generated, documented and exemplified but always error, with no generation-time diagnostic
- Severity: medium
- Category: gap
- Location: `pkg/generator/function.go:119-139`; classification in `pkg/api/handler.go:3758` and `:3824` (any GET whose path contains `search`, `compute`, `calculate`, `convert`, `lookup`, `query`)
- Evidence: reproduced (generation output); emitter read     Confidence: confirmed
- What: `Run` is always the scaffold error. That is stated as by design in `docs/PROJECT_DESIGN.md:130`. What is not surfaced: a GET endpoint matching a keyword becomes a function instead of a data source, so a usable read endpoint turns into a construct that cannot work, while `docs/functions/*.md` and `examples/functions/*/function.tf` advertise it. Ephemerals get an "is not wired" Warning at generation; functions get nothing. Whether the keyword heuristic is documented in PROJECT_DESIGN §8.7-8.10 was not checked.
- Repro: `$S/bin/eidos generate --spec test/specs/provider-functions.yaml --output $W/out-provider-functions` → emits `function_lookup_tags.go`, `function_search_users.go`, their docs and examples, no data source, and `Diagnostics: none`.
- Verification: re-run with `$W2/specs/fn2.yaml` (`GET /lookup/values?q=`, `GET /lookup/raw?q=`): two `function_lookup_*.go` files whose `Run` is only `resp.Error = function.NewFuncError("Run is not wired to a remote API endpoint.")` (`pkg/generator/function.go:119-139`), no data source, `Diagnostics: none`. Only `UnwiredEphemeralDiagnostics` exists (`pkg/generator/ephemeral_crud.go:85`, called at `pkg/api/handler.go:931`); there is no equivalent for functions. Also `docs/PROJECT_DESIGN.md:131` says function bodies "emit runtime diagnostics instead of unconditional 'not implemented' errors", but `Run` is exactly an unconditional `NewFuncError`, which is the pattern the AGENTS.md hard rule forbids (only the message text differs).

<a id="bod-14"></a>

### BOD-14 Documentation and comments describe wiring that no longer matches the code
- Severity: low
- Category: docs
- Location: `AGENTS.md` (hard rule "Generated bodies must be honest"); `README.md:52-55`; `docs/PROJECT_DESIGN.md:130`; `pkg/generator/datasource.go:671-675`; `pkg/generator/action.go:704-706`; `pkg/generator/datasource_crud.go:103-106`; `pkg/ir/ephemeral.go:19-21`
- Evidence: read-only     Confidence: likely
- What: AGENTS.md lists data sources, actions, ephemerals and list resources as "not yet wired"; all four are wired when their mapping resolves. README says only resources are wired. PROJECT_DESIGN says list resources stream with pagination (findings 7, 8). Two emitter comments point to `CLAUDE.md "Current limitations"` for the nested-block drop, which is not listed there. `dataSourceHasComputedOutput` still says array responses "are not wired until array response mapping is implemented". The IR comment says the Renew body "is an honest scaffold either way".
- Verification: independently confirmed by reading every cited location (`datasource.go:671-675` and `action.go:704-706` point at `CLAUDE.md "Current limitations"`, which has no block entry; `datasource_crud.go:103-106` still says arrays "are not wired"; `pkg/ir/ephemeral.go:17-22`). The AGENTS.md/README part overlaps the already-known stale-docs item; the emitter-comment and PROJECT_DESIGN parts are additional. PROJECT_DESIGN `:130` says list resources "stream … with pagination" (refuted by findings 7 and 8) and `:131` misdescribes functions (see finding 13).
- Duplicate of: [DCS-13](docs.md#dcs-13) — same root cause; kept here for its additional evidence, not counted separately.

<a id="bod-15"></a>

### BOD-15 "Single-page result" warning matches pagination parameters by substring
- Severity: low
- Category: bug
- Location: `pkg/generator/datasource_crud.go:292-305` (`paginationSuggestingParam`)
- Evidence: reproduced     Confidence: confirmed
- What: `strings.Contains(name, "page" | "offset" | "skip" | "cursor" | "after")` matches `per_page`, `page_size`, `created_after`, `updated_after`. A single-object data source with such an optional filter warns on every read when it is unset. The transformer's equivalent check was moved to word-boundary matching (`pkg/transformer/datasource.go:151-162`, N-17); this copy was not.
- Trigger: `GET /report?created_after=…` data source with `created_after` unset.
- Repro: `$W2/specs/shop.yaml` `GET /reports/{report_id}?created_after=` (a single-object response, no pagination), `TestAuditDataSourceReport/ok-no-created_after` in `$W2/out-shop`:
  ```
  read shop_get_report DIAG [WARNING] Single-page result: This data source reads a single page of a paginated API endpoint and does not aggregate results across pages. The "created_after" argument is unset, so the default page is returned; set it to retrieve a different page.
  ```
  Emitted on every read of a non-paginated endpoint, and the text tells the user to set a date filter "to retrieve a different page".

<a id="bod-16"></a>

### BOD-16 Data source read with an empty 200 body succeeds with every output null
- Severity: low
- Category: robustness
- Location: emitted via `decodeAndApplyStmts` from `pkg/generator/datasource_crud.go:267`; visible at `examples/mycloud-provider/internal/provider/data_source_get_task.go:107-118`
- Evidence: reproduced     Confidence: confirmed
- What: `decoder.Decode(&data)` tolerates `io.EOF`, `applyJSONToModel` then receives a nil map, and state is written with all computed attributes null and no diagnostic.
- Trigger: API answers 200 with an empty body.
- Repro: `TestAuditDataSourceReport/empty-200` in `$W2/out-shop`: the only diagnostic is the unrelated finding-15 warning; state `<"report_id":"r1", "title":<null>, "total":<null>>`. For comparison the 404 case returns `[ERROR] … The requested resource was not found.`

<a id="bod-17"></a>

### BOD-17 List-resource block emitter degrades unknown nesting silently and may emit a non-compiling `ListNestedBlock`
- Severity: low
- Category: maintainability
- Location: `pkg/generator/list.go:640-673` (`listResourceBlockExpr`; `default: kind = "SingleNestedBlock"` at `:659-661`; `Attributes` placed directly on the block at `:645-647`)
- Evidence: read-only     Confidence: likely
- What: data source, ephemeral and action block emitters panic with a sentinel on an unknown `NestingMode`; the list emitter falls back to `SingleNestedBlock`. For List/Set blocks it emits `listschema.ListNestedBlock{Attributes: …}`, where the other three emit `NestedObject: NestedBlockObject{Attributes: …}`. If `list/schema` mirrors the other schema packages this does not compile. Not checked against the framework, and not checked whether the live pipeline ever puts blocks in a list config schema.
- Verification: the compile error is real: `terraform-plugin-framework@v1.19.0/list/schema/list_nested_block.go:58-65` defines `ListNestedBlock` with `NestedObject NestedBlockObject` and no `Attributes` field, so `listschema.ListNestedBlock{Attributes: …}` cannot compile. But it is unreachable from a spec today: list config schemas come only from `transformer.ListResourceConfigSchema` (`pkg/api/handler.go:4173`, returns `ObjectSchemaIR{Attributes: attrs}` only, `pkg/transformer/resource_schema.go:1975`) and flat `config_schema` overrides, and the only `ir.BlockIR` constructed anywhere in `pkg/` is the resource `timeouts` block (`pkg/generator/resource.go:959`). Recategorized as latent/dead code (maintainability): it will break the first time list blocks are introduced, and no test covers it.

<a id="bod-18"></a>

### BOD-18 Blocks are rendered in the schema but left out of the model struct for ephemerals, actions and list configs
- Severity: low
- Category: robustness
- Location: `pkg/generator/ephemeral.go:132-142` (and comment `:237-243`), `pkg/generator/action.go:328-341`, `pkg/generator/list.go:104-116`; contrast `pkg/generator/datasource.go:123-129`, which includes blocks
- Evidence: read-only     Confidence: likely (code), unreachable from specs today
- What: `req.Config.Get(ctx, &config)` into a struct missing a schema block is expected to fail at runtime. Not verified whether the live pipeline produces `BlockIR` for these kinds; it may be reachable only through hand-built IR.
- Verification: confirmed that the model structs omit blocks (`list.go:105-115` iterates only `lr.ConfigSchema.Attributes`), and confirmed it is reachable only through hand-built IR: no transformer path creates `BlockIR` for ephemeral/action/list config schemas (see finding 17's verification). Latent, not a live bug.

<a id="bod-19"></a>

### BOD-19 Unrepresentable nested attributes are dropped from the schema, including under plain objects where Dynamic is valid
- Severity: medium
- Category: silent-drop
- Location: `pkg/generator/datasource.go:646-660` (`continue`), gate at `:439-441` and `:536-543`; same pattern in `pkg/generator/ephemeral.go:884-893`, `:645-647` and `pkg/generator/list.go:737-746`, `:527-529`
- Evidence: reproduced     Confidence: confirmed (silent drop); likely (that Dynamic would be accepted there)
- What: the gate is `strings.Contains(attrPath, ".")`, i.e. "nested anywhere", while the stated reason is "nested inside a collection". A free-form property one level under a `SingleNestedAttribute` is dropped although a `DynamicAttribute` is allowed there. Not verified whether a diagnostic is emitted elsewhere or whether the model/mapper stay consistent with the reduced schema.
- Repro: `$W2/specs/dyn.yaml` (`GET /infos/{info_id}` → `{name, settings: {label: string, blob: {}}}`): `eidos generate … --output $W2/out-dyn` prints `Diagnostics: none`; schema is `"settings": schema.SingleNestedAttribute{Computed: true, Attributes: {"label": …}}` with no `blob`. `TestAuditDynDrop` (`$W2/out-dyn/internal/provider/zz_dyn_test.go`) against `{"name":"n","settings":{"label":"L","blob":{"a":[1,2]}}}`: `no diagnostics`, state `settings = {label = "L"}`. The model/mapper stay consistent (the extra key is ignored), so the value is lost silently at both generation and run time. The framework restriction is on Dynamic inside List/Set/Map element types; a single nested object is not a collection.

<a id="bod-20"></a>

### BOD-20 Resource `<x>_list` plus the list resource paired with resource `<x>` produce the same Go type: the generated provider does not compile
- Severity: high
- Category: bug
- Location: `pkg/generator/provider.go:1569-1571` (`resourceStructName` = `GoTypeName(name)+"Resource"`) and `:1589-1591` (`listResourceStructName` = `GoTypeName(name)+"ListResource"`); same scheme for models
- Evidence: reproduced     Confidence: confirmed
- What: struct names are built by suffix concatenation with no cross-kind collision check. A managed resource named `ip_list` becomes `IpListResource`; the list resource paired with managed resource `ip` becomes `Ip` + `ListResource` = `IpListResource`. Names like `ip_list`, `allow_list`, `access_list`, `mailing_list` next to `ip`, `allow`, … are common. The generator reports only `info` diagnostics and writes a provider that fails `go build`. (Same-kind collisions, e.g. two data sources normalizing to the same name, are caught loudly: `$W2/specs/coll.yaml` → `error: duplicate data source name "fetch_thing"`.)
- Trigger: CRUD on `/ips` and `/ip-lists`, each with a collection GET (so list resources are inferred).
- Repro: `$S/bin/eidos generate --spec $W2/specs/iplist.yaml --output $W2/out-iplist` (exit 0, only warnings/info), then `cd $W2/out-iplist && GOFLAGS=-mod=mod go mod tidy && go build ./...`:
  ```
  internal/provider/resource_ip_list.go:32:6: IpListResource redeclared in this block
  	internal/provider/list_ip.go:24:6: other declaration of IpListResource
  internal/provider/resource_ip_list.go:43:26: method IpListResource.Metadata already declared at internal/provider/list_ip.go:34:26
  ```
  By the same construction `<x>_ephemeral` (resource) vs ephemeral `<x>` → `XEphemeralResource` (not run).

<a id="bod-21"></a>

### BOD-21 Unwired data sources, actions and list resources are emitted with no generation-time diagnostic; a scalar data-source response is dropped silently
- Severity: medium
- Category: silent-drop
- Location: `pkg/generator/ephemeral_crud.go:85` (`UnwiredEphemeralDiagnostics`, the only such check) called from `pkg/api/handler.go:931`; `pkg/generator/datasource_crud.go:59-164` (`planDataSourceWiring`), `:103-112` (`dataSourceHasComputedOutput`); `pkg/generator/datasource.go:284-314` (scaffold)
- Evidence: reproduced     Confidence: confirmed
- What: ephemerals that cannot be wired get a Warning at generation; data sources, actions, list resources (and functions, finding 13) get nothing, so the practitioner finds out from `AddError("Generated provider scaffold", "Read is not wired …")` at plan/apply time. The most common way to hit it for data sources: a GET whose 200 response is a scalar (`type: string`, number, boolean). The transformer contributes no output attribute, so the data source has no Computed attribute, `dataSourceHasComputedOutput` is false, and the Read is a permanent error. The response is neither mapped (e.g. to a `result` attribute, as ephemerals do) nor reported.
- Trigger: `GET /versions/{vid}` → `200 application/json {type: string}`.
- Repro: `$S/bin/eidos generate --spec $W2/specs/env.yaml --config $W2/envc.yaml --output $W2/out-env` → `Diagnostics: none`; `out-env/internal/provider/data_source_get_version.go:34` schema has only `"vid": schema.StringAttribute{Required: true}`, and `:45` is `resp.Diagnostics.AddError("Generated provider scaffold", "Read is not wired to a remote API endpoint.")`. `grep -rn "func Unwired" pkg` finds only `UnwiredEphemeralDiagnostics`.

<a id="bod-22"></a>

### BOD-22 Action and ephemeral JSON request bodies also carry the path/query parameter attributes
- Severity: low
- Category: bug
- Location: `pkg/generator/action_crud.go:315` and `pkg/generator/ephemeral_crud.go:514` (`requestBodyStmts(plan, summary, "config", nil)`); contrast `pkg/generator/resource_crud.go:2595`, `:2879` (`requestBodyStmts(…, pathParamBodyOmitKeys(r))`)
- Evidence: reproduced (actions)     Confidence: confirmed for actions; likely for ephemerals (same call with `nil`, not run)
- What: (promoted from Unverified leads) the request body is the entire config model, so attributes that come from path parameters are sent again as JSON fields. Managed resources already strip them by passing `pathParamBodyOmitKeys(r)` as `bodyOmitKeys`; the action and ephemeral call sites pass `nil`, so the fix exists and did not reach these emitters. Strict APIs (`additionalProperties: false`, or servers that reject unknown fields) answer 400/422, and a body field sharing a name with a path parameter cannot be distinguished.
- Trigger: `POST /teams/{team}/widgets/{widget_id}/restart` with body `{mode}`.
- Repro: `TestAuditAction` in `$W2/out-shop`: `POST /teams/acme/widgets/w1/restart ct=application/json body={"mode":"soft","team":"acme","widget_id":"w1"}`.

<a id="bod-23"></a>

### BOD-23 Action success is an exact match on the declared status codes: an undocumented 200/204 is reported as failure after the action ran
- Severity: low
- Category: robustness
- Location: `pkg/generator/resource_crud.go:1446-1460` (`successCondition`, shared with resources); emitted at `action_restart_widget.go:93` (`if !(httpResp.StatusCode == 202)`)
- Evidence: reproduced     Confidence: confirmed
- What: when the spec lists any 2xx code, only those codes count as success. Specs often document only one 2xx code while the server returns another. For an action, which is not idempotent, the side effect has happened and Terraform reports an error, inviting a retry. The 2xx range is used only when no success code is declared. No diagnostic says that other 2xx codes will be treated as errors.
- Trigger: spec declares only `202`; the server answers `200` or `204`.
- Repro: `TestAuditAction` in `$W2/out-shop`:
  ```
  202-empty: completed: no diagnostics
  200-text:  completed DIAG [ERROR] Error invoking shop_restart_widget: API error status=200 body=restarting
  204:       completed DIAG [ERROR] Error invoking shop_restart_widget: API error status=204 body=
  409:       completed DIAG [ERROR] Error invoking shop_restart_widget: API error status=409 body={"message":"busy"}
  ```
  (A 302 is followed by Go's client as a GET and ends in `stopped after 10 redirects` against a looping server. That is standard `net/http` behavior, not reported.)

## Not reviewed in this area

Updated after the second pass. Now covered and no longer listed: runtime exercise of data sources (singular, list, 404, empty body, envelope), list resources (identity, `Limit`, `include_resource`, pagination overrides), actions (request building, status handling), functions (generation output and signatures); `go build`/`go vet`/`go test ./...` of `out-ephemeral-resources`, `out-provider-functions`, `out-mycloud-data`, `out-webhooks` (copied to `$W2/prev/`; all pass) and of `$W2/out-shop`; generation-time diagnostics for unwired constructs (finding 21); identifier/file-name collisions across kinds (finding 20; same-kind collisions are rejected loudly; file prefixes `resource_`/`data_source_`/`list_`/`action_`/`function_`/`ephemeral_` do not collide).

Still not done:
- Actions with a non-JSON response body or long-running/202 polling semantics beyond status handling: the response body is never decoded (documented limit), so only status handling was exercised (finding 23). Progress events were not observed (none are emitted).
- `pkg/transformer/action.go` was read only for `ObjectSchemaFromOperationWithDiagnostics`; the rest of the action inference is unreviewed.
- `<x>_ephemeral` resource vs ephemeral `<x>` struct collision (finding 20) is reasoned from the naming code, not generated.
- Whether the `uniqueItems` → List downgrade Warning for list resources is actually emitted (call sites `pkg/api/handler.go:2005`, `:2024`, `:2036`).
- Function type mapping for `$ref`'d arrays/objects with free-form members (see Unverified leads); why inline object/array returns collapse to `DynamicReturn` (transformer side).
- Whether the golden invariant (`assertHonestScaffolds`) tolerates a file that is both wired (Open) and carries the scaffold marker (Renew/Close).
- The generated `*_remote_test.go` suites pass for `out-shop` even though findings 3, 8, 9 and 16 reproduce there; whether those generated tests are able to catch such regressions at all was not analyzed.
- Shared helpers in `resource_crud.go` (`requestPathStmts`, `sendRequestStmts`, `decodeAndApplyStmts`, `paramSetStmts`, `resolveParamSubstitutions`, `matchParamAttribute`, `nonSuccessBlock`, …) were only read where a finding needed them (`successCondition`, `requestBodyStmts` signature).

Reusable scratch artifacts:
- `$S/work/gen-bodies-2/harness/zz_audit_harness_test.go.tmpl` + `install.sh`: protocol-6 harness. Unlike the first-pass version, it accepts extra `client.ClientOption`s (e.g. an auth interceptor) and tolerates providers without actions/lists/ephemerals/functions.
- `$S/work/gen-bodies-2/harness/zz_audit2_test.go`: list (`runList`), data source (`readDS`) and action (`InvokeAction`) drivers with request logging; tests `TestAuditListIdentity`, `TestAuditWidgetPaging`, `TestAuditDataSourceReport`, `TestAuditGadgetsPaging`, `TestAuditAction`. Module path is hard-coded to `github.com/shop/terraform-provider-shop` (sed it for other specs).
- `$S/work/gen-bodies-2/specs/` (`shop`, `dyn`, `fn`, `fn2`, `coll`, `iplist`, `env`) and configs `link.yaml`, `cursor.yaml`, `offset.yaml`, `lro.yaml`, `envc.yaml`.
- First-pass artifacts remain in `$S/work/gen-bodies/` (ephemeral harness tests in `out-eph-life/internal/provider/zz_audit_eph_test.go`).
