# Audit findings — Generator — provider, HTTP client, logging, build files, file harness

Part of the [Eidos audit register](../AUDIT_FINDINGS.md) (summary, index and cross-cutting findings live there). Tracking only — nothing here has been fixed.

- Scope: `pkg/generator/provider*.go`, `client.go`, `logging.go`, `size_limits.go`, `build_files.go`, `harness.go`, `recorder.go`, `formatter.go`
- Review status: complete (first pass by one reviewer largely by reading, then every entry re-checked by a second)
- Lead check: The second reviewer reproduced 20 of the 29 original entries with throwaway tests against generated providers, confirmed 9 by reading, refuted none outright and marked one latent. Lead re-ran: `_test`-suffixed construct does not build; a create POST is re-sent on 502.
- Findings: 27 (plus 4 recorded here that duplicate a finding in another area)

Paths such as `$S/...` and `$W/...` in reproductions are the reviewer's throwaway work directories, not part of the repository; the triggering spec fragment and the observed output are quoted inline.

## Reviewer's method notes

Scope: `pkg/generator/{provider,provider_auth,provider_filter,client,logging,size_limits,main,version,build_files,harness,recorder,formatter,doc}.go`
and the files they emit.

Scratch dirs: `<scratch>` = `$S/work/gen-provider` (first pass),
`<scratch2>` = `$S/work/gen-provider-2` (verification pass).

**Status: verification pass done.** The first pass read all 13 scope files but
reproduced only two findings. A second reviewer then re-checked every entry:
most are now reproduced with a generated provider plus throwaway Go tests in
`<scratch2>` (`out-auth/internal/client/zz_audit_test.go`,
`out-auth/internal/provider/zz_audit_test.go`, `out-filter/...`, `out-link/...`,
`mycloud/...`). The rest are confirmed by reading or corrected (see each
entry's `Verification:` bullet). Two new findings are appended under
"New findings (verification pass)".

Line numbers for `client.go` and `logging.go` refer to the generator source
file (the emitted code is a string template inside it).

Counts: 3 high, 10 medium, 18 low (31 entries: 29 original (the first pass's header said 28 but listed 18 lows) + 2 new). After verification, of the 29 original entries: 20 reproduced (fully or for their main claim), 9 confirmed by reading only, 0 fully refuted; 1 downgraded to latent (provider config schema fallback) and 3 partly corrected (MarkdownDescription truncation (a) latent, OIDC scopes lead, User-Agent wording / dead-code lead). The `Unverified auth leads` entry's sub-item (a) (`scheme: Bearer` gets no interceptor) would rate medium on its own.

---

**High**

**Medium**
**Low**
**New findings (verification pass)**
**Checked and found OK**

## Findings

<a id="prv-01"></a>

### PRV-01 Construct named `*_test` emits its implementation into a `_test.go` file; generated provider does not compile
- Severity: high
- Category: bug
- Location: pkg/generator/recorder.go:664 (`fileName`), recorder.go:402-406 (`collectResourceFiles`); same `resource_%s.go` / `data_source_%s.go` / `action_%s.go` / `ephemeral_%s.go` / `list_%s.go` / `function_%s.go` scheme at recorder.go:430-533 and in the per-construct writers
- Evidence: reproduced     Confidence: confirmed
- What: output paths are `internal/provider/resource_<snake name>.go`. `fileName` only neutralizes path separators and `..`; it does not guard Go's reserved filename suffixes. A construct whose snake name ends in `_test` yields `resource_unit_test.go`, which the Go toolchain treats as a test file and excludes from `go build`. `provider.go` still references the type, so the provider does not compile. Generation reports success with no diagnostic.
- Trigger: any resource/data source/action/etc. whose inferred name ends in `_test` (path `/unit_test`, operationId `getLoadTest`, ...).
- Repro: spec `<scratch>/specs/goos.yaml` (`POST /unit_test`, `GET|DELETE /unit_test/{id}`):
  ```
  $ eidos generate --spec specs/goos.yaml --output out-goos    # succeeds; lists internal/provider/resource_unit_test.go
  $ cd out-goos && GOFLAGS=-mod=mod go mod tidy && GOFLAGS=-mod=mod go build ./...
  internal/provider/provider.go:107:11: undefined: UnitTestResource
  ```
  (`go vet ./...` fails identically.)
- Verification: re-run in the verification pass with the current binary (`<scratch2>/o-goos`): same `undefined: UnitTestResource` build error.
- Also observed as: [ADV-04](e2e-adversarial.md#adv-04), [E2E-03](e2e-realworld.md#e2e-03).

<a id="prv-02"></a>

### PRV-02 Construct names ending in a GOOS/GOARCH token get filename build constraints; provider fails to build on other platforms
- Severity: high
- Category: bug
- Location: pkg/generator/recorder.go:664 (`fileName`) and the path scheme at recorder.go:402-533
- Evidence: reproduced     Confidence: confirmed
- What: Go applies an implicit build constraint to `*_GOOS.go`, `*_GOARCH.go`, `*_GOOS_GOARCH.go`. A resource named `linux` is written to `resource_linux.go` (compiled only for GOOS=linux) and `vm_arm64` to `resource_vm_arm64.go` (only GOARCH=arm64). `provider.go` references the type unconditionally, so the build breaks elsewhere. The emitted `.goreleaser.yml` builds 6 OSes x 4 arches, so a release always fails. No diagnostic.
- Trigger: any construct whose snake name is, or ends in `_` plus, a GOOS/GOARCH token: `linux`, `windows`, `darwin`, `android`, `ios`, `js`, `wasm`, `arm`, `arm64`, `amd64`, `386`, `solaris`, `plan9`, ... (paths like `/images/linux`, `/vm_arm64`). Note `/windows` happened to be singularized to `window`, which masks that one case.
- Repro: `<scratch>/specs/goos2.yaml` (paths `/images/linux`, `/vm_arm64`):
  ```
  $ eidos generate --spec specs/goos2.yaml --output out-goos2   # writes resource_linux.go, resource_vm_arm64.go
  $ cd out-goos2 && GOFLAGS=-mod=mod go mod tidy
  $ GOFLAGS=-mod=mod go build ./...                       # linux/amd64 host
  internal/provider/provider.go:109:11: undefined: VmArm64Resource
  $ GOOS=darwin GOARCH=arm64 GOFLAGS=-mod=mod go build ./...
  internal/provider/provider.go:107:11: undefined: LinuxResource
  $ GOOS=windows GOARCH=amd64 GOFLAGS=-mod=mod go build ./...
  internal/provider/provider.go:107:11: undefined: LinuxResource
  internal/provider/provider.go:109:11: undefined: VmArm64Resource
  ```
- Verification: re-run in the verification pass (`<scratch2>/o-goos2`, linux/amd64): same `undefined: VmArm64Resource` build error.

<a id="prv-03"></a>

### PRV-03 Generated client retries every method, including non-idempotent POST, on any 5xx/429/transport error
- Severity: high
- Category: bug
- Location: pkg/generator/client.go:543-571 (`Client.Do`), 1088-1099 (`DefaultRetryPolicy`), 1128-1146 (`DoWithRetry`), 324-331 (`WithRetry` doc), 369-377 (`New` defaults: `maxRetries: 3`, `retryPolicy: DefaultRetryPolicy`)
- Evidence: reproduced     Confidence: confirmed
- What: `WithRetry` is documented as "sets the retry policy and backoff for idempotent requests", but nothing inspects the method. `Do` wraps every request in `DoWithRetry`, and the default policy is
  ```go
  if err != nil { ...not ctx errors... return true }
  return resp.StatusCode >= http.StatusInternalServerError || resp.StatusCode == http.StatusTooManyRequests
  ```
  `Do` even buffers the body specifically so a POST can be re-sent. A create POST that the server processed but answered with 500/502/503/504 (or whose connection dropped after the request was written) is re-sent up to 3 more times.
- Trigger: `POST /things` create where a gateway returns 502 after the backend created the object. Expected result: up to 4 objects created, only the last one (if any) recorded in state; the rest are orphans.
- Repro: (verification pass) Generated resource Create does route through it: `httpReq, err := r.client.NewRequest(ctx, http.MethodPost, reqPath, bytes.NewReader(payload))` then `httpResp, err := r.client.Do(httpReq)` (`examples/mycloud-provider/internal/provider/resource_config.go:96-102`; same in a fresh provider). Throwaway test `TestAuditPostRetried` in `<scratch2>/out-auth/internal/client/zz_audit_test.go` (`<scratch2>` = `.../work/gen-provider-2`; provider generated from `<scratch2>/specs/auth.yaml`), `httptest` server answering every POST with 502:
  ```
  $ cd <scratch2>/out-auth && GOFLAGS=-mod=mod go test -run TestAuditPostRetried -v ./internal/client/
  zz_audit_test.go:34: POST attempts with default policy (maxRetries=3): 4
  zz_audit_test.go:44: POST attempts with New() defaults: 4
  ```
  One Terraform create issues 4 POSTs. Side effect observed in the Link-header test below: permanent transport errors (e.g. `unsupported protocol scheme ""`) are also retried, so such failures take ~11 s to surface.


<a id="prv-04"></a>

### PRV-04 `--force` stale-file cleanup trusts paths in `.eidos-generated.json` without validation (deletes outside the output dir)
- Severity: medium
- Category: security
- Location: pkg/generator/recorder.go:803-837 (`removeStaleGeneratedFiles`, `os.Remove` at :823), 748-768 (`readGenerationManifest`), 848-859 (`pruneEmptyDirs`)
- Evidence: reproduced     Confidence: confirmed
- What: every other output path goes through `safeRelPath` (harness.go:321-336), but manifest entries are used raw:
  ```go
  if err := os.Remove(filepath.Join(dir, filepath.FromSlash(p))); err != nil {
  ```
  A manifest entry such as `../../victim` or an absolute-looking `../../../home/u/.ssh/config` is joined and removed. `pruneEmptyDirs` then walks up from the same unvalidated path and `os.Remove`s parent directories that happen to be empty. The manifest is a file inside the output directory, i.e. repo content: the emitted dynamic-release workflow commits `.eidos-generated.json` to tags (build_files.go:726) and runs `eidos generate ... --output . --force` (build_files.go:709), so a manifest from a cloned/forked repo or a PR is consumed with `--force`.
- Trigger: output dir containing `.eidos-generated.json` with `{"by_mode":{"full":["../outside.txt"]}}`, then `eidos generate --spec x.yaml --output <dir> --force`. Expected: `<dir>/../outside.txt` is deleted.
- Repro: (verification pass, all paths inside `<scratch2>/mtest`)
  ```
  $ mkdir -p mtest/victimdir/sub mtest/out; echo keep > mtest/victim.txt; echo keep > mtest/victimdir/sub/f.txt
  $ printf '{"mode":"full","generated":["../victim.txt","../victimdir/sub/f.txt"],"by_mode":{"full":["../victim.txt","../victimdir/sub/f.txt"]}}' > mtest/out/.eidos-generated.json
  $ eidos generate --spec specs/auth.yaml --output mtest/out --force; echo exit=$?
  exit=0
  $ ls mtest
  out                      # victim.txt deleted; victimdir/sub/f.txt deleted and the now-empty victimdir/sub and victimdir pruned
  ```
  No diagnostic is printed. Severity left at medium only because `--force` on a directory containing an attacker-supplied manifest is required; in the emitted dynamic-release workflow that is exactly how eidos is invoked.
- Duplicate of: [CLI-01](surface-cli.md#cli-01) — same root cause; kept here for its additional evidence, not counted separately.

<a id="prv-05"></a>

### PRV-05 Unknown or unset credentials, and an unknown `endpoint`, are silently skipped in `Configure`
- Severity: medium
- Category: bug
- Location: pkg/generator/provider_auth.go:470-476 (`configFieldNonNull`), 186-206, 213-240, 287-395 (every scheme guard); pkg/generator/provider.go:238-259 (endpoint guard)
- Evidence: reproduced     Confidence: confirmed
- What: every credential is wired as `if !config.X.IsNull() && !config.X.IsUnknown() { opts = append(opts, ...) }` with no `else`. There is no diagnostic for an Unknown value and no missing-credential error even when the spec has a global `security` requirement. Same for `endpoint`:
  ```go
  if !config.Endpoint.IsNull() && !config.Endpoint.IsUnknown() {
      opts = append(opts, client.WithBaseURL(config.Endpoint.ValueString()))
  }
  ```
  Secondary credentials are read with `ValueString()` unguarded: basic auth is guarded on `username` only (provider_auth.go:226), OAuth2 on `client_id` only, so an Unknown/null `password` or `client_secret` is sent as the empty string.
- Trigger: `provider "x" { endpoint = some_resource.out.url; bearer_token = some_resource.out.token }` during plan (values unknown). The provider silently talks to the spec's default server URL (typically production) with no credentials instead of raising the usual "unknown configuration value" error. With the credential simply omitted, the first symptom is a 401 from an arbitrary resource rather than a Configure error.
- Repro: (verification pass) `TestAuditUnknownConfig` in `<scratch2>/out-auth/internal/provider/zz_audit_test.go` builds a `tfsdk.Config` from the generated provider schema with `endpoint` and the header API key `hdrkey` set to `tftypes.UnknownValue` and calls `Configure` directly:
  ```
  zz_audit_test.go:29: diag Warning: Unsupported authentication scheme     # unrelated, see "Unverified auth leads" (a)
  zz_audit_test.go:32: unknown endpoint+key -> errors=false baseURL=https://api.example.com/v1
  ```
  No error, the client points at the spec's server URL and carries no API key interceptor.

<a id="prv-06"></a>

### PRV-06 Registry manifest is embedded in each zip instead of being published as a release asset and checksummed
- Severity: medium
- Category: bug
- Location: pkg/generator/build_files.go:550-565 (`archives.files`, `checksum`), 588-589 (`release`)
- Evidence: read-only     Confidence: likely
- What: the emitted `.goreleaser.yml` puts `terraform-registry-manifest.json` inside every archive and its comment claims this lets "terraform and the registry ... learn the provider's supported protocol versions". As I understand the Terraform Registry publishing requirements (and HashiCorp's scaffolding `.goreleaser.yml`), the Registry instead reads a release asset named `terraform-provider-<name>_<version>_manifest.json`, which must also be listed in `_SHA256SUMS` (goreleaser `checksum.extra_files` + `release.extra_files` with a `name_template`). Neither block is emitted, so the manifest never reaches the Registry and it falls back to assuming protocol 5.0 for a provider that only serves protocol 6.
- Trigger: publish any generated provider to the public Registry with the emitted config.
- Repro: not run (`goreleaser check` / a snapshot release was not executed). The Registry-side behavior is from memory of the publishing docs, not re-checked this session.
- Verification: independently confirmed by reading the emitted `<scratch2>/out-auth/.goreleaser.yml` (from build_files.go:550-589): `archives[0].files` embeds `terraform-registry-manifest.json`; `checksum:` has only `name_template` + `algorithm`; `release:` has only `draft: false`. No `extra_files` anywhere, so no `<project>_<version>_manifest.json` asset is published or checksummed. HashiCorp's `terraform-provider-scaffolding-framework` `.goreleaser.yml` uses `checksum.extra_files` and `release.extra_files` with `name_template: '{{ .ProjectName }}_{{ .Version }}_manifest.json'` for this. goreleaser is not installed here, so a snapshot release could not be run. Confidence stays likely (Registry behavior from documentation knowledge).

<a id="prv-07"></a>

### PRV-07 Trace-log header redaction ignores the spec's own apiKey header name
- Severity: medium
- Category: security
- Location: pkg/generator/logging.go:39-46 (`DefaultRedactHeaders`), 87-89 (`NewLoggingRoundTripper`); pkg/generator/provider.go:790-833 (`loggingConfigureStmts`, `RedactHeaders` at :824-832), 731-733 (attribute description "Sensitive headers are redacted.")
- Evidence: reproduced     Confidence: confirmed
- What: the redaction list is the fixed set `Authorization, Cookie, Proxy-Authorization, Set-Cookie, WWW-Authenticate, X-API-Key`. `loggingConfigureStmts` seeds `RedactHeaders` only from `ClientIR.Logging` (generator.yaml); it never adds the header name of an `apiKey` security scheme even though `apiKeyStmts` (provider_auth.go:186-206) has it in hand. Both generated providers I inspected emit `loggingConfig := client.LoggingConfig{}`. Second problem in the same code: `if len(cfg.RedactHeaders) == 0 { cfg.RedactHeaders = DefaultRedactHeaders }` replaces rather than merges, so a generator.yaml `redact_headers: [X-Foo]` would un-redact `Authorization` unless the transformer merges the defaults first (not checked).
- Trigger: spec with `securitySchemes: {k: {type: apiKey, in: header, name: X-Auth-Token}}`; practitioner sets `log_file` and `log_capture_request_headers = true`. Expected: the API key is written in clear text to the log file despite the attribute's promise.
- Repro: (verification pass) `<scratch2>/specs/auth.yaml` (apiKey header `X-Auth-Token`) generates `loggingConfig := client.LoggingConfig{}` in Configure. `TestAuditLogRedaction` (`<scratch2>/out-auth/internal/client/zz_audit_test.go`) builds the client the way Configure does with `LoggingConfig{LogFile: f, CaptureRequestHeaders: true}`:
  ```
  log: {..."type":"request","method":"GET","url":"http://user:PWSECRET@127.0.0.1:42969/v1/things/1","headers":{"Authorization":"[REDACTED]","User-Agent":"eidos-generated-client","X-Auth-Token":"HDRSECRET"}}
  contains HDRSECRET=true
  RedactHeaders=[X-Foo] -> log contains BEARERSECRET=true
  ```
  The second half is also confirmed end to end: with generator.yaml `logging: {redact_headers: [X-Foo]}` (`<scratch2>/cfg-dyn.yaml`) Configure emits `loggingConfig := client.LoggingConfig{RedactHeaders: []string{"X-Foo"}}` (no transformer merge: `pkg/generator/config_generator.go:189` / `pkg/api/handler.go:1583` copy the list as is), so the bearer `Authorization` header is logged in clear text. docs/usage.md:686-689 shows `redact_headers` with an example list but does not say it replaces the defaults.

<a id="prv-08"></a>

### PRV-08 apiKey `in: query` credentials leak through transport errors
- Severity: medium
- Category: security
- Location: pkg/generator/client.go:603-619 (`APIKeyAuth`, `case "query"`), 399-431 (`NewRequest` applies interceptors), 543-571 (`Do`)
- Evidence: reproduced     Confidence: confirmed
- What: the interceptor writes the key into `req.URL.RawQuery`. Any failure from `http.Client.Do` is a `*url.Error` whose text includes the full URL with its query (Go strips only userinfo passwords). The trace log redacts query values (`redactURL`), but the error returned to provider code does not, and that error text is what ends up in a Terraform diagnostic.
- Trigger: apiKey-in-query provider plus any transport failure (DNS, refused connection, TLS, timeout). Expected diagnostic text: `Get "https://api.example.com/pets/1?api_key=SECRET": dial tcp ...`.
- Repro: (verification pass) generated resource code does put the error text in a diagnostic: `resp.Diagnostics.AddError("Error creating ...", fmt.Sprintf("Could not send request: %s", err))` (`examples/mycloud-provider/internal/provider/resource_config.go:102-105`). `TestAuditQueryKeyInError` (`<scratch2>/out-auth/internal/client/zz_audit_test.go`) with a closed port and the same format string:
  ```
  diagnostic text: Could not send request: Get "http://127.0.0.1:43077/v1/things/1?api_key=SECRET123": dial tcp 127.0.0.1:43077: connect: connection refused
  ```
- Related lead: now confirmed and split out as its own finding ("apiKey `in: query` credential is dropped from every list request", end of findings).

<a id="prv-09"></a>

### PRV-09 Filtering out a managed resource can leave its paired list resource registered; a filter that matches nothing is silent
- Severity: medium
- Category: bug
- Location: pkg/generator/provider_filter.go:104-116 (`FilterProviderIR`), 179-198 (`matches`); pkg/generator/provider.go:543-565 (`listRegistrationBody`, :553-558); cmd/eidos/generate.go:207-216
- Evidence: reproduced     Confidence: confirmed
- What: (a) each family is filtered independently. `listRegistrationBody` only falls back to the managed-type check when `!lr.Registerable`; `Registerable` is set by the transformer before filtering, so excluding resource `foo` while keeping list resource `foo` still registers the list resource. The function's own comment says a list resource with no matching managed resource "fails the whole provider schema load (G12)". Docs/examples for the orphaned list resource are also still emitted (recorder.go:509-520 gate on `Registerable`). (b) Nothing reports an include/exclude pattern that matched no construct, or a filter that emptied a family: `include: ["typo*"]` silently generates a provider with zero resources. Only pattern syntax is validated.
- Trigger: generator.yaml `generation.resources.exclude: ["<name of a resource that has a paired list resource>"]` (e.g. one of mycloud's 7 resources).
- Repro: (verification pass) `<scratch2>/cfg-filter.yaml` = `generation: {resources: {exclude: ["thing"]}, datasources: {include: ["typo*"]}}` on `<scratch2>/specs/auth.yaml`:
  ```
  $ eidos generate --spec specs/auth.yaml --config cfg-filter.yaml --output out-filter    # exit 0, no warning about either filter
    Resources: 0   Data sources: 0
  $ ls out-filter/internal/provider     -> list_thing.go list_thing_remote_test.go provider.go ...
  provider.go: Resources() returns nil; ListResources() returns &ThingListResource{}
  ```
  `TestAuditSchemaLoad` (`<scratch2>/out-filter/internal/provider/zz_audit_test.go`, `providerserver.NewProtocol6WithError(New())()` + `GetProviderSchema`):
  ```
  diag: ListResource Type Defined without a Matching Managed Resource Type: The things_thing ListResource type name was returned, but no matching managed Resource type was defined. ...
  list schemas: 0, resource schemas: 0
  ```
  So the generated provider fails every schema load (unusable) with exit 0 at generation time. Both (a) and (b) confirmed. The `endpoint` attribute is also still emitted (it is added before filtering, `pkg/api/handler.go:874`).

<a id="prv-10"></a>

### PRV-10 OAuth2 token source: token re-fetched on every request when `expires_in` is absent/small; string `expires_in` breaks auth
- Severity: medium
- Category: bug
- Location: pkg/generator/client.go:897-902 (`tokenResponse`), 904-958 (`oauth2TokenSource.Token`; cache check :906/:917, expiry :952, status error :938-940, Basic header :928-930), 864-869 (discovery decode)
- Evidence: reproduced     Confidence: confirmed
- What: `ts.expiry = time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second)` and the cache is valid only while `time.Now().Add(30s).Before(ts.expiry)`. `expires_in` is optional in RFC 6749; when omitted (or <= 30) the cache is never valid, so every API request performs a token request, serialized under the write lock. `ExpiresIn` is `int`, so servers that return `"expires_in": "3599"` as a string make `Decode` fail and authentication never works. Also: a non-200 token response is reported as `oauth2 token request returned status %d` with the body (`error`, `error_description`) discarded; client credentials are sent only as an un-urlencoded Basic header (no `client_secret_post`); token and discovery bodies are decoded without a size limit.
- Trigger: IdP that omits `expires_in`, issues <=30s tokens, or returns it as a string.
- Repro: (verification pass) `TestAuditOAuthNoExpiresIn` (`<scratch2>/out-auth/internal/client/zz_audit_test.go`), `client.OAuth2ClientCredentials` against an `httptest` token endpoint:
  ```
  no expires_in: 5 API requests -> 5 token requests
  string expires_in -> NewRequest err: json: cannot unmarshal string into Go struct field tokenResponse.expires_in of type int
  400 token response -> NewRequest err: oauth2 token request returned status 400     # body {"error":"invalid_client","error_description":"bad secret"} discarded
  ```
  The other sub-points (Basic-only client auth without form-urlencoding, no size limit on decode) are confirmed by reading `<scratch2>/out-auth/internal/client/auth.go` `oauth2TokenSource.Token`, not run.

<a id="prv-11"></a>

### PRV-11 `tls_skip_verify` (and trace logging) do not apply to OAuth2/OIDC token and discovery requests
- Severity: medium
- Category: gap
- Location: pkg/generator/provider_auth.go:295-301, 322-330, 353-360, 386-393 (interceptors built without an HTTP client); pkg/generator/client.go:762-767 (`defaultOAuthHTTPClient`), 381-386 (`New` applies TLS/logging only to `c.httpClient`)
- Evidence: reproduced     Confidence: confirmed
- What: the token source always uses its own `&http.Client{Timeout: 30s}`. `client.WithTLSSkipVerify` only rewrites the API client's transport. With a self-signed deployment (the documented use of `tls_skip_verify`) whose token endpoint is on the same host, the token request still verifies the certificate and fails, so the attribute cannot make an OAuth2/OIDC provider work. Token traffic is likewise invisible in `log_file`.
- Trigger: OAuth2 client-credentials or OIDC scheme + `tls_skip_verify = true` against a self-signed endpoint. Expected: `x509: certificate signed by unknown authority` from the interceptor.
- Repro: (verification pass) `TestAuditOAuthTLSSkip` (`<scratch2>/out-auth/internal/client/zz_audit_test.go`), `httptest.NewTLSServer` for both API and token endpoint, client built as Configure builds it (`WithTLSSkipVerify(true)` + `OAuth2ClientCredentials`):
  ```
  tls_skip_verify + self-signed token endpoint -> Post "https://127.0.0.1:36275/token": tls: failed to verify certificate: x509: certificate signed by unknown authority
  same setting, API request without oauth -> err=<nil>
  ```


<a id="prv-12"></a>

### PRV-12 Retry tuning: `Retry-After` ignored, `retry_wait_min` below 1s has no effect, wait can exceed `retry_wait_max`, retries/timeout cannot be disabled with 0
- Severity: low
- Category: gap
- Location: pkg/generator/client.go:95-106 (`clientConfigFromIR`), 1109-1125 (`DefaultBackoff`), 1128-1146 (`DoWithRetry`)
- Evidence: reproduced (d) / read-only (a-c, e)     Confidence: confirmed
- What: (a) no code parses `Retry-After` for 429/503. (b) `base := time.Duration(1<<exp) * time.Second` then clamp; the exponential starts at a hard-coded 1s, so `RetryWaitMin` only matters when it is above 1s. (c) the returned delay is `base + rand[0, base)`, i.e. up to 2x `RetryWaitMax`. (d) `if p.ClientIR.RetryMax > 0` / `Timeout > 0`: a configured `0` falls back to 3 retries / 30s, so retries cannot be turned off. (e) `maxRetries: 3` means 4 attempts.
- Trigger: generator.yaml client retry settings of `retry_max: 0` or `retry_wait_min: 100ms`; any API that sends `Retry-After`.
- Repro: (verification pass) `<scratch2>/cfg-dyn.yaml` with `client: {retry_max: 0, retry_wait_min: 100ms}` (keys from `pkg/config/config.go` `ClientConfig`; `RetryMax int` is `omitempty`, so 0 is indistinguishable from unset):
  ```
  out-dyn/internal/client/client.go:190:   maxRetries:  3,
  out-dyn/internal/client/retry.go:41:     minWait := 100 * time.Millisecond
  ```
  and the emitted `DefaultBackoff` computes `base := time.Duration(1<<exp) * time.Second` (1 s at attempt 0) before clamping to `minWait`, so the 100 ms floor is never reached; delay is `base + rand[0, base)`. `grep -n Retry-After` over the emitted client finds nothing.
- Verification: independently confirmed by reading the emitted `<scratch2>/out-dyn/internal/client/retry.go`.

<a id="prv-13"></a>

### PRV-13 Write mode without `--force` leaves a partial, untracked tree when it hits an existing file
- Severity: low
- Category: robustness
- Location: pkg/generator/harness.go:135-163 (write loop, `O_EXCL` at :142-148); pkg/generator/recorder.go:115-117 (returns before the manifest is written)
- Evidence: reproduced     Confidence: confirmed
- What: files are written in sorted order and the overwrite refusal is discovered per file. Everything sorted before the first pre-existing file is already on disk when the run aborts, and the manifest is not written, so those files are not tracked. The doc comment (harness.go:74-77) admits the write phase is not atomic but frames it as disk-full/permission errors; the refusal path is the common one. A rerun then fails on a file eidos itself just wrote, pushing the user to `--force`.
- Trigger: `eidos generate --output .` in a repo that already has `README.md` (sorts after `.github/...`, `.goreleaser.yml`, `GNUmakefile`). Expected: those three are created, then `refusing to overwrite existing file "README.md"`.
- Repro: (verification pass; the lead reviewer reproduced the same independently)
  ```
  $ mkdir v2; echo x > v2/README.md; eidos generate --spec specs/auth.yaml --output v2
  generation failed: write generated files: refusing to overwrite existing file "README.md" (use --force to override)
  $ find v2 -type f    -> .github/workflows/release.yml .goreleaser.yml GNUmakefile README.md   (no .eidos-generated.json)
  $ eidos generate --spec specs/auth.yaml --output v2      # rerun
  generation failed: write generated files: refusing to overwrite existing file ".github/workflows/release.yml" (use --force to override)
  ```
- Duplicate of: [API-10](surface-api.md#api-10) — same root cause; kept here for its additional evidence, not counted separately.

<a id="prv-14"></a>

### PRV-14 Emitted dynamic-release workflow: hard-coded `git add` paths, unpinned goreleaser/image, mutable action tags, unescaped spec path
- Severity: low
- Category: bug
- Location: pkg/generator/build_files.go:726 (`git add -f go.mod go.sum main.go internal/ docs/ examples/ README.md .eidos-generated.json`), 756-758 (`version: latest`) vs 806-809 (`"~> v2"`), 611 (`ghcr.io/signalbreak-labs/eidos:latest`), 685 and 709 (`[[ .Image ]]`, `--spec [[ .SpecPath ]]`), 695/738/744/750/756/788/793/800/806 (`@v4`/`@v5`/`@v6` tags), 767-770 (comment)
- Evidence: reproduced     Confidence: confirmed
- What: (a) with `generation.skip_docs: true` no `docs/` directory exists and `git add -f ... docs/ ...` fails on the missing pathspec, failing the release job; `tests/` from `--generate-terraform-tests` is never added to the tag. (b) the dynamic workflow installs goreleaser `latest` while `.goreleaser.yml` is `version: 2` and the static workflow uses `~> v2`; a future major breaks only the dynamic one. (c) the regeneration image defaults to `:latest`, so a re-run of the same tag input can produce different code. (d) third-party actions that receive `GPG_PRIVATE_KEY`/`GPG_PASSPHRASE` and a `contents: write` token are referenced by mutable major tags, not SHAs. (e) `spec_path`/`image` from generator.yaml are interpolated unquoted into a shell `run:` line and YAML. (f) the release.yml header tells users to "set SignRelease to false", a Go field name; the config key is `sign_release`.
- Trigger: (a) `generation.skip_docs: true` + `--dynamic-release`.
- Repro: (verification pass) `<scratch2>/cfg-dyn.yaml` = `generation: {skip_docs: true, dynamic_release: {enabled: true, spec_path: "specs/my api.yaml; echo pwned"}}`:
  ```
  $ eidos generate --spec specs/auth.yaml --config cfg-dyn.yaml --output out-dyn      # no docs/ directory written
  regenerate-and-release.yml:70:  run: eidos generate --config generator.yaml --skip-build --output . --force --spec specs/my api.yaml; echo pwned
  regenerate-and-release.yml:87:  git add -f go.mod go.sum main.go internal/ docs/ examples/ README.md .eidos-generated.json
  regenerate-and-release.yml:46:  image: ghcr.io/signalbreak-labs/eidos:latest
  regenerate-and-release.yml:118: version: latest
  $ cd gitt (copy of out-dyn) && git init -q . && touch go.sum && git add -f go.mod go.sum main.go internal/ docs/ examples/ README.md .eidos-generated.json
  fatal: pathspec 'docs/' did not match any files     (exit 128)
  ```
  (a), (b), (c), (e) confirmed. For (e) the spec_path comes from the provider repo's own generator.yaml, so it is a robustness issue (paths with spaces break) more than an injection boundary. (d) confirmed by reading the emitted `uses:` lines (`actions/checkout@v4`, `actions/setup-go@v5`, `crazy-max/ghaction-import-gpg@v6`, `goreleaser/goreleaser-action@v6`).

<a id="prv-15"></a>

### PRV-15 GPG passphrase is passed on the gpg command line in the emitted `.goreleaser.yml`
- Severity: low
- Category: security
- Location: pkg/generator/build_files.go:566-586 (`--passphrase "{{ .Env.GPG_PASSPHRASE }}"` at :576-577)
- Evidence: read-only     Confidence: likely
- Verification: independently confirmed by reading the emitted `<scratch2>/out-auth/.goreleaser.yml` `signs[0].args`: `--batch --pinentry-mode loopback --passphrase "{{ .Env.GPG_PASSPHRASE }}" --local-user ...`. Not run (no goreleaser/gpg here).
- What: the secret is a process argument (visible in `ps`, and in goreleaser debug output of the sign command). The workflow already imports the key with `crazy-max/ghaction-import-gpg` and its `passphrase` input, which preloads gpg-agent; HashiCorp's scaffolding signs with `--batch --local-user <fingerprint>` only.
- Trigger: any signed release.
- Repro: not run.

<a id="prv-16"></a>

### PRV-16 Dry-run can succeed where write mode fails (silent dedupe, `BuildConfig.Validate` and docs cap only in write mode)
- Severity: low
- Category: bug
- Location: pkg/generator/recorder.go:89-90 (ModeRecord returns before any validation), 199-211 (`Recorder.Record`: "Duplicate paths are ignored"); pkg/generator/harness.go:101-108 (`ErrDuplicatePath`, case-insensitive), 127 (docs cap); pkg/generator/build_files.go:861 (`cfg.Validate()` only via `FilesForProviderIR`)
- Evidence: reproduced (BuildConfig.Validate part)     Confidence: confirmed
- What: record mode never renders and never calls `BuildConfig.Validate`; it silently drops a second entry for the same path. Write mode fails on duplicate paths (including paths differing only by case), on a provider name/namespace that is not `^[a-zA-Z0-9][a-zA-Z0-9-]*$`, on any render error, and on an oversize docs file. `Run`'s doc claims both modes "fail the same way" only for the schema cap.
- Trigger: any of the above conditions; e.g. a provider name containing `_` or `.`. Whether the transformer can still produce such names or colliding file names after its own duplicate-name diagnostics was not checked.
- Repro: (verification pass) `<scratch2>/cfg-name.yaml` = `provider: {name: "my_things", version: 0.1.0}`:
  ```
  $ eidos generate --spec specs/auth.yaml --config cfg-name.yaml --dry-run; echo $?
  0
  $ eidos generate --spec specs/auth.yaml --config cfg-name.yaml --output out-name
  generation failed: prepare files for write mode: invalid BuildConfig: ProviderName "my_things" must match "^[a-zA-Z0-9][a-zA-Z0-9-]*$" (no spaces, colons, or slashes); Namespace "my_things" must match ...
  ```
  Same for `my.things`. Duplicate-path / oversize-docs divergence still not run.
- Duplicate of: [ADV-02](e2e-adversarial.md#adv-02) — same root cause; kept here for its additional evidence, not counted separately.

<a id="prv-17"></a>

### PRV-17 Generated `go.mod` `go` directive depends on the Go version eidos was built with
- Severity: low
- Category: nondeterminism
- Location: pkg/generator/build_files.go:21 (`DefaultGoVersion`), 35-45 (`defaultGoVersionFromRuntime`)
- Evidence: read-only     Confidence: likely
- What: `DefaultGoVersion = maxGoVersion(runtime.Version() major.minor + ".0", "1.26.0")`. Today every build yields `go 1.26.0` only because of the floor. An eidos binary built with Go 1.27 emits `go 1.27.0` for the identical spec and config, which breaks the "identical spec + config => byte-identical output" hard rule across eidos builds and changes golden hashes on a toolchain bump.
- Trigger: build eidos with a newer Go minor and regenerate.
- Repro: not run.
- Verification: independently confirmed by reading pkg/generator/build_files.go:21 (`var DefaultGoVersion = maxGoVersion(defaultGoVersionFromRuntime()+".0", MinimumGoVersion)`) and :35-45 (`runtime.Version()` major.minor). Not run: no second Go toolchain available. Confidence: likely (by reading).

<a id="prv-18"></a>

### PRV-18 Provider version is never wired: `Metadata` omits `Version`, `provider.New` takes no version, User-Agent is a fixed string
- Severity: low
- Category: gap
- Location: pkg/generator/provider.go:156-180 (`New`, `Metadata`); pkg/generator/main.go:117 (`provider.New` passed without version); pkg/generator/version.go:18-24; pkg/generator/client.go:67 (`eidos-generated-client`)
- Evidence: read-only (also visible in `examples/mycloud-provider/internal/provider/provider.go:42-49`)     Confidence: likely
- What: goreleaser injects `main.version`, but it is only printed by `--version`. `resp.Version` is never set and the HTTP User-Agent carries neither provider name nor version, so API operators cannot identify the client build.
- Trigger: any generated provider.
- Repro: n/a.
- Verification: independently confirmed by reading pkg/generator/provider.go:155-180 (`New` takes no parameters; `Metadata` assigns only `resp.TypeName`) and the emitted `<scratch2>/out-auth/main.go` (`providerserver.Serve(context.Background(), provider.New, opts)`). Correction: the User-Agent is not strictly fixed: generator.yaml `client.user_agent` (`pkg/config/config.go` `ClientConfig.UserAgent`) sets it, but only to a static string baked in at generation time, so the release version still never reaches it.

<a id="prv-19"></a>

### PRV-19 `--protocol-version 5` path is not viable and ignores `--debug`; invalid values only log a warning
- Severity: low
- Category: bug
- Location: pkg/generator/main.go:45-52 (flag), 74-95 (`tf5server.Serve(address, providerserver.NewProtocol5(provider.New()))`), 96-103
- Evidence: reproduced     Confidence: confirmed
- What: the protocol 5 branch never passes the debug option, and generated schemas use nested attributes, which the framework cannot serve over protocol 5 as far as I know. Terraform never passes this flag, and the registry manifest advertises only `6.0` (consistent with the default path), so the branch is effectively dead code that fails if used. `--protocol-version 7` logs a warning and serves 6.
- Trigger: `terraform-provider-x --protocol-version 5` under a debugger/reattach setup.
- Repro: (verification pass) emitted `main.go` (`<scratch2>/out-auth/main.go`): `if protocolVersion == 5 { err := tf5server.Serve(address, providerserver.NewProtocol5(provider.New())) ...}`, no `tf5server.WithManagedDebug()` / reattach option. `TestAuditProto5` in a scratch copy of `examples/mycloud-provider` (`<scratch2>/mycloud/internal/provider/zz_audit_test.go`) calls `providerserver.NewProtocol5(New())().GetProviderSchema`:
  ```
  diags=1
  diag: Error converting data source schema: The schema for the data source "mycloud_list_members" couldn't be converted into a usable type. ...
  ```
  So the protocol 5 path fails at schema load for the checked-in sample provider.

<a id="prv-20"></a>

### PRV-20 Provider config schema: silent `StringAttribute{}` fallback, and blocks emitted with no model field (latent: unreachable today)
- Severity: low
- Category: maintainability
- Location: pkg/generator/provider.go:935-942 (`providerAttributeExprWithPath`), 947-1063 (`frameworkAttributeExpr` returns nil for a collection of collections), 1515-1518 (`modelFieldType` returns `types.Dynamic` for the same shape), 140-149 (model built from attributes only), 698-711 (`Blocks` emitted)
- Evidence: read-only     Confidence: likely (code confirmed; unreachable today, see Verification)
- What: when `frameworkAttributeExpr` cannot render an attribute it returns nil and the caller silently substitutes `schema.StringAttribute{}` with no Required/Optional/description, while the model field for the same attribute is `types.Dynamic`. The comment at :1503-1514 says the schema falls back to `DynamicAttribute`, which this renderer does not do. Separately, `ConfigSchema.Blocks` are rendered into the schema, but the config model struct has no fields for them, so `req.Config.Get` would fail at runtime.
- Trigger: a provider `ConfigSchema` containing a list-of-list attribute or any block. I did not check whether the transformer or generator.yaml can produce either; if not, this is latent.
- Repro: not run.
- Verification: downgraded to latent / maintainability. The provider `ConfigSchema` is assembled only in `pkg/api/handler.go`: the `endpoint` string attribute (:874-881) and the security-scheme attributes from `applySecurityConfigAttributes` (:1745-1776, fed by `transformer.MapSecuritySchemeToProviderConfig`, which emits only `stringAttr`/`sensitiveStringAttr`, `pkg/transformer/security.go:309-330`). No code path appends a block or a nested collection to the provider config schema, so neither the `StringAttribute{}` fallback nor the field-less blocks are reachable from a spec or generator.yaml today. The code/comment mismatch (comment promises `DynamicAttribute`) remains a latent trap.

<a id="prv-21"></a>

### PRV-21 Description limit and docs cap: `MarkdownDescription` not truncated, off-by-one wording, Windows path check
- Severity: low
- Category: bug
- Location: pkg/generator/size_limits.go:255-358 (`ApplyDescriptionLimit`, `traverse*` touch `Description` only), 176-181 (`estimateAttribute` counts `MarkdownDescription`), 406-408 (`isDocsMarkdownPath`); pkg/generator/provider.go:1099-1103 (renderer prefers `MarkdownDescription`); pkg/generator/harness.go:56-57 vs 127
- Evidence: read-only     Confidence: likely for (b)/(c); (a) unreachable today, see Verification
- What: (a) `limits.max_description_bytes` truncates `Description` but never `MarkdownDescription`, `DeprecationMessage`, or provider/resource-level descriptions, although the size estimate counts them and the renderers prefer `MarkdownDescription`; whether the transformer populates `MarkdownDescription` was not checked. (b) the `MaxDocsFileBytes` doc says "at or above the cap fails" but the check is `len(content) > h.MaxDocsFileBytes`; the schema check uses `>=`. (c) `isDocsMarkdownPath` tests a `docs/` prefix on a `filepath.Clean`ed path, which uses backslashes on Windows, so the docs cap never fires there.
- Trigger: (a) a spec whose attributes carry markdown descriptions plus `max_description_bytes`; (c) running eidos on Windows.
- Repro: not run.
- Verification: (a) is not reachable today: no code in `pkg/transformer`, `pkg/parser` or `pkg/config` sets `AttributeIR.MarkdownDescription` (grep finds only comments); the renderer emits the IR `Description` as the framework `MarkdownDescription`, and that field is truncated. Treat (a) as latent. (b) confirmed by reading pkg/generator/harness.go:56-57 ("at or above the cap fails") vs :127 (`len(content) > h.MaxDocsFileBytes`). (c) confirmed by reading: `safeRelPath` (harness.go:321-336) does `filepath.FromSlash` then `filepath.Clean`, producing `docs\...` on Windows, and `isDocsMarkdownPath` (size_limits.go:406-408) tests `strings.HasPrefix(clean, "docs/")`. Not run on Windows.

<a id="prv-22"></a>

### PRV-22 Trace log keeps a userinfo password from the base URL
- Severity: low
- Category: security
- Location: pkg/generator/logging.go:312-322 (`redactURL`)
- Evidence: reproduced     Confidence: confirmed
- What: `redactURL` redacts query values but renders with `u.String()`, which includes `user:password@`; `URL.Redacted()` is not used.
- Trigger: `endpoint = "https://user:secret@api.example.com"` with `log_file` set.
- Repro: (verification pass) `TestAuditLogRedaction` (`<scratch2>/out-auth/internal/client/zz_audit_test.go`), base URL `http://user:PWSECRET@127.0.0.1:<port>/v1`:
  ```
  {"type":"request","method":"GET","url":"http://user:PWSECRET@127.0.0.1:42969/v1/things/1",...}
  contains PWSECRET=true
  ```

<a id="prv-23"></a>

### PRV-23 API-key and other custom auth headers follow cross-host redirects
- Severity: low
- Category: security
- Location: pkg/generator/client.go:369-377 (`New`: default `http.Client`, no `CheckRedirect`), 603-619 (`APIKeyAuth` header case)
- Evidence: reproduced     Confidence: confirmed
- What: Go strips `Authorization`/`Cookie` on cross-domain redirects but forwards any other header, so a key sent as `X-API-Key` (or any spec-named header) is replayed to the redirect target host.
- Trigger: API (or a compromised/misconfigured endpoint) answering 30x to another host.
- Repro: (verification pass) `TestAuditRedirectHeader` (`<scratch2>/out-auth/internal/client/zz_audit_test.go`): API server on `127.0.0.1` answers 302 to a second server addressed as `localhost`; client has the `X-Auth-Token` apiKey and a bearer interceptor:
  ```
  cross-host redirect target received X-Auth-Token="HDRSECRET" Authorization=""
  ```
  See also the new Link-header finding below, which forwards all auth headers (including `Authorization`) to a server-chosen host without any redirect.

<a id="prv-24"></a>

### PRV-24 `ListAllPages` reads bodies without a cap; pagination/model helpers may be unused
- Severity: low
- Category: robustness
- Location: pkg/generator/client.go:1290-1329 (`io.ReadAll(resp.Body)` at :1300, truncation only after the full read at :1306-1308), 973-986 (`Envelope`, `ErrorResponse`, `Empty`), 1184-1198, 1055-1067 (`IsRetryable`)
- Evidence: read-only     Confidence: likely (unbounded read); dead-code part partly refuted, see Verification
- What: each page is read fully into memory and up to 1000 pages are retained; error bodies are read fully before being cut to 1 MiB, unlike `NewAPIError`, which limits the read. This is the client-side sibling of the already-recorded unbounded success decode in resource CRUD. Lead: I did not check whether generated provider code calls `ListAllPages`, `DefaultPagination`, `ExtractLinkHeader`, `Envelope`, `ErrorResponse`, `Empty`, or `IsRetryable` at all.
- Trigger: a list endpoint returning very large pages.
- Repro: not run.
- Verification: independently confirmed by reading the emitted `<scratch2>/out-auth/internal/client/pagination.go:142-180` (`io.ReadAll(resp.Body)` per page, up to `maxPages = 1000` retained). Dead-code lead partly refuted: `ListAllPages` is called by every generated list data source / list resource (24 call sites in `examples/mycloud-provider/internal/provider`, all with `next=nil`), and with generator.yaml `pagination.style: link_header` the generated code also calls `client.ExtractLinkHeader` (`pkg/generator/datasource_crud.go:771-784`). `Envelope`, `ErrorResponse`, `Empty`, `IsRetryable` and `DefaultPagination` have no caller in the mycloud sample provider (grep), so they are likely dead in generated output.

<a id="prv-25"></a>

### PRV-25 Emitted `go.mod` is not tidy: unused direct requirements, and generated code never uses `tflog`
- Severity: low
- Category: gap
- Location: pkg/generator/build_files.go:278-311 (`requirements`), 414-435 (`goModTemplate`)
- Evidence: reproduced (observed)     Confidence: confirmed
- What: all five `terraform-plugin-*` modules are always written as direct requirements. For the oauth2 reference spec, `go mod tidy` moved `terraform-plugin-log` to `// indirect` and dropped `terraform-plugin-testing` and `terraform-plugin-framework-validators`. So the first `go mod tidy` (also the goreleaser `before` hook) rewrites a generated file, and the next `--force` regeneration reverts it. It also shows HTTP tracing is file-only: nothing is logged through `tflog`, so `TF_LOG` reveals no request information.
- Trigger: any generated provider.
- Repro:
  ```
  $ eidos generate --spec test/specs/oauth2-security.yaml --output out-oauth
  $ cd out-oauth && GOFLAGS=-mod=mod go mod tidy && cat go.mod
  require (
      github.com/hashicorp/terraform-plugin-framework v1.19.0
      github.com/hashicorp/terraform-plugin-go v0.31.0
  )
  ...  github.com/hashicorp/terraform-plugin-log v0.10.0 // indirect
  ```
- Verification: re-observed on `<scratch2>/specs/auth.yaml`: `diff fresh/go.mod out-auth/go.mod` (fresh generation vs after `go mod tidy`) drops the direct `terraform-plugin-framework-validators v0.19.0` and `terraform-plugin-log v0.10.0` requirements; `grep -rn tflog` over the non-test generated code finds 0 hits.

<a id="prv-26"></a>

### PRV-26 Manifest and stale cleanup use OS-specific path separators
- Severity: low
- Category: nondeterminism
- Location: pkg/generator/recorder.go:130-138 (`planned` built from `safeRelPath`, i.e. `filepath.Clean`), 811-823
- Evidence: read-only     Confidence: likely
- What: `.eidos-generated.json` stores OS-cleaned paths, so a manifest written on Windows holds backslash paths. On another OS those entries never match `plannedSet` and resolve to non-existent files, so stale cleanup silently does nothing; the manifest content also differs by OS for identical input. The emitted workflow commits this file.
- Trigger: generate on Windows, regenerate with `--force` on Linux/macOS (or the reverse).
- Repro: not run.
- Verification: independently confirmed by reading pkg/generator/harness.go:321-336 (`safeRelPath` = `filepath.FromSlash` + `filepath.Clean`, so OS separators) feeding `planned` at recorder.go:130-138. Not run (no Windows host). Confidence: likely.

<a id="prv-27"></a>

### PRV-27 With a single global security requirement, every configured scheme is applied
- Severity: low
- Category: bug
- Location: pkg/generator/provider.go:285-298 (`WithDefaultSecurity` only when `len(DefaultRequirements) > 1`); pkg/generator/client.go:474-489 (`schemeInterceptorsFor` default branch)
- Evidence: reproduced     Confidence: confirmed
- What: when the spec has exactly one global requirement, no default selection is registered, and a request without per-operation options applies every registered interceptor. In `<scratch>/out-oauth` that means a configured `api_key` (declared but not in the global requirement) is sent on every such request, and two OAuth2 interceptors both set `Authorization` with the later one winning. If generated CRUD always passes `WithSchemes`/`WithSecurityAlternatives`, this path is never reached; not checked.
- Trigger: spec with several `securitySchemes` and one global `security` entry; practitioner configures more than one credential.
- Repro: (verification pass) Generated CRUD does not pass `WithSchemes`: `r.client.NewRequest(ctx, http.MethodPost, reqPath, bytes.NewReader(payload))` with no options in `<scratch2>/out-auth/internal/provider/resource_thing.go:89` and in every mycloud resource (grep for `WithSchemes|WithSecurity` in `examples/mycloud-provider/internal/provider` non-test files: 0 hits). The emitted `NewRequest` doc comment ("the generated CRUD bodies pass client.WithSchemes(...) for per-operation security") is therefore false. `<scratch2>/specs/auth.yaml` has `security: [{hdrkey: []}]` and an unused `qkey` query scheme; the generated Configure registers both interceptors and no `WithDefaultSecurity`. `TestAuditAllSchemesApplied` (`<scratch2>/out-auth/internal/client/zz_audit_test.go`) with those options:
  ```
  server saw X-Auth-Token="H" api_key="Q"
  ```
  i.e. a credential for a scheme the spec never requires is sent on every request.

<a id="prv-28"></a>

### PRV-28 Rotated refresh token is kept only in memory
- Severity: low
- Category: gap
- Location: pkg/generator/client.go:705-725, 953-955
- Evidence: read-only     Confidence: likely
- What: the authorization-code path refreshes a practitioner-supplied `refresh_token` and stores a rotated one only in the process. With an IdP that issues single-use refresh tokens, the next provider process (the apply phase or the next run) presents the consumed token and fails. No warning or doc note is generated for this.
- Trigger: authorization-code scheme against an IdP with refresh-token rotation.
- Repro: not run.
- Verification: independently confirmed by reading the emitted `<scratch2>/out-auth/internal/client/auth.go` `oauth2TokenSource.Token`: `if tr.RefreshToken != "" { ts.refreshToken = tr.RefreshToken }`, a field of the in-process token source; nothing persists it or surfaces it (no diagnostic, no state). Confidence: likely.

<a id="prv-29"></a>

### PRV-29 Unverified auth leads
- Severity: low
- Category: bug
- Location: pkg/generator/provider_auth.go:214-239 (`case "basic"` / `case "bearer"`), 386-393 (`OpenIDConnect(..., astgen.Nil())`); generated `<scratch>/out-oauth/internal/provider/provider.go`
- Evidence: reproduced (a) / read-only (b, c)     Confidence: confirmed (a), likely (b, c)
- What: three things I noticed and could not check. (a) HTTP auth schemes are matched case-sensitively; specs often write `scheme: Bearer`. Unless the parser/transformer lowercases it, such a scheme gets only the runtime "Unsupported authentication scheme" warning and no interceptor. (b) the OIDC interceptor always passes nil scopes; if the transformer exposes a `scopes` attribute for OIDC it is ignored. (c) the provider generated from `oauth2-security.yaml` has no `endpoint` attribute at all, although the mycloud example does, so its base URL cannot be overridden; `providerHasEndpointAttr` was not read.
- Trigger: (a) `type: http, scheme: Bearer`.
- Repro: (verification pass) (a) `<scratch2>/specs/auth.yaml` declares `bear: {type: http, scheme: Bearer}`. The generated provider exposes a sensitive `bearer_token` attribute, but Configure only emits `resp.Diagnostics.AddWarning("Unsupported authentication scheme", "Security scheme \"bear\" (type http) is declared ... but eidos has no generated interceptor for it ...")` and never reads `bearer_token`. The warning text even lists "HTTP bearer" as supported, which is misleading. RFC 7235 auth-scheme names are case-insensitive, so this is a real spec-compliance bug; for a spec whose only scheme is `Bearer` the provider sends no credentials at all. On its own (a) would rate medium.
- Verification: (b) partly refuted: the transformer exposes no `scopes` attribute for OIDC (`pkg/transformer/security.go:291-306` `mapOpenIDConnect` emits only `oidc_token_url`, `client_id`, `client_secret`), so nothing is ignored; the real gap is that an OIDC provider can never request any scope (not even `openid`), which IdPs that require a scope reject. (c) confirmed by reading `pkg/api/handler.go:870-881`: the `endpoint` attribute is added only `if len(preview.Resources) > 0`, so a provider with only data sources/actions/ephemerals/functions (as `oauth2-security.yaml` yields) cannot override the base URL. Combined with "server URL variables are never substituted" (known), such providers are pinned to the spec's first server URL.


<a id="prv-30"></a>

### PRV-30 apiKey `in: query` credential is dropped from every list request (list data sources and list resources)
- Severity: medium
- Category: bug
- Location: pkg/generator/datasource_crud.go:520-530 (list `fetch` closure: `httpReq.URL.RawQuery = p.Encode()` after `NewRequest`); pkg/generator/client.go:603-619 (`APIKeyAuth` query case, applied inside `NewRequest`). Contrast resource_crud.go:1159-1177 and ephemeral_crud.go:675-690, which start from `httpReq.URL.Query()` and so keep the key.
- Evidence: reproduced     Confidence: confirmed
- What: `NewRequest` runs the auth interceptors, which put `api_key=...` into `RawQuery`. The generated list fetch then replaces the whole query string with the operation's pagination/filter params:
  ```go
  httpReq, err := d.client.NewRequest(ctx, http.MethodGet, reqPath, nil)
  ...
  } else {
      httpReq.URL.RawQuery = p.Encode()
  }
  ```
  so the API key never reaches the server on list endpoints (page 1 and, for link-header pagination, page 2+ too since the URL is replaced wholesale). Managed-resource CRUD keeps it, so a provider whose only scheme is a query apiKey works for resources but every list data source / `terraform query` list resource gets a 401.
- Trigger: spec with `securitySchemes: {k: {type: apiKey, in: query, name: api_key}}` and any collection GET.
- Repro: provider from `<scratch2>/specs/auth.yaml` with generator.yaml `pagination: {style: link_header}` (`<scratch2>/out-link`). `TestAuditLinkHeader` (`<scratch2>/out-link/internal/provider/zz_audit_test.go`) calls the generated `ListThingsDataSource.readListRemote` with a client carrying `APIKeyAuth("QSECRET", "query", "api_key")`:
  ```
  page1 query=""
  ```
  Without pagination config (`<scratch2>/out-auth`, default output) the same `RawQuery = p.Encode()` line is emitted (`data_source_list_things.go:89`, `list_thing.go:153`); `TestAuditQueryKeyOverwritten` in `<scratch2>/out-auth/internal/client/zz_audit_test.go` mirrors it: `query seen by server after list-style RawQuery assignment: ""`.

<a id="prv-31"></a>

### PRV-31 Link-header pagination sends auth headers to whatever host the API's `Link` header names; relative `Link` URLs fail
- Severity: medium
- Category: security
- Location: pkg/generator/datasource_crud.go:515-530 (fetch closure: `parsed, perr := url.Parse(nextURL); httpReq.URL = parsed`), 771-784 (`listLinkHeaderNextBody`: `nextURL = client.ExtractLinkHeader(resp.Header.Get("Link"), "next")`); pkg/generator/client.go:1194-1198 (`ExtractLinkHeader` returns the raw target, unresolved)
- Evidence: reproduced     Confidence: confirmed
- What: the request is built with `NewRequest` (auth headers already set on the request, including `Authorization` and header API keys), then its URL is swapped for the server-supplied `next` link without checking scheme/host against the base URL and without resolving it against the request URL. Because the headers are set on the request itself (not forwarded by a redirect), Go's cross-domain `Authorization` stripping does not apply. A relative link (allowed by RFC 8288, e.g. `</v1/things?page=2>`) becomes a URL with no scheme or host and the request fails; that transport error is then retried 3 times with backoff by `DefaultRetryPolicy`.
- Trigger: generator.yaml `pagination: {style: link_header}` (globally or per `list_resource_overrides`) and a list response whose `Link: <https://other.example/...>; rel="next"` points elsewhere (misconfigured proxy, compromised or hostile API), or a relative `Link`.
- Repro: `TestAuditLinkHeader` (`<scratch2>/out-link/internal/provider/zz_audit_test.go`), API on `127.0.0.1` returns `Link: <http://localhost:<port>/collect?page=2>; rel="next"`; second run returns `Link: </v1/things?page=2>; rel="next"`:
  ```
  page2 (Link to other host) got X-Auth-Token="HDRSECRET" api_key="" path="/collect" diags=[]
  relative Link -> Error reading things_list_things: Could not read list response: Get "/v1/things?page=2": unsupported protocol scheme ""
  --- PASS: TestAuditLinkHeader (11.67s)        # ~11 s = retries of the permanent error
  ```

- Duplicate of: [BOD-12](gen-bodies.md#bod-12) — same root cause; kept here for its additional evidence, not counted separately.

## Not reviewed in this area

All 13 assigned files were read in full in the first pass: `provider.go`, `provider_auth.go`, `provider_filter.go`, `client.go`, `logging.go`, `size_limits.go`, `main.go`, `version.go`, `build_files.go`, `harness.go`, `recorder.go`, `formatter.go`, `doc.go`. No findings in `formatter.go`, `version.go`, `doc.go`.

Done in the verification pass (no longer open): runtime repros of the POST retry, manifest `../` deletion, apiKey header redaction, query-key error leak, cross-host redirect, filter/orphan list resource, OAuth2 token edge cases, `tls_skip_verify` for token requests, unknown endpoint/credentials in Configure, `skip_docs` + dynamic release, protocol 5, dry-run vs write divergence (provider name); reachability of provider `ConfigSchema` blocks / `MarkdownDescription` (unreachable); how generated CRUD uses the client (`NewRequest` without `WithSchemes`, errors formatted into diagnostics, list `RawQuery` overwrite); `providerHasEndpointAttr` / where `endpoint` is added; OIDC scope surface; `scheme: Bearer` case handling; generator.yaml keys for client retry and logging.

Still not done:
- Not runnable here: anything needing goreleaser (`goreleaser check`, snapshot release, registry manifest asset, GPG signing), a second Go toolchain (go directive drift), or Windows (docs cap and manifest path separators).
- Dry-run vs write divergence for duplicate paths (case-insensitive) and the docs-size cap: not reproduced (only the BuildConfig.Validate part was).
- Multi-scheme AND/OR resolution at runtime with `len(DefaultRequirements) > 1` (the `WithDefaultSecurity` path); env-var fallback with a generator.yaml `auth:` section; basic auth with only `username` set (password sent as `""`) not run.
- OAuth2 `client_secret_post` / urlencoded Basic credentials and token-body size limit: by reading only.
- Helpers referenced from the scope files but defined elsewhere, still not read: `securityAlternatives`/`securityAlternativesArgs`, `addWarningStmt`, `RegistryManifest`, `ProviderGitignore`, `Readme`, `ConfigFileWithBase`, `clientTestGoFile`/`loggingTestGoFile`/`authTestGoFile` (`client_tests.go`).
- `docs/usage.md` was spot-checked only for `redact_headers`; not compared against behavior for the rest of the scope.
- `make lint`/golangci-lint on a generated provider; symlink/permission write-mode cases.
- Unit tests for the scope files (`harness_test.go`, `recorder_test.go`, `client_test.go`, `logging_test.go`, `provider_auth_test.go`, `provider_filter_test.go`, `size_limits_test.go`, `build_files_test.go`, `main_test.go`, `version_test.go`, `formatter_test.go`) not reviewed for test deficiencies.

Reusable scratch artifacts:
- `<scratch>/specs/goos.yaml`, `goos2.yaml` (copied to `<scratch2>/specs/`): `_test.go` and GOOS/GOARCH repros; `<scratch2>/o-goos*` regenerated.
- `<scratch2>/specs/auth.yaml`: apiKey header `X-Auth-Token` (global requirement), apiKey query `api_key`, `http`/`Bearer`, a `/things` CRUD group with a list GET.
- `<scratch2>/out-auth/`: generated from it and tidied; `internal/client/zz_audit_test.go` (retry, query leak, redirect, scheme selection, logging redaction, OAuth2 token, TLS) and `internal/provider/zz_audit_test.go` (unknown config in Configure). Run with `GOFLAGS=-mod=mod go test -run TestAudit -v ./...`.
- `<scratch2>/out-filter/` (+ `cfg-filter.yaml`), `<scratch2>/out-link/` (+ `cfg-link.yaml`, link-header pagination test), `<scratch2>/out-dyn/` (+ `cfg-dyn.yaml`: skip_docs, dynamic release, redact_headers, retry settings), `<scratch2>/mycloud/` (copy of the sample provider with the protocol 5 test), `<scratch2>/mtest/` (manifest deletion).
