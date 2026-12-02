# Audit findings — End-to-end — real-world public specs

Part of the [Eidos audit register](../AUDIT_FINDINGS.md) (summary, index and cross-cutting findings live there). Tracking only — nothing here has been fixed.

- Scope: full pipeline on public OpenAPI documents
- Review status: complete (two reviewers; 26 public specs: generate, gofmt, build, vet, unit tests and a second-run determinism diff for every spec that generates); acceptance tests and real API runs were not attempted
- Lead check: Independently reproduced with fresh minimal specs: OAuth2 implicit-only fails write mode while `--dry-run` exits 0; a `_test`-suffixed construct name does not build; `description: ""` rejected; a property named `$ref` rejected. Re-ran the reviewer's minimized specs for the four second-pass high findings (three non-compiling outputs; `/Calls/{Sid}.json`-style paths yield no resource).
- Findings: 19 (plus 9 recorded here that duplicate a finding in another area)

Paths such as `$S/...` and `$W/...` in reproductions are the reviewer's throwaway work directories, not part of the repository; the triggering spec fragment and the observed output are quoted inline.

## Reviewer's method notes

Completed in two passes: the first pass (dry-run stage and the first 19 findings) by one reviewer, the second pass (write/build/vet/test/determinism stage, triage of Slack and Stripe, silent-drop accounting, diagnostics volume, quality skim, and the findings after the `<!-- second pass -->` marker) by another. Second-pass scratch dir: `$S/work/e2e-realworld-2` (`min/` repros, `patched/` hand-patched provider copies, `runs/`, `scripts/`).

Scratch dir: `$S/work/e2e-realworld`
- `specs/` — downloaded specs, unmodified (27 files, anonymous GETs)
- `specs-min/` — whitespace-minified copies (`jq -c .`) of JSON specs over the 10 MiB cap
- `specs-conv/` — JSON conversions (PyYAML, YAML-1.2-style scalars) of YAML specs the in-house YAML lexer rejects
- `runs/<name>/` — per-spec stdout/stderr/`time -v`/summary.json
- `min/` — minimized repro specs referenced by the findings
- `scripts/` — driver scripts

Binary under test: `$S/bin/eidos` (called `eidos` below).

**Results table (dry-run stage)**

"as downloaded" = the file exactly as the vendor publishes it. Where that fails
before the pipeline proper, the second row shows the same spec after a
content-preserving workaround so the rest of the pipeline could be exercised.

| Spec (source) | Dialect | Size | Paths / ops | Dry-run as downloaded | Notes |
|---|---|---|---|---|---|
| petstore-v2.json (petstore.swagger.io) | 2.0 JSON | 14 KB | 14 / 20 | exit 0, <0.1 s, 14 MB | 3 res / 5 ds / 5 act |
| petstore-v3.json (petstore3.swagger.io) | 3.0.4 JSON | 17 KB | 13 / 19 | exit 0, <0.1 s, 14 MB | 3 res / 5 ds / 4 act |
| oai-petstore-expanded.yaml (OAI examples) | 3.0.0 YAML | 5 KB | 2 / 4 | exit 0 | 1 res / 1 ds / 1 list |
| oai-uspto.yaml (OAI examples) | 3.0.1 YAML | 8 KB | 3 / 3 | **exit 1 — YAML lexer** (multi-line flow mapping) | as JSON: exit 0, 2 ds / 1 act |
| oai-link-example.yaml | 3.0.0 YAML | 5 KB | 6 / 6 | exit 0 | 5 ds / 1 act / 1 list |
| oai-callback-example.yaml | 3.0.0 YAML | 2 KB | 1 / 1 | exit 0 | 1 act |
| oai-webhook-example-31.yaml | 3.1.0 YAML | 1 KB | 0 / 0 (+1 webhook) | exit 0 | 0 constructs, warning |
| oai-non-oauth-scopes-31.yaml | 3.1.0 YAML | 0.4 KB | 1 / 1 | **exit 1 — valid 3.1 spec rejected** (no `responses`) | |
| oai-tictactoe-31.yaml | 3.1.0 YAML | 7 KB | 2 / 3 | **exit 1 — YAML lexer** (key containing `:`) | as JSON: exit 0, 2 ds / 1 act / 1 list |
| netlify.yml (netlify/open-api) | 2.0 YAML | 188 KB | 124 / 188 | exit 0, 0.2 s, 30 MB | |
| docker-engine.yaml (moby/moby) | 2.0 YAML | 475 KB | 98 / 108 | **exit 1 — YAML lexer** (multi-line flow mapping) | as JSON: exit 0, 0.9 s, 40 MB; 1 res / 42 ds / 59 act / 1 eph / 7 list / 1 fn |
| adyen-checkout-31.yaml (Adyen/adyen-openapi) | 3.1.0 YAML | 830 KB | 26 / 28 | **exit 1 — YAML lexer** (key containing `:`) | as JSON: exit 0, 0.7 s, 40 MB; 0 res / 3 ds / 23 act / 2 eph |
| slack.json (slackapi/slack-api-specs) | 2.0 JSON | 1.2 MB | 174 / 174 | exit 1 — 20 errors, none with a location | legitimate rejection (see triage below); patched: exit 0, 77 ds / 92 act / 2 eph / 3 fn |
| discord-31.json (discord/discord-api-spec) | 3.1.0 JSON | 1.2 MB | 157 / 250 | exit 0, 0.9 s, 192 MB | |
| digitalocean.yaml (APIs.guru bundle) | 3.0.0 YAML | 1.6 MB | 183 / 290 | exit 0, 0.3 s, 48 MB | |
| box.json (box/box-openapi) | 3.0.2 JSON | 1.8 MB | 187 / 297 | exit 0, 0.4 s, 76 MB | |
| twilio-api-v2010.json (twilio/twilio-oai) | 3.0.1 JSON | 1.9 MB | 121 / 197 | exit 0, 0.3 s, 56 MB | |
| pagerduty.json (PagerDuty/api-schema) | 3.0.2 JSON | 2.8 MB | 279 / 473 | **exit 1 — valid spec rejected** (`description: ""`) | |
| okta.yaml (okta-management-openapi-spec) | 3.0.3 YAML | 3.5 MB | 485 / 726 | **exit 1 — YAML lexer** (key containing `:`) | as JSON: exit 1 (`$ref` in example data, property named `$ref`, + 1 real spec error) |
| openai.yaml (openai/openai-openapi) | 3.1.0 YAML | 4.3 MB | 245 / 388 | exit 0, 3.2 s, 205 MB | |
| kubernetes.json (kubernetes/kubernetes) | 2.0 JSON | 4.4 MB | 588 / 1175 | **exit 1 — valid spec rejected** (property named `$ref`) | 2.9 s, 411 MB |
| stripe.json (stripe/openapi spec3) | 3.0.0 JSON | 8.3 MB | 431 / 612 | exit 1 — schema-size cap (est. 167 MiB) | 19 s, 1.36 GB RSS; legitimate rejection (see triage below) |
| vercel.json (openapi.vercel.sh) | 3.0.3 JSON | 12.5 MB | 356 / 493 | **exit 1 — over 10 MiB file cap** | minified: exit 1 (`description: ""`) |
| github.json (github/rest-api-description) | 3.0.3 JSON | 14.3 MB | 842 / 1281 | **exit 1 — over 10 MiB file cap** | minified (7.6 MB): exit 0, 11 s, 468 MB |
| github-31.yaml (same, descriptions-next) | 3.1.0 YAML | 11.0 MB | 842 / 1281 (+276 webhooks) | **exit 1 — over 10 MiB file cap** | as minified JSON: exit 0, 24 s, 476 MB; 66 res / 594 ds / 433 act / 15 eph / 83 list / 7 fn |
| sentry.json (getsentry/sentry-api-schema) | 3.0.3 JSON | 16.4 MB | 192 / 295 | **exit 1 — over 10 MiB file cap** | minified: exit 1 (`description: ""`) |
| cloudflare.json (cloudflare/api-schemas) | 3.0.3 JSON | 29.9 MB | 2453 / 3951 | **exit 1 — over 10 MiB file cap** | minified is still 15 MB: cannot be loaded at all |

Headline so far: of 27 real-world specs, **15 cannot be processed as published**
(5 YAML-lexer failures, 5 size-cap failures, 4 valid-spec rejections, 1
schema-size cap); only 12 reach generation unmodified.

Triage of Slack and Stripe:
- **Slack** (Swagger 2.0): legitimate rejection. The spec uses JSON-Schema constructs Swagger 2.0 does not allow: 32 `type: [x, "null"]` arrays and 25 tuple-style `items: [ … ]` (e.g. `#/definitions/objs_conversation/items`, `objs_message/properties/bot_id/items`). Only the presentation is defective: errors carry no location (E2E-19), each `type` array is reported twice (once as `warning: Invalid schema.type value: schema.type must be a string scalar, got *parser.SequenceNode`, once as `error: Type mismatch: schema type as an array is only supported in OpenAPI 3.1.`), and the tuple-items message leaks a Go type name (`got *parser.SequenceNode`). With both constructs rewritten (`type` → first non-null member, `items` → first tuple member; `work/e2e-realworld-2/scripts/patch_slack.py`) the spec generates (0 res / 77 ds / 92 act / 2 eph / 3 fn — Slack's Web API is RPC-style, so no managed resources is correct).
- **Stripe**: legitimate rejection. The size estimator is sound (cross-checked on Box: estimate 2.2 MiB vs 2.06 MiB measured), and 167 MiB is ~2.6× the 64 MiB Terraform limit; even with `limits.max_description_bytes: 1` the estimate is 120 MiB. The error's lack of guidance is a new low finding below ("Schema-size cap error omits the largest constructs …").

**Write / build / vet / test / determinism stage**

Each spec that dry-runs was generated with `eidos generate --spec S --output out`, then
`GOFLAGS=-mod=mod go mod tidy && go build ./... && go vet ./...`, `gofmt -l .`,
and the generated unit tests `go test -skip '^TestAcc' ./...` (acceptance tests
are skipped because they need/download the Terraform CLI — GTD-02 / E2E finding
above; not counted as a defect). Determinism: generated a second time into
another directory and `diff -r` (nothing ignored). Where generation or build
failed for an already-known reason, a copy was patched by hand past that error
(`work/e2e-realworld-2/patched/<name>`) to see whether anything else is hiding
behind it. Build errors were collected with `go build -gcflags=-e` (all errors,
not the first 10).

Wall time / peak RSS are for the write-mode `generate` (`/usr/bin/time -v`).
Rows up to and including okta come from the first pass (`work/e2e-realworld/full_results.tsv`,
`runs/<name>/`); later rows and all "patched" columns are from this pass
(`work/e2e-realworld-2/results.tsv`, `runs/<name>/`, `patched/`).

| Spec | Write (as is) | Gen time / RSS | Files | `diff -r` 2nd run | gofmt -l | build | vet | unit tests (no TestAcc) | After patching known errors |
|---|---|---|---|---|---|---|---|---|---|
| petstore-v2 | **fail** E2E-01 (implicit OAuth2 → `generator.yaml`); ran with a seeded config | 0.03 s / 18 MB | 83 | identical | 0 | ok | ok | ok | — |
| petstore-v3 | **fail** E2E-01; seeded config | 0.05 s / 19 MB | 81 | identical | 0 | ok | ok | ok | — |
| oai-petstore-expanded | ok | 0.30 s / 21 MB | 38 | identical | 0 | ok | ok | ok | — |
| oai-link-example | ok | 0.13 s / 20 MB | 54 | identical | 0 | ok | ok | ok | — |
| oai-callback-example | ok | 0.06 s / 18 MB | 26 | identical | 0 | ok | ok | ok | — |
| oai-uspto (as JSON) | ok | 0.07 s / 21 MB | 35 | identical | 0 | ok | ok | ok | — |
| oai-tictactoe-31 (as JSON) | ok | 0.26 s / 20 MB | 39 | identical | 0 | ok | ok | ok | — |
| oai-webhook-example-31 | not run: 0 constructs | | | | | | | | |
| netlify | **fail** E2E-01; seeded config | 0.42 s / 42 MB | 727 | identical | 0 | **fail** PRV-01 (`*_split_test.go`, 5 constructs) | fail (same) | — | build ok, vet ok, **tests: 6 FAIL — NEW** (Update → 204 coverage tests) |
| docker-engine (as JSON) | ok | 0.70 s / 56 MB | 485 | identical | 0 | ok | ok | ok | — |
| adyen-checkout-31 (as JSON) | ok | 0.95 s / 49 MB | 140 | identical | 0 | ok | ok | ok | — |
| twilio-api-v2010 | ok | 2.20 s / 69 MB | 853 | identical (stderr order differs, XFC-18) | 0 | ok | ok | ok | — |
| digitalocean | ok | 1.96 s / 60 MB | 975 | identical | 0 | ok (11 s) | ok | ok | — |
| box | ok | 4.36 s / 101 MB | 1073 | identical | 0 | ok (24 s, 482 MB) | ok | ok | — |
| discord-31 | **fail** docs cap (ADV-02); ran with `limits.max_docs_file_bytes: -1` | 6.56 s / 239 MB | 983 | identical | 0 | **fail** LEX-17/XFC-07 (MaxInt64 bound) | fail | — | build ok, vet ok, tests ok |
| openai | **fail** docs cap (ADV-02); docs cap off | 13.7 s / 194 MB | 1443 | identical | 0 | **fail** XFC-07 + **NEW** unused `validator` import ×31 | fail | — | build ok, vet ok, tests ok |
| pagerduty (`description: ""` patched) | ok | 8.08 s / 122 MB | 1634 | identical (stderr order differs) | 0 | **fail** PRV-02 (`list_maintenance_windows`) + **NEW** unused `validator` ×2 | fail | — | build ok, vet ok, **tests: 1 FAIL** — XFC-19 (property named `""` → `"" … invalid attribute/block name`) |
| sentry (minified + patched) | **fail** docs cap; docs cap off | 4.73 s / 261 MB | 1217 | identical | 0 | **fail** XFC-06 (`isGlobal` / `is_global` duplicate key) | fail | — | build ok, vet ok, tests ok |
| vercel (minified + patched) | ok | 7.96 s / 264 MB | 2022 | identical (stderr order differs) | 0 | **fail** **NEW** (path param overwritten by object response → `Dynamic.ValueString`) + XFC-17 (list config dup keys ×2) | fail | — | build ok, vet ok, tests ok |
| okta (as JSON, patched) | ok | 7.66 s / 205 MB | 2768 | identical (stderr order differs) | 0 | **fail** **NEW** unused `validator` ×4 | fail | — | build ok, vet ok, tests ok |
| slack (type/items patched) | ok | 0.39 s / 40 MB | 662 | identical | 0 | **fail** PRV-01 (`api.test`, `auth.test`) | fail | — | build ok, vet ok, tests ok |
| kubernetes (`$ref` property patched) | **fail** docs cap (505.5 KiB action page) and **NEW**: the failure hides all 2,170 diagnostics; docs cap off | 24.8 s / 722 MB | 3912 | identical | 0 | ok (47 s, 2.09 GB) | ok | ok | — |
| github (minified) | ok | 21.3 s / 468 MB | 5234 | identical | 0 | **fail** **NEW** (`DeprecationMessage` on a function parameter) | fail | — | build ok (47 s, 1.95 GB), vet ok, tests ok (65 s, 2.4 GB) |
| github-31 (as minified JSON) | ok | 10.6 s / 458 MB | 5234 | identical | 0 | **fail** **NEW** (same `DeprecationMessage` error) | fail | — | build ok, vet ok, tests ok |
| stripe | not generated (legitimate schema-size rejection) | | | | | | | | |

Summary: 23 specs reach generation (as published or after a content-preserving
format/size workaround). **10 generate, build, vet and pass their unit tests with
no further intervention** (the five small OAI examples, Docker, Adyen, Twilio,
DigitalOcean, Box); **3 more** do so once the write-mode failure is worked around
with a hand-written `generator.yaml` (Petstore v2/v3: E2E-01; Kubernetes: docs cap);
**10 do not compile** (Netlify, Slack, Discord, OpenAI, PagerDuty, Sentry, Vercel,
Okta, GitHub, GitHub-3.1). After hand-patching exactly the listed errors, all 10
build and vet clean; unit tests then pass everywhere except Netlify (6 failures,
new finding) and PagerDuty (1 failure, XFC-19). Generated Go was gofmt-clean in
every case, and every second generation was byte-identical to the first
(`diff -r` empty for all 23); only the diagnostics order on stderr varied
(known XFC-18 / PRS-09). Largest generation: Kubernetes 24.8 s / 722 MB RSS;
largest build: Kubernetes 47 s / 2.09 GB; GitHub tests 65 s / 2.4 GB.

Compile-failure root causes, grouped (spec → count of affected constructs):
- Known: PRV-01 `_test` file names (Netlify 5, Slack 2); PRV-02 GOOS file name (PagerDuty 2 files); LEX-17/XFC-07 MaxInt64 bound as float (Discord, OpenAI); XFC-06 nested name collision (Sentry 1); XFC-17 list-config duplicate keys (Vercel 2).
- New: unused `validator` import for array-of-discriminated-union data sources (OpenAI 31, Okta 4, PagerDuty 2); path parameter overwritten by an object-typed response property (Vercel 1 ephemeral; data-source variant compiles but is broken); `DeprecationMessage` on function parameters (GitHub 1).

`generate-config` round trip: covered by the existing finding "The starter `generator.yaml` is not a fixed point" (GTD-22 / GTD-23 / GTD-24 in the index); per-spec flags are in `work/e2e-realworld/full_results.tsv` (`cfg_same` / `cfg_diag_same`). Nothing new added.

**Silent-drop accounting (operations in spec vs constructs + diagnostics)**

Method (`work/e2e-realworld/scripts/account.py`): every `(method, path)` in the
spec is looked up in the `ir_preview` of `/api/v1/validate` (same pipeline as the
CLI, `pkg/api`), which records the operation mapping of every resource CRUD
operation, data source, list resource, action and ephemeral; an operation not
referenced anywhere is then searched for (by operationId or `METHOD path`) in
the diagnostics. Five specs of different styles:

| Spec | Style | Ops in spec | In some construct | Not in any construct | …of which with a diagnostic | Silent |
|---|---|---|---|---|---|---|
| box | REST, OAS 3.0 JSON | 297 | 294 | 3 | 0 | 2 × OPTIONS (E2E-10); `GET /search` is a function (E2E-04), not a drop — functions carry no operation mapping in `ir_preview` |
| twilio-api-v2010 | form-encoded, `.json` suffixes | 197 | 197 | 0 | — | 0 |
| docker-engine (JSON) | Swagger 2.0 | 108 | 105 | 3 | 0 | 2 × HEAD (E2E-10); `GET /images/search` is a function |
| digitalocean | bundled, path-pointer `$ref`s | 290 | 287 | 3 | 3 | 0 |
| adyen-checkout-31 (JSON) | RPC-style POST, OAS 3.1 | 28 | 28 | 0 | — | 0 |

So at the operation level nothing vanishes silently beyond the already-known
HEAD/OPTIONS/TRACE drop. The real silent losses are one level down — an
operation lands in *some* construct but in the wrong one or an unusable one,
with no diagnostic:
- CRUD groups that are never formed: Twilio's 23 full-CRUD groups become 0 resources (new finding: parameter-with-suffix path segments); OpenAI/Stripe instance `POST` updates become detached actions (new finding).
- Constructs emitted as "not wired" scaffolds without a generation-time diagnostic (known RES-12 / BOD-13 / BOD-21). Wired vs total, counted from the generated files (`is not wired to a remote API endpoint` marker; a resource counts as wired only if all four CRUD bodies are):

| Spec | resources | data sources | actions | ephemerals | list resources | functions |
|---|---|---|---|---|---|---|
| netlify | 7/17 | 57/60 | 50/52 | 4/5 | 20/20 | 0/1 |
| docker-engine | 1/1 | 33/42 | 59/59 | 0/1 | 6/7 | 0/1 |
| twilio-api-v2010 | 0/0 | 102/103 | 32/91 | 0/3 | 0/0 | — |
| digitalocean | 4/28 | 47/117 | 16/70 | — | 18/33 | — |
| box | 17/29 | 94/99 | 80/83 | 8/8 | 0/28 | 0/1 |
| discord-31 | 4/15 | 84/89 | 92/94 | 5/6 | 12/14 | 0/3 |
| openai | 0/43 (27 wired except Update) | 118/125 | 115/115 | 12/17 | 0/45 | 0/2 |
| pagerduty | 28/49 | 164/167 | 73/115 | 0/1 | 18/56 | — |
| sentry | 1/18 | 133/140 | 81/82 | 3/5 | 22/27 | 0/3 |
| vercel | 7/19 | 171/180 | 211/212 | 20/22 | 10/37 | 0/6 |
| okta | 34/59 | 224/227 | 232/238 | 29/35 | 60/72 | 0/1 |
| slack | — | 34/75 | 3/92 | 0/2 | — | 0/3 |

  Twilio and Slack actions are mostly unwired because their bodies are form-encoded (`formData parameter not wired` warnings — surfaced); DigitalOcean is dominated by the path-pointer `$ref` finding (PRS-01). List resources are scaffolds whenever they are not paired with a managed resource (DCS-15, surfaced as a warning).

**Diagnostics volume and quality**

Counts from the dry-run JSON (`summary.json`), as `info / warning` (no spec
that exits 0 carries an error-severity diagnostic; every error found exited 1):

| Spec | info | warning | total | distinct |
|---|---|---|---|---|
| petstore-v2 / v3 | 0 | 6 / 2 | 6 / 2 | |
| netlify | 59 | 40 | 99 | 74 |
| docker-engine | 57 | 28 | 85 | 54 |
| adyen-checkout-31 | 8 | 10 | 18 | 15 |
| twilio-api-v2010 | 104 | 56 | 160 | 86 |
| digitalocean | 91 | 69 | 160 | 120 |
| box | 63 | 92 | 155 | 123 |
| discord-31 | 102 | 39 | 141 | 94 |
| openai | 254 | 182 | 436 | 209 |
| pagerduty | 154 | 199 | 353 | 194 |
| sentry | 209 | 98 | 307 | 113 |
| vercel | 357 | 97 | 454 | 216 |
| okta | 955 | 188 | 1143 | 451 |
| slack (patched) | 120 | 100 | 220 | 96 |
| kubernetes (patched) | 569 | 1601 | 2170 | 1773 |
| github (minified) | 829 | 247 | 1076 | 584 |
| github-31 (as JSON) | 829 | 523 | 1352 | 860 |
| stripe (fails) | | | 2,574 lines, 1 MB of stderr before the one error | |

Across all specs, the top kinds: `info: resource name collision` ×3080 (each
emitted 2× or 4× — known API-38), `info: boolean additionalProperties schema
dropped` ×1288, `warning: Operation-level schemes not honored` ×1175 (all
Kubernetes; new low finding), `warning: Secret-named attribute cannot be marked
Sensitive` ×454, `warning: list resource … cannot be registered` ×416 (DCS-15),
`warning: import suppressed` ×388, `warning: OpenAPI webhook … is parsed but not
mapped` ×309, `warning: duplicate transformer.ListResource name … dropped` ×263
(XFC-22).

Quality problems observed (beyond the known lack of locations, E2E-19, and the
ordering, XFC-18):
- Roughly half of every large run is exact duplicates (Okta 1143 total / 451 distinct, Sentry 307 / 113, OpenAI 436 / 209); the bulk is the doubled CRUD-rename info (API-38). A few `Secret-named attribute` duplicates are not duplicates but distinct nested occurrences whose message does not say *where* (no attribute path), so they look identical.
- Messages that leak implementation names and cannot be acted on: `duplicate transformer.ListResource name "x" dropped` (Go type name), `… (see pkg/generator action.go/list.go)` in every `Secret-named attribute` warning (points the user at eidos' source tree), Slack's `got *parser.SequenceNode`.
- Floods of one identical, unactionable warning: 1,175 × `Operation-level schemes not honored` on Kubernetes (new low finding).
- A write-mode failure discards all of them (new medium finding).

**Quality skim: Box (OAS 3.0.2, 297 operations)**

Read `internal/provider/resource_webhook.go`, `resource_collaboration.go`,
`docs/resources/webhook.md` and `examples/resources/*/resource.tf`.
- Managed resources: **29**, of which **17 fully wired**, **7 wired except Update** (APIs with no update endpoint; every user attribute has `RequiresReplace`, so Update is unreachable — correct), **5 complete scaffolds** (`folders_metadata`, `metadata`, `metadata_taxonomy`, `node`, `version`) — all five are children under parent path parameters whose parent attribute is Computed-only (`import suppressed: … composite path parameter attribute "namespace" is Computed-only`) — known XFC-02. Data sources 94/99 wired; list resources 0/28 registered (DCS-15).
- On the two resources read in full, the ID is detected correctly (`id`, Computed + `UseStateForUnknown`, used in the instance path) and there are no duplicated attributes; names follow the collection (`webhook`, `collaboration`, `retention_policy_assignment`) except the renamed collision groups (`folders_metadata`, `projects_*`) and `node`/`version`, which are path fragments without the parent (`metadata_taxonomy_node`, `file_version` would be the natural names).
- `webhook` (docs + example) is good: `address`, `target {id, type}`, `triggers` as arguments, the rest computed; example HCL is valid.
- `collaboration` shows three known systematic defects: query parameters `fields` and `notify` appear as resource arguments (XFC-01); `item` (request: object `{type, id}`; response: `allOf` of a union) becomes `DynamicAttribute` and the example sets `item = "example"`, which the API would reject (XFC-10 / GTD-06); `accessible_by` takes the *response* union shape, and the example sets an empty variant `accessible_by = { user_collaborations = { } }`.
- Resource descriptions are the create operation's summary ("Creates a webhook.", "Restores a specific version of a file after it was deleted." for `version`) — taste, not reported.

## Findings

<a id="e2e-01"></a>

### E2E-01 Any spec whose OAuth2 scheme is `implicit`-only cannot be generated: `generate --output` and `generate-config` both fail, while `--dry-run` exits 0 (hits both Swagger Petstore v2 and v3)
- Severity: high
- Category: bug
- Location: pkg/generator/config_generator.go:525-532 (auth conversion: `ac.Flow = oauth2Flow(scheme.Flows)`, `ac.TokenURL = oauth2TokenURL(scheme)`; for `implicit` the latter returns `scheme.Flows.Implicit.TokenURL`, which an implicit flow never has, lines 588-590) + pkg/config/config.go:616-618 (`oauth2 requires token_url` for every flow) + pkg/generator/config_generator.go:76-78 (`generated config is invalid`)
- Evidence: reproduced     Confidence: confirmed
- What: the starter `generator.yaml` that every write-mode run renders gets an `auth` entry `scheme: oauth2, flow: implicit` with an empty `token_url`; the generator then validates its own output with `config.Validate`, which demands `token_url` for all OAuth2 flows, and the all-or-nothing harness aborts the whole generation. The dry-run lists `generator.yaml` among "Files that would be written", prints no diagnostic about it, and exits 0, so the preview does not predict the failure. (docs/usage.md says the implicit flow merely "has no interceptor … and warns at runtime when configured".)
- Trigger: a spec whose only/first OAuth2 flow is `implicit` (OpenAPI 3: `flows.implicit` with just `authorizationUrl`; Swagger 2.0: `flow: implicit`). Both canonical Swagger Petstore specs (`petstore.swagger.io/v2/swagger.json`, `petstore3.swagger.io/api/v3/openapi.json`) fail this way.
- Repro: `min/oauth2-implicit.yaml`
  ```yaml
  openapi: 3.0.3
  info:
    title: t
    version: "1"
  paths:
    /things:
      get:
        operationId: listThings
        security:
          - oauth:
              - read
        responses:
          "200":
            description: ok
  components:
    securitySchemes:
      oauth:
        type: oauth2
        flows:
          implicit:
            authorizationUrl: https://example.com/oauth/authorize
            scopes:
              read: read things
  ```
  ```
  $ eidos generate --spec oauth2-implicit.yaml --dry-run >/dev/null; echo $?
  0                                   # no diagnostics at all
  $ eidos generate --spec oauth2-implicit.yaml --output ./o1
  generation failed: write generated files: render "generator.yaml": failed to marshal generator.yaml: generated config is invalid: auth[0]: oauth2 requires token_url
  $ eidos generate-config --spec oauth2-implicit.yaml --output g1.yaml
  failed to generate starter config: failed to generate starter config: generated config is invalid: auth[0]: oauth2 requires token_url
  ```
  Workaround used to keep testing Petstore: pre-seed `<out>/generator.yaml` with `provider: {name, version}` and pass it as `--config` with `--force`, which makes the generator skip rendering its own `generator.yaml`.

<a id="e2e-02"></a>

### E2E-02 Same-document `$ref`s are resolved only by their last path segment in `components.*`: any other JSON Pointer is silently unresolved (empty schema, missing parameters, unwired construct, no diagnostic) or resolves to the wrong component
- Severity: high
- Category: silent-drop (and wrong output)
- Location: pkg/parser/ref_file.go:85-102 (`ResolveSchemaReference`: `spec.Components.Schemas[referenceBaseName(schema.Ref)]`), same pattern at pkg/parser/ref_file.go:127 (parameters), :160 (request bodies), :193 (responses), :251 (security schemes); `referenceBaseName` at pkg/parser/ref_file.go:439-445 (`ref[strings.LastIndex(ref, "/")+1:]`); the unresolved ref is swallowed at pkg/transformer/from_parser.go:440-442 (`return cur // unresolvable: return the ref schema as-is`)
- Evidence: reproduced     Confidence: confirmed
- What: for a `#…` reference in the entry document the typed resolvers ignore the pointer and look up only its final token in the matching `components` map. `validateRefs` walks the raw AST with a real JSON-Pointer resolver, so the reference passes validation; the typed lookup then fails and the caller keeps the bare ref object, with no diagnostic. Two consequences:
  1. **Silent loss.** A pointer to anything other than `#/components/<kind>/<name>` (e.g. `#/paths/~1x/get/responses/200/content/application~1json/schema/items`, `#/paths/~1x/get/parameters/0`, `#/components/schemas/Pet/properties/name`) yields an empty schema / a missing parameter. The construct is generated with no arguments, marked "not wired", and its docs page says "consult the eidos generation warnings for the exact cause" — but there is no warning about the reference. For a resource the only hint blames the spec: `Managed resource has no writable attributes … The inferred create (operation X) does not contribute a writable request body; verify the spec's create operation declares its inputs`.
  2. **Wrong target.** If the last token happens to equal a component name, that unrelated component is used.
- Trigger: bundlers that inline and cross-reference by path. The APIs.guru DigitalOcean bundle has no `components.schemas` at all; every shared schema/parameter is a `#/paths/…` pointer. Result: 24 of the 28 managed resources are "not wired" with a single `Dynamic` computed attribute (e.g. `digital-ocean-api_domain`: schema is just `domain (Dynamic, computed)`, example HCL is an empty block), 24 × `Managed resource has no writable attributes`, and zero diagnostics mentioning a `$ref`.
- Repro: `min/ref-deep-pointer.yaml` — `GET /things` defines the item schema inline (`id` readOnly, `name` required, `size`); `POST /things` and `GET /things/{id}` reference it with `$ref: '#/paths/~1things/get/responses/200/content/application~1json/schema/items'`:
  ```
  $ eidos generate --spec ref-deep-pointer.yaml --output rd        # exit 0
  warning: Managed resource has no writable attributes: Resource t_thing has no Required or Optional attributes … (operation createThing) does not contribute a writable request body; verify the spec's create operation declares its inputs …
  $ cat rd/examples/resources/thing/resource.tf
  resource "t_thing" "example" {
  }
  ```
  Control `min/ref-deep-pointer-control.yaml` (same schema under `components.schemas.Thing`) → wired resource with `name`/`size`.
  Wrong-target variant `min/ref-deep-pointer-decoy.yaml` (adds an unrelated `components.schemas.items` with one property `decoy_field`):
  ```
  $ eidos generate --spec ref-deep-pointer-decoy.yaml --output rdd && cat rdd/examples/resources/thing/resource.tf
  resource "t_thing" "example" {
    decoy_field = "example"
  }
  ```
  Parameter/response variant: `min/ref-percent-encoded.yaml` through the CLI → `data "t_get_thing_copy"` has no `id` argument, body is `"Read is not wired to a remote API endpoint."`, stderr is empty.
- Duplicate of: [PRS-01](parser-versions.md#prs-01) — same root cause; kept here for its additional evidence, not counted separately.

<a id="e2e-03"></a>

### E2E-03 Generated provider does not compile when a construct name ends in `_test` (or a GOOS/GOARCH word): the file is named `…_test.go` / `…_windows.go` and Go excludes it from the build (Netlify)
- Severity: high
- Category: bug
- Location: pkg/generator/datasource.go:30, pkg/generator/action.go:22, pkg/generator/resource.go:32, pkg/generator/ephemeral.go:31, pkg/generator/list.go:33, pkg/generator/function.go:22 (all `fmt.Sprintf("<kind>_%s.go", naming.SnakeCase(x.Name))` with no guard on the name's suffix); mirrored in pkg/generator/recorder.go:404-526
- Evidence: reproduced     Confidence: confirmed
- What: the Go file for a construct is `internal/provider/<kind>_<snake_name>.go`. If `<snake_name>` ends in `_test` the file is a Go *test* file; if it ends in a GOOS/GOARCH name (`_windows`, `_linux`, `_darwin`, `_arm64`, `_amd64`, `_js`, …) it carries an implicit build constraint. Either way the type it defines is missing from the normal build while `provider.go` still references it. Generation itself reports nothing (exit 0, no diagnostic).
- Trigger: Netlify's spec has `getSplitTest`, `createSplitTest`, `updateSplitTest`, `enableSplitTest`, `disableSplitTest`:
  ```
  $ cd runs/netlify/out && go build ./...
  internal/provider/provider.go:216:11: undefined: GetSplitTestDataSource
  internal/provider/provider.go:370:11: undefined: CreateSplitTestAction
  internal/provider/provider.go:372:11: undefined: UpdateSplitTestAction
  internal/provider/provider.go:374:11: undefined: EnableSplitTestAction
  internal/provider/provider.go:376:11: undefined: DisableSplitTestAction
  ```
  (`go vet` fails the same way.) Any API with an entity called "test", "speed test", "A/B test", "windows", "linux", "arm" … hits it.
- Repro: `min/name-ends-in-test.yaml` — one operation:
  ```yaml
  paths:
    /sites/{site_id}/traffic_splits/{split_test_id}:
      get:
        operationId: getSplitTest
        parameters: [ …two required path params… ]
        responses:
          "200": { description: ok, content: { application/json: { schema: { type: object, properties: { id: {type: string}, name: {type: string} } } } } }
  ```
  ```
  $ eidos generate --spec name-ends-in-test.yaml --output nt        # exit 0
    internal/provider/data_source_get_split_test.go
  $ cd nt && GOFLAGS=-mod=mod go mod tidy && go build ./...
  internal/provider/provider.go:98:11: undefined: GetSplitTestDataSource
  ```
  `min/name-ends-in-goos.yaml` (same spec, `operationId: getAgentWindows`) → `data_source_get_agent_windows.go` → `undefined: GetAgentWindowsDataSource` when building on linux.
- Duplicate of: [PRV-01](gen-provider.md#prv-01) — same root cause; kept here for its additional evidence, not counted separately.

<a id="e2e-04"></a>

### E2E-04 Path-keyword substring matching overrides CRUD inference: `/releases` becomes an ephemeral resource that POSTs on every plan, `…/search` GETs become never-wired functions
- Severity: high
- Category: bug
- Location: pkg/api/handler.go:3758-3759 (`functionKeywords = {"search","compute","calculate","convert","lookup","query"}`, `ephemeralKeywords = {"credentials","token","session","lease","ticket"}`), pkg/api/handler.go:3823-3837 (`keywordKind`, uses `containsAny(pathLower, …)` = `strings.Contains` over the whole lower-cased path), called from pkg/api/handler.go:3774-3777 (`classifyOperation`) *before* `methodKind`, so it pre-empts resource/data-source inference
- Evidence: reproduced     Confidence: confirmed
- What: classification is a substring test on the full path, including parameter names and unrelated words:
  ```go
  if method == "GET" && containsAny(pathLower, functionKeywords) { return kindFunction, true }
  if method == "POST" && containsAny(pathLower, ephemeralKeywords) && !transformer.IsLifecycleSubpath(pathLower) { return kindEphemeral, true }
  ```
  Two consequences, neither reported by any diagnostic:
  1. **POST → ephemeral resource.** "re**lease**s", "{webhook_**token**}", "input_**token**s", "upload_**session**s", "support **ticket**s" all match. The create of a durable CRUD entity is taken out of its CRUD group (so no managed resource is produced; its update/delete become standalone actions and its read a data source) and emitted as an ephemeral resource whose `Open` is wired — it really sends the POST. Terraform opens ephemeral resources on every plan and apply, so each `terraform plan` would create a new, untracked remote object.
  2. **GET → provider-defined function.** The endpoint gets no data source; the generated function body is `resp.Error = function.NewFuncError("Run is not wired to a remote API endpoint.")` (functions are never wired), so the operation is unusable.
- Trigger (real specs, from `runs/*/summary.json`):
  - GitHub: `POST /repos/{owner}/{repo}/releases` (`repos/create-release`, full CRUD exists at `/releases/{release_id}`) → `ephemeral_repos_create_release.go`; also `reactions/create-for-release`, `repos/generate-release-notes`, `repos/upload-release-asset`, `orgs/review-pat-grant-request(s-in-bulk)`, `orgs/update-pat-access(es)` (path contains `personal-access-token…`). All 7 `GET /search/*` endpoints → functions.
  - Discord: `execute_webhook`, `execute_slack_compatible_webhook`, `execute_github_compatible_webhook` (path parameter is named `{webhook_token}`), `create_interaction_response` (`{interaction_token}`) → ephemeral; 3 search GETs → functions.
  - OpenAI: `POST /responses/input_tokens` (token *counting*) → ephemeral; `GET /organization/usage/file_search_calls`, `…/web_search_calls` → functions.
  - Box: `POST /users/terminate_sessions`, `/groups/terminate_sessions`, `/files/upload_sessions/{id}/commit` → ephemeral; `GET /search` → function.
  - Twilio: `create_sip_credential` / `update_sip_credential` (a durable CRUD entity) → ephemeral.
  - Netlify: `GET /sites/{site_id}/database/compute/settings` → function (`compute`).
  - Docker: `GET /images/search` → function; `POST /session` → ephemeral.
- Repro: `min/keyword-misclassify.yaml` — a textbook CRUD group `POST /releases`, `GET|PATCH|DELETE /releases/{id}` plus `GET /images/search`:
  ```
  $ eidos generate --spec keyword-misclassify.yaml --output km
  Resources: 0   Data sources: 1   Actions: 2   Ephemeral resources: 1   Functions: 1
    internal/provider/action_delete_release.go
    internal/provider/action_update_release.go
    internal/provider/data_source_get_release.go
    internal/provider/ephemeral_create_release.go      # Open(): e.client.NewRequest(ctx, http.MethodPost, reqPath, …)
    internal/provider/function_search_images.go        # Run(): NewFuncError("Run is not wired to a remote API endpoint.")
  ```
  The only diagnostic printed is an unrelated attribute-name warning; nothing says the CRUD group was broken up or that the search endpoint is unusable. Renaming the path to `/builds` yields one managed resource.

<a id="e2e-05"></a>

### E2E-05 In-house YAML lexer rejects plain keys that contain a colon (`board:read:`, `https://host:`, `token:software:totp:`)
- Severity: high
- Category: bug
- Location: pkg/parser/lexer.go:2091-2104 (`isValidYAMLKey`), raised at pkg/parser/lexer.go:810-812 (`parseMapping`)
- Evidence: reproduced     Confidence: confirmed
- What: `splitMapping` correctly finds the key/value separator (a `:` followed by whitespace/EOL, per YAML 1.2 §7.3.3), but `isValidYAMLKey` then rejects any unquoted key that still contains a colon:
  ```go
  // For unquoted keys, reject any colon at all. Since splitMapping already
  // removed the separator, any remaining colon came from inside the key.
  return !strings.Contains(trimmed, ":")
  ```
  A colon inside a plain scalar that is not followed by a space is legal YAML and extremely common in OpenAPI: OAuth scope names (`board:read`, `repo:status`), URL keys in examples, URN-style example names. PyYAML and yaml.v3 (already a dependency in go.mod) both accept all of these.
- Trigger: three of the nine YAML specs downloaded fail to load at all:
  - OAI's own 3.1 example `tictactoe.yaml:213` — `board:read: Read the board` (an OAuth scope)
  - Adyen Checkout `CheckoutService-v71.yaml:18841` — `https://www.your-domain1.com: pub.v2...` (example value)
  - Okta management spec `:26562` — `token:software:totp:` (example name)
- Repro: `min/yaml-colon-key.yaml`
  ```yaml
  openapi: 3.0.0
  info:
    title: t
    version: "1"
  paths: {}
  components:
    securitySchemes:
      o:
        type: oauth2
        flows:
          clientCredentials:
            tokenUrl: https://example.com/token
            scopes:
              board:read: Read the board
  ```
  ```
  $ eidos generate --spec yaml-colon-key.yaml --dry-run
  failed to load spec: yaml-colon-key.yaml:14:13: unquoted key contains invalid character
  ```
  (`min/yaml-url-key.yaml` reproduces the URL-key form: `https://www.example.com: abc` → same error.)
- Duplicate of: [LEX-02](parser-lexer.md#lex-02) — same root cause; kept here for its additional evidence, not counted separately.

<a id="e2e-06"></a>

### E2E-06 In-house YAML lexer cannot parse flow collections that span lines
- Severity: high
- Category: bug
- Location: pkg/parser/flow.go:38-70 (`parseYAMLFlow` — "parses text as a single-line YAML flow collection"; anything else falls back to plain-scalar handling); the resulting errors surface at pkg/parser/lexer.go:776 (`parseMapping`, "wrong indentation in mapping") and pkg/parser/lexer.go:1389 (`parseScalarBlock`, "wrong indentation in scalar block")
- Evidence: reproduced     Confidence: confirmed
- What: a `{ ... }` / `[ ... ]` flow collection is only recognized when it opens and closes on one line. When it spans lines (the normal way to embed a JSON example in a YAML spec) the opening line is taken as a plain scalar and the following lines are reported as an indentation error that points at the wrong construct.
- Trigger: OAI's own `uspto.yaml:49` (`example:` followed by a JSON object on the next lines) and Docker Engine `swagger.yaml:6401` (`example: {` with the members on following lines). Both load fine with PyYAML.
- Repro: `min/yaml-flow-multiline-sameline.yaml`
  ```yaml
  openapi: 3.0.0
  info:
    title: t
    version: "1"
  paths: {}
  components:
    schemas:
      S:
        type: object
        example: {
            "a": 1,
            "b": 2
          }
  ```
  ```
  $ eidos generate --spec yaml-flow-multiline-sameline.yaml --dry-run
  failed to load spec: yaml-flow-multiline-sameline.yaml:11:11: wrong indentation in mapping
  ```
  `min/yaml-flow-multiline-nextline.yaml` (the `{` on its own line under `example:`) → `:12:11: wrong indentation in scalar block`.
- Also observed as: [LEX-12](parser-lexer.md#lex-12).

<a id="e2e-07"></a>

### E2E-07 A response with `description: ""` is rejected as "missing the required 'description' field" (blocks PagerDuty, Vercel, Sentry)
- Severity: high
- Category: bug
- Location: pkg/parser/validate.go:110-124 (`nestedRequiredValidator.checkResponse`)
- Evidence: reproduced     Confidence: confirmed
- What: presence is tested by comparing the decoded string with the empty string, so a field that is present but empty counts as absent, and the result is an Error that aborts generation:
  ```go
  if v.version != Version3_1 && r.Description == "" {
      v.diags = append(v.diags, Diagnostic{
          Severity:       SeverityError,
          Summary:        "Missing required field",
          Detail:         fmt.Sprintf("Response in %s is missing the required 'description' field.", where),
  ```
  OpenAPI requires the field to be present; an empty string satisfies that, and the value has no bearing on generated code. The message also omits the status code, so a 7-response operation produces identical lines (Vercel: the same line 24 times for `POST /v1/sandboxes`).
- Trigger: `"description": ""` on any inline response in a 2.0/3.0 spec. Three large vendor specs are rejected outright for this alone: PagerDuty (3 errors), Vercel (hundreds), Sentry (dozens). Verified with `jq` that the field is present and empty in each (e.g. PagerDuty `GET /analytics/raw/incidents/{id}` → `"200": {"description": "", ...}`).
- Repro: `min/empty-response-description.yaml`
  ```yaml
  openapi: 3.0.3
  info:
    title: t
    version: "1"
  paths:
    /things:
      get:
        operationId: listThings
        responses:
          "200":
            description: ""
  ```
  ```
  $ eidos generate --spec empty-response-description.yaml --dry-run
  error: Missing required field: Response in GET /things is missing the required 'description' field.
  spec cannot be generated: the provider IR contains error diagnostics (see above)
  exit=1
  ```

<a id="e2e-08"></a>

### E2E-08 A schema property named `$ref` is rejected as an invalid reference (blocks the Kubernetes spec)
- Severity: high
- Category: bug
- Location: pkg/parser/validate.go:316-339 (`refValidator.walk` — context-free: `if key == "$ref" { rv.checkRef(e.Value, depth); continue }` for every map in the AST), error raised at pkg/parser/validate.go:342-354 (`checkRef`)
- Evidence: reproduced     Confidence: confirmed
- What: every mapping key spelled `$ref` is treated as a Reference Object, including a key that sits directly under `properties`, where keys are property *names*. The value there is a schema (an object), so validation fails with "$ref must be a string".
- Trigger: any API that models JSON Schema as data. Kubernetes `swagger.json` (`definitions/io.k8s.apiextensions-apiserver.pkg.apis.apiextensions.v1.JSONSchemaProps/properties/$ref`) and Okta (`components/schemas/UserSchemaPropertiesProfileItem/properties/$ref`). The whole 1175-operation Kubernetes spec is refused for this single line, and the error carries no location.
- Repro: `min/ref-property-name.yaml`
  ```yaml
  components:
    schemas:
      JSONSchemaProps:
        type: object
        properties:
          $ref:
            type: string
          description:
            type: string
  ```
  (plus a one-operation `paths` that references the schema)
  ```
  $ eidos generate --spec ref-property-name.yaml --dry-run
  error: Invalid $ref: $ref must be a string containing a JSON Pointer reference.
  spec cannot be generated: the provider IR contains error diagnostics (see above)
  exit=1
  ```
- Also observed as: [PRS-06](parser-versions.md#prs-06).

<a id="e2e-09"></a>

### E2E-09 `$ref` keys inside `example` / `examples.*.value` payloads are resolved as references
- Severity: medium
- Category: bug
- Location: pkg/parser/validate.go:316-339 (`refValidator.walk`, same context-free walk as the previous finding), error raised via pkg/parser/validate.go:360-374 (`checkRef` → `ResolveLocalRef`)
- Evidence: reproduced     Confidence: confirmed
- What: example payloads are literal data, but the reference validator walks into them and tries to resolve any `$ref` member, raising an Error when the pointer does not exist in the OpenAPI document.
- Trigger: an example whose payload is itself a JSON Schema document. Okta: `components/examples/UserSchemaResponse/value/properties/profile/allOf/0` is `{"$ref": "#/definitions/base"}` (ten such sites) and `components/schemas/LogDevice/example` contains another.
- Repro: `min/ref-in-example.yaml` — a response media type with
  ```yaml
                example:
                  id: abc
                  jsonSchema:
                    allOf:
                      - $ref: '#/definitions/base'
  ```
  ```
  $ eidos generate --spec ref-in-example.yaml --dry-run
  error: Unresolvable $ref: Could not resolve token "definitions" at position 1 in "#/definitions/base".
  spec cannot be generated: the provider IR contains error diagnostics (see above)
  exit=1
  ```

<a id="e2e-10"></a>

### E2E-10 HEAD, OPTIONS and TRACE operations are dropped without any diagnostic
- Severity: medium
- Category: silent-drop
- Location: pkg/transformer/from_parser.go:56-66 (`OperationsFromSpecWithOptions`: `add(MethodGet…)`, `Put`, `Post`, `Delete`, `Patch` only) and pkg/api/handler.go:1968-1986 (method table and `for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"}`)
- Evidence: reproduced     Confidence: confirmed
- What: the parser model carries `PathItem.Head/Options/Trace`, but neither the transformer's operation map nor the classification loop ever looks at them, and nothing emits a diagnostic for the skipped operations — a fail-loud violation.
- Trigger: any spec with `head:`/`options:`/`trace:` operations. Operation accounting (spec operations vs `(method, path)` pairs referenced anywhere in the IR preview, cross-checked against all diagnostics): Docker Engine `HEAD /_ping`, `HEAD /containers/{id}/archive`; Box `OPTIONS /events`, `OPTIONS /files/content` (the documented way to obtain the long-poll URL / preflight an upload); Kubernetes has 6 HEAD + 6 OPTIONS, Vercel 4 HEAD.
- Repro: `min/keyword-misclassify.yaml` also declares
  ```yaml
    /status:
      head:
        operationId: pingHead
        responses: {"200": {description: ok}}
      options:
        operationId: statusOptions
        responses: {"200": {description: ok}}
  ```
  Neither `pingHead` nor `statusOptions` appears in any generated file, in the construct counts, or in stderr (`grep -ri 'pinghead\|statusoptions' km/ km.err` → no match).
- Also observed as: [XFC-27](transformer-core.md#xfc-27).

<a id="e2e-11"></a>

### E2E-11 API/MCP reject percent-encoded JSON-Pointer `$ref`s that the CLI accepts (DigitalOcean spec: valid via CLI, 113 errors via `/api/v1/validate` and `eidos/inspect`)
- Severity: medium
- Category: bug
- Location: pkg/parser/ref_local.go:40-48 (`ResolveLocalRef`: `pointer := ref[1:]` then `parsePointerTokens`, which only decodes `~0`/`~1`, pkg/parser/ref_local.go:112-159); contrast pkg/parser/ref_file.go:279-280 (`localRefResolver.resolve` → `url.Parse(ref)`, which percent-decodes the fragment). Selection between the two at pkg/parser/validate.go:361-365 (`if rv.resolver == nil`).
- Evidence: reproduced     Confidence: confirmed
- What: a `$ref` is a URI reference, so its fragment must be percent-decoded before it is read as a JSON Pointer (RFC 6901 §6). The file-backed resolver used for CLI file inputs does that; the same-document resolver used for inline documents (HTTP API, MCP tools) does not, so the same spec is valid or invalid depending on the entry point.
- Trigger: bundlers that emit path-item refs with encoded braces, e.g. the APIs.guru DigitalOcean bundle: `$ref: '#/paths/~1v2~1account~1keys~1%7Bssh_key_identifier%7D/get/parameters/0'` (113 such refs). CLI dry-run: exit 0, 0 errors, 100 resources. `POST /api/v1/validate`: `valid: false`, 113 × `Unresolvable $ref`.
- Repro: `min/ref-percent-encoded.yaml`
  ```yaml
    /things/{id}/copy:
      get:
        operationId: getThingCopy
        parameters:
          - $ref: '#/paths/~1things~1%7Bid%7D/get/parameters/0'
        responses:
          "200":
            $ref: '#/paths/~1things~1%7Bid%7D/get/responses/200'
  ```
  ```
  $ eidos generate --spec ref-percent-encoded.yaml --dry-run        # exit 0, "Data sources: 2", no diagnostics
  $ curl -s -X POST --data-binary @ref-percent-encoded.yaml http://127.0.0.1:18473/api/v1/validate | jq '{valid, d: .diagnostics[0].detail}'
  { "valid": false,
    "d": "Could not resolve token \"/things/%7Bid%7D\" at position 2 in \"#/paths/~1things~1%7Bid%7D/get/parameters/0\"." }
  ```
  MCP `eidos/inspect` with the same text returns the same two errors.
- Duplicate of: [PRS-07](parser-versions.md#prs-07) — same root cause; kept here for its additional evidence, not counted separately.

<a id="e2e-12"></a>

### E2E-12 `--dry-run` never renders files, so it exits 0 for specs whose write-mode run fails (docs-size cap on Discord and OpenAI; `generator.yaml` validation on Petstore/Netlify)
- Severity: medium
- Category: bug
- Location: pkg/generator/recorder.go:86-88 (`case ModeRecord: return CollectFromProviderIR(provider, opts.CollectOptions), nil` — a path list only); the checks that only write mode reaches are pkg/generator/harness.go:119-131 (`renderFileSafely` errors and the `MaxDocsFileBytes` cap)
- Evidence: reproduced     Confidence: confirmed
- What: docs/usage.md presents dry-run as the preview of generation ("Use `--dry-run` to preview the generated provider layout first"), and the comment in `Run` says both modes enforce the size cap "so a dry run fails the same way a write would". That holds for the schema-size estimate only. Everything that is detected while rendering — a docs page over the 488.3 KiB Registry cap, the starter `generator.yaml` failing its own validation, any per-file render error — is invisible to dry-run: it prints the file list, no diagnostic, exit 0. Write mode then aborts all-or-nothing.
  The remedy the error names (`limits.max_docs_file_bytes`, and `limits.max_description_bytes` in the schema-cap error) is a `generator.yaml` section that docs/usage.md's "generator.yaml reference" does not document at all (`grep -n 'max_docs_file_bytes\|max_description_bytes' docs/ README.md` → no hits).
- Trigger: Discord (3.1, 250 ops) and OpenAI (3.1, 388 ops), both exit 0 in dry-run:
  ```
  $ eidos generate --spec specs/discord-31.json --dry-run >/dev/null; echo $?
  0
  $ eidos generate --spec specs/discord-31.json --output runs/discord-31/out
  generation failed: write generated files: docs file "docs/data-sources/deprecated_list_pins.md" renders to 910.9 KiB, over the 488.3 KiB cap (the Terraform Registry truncates oversize documents; reduce descriptions, or raise limits.max_docs_file_bytes to accept the truncation)
  $ eidos generate --spec specs/openai.yaml --output runs/openai/out
  generation failed: write generated files: docs file "docs/data-sources/beta_get_response.md" renders to 569.8 KiB, over the 488.3 KiB cap (…)
  ```
  Only the first offending file is named, so the user learns about the oversize pages one run at a time.
- Repro: smallest self-contained case is `min/oauth2-implicit.yaml` (see the OAuth2 finding): dry-run exit 0, write exit 1.
- Duplicate of: [ADV-02](e2e-adversarial.md#adv-02) — same root cause; kept here for its additional evidence, not counted separately.

<a id="e2e-13"></a>

### E2E-13 The starter `generator.yaml` is not a fixed point: `generate --config <starter>` produces a different provider than `generate` (ephemerals lose their wiring, import behavior flips, auth entries attach to the wrong scheme)
- Severity: medium
- Category: bug
- Location: pkg/generator/config_generator.go:362-378 (`convertEphemeralResources`: emits `open_mapping` + `result_fields` only, nothing for the request body), pkg/generator/config_generator.go:213-240 (`convertResources`: always writes `id_attribute` / `import_format: r.ImportIDFormat`), pkg/generator/config_generator.go:520-560 (auth entries carry `scheme: oauth2` with no reference to the spec's security-scheme name)
- Evidence: reproduced     Confidence: confirmed
- What: every write-mode run drops a `generator.yaml` into the output and tells the user "Next: edit generator.yaml, then run `eidos generate --config …`"; config_generator.go says the file "round-trips losslessly". Running the pipeline with the unedited starter config (same `--provider-name`) gives the same construct counts but a different file set and different diagnostics on 6 of the 11 specs where `generate-config` succeeded:
  - **Ephemeral resources lose their wiring.** Adyen: both ephemerals are wired without the config; with it their `*_remote_test.go` files disappear and two new warnings appear: `Ephemeral resource "adyen-checkout-api_post_sessions" is not wired to a remote API endpoint: … its required config attribute "amount" is not referenced by any Open parameter (a bodiless open only sends declared parameters)`. Same on Box (8 ephemerals), Discord (4), OpenAI (6). On Twilio it goes the other way (2 ephemerals gain wiring).
  - **Import behavior flips.** DigitalOcean: without the config 12 resources get `import suppressed: import target is computed-only`; with it, the config's `id_attribute`/`import_format` re-enable import for 10 of them, 12 extra `resource_*_acceptance_test.go` / `*_remote_test.go` files appear, and the warning changes to `import target is computed-only: The import format "{alert_uuid}" …`.
  - **Auth entries are positional, not keyed.** OAI `tictactoe` (two OAuth2 schemes, `app2AppOauth` = clientCredentials, `user2AppOauth` = authorizationCode): the starter emits two anonymous `scheme: oauth2` entries with identical `client_id_env`/`client_secret_env`, and loading it back yields `warning: auth override names an undeclared OAuth2 flow: generator.yaml auth: entry selects flow "authorization_code" for scheme "app2AppOauth", which the spec does not declare`.
- Trigger: `eidos generate-config --spec S --provider-name P --output g.yaml && eidos generate --spec S --config g.yaml --dry-run --dry-run-output b.json` versus `eidos generate --spec S --dry-run --dry-run-output a.json`.
- Repro (Adyen, converted to JSON because of the YAML-lexer finding):
  ```
  $ diff <(jq -r '.files[].path' runs/adyen-checkout-31-conv/summary.json) <(jq -r '.files[].path' runs/adyen-checkout-31-conv/summary-cfg.json)
  < internal/provider/ephemeral_post_apple_pay_sessions_remote_test.go
  < internal/provider/ephemeral_post_sessions_remote_test.go
  $ jq '.diagnostics|length' runs/adyen-checkout-31-conv/summary.json runs/adyen-checkout-31-conv/summary-cfg.json
  18
  20
  ```
  Not minimized below spec level; any POST classified as ephemeral that has a JSON request body with a required property should reproduce the first bullet.
- Duplicate of: [GTD-24](gen-testsdocs.md#gtd-24) — same root cause; kept here for its additional evidence, not counted separately.

<a id="e2e-14"></a>

### E2E-14 Diagnostic order is nondeterministic (map iteration) — stderr and the `--dry-run-output` JSON differ between identical runs
- Severity: medium
- Category: nondeterminism
- Location: pkg/transformer/from_parser.go:1437 (`for mediaType, mt := range body.Content`) and pkg/transformer/from_parser.go:1446 (`for name, s := range mt.Schema.Properties`) in `warnFormDataRequestBody`, each iteration appending a diagnostic
- Evidence: reproduced     Confidence: confirmed
- What: diagnostics are appended while ranging over Go maps, so their order changes from run to run. The generated file tree stayed byte-identical in every spec tested, but the diagnostics list is part of the tool's output: docs/usage.md calls the dry-run JSON "stable" and meant to "be consumed by other tooling".
- Trigger: any operation with two or more non-primitive properties in a form-encoded request body (Twilio, Stripe).
- Repro:
  ```
  $ for i in 1 2 3; do eidos generate --spec specs/twilio-api-v2010.json --dry-run --dry-run-output dr$i.json >/dev/null 2>&1; jq -c .diagnostics dr$i.json | md5sum; done
  462f475b47fe0032756babc4df8e2288  -
  7fca926de307bfd0d22064430227b2fe  -
  d6234b470deeeaff048ac4cc01194e50  -
  ```
  Sorted, the three lists are identical (`diff <(sort a) <(sort b)` → empty); e.g. the `PaymentMethod` / `TokenType` warnings swap places.
- Duplicate of: [XFC-18](transformer-core.md#xfc-18) — same root cause; kept here for its additional evidence, not counted separately.

<a id="e2e-15"></a>

### E2E-15 OpenAPI 3.1 operation without `responses` is rejected
- Severity: medium
- Category: bug
- Location: pkg/parser/validate.go:126-137 (`nestedRequiredValidator.checkOperation`)
- Evidence: reproduced     Confidence: confirmed
- What: `len(op.Responses) == 0` raises an Error for every version, but OpenAPI 3.1 dropped the requirement (the Operation Object's `responses` is no longer REQUIRED). The neighbouring `checkResponse` has the version switch the other way round: it waives the response `description` for 3.1, which 3.1 still requires.
- Trigger: OAI's published 3.1 example `non-oauth-scopes.yaml` (a single `GET /users` with only `security`).
- Repro: `min/v31-no-responses.yaml`
  ```yaml
  openapi: 3.1.0
  info:
    title: t
    version: "1"
  paths:
    /users:
      get:
        operationId: listUsers
  ```
  ```
  $ eidos generate --spec v31-no-responses.yaml --dry-run
  error: Missing required field: Operation GET /users is missing the required 'responses' object.
  spec cannot be generated: the provider IR contains error diagnostics (see above)
  exit=1
  ```
- Duplicate of: [PRS-08](parser-versions.md#prs-08) — same root cause; kept here for its additional evidence, not counted separately.

<a id="e2e-16"></a>

### E2E-16 One invalid or unsupported detail anywhere in a spec aborts the whole generation, and `skip_operations` cannot route around it (Okta, Sentry, PagerDuty, Kubernetes)
- Severity: medium
- Category: gap
- Location: pkg/parser/validate.go:84-108 (`checkParameter`: path parameter without `required: true` → Error), pkg/transformer/security.go:196 (`unsupported HTTP security scheme %q` → Error), cmd/eidos/generate.go (`spec cannot be generated: the provider IR contains error diagnostics`); validation runs on the whole document before `skip_operations`/`include_operations` filtering
- Evidence: reproduced     Confidence: confirmed
- What: every Error-severity diagnostic is fatal for the entire run, including ones that concern a single operation and have an unambiguous recovery (a path parameter is always required; an unknown HTTP auth scheme could be left unconfigured with a warning). There is no leniency switch, and excluding the offending operation in `generator.yaml` does not help because the error is raised before filtering.
- Trigger (after working around the false-positive rejections reported above):
  - Okta (726 operations): `error: Missing required field: Path parameter "id" in GET /api/v1/hook-keys/{id} must set required: true.` — one parameter.
  - Sentry (295 operations): `error: Failed to map security scheme to provider config: scheme "dsn": unsupported HTTP security scheme "DSN"` — one scheme used by the ingest endpoints.
- Repro:
  ```
  $ printf 'provider:\n  name: okta\n  version: 0.1.0\nskip_operations:\n  - getHookKey\n' > skip.yaml
  $ eidos generate --spec specs-patched/okta-patched.json --config skip.yaml --dry-run
  error: Missing required field: Path parameter "id" in GET /api/v1/hook-keys/{id} must set required: true.
  spec cannot be generated: the provider IR contains error diagnostics (see above)
  ```
  `min/http-scheme-custom.yaml` (`securitySchemes: {dsn: {type: http, scheme: DSN}}` used by one of two operations) → `error: Failed to map security scheme to provider config: scheme "dsn": unsupported HTTP security scheme "DSN"`, exit 1.

<a id="e2e-17"></a>

### E2E-17 Local spec files over 10 MiB are refused, with no override; GitHub, Vercel, Sentry and Cloudflare specs cannot be loaded as published
- Severity: medium
- Category: gap
- Location: pkg/specsource/specsource.go:236-245 (`readSpecFile`), cap defined at pkg/specsource/specsource.go:38-39 (`DefaultMaxBytes`); no CLI flag or env var sets `Options.MaxBytes` (grep of `cmd/` finds no reference)
- Evidence: reproduced     Confidence: confirmed
- What: the cap that `docs/usage.md` documents for *remote* fetches ("a 30-second timeout and a 10 MiB response cap") is also applied to local files, and nothing lets the user raise it. It is a raw byte count, so the same document passes or fails depending on whitespace. The helper's comment says the cap exists so an oversized file "fails with a clear error instead of allocating unbounded memory", but the code reads the whole file first and checks afterwards:
  ```go
  data, err := os.ReadFile(filepath.Clean(path))
  ...
  if int64(len(data)) > maxBytes {
  ```
- Trigger: `github.json` 14.3 MB, `github-31.yaml` 11.0 MB, `vercel.json` 12.5 MB, `sentry.json` 16.4 MB, `cloudflare.json` 29.9 MB. `jq -c .` on the GitHub file (7.6 MB) makes it load and generate in 11 s / 468 MB RSS, so the cap is not protecting anything here. Cloudflare is 15 MB even minified and cannot be loaded at all.
- Repro:
  ```
  $ eidos generate --spec specs/github.json --dry-run
  spec file ".../specs/github.json" exceeds the 10485760-byte maximum; use a smaller spec or split it into multiple files
  $ jq -c . specs/github.json > specs-min/github-min.json && eidos generate --spec specs-min/github-min.json --dry-run   # exit 0
  ```

<a id="e2e-18"></a>

### E2E-18 Generated acceptance tests force `TF_ACC=1`, so a plain `go test ./...` in a generated provider runs them and fetches/executes the Terraform CLI
- Severity: medium
- Category: docs (behavior contradicts the documented gate)
- Location: pkg/generator/acceptance_tests.go:165 (`t.Setenv("TF_ACC", "1")` emitted as the first statement of every `TestAcc<Resource>ResourceLifecycle`)
- Evidence: reproduced     Confidence: confirmed
- What: docs/PROJECT_DESIGN.md:2986 says "generated acceptance suites run under `TF_ACC=1` … and `TF_ACC=1` gates them out of the default `go test ./...` run", and the generated `GNUmakefile` advertises `testacc    Run acceptance tests (requires TF_ACC=1)`. But every generated `resource_<name>_acceptance_test.go` sets the variable itself:
  ```go
  func TestAccPetResourceLifecycle(t *testing.T) {
      t.Setenv("TF_ACC", "1")
      server := newPetResourceMockServer()
  ```
  so the gate never applies. `terraform-plugin-testing` then needs a Terraform CLI; with none on `PATH` it downloads the latest release through hc-install on every test-binary run.
- Trigger: `go test ./...` in any generated provider that has at least one managed resource, with `TF_ACC` unset.
- Repro: provider generated from OAI `petstore-expanded.yaml`, no `terraform` on PATH, `TF_ACC` unset:
  ```
  $ cd runs/oai-petstore-expanded/out && go test ./...
  --- FAIL: TestAccPetResourceLifecycle (13.39s)
      resource_pet_acceptance_test.go:85: TestCase error running init: unable to serve provider "swagger-petstore": timeout waiting on reattach config
  ```
  (That particular failure is an artifact of this sandbox's very long `TMPDIR` — Unix-socket path limit — and went away with a short `TMPDIR`: `ok … 12.590s`, the ~12 s being the Terraform download + lifecycle. The point is that the test ran at all without `TF_ACC`. Because it pulls and executes an external binary, all later `go test` runs in this report use `-skip '^TestAcc'`; see "Not covered".)
- Duplicate of: [GTD-02](gen-testsdocs.md#gtd-02) — same root cause; kept here for its additional evidence, not counted separately.

<a id="e2e-19"></a>

### E2E-19 CLI prints diagnostics without their source location; dry-run JSON has no location field either
- Severity: medium
- Category: bug
- Location: cmd/eidos/generate.go:490-497 (`printDiagnostic`)
- Evidence: reproduced     Confidence: confirmed
- What: the parser attaches a `SourceLocation` to its diagnostics (validate.go sets `SourceLocation: &r.SourceLocation` etc.), but the CLI printer formats only severity, summary and detail:
  ```go
  msg := d.Summary
  if d.Detail != "" { msg += ": " + d.Detail }
  fmt.Fprintf(w, "%s: %s\n", d.Severity.String(), msg)
  ```
  The `diagnostics` array in `--dry-run-output x.json` likewise carries only `severity`, `message`, `detail`.
- Trigger: every diagnostic on every spec. On large specs the fatal ones are unactionable, e.g. the single error that rejects the 4.4 MB Kubernetes spec is `error: Invalid $ref: $ref must be a string containing a JSON Pointer reference.` — no file, line, or JSON path. Slack's 20 errors are all `Invalid OpenAPI structure: schema must be a object, got *parser.SequenceNode` with nothing to tell them apart.
- Repro: any of the `min/` specs above; e.g. `ref-property-name.yaml` prints the error with no `file:line:col`.

<!-- Findings below were added by the second pass (scratch dir work/e2e-realworld-2, repros in work/e2e-realworld-2/min/). -->

<a id="e2e-20"></a>

### E2E-20 Data source whose response is an array of a discriminated `oneOf` does not compile: `schema/validator` is imported but the attribute is rendered as `DynamicAttribute` (OpenAI, Okta, PagerDuty)
- Severity: high
- Category: bug
- Location: pkg/generator/datasource.go:245-247 (`if objectSchemaNeedsBlockSizeValidators(ds.Schema) || schema.ObjectSchemaHasDiscriminatedUnion(ds.Schema) { f.AddImport(".../schema/validator", "validator") }`) + pkg/generator/internal/schema/polymorphism.go:183-185 (`schemaHasDiscriminatedUnion` recurses into `s.Collection.ElementType`, so a *list of* unions counts as "renders a DiscriminatorValidator")
- Evidence: reproduced     Confidence: confirmed
- What: the import gate and the renderer disagree. The predicate says a collection whose element is a discriminated union needs the `validator` package, but a data-source attribute of that shape is rendered as `schema.DynamicAttribute{Computed: true}` with no validators, so the import is unused and the whole provider fails to compile. Generation exits 0 with no diagnostic (neither for the compile problem nor for the downgrade of the typed union list to `Dynamic`). The equivalent property inside a managed resource compiles (also rendered `Dynamic`), so the defect is in the data-source path.
- Trigger: any GET whose 200 response is `type: array, items: {oneOf: [...], discriminator: …}` — a very common "list polymorphic things" shape. Hits 31 data sources in OpenAI (`beta_list_input_items`, `get_eval_runs`, `list_agent_*` …), 4 in Okta (`list_roles_for_client`, `list_assigned_roles_for_user`, `list_group_assigned_roles`, `list_device_os_accounts`), 2 in PagerDuty (`get_all_automation_actions`, `list_custom_fields_fields`).
- Repro: `work/e2e-realworld-2/min/ds-array-discriminated-union.yaml`
  ```yaml
  openapi: 3.0.3
  info: {title: t, version: "1"}
  paths:
    /roles:
      get:
        operationId: listRoles
        responses:
          "200":
            description: ok
            content:
              application/json:
                schema:
                  type: array
                  items:
                    oneOf:
                      - $ref: '#/components/schemas/StandardRole'
                      - $ref: '#/components/schemas/CustomRole'
                    discriminator: {propertyName: type}
  components:
    schemas:
      StandardRole: {type: object, properties: {type: {type: string}, label: {type: string}}}
      CustomRole:   {type: object, properties: {type: {type: string}, resource_set: {type: string}}}
  ```
  (the file on disk is the same content in block style, since flow mappings are fragile in the in-house lexer)
  ```
  $ eidos generate --spec ds-array-discriminated-union.yaml --output dsu; echo $?
  0                                                   # stderr empty
  $ cd dsu && GOFLAGS=-mod=mod go mod tidy && go build ./...
  internal/provider/data_source_list_roles.go:14:2: "github.com/hashicorp/terraform-plugin-framework/schema/validator" imported and not used
  $ grep 'Schema = ' internal/provider/data_source_list_roles.go
  resp.Schema = schema.Schema{…, Attributes: map[string]schema.Attribute{"items": schema.DynamicAttribute{Computed: true}}}
  ```

<a id="e2e-21"></a>

### E2E-21 A path parameter that shares its name with an object-typed response property is overwritten by it: ephemeral resources do not compile (`Dynamic.ValueString`), data sources demand an object as the identifier and are silently unwired (Vercel)
- Severity: high
- Category: bug
- Location: ephemeral: pkg/generator/ephemeral.go:426-445 (`ephemeralMergedAttributes`: a config/result type conflict resets the merged attribute to `ir.TypeDynamic`, Required → Optional+Computed) + pkg/generator/resource_crud.go:1259-1269 (`scalarValueExpr`: `default: return …ValueString()` — the path substitution still renders the now-Dynamic field as a string). Data source: pkg/transformer/resource_schema.go:1871-1876 (`DataSourceSchema`: the response loop does `a.Schema = schemaIRFromSpecRecursive(prop)` on the attribute the path parameter created, with no type check)
- Evidence: reproduced     Confidence: confirmed
- What: path parameters and response properties share one attribute namespace and the response side wins without a type comparison or diagnostic. Very common in real APIs: the path names an entity by its key (`/connect/token/{connector}`) and the response embeds that entity as an object (`connector: {id, type}`).
  - **Ephemeral resource**: the merged attribute degrades to `types.Dynamic`, but the Open body still emits `url.PathEscape(config.Connector.ValueString())` → the provider does not compile. Even when it compiled the path parameter would no longer be Required.
  - **Data source**: the path parameter becomes `connector = SingleNestedAttribute{Required: true, Attributes: {id: Computed}}` — the practitioner must pass an object whose only fields are computed (the generated example HCL is `connector = { }`), the string path value can no longer be supplied, and the Read body is the "not wired" scaffold. No diagnostic at generation time.
  - Action with the same shape is unaffected (its config and result are separate; `Connector types.String`).
- Trigger: Vercel `POST /v1/connect/token/{connector}` (an ephemeral by the known keyword rule, E2E-04) whose 200 response has `connector: {id, service, type, uid}` → `internal/provider/ephemeral_get_connector_token.go:89:87: config.Connector.ValueString undefined (type types.Dynamic has no field or method ValueString)`.
- Repro: `work/e2e-realworld-2/min/eph-pathparam-vs-response-object.yaml` — `POST /connect/token/{connector}` (`connector`: path, string, required), 200 response `{token: string, connector: {id: string, type: string}}`:
  ```
  $ eidos generate --spec eph-pathparam-vs-response-object.yaml --output epc; echo $?
  0                                                   # stderr empty
  $ cd epc && GOFLAGS=-mod=mod go mod tidy && go build ./...
  internal/provider/ephemeral_get_connector_token.go:70:87: config.Connector.ValueString undefined (type types.Dynamic has no field or method ValueString)
  ```
  Data-source variant `work/e2e-realworld-2/min/pathparam-vs-response-object-other.yaml` (`GET /status/{connector}` → `{state, connector: {id}}`): builds, stderr empty, but
  ```
  $ cat examples/data-sources/get_status/data-source.tf
  data "t_get_status" "example" {
    connector = {
    }
  }
  $ grep -A3 'AddError' internal/provider/data_source_get_status.go
  resp.Diagnostics.AddError("Generated provider scaffold", "Read is not wired to a remote API endpoint.")
  ```

<a id="e2e-22"></a>

### E2E-22 Generated unit tests fail out of the box for any resource whose Update succeeds with `204 No Content` (Netlify)
- Severity: medium
- Category: tests
- Location: pkg/generator/coverage_tests.go:613-624 (`Update_InvalidJSON` / `Update_MapError` cases: `newMockClientStatus(t, happyStatus(plan.updateOp), "{{")`); same construction for `Create_InvalidJSON` at pkg/generator/coverage_tests.go:472-475
- Evidence: reproduced     Confidence: confirmed
- What: the "malformed body" and "wrong-typed identifier" coverage cases mock the operation's declared success status and put a body in the response. When that status is 204 (or 304), Go's `net/http` server does not send a body for it at all, so `updateRemote` sees an empty body, treats `io.EOF` as "no content" (correctly) and reports nothing; the generated assertion `expected a diagnostic containing "Could not decode response body"` fails. The defect is in the generated test, not in the generated provider, but it means `go test ./...` in the freshly generated provider is red for a very common REST shape (PUT/PATCH → 204), and the generator emits no hint.
- Trigger: Netlify `updateSiteBuildHook`, `updateSiteDevServerHook`, `updateSiteAgentRunnerHook` (`PUT … responses: 204`) → 6 failing tests in the generated Netlify provider:
  ```
  --- FAIL: TestBuildHookResource_Update_InvalidJSON (0.01s)
      resource_build_hook_remote_test.go:249: expected a diagnostic containing "Could not decode response body", got: []
  --- FAIL: TestBuildHookResource_Update_MapError (0.00s)
      resource_build_hook_remote_test.go:258: expected a diagnostic containing "Could not map response to state", got: []
  (same for DevServerHook, AgentRunnerHook)
  ```
- Repro: `work/e2e-realworld-2/min/update-204-coverage-test.yaml` — `POST /hooks` (201, Hook), `GET|PUT|DELETE /hooks/{id}` with `PUT` responding only `"204": {description: No content}`:
  ```
  $ eidos generate --spec update-204-coverage-test.yaml --output u204   # exit 0, no diagnostics
  $ cd u204 && GOFLAGS=-mod=mod go mod tidy && go test -skip '^TestAcc' ./...
  --- FAIL: TestHookResource_Update_InvalidJSON (0.00s)
  --- FAIL: TestHookResource_Update_MapError (0.00s)
  FAIL	github.com/t/terraform-provider-t/internal/provider
  ```

<a id="e2e-23"></a>

### E2E-23 Schema-size cap error omits the "largest constructs" that the warning and the config docs promise, and its suggested remedy cannot work for Stripe
- Severity: low
- Category: robustness (actionability of a fail-loud error)
- Location: pkg/generator/size_limits.go:93-104 (`CheckProviderSchemaSize`, error branch returns without `largestConstructs`; only the warning branch at :106-114 lists them); pkg/config/limits.go:16-20 (doc comment: "generation fails with an error naming the estimate and the largest constructs")
- Evidence: reproduced     Confidence: confirmed
- What: the rejection of Stripe is legitimate — the estimate is sound (cross-check on Box: estimate 2.2 MiB vs 2.06 MiB for a JSON encoding of the real `GetProviderSchema` response of the built provider, so the estimator errs only slightly high), and Stripe's 167.2 MiB is ~2.6× the 64 MiB Terraform limit. But the error is the one place where the user needs to know *what* to cut, and it says only "Cut keys or resources (skip_operations, …), or set limits.max_description_bytes". It does not name the largest constructs (the warning, which fires between 48 and 60 MiB, does), contradicting the `LimitsConfig` comment. The description lever it recommends is far from sufficient: with `limits.max_description_bytes: 1` Stripe's estimate is still 120.2 MiB. With 612 operations and 19 s / 1.36 GB RSS per attempt, finding the right `skip_operations` set blind is impractical.
- Trigger: `eidos generate --spec specs/stripe.json --dry-run` (exit 1 after 2,574 lines / 1 MB of other diagnostics).
- Repro:
  ```
  $ eidos generate --spec stripe.json --dry-run 2>&1 | grep '^error'
  error: Provider schema exceeds the Terraform size limit: Estimated serialized provider schema size is 167.2 MiB, at or above the 60.0 MiB cap. … Cut keys or resources (skip_operations, generation.skip_*, resource_overrides with skip: true), or set limits.max_description_bytes to trim descriptions.
  $ printf 'provider:\n  name: stripe-api\n  version: 0.1.0\nlimits:\n  max_description_bytes: 1\n' > stripe.yaml
  $ eidos generate --spec stripe.json --config stripe.yaml --dry-run 2>&1 | grep -o 'size is [0-9.]* MiB'
  size is 120.2 MiB
  ```
  (Box estimate check: `limits: {max_schema_size_bytes: 1000}` → "Estimated … 2.2 MiB"; measured with a throwaway test in a copy of the generated Box provider, `work/e2e-realworld-2/schemasize/box/internal/provider/zz_schemasize_test.go`: `SCHEMA_JSON_BYTES=2158756`.)

<a id="e2e-24"></a>

### E2E-24 When write mode fails at render time, every pipeline diagnostic is discarded: the user sees one line instead of 2,170 (Kubernetes, Discord, OpenAI)
- Severity: medium
- Category: bug (fail-loud)
- Location: cmd/eidos/generate.go:271-282 (`files, err := generator.Run(…); if err != nil { return fmt.Errorf("generation failed: %w", err) }` — returns before `writeGenerateSummary(cmd, flags, specPath, provider, files, genDiags)`, the only place the collected `genDiags` are printed on this path; contrast `failBuildProviderIR` at :480-488, which prints them on the earlier failure paths)
- Evidence: reproduced     Confidence: confirmed
- What: diagnostics from parse/transform (warnings about unwired constructs, dropped parameters, suppressed imports, …) are collected into `genDiags` and printed only after a successful `generator.Run`. Any render/write failure (docs-file cap, the starter `generator.yaml` failing its own validation, a refused overwrite, an invalid regexp pattern, …) prints only the bare `generation failed:` line. Combined with ADV-02 (dry-run does not render, so it exits 0), no single run shows both the blocking error and the warnings.
- Trigger (real specs): Kubernetes (after the `$ref`-property patch): dry-run prints 2,170 diagnostics; `generate --output` prints exactly one line, `generation failed: write generated files: docs file "docs/actions/replace_batch_v1_namespaced_cron_job_status.md" renders to 505.5 KiB, over the 488.3 KiB cap …`. Discord: 141 → 1 line; OpenAI: 436 → 1 line.
- Repro: `work/e2e-realworld-2/min/write-fail-hides-diags.yaml` — a CRUD `Thing` with a read-only `id` (yields the "import suppressed" warning) plus a global implicit-only OAuth2 scheme (makes the write fail, E2E-01):
  ```
  $ eidos generate --spec write-fail-hides-diags.yaml --dry-run >/dev/null; echo $?
  warning: import suppressed: import target is computed-only: Resource "thing" stays non-importable …
  0
  $ eidos generate --spec write-fail-hides-diags.yaml --output wfh >/dev/null; echo $?
  generation failed: write generated files: render "generator.yaml": failed to marshal generator.yaml: generated config is invalid: auth[0]: oauth2 requires token_url
  1                                   # the warning is gone
  ```

<a id="e2e-25"></a>

### E2E-25 A path parameter followed by a suffix in the same segment (`/Calls/{Sid}.json`) is not recognised as a parameter: CRUD groups are never formed and the API gets no managed resources, silently (Twilio: 0 resources from 23 full-CRUD groups)
- Severity: high
- Category: silent-drop
- Location: pkg/transformer/crud.go:152 (`pathParamRe = regexp.MustCompile(`^\{([^}:]+)(?::[^}]*)?\}$`)` — a segment is a parameter only if the *whole* segment is `{…}`), used by `parsePath` at pkg/transformer/crud.go:458-471 for CRUD grouping
- Evidence: reproduced     Confidence: confirmed
- What: OpenAPI allows a path template segment to mix a parameter with literal text (`/Calls/{Sid}.json`, `/files/{name}.{ext}`, `/v1/{name}:cancel`). `parsePath` classifies such a segment as a literal, so the instance path `/Calls/{Sid}.json` has no trailing parameter and is never paired with the collection `/Calls.json`. Every operation is then classified individually: GET → data source, POST/DELETE → actions. Nothing reports that a create/read/update/delete set was found but not grouped.
- Trigger: Twilio API v2010 uses this style throughout: 31 instance paths `…/{Sid}.json` with GET+DELETE, 23 of them with a `POST` on the matching `….json` collection, i.e. textbook CRUD (Calls, Queues, Addresses, Applications, IncomingPhoneNumbers, SIP credential lists, …). Result: `Resources: 0`, 103 data sources, 91 actions, no diagnostic about grouping.
- Repro: `work/e2e-realworld-2/min/crud-json-suffix.yaml` — `POST /things.json` (201 Thing), `GET|POST|DELETE /things/{id}.json`; control `crud-json-suffix-control.yaml` is the same file with the `.json` suffixes removed:
  ```
  $ eidos generate --spec crud-json-suffix.yaml --dry-run 2>&1 | grep -E 'Resources|Data sources|Actions'
    Resources:            0
    Data sources:         1
    Actions:              3
  $ eidos generate --spec crud-json-suffix-control.yaml --dry-run 2>&1 | grep -E 'Resources|Data sources|Actions'
    Resources:            1
    Data sources:         0
    Actions:              1
  ```
  The only diagnostic in the suffixed run is an unrelated path-parameter/body-property collision warning.

<a id="e2e-26"></a>

### E2E-26 `POST` on the instance path is never taken as the Update: resources of APIs that update with POST (OpenAI, Stripe, Twilio) force replacement on every change, the update endpoint becomes a detached action, and nothing says so
- Severity: medium
- Category: gap (silent)
- Location: pkg/transformer/crud.go:443-456 (`chooseUpdateOps` considers only `MethodPut` and `MethodPatch`); the instance POST then falls through to action inference ("non-Create POSTs → actions")
- Evidence: reproduced     Confidence: confirmed
- What: many large APIs model "modify" as `POST /things/{id}` (OpenAI: "Modify assistant"; Stripe: every `POST /v1/<object>/{id}`; Twilio: `POST …/{Sid}.json`). For these CRUD groups the managed resource gets Create/Read/Delete wired but its Update is the "not wired" scaffold, every user-settable attribute is given `RequiresReplace`, and the real update operation is emitted as a separate action (`action_update_thing.go`). The effect is that any change to any attribute destroys and recreates the remote object (new ID, loss of whatever hangs off it: an assistant's threads, a vector store's files, a Stripe customer's history) instead of calling the API's documented update. No diagnostic mentions that an update operation existed but was not used; `resource_overrides[].update_operation` is the only way out and the user is not pointed to it.
- Trigger: spec count of CRUD groups whose instance path has GET + POST and no PUT/PATCH while the collection has POST: OpenAI 29 (assistants, evals, vector stores, chat completions, …; all 43 generated OpenAI resources carry the Update scaffold), Stripe 60, Twilio 18 (moot there today because of the `.json` suffix finding above).
- Repro: `work/e2e-realworld-2/min/post-update.yaml` — `POST /things` (create), `GET|POST|DELETE /things/{id}` (read / update / delete), `Thing = {id (readOnly), name, settings: {mode}}`:
  ```
  $ eidos generate --spec post-update.yaml --output pu       # exit 0; only the usual import-suppressed / id-collision warnings
  $ ls pu/internal/provider | grep -v test
  action_update_thing.go  json_convert.go  provider.go  resource_thing.go  validators.go
  $ grep -n 'not wired' pu/internal/provider/resource_thing.go
  207:	resp.Diagnostics.AddError("Generated provider scaffold", "Update is not wired to a remote API endpoint.")
  $ grep -o '"name": schema.StringAttribute{[^}]*}' pu/internal/provider/resource_thing.go
  "name": schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}}
  ```
  (`settings` and `settings.mode` likewise get `RequiresReplace`.)

<a id="e2e-27"></a>

### E2E-27 Swagger 2.0 `schemes` on each operation, with none at document level, yields one warning per operation (Kubernetes: 1,175 identical warnings, 54 % of all output)
- Severity: low
- Category: robustness (diagnostic flood)
- Location: pkg/parser/v2.go:372-382 (`if opSchemesNode != nil && !sameStringSet(opSchemes, schemes) { … "Operation-level schemes not honored" … }`)
- Evidence: reproduced     Confidence: confirmed
- What: the override check compares each operation's `schemes` with the document-level list even when the document declares none (`schemes` = `[]`), so a spec that consistently states `schemes: [https]` per operation — the Kubernetes style — gets one warning per operation, each saying the operation's schemes "differ from the document-level schemes []". There is nothing to override and nothing the user can change in the spec short of rewriting 1,175 operations; the real problem (no document-level scheme to build the base URL from, PRS-11) is not what the warning says. The flood buries the 426 other warnings of the run.
- Trigger: `kubernetes.json` (patched for E2E-08): 2,170 diagnostics, of which 1,175 are `warning: Operation-level schemes not honored: Operation "watchStoragemigrationV1StorageVersionMigrationList" declares schemes [https], which differ from the document-level schemes []. …`
- Repro: any Swagger 2.0 spec with no top-level `schemes` and `schemes: [https]` on each operation; e.g. `jq '.paths["/api/"].get.schemes, .schemes' kubernetes.json` → `["https"]`, `null`.

<a id="e2e-28"></a>

### E2E-28 A deprecated parameter on an operation that becomes a provider function emits `DeprecationMessage` on a `function.*Parameter`, which has no such field — provider does not compile (GitHub)
- Severity: high
- Category: bug
- Location: pkg/generator/function.go:265-267 (`functionParameterForSchema`: `if deprecationMessage != "" { elems = append(elems, astgen.KeyValue("DeprecationMessage", …)) }`), called from pkg/generator/function.go:250 with `arg.DeprecationMessage`
- Evidence: reproduced     Confidence: confirmed
- What: terraform-plugin-framework's `function.StringParameter` (and the other `function.*Parameter` types) has `Name`, `Description`, `MarkdownDescription`, `AllowNullValue`, `AllowUnknownValues`, `CustomType`, `Validators` — no `DeprecationMessage` (only schema attributes have it). The parameter-level deprecation that the transformer now carries (`deprecated: true` on a parameter → "This parameter is deprecated.") is copied verbatim into the function parameter literal, so the generated provider fails to compile. No diagnostic at generation time.
- Trigger: GitHub REST (`github.json`, minified past the size cap): `GET /search/code` (a function by the known `search` keyword rule, E2E-04) has the deprecated query parameters `sort`/`order` → `internal/provider/function_search_code.go:20: unknown field DeprecationMessage in struct literal of type function.StringParameter`. This is the only compile error in the 2,945-file GitHub provider.
- Repro: `work/e2e-realworld-2/min/function-deprecated-param.yaml` — `GET /search/code` with a required query `q` and a `deprecated: true` query `sort`, 200 → `{total_count: integer}`:
  ```
  $ eidos generate --spec function-deprecated-param.yaml --output fdp; echo $?
  0                                                   # stderr empty
  $ cd fdp && GOFLAGS=-mod=mod go mod tidy && go build ./...
  internal/provider/function_search_code.go:24:230: unknown field DeprecationMessage in struct literal of type function.StringParameter
  ```

## Not reviewed in this area

- Acceptance tests (`TestAcc*`) of the generated providers were not run (they need the Terraform CLI, which would be downloaded; GTD-02). No generated provider was exercised against a real API or `terraform plan/apply`, so runtime defects (wrong HTTP calls, state drift) are only covered where the generated unit tests catch them.
- Generated unit tests were capped at `timeout 600`–`1500` s; none hit the cap.
- Cloudflare (15 MB even minified) and Stripe (schema cap) were never generated, so their build/test stage is missing; Stripe was not reduced with `skip_operations` to a size that fits.
- The "patched" build/vet/test results are for hand-patched copies of the generated code: only the errors listed in the table were patched, so a defect hidden behind a patched one (e.g. runtime behaviour of the `Dynamic` path parameter after `ValueString` was replaced by `String`) is not assessed.
- Silent-drop accounting was done at operation granularity for 5 specs via `/api/v1/validate`'s `ir_preview`; parameter- and property-level drops were not counted per spec (only the systematic cases found in the quality skim).
- Diagnostic *quality* was sampled by message kind, not read message by message; the 1 MB Stripe stderr was only summarised.
- The quality skim covers one spec (Box) and three resources in depth; the OpenAI/Twilio observations come from targeted checks, not a full skim.
- The data-source variant of the path-parameter/response-collision finding and the array-of-union finding were checked for data sources, ephemerals, resources and actions as stated; list resources and functions were not checked for either.
