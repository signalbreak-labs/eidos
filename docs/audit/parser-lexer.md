# Audit findings — Parser — in-house YAML/JSON lexer and core model

Part of the [Eidos audit register](../AUDIT_FINDINGS.md) (summary, index and cross-cutting findings live there). Tracking only — nothing here has been fixed.

- Scope: `pkg/parser/lexer.go`, `spec.go`, `flow.go`, `helpers.go`, `version.go`, `limits.go`
- Review status: complete
- Lead check: Independently reproduced with fresh minimal specs: comment after a key rejected, colon in an unquoted key rejected, multi-line flow collection rejected, merge key not applied.
- Findings: 31 (plus 2 recorded here that duplicate a finding in another area)

Paths such as `$S/...` and `$W/...` in reproductions are the reviewer's throwaway work directories, not part of the repository; the triggering spec fragment and the observed output are quoted inline.

## Reviewer's method notes

Status: FINAL (written incrementally in discovery order — see "Findings by severity" near the end for the ordered index; findings are reproduced unless marked `read-only`).

Method: every YAML finding below was produced by a throwaway differential test in a
scratch copy of the repo (`<scratch>/repo/pkg/parser/zz_diff_test.go`) that feeds the
same document to the in-house `loadYAML` and to `gopkg.in/yaml.v3` and compares the
decoded trees. "ours" = in-house lexer, "ref" = yaml.v3. Case files:
`<scratch>/cases/*.yaml`, `<scratch>/cases2/*.yaml`; raw output `<scratch>/diff_out.txt`,
`<scratch>/diff_out2.txt` (scratch = `.../scratchpad/work/parser-lexer`).

---

**Real-world corpus result (context for the findings below)**

18 public specs were downloaded into `<scratch>/real/` and run through the same differential test (`zz_real_test.go`) and the CLI. **8 of 18 are rejected by the in-house lexer although yaml.v3 parses all 18, and 1 more decodes differently** (the 9 others, including GitHub's 11 MB spec, decode identically):

| Spec | Result | Cause (finding) |
|---|---|---|
| `petstore.swagger.io/v2/swagger.yaml` (canonical Swagger Petstore) | `594:7: unquoted key contains invalid character` | colon in key: `read:pets: "read your pets"` |
| Slack (APIs.guru) | `20292:13: unquoted key contains invalid character` | colon in key: `admin.apps:read:` |
| Google Pub/Sub (APIs.guru) | `180:3: unquoted key contains invalid character` | colon in key: `/v1/{name}:commit:` |
| DigitalOcean | `933:3: unquoted key contains invalid character` | colon in key: `/v2/.../limits:clear:` |
| OAI example `uspto.yaml` | `49:19: wrong indentation in scalar block` | value on next line / multi-line flow: `example:` ⏎ `{` |
| OAI example `api-with-examples.yaml` | `19:21: wrong indentation in mapping` | multi-line flow: `value: {` |
| Asana | `4869:13: invalid mapping entry` | value on next line: `example:` ⏎ `https://app.asana.com/...` |
| Twilio | `17196:5: wrong indentation in mapping` | explicit key `? /long/path` ⏎ `: servers:` |
| Stripe | parses; 375 `description` values differ | folded scalar `>-` with two blank lines loses a line break |

CLI confirmation: `eidos generate --spec swagger2-petstore.yaml --dry-run` → `failed to load spec: swagger2-petstore.yaml:594:7: unquoted key contains invalid character` (same messages as the table for `uspto.yaml`, `apiwithexamples.yaml`, `twilio.yaml`, `googlepubsub.yaml`).

**Checked and not reported (behaves acceptably)**

## Findings

<a id="lex-01"></a>

### LEX-01 A comment after a key that has a nested block value is rejected, or silently re-nests the children
- Severity: high
- Category: bug
- Location: pkg/parser/lexer.go:920-945 (`parseMappingValue`), :1483-1520 (`parseValueAfterColon`), :1424-1433 (`parseInlineValue`), :1324-1362 (`parseSingleMapping`), :1210-1234 (`mergeSequenceMappingEntries`)
- Evidence: reproduced     Confidence: confirmed
- What: `splitMapping` returns the text after the colon without stripping a comment, so for `key: # comment` `rawValue` is `"# comment"`, not `""`. `parseMappingValue` only takes the block-value path when `rawValue == ""`:
  ```go
  if rawValue == "" {
      return p.parseMappingBlockValue(i, baseIndent, keyLoc)
  }
  ```
  so the value is parsed inline, `parseInlineValue` strips the comment and returns `&ScalarNode{Value: "", Raw: ""}` (an empty *string*, not even null), and the indented children on the following lines are no longer the key's value.
- Trigger: any key whose value is a nested mapping/sequence and that carries a trailing comment — extremely common in hand-written specs (`paths: # all paths`, `properties: # props`, `schema: # the schema`).
  - In a block mapping the document is rejected with a misleading error (`wrong indentation in mapping` pointing at the first child line).
  - In the first-or-later entry of a sequence-item mapping the children are **silently hoisted** to be siblings of the key and the key gets the value `""`.
  - Even with no children, `key: # comment` decodes to `""` instead of null.
- Repro (lexer vs yaml.v3):
  ```yaml
  paths: # all paths
    /pets:
      get: 1
  ```
  ours: `t.yaml:2:3: wrong indentation in mapping` — ref: `{"paths":{"/pets":{"get":1}}}`
  ```yaml
  - a: # c
      b: 1
  ```
  ours: `[{"a":"","b":1}]` — ref: `[{"a":{"b":1}}]`  (silent structural corruption)
  ```yaml
  c: # only comment
  ```
  ours: `{"c":""}` — ref: `{"c":null}`

  CLI (baseline spec `<scratch>/e2e/base.yaml` generates fine; adding only a comment breaks it):
  ```
  $ sed 's|^paths:|paths: # all paths|' base.yaml > v1.yaml; eidos generate --spec v1.yaml --dry-run
  failed to load spec: .../v1.yaml:6:3: wrong indentation in mapping
  $ sed 's|^      properties:|      properties: # props|' base.yaml > v1b.yaml; eidos generate --spec v1b.yaml --dry-run
  failed to load spec: .../v1b.yaml:48:9: wrong indentation in mapping
  ```

<a id="lex-02"></a>

### LEX-02 Unquoted mapping keys that contain a colon are rejected (OAuth scopes `read:pets:`, custom-method paths `/v1/{name}:cancel:`)
- Severity: high
- Category: bug
- Location: pkg/parser/lexer.go:2091-2104 (`isValidYAMLKey`), :810-812 (`parseMapping`); package doc lexer.go:18-21
- Evidence: reproduced     Confidence: confirmed
- What: YAML only forbids `": "` (colon + whitespace) inside a plain scalar; a colon followed by a non-space character is ordinary content. `splitMapping` correctly splits at the first colon-followed-by-whitespace, but `isValidYAMLKey` then rejects the resulting key if it contains *any* colon:
  ```go
  // For unquoted keys, reject any colon at all. Since splitMapping already
  // removed the separator, any remaining colon came from inside the key.
  return !strings.Contains(trimmed, ":")
  ```
  The package doc claims a narrower rule ("keys containing an unquoted colon followed by whitespace are rejected"), which is not what the code does. Note the check is also inconsistent: `parseSingleMapping` (first key of a sequence-item mapping / explicit-key value) and the flow parser do not apply it.
- Trigger: valid, very common OpenAPI YAML: OAuth2 scope maps as written in the canonical Swagger Petstore (`write:pets: modify pets in your account`), Google-style custom-method paths (`/v1/{name}:cancel:`), URN/discriminator-mapping keys (`urn:x:y:`). The whole spec is rejected with `unquoted key contains invalid character` (which does not say which character, or that quoting the key is the workaround).
- Repro:
  ```yaml
  scopes:
    write:pets: modify pets in your account
    read:pets: read your pets
  ```
  ours: `t.yaml:2:3: unquoted key contains invalid character` — ref: `{"scopes":{"read:pets":"read your pets","write:pets":"modify pets in your account"}}`
  ```yaml
  paths:
    /v1/{name}:cancel:
      post: 1
  ```
  ours: `t.yaml:2:3: unquoted key contains invalid character` — ref: `{"paths":{"/v1/{name}:cancel":{"post":1}}}`
- Also observed as: [ADV-13](e2e-adversarial.md#adv-13), [E2E-05](e2e-realworld.md#e2e-05).

<a id="lex-03"></a>

### LEX-03 A value placed on the line after its key is mis-read unless it is a simple colon-free plain scalar
- Severity: high
- Category: bug
- Location: pkg/parser/lexer.go:725-761 (`parseBlock` block-type decision), :763-830 (`parseMapping`), :1376-1404 (`parseScalarBlock`)
- Evidence: reproduced     Confidence: confirmed
- What: when a key has no inline value, `parseMappingBlockValue` hands the following more-indented lines to `parseBlock`, which classifies the block only by `strings.HasPrefix(trimmed, "-")` / `strings.Contains(trimmed, ":")`:
  ```go
  if strings.Contains(trimmed, ":") {
      return p.parseMapping(i, baseIndent)
  }
  return p.parseScalarBlock(i, baseIndent)
  ```
  None of the inline-value machinery (`parseValueAfterColon`: flow collections, quoted scalars, block-scalar headers, anchors/aliases, plain-scalar folding) runs for a value that starts on its own line. `parseScalarBlock` just joins the lines with `"\n"` and calls `inferScalar`.
- Trigger: formatters (e.g. Prettier) move long values to the next line; all of the following are valid YAML.
  - Plain or quoted scalar containing a colon (URL, timestamp, "note: ...") → spec rejected with `invalid mapping entry`.
  - Flow collection on the next line → **silently** decoded as a string or as a map with a garbage key.
  - Alias on the next line → **silently** the literal string `*name`.
  - Multi-line plain / quoted scalar on the next lines → line breaks kept as `\n` instead of folded to a space.
- Repro:
  ```yaml
  description:
    See https://example.com/docs for details
  ```
  ours: `t.yaml:2:3: invalid mapping entry` — ref: `{"description":"See https://example.com/docs for details"}`
  ```yaml
  description:
    "quoted: with colon"
  ```
  ours: `t.yaml:2:3: invalid mapping entry` — ref: `{"description":"quoted: with colon"}`
  ```yaml
  required:
    [id, name]
  ```
  ours: `{"required":"[id, name]"}` — ref: `{"required":["id","name"]}`
  ```yaml
  a:
    {x: 1, y: 2}
  ```
  ours: `{"a":{"{x":"1, y: 2}"}}` — ref: `{"a":{"x":1,"y":2}}`
  ```yaml
  a: &anc
    b: 1
  c:
    *anc
  ```
  ours: `{"a":{"b":1},"c":"*anc"}` — ref: `{"a":{"b":1},"c":{"b":1}}`
  ```yaml
  description:
    Long text that continues
    on the next line.
  ```
  ours: `"Long text that continues\non the next line."` — ref: `"Long text that continues on the next line."`

<a id="lex-04"></a>

### LEX-04 Flow collections that the flow parser cannot parse silently become plain strings (trailing commas, `{a, b}`, `[k: v]`)
- Severity: medium
- Category: silent-drop
- Location: pkg/parser/lexer.go:1435-1475 (`parseInlineValue` fallback), pkg/parser/flow.go:47-73 (`parseYAMLFlow` swallows every error except depth/alias), flow.go:167-190, :112-151
- Evidence: reproduced     Confidence: confirmed
- What: `parseYAMLFlow` returns `ok=false, err=nil` for every syntax error, and `parseInlineValue` then "fall[s] back to scalar parsing for flow-style values that are not valid JSON or YAML flow", storing the raw text as a string. The flow parser rejects several valid YAML flow forms (a trailing comma before `]`/`}` hits `empty flow scalar`; set-style `{x}`; single-pair `[k: v]`), so valid collections silently turn into strings. Invalid flow text (`[a, b]c`, `{x: 1`, `[,]`) is equally accepted as a string instead of being an error.
- Trigger: `required: [id, name,]`, `enum: [a, b,]` etc. — a trailing comma in a one-line flow sequence is valid YAML and not unusual.
- Repro:
  ```yaml
  required: [id, name,]
  enum: [a, b,]
  ```
  ours: `{"enum":"[a, b,]","required":"[id, name,]"}` — ref: `{"enum":["a","b"],"required":["id","name"]}`

  End-to-end: for the schema keywords the converter happens to type-check, a warning is emitted that names neither the cause nor the line, and the constraint is dropped (`eidos generate --spec v7.yaml --dry-run` → `warning: required has unexpected type: expected sequence of strings, got *parser.ScalarNode`; `v7b.yaml` → `warning: enum has unexpected type: expected sequence, got *parser.ScalarNode`, generated `kind` attribute has no `OneOf` validator and `name` is no longer Required-by-`required`). For free-form positions (`example`, `default`, `x-*` extensions) the string is accepted silently.
  ```yaml
  x-codegen: { foo: bar, baz: [1, 2,], }
  ```
  ours: `{"x-codegen":"{ foo: bar, baz: [1, 2,], }"}` — ref: `{"x-codegen":{"baz":[1,2],"foo":"bar"}}`
  ```yaml
  a: [x: 1, y: 2]
  ```
  ours: `{"a":["x: 1","y: 2"]}` — ref: `{"a":[{"x":1},{"y":2}]}`
  ```yaml
  a: {x: 1
  ```
  ours: `{"a":"{x: 1"}` — ref: error (`did not find expected ',' or '}'`)

<a id="lex-05"></a>

### LEX-05 YAML merge keys (`<<: *anchor`) are kept as a literal key named `<<`; generated provider gets an attribute named `""`
- Severity: high
- Category: silent-drop
- Location: pkg/parser/lexer.go:26-28 (package doc: "YAML merge keys (<<) are not supported"), :763-830 (`parseMapping` — no handling, no diagnostic)
- Evidence: reproduced (lexer + CLI end-to-end)     Confidence: confirmed
- What: anchors/aliases are supported but the merge key is not, and the lexer neither rejects nor reports it: the mapping gets an ordinary entry whose key is the string `<<` and whose value is a copy of the aliased node. The limitation exists only as a source comment (not in `docs/usage.md` / `docs/PROJECT_DESIGN.md` §23). Downstream the merged members are missing and a bogus `<<` member exists. The only diagnostics are `info`-level and never mention merge keys.
- Trigger: any spec using `<<: *base` to share property/response fragments (a common DRY idiom in hand-written YAML).
- Repro (lexer vs yaml.v3):
  ```yaml
  base: &base
    x: 1
    y: 2
  derived:
    <<: *base
    z: 3
  ```
  ours: `{"base":{"x":1,"y":2},"derived":{"<<":{"x":1,"y":2},"z":3}}` — ref: `{"base":{"x":1,"y":2},"derived":{"x":1,"y":2,"z":3}}`

  End-to-end (`<scratch>/e2e/v5b.yaml`: `Common.properties: &common {created_at, owner}`; `Pet.properties: { <<: *common, id, name, age }`):
  ```
  $ eidos generate --spec v5b.yaml --dry-run
  info: Unsupported keyword: schema object does not support "created_at".
  info: Unsupported keyword: schema object does not support "owner".
  ... (succeeds, exit 0)
  $ eidos generate --spec v5b.yaml --output out5b
  out5b/internal/provider/resource_pet.go:
      type PetResourceModel struct {
          X    types.Dynamic `tfsdk:"" json:"<<"`
          ...
      resp.Schema = schema.Schema{..., Attributes: map[string]schema.Attribute{"": schema.DynamicAttribute{Optional: true, Computed: true, ...}, "age": ..., "id": ..., "name": ...}}
  out5b/docs/resources/pet.md:  * `` (Dynamic, optional)
  ```
  i.e. `created_at`/`owner` are silently dropped and the provider is generated with an attribute whose name is the empty string (invalid for terraform-plugin-framework). With `<<` directly inside a schema object (`Pet: {<<: *base, properties: ...}`, `v5.yaml`) the only signal is `info: Unsupported keyword: schema object does not support "<<".` and the merged `type`/`required` are lost.

<a id="lex-06"></a>

### LEX-06 Explicit keys (`? key` / `: value`) are only partly supported: first-entry blocks become one string, block values are rejected or mis-read (Twilio's spec fails)
- Severity: medium
- Category: bug
- Location: pkg/parser/lexer.go:752-760 (`parseBlock`), :791-801 (`parseMapping`), :837-872 (`parseExplicitKey`), :879-918 (`parseExplicitKeyValue`), :1191-1208 (`fillSequenceMappingFirstValue`)
- Evidence: reproduced (lexer + real spec via CLI)     Confidence: confirmed
- What: explicit keys are what PyYAML/libyaml emit for keys longer than 128 characters (long OpenAPI paths), so they occur in machine-generated specs. Three defects:
  1. `parseBlock` only dispatches to `parseMapping` when the *first* line contains a colon; a leading `? key` line has none, so the block goes to `parseScalarBlock`, which joins every line of the block into a single string.
  2. In `parseExplicitKeyValue`, when the value's first entry has an empty inline value (`: servers:`), `fillSequenceMappingFirstValue` requires the next line to be *more* indented than the entry, so a block sequence at the same indentation (the normal style) yields null; the following sibling-merge then parses those sequence lines with `parseBlock`, gets a `*SequenceNode`, fails the `extra.(*MapNode)` assertion and **discards it without a diagnostic** (`if extraMap, ok := extra.(*MapNode); ok {...}; i = next`). Parsing then fails on the next sibling key. (`mergeSequenceMappingEntries` :1228-1231 has the same discard-on-type-mismatch pattern.)
  3. `:` with the value on the following lines, and `: - item` sequences, are not handled (rejected / folded into a string).
- Trigger: Twilio's published OpenAPI YAML (`twilio_api_v2010.yaml`) → `failed to load spec: twilio.yaml:17196:5: wrong indentation in mapping`.
- Repro:
  ```yaml
  paths:
    /x:
      get: 1
    ? /a
    : servers:
      - url: x
      description: ''
  ```
  ours: `t.yaml:7:5: wrong indentation in mapping` — ref: `{"paths":{"/a":{"description":"","servers":[{"url":"x"}]},"/x":{"get":1}}}`
  ```yaml
  a:
    ? b
    : 1
  ```
  ours: `{"a":"? b\n: 1"}` — ref: `{"a":{"b":1}}`
  ```yaml
  a:
    x: 1
    ? k
    : - 1
      - 2
  ```
  ours: `{"a":{"k":"- 1 - 2","x":1}}` — ref: `{"a":{"k":[1,2],"x":1}}`
  ```yaml
  paths:
    /x: 1
    ? /a
    :
      get: 1
  ```
  ours: `t.yaml:5:5: wrong indentation in mapping` — ref: `{"paths":{"/a":{"get":1},"/x":1}}`

<a id="lex-07"></a>

### LEX-07 YAML tags (`!!str`, `!!int`, custom `!tag`) are kept as literal text in the value
- Severity: low
- Category: silent-drop
- Location: pkg/parser/lexer.go:1483-1520 (`parseValueAfterColon` — no tag handling), :2213-2260 (`inferScalar`)
- Evidence: reproduced     Confidence: confirmed
- What: there is no tag support and no diagnostic; the tag text becomes part of a string value.
- Trigger: `version: !!str 1.0`, `default: !!str 123`.
- Repro:
  ```yaml
  a: !!str 123
  b: !!int "42"
  ```
  ours: `{"a":"!!str 123","b":"!!int \"42\""}` — ref: `{"a":"123","b":42}`

<a id="lex-08"></a>

### LEX-08 Document-start line with trailing content (`--- # comment`) and `%YAML` directives break the document
- Severity: low
- Category: bug
- Location: pkg/parser/lexer.go:685-688 (`isDocMarkerLine`), :629-651 (`loadYAML`)
- Evidence: reproduced     Confidence: confirmed
- What: `isDocMarkerLine` requires the trimmed line to be exactly `---` or `...`. `--- # comment` is treated as scalar content, so the root block is parsed by `parseScalarBlock` and the entire document becomes one string. A `%YAML 1.2` directive line is likewise read as a scalar and the following `---` then yields `unexpected extra content after document`. Conversely an *indented* `---` (a legal plain scalar) is treated as a document marker.
- Repro:
  ```yaml
  --- # comment
  a: 1
  ```
  ours: the string `"--- # comment\na: 1"` — ref: `{"a":1}`
  ```yaml
  %YAML 1.2
  ---
  a: 1
  ```
  ours: `t.yaml:2:1: unexpected extra content after document` (valid YAML 1.2 header)

<a id="lex-09"></a>

### LEX-09 Folded block scalars (`>`) collapse multiple blank lines and drop blank lines around more-indented text
- Severity: medium
- Category: bug
- Location: pkg/parser/lexer.go:1673-1703 (`foldBlockLines`)
- Evidence: reproduced     Confidence: confirmed
- What: `blankPending` is a boolean, so N consecutive blank lines emit a single `\n`; YAML emits N. Blank lines adjacent to more-indented lines are also lost. Markdown descriptions written with `>` lose paragraph breaks / code-block separation in generated docs. Real-world impact: Stripe's `spec3.yaml` writes every multi-paragraph description as `>-` with two blank lines between paragraphs; 375 description values decode with `\n` where YAML gives `\n\n`, i.e. every paragraph break collapses into a soft line break (e.g. `$.components.schemas.bank_account.description`).
- Repro:
  ```yaml
  a: >
    one
    two


    three
  ```
  ours: `"one two\nthree\n"` — ref: `"one two\n\nthree\n"`
  ```yaml
  a: >
    one

      indented

    two
  ```
  ours: `"one\n  indented\ntwo\n"` — ref: `"one\n\n  indented\n\ntwo\n"`

<a id="lex-10"></a>

### LEX-10 Explicit block-scalar indentation indicator is computed from the wrong base inside a sequence-item mapping and swallows sibling keys
- Severity: low
- Category: bug
- Location: pkg/parser/lexer.go:1582-1586 (`parseBlockScalarContent`: `contentIndent = baseIndent + explicitIndent`), called via :1171-1189 (`parseSequenceMappingItem` passes the *sequence's* indent as `baseIndent`)
- Evidence: reproduced     Confidence: confirmed
- What: for `- key: |2` the indicator is relative to the mapping's indentation (the column of `key`), but `baseIndent` here is the indentation of the `-`. The content indent is therefore too small, so less-indented sibling keys are absorbed into the scalar.
- Repro:
  ```yaml
  - key: |2
        deep
      base
    other: 1
  ```
  ours: `[{"key":"    deep\n  base\nother: 1\n"}]` — ref: `[{"key":"  deep\nbase\n","other":1}]`

<a id="lex-11"></a>

### LEX-11 Scalar typing differs from YAML: `0x`/`0o` integers stay strings, mixed-case `nUll`/`tRue` become null/bool, hex floats become numbers
- Severity: low
- Category: bug
- Location: pkg/parser/lexer.go:2213-2260 (`inferScalar`)
- Evidence: reproduced     Confidence: confirmed
- What: `strings.ToLower(s)` makes every casing of `null`/`true`/`false` a keyword (YAML core schema only allows `null|Null|NULL`, `true|True|TRUE`, `false|False|FALSE`); numbers are whatever `strconv.ParseFloat` accepts, so `0x1F`/`0o17` (YAML ints) are strings while Go hex-floats (`0x1p4` → 16) are numbers.
- Repro:
  ```yaml
  a: nUll
  b: tRue
  c: 0x1F
  d: 0o17
  e: 0x1p4
  ```
  ours: `{"a":null,"b":true,"c":"0x1F","d":"0o17","e":16}` — ref: `{"a":"nUll","b":"tRue","c":31,"d":15,"e":"0x1p4"}`

<a id="lex-12"></a>

### LEX-12 Multi-line flow collections are rejected with a misleading error
- Severity: medium
- Category: gap
- Location: pkg/parser/lexer.go:34-35 (package doc limitation), :1438-1469 (`parseInlineValue`)
- Evidence: reproduced     Confidence: confirmed
- What: flow collections spanning lines are documented as unsupported only in the lexer's source comment (not in `docs/usage.md` §Current limitations or `docs/PROJECT_DESIGN.md` §23). At runtime nothing says so: the opening line is read as a string and the next line produces `wrong indentation in mapping` (or `unexpected extra content after document`).
- Trigger: valid, common YAML such as a wrapped `enum: [` … `]` or `required: [` … `]`. Two of the OpenAPI Initiative's own example documents fail on this: `examples/v3.0/api-with-examples.yaml` (`value: {` … `}`) → `apiwithexamples.yaml:19:21: wrong indentation in mapping`, and `examples/v3.0/uspto.yaml` (`example:` ⏎ `{` …) → `uspto.yaml:49:19: wrong indentation in scalar block`.
- Repro:
  ```yaml
  a: [
    1,
    2
  ]
  ```
  ours: `t.yaml:2:3: wrong indentation in mapping` — ref: `{"a":[1,2]}`
- Duplicate of: [E2E-06](e2e-realworld.md#e2e-06) — same root cause; kept here for its additional evidence, not counted separately.

<a id="lex-13"></a>

### LEX-13 An invalid escape in a double-quoted scalar is reported as an unterminated string / stray content on the next line
- Severity: low
- Category: robustness
- Location: pkg/parser/lexer.go:1717-1733 (`isCompleteQuotedScalar`), :1495-1500 (`parseValueAfterColon`), :1841-1886 (`parseQuotedScalarContinuation`)
- Evidence: reproduced     Confidence: confirmed
- What: `isCompleteQuotedScalar` returns false when `unescapeYAMLDoubleQuoted` fails, so a terminated string with a bad escape (classic: a regex in double quotes, `pattern: "^\d+$"`) is treated as *unterminated* and routed to the multi-line continuation scanner. The user gets `unterminated double-quoted string (missing closing ")` at column 1 of the key, or `unexpected content "..." after closing double quote` pointing at the following line — never "invalid escape \d".
- Repro:
  ```yaml
  a: "\q"
  ```
  ours: `t.yaml:1:1: unterminated double-quoted string (missing closing ")` — ref: `yaml: found unknown escape character`

<a id="lex-14"></a>

### LEX-14 Quadratic-time parsing of multi-line quoted scalars and anchor chains (CPU DoS; an unbalanced quote makes a large spec "hang")
- Severity: high
- Category: security
- Location: pkg/parser/lexer.go:1841-1886 (`parseQuotedScalarContinuation`), :1742-1768 (`quotedScalarRaw`), :1788-1822 (`foldQuotedInterior`), :1942-1956 (`parseAnchoredValue`), :1483-1491 (`parseValueAfterColon`); context: pkg/api/handler.go:31 (`maxRequestBodySize = 10 MiB`), pkg/specsource/specsource.go:39 (`DefaultMaxBytes = 10 << 20`)
- Evidence: reproduced     Confidence: confirmed
- What: three super-linear paths, none bounded by `maxNestingDepth`, `Limits`, or a context check:
  1. `parseQuotedScalarContinuation` appends one line per iteration and then calls `quotedScalarRaw(parts, quote)`, which does `strings.Join(parts, "\n")` and rescans the whole accumulated text from the start **for every continuation line** → O(lines × bytes). The scan only stops at a closing quote, "at any indentation", so an unterminated `"`/`'` consumes the rest of the file this way before the error is reported.
  2. `foldQuotedInterior` handles a backslash line-continuation with `out := sb.String(); sb.Reset(); sb.WriteString(out[:len(out)-1])` — copying the whole buffer per continued line.
  3. `parseAnchoredValue` recurses into `parseValueAfterColon` once per `&anchor` on a line (`a: &a &a &a … x`) with no `enterBlock` depth accounting, re-running `stripYAMLComment`/`TrimSpace` over the remaining text each level → quadratic time and unbounded recursion depth.
  `validateContext` (pkg/api) only checks `ctx` between pipeline stages, so the lexer cannot be cancelled by a client disconnect or the server write timeout.
- Trigger: (a) operational: a single unbalanced quote near the top of a large spec makes `eidos generate` spin for minutes before printing `unterminated double-quoted string`; a *valid* long multi-line quoted description is equally slow. (b) hostile: a request body far below the 10 MiB limit of `eidos api` / the MCP tools pins a CPU for minutes to hours (extrapolating the measured quadratic curve, a 10 MiB body ≈ 1 hour).
- Repro (throwaway test `<scratch>/repo/pkg/parser/zz_dos_test.go`, calls `loadYAML` and times it; baseline for comparison: a 3.5 MB ordinary flat mapping parses in 0.46 s, 14 MB in 2.1 s):
  ```
  doc = "a: \"x\n" + N × "  some ordinary text line without quote\n"          (never closed)
  unterminated-quote n=10000 lines   size= 400006     6.878s  err=d.yaml:1:1: unterminated double-quoted string
  unterminated-quote n=20000 lines   size= 800006    23.576s
  unterminated-quote n=40000 lines   size=1600006  1m40.087s
  doc = same + "  end\"\nb: 1\n"                                               (valid YAML)
  valid multiline-quote n=5000 lines  size=200018     3.902s  err=<nil>
  valid multiline-quote n=10000 lines size=400018    13.564s  err=<nil>
  doc = "a: \"x\\\n" + N × "  some ordinary text line\\\n" + "  end\"\n"       (backslash continuations)
  backslash-continued n=5000 lines    size=135014     5.81s
  backslash-continued n=10000 lines   size=270014    19.953s
  doc = "a: " + N × "&a " + "x\n"                                              (one line)
  anchor-chain n=10000   size= 30005    384ms
  anchor-chain n=20000   size= 60005   1.303s
  anchor-chain n=40000   size=120005   7.273s
  ```
  (For reference the alias "billion laughs" guard does work: a 594-byte nested-alias bomb fails after 0.35 s with `YAML alias expansion limit exceeded`; JSON / flow / block nesting beyond 1000 levels returns `ErrMaxNestingDepth`.)

<a id="lex-15"></a>

### LEX-15 A JSON spec with a UTF-8 BOM is rejected with an unrelated YAML error
- Severity: low
- Category: bug
- Location: pkg/parser/lexer.go:213-232 (`loadJSON`/`loadJSONWithDepth` — no BOM handling; `splitLines` :668 strips it for YAML only), :561-578 (`skipWhitespace`); dispatch in pkg/api/handler.go:375-412 (`loadRequestBody` sniffs `trimmed[0] == '{'`)
- Evidence: reproduced     Confidence: confirmed
- What: the BOM is stripped only on the YAML path. `loadJSON` treats it as an invalid literal, and the CLI/API loader's first-byte sniff sees `0xEF` instead of `{`, so a BOM-prefixed JSON document is routed to the YAML lexer, which cannot read block-formatted JSON (multi-line flow collections) and reports a YAML indentation error. Windows tooling (PowerShell `Out-File`, Visual Studio) writes UTF-8 BOMs by default. The same routing breaks a JSON document preceded by a `#` comment or `---` in a `.yaml` file.
- Repro:
  ```
  $ printf '\xef\xbb\xbf' > bom.json; cat mini.json >> bom.json      # mini.json = 5-line pretty-printed valid OpenAPI 3.0.3 JSON, generates fine
  $ eidos generate --spec bom.json --dry-run
  failed to load spec: .../bom.json:2:3: wrong indentation in scalar block
  ```

<a id="lex-16"></a>

### LEX-16 `detectOpenAPIVersion` accepts signed, zero-padded and negative-patch version strings
- Severity: low
- Category: bug
- Location: pkg/parser/version.go:130-170 (`detectOpenAPIVersion`)
- Evidence: reproduced     Confidence: confirmed
- What: segments are validated with `strconv.Atoi`, which accepts a leading `+`/`-` and leading zeros; the patch segment's value is never range-checked (`minor < 0` is checked, the patch is not).
- Repro (`eidos generate --spec ver.yaml --dry-run` with only the first line changed):
  ```
  openapi: +3.0.3    -> accepted as OpenAPI 3.0
  openapi: 03.00.3   -> accepted as OpenAPI 3.0
  openapi: 3.0.-5    -> accepted as OpenAPI 3.0
  ```
  (Correctly rejected: `3`, `3.2.0`, `3.0.`, `3.0.0-rc1`, `3.0.0.1`, `swagger: 2`, JSON numeric `"swagger": 2.0`.)

<a id="lex-17"></a>

### LEX-17 All numbers are lexed as float64: `maximum: 9223372036854775807` generates a provider that does not compile; integers above 2^53 are silently changed
- Severity: high
- Category: bug
- Location: pkg/parser/lexer.go:2245-2257 (`inferScalar`: `strconv.ParseFloat(s, 64)` for every numeric token, YAML and JSON), pkg/parser/helpers.go:43-77 (`nodeFloat`), pkg/parser/spec.go:490-494 (`Schema.Maximum/Minimum/MultipleOf *float64`), ScalarNode doc lexer.go:155 ("Value is ... float64")
- Evidence: reproduced (CLI end-to-end + `go build` of the generated provider)     Confidence: confirmed
- What: the lexer has no integer type. Every integer literal is converted to float64, so anything above 2^53 loses precision before the converter ever sees it, even though the exact digits are retained in `ScalarNode.Raw` (nothing downstream consults it). `nodeFloat`'s `int64`/`uint64` cases are dead code — the lexer never produces them (its doc comment claims "large integer values from YAML/JSON do not wrap").
- Trigger: `maximum: 9223372036854775807` (int64 max) on a `format: int64` property — a very common idiom in real specs (Kubernetes-, Azure- and Google-style specs all use it). float64 rounds it to 2^63, and the generated validator argument overflows int64. Smaller values are silently altered instead (off-by-one bounds, wrong `default`/`enum`/`example` IDs).
- Repro (`<scratch>/e2e/v11.yaml` = baseline spec + `age: {type: integer, format: int64, minimum: 0, maximum: 9223372036854775807}`; same result for the JSON form `v11.json`):
  ```
  $ eidos generate --spec v11.yaml --output out11          # exit 0, no diagnostic
  $ grep -o '"age": schema[^}]*}' out11/internal/provider/resource_pet.go
  "age": schema.Int64Attribute{Optional: true, Computed: true, Validators: []validator.Int64{int64validator.Between(0, 9.223372036854776e+18)}
  $ cd out11 && GOFLAGS=-mod=mod go mod tidy && go build ./...
  internal/provider/resource_pet.go:50:237: cannot use 9.223372036854776e+18 (untyped float constant 9.22337e+18) as int64 value in argument to int64validator.Between (truncated)
  ```
  With `maximum: 9007199254740993` generation succeeds and emits `int64validator.Between(0, 9007199254740992)` (bound silently off by one).

<a id="lex-18"></a>

### LEX-18 `nodeInt` converts out-of-range floats with an unchecked `int(f)`: negative size bounds, architecture-dependent output, silent truncation of fractions
- Severity: medium
- Category: nondeterminism
- Location: pkg/parser/helpers.go:79-88 (`nodeInt`)
- Evidence: reproduced (amd64); arm64 behavior by Go spec, not run     Confidence: confirmed (amd64 result) / likely (cross-arch difference)
- What:
  ```go
  func nodeInt(n Node) (int, bool) {
      f, ok := nodeFloat(n)
      ...
      return int(f), true
  }
  ```
  A float→int conversion of a value outside the int range is implementation-defined in Go (amd64 yields `math.MinInt64`, arm64 saturates to `math.MaxInt64`), so the same spec produces different generated code depending on the architecture eidos was built for — a violation of the "generation must stay deterministic" hard rule — and on amd64 an upper bound turns into a huge negative number. Non-integral values are truncated without a diagnostic (the comment calls this "best-effort policy").
- Trigger: `maxLength`/`minLength`/`maxItems`/`minItems` at or above 2^63 (e.g. `maxLength: 9223372036854775807`, which float64 rounds up to 2^63, or `18446744073709551615`), or a fractional value.
- Repro (`<scratch>/e2e/v10.yaml`, property `len: {type: string, maxLength: 1e30, minLength: 2.9}`; no diagnostic is printed):
  ```
  $ eidos generate --spec v10.yaml --output out10
  "len": schema.StringAttribute{..., Validators: []validator.String{stringvalidator.LengthBetween(2, -9223372036854775808)}, ...}
  ```

<a id="lex-19"></a>

### LEX-19 Unquoted numeric/boolean-looking text in string positions is typed by the lexer and then rejected or dropped; `info.version: 1.0` is a hard error
- Severity: medium
- Category: gap
- Location: pkg/parser/lexer.go:2213-2260 (`inferScalar`), :926, :1352 (the `openapi`/`swagger` special case shows the problem is known for exactly two keys), pkg/parser/helpers.go:13-23 (`asString` ignores `Raw`)
- Evidence: reproduced     Confidence: confirmed
- What: scalars are typed context-free at lex time; `asString` then fails for anything that looked like a number/bool/null even though the original text is kept in `ScalarNode.Raw`. A YAML library decoding into a string field would keep the text. The lexer special-cases only the root `openapi`/`swagger` keys.
- Trigger: `info.version: 1.0` (ubiquitous in hand-written YAML specs) aborts generation; `title: 2024`, `operationId: 1234`, `tags: [2024]`, `description: 123`, `pattern: 123` are dropped with a warning that names a Go type and no location; numeric-looking members of a string enum vanish from the generated validator with no diagnostic at all.
- Repro:
  ```
  $ sed 's/  version: 1.0.0/  version: 1.0/' base.yaml > v10b.yaml; eidos generate --spec v10b.yaml --dry-run
  warning: version has unexpected type: expected string, got *parser.ScalarNode
  error: Missing required field: info.version is required.
  error: Type mismatch: info.version must be a string, got non-string scalar
  spec cannot be generated: the provider IR contains error diagnostics (see above)
  ```
  `name: {type: string, enum: [1.10, 007, 1e3, off, 0x1F, v2]}` (`v10.yaml`) → no diagnostic, generated `stringvalidator.OneOf("off", "0x1F", "v2")` (three members silently missing; the drop itself happens downstream of the lexer, in the converter/transformer).
- Also observed as: [ADV-14](e2e-adversarial.md#adv-14).

<a id="lex-20"></a>

### LEX-20 `MaxMemoryBytes` is only checked after the lexer has built the whole AST; a 10 MiB input retains ~0.5–0.7 GiB
- Severity: medium
- Category: security
- Location: pkg/parser/limits.go:24-30, :142-177 (`estimateNodeMemory`, used by the converters at v2.go:36 / v30.go:196 / v31.go:45 — i.e. post-lex); pkg/parser/lexer.go:665-679 (`splitLines`), whole YAML/JSON loaders (no size/node accounting)
- Evidence: reproduced     Confidence: confirmed
- What: `Limits.MaxMemoryBytes` (default 256 MiB) is described as a guardrail "against pathological input", but nothing in the lexer consults it. The budget is first charged in `ConvertV*` via `estimateNodeMemory(root)`, after the complete node tree (and, for YAML, a `[]yamlLine` copy of the input) has already been allocated. The alias path got its own in-lexer cap for exactly this reason (comment at lexer.go:605-609); ordinary content has none.
- Trigger: an input at the API's own 10 MiB body limit made of minimal tokens. The estimate that would have tripped the 256 MiB budget is 260–710 MiB, but by then the memory is already in use; a few concurrent requests exhaust a typical container.
- Repro (throwaway test `zz_mem_test.go`, `loadYAML`/`loadJSON` on 10 MiB inputs; HeapAlloc delta after GC = retained, TotalAlloc delta = allocated):
  ```
  yaml '-' lines     in=10.0MiB  retained=480.8MiB  totalAlloc=2125.4MiB  estimate=540.0MiB  11.5s
  yaml 'a:' lines    in=10.0MiB  retained=690.6MiB  totalAlloc=1906.6MiB  estimate=710.0MiB  13.0s
  json [0,0,...]     in=10.0MiB  retained=480.8MiB  totalAlloc= 813.3MiB  estimate=525.0MiB   4.6s
  json [[],[],...]   in=10.0MiB  retained=331.3MiB  totalAlloc= 599.1MiB  estimate=346.7MiB   2.8s
  ```

<a id="lex-21"></a>

### LEX-21 `nodeFloat` re-parses string scalars, re-admitting `NaN`/`Inf` (which `inferScalar` deliberately keeps as strings) and quoted numbers
- Severity: low
- Category: bug
- Location: pkg/parser/helpers.go:71-74 (`nodeFloat` string case), contrast pkg/parser/lexer.go:2246-2256 (`inferScalar`, L-76)
- Evidence: reproduced     Confidence: confirmed
- What: `inferScalar` returns `NaN`/`Inf`/`Infinity` tokens as strings so no non-finite float enters the AST. `nodeFloat` then undoes that with `strconv.ParseFloat(v, 64)` on string values ("best-effort coercion", no diagnostic), so non-finite floats reach `Schema.Maximum/Minimum` and, through `nodeInt`, the size bounds. The same path silently turns a quoted `"5"` into the number 5.
- Trigger: numeric keywords written as `Infinity`, `-inf`, `NaN` (seen in specs converted from JSON-Schema-like sources).
- Repro (`<scratch>/e2e/v13.yaml`; `eidos generate` exits 0 with no diagnostic):
  ```yaml
  age:   {type: integer, format: int64, minimum: -inf, maximum: Infinity}
  score: {type: number, maximum: NaN, minimum: "5"}
  nm:    {type: string, maxLength: Inf, minLength: nan}
  ```
  ```
  "age":   ... int64validator.Between(math.Inf(-1), math.Inf(1))        // float64 passed to an int64 parameter: does not compile
  "score": ... float64validator.Between(5, math.NaN())
  "nm":    ... stringvalidator.LengthBetween(-9223372036854775808, -9223372036854775808)
  ```

<a id="lex-22"></a>

### LEX-22 Lexer tests pin non-YAML behavior and there is no differential or fuzz test for the hand-written YAML parser
- Severity: medium
- Category: tests
- Location: pkg/parser/lexer_test.go:407-413 (`TestYAMLUnquotedColonKeyRejected`), pkg/parser/coverage_yaml_test.go:22-32 (`TestYAMLMappingInvalidEntry`); whole `pkg/parser/*_test.go` (no `func Fuzz…`, no comparison against `gopkg.in/yaml.v3` although it is already a module dependency); `test/specs/*.yaml`
- Evidence: read-only (tests) + reproduced (the behaviors they pin)     Confidence: confirmed
- What: `TestYAMLUnquotedColonKeyRejected` asserts that `http://schema.org: value` is an error and `TestYAMLMappingInvalidEntry` asserts that `a:b` is an error; both are valid YAML (yaml.v3: `{"http://schema.org":"value"}` and the scalar `"a:b"`), so the suite locks in the colon-in-key bug above. The remaining lexer tests are hand-picked snippets written against the implementation ("coverage_*_test.go" drive specific branches); nothing checks the lexer against a reference YAML implementation or against real-world documents, and the reference corpus in `test/specs/` avoids every construct that fails (e.g. `oauth2-security.yaml` uses scopes `read:`/`write:` rather than `read:pets:`). A 150-line throwaway differential test found every YAML finding in this report in minutes, and half of a small real-world corpus fails to load.
- Trigger: n/a (test gap). Suggested guard: a table/differential test against yaml.v3 plus a `testing.F` fuzz target asserting "no panic, and if both parsers accept, trees are equal".

<a id="lex-23"></a>

### LEX-23 Doc comments attached to the wrong functions; package doc contradicts the code
- Severity: low
- Category: maintainability
- Location: pkg/parser/lexer.go:1705-1717 (the `foldPlainScalarContinuation` doc block sits on `isCompleteQuotedScalar`; the real function at :2025 has none), :2121-2136 (the `splitMapping` doc block sits on `atScalarStart`; `splitMapping` at :2138 has none), :18-21 (package doc says only keys with "colon followed by whitespace" are rejected; `isValidYAMLKey` rejects any colon), :34-35 vs flow.go (doc says inline flow collections work; trailing commas etc. silently become strings), pkg/parser/helpers.go:38-40 (`nodeFloat` "handles int64/uint64 ... so that large integer values from YAML/JSON do not wrap" — the lexer never produces integer types)
- Evidence: read-only     Confidence: confirmed
- What: the two misplaced comment blocks make godoc/IDE hover describe the wrong function; the stale claims hide real limitations from a reader deciding whether the lexer is safe for a given input.

<a id="lex-24"></a>

### LEX-24 Cross-scope note: MCP tools parse the same YAML spec with yaml.v3 when a `config` is supplied, and with the in-house lexer otherwise
- Severity: low
- Category: maintainability
- Location: pkg/mcp/tools.go:855-864 (`mergeConfigIntoSpec`), :874-902 (`decodeSpecMap` → `yamlToMap` → `yaml.Unmarshal`), vs pkg/api/handler.go:375-412 (`loadRequestBody` → `parser.LoadFileAsYAML`)
- Evidence: read-only (not executed)     Confidence: likely
- What: `mergeConfigIntoSpec` decodes a YAML spec with yaml.v3 and re-serializes it as JSON before the validate pipeline runs, so every divergence listed in this report (merge keys, colon keys, `key: # comment`, multi-line flow, tags, trailing commas) is applied with yaml.v3 semantics on that path and with in-house semantics on every other path. The same spec can therefore load in an MCP call that passes `config` and fail (or decode differently) in `eidos generate`. Outside my scope; recorded because it shows the two parsers are already in use side by side.

<a id="lex-25"></a>

### LEX-25 Tabs are accepted as indentation and several invalid YAML documents are accepted with invented values
- Severity: low
- Category: robustness
- Location: pkg/parser/lexer.go:672-678 (`splitLines` counts `'\t'` as one indentation column), :1376-1404 (`parseScalarBlock`), :2138-2170 (`splitMapping`), :2213-2233 (`inferScalar`)
- Evidence: reproduced     Confidence: confirmed
- What: YAML forbids tabs for indentation; here a tab counts as one column, so tab/space-mixed files nest by byte count instead of failing. Other malformed input is accepted and given a made-up value instead of an error, so a typo in a spec is not reported at the line where it is.
- Repro (ours vs yaml.v3):
  - `"\ta: 1"` → ours `{"a":1}` — ref error `found character that cannot start any token`
  - `"a:\n\tb: 1"` → ours `{"a":{"b":1}}` — ref error
  - `a: 'x' 'y'` → ours `{"a":"x' 'y"}` — ref error `did not find expected key`
  - `"garbage\na: 1"` → ours the root *string* `"garbage\na: 1"` — ref error `mapping values are not allowed in this context`
  - `a: [a, b]c` → ours `{"a":"[a, b]c"}` — ref error
  - `key with # hash: 1` → ours `{"key with # hash":1}` — ref: the scalar `key with` (rest is a comment)
  - `&anc: 1` / `!bang: 1` → ours keys `"&anc"` / `"!bang"` (anchor/tag on a key is not recognized)
  - `"-a: 1\n-: 2\n- : 3"` → ours a mapping with keys `-a`, `-`, `-` — ref error

<a id="lex-26"></a>

### LEX-26 Block-scalar edge cases differ from YAML (keep-chomping at EOF, whitespace-only lines, leading blank lines, tab-indented content)
- Severity: low
- Category: bug
- Location: pkg/parser/lexer.go:1618-1639 (`parseBlockScalarContent`: `strings.TrimSpace(l.raw) == ""` → `""`), :1646-1667 (`blockScalarValue`), :1673-1703 (`foldBlockLines`), :672 (`strings.Split(text, "\n")` yields a phantom last line)
- Evidence: reproduced     Confidence: confirmed
- What / Repro (ours vs yaml.v3):
  - `"a: |+\n  line1\n"` (file ends there) → ours `"line1\n\n"` — ref `"line1\n"` (the empty element after the final `\n` is counted as a trailing blank line)
  - `"a: |+\n\nb: 1\n"` → ours `{"a":"","b":1}` — ref `{"a":"\n","b":1}`
  - `"a: |\n  x\n    \n  y\n"` → ours `"x\n\ny\n"` — ref `"x\n  \ny\n"` (extra spaces of a whitespace-only line are dropped)
  - `"a: >\n\n  x\n  y\n"` → ours `"x y\n"` — ref `"\nx y\n"` (leading blank line dropped)
  - `"a: |\n\ttabbed\n"` → ours `"tabbed\n"` — ref error (tab used as indentation)
  Impact is limited to description/example text.

<a id="lex-27"></a>

### LEX-27 Plain-scalar continuation is rejected when the first line types as a number/bool/null; an anchor on its own line is not recognized
- Severity: low
- Category: bug
- Location: pkg/parser/lexer.go:1508-1518 (`parseValueAfterColon`: continuation only `if strVal, isStr := s.Value.(string)`), :1489-1491 (anchors only recognized inline after the colon)
- Evidence: reproduced     Confidence: confirmed
- Repro (ours vs yaml.v3):
  - `"a: 1\n  continued\n"` → ours `t.yaml:2:3: wrong indentation in mapping` — ref `{"a":"1 continued"}` (same for a first line of `true` / `null`); e.g. a wrapped `description: 404\n  not found`.
  - `"a:\n  &anc\n  b: 1\nc: *anc\n"` → ours `t.yaml:4:1: unknown YAML alias *anc (no matching &anc anchor)` — ref `{"a":{"b":1},"c":{"b":1}}`

<a id="lex-28"></a>

### LEX-28 Sequence-item / explicit-key sibling merge silently discards a block that is not a mapping
- Severity: low
- Category: silent-drop
- Location: pkg/parser/lexer.go:1223-1231 (`mergeSequenceMappingEntries`), :907-915 (`parseExplicitKeyValue`)
- Evidence: read-only (the explicit-key instance is reproduced in the Twilio finding above; the sequence-item instance was traced, not run)     Confidence: likely
- What: both merge loops do
  ```go
  extra, next, err := p.parseBlock(j, ...)
  ...
  if extraMap, ok := extra.(*MapNode); ok {
      itemMap.Entries = append(itemMap.Entries, extraMap.Entries...)
  }
  i = next
  ```
  The candidate line only has to satisfy `isMappingLine`, which is also true for `- k: v`; `parseBlock` then returns a `*SequenceNode`, the type assertion fails, and the consumed lines are dropped with no error.
- Trigger (expected, not executed): `"- a: 1\n   - b: 2\n"` → `[{"a":1}]` with the second line swallowed (yaml.v3 rejects the document).

<a id="lex-29"></a>

### LEX-29 Nil map keys are guarded in some helpers and dereferenced in others
- Severity: low
- Category: robustness
- Location: pkg/parser/limits.go:163-165 (`estimateNodeMemoryAt(e.Key, …)` — a nil `*ScalarNode` becomes a non-nil `Node` interface, passes the `n == nil` check and is dereferenced at :175 `len(v.Raw)`), pkg/parser/lexer.go:2016 (`cloneNode`: `key := *e.Key`); contrast pkg/parser/helpers.go:171 (`forEachEntry`: `if e.Key == nil { continue }`) and pkg/parser/version.go:229 (`findMapEntry` nil guard)
- Evidence: read-only     Confidence: likely
- What: the lexer itself never emits a nil key (28,500 fuzzed inputs produced no panic), but `MapNode`/`MapEntry` are exported and half of the helpers defensively treat `Key == nil` as possible. For a programmatically built tree `ConvertV2/V30/V31` would panic in `estimateNodeMemory` before any diagnostic is produced.

<a id="lex-30"></a>

### LEX-30 `findMapEntry` and `forEachEntry` disagree on non-string keys from flow mappings
- Severity: low
- Category: bug
- Location: pkg/parser/version.go:228-231 (`m.Entries[i].Key.Value == key`), pkg/parser/helpers.go:174-180 (`forEachEntry` falls back to `Key.Raw`), pkg/parser/flow.go:230-238 (`parseKey` runs `inferScalar` on plain flow keys)
- Evidence: read-only (lexer output reproduced: `a: {200: ok, 404: nf}` yields keys with `Value` float64(200) and `Raw` "200"; the lookup mismatch was not executed)     Confidence: likely
- What: block-mapping keys are always strings, but plain keys inside a flow mapping are type-inferred. `forEachEntry` (used by the converters) recovers them through `Raw`, so `responses: {200: {...}}` converts; `findMapEntry` (used for pointer-style lookups, e.g. `$ref` resolution and `DetectVersion`) compares the typed value with a string and never matches such an entry. The converted `Spec` and reference resolution can therefore disagree about the same document (the situation the H-2 comment in `findMapEntry` set out to remove).

<a id="lex-31"></a>

### LEX-31 YAML nesting-depth error carries no line/column; JSON number `1e400` silently becomes a string
- Severity: low
- Category: robustness
- Location: pkg/parser/lexer.go:653-659 (`enterBlock`: `fmt.Errorf("%s: %w (%d)", p.file, …)`; the JSON and flow equivalents at :261-264 and flow.go:75-78 include line:col), :2246-2259 (`inferScalar`: a `ParseFloat` range error falls through to `return s, nil`) with :469-484 (`parseLiteral` accepts it because `isValidJSONNumber` passes)
- Evidence: reproduced     Confidence: confirmed
- Repro: 5000-level block nesting → `d.yaml: document exceeds maximum nesting depth (1000)` (no position; the JSON form reports `d.json:1:1001: …`). `{"a":1e400}` → ours `{"a":"1e400"}` (a JSON number turned into a string) — `encoding/json`: `cannot unmarshal number 1e400 into Go value of type float64`.

<a id="lex-32"></a>

### LEX-32 `spec.go` JSON (un)marshalers have no production caller and the model cannot represent some declared values
- Severity: low
- Category: maintainability
- Location: pkg/parser/spec.go:571-1148 (`marshalWithExtensions`, `unmarshalExtensions`, 22 `MarshalJSON`/`UnmarshalJSON` pairs), :413-459 (`SecurityRequirement` (un)marshal), :501-502, :517-518 (`MaxProperties`, `MinProperties`, `MinContains`, `MaxContains` are plain `int` with `omitempty`)
- Evidence: read-only (grep for `json.Marshal`/`Unmarshal` of parser types in `pkg/` and `cmd/` outside `_test.go` found none; behavior not executed)     Confidence: likely
- What: about 580 lines of round-trip code are exercised only by `spec_roundtrip_test.go`. Reading it shows it is lossy in ways those tests would not notice: `Extensions`/`localRefs` aside, a security scheme literally named `sourceLocation` is swallowed by `SecurityRequirement.UnmarshalJSON` (`if k == "sourceLocation" { continue }`), `Schema.Type` comes back as `[]any` instead of `[]string`, and `null` values of `default`/`const`/`example` are indistinguishable from absent. Independently of JSON, G39 made the numeric/size bounds pointers "so a declared bound of 0 is distinct from an absent one" but left `MaxProperties`, `MinProperties`, `MinContains` and `MaxContains` as plain ints, so `maxProperties: 0` / `minContains: 0` / `maxContains: 0` (all meaningful in JSON Schema) cannot be told from "not declared".
- Duplicate of: [ARCH-02](../AUDIT_FINDINGS.md#arch-02) — same root cause; kept here for its additional evidence, not counted separately.

<a id="lex-33"></a>

### LEX-33 `WithLimits` is never called outside tests, so parser limits are not configurable
- Severity: low
- Category: gap
- Location: pkg/parser/limits.go:106-122 (`ConvertOption`, `WithLimits`, `defaultConvertConfig`); callers `ConvertV2/V30/V31` are invoked without options from pkg/api
- Evidence: read-only (grep: the only non-test references to `WithLimits`/`DefaultLimits` are inside limits.go and ref_file.go:425)     Confidence: likely
- What: `Limits` documents `MaxDepth`/`MaxMemoryBytes` as caller-tunable ("A value of zero disables …"), but no CLI flag, `generator.yaml` key, API or MCP parameter reaches `WithLimits`; every production parse uses the hard-coded defaults, and the lexer's own caps (`maxNestingDepth`, `maxAliasExpansions`, `maxAliasExpansionBytes`) are unexported constants. A user with a legitimately huge spec that trips the 256 MiB estimate (see the memory finding: a 10 MiB input can estimate at 260–710 MiB) has no way to raise it.


## Not reviewed in this area

- **Read in full:** `lexer.go` (all 2384 lines), `flow.go`, `spec.go`, `helpers.go`, `version.go`, `limits.go`, `doc.go`.
- **Read but not exercised:**
  - `spec.go` JSON round-trip (`MarshalJSON`/`UnmarshalJSON`, `Callback`, `SecurityRequirement`, `coerceAnySchema`): no experiment was run; the finding above is from reading and grep only.
  - `limits.go` `Budget.Enter/Leave/Account` accounting during 3.x conversion (only the pre-conversion `estimateNodeMemory` charge was measured).
  - `helpers.go` `nodeToNative`/`nodeExtensions` on unusual trees (non-string keys, nil values) beyond the fuzz run.
- **Lexer areas not probed (or only by the fuzz run):** NUL bytes and invalid UTF-8 inside YAML scalars; lone `\r`, NEL/U+2028 line breaks and non-ASCII whitespace; anchors/aliases inside flow collections beyond one case; `\x`/`\U` escapes beyond the happy path; very long single lines other than the anchor chain; `parseVersionScalar` beyond the version probes listed.
- **Not run end-to-end:** the DoS and memory measurements were taken at `loadYAML`/`loadJSON` level, not through a live `eidos api` server or MCP session; the arm64 result of `nodeInt` was not executed (amd64 only); the "sibling merge discards a sequence" and `findMapEntry` mismatch leads were traced by reading only.
- **Fuzzing was shallow:** mutation-based over the repo's 19 reference specs, 1,500 iterations each, not coverage-guided; JSON inputs were not fuzzed.
- **Out of scope by assignment (not audited):** `v2.go`, `v30.go`, `v31.go`, `validate.go`, `circular.go`, `ref_file.go`, `ref_local.go`; `pkg/api` and `pkg/mcp` were only read where the loaders are called.

**Reusable scratch artifacts**

Scratch dir: `$S/work/parser-lexer` (below: `$W`). The harness lives in a scratch copy of the repo, `$W/repo/pkg/parser/zz_*_test.go` (package `parser`, so it can call `loadYAML`/`loadJSON`). Run from `$W/repo` after `source …/scratchpad/env.sh`:

- `ZZ_CASES=$W/cases go test -v -count=1 -run TestZZDiffCases ./pkg/parser` — in-house lexer vs yaml.v3 over case files (cases separated by a line `#====`); prints only differences (`ZZ_VERBOSE=1` prints all). Case sets: `$W/cases` (scalars, block scalars, quoting, flow, anchors, keys, multi-document, misc), `$W/cases2` (realistic OpenAPI snippets), `$W/cases3` (explicit keys). Saved output: `$W/diff_out.txt`, `$W/diff_out2.txt`.
- `ZZ_REAL=$W/real go test -v -count=1 -run TestZZReal ./pkg/parser` — same comparison over the 18 downloaded public specs in `$W/real`, with per-path diffs and timings.
- `go test -v -count=1 -run TestZZJSON ./pkg/parser` — JSON loader vs `encoding/json`.
- `ZZ_OUT=$W/fuzzout ZZ_ITERS=1500 go test -v -count=1 -run TestZZFuzz ./pkg/parser` — mutation fuzz with panic capture and a 10 s hang watchdog.
- `go test -v -count=1 -timeout 100s -run TestZZDoS ./pkg/parser` (quadratic-time cases; the two slowest groups are currently disabled in the file by empty size lists), `-run TestZZMem` (10 MiB amplification), `-run TestZZDeep` (depth guards; its 100,000-level block case builds a ~5 GB string and must be removed first), `-run TestZZLoc` (source locations).
- End-to-end specs and generated output: `$W/e2e` (`base.yaml` baseline; `v1`/`v1b`/`v2` comment after key, `v3` scopes, `v5`/`v5b` merge keys, `v6`/`v6b` duplicates, `v7`/`v7b` trailing comma, `v9` tag, `v10`/`v10b` typing, `v11`/`v11b`/`v11.json` large integers with `out11` build failure, `v12` 3.1 boolean schemas, `v13` NaN/Inf, `bom.json`).
