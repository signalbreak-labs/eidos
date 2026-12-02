# Audit findings — CLI, configuration, remote spec fetch, IR, diagnostics

Part of the [Eidos audit register](../AUDIT_FINDINGS.md) (summary, index and cross-cutting findings live there). Tracking only — nothing here has been fixed.

- Scope: `cmd/eidos/`, `pkg/config/`, `pkg/specsource/`, `pkg/ir/`, `pkg/diagnostics/`
- Review status: complete (first pass by one reviewer largely by reading, then every entry re-checked by a second)
- Lead check: The second reviewer reproduced 18 of the 22 entries, confirmed 4 by reading, refuted none and downgraded one. Lead independently reproduced the SSRF-guard gap with a local server: `127.0.0.1` is blocked, `0.0.0.0` and `[::]` are fetched.
- Findings: 18 (plus 4 recorded here that duplicate a finding in another area)

Paths such as `$S/...` and `$W/...` in reproductions are the reviewer's throwaway work directories, not part of the repository; the triggering spec fragment and the observed output are quoted inline.

## Reviewer's method notes

First-pass status (superseded by the verification pass described below): **incomplete — wrapped up early.** All assigned source files were read in
full, but only the write-mode / exit-code experiments were run. Everything about remote
fetching, config edge cases and IR validation is from reading the code and is marked
`read-only`. See `## Not covered` for the exact pick-up points.

- Scratch dir: `$S/work/surface-cli`
- CLI used: `$S/bin/eidos` (written `eidos` below)
- `pets.yaml` (in the scratch dir) is a minimal 3.0.3 spec: `/pets` (GET, POST) and `/pets/{id}` (GET, PUT, DELETE) over one `Pet` schema, title "Pets API".

Not repeated here because other reviewers already recorded them: stale `--version`,
map-order diagnostics, CLI dropping `SourceLocation`, the `log.Printf` import-format
warning, relative `$ref` escape / device reads, the unreachable-function list.

First-pass counts: 1 high, 10 medium, 10 low. Reproduced: 3. Read-only: 18.

**Verification pass (second reviewer, scratch dir `.../work/surface-cli-2`):** every entry was
re-checked. Now 1 high, 9 medium, 12 low (one downgrade, one new finding). Reproduced: 18
(incl. the new one); read-only but independently confirmed: 4. None refuted outright; partial
corrections are recorded in `Verification:` bullets (config validation: `provider.name` is
rejected in write mode and the `flow` typo is warned; dead IR fields: `BlockIR`/`NestingMode`
are live via the generator's timeouts block, `BearerFormat` is read; `ValidateProviderIR`
downgraded to low because colliding property names are caught by the transformer). All
local HTTP servers used for the remote-fetch repros were stopped.

---

**Verified as working (no finding)**

## Findings

<a id="cli-01"></a>

### CLI-01 `--force` stale-file cleanup deletes any path listed in `.eidos-generated.json`, including outside `--output`
- Severity: high
- Category: security
- Location: pkg/generator/recorder.go:823 (`removeStaleGeneratedFiles`), pkg/generator/recorder.go:748 (`readGenerationManifest`), pkg/generator/recorder.go:848 (`pruneEmptyDirs`); reached from cmd/eidos/generate.go:272 (`runGenerate`, `Force: flags.force`)
- Evidence: reproduced     Confidence: confirmed
- What: with `--force`, every path in the previous manifest that the current run does not produce is removed with no validation:
  ```go
  if err := os.Remove(filepath.Join(dir, filepath.FromSlash(p))); err != nil {
  ```
  `p` is read straight from the JSON file in the output directory. Planned paths go through `safeRelPath`; manifest paths do not, so `../x` resolves outside `--output`. The doc comment's guarantee ("It only ever removes files eidos itself wrote (per the manifest), so hand-written files are untouched") only holds for a trusted manifest, and the manifest is an ordinary file in what is normally a git checkout.
- Trigger: `eidos generate --force --output <dir>` where `<dir>/.eidos-generated.json` was hand-edited, mis-merged, or came with a cloned third-party provider repo. Files outside the output directory are deleted, the run exits 0, and nothing is printed about the removals. `pruneEmptyDirs` then also tries to remove their now-empty parent directories.
- Repro:
  ```
  $ mkdir -p trav/out; echo precious > trav/victim.txt; echo precious2 > victim_abs.txt
  $ cat > trav/out/.eidos-generated.json <<'EOF'
  {"mode":"full","generated":[],"by_mode":{"full":["../victim.txt","../../victim_abs.txt"]}}
  EOF
  $ eidos generate --spec pets.yaml --output trav/out --force >/dev/null; echo exit=$?
  exit=0
  $ ls trav/victim.txt victim_abs.txt
  ls: cannot access 'trav/victim.txt': No such file or directory
  ls: cannot access '.../surface-cli/victim_abs.txt': No such file or directory
  ```
- Also observed as: [PRV-04](gen-provider.md#prv-04).

<a id="cli-02"></a>

### CLI-02 Write mode writes files before it discovers it must refuse to overwrite
- Severity: medium
- Category: bug
- Location: pkg/generator/harness.go:~136-162 (`Harness.Generate` write loop, per-file `O_EXCL`); cmd/eidos/generate.go:272 (`runGenerate`)
- Evidence: reproduced     Confidence: confirmed
- What: the overwrite refusal is the per-file `O_EXCL` open inside the write loop, in lexicographic order. Nothing checks the whole plan for existing files first, so every file that sorts before the first collision is already on disk when the run fails. `.eidos-generated.json` is only written after `h.Generate` succeeds, so those files are also untracked. The render phase is all-or-nothing; the refusal is not. AGENTS.md and docs/usage.md:119-121 say only that write mode "refuses to overwrite existing files unless `--force` is supplied".
- Trigger: `--output` contains any single file the generator would emit (an existing `main.go`, `go.mod`, `README.md`). Result: exit 1 with 35 of 37 files written around the user's file. A second run without `--force` now fails on the first generated file, and the message steers the user to `--force`, which overwrites the hand-written file the first run refused to touch.
- Repro:
  ```
  $ mkdir out2; echo "// my hand-written file" > out2/main.go
  $ eidos generate --spec pets.yaml --output out2 >/dev/null; echo exit=$?
  generation failed: write generated files: refusing to overwrite existing file "main.go" (use --force to override)
  exit=1
  $ find out2 -type f | wc -l
  36                    # 35 generated files + the original main.go; no .eidos-generated.json
  $ eidos generate --spec pets.yaml --output out2 2>&1 | tail -1
  generation failed: write generated files: refusing to overwrite existing file ".github/workflows/release.yml" (use --force to override)
  ```
- Duplicate of: [API-10](surface-api.md#api-10) — same root cause; kept here for its additional evidence, not counted separately.

<a id="cli-03"></a>

### CLI-03 SSRF guard does not block the unspecified address (`0.0.0.0`, `[::]`) or CGNAT / other non-public ranges
- Severity: medium
- Category: security
- Location: pkg/specsource/specsource.go:285-287 (`isPrivateOrLocalIP`); used by pkg/specsource/fetch.go:113-118 and :123-127 (`guardHost`), and for redirect targets via fetch.go:212-218 (`checkRedirect`)
- Evidence: reproduced     Confidence: confirmed
- What: the whole policy is
  ```go
  return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()
  ```
  `ip.IsUnspecified()` is not checked. On Linux and macOS a connect to `0.0.0.0:<port>` or `[::]:<port>` reaches the local host, so these literals are a loopback bypass. Also not covered: `100.64.0.0/10` (CGNAT, used by some cloud metadata services and overlay networks), `198.18.0.0/15`, `192.0.0.0/24`, broadcast, and NAT64-embedded addresses. A literal IP passes `guardHost` at fetch.go:113-118 and is dialed directly by `dialContext` (fetch.go:188-191).
- Trigger: `eidos generate --spec http://0.0.0.0:8080/openapi.yaml --spec-allow-http --dry-run` without `EIDOS_SPEC_ALLOW_PRIVATE=1`, or a public host that redirects to such an address (redirect targets go through the same function). Expected: "blocked (SSRF guard)". Predicted: the request is sent. With the default https-only setting the practical reach is limited by TLS certificate validation, so the exposure is mainly `--spec-allow-http` on the CLI and whatever the MCP server uses for the same option. Not run: no local server was started.
- Repro: a logging Python server bound to `[::]:18081` (dual-stack, so it also answers on 127.0.0.1) serving `pets.yaml`; `EIDOS_SPEC_ALLOW_PRIVATE` and `EIDOS_SPEC_ALLOW_HTTP` unset. `--spec-allow-http` only allows the scheme and does not relax the host guard.
  ```
  $ for h in 127.0.0.1 0.0.0.0 '[::]' '[::1]' '[::ffff:127.0.0.1]' localhost 100.64.0.1 '[64:ff9b::7f00:1]'; do
      timeout 20 eidos generate --spec http://$h:18081/pets.yaml --spec-allow-http --dry-run; echo "exit=$?"; done
  127.0.0.1          -> spec URL host "127.0.0.1" is a private/local IP 127.0.0.1, which is blocked (SSRF guard) ...  exit=1
  0.0.0.0            -> full dry-run summary                                                                     exit=0
  [::]               -> full dry-run summary                                                                     exit=0
  [::1]              -> blocked (SSRF guard)                                                                     exit=1
  [::ffff:127.0.0.1] -> blocked ("private/local IP 127.0.0.1"); IPv4-mapped forms are normalized, so they are not a bypass
  localhost          -> "resolves to private/local IP 127.0.0.1, which is blocked"                               exit=1
  100.64.0.1         -> not blocked; the dial was attempted and hung until `timeout` killed it                   exit=124
  [64:ff9b::7f00:1]  -> not blocked; "dial tcp [64:ff9b::7f00:1]:18081: connect: network is unreachable"         exit=1
  server log: GET /pets.yaml Host: 0.0.0.0:18081 ; GET /pets.yaml Host: [::]:18081   (both served from the loopback listener)
  ```
  Decimal (`2130706433`), hex (`0x7f000001`), octal (`0177.0.0.1`), short (`127.1`) and `0` are **not** a bypass: `net.ParseIP` rejects them, they go to DNS, and the fetch fails with "failed to resolve spec URL host ... no such host" (exit 1). IPv4-mapped IPv6 is not a bypass either. The confirmed bypasses are the unspecified address (`0.0.0.0`, `[::]`), which reaches local services, and the CGNAT / NAT64 ranges, which pass the guard and are dialed.
- Also observed as: [API-23](surface-api.md#api-23).

<a id="cli-04"></a>

### CLI-04 OAuth2 client-credentials token request bypasses every remote-fetch safeguard
- Severity: medium
- Category: security
- Location: pkg/specsource/auth.go:67-114 (`FetchClientCredentialsToken`, client built at :82), called from auth.go:50-57 (`ApplyAuth`, `oauth2-client-credentials` case)
- Evidence: reproduced     Confidence: confirmed
- What: the spec fetch uses the pinned, guarded client, but the token request that precedes it uses a bare client:
  ```go
  client := &http.Client{Timeout: timeout}
  req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
  ```
  Consequences, all from the code as written:
  1. No scheme check: an `http://` `token_url` sends `client_secret` in clear text even when `--spec-allow-http` is not set.
  2. No host guard and the default redirect policy: a 307/308 from the token endpoint re-posts the form body, including `client_secret`, to whatever host it names, private or not.
  3. `client_id` / `client_secret` are read with `os.Getenv` and never checked for empty (auth.go:51-53), unlike bearer, basic and apiKey, which fail loud on an unset variable. An unset or misspelled `--spec-client-secret-env` sends an empty secret.
  `token_url` comes from `--spec-token-url` or `spec.auth.token_url` in generator.yaml, so the operator controls it; the risk is a config copied from elsewhere and the silent clear-text case.
- Trigger: `spec.auth: {scheme: oauth2-client-credentials, token_url: http://idp.internal/token, ...}` with an `https://` spec URL.
- Repro: two logging Python servers on `[::]:18081` and `[::]:18082`; `/tokredir` on 18081 answers `307 Location: http://localhost:18082/token`. No `--spec-allow-http`, no `EIDOS_SPEC_ALLOW_*`. The spec URL is `https://0.0.0.0:18081/...` (it passes the host guard, see the finding above; the TLS handshake then fails, but `ApplyAuth` runs the token request first).
  ```
  $ CID=myid CSEC=s3cret eidos generate --spec https://0.0.0.0:18081/pets.yaml --dry-run \
      --spec-auth-scheme oauth2-client-credentials --spec-token-url http://127.0.0.1:18081/tokredir \
      --spec-client-id-env CID --spec-client-secret-env CSEC; echo exit=$?
  failed to fetch spec URL: Get "https://0.0.0.0:18081/pets.yaml": tls: first record does not look like a TLS handshake ...
  exit=1
  $ eidos generate --spec https://0.0.0.0:18081/pets.yaml --dry-run --spec-auth-scheme oauth2-client-credentials \
      --spec-token-url http://127.0.0.1:18082/token --spec-client-id-env NOPE1 --spec-client-secret-env NOPE2; echo exit=$?
  (same TLS error) exit=1
  server log:
  18081 POST /tokredir client_id=myid&client_secret=s3cret&grant_type=client_credentials   <- plain http, loopback literal
  18082 POST /token    client_id=myid&client_secret=s3cret&grant_type=client_credentials   <- 307 re-posted the secret to another host
  18082 POST /token    client_id=&client_secret=&grant_type=client_credentials             <- unset env vars sent as empty strings
  ```
  All three points confirmed: the token request ignores the https-only rule, the SSRF guard (127.0.0.1 and `localhost` both reached) and the redirect policy, and it never checks for empty credentials.

<a id="cli-05"></a>

### CLI-05 `apiKey` spec credential is forwarded to other hosts on redirect
- Severity: medium
- Category: security
- Location: pkg/specsource/auth.go:40-49 (`ApplyAuth`, `req.Header.Set(header, key)`), pkg/specsource/fetch.go:53-55 and :212-218 (`CheckRedirect` / `checkRedirect`)
- Evidence: reproduced (apiKey forwarding; bearer stripping); read-only (https→http downgrade, needs TLS)     Confidence: confirmed
- What: `net/http` strips only `Authorization`, `WWW-Authenticate`, `Cookie` and `Cookie2` when a redirect leaves the original domain. A custom header such as `X-API-Key` is copied onto every redirected request. `checkRedirect` validates the target's scheme and host but never removes the credential header, so the key set for the spec host is sent to the redirect target. Bearer and basic use `Authorization` and are stripped by the standard library on a cross-domain hop.
  Related, same code: with `--spec-allow-http`, a same-host `https → http` redirect is accepted (fetch.go:213-216) and keeps `Authorization`, so bearer/basic credentials are downgraded to clear text with no warning. Credentials over a plain `http://` spec URL are also accepted silently.
- Trigger: `--spec https://vendor.example/openapi.json --spec-auth-scheme apiKey --spec-header-name X-API-Key --spec-key-env K` where the vendor URL 302s to a CDN or object-store host. The key reaches that host. docs/usage.md:1418-1437 describes the redirect re-check but says nothing about credentials following the redirect.
- Repro: server A on `[::]:18081` answers `/redir` with `302 Location: http://[::]:18082/pets.yaml`; server B on `[::]:18082` serves the spec. Both hosts pass the guard (unspecified-address bypass above), standing in for "vendor host → CDN host".
  ```
  $ K=secretkey eidos generate --spec http://0.0.0.0:18081/redir --spec-allow-http --dry-run \
      --spec-auth-scheme apiKey --spec-header-name X-API-Key --spec-key-env K >/dev/null; echo exit=$?
  exit=0
  $ T=bearertok eidos generate --spec http://0.0.0.0:18081/redir --spec-allow-http --dry-run \
      --spec-auth-scheme bearer --spec-token-env T >/dev/null; echo exit=$?
  exit=0
  server log:
  18081 /redir     Host=0.0.0.0:18081  X-API-Key=secretkey  Authorization=None
  18082 /pets.yaml Host=[::]:18082     X-API-Key=secretkey  Authorization=None   <- key forwarded cross-host
  18081 /redir     Host=0.0.0.0:18081  X-API-Key=None       Authorization=Bearer bearertok
  18082 /pets.yaml Host=[::]:18082     X-API-Key=None       Authorization=None   <- stdlib strips Authorization
  ```
  The https→http same-host downgrade sub-point was not run (no TLS server); it follows from `checkRedirect` accepting `http` whenever `AllowHTTP` is set and from net/http keeping `Authorization` on a same-host hop.

<a id="cli-06"></a>

### CLI-06 Remote spec fetch breaks behind a proxy named by hostname, and the DNS pin is meaningless behind any proxy
- Severity: medium
- Category: robustness
- Location: pkg/specsource/fetch.go:44-56 (`Proxy: http.ProxyFromEnvironment` together with `DialContext: pin.dialContext`), fetch.go:183-207 (`dialContext`), fetch.go:119-122 (`guardHost` local DNS lookup)
- Evidence: reproduced     Confidence: confirmed
- What: the transport honors `HTTPS_PROXY` / `HTTP_PROXY`, but every dial goes through the pinner, which refuses any hostname it did not validate:
  ```go
  if !ok {
      return nil, fmt.Errorf("refusing to dial unvalidated spec host %q (SSRF guard)", host)
  }
  ```
  With a proxy the transport dials the proxy, not the spec host. Only the spec host (and redirect hosts) are ever recorded, so a proxy given by name is refused. A proxy given as an IP literal is dialed (the literal-IP branch at fetch.go:188-191), but then the proxy resolves the spec hostname itself, so the "dial exactly the validated IPs" guarantee (N-55) no longer applies, and `guardHost` still needs local DNS for the spec host, which proxy-only networks often lack.
- Trigger: `HTTPS_PROXY=http://proxy.corp.example:3128 eidos generate --spec https://vendor.example/openapi.json --dry-run`. Predicted: `failed to fetch spec URL: ... refusing to dial unvalidated spec host "proxy.corp.example" (SSRF guard)`.
- Repro: local servers on `[::]:18081` (spec) and `[::]:18082` (acts as a forward proxy: it serves the spec for any request line).
  ```
  $ HTTP_PROXY=http://localhost:18082 eidos generate --spec http://0.0.0.0:18081/pets.yaml --spec-allow-http --dry-run; echo exit=$?
  failed to fetch spec URL: Get "http://0.0.0.0:18081/pets.yaml": proxyconnect tcp: refusing to dial unvalidated spec host "localhost" (SSRF guard) ...
  exit=1
  $ HTTP_PROXY=http://127.0.0.1:18082 eidos generate --spec http://0.0.0.0:18081/pets.yaml --spec-allow-http --dry-run >/dev/null; echo exit=$?
  exit=0
  server log: 18082 GET http://0.0.0.0:18081/pets.yaml   <- request went through the IP-literal proxy, which resolves the target itself
  ```

<a id="cli-07"></a>

### CLI-07 `ValidateProviderIR` checks flag copies nobody sets and misses the attribute-level invariants the generator relies on
- Severity: low (downgraded from medium on verification: the one realistic trigger, colliding property names, is already caught upstream; see Verification)
- Category: gap
- Location: pkg/ir/validate.go:21-58 (`ValidateProviderIR`), :62-71 (`validateObjectSchema`), pkg/ir/types.go:85-103 (`SchemaIR.Validate`), pkg/ir/schema.go:109-115 (N-49 comment); only caller pkg/api/handler.go:943
- Evidence: reproduced     Confidence: confirmed
- What: the validator walks `obj.Attributes[i].Schema` and calls `SchemaIR.Validate`, whose only flag check is `s.Required && s.Optional` on the `SchemaIR`. The `SchemaIR` doc comment states that for a schema embedded in an attribute "the AttributeIR is the single source of truth for those flags … producers and consumers never read the flag copies on an embedded SchemaIR". So the one flag check runs against fields that are always false, and `AttributeIR.Required`/`Optional`/`Computed` are never validated. Not checked anywhere in `pkg/ir`:
  - `AttributeIR` Required+Optional, Required+Computed, or none of the three set;
  - empty or duplicate attribute names within one object (two properties that snake-case to the same name), empty or duplicate block names;
  - empty construct `Name`/`TypeName`;
  - `BlockIR.NestingMode` being one of the three constants (the generator returns a render error for anything else, pkg/generator/provider.go:588-592, 646-650, 1070-1078);
  - `HasRenew`/`HasClose` agreeing with `RenewMapping`/`CloseMapping` (documented as unenforced, pkg/ir/ephemeral.go:12-22);
  - Type set together with Attributes/Blocks (the method comment says so itself).
  Duplicate construct names are handled separately in pkg/api/duplicates.go. The validator is reached on every entry point that goes through `buildIRPreview`, but it runs before `generator.FilterProviderIR` and `ApplyDescriptionLimit` (cmd/eidos/generate.go:215, 225), and `generator.Run` does not re-validate.
- Trigger: any transformer or override bug that yields an attribute with contradictory flags or a duplicate name passes validation and surfaces later as a generated provider that does not compile or fails schema validation at `terraform init`. Whether a real spec can produce such an IR today was not tested.
- Repro: throwaway test in a scratch copy of the repo (`work/surface-cli-2/repo/pkg/ir/zz_audit_test.go`): a resource with empty `Name`, attribute `a` with Required+Optional+Computed all true, a second attribute also named `a`, an attribute with empty name, and a block with `NestingMode: "bogus"`.
  ```
  $ go test -run TestAuditValidateGaps -v ./pkg/ir
      zz_audit_test.go:15: errors returned: 0 []
  --- PASS: TestAuditValidateGaps (0.00s)
  ```
- Verification: the validator gap is real, but the main spec-driven trigger is handled elsewhere. A Pet schema with sibling properties `fooBar` (string) and `foo_bar` (integer) gives `warning: duplicate attribute after name normalization: properties "fooBar" and "foo_bar" both normalize to "foo_bar"; dropping "foo_bar"` and exit 0, so the transformer de-duplicates with a fail-loud warning. What remains is a defense-in-depth gap against transformer/override bugs, hence low.

<a id="cli-08"></a>

### CLI-08 Entry spec and config files are read fully into memory before (or without) the size cap
- Severity: medium
- Category: robustness
- Location: pkg/specsource/specsource.go:236-245 (`readSpecFile`), :249-255 (`readConfigFile`), cmd/eidos/generate.go:436-450 (`loadGeneratorConfig`)
- Evidence: reproduced     Confidence: confirmed
- What: the cap is applied after the read:
  ```go
  data, err := os.ReadFile(filepath.Clean(path))
  ...
  if int64(len(data)) > maxBytes {
  ```
  while the comment above it says the cap makes an oversized file fail "instead of allocating unbounded memory". `os.ReadFile` on a device or FIFO never returns or grows until the process dies; a multi-GB regular file is fully allocated before the error. `readConfigFile` and `loadGeneratorConfig` have no cap at all. The remote path does this correctly with `io.LimitReader` (fetch.go:76). This is the entry-file loader; it is separate from the relative-`$ref` device read another reviewer recorded in the parser.
- Trigger: `eidos generate --spec /dev/zero --dry-run`, or the same reference passed to an MCP tool, where the path comes from a model's tool call rather than an operator.
- Repro (memory capped with `ulimit -v 1500000` so the box survives):
  ```
  $ (ulimit -v 1500000; eidos generate --spec /dev/zero --dry-run); echo exit=$?
  runtime: out of memory: cannot allocate 79691776-byte block (158826496 in use)
  fatal error: out of memory
  exit=2
  $ (ulimit -v 1500000; eidos generate --spec pets.yaml --config /dev/zero --dry-run); echo exit=$?
  fatal error: out of memory
  exit=2
  $ truncate -s 200M big.yaml; /usr/bin/time -v eidos generate --spec big.yaml --dry-run
  spec file "big.yaml" exceeds the 10485760-byte maximum; ...
  Maximum resident set size (kbytes): 216892          <- whole 200 MB read before the cap is checked
  ```
  For comparison the remote path is fine: a server streaming ~125 MB to `--spec http://0.0.0.0:18081/big` got "spec URL response exceeds the 10485760-byte maximum" with a 36 MB peak RSS.
- Also observed as: [API-18](surface-api.md#api-18).

<a id="cli-09"></a>

### CLI-09 Starter configs record an absolute local spec path, which the dynamic-release workflow then inherits; the checked-in sample has a developer path
- Severity: medium
- Category: bug
- Location: cmd/eidos/generate_config.go:60-65 and :109-112 (`specDisplay` → `cfg.Spec.Path`), cmd/eidos/generate.go:404-421 (`resolveGenerateSpec`), cmd/eidos/generate.go:342-344 (`collectOptionsFor` fallback), generator.yaml:231
- Evidence: reproduced     Confidence: confirmed
- What: `generate-config` resolves a local `--spec` to an absolute path and writes it as `spec.path`. Three effects:
  1. The repo's own sample has `spec.path: test/specs/mycloud.yaml` (generator.yaml:231), so `eidos generate --config generator.yaml` without `--spec` works only on that one machine, and the file publishes a local username and directory layout.
  2. Every user who commits a starter config gets the same non-portable result.
  3. When dynamic release is on and `generation.dynamic_release.spec_path` is unset, the code falls back to it:
     ```go
     if opts.IncludeDynamicRelease && strings.TrimSpace(opts.DynamicReleaseSpecPath) == "" && cfg != nil {
         opts.DynamicReleaseSpecPath = cfg.Spec.Path
     }
     ```
     docs/usage.md (DynamicReleaseConfig table) defines `spec_path` as "relative to the provider repo root". A starter config fed straight back with `--dynamic-release` would template a laptop path into `.github/workflows/regenerate-and-release.yml`, which then fails in CI.
- Trigger: `eidos generate-config --spec ./api.yaml --output generator.yaml`, then `eidos generate --config generator.yaml --output out --dynamic-release`. Inspect `out/.github/workflows/regenerate-and-release.yml` for the absolute path.
- Repro (W = this reviewer's scratch dir):
  ```
  $ grep -n "path:" generator.yaml          # repo root sample
  231:    path: test/specs/mycloud.yaml
  $ cd $W; eidos generate-config --spec ./pets.yaml --output gen.yaml; echo exit=$?
  Wrote starter generator config to $W/gen.yaml
  exit=0
  $ grep -A1 "^spec:" gen.yaml
  spec:
      path: $W/pets.yaml                     <- relative ./pets.yaml written as absolute
  $ eidos generate --config gen.yaml --output dyn --dynamic-release >/dev/null; echo exit=$?
  exit=0
  $ grep -n "\-\-spec" dyn/.github/workflows/regenerate-and-release.yml
  70:        run: eidos generate --config generator.yaml --skip-build --output . --force --spec $W/pets.yaml
  ```
  The CI workflow hard-codes the local absolute path of the machine that generated it.

<a id="cli-10"></a>

### CLI-10 `generator.yaml` validation is shallow for values the pipeline later assumes are valid
- Severity: medium
- Category: gap
- Location: pkg/config/config.go:914-1127 (`Validate`), :598-629 (`ValidateAuth`), :1251-1254 (`validateStateUpgrades` early return)
- Evidence: reproduced (client, provider.name, flow, schema_version, limits)     Confidence: confirmed (with corrections, see Verification)
- What: `Validate` was read in full. Decoding is strict (`KnownFields(true)`, multi-document rejection, empty-file message), which is good. The value checks stop early:
  - `provider.name`: only non-empty (config.go:921). No character or identifier check although it becomes the module/binary name `terraform-provider-<name>`, the resource type prefix, the env-var prefix and file content. Spaces, slashes, upper case, leading digits and `..` all load. A hyphenated name is produced even without a config: the spec title "Pets API" yields provider `pets-api` and type `pets-api_pet` (seen in the dry-run output: "terraform query exposes it as pets-api_pet").
  - `provider.version`: only non-empty (config.go:924); not checked as semver.
  - `client.*` (config.go:564-571): `retry_max` may be negative, `timeout` / `retry_wait_min` / `retry_wait_max` may be zero or negative, and min may exceed max. Resource timeouts, by contrast, must be positive (`validateTimeoutConfig`, config.go:1144).
  - `logging.max_body_bytes` may be negative.
  - `limits.*`: no check that `warn_schema_size_bytes` is below `max_schema_size_bytes`; any negative value disables a check (pkg/config/limits.go:8-9), including the hard schema cap.
  - `auth[].flow`: any string is accepted; the `client_id_env` / `client_secret_env` requirement fires only for the exact strings `client_credentials` and `authorization_code` (config.go:619), so a typo such as `clientCredentials` loads cleanly with no client credentials. `auth[].scheme` is case-sensitive while the spec-fetch scheme is lower-cased before matching (pkg/specsource/auth.go:23).
  - `spec.auth.scheme` and its required companions are not checked at load time, only when a remote fetch actually happens.
  - `schema_version` may be negative when `state_upgrades` is empty (the function returns before any check).
  - Enum-like type strings (`result_fields[].type`, `function_overrides[].return_type` and `arguments[].type`, `list_resource_overrides[].config_schema[].type`) and the `"METHOD /path"` strings (`open_mapping`, `close_mapping`, `renew_mapping`, `modify_plan_operation`, `validate_config_operation`) are not validated in `pkg/config`.
  - `naming.resource_prefix` / `datasource_prefix` / `resource_suffix`, `servers[].url`, `auth[].env_var`, `client.base_url_template` are unchecked strings.
- Trigger: each bullet is a config that loads cleanly; see Repro for what happens next.
- Repro (all with `--spec pets.yaml`; `oauth.yaml` is pets.yaml plus a global oauth2 `clientCredentials` scheme `oa`):
  ```
  # client: {retry_max: -5, timeout: -10s, retry_wait_min: 60s, retry_wait_max: 1s}
  $ eidos generate --spec pets.yaml --config cfg/badclient.yaml --output o_cl; echo exit=$?
  exit=0      (no warning)
  o_cl/internal/client/client.go:187  httpClient: &http.Client{Timeout: 30 * time.Second},   <- -10s silently replaced by default
  o_cl/internal/client/client.go:190  maxRetries:  3,                                         <- -5 silently replaced by default
  o_cl/internal/client/retry.go:41    minWait := 1 * time.Minute
  o_cl/internal/client/retry.go:42    maxWait := 1 * time.Second                               <- min > max emitted; every backoff becomes >= 60s
  # client: {retry_max: 0}  -> client.go:190 maxRetries: 3   (0 cannot disable retries; generator.client.go:98 uses `> 0`)

  # provider.name: "my provider/../x"
  $ eidos generate --spec pets.yaml --config cfg/badname.yaml --dry-run; echo exit=$?
  exit=0
  $ eidos generate --spec pets.yaml --config cfg/badname.yaml --output o_name; echo exit=$?
  generation failed: prepare files for write mode: invalid BuildConfig: ProviderName "my provider/../x" must match "^[a-zA-Z0-9][a-zA-Z0-9-]*$" ...
  exit=1
  # provider.version: "banana" -> dry-run exit=0, no warning

  # auth[0]: {scheme: oauth2, flow: clientCredentials, token_url: ...}   (typo of client_credentials)
  $ eidos generate --spec oauth.yaml --config cfg/flowtypo.yaml --dry-run; echo exit=$?
  warning: auth override names an undeclared OAuth2 flow: generator.yaml `auth:` entry selects flow "clientCredentials" for scheme "oa", which the spec does not declare; the generated provider falls back to its default flow priority.
  exit=0
  # same with flow: client_credentials -> exit=1 "requires client_id_env ... requires client_secret_env"

  # resource_overrides[0]: {operation: createPet, resource_name: pet, schema_version: -3}
  $ eidos generate --spec pets.yaml --config cfg/badsv.yaml --output o_sv; echo exit=$?
  exit=0      (no warning; generator only emits a version when > 0, pkg/generator/resource.go:845)
  # limits: {max_schema_size_bytes: -1, warn_schema_size_bytes: 999999999} -> dry-run exit=0, no warning
  ```
- Verification: corrections to the bullets above. (1) `provider.name` is not completely unchecked: write mode rejects it via BuildConfig validation (regex `^[a-zA-Z0-9][a-zA-Z0-9-]*$`), so the real defect is that `pkg/config` and `--dry-run` accept it (another dry-run-passes/write-fails case) and that upper case and hyphens are allowed by that regex. (2) The `flow` typo is not silent: the transformer warns. It does load cleanly and skips the client-id/secret requirement, but the user is told. (3) Unknown keys and wrong scalar types fail at load with a line number (`line 4: field bogus_key not found in type config.Config`; `line 5: cannot unmarshal !!str \`lots\` into int`, exit 1). The confirmed high-value defect is `client.*`: invalid values are silently replaced by defaults, `retry_max: 0` cannot turn retries off, and min > max is emitted verbatim.

<a id="cli-11"></a>

### CLI-11 Config keys that are parsed, documented as functional, and appear to have no consumer
- Severity: medium
- Category: gap
- Location: pkg/config/config.go:494 (`EphemeralOverride.ResultFields`), :191-205 (`ProviderConfig` `DisplayName`, `Author`, `ContactEmail`, `License`, `Repository`); docs/usage.md `ephemeral_resource_overrides` table and `provider` table (usage.md:404-416)
- Evidence: reproduced     Confidence: confirmed (for `result_fields`, `display_name`, `author`, `contact_email`, `license`); refuted for `repository`
- What: a scan of every non-test `.go` file under `pkg/` and `cmd/`, excluding `pkg/config/` and `pkg/generator/config_generator.go` (which only re-emits keys), found zero `.Field` accesses for:
  - `ResultFields` — `ephemeral_resource_overrides[].result_fields`, documented as "Output fields exposed by the ephemeral resource" with a `type` and `sensitive` example. If the scan is right, a user-declared result field, including its `sensitive: true`, is dropped without a diagnostic, which is a fail-loud violation.
  - `DisplayName`, `Author`, `ContactEmail` — zero accesses; `License` — one; `Repository` — only through `ProviderConfig.RegistryNamespace()`. The docs table lists them as ordinary fields with no "no effect" note, unlike `protocol_version`, `spec.format`, `generation.*.package(s)` and `generate_terraform_tests`, which the docs do flag.
  The scan is a regex over field accesses, not a reading of each consumer, so confirm before filing: `grep -rn "ResultFields" pkg cmd --include=*.go | grep -v _test`.
- Trigger: add `result_fields` to an ephemeral override and compare the generated result schema with and without it.
- Repro: `eph.yaml` = pets.yaml plus `POST /session/token` (operationId `issueToken`, 200 response `{token: string}`). `cfg/eph1.yaml` has `ephemeral_resource_overrides: [{operation: issueToken, name: session_token, open_mapping: "POST /session/token"}]`; `cfg/eph2.yaml` is the same plus `result_fields: [{name: secret_value, type: string, sensitive: true}]`.
  ```
  $ eidos generate --spec eph.yaml --config cfg/eph1.yaml --output e1 2>e1.err; echo exit=$?
  exit=0
  $ eidos generate --spec eph.yaml --config cfg/eph2.yaml --output e2 2>e2.err; echo exit=$?
  exit=0
  $ diff -r e1 e2 && echo IDENTICAL; diff e1.err e2.err && echo SAME-DIAGS
  IDENTICAL
  SAME-DIAGS
  $ ls e2/internal/provider/ephemeral_session_token.go     # the override did apply
  $ grep -rl secret_value e2                               # nothing, not even the emitted generator.yaml
  ```
  Provider metadata (`display_name: ZZDISPLAY, author: ZZAUTHOR, contact_email: zzmail@…, license: ZZLICENSE, repository: https://github.com/zzorg/…`), then `grep -rl` over the output: `ZZDISPLAY` appears nowhere (not even in the emitted `generator.yaml`, where `config_generator.go:42` overwrites it with the IR's `FullName`); `ZZAUTHOR`, `zzmail`, `ZZLICENSE` appear only in the re-emitted `generator.yaml`; `zzorg` appears in `main.go`, `go.mod`, `README.md` and provider code.
- Verification: `grep -rn ResultFields pkg cmd --include=*.go | grep -v _test` finds only `pkg/generator/config_generator.go:376` (a writer when emitting a config from IR) and `config.go`; neither `pkg/transformer/override.go:1609` (`applyEphemeralOverrides`: name, description) nor `pkg/api/handler.go:1341` / `:1821` (open/renew/close mappings) reads it. `repository` is consumed (via `RegistryNamespace()`, cmd/eidos/generate.go:354) and should be dropped from this finding.
- Also observed as: [DCS-36](docs.md#dcs-36).

<a id="cli-12"></a>

### CLI-12 Half-implemented and dead IR fields
- Severity: low
- Category: maintainability
- Location: pkg/ir/resource.go:37 and the `Tags` field on every construct IR; pkg/ir/resource.go:146 (`CRUDMappingIR.Import`); pkg/ir/schema.go:166 (`OriginalRef`), :155-156 (`MinProperties`/`MaxProperties`), :97 (`BlockIR.NestingMode`); pkg/ir/provider.go:18 (`SourceSpec`); pkg/ir/function.go:24 (`Variadic`); pkg/ir/resource.go:35 (`SensitiveAttrs`)
- Evidence: read-only (static scan plus targeted grep) + one generation run     Confidence: likely (corrected; see Verification)
- What: usage of each exported IR field was counted in the producers (`pkg/api`, `pkg/transformer`, `pkg/mcp`, `cmd`) and the consumer (`pkg/generator`):
  - Never set and never read: `Tags` (all six construct types), `CRUDMappingIR.Import`, `SchemaIR.OriginalRef`, `ProviderIR.SourceSpec`.
  - Read by the generator, never set by any producer: `FunctionIR.Variadic` (pkg/generator/function.go:221, docs_advanced.go:491, 506), `ResourceIR.SensitiveAttrs` (pkg/generator/config_generator.go:231), `MarkdownDescription` on attributes/actions/functions (pkg/generator/list.go:710), and `BlockIR.NestingMode`. No producer constructs an `ir.BlockIR` at all (`grep "ir\.BlockIR{" pkg/transformer pkg/api` is empty; blocks are only copied through), so the generator's block emission and nesting-mode error paths look unreachable from a spec.
  - Set by producers, never read by the generator: `SchemaIR.MinProperties` / `MaxProperties` (pkg/transformer/keywords_advanced.go:442-443), so `minProperties`/`maxProperties` reach the IR and then produce no validator; whether a diagnostic is emitted for them was not checked. Also `OAuthFlowIR.Scopes` (used only to word a description in pkg/transformer/security.go:254-273), `OAuthFlowIR.RefreshURL`, `OAuthFlowIR.AuthorizationURL`, `SecuritySchemeIR.BearerFormat`, `OperationMappingIR.ResponseSchema`.
  - Already acknowledged in code, listed for completeness: `Validators []ValidatorIR` (pkg/transformer/doc.go:57-62 calls it dead metadata), `ResponseETag` (commented as informational), `CollectionPath` (commented as metadata only).
- Trigger: not applicable; these mark features that exist on one side of the IR only.
- Verification: re-grepped each field in non-test code outside `pkg/ir/`.
  - Confirmed never set and never read: `CRUDMappingIR.Import` (no `.Import` access anywhere; the `Import:` hits at generator/resource.go:678 and config_generator.go:238 are other types), `SchemaIR.OriginalRef` (zero hits), IR `Tags` (only parser-level `Tags` are touched). `ProviderIR.SourceSpec`: never set; note `SourceSpecVersion` is a different field and is set (api/handler.go:769) and read (generator/formatter.go:183).
  - Confirmed read but never set: `ResourceIR.SensitiveAttrs` (only reader config_generator.go:231; handler.go:1524-1538 sets the different `UnmarkableSensitiveAttrs`), `FunctionIR.Variadic`.
  - **Wrong:** "no producer constructs an `ir.BlockIR` … block emission and nesting-mode error paths look unreachable". The generator itself builds the `timeouts` block (`ir.BlockIR{Name: "timeouts", NestingMode: ir.NestingSingle, …}`, pkg/generator/resource.go:959), so block emission and `NestingMode` are live; only spec-derived blocks do not exist.
  - **Partly wrong:** `SecuritySchemeIR.BearerFormat` is read (transformer/security.go:191, the token attribute description), so it is not dead, just not consumed by the generator.
  - `MinProperties`/`MaxProperties`: worse than stated. `applyObjectKeywords` (transformer/keywords_advanced.go:441) would emit `mapvalidator.Size*` validators or an Info diagnostic, but its only entry point `ApplyAdvancedKeywords` is called solely from `normalizer_polymorphism.go:154` (the function's own comment says it is "retained only for test coverage"). A Pet schema with `labels: {type: object, minProperties: 1, maxProperties: 5, additionalProperties: {type: string}}` and `meta: {type: object, minProperties: 1, properties: {a: string}}` generates `"labels": schema.MapAttribute{Optional: true, Computed: true, ElementType: types.StringType}` with no validator and **no diagnostic at all** (`eidos generate --spec minprops.yaml --dry-run 2>&1 | grep -ci minProperties` → 0). PROJECT_DESIGN.md:359 documents "Carried in the IR; no validator emitted", so the gap is documented, but the drop is silent, contrary to the fail-loud rule and to the code comment at keywords_advanced.go:437-439.

<a id="cli-13"></a>

### CLI-13 `limits`, `sign_release` and `provider.namespace` are implemented but absent from the generator.yaml reference
- Severity: low
- Category: docs
- Location: docs/usage.md:366-390 (top-level field list), :404-416 (`provider` table); pkg/config/limits.go:15-38, pkg/config/config.go:73, :203
- Evidence: read-only (`grep -n "limits\|sign_release\|namespace" docs/usage.md` matches nothing)     Confidence: confirmed
- What: the four `limits.*` keys (including the fact that a negative value turns a check off), the default-on `sign_release` (which requires `GPG_PRIVATE_KEY` / `GPG_PASSPHRASE` secrets) and `provider.namespace` are never mentioned in docs/usage.md. `go_module` and `max_recursion_depth` have their own sections but are missing from the "Top-level fields" list, which reads as exhaustive.
- Trigger: a user whose generated release workflow fails for missing GPG secrets, or whose docs file exceeds the Registry cap, has no documented key to look up.
- Verification: `grep -n "limits\|sign_release\|namespace" docs/usage.md` re-run: no output. Confirmed.
- Duplicate of: [DCS-07](docs.md#dcs-07) — same root cause; kept here for its additional evidence, not counted separately.

<a id="cli-14"></a>

### CLI-14 The http-scheme error tells CLI users to set an environment variable the CLI does not read
- Severity: low
- Category: docs
- Location: pkg/specsource/fetch.go:34 (error text), cmd/eidos/remote_spec.go:53-60 (`remoteSpecOptions.shared`)
- Evidence: reproduced     Confidence: confirmed
- What: the error says "set EIDOS_SPEC_ALLOW_HTTP=1 to permit http", and ends with "pass a local path or inline content". The CLI builds `AllowHTTP` only from `--spec-allow-http` (`AllowHTTP: o.allowHTTP`); the only environment variable it reads is `EIDOS_SPEC_ALLOW_PRIVATE`. "Inline content" is likewise an MCP notion. The shared message was written for the MCP server.
- Trigger: `eidos generate --spec http://host/openapi.yaml --dry-run`, follow the hint, get the same error.
- Repro:
  ```
  $ EIDOS_SPEC_ALLOW_HTTP=1 eidos generate --spec http://0.0.0.0:18081/pets.yaml --dry-run; echo exit=$?
  spec URL scheme "http" is not allowed: https is required for remote specs (set EIDOS_SPEC_ALLOW_HTTP=1 to permit http, or download the spec and pass a local path or inline content)
  exit=1
  ```

<a id="cli-15"></a>

### CLI-15 No signal-aware context, and the DNS pre-flight is outside the fetch timeout, despite comments saying otherwise
- Severity: low
- Category: robustness
- Location: cmd/eidos/main.go:23 (`cmd.Execute()`), cmd/eidos/remote_spec.go:20-21 and pkg/specsource/specsource.go:14-16 (comments), pkg/specsource/specsource.go:36-37 and fetch.go:119, :134-137 (`lookupIP`)
- Evidence: read-only     Confidence: likely
- What: `main` calls `Execute()`, not `ExecuteContext` with `signal.NotifyContext`, so `cmd.Context()` is `context.Background()` and is never cancelled. The comments ("The fetch runs on the command's context so a Ctrl-C aborts an in-flight download (N-53)") describe behavior that only happens because SIGINT kills the process. Nothing is cleaned up on interrupt, which compounds the partial-write finding above: an interrupted write leaves a half-written tree and no manifest. Separately, `guardHost` resolves the host with that same context before the HTTP client exists, so the 30 s `DefaultTimeout`, documented as "including DNS resolution", does not bound the lookup.
- Trigger: Ctrl-C during write mode; a resolver that hangs.
- Verification: independently confirmed by reading cmd/eidos/main.go:23 (`cmd.Execute()`; the only `signal.NotifyContext` in non-test code is cmd/eidos/api.go:46, for the `api` server), and pkg/specsource/fetch.go:38-39 → :119 → :135-136 (`net.DefaultResolver.LookupIPAddr(ctx, host)` on the caller's un-deadlined context, before the `http.Client{Timeout: opts.Timeout}` at :44 exists; `net.Dialer{Timeout}` at :37 bounds only the connect). Not run (needs a hanging resolver).

<a id="cli-16"></a>

### CLI-16 The two starter-config entry points behave differently
- Severity: low
- Category: bug
- Location: cmd/eidos/generate_config.go:43 vs cmd/eidos/generate.go:102 (`--provider-name` defaults); generate_config.go:55 and generate.go:456-478 (`handleGenerateConfig`); pkg/api/handler.go:~4609 (`generateStarterConfig` passes `""` as content type); generate.go:162-166
- Evidence: reproduced (defaults diff, ignored `--provider-name`, `--only-build` vs `skip_build`); read-only (Content-Type, ignored `--config`)     Confidence: confirmed
- What:
  - `eidos generate-config` defaults `--provider-name` to `generated`; `eidos generate --generate-config` defaults it to the spec title. The same spec yields two different starter configs. Both defaults are documented, so this is an inconsistency rather than a doc error.
  - Both paths discard the HTTP `Content-Type` of a remote spec (`specBytes, _, err := loadSpecBytes(...)`; `handleGenerateConfig` never receives it), while `generate` passes it to `BuildProviderIRWithName`. The same URL can therefore be routed to the YAML parser by `generate` and sniffed by first byte by `generate-config`.
  - `generate --generate-config` loads and validates `--config`, prints its warnings, then ignores it for the starter config.
  - `--provider-name` and `--no-use-put-as-create` are silently ignored without `--generate-config`; `--only-build` silently wins over `generation.skip_build: true` because the exclusivity check at generate.go:156 looks at flags only.
- Trigger: run both commands on one spec and diff the output.
- Repro (first and last bullets):
  ```
  $ eidos generate-config --spec pets.yaml --output sc1/generator.yaml >/dev/null 2>&1; echo exit=$?
  exit=0
  $ (cd sc2 && eidos generate --spec ../pets.yaml --generate-config >/dev/null 2>&1; echo exit=$?)
  exit=0
  $ diff sc1/generator.yaml sc2/generator.yaml
  2,3c2,3
  <     name: generated
  <     display_name: terraform-provider-generated
  ---
  >     name: pets-api
  >     display_name: terraform-provider-pets-api
  $ eidos generate --spec pets.yaml --config cfg/skipb.yaml --only-build --dry-run >/dev/null; echo exit=$?   # cfg has generation.skip_build: true
  exit=0
  $ eidos generate --spec pets.yaml --provider-name foo --dry-run | head -1
  Eidos dry-run summary for provider "pets-api"        <- --provider-name silently ignored
  ```
- Verification: the Content-Type point is confirmed by reading: cmd/eidos/generate_config.go:55 `specBytes, _, err := loadSpecBytes(...)` vs cmd/eidos/generate.go:412 `specBytes, contentType, err := loadSpecBytes(...)`.
- Duplicate of: [API-15](surface-api.md#api-15) — same root cause; kept here for its additional evidence, not counted separately.

<a id="cli-17"></a>

### CLI-17 docs/usage.md says `--generate-config --dry-run` writes the starter config; the code only previews it
- Severity: low
- Category: docs
- Location: docs/usage.md:110-112; cmd/eidos/generate.go:462-463 (`handleGenerateConfig`), :528-535 (`writeDryRunStarterConfigHint`)
- Evidence: reproduced     Confidence: confirmed
- What: the docs: "When `--generate-config` is set, Eidos writes a starter `generator.yaml` and returns. If `--dry-run` is also set, it additionally prints a dry-run summary that includes the path of the emitted config." The code returns before writing when `flags.dryRun` is set and prints "Would write starter generator config to …".
- Trigger: `eidos generate --spec pets.yaml --generate-config --dry-run`; no `generator.yaml` appears.
- Repro:
  ```
  $ mkdir gcd && cd gcd && eidos generate --spec ../pets.yaml --generate-config --dry-run 2>/dev/null; echo exit=$?
  Would write starter generator config to $W/gcd/generator.yaml
  Next: edit $W/gcd/generator.yaml, then run 'eidos generate --config $W/gcd/generator.yaml' ...
  Specify --output <dir> to choose a target directory for the generated provider.
  Eidos dry-run summary for provider "pets-api"
  ...
  exit=0
  $ ls -A
  (empty)
  ```
  Besides the doc mismatch, the "Next: edit …/generator.yaml" hint points at a file that was not written.

<a id="cli-18"></a>

### CLI-18 `generate` and `generate-config` silently ignore positional arguments
- Severity: low
- Category: robustness
- Location: cmd/eidos/generate.go:85-93 (`newGenerateCmd`), cmd/eidos/generate_config.go:30-39 (`newGenerateConfigCmd`)
- Evidence: reproduced     Confidence: confirmed
- What: neither command sets `Args: cobra.NoArgs`, and both `RunE` closures discard `args`. Boolean flags take no value, so `--force false` or `--dry-run false` parses as the flag set to true plus an ignored positional `false`.
- Trigger: `eidos generate --spec a.yaml --output out --force false` overwrites.
- Repro:
  ```
  $ eidos generate --spec pets.yaml --dry-run extra-arg >/dev/null 2>&1; echo exit=$?
  exit=0
  ```

<a id="cli-19"></a>

### CLI-19 `--dry-run-output` overwrites without `--force`, and two path-containment checks are lexical only
- Severity: low
- Category: robustness
- Location: cmd/eidos/generate.go:564 (`os.WriteFile(flags.dryRunOutput, …)`), :430 (`filepath.IsLocal`), :382-396 (`configOutputCollidesWithInput`)
- Evidence: reproduced (all three; case-insensitive FS variant not run, Linux)     Confidence: confirmed
- What: the dry-run summary is the one write path that replaces an existing file unconditionally. `filepath.IsLocal` does not resolve symlinks, so a symlinked path component inside the working directory lets the summary land outside it, which is what the check exists to prevent. `configOutputCollidesWithInput` compares cleaned absolute strings, so a symlinked output directory, or `--config Generator.yaml --output .` on a case-insensitive filesystem (the macOS default), is not recognised as the same file; with `--force` the canonical config then overwrites the hand-written input.
- Trigger: `eidos generate --spec a.yaml --dry-run --dry-run-output notes.txt` where `notes.txt` already exists.
- Repro:
  ```
  $ echo "my notes" > notes.txt; eidos generate --spec pets.yaml --dry-run --dry-run-output notes.txt >/dev/null 2>&1; echo exit=$?
  exit=0
  $ head -1 notes.txt
  Eidos dry-run summary for provider "pets-api"           <- user file replaced, no --force needed
  $ ln -s $W/dro/outside link; eidos generate --spec pets.yaml --dry-run --dry-run-output link/summary.txt; echo exit=$?
  exit=0;  ls outside -> summary.txt                       <- lands outside cwd; `--dry-run-output ../escape.txt` is rejected (exit 1)
  # collision check vs symlink: realout/generator.yaml is hand-written ("# HANDWRITTEN" first line), linkout -> realout
  $ eidos generate --spec ../pets.yaml --config realout/generator.yaml --output realout; echo exit=$?
  exit=0;  head -1 realout/generator.yaml -> # HANDWRITTEN   (collision detected, input preserved)
  $ eidos generate --spec ../pets.yaml --config realout/generator.yaml --output linkout --force; echo exit=$?
  exit=0;  head -1 realout/generator.yaml -> provider:       (hand-written config overwritten by the canonical one)
  ```
  The JSON form of the summary (`--dry-run-output s.json`) was checked and is valid JSON.

<a id="cli-20"></a>

### CLI-20 Small defects in `pkg/diagnostics`
- Severity: low
- Category: maintainability
- Location: pkg/diagnostics/source.go:6-12 (`WithSourceLocation`), :16-21 (`HasSourceLocation`); pkg/diagnostics/diagnostics.go:127-133 (`Diagnostic.String`)
- Evidence: read-only     Confidence: likely
- What:
  - `WithSourceLocation` replaces the whole location whenever the existing one lacks a positive line. A diagnostic that carries `File` and `Path` (a JSON pointer) but no line loses its `Path` when `EnsureSourceLocation` runs.
  - In `String`, the `else { result = d.Detail }` branch cannot run: the severity is always appended to `parts`, so `result` is never empty.
  - The package has no de-duplication or ordering helper; a diagnostic built without a severity prints as `unset` and never blocks (a documented choice, L-21).
  Checked and found correct: error-severity diagnostics do fail the CLI run (cmd/eidos/generate.go:203 and :227 return an error, exit 1) and the starter-config path refuses to write (generate_config.go:105).
- Trigger: a caller that sets `SourceLocation{File, Path}` without a line and then passes through `EnsureSourceLocation`.
- Verification: independently confirmed by reading pkg/diagnostics/source.go:6-11 (whole `*SourceLocation` replaced when `!HasSourceLocation()`, which needs `File != "" && Line > 0`) and diagnostics.go:111-135 (`parts` always gets `d.Severity.String()`, so `result != ""` and the `else` branch is dead). Impact is minor given the CLI never prints `SourceLocation` (known fact).

<a id="cli-21"></a>

### CLI-21 CLI input edge cases: API wording for an empty spec, `file://host/…` drops the host, no stdin
- Severity: low
- Category: gap
- Location: pkg/api/handler.go:377-381 (`loadRequestBody`, "empty request body"); pkg/specsource/specsource.go:161-162 and :268-270 (`fileURLPath`); specsource.go:183-187
- Evidence: reproduced     Confidence: confirmed
- What:
  - An empty or whitespace-only spec file reports `failed to load spec: empty request body`, the HTTP handler's wording, with no file name.
  - `file://` URLs are accepted by `--spec` although docs/usage.md describes only paths and http(s) URLs, and `fileURLPath` uses `u.Path` alone, so `file://specs/api.yaml` reads `/api.yaml` (the host part `specs` is dropped) instead of failing.
  - `--spec -` is treated as a file named `-`; there is no stdin input. The docs do not promise one.
- Repro:
  ```
  $ : > empty.yaml; eidos generate --spec empty.yaml --dry-run; echo exit=$?
  failed to load spec: empty request body
  exit=1
  $ eidos generate --spec - --dry-run; echo exit=$?
  failed to read spec file "-": open -: no such file or directory
  exit=1
  $ eidos generate --spec "file://specs$W/pets.yaml" --dry-run; echo exit=$?     # bogus host "specs" silently dropped
  (normal dry-run summary)
  exit=0
  $ eidos generate --spec "file://specs/pets.yaml" --dry-run
  failed to read spec file "/pets.yaml": open /pets.yaml: no such file or directory
  ```

<a id="cli-22"></a>

### CLI-22 `minProperties` / `maxProperties` are dropped with no diagnostic; the code that would validate or warn is unreachable for ordinary properties
- Severity: low
- Category: silent-drop
- Location: pkg/transformer/keywords_advanced.go:31-52 (`ApplyAdvancedKeywords`, "retained only for test coverage"), :441-486 (`applyObjectKeywords`); only production caller pkg/transformer/normalizer_polymorphism.go:154; docs/PROJECT_DESIGN.md:359
- Evidence: reproduced     Confidence: confirmed
- What: `applyObjectKeywords` would turn `minProperties`/`maxProperties` on a free-form object into `mapvalidator.Size*` validators and, on a fixed-property object, emit an Info diagnostic ("minProperties/maxProperties ignored for fixed-schema object"). Its entry point is only reached from the polymorphism normalizer, so for an ordinary property neither happens. PROJECT_DESIGN.md:359 documents "Carried in the IR; no validator emitted", but the drop is silent at runtime, which contradicts the fail-loud rule and the function's own comment ("a diagnostic is emitted when this happens").
- Trigger: any object or map property with `minProperties`/`maxProperties`.
- Repro: `minprops.yaml` = pets.yaml with `labels: {type: object, minProperties: 1, maxProperties: 5, additionalProperties: {type: string}}` and `meta: {type: object, minProperties: 1, properties: {a: {type: string}}}` added to `Pet`.
  ```
  $ eidos generate --spec minprops.yaml --dry-run 2>&1 | grep -ci minProperties; echo exit=${PIPESTATUS[0]}
  0
  exit=0
  $ eidos generate --spec minprops.yaml --output mp >/dev/null 2>&1; grep -o '"labels": schema.MapAttribute{[^}]*}' mp/internal/provider/resource_pet.go
  "labels": schema.MapAttribute{Optional: true, Computed: true, ElementType: types.StringType}     <- no Validators
  ```

- Duplicate of: [ARCH-01](../AUDIT_FINDINGS.md#arch-01) — same root cause; kept here for its additional evidence, not counted separately.

## Not reviewed in this area

Update from the verification pass: the remote-fetch, config, generate-config, flag, IR-validation and generated-build items listed below as "not done" have now been run (see the Repro bullets and the paragraph above). Still not done:
- https→http same-host redirect downgrade (needs a local TLS server; read-only only).
- A hanging DNS resolver (DNS pre-flight outside the timeout) and Ctrl-C during write mode.
- The MCP server's use of `specsource` (`InlineFallback`, `LoadConfig`, whether it honors `EIDOS_SPEC_ALLOW_HTTP`): out of this scope, not looked at.
- `--generate-terraform-tests`; YAML anchors/aliases in `generator.yaml`; comparing documented defaults (`ghcr.io/signalbreak-labs/eidos:latest`, `spec.yaml`) with real ones (client defaults were confirmed: 30 s timeout, 3 retries).
- Case-insensitive filesystem variant of the config-collision check (Linux host).
- The `docs/usage.md` ranges listed below were not read by either reviewer.

Verification-pass scratch artifacts, under `$S/work/surface-cli-2/`: `srv/server.py` (logging HTTP server: `/redir` 302, `/tokredir` 307, `/big` 125 MB stream, POST returns a token), `cfg/*.yaml` (edge-case configs), `oauth.yaml`, `eph.yaml`, `dup.yaml`, `minprops.yaml`, `repo/pkg/ir/zz_audit_test.go` (throwaway validator test in a repo copy).

Original notes from the first reviewer follow.

No local HTTP server was ever started, so there is nothing to clean up.

Source files read in full: `cmd/eidos/{generate,generate_config,remote_spec,root,main,flags,doc}.go`; `pkg/specsource/{specsource,fetch,auth}.go`; `pkg/config/{config,generator,limits,doc}.go`; `pkg/diagnostics/{diagnostics,source}.go`; every file in `pkg/ir/`; the root `generator.yaml`.

Read only in part:
- `docs/usage.md`: read lines 20-155, 361-440, 557-1000, 1135-1200, 1354-1465. Not read: 436-557 (the `resource_overrides` reference table), 1000-1135 (PUT-as-create, ETag, generated layout), 1200-1354 (build/CI/examples). Lines 155-360 belong to the api/mcp reviewer.
- `pkg/generator/recorder.go` (only `Run`, the manifest functions, `pruneEmptyDirs`) and `pkg/generator/harness.go` (only `Harness.Generate`, `safeRelPath`).
- `pkg/api/handler.go`: only `loadRequestBody`, `parseSpec`, `buildProviderIR`, `generateStarterConfig` and their wrappers.

Not done at all:
- **Remote fetch experiments.** Nothing in `pkg/specsource` was exercised: the SSRF bypass, redirect credential forwarding, OAuth2 token path, proxy behavior, size cap while reading, timeouts, TLS, userinfo rejection and the `/dev/zero` read are all unverified by execution. Whether the MCP server honors `EIDOS_SPEC_ALLOW_HTTP`, and its `InlineFallback` / `LoadConfig` paths, were not looked at.
- **Config experiments.** No malformed or edge-case config was run: unknown keys, type mismatches and their line numbers, anchors, invalid `provider.name`, negative limits, typo'd override operations (warned or silent?). The root sample `generator.yaml` was not run through the CLI. Documented defaults (client 30s / 3 retries / 1s-30s backoff, `ghcr.io/signalbreak-labs/eidos:latest`, `spec.yaml`) were not compared with the generator's real defaults.
- **`eidos generate-config`.** Never executed: overwrite refusal, output validity, and the `generate-config` → `generate --config` round trip are untested.
- **Flags never executed:** `--only-build`, `--skip-build`, `--dynamic-release`, `--generate-terraform-tests`, `--generate-config`, `--dry-run-output` (so the JSON summary's validity is unchecked), all `--spec-*` flags.
- **IR.** No throwaway tests were written. The dead-field and unconsumed-config-key lists come from regex scans and need a manual check per field. No spec was tried for duplicate or invalid attribute names.
- **Generated provider build** (`go build` / `go vet` of an output tree) was not attempted.

Reusable scratch artifacts, all under `$S/work/surface-cli/`:
- `pets.yaml` — the minimal spec used in every repro.
- `cfg_skip.yaml` — config with `provider.name: pets` and `generation.skip_docs: true`.
- `out1/` — clean full generation of `pets.yaml` with its `.eidos-generated.json`.
- `out2/` — the partial-write state (hand-written `main.go` plus 35 generated files, no manifest).
- `out3/` — result of a full run followed by `--force` with `cfg_skip.yaml` (docs removed).
- `trav/out/` — output directory from the manifest-traversal repro (the victim files are already deleted; recreate them and the manifest to re-run).
- `empty.yaml`, `ws.yaml` — empty and whitespace-only spec files.
