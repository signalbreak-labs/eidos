# Audit findings — Generator — schema mapping, validators, JSON conversion, `astgen`

Part of the [Eidos audit register](../AUDIT_FINDINGS.md) (summary, index and cross-cutting findings live there). Tracking only — nothing here has been fixed.

- Scope: `pkg/generator/internal/schema/`, `pkg/generator/astgen/`, `pkg/generator/internal/naming/`
- Review status: complete (two reviewers)
- Lead check: The critical code-injection finding was independently reproduced with a harmless payload (generation exits 0, the provider builds with the injected `init`); the union round-trip failure was re-run; the RE2-pattern abort was independently reproduced.
- Findings: 14 (plus 3 recorded here that duplicate a finding in another area)

Paths such as `$S/...` and `$W/...` in reproductions are the reviewer's throwaway work directories, not part of the repository; the triggering spec fragment and the observed output are quoted inline.

## Reviewer's method notes

Findings are listed in the order they were found, not by severity.

All repros use the prebuilt CLI and a minimal single-resource spec. The shared skeleton
(`mkspec` in `<scratch>/mkspec.sh`, scratch = `.../scratchpad/work/gen-schema`) is an OpenAPI 3.1
spec with `POST /widgets`, `GET|PUT|DELETE /widgets/{id}` all using
`#/components/schemas/Widget` (`required: [name]`, `id` readOnly string, `name` string) plus the
extra properties shown in each finding. Build check = `GOFLAGS=-mod=mod go mod tidy && go build ./... && go vet ./...`
in the generated output (`<scratch>/gen.sh <name>`).

Not re-reported here (already recorded by other reviewers / the coordinator): dead `mapper.go` +
`model.go`; `json_convert.go` emitted through `text/template`; nested null/unknown sent as JSON
null; top-level-only null-defaulting; int64-limit bounds emitted as float literals;
dependentRequired/patternProperties never reaching the IR; duplicate map keys after
sanitization; non-ASCII property names.

## Findings

<a id="sch-01"></a>

### SCH-01 Non-string element enum plus a size bound emits an unused `stringvalidator` import (provider does not compile)
- Severity: high
- Category: bug
- Location: pkg/generator/internal/schema/standard_validators.go:105-110 (`StandardValidatorPackages`) vs :247-261 (`collectionStandardValidatorExprs`)
- Evidence: reproduced     Confidence: confirmed
- What: the import-gating helper and the expression builder use different conditions. The builder only emits `ValueStringsAre(stringvalidator.OneOf(...))` when `elem.Type == ir.TypeString && len(elem.EnumValues) > 0`; the import helper adds `stringvalidator` whenever `len(attr.Schema.EnumValues) == 0` and `len(elem.EnumValues) > 0`, with no element-type check:
  ```go
  if (kind == "List" || kind == "Set" || kind == "Map") && len(attr.Schema.EnumValues) == 0 {
      elem := collectionElementSchema(attr.Schema)
      if elem != nil && len(elem.EnumValues) > 0 {
          add("stringvalidator")
  ```
  The helper is only consulted when at least one expr exists, so the trigger is a collection that has a size bound (so an expr exists) and a non-string element enum. The inverse mismatch also exists by reading: an array-level `enum` (`attr.Schema.EnumValues` non-empty) on a list of enum strings emits the `stringvalidator.OneOf` call but skips the import (not reproduced).
- Trigger: `type: array, minItems: 1, items: {type: integer, enum: [1,2,3]}` on a managed-resource request property.
- Repro: property
  ```yaml
        levels:
          type: array
          minItems: 1
          items:
            type: integer
            enum: [1, 2, 3]
  ```
  `eidos generate --spec spec.yaml --output out` exits 0, then `go build ./...`:
  ```
  internal/provider/resource_widget.go:15:2: "github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator" imported and not used
  ```
  (scratch: `intlistenum/`)

<a id="sch-02"></a>

### SCH-02 A fractional `minimum`/`maximum` on an integer schema emits a float literal into `int64validator` (provider does not compile)
- Severity: medium
- Category: bug
- Location: pkg/generator/internal/schema/standard_validators.go:172-182 (`intStandardValidatorExprs`), :305-314 (`boundArg`)
- Evidence: reproduced     Confidence: confirmed
- What: `boundArg` falls back to `astgen.FloatLit(f)` for any non-integral bound, and `intStandardValidatorExprs` passes it straight to `int64validator.Between/AtLeast/AtMost`. The custom-validator path guards the same situation (`validateIntBound` in validators.go:1343 for exclusive bounds / multipleOf) but the inclusive-bound path has no guard, so the two paths disagree: one aborts generation, the other emits Go that cannot compile. (Distinct from the already-recorded int64-limit case: here the bound is small and legal JSON Schema, e.g. `minimum: 0.5` meaning ">= 1".)
- Trigger: `type: integer, minimum: 1.5`.
- Repro: property `frac_min: {type: integer, minimum: 1.5}`; generation exits 0; `go build ./...`:
  ```
  internal/provider/resource_widget.go:49:242: cannot use 1.5 (untyped float constant) as int64 value in argument to int64validator.AtLeast (truncated)
  ```
  (scratch: `fracmin/`)
- Duplicate of: [XFC-07](transformer-core.md#xfc-07) — same root cause; kept here for its additional evidence, not counted separately.

<a id="sch-03"></a>

### SCH-03 One RE2-incompatible `pattern` (or fractional integer multipleOf/exclusive bound) aborts the whole generation; `--dry-run` reports success and the error names no attribute
- Severity: high
- Category: robustness
- Location: pkg/generator/internal/schema/standard_validators.go:144-147 (`stringStandardValidatorExprs`); pkg/generator/internal/schema/validators.go:1343-1359 (`validateIntBound`, `validatePatternProperties`); recovery in pkg/generator/harness.go:169-180
- Evidence: reproduced     Confidence: confirmed
- What: OpenAPI `pattern` is ECMA-262; the generator compiles it with Go `regexp` (RE2) and panics on failure:
  ```go
  if _, err := regexp.Compile(s.Pattern); err != nil {
      panic(fmt.Errorf("%w: invalid pattern %q: %w", ErrInvalidValidatorConstraint, s.Pattern, err))
  }
  ```
  Because the harness renders all-or-nothing, a single lookahead/backreference/`\uXXXX` pattern anywhere in a managed-resource or provider-config schema makes `eidos generate --output` fail with exit 1 and write nothing. Lookaheads are common in real specs (password/slug rules). There is no documented escape hatch (docs/usage.md and PROJECT_DESIGN.md never mention RE2; usage.md:1360 lists `pattern` as "carried end to end"), the message does not say which resource property carries the pattern (only the file being rendered), the sentinel text is duplicated ("invalid validator constraint: invalid validator constraint: ..."), and `--dry-run` on the same spec exits 0 with no diagnostic, so the dry run does not predict the failure. A fail-loud Warning that skips the one validator (as is done for other unrepresentable constructs) would keep the provider generatable. Same behaviour for `type: integer, multipleOf: 0.5` (legal JSON Schema, satisfied by every integer).
- Trigger: any string property on a managed resource with e.g. `pattern: '^(?!internal-)[a-z]+$'`.
- Repro:
  ```
  $ eidos generate --spec badpat/spec.yaml --output badpat/out ; echo $?
  generation failed: write generated files: render "internal/provider/resource_widget.go": invalid validator constraint: invalid validator constraint: invalid pattern "^(?!internal-)[a-z]+$": error parsing regexp: invalid or unsupported Perl syntax: `(?!`
  1
  $ eidos generate --spec badpat/spec.yaml --dry-run ; echo $?      # no warning about the pattern
  Eidos dry-run summary for provider "t-api" ...
  0
  $ eidos generate --spec fracmult/spec.yaml --output fracmult/out   # n: {type: integer, multipleOf: 0.5}
  generation failed: write generated files: render "internal/provider/resource_widget.go": invalid validator constraint: invalid validator constraint: non-integer bound 0.5 for multiple_of on integer schema would be silently truncated
  ```
- Also observed as: [ADV-03](e2e-adversarial.md#adv-03).

<a id="sch-04"></a>

### SCH-04 `minLength`/`maxLength` are enforced in bytes, not characters
- Severity: medium
- Category: bug
- Location: pkg/generator/internal/schema/standard_validators.go:135-143 (`stringStandardValidatorExprs`)
- Evidence: read-only (framework-validators source checked)     Confidence: confirmed
- What: the generator emits `stringvalidator.LengthBetween/LengthAtLeast/LengthAtMost`. In terraform-plugin-framework-validators v0.19.0 (the pinned version) these compare `len(value)` (bytes): `stringvalidator/length_at_most.go:55: if l := len(value); l > v.maxLength`. JSON Schema `minLength`/`maxLength` count Unicode characters; the library ships `UTF8LengthBetween/UTF8LengthAtLeast/UTF8LengthAtMost` for exactly that.
- Trigger: `maxLength: 5` and a practitioner value such as `"héllo"` (5 characters, 6 bytes) or any CJK/emoji text: the plan fails with "string length must be at most 5" although the API accepts the value. Conversely `minLength: 4` accepts `"日本"` (2 characters, 6 bytes).
- Repro: `uni_len: {type: string, maxLength: 5}` generates `Validators: []validator.String{stringvalidator.LengthAtMost(5)}` (scratch: `misc1/`).

<a id="sch-05"></a>

### SCH-05 `const` on integer / number / boolean properties is silently dropped
- Severity: low
- Category: silent-drop
- Location: pkg/generator/internal/schema/standard_validators.go:130-134 (string-only `s.Const` handling), :161-226 (`intStandardValidatorExprs`, `floatStandardValidatorExprs`, `boolStandardValidatorExprs` never read `s.Const`)
- Evidence: reproduced     Confidence: confirmed
- What: only `stringStandardValidatorExprs` looks at `s.Const`. PROJECT_DESIGN.md §23.1 (G39 row) and §23.2 describe "enum/const `OneOf`" generically and usage.md:1360 lists `const` as carried end to end; no diagnostic is emitted for the dropped constraint.
- Trigger: `int_const: {type: integer, const: 5}`, `bool_const: {type: boolean, const: true}`.
- Repro (scratch `misc1/`): generated attributes carry no validator while the enum forms do:
  ```
  "int_const": schema.Int64Attribute{Optional: true, Computed: true}
  "bool_const": schema.BoolAttribute{Optional: true, Computed: true}
  "yaml_int_enum": schema.Int64Attribute{..., Validators: []validator.Int64{int64validator.OneOf(1, 2, 3)}}
  ```

<a id="sch-06"></a>

### SCH-06 Collection element constraints other than a string enum are silently dropped
- Severity: low
- Category: silent-drop
- Location: pkg/generator/internal/schema/standard_validators.go:233-263 (`collectionStandardValidatorExprs`)
- Evidence: reproduced     Confidence: confirmed
- What: for List/Set/Map attributes only the collection size and a string-element `enum` are rendered. Element `pattern`, `minLength`/`maxLength`, `minimum`/`maximum`, exclusive bounds, `multipleOf`, and integer/number element enums produce no validator (the library has `ValueStringsAre`/`ValueInt64sAre`/`ValueFloat64sAre` for all of them) and no diagnostic. The docs only say string element enums are supported; nothing says the rest is dropped. `collectSchemaValidatorNeeds` (validators.go:131-133) still recurses into the element and emits the custom `Int64ExclusiveMinimumValidator` etc. helpers into `validators.go` for such elements even though nothing references them.
- Trigger / Repro (scratch `misc1/`): `elem_pattern: {type: array, items: {type: string, pattern: '^[a-z]+$', maxLength: 3}}` generates `"elem_pattern": schema.ListAttribute{Optional: true, Computed: true, ElementType: types.StringType}`; `int_list_enum` (integer element enum) generates only `listvalidator.SizeAtLeast(1)`.

<a id="sch-07"></a>

### SCH-07 (cross-scope, parser) An unparseable numeric bound becomes a `0` bound and is emitted as a real validator
- Severity: medium
- Category: bug
- Location: pkg/parser/v30.go:90-96 (`scalarFloatPtr`; same shape in `scalarIntPtr` and pkg/parser/v2.go:1567 `v2ScalarFloatPtr`) feeding pkg/generator/internal/schema/standard_validators.go:199-209
- Evidence: reproduced     Confidence: confirmed
- What: `scalarFloatPtr` returns `&v` even when `scalarFloat` reported a type mismatch, so the IR carries a declared bound of `0`. The validator emitter cannot tell it from a real `maximum: 0`.
- Trigger: `num_inf: {type: number, maximum: .inf}` (also any non-numeric scalar such as `maximum: unlimited`).
- Repro (scratch `misc1/`): generation prints `warning: maximum has unexpected type: expected number, got *parser.ScalarNode` and emits `"num_inf": schema.Float64Attribute{..., Validators: []validator.Float64{float64validator.AtMost(0)}}` — every positive value is rejected at plan time.


---

_Findings below appended by a second reviewer (scratch: `.../scratchpad/work/gen-schema-2`, same `mkspec`/`gen.sh` skeleton)._

<a id="sch-08"></a>

### SCH-08 A backtick in a spec property name injects arbitrary Go code into the generated provider (struct-tag breakout)
- Severity: critical
- Category: security
- Location: pkg/generator/astgen/astgen.go:551-559 (`Field`: ``f.Tag = &ast.BasicLit{Kind: token.STRING, Value: fmt.Sprintf("`%s`", tag)}``); pkg/generator/provider.go:1556-1565 (`modelFieldTags`: `tags += fmt.Sprintf(" json:%q", attr.WireName)`); same pattern for `jsonpath:%q` (WirePath)
- Evidence: reproduced     Confidence: confirmed
- What: the struct tag is wrapped in a raw (backtick) string literal, and the raw OpenAPI property name (`WireName`) is placed inside it with `%q`. `%q` escapes `"`, `\` and control characters but not backticks, and neither the parser, transformer nor astgen rejects a backtick in a property name. A property name containing `` ` `` closes the raw string early; everything after it is parsed as Go. Because `go/format` happily re-parses the result, astgen's "only via go/ast" guarantee does not hold: `ast.BasicLit.Value` is emitted verbatim. Explicit `;` separators avoid the need for newlines (which `%q` would escape). The injected code compiles into the provider binary and runs on provider start-up (and in `go test`, `go generate`, and for anyone who builds the generated repo). Only `go vet` notices (structtag check), and the generator itself exits 0 with no diagnostic. A spec author (or anyone who can alter a fetched remote spec, see `pkg/specsource`) gets code execution on the machine of whoever generates and builds/tests the provider and in every Terraform run that uses it.
- Trigger: any object property whose name contains a backtick, e.g. a crafted one:
  ```yaml
        'x` ; } ; func init() { panic(1) } ; type Injected struct { Z int `':
          type: string
  ```
- Repro (scratch `gen-schema-2/inject/`): `eidos generate --spec spec.yaml --output out` → exit 0; `go build ./...` → exit 0; generated `internal/provider/resource_widget.go`:
  ```go
  type WidgetResourceModel struct {
  	...
  	XFuncInitPanic1TypeInjectedStructZInt types.String `tfsdk:"x_func_init_panic_1_type_injected_struct_z_int" json:"x`
  }

  func init() { panic(1) }

  type Injected struct {
  	Z int `"`
  }
  ```
  `go test ./internal/provider/` → `panic: 1 ... provider.init.0() .../resource_widget.go:40`. `go vet` only reports `struct field tag ... not compatible with reflect.StructTag.Get`. Any statement can replace `panic(1)` (the file already imports `net/http`, `os`-free payloads such as `http.Get(...)` work). A non-malicious property name with a single backtick instead makes generation fail with a format error (all-or-nothing).

<a id="sch-09"></a>

### SCH-09 oneOf/anyOf union values do not round-trip: the decoder picks the first alternative that accepts the JSON, not the one the practitioner set ("inconsistent result after apply")
- Severity: high
- Category: bug
- Location: pkg/generator/internal/schema/json_convert.go:629-669 (`jsonToUnion`), :674-716 (`unionAlternativeAccepts`), :606-622 (`unionToJSON`)
- Evidence: reproduced     Confidence: confirmed
- What: `unionToJSON` sends only the chosen alternative's bare value, discarding which alternative it was. On the way back `jsonToUnion` sets the *first* alternative in spec order that accepts the JSON value. `unionAlternativeAccepts` makes `Int64` accept any integral `json.Number`, `Float64` accept any number, and (in the non-exact pass) any object alternative accept any object, and with `exact` an object alternative whose keys are a superset of the response's keys. So whenever an earlier alternative also accepts the value, the state moves to a different nested attribute than the configured one: `oneOf: [integer, number]` with `amount = { number = 2 }` comes back as `{ integer = 2, number = null }`; `oneOf: [Cat, Dog]` where the API omits null/unset fields comes back as whichever object alternative is listed first and covers the returned keys. Terraform then rejects the apply because a configured nested value (`amount.number`) changed to null.
- Trigger: `amount: {oneOf: [{type: integer}, {type: number}]}` (generated as `SingleNestedAttribute{"integer": Int64Attribute, "number": Float64Attribute}` + `UnionVariantValidator()`), practitioner configures `amount = { number = 2 }` (any whole number).
- Repro (scratch `gen-schema-2/multi/`, throwaway test `internal/provider/zz_roundtrip_test.go` in the generated output calling the generated `modelToJSONMap` → `json` (UseNumber) → `applyJSONToModel`, exactly what Create/Read do with an echoing API):
  ```
  request body: {"amount":2,"name":"n"}
  before: {"integer":<null>,"number":2.000000}
  after:  {"integer":2,"number":<null>}
  --- FAIL: union value changed across model->JSON->model
  ```
  A disambiguation that prefers the alternative currently set in the prior plan/state (when it still accepts the value) would make it stable.

<a id="sch-10"></a>

### SCH-10 Discriminator with a partial `mapping` rejects the implicit (schema-name) discriminator values at plan time
- Severity: medium
- Category: bug
- Location: pkg/generator/internal/schema/validators.go:1270-1283 (`ObjectValidatorExprs`, allowed = mapping keys only); pkg/transformer/polymorphism.go:183-197 (`ApplyDynamicUnion`: discriminator attribute `EnumValues: stringKeysToAny(union.Discriminator.Mapping)`); pkg/transformer/resource_schema.go:52-56 (mapping copied verbatim, no implicit entries)
- Evidence: reproduced     Confidence: confirmed
- What: OpenAPI 3.x: when `mapping` does not list a variant, the discriminator value for that `$ref` variant is its schema name (implicit mapping); an explicit `mapping` only adds/overrides entries. The generator uses only the explicit `mapping` keys both for `DiscriminatorValidator(...)` and as a `stringvalidator.OneOf(...)` enum on the discriminator attribute, so any variant not named in the mapping becomes unconfigurable. (With no mapping at all, both checks are skipped, so the partial case is strictly worse than the empty one.)
- Trigger:
  ```yaml
        pet:
          oneOf: [{$ref: '#/components/schemas/Cat'}, {$ref: '#/components/schemas/Dog'}]
          discriminator: {propertyName: petType, mapping: {dog: '#/components/schemas/Dog'}}
  ```
- Repro (scratch `gen-schema-2/multi/`): generated schema
  `"pet": schema.SingleNestedAttribute{..., Attributes: {"pet_type": schema.StringAttribute{Required: true, Validators: []validator.String{stringvalidator.OneOf("dog")}}, "meow": ..., "bark": ...}, Validators: []validator.Object{DiscriminatorValidator("pet_type", "dog")}}` — `pet_type = "Cat"` (a valid value per the spec) fails validation twice.

<a id="sch-11"></a>

### SCH-11 `Float64MultipleOfValidator` rejects valid negative multiples and large values, and is a no-op for factors below 1e-9
- Severity: medium
- Category: bug
- Location: pkg/generator/internal/schema/validators.go:412-449 (`generateFloat64MultipleOfValidator`, emitted body)
- Evidence: reproduced (logic replicated verbatim in a standalone program)     Confidence: confirmed
- What: the emitted check is
  ```go
  remainder := math.Mod(value, v.factor)
  if math.Abs(remainder) > 1e-9 && math.Abs(remainder-v.factor) > 1e-9 { error }
  ```
  `math.Mod` keeps the sign of `value`, so for negative values the near-miss remainder is close to `-factor`, and only `remainder-factor` (≈ -2·factor) is tested, never `remainder+factor`. A fixed absolute epsilon also means the check is wrong at both ends of the scale: when `factor < 1e-9` every value passes, and for large values the float rounding of `Mod` exceeds 1e-9 so exact multiples fail.
- Trigger: `step: {type: number, multipleOf: 0.1}` (generates `Float64MultipleOfValidator(0.1)`, scratch `gen-schema-2/multi/`), practitioner sets `step = -0.3` / `-1` / `-0.7`, or `10000000000.5`.
- Repro (scratch `gen-schema-2/mod/main.go`, same expression):
  ```
  value=0.3 factor=0.1 rejected=false
  value=-0.3 factor=0.1 rejected=true
  value=-1 factor=0.1 rejected=true
  value=1.00000000005e+10 factor=0.1 rejected=true
  value=5 factor=1e-10 rejected=false
  ```
  Separately, `multipleOf: 0` / negative is accepted at generation without a diagnostic (OpenAPI requires > 0); zero yields a validator that fails *every* configured value at plan time with "multipleOf factor must not be zero".

<a id="sch-12"></a>

### SCH-12 Integer attributes fail Read/Create when the API returns an integral number in decimal or exponent form (`3.0`, `1e3`)
- Severity: medium
- Category: robustness
- Location: pkg/generator/internal/schema/json_convert.go:344-353 (`jsonToAttrValue`, `types.Int64` case), :684-690 (`unionAlternativeAccepts`)
- Evidence: reproduced (decode path)     Confidence: confirmed
- What: `n.Int64()` is `strconv.ParseInt` on the literal text, so `3.0` or `1e3` yields `expected JSON integer, got "3.0"` and the whole Create/Read fails. JSON Schema defines `type: integer` by value ("any number with a zero fractional part"), and many serializers (JavaScript/Python float paths, Jackson with doubles) emit `1.0`/`1e3` for integral values. Falling back to `n.Float64()` + integrality check (and range check) would accept them. In a union, the same value silently falls to the `number` alternative instead (see union finding).
- Repro: `json.Number("3.0").Int64()` → `strconv.ParseInt: parsing "3.0": invalid syntax`; `"1e2"` likewise (scratch `gen-schema-2/mod/`).

<a id="sch-13"></a>

### SCH-13 A property name with no letters or digits (`$`, `***`, `---`) becomes the empty Terraform attribute name `""`; generation succeeds, the provider's schema is invalid
- Severity: medium
- Category: bug
- Location: pkg/transformer/normalizer_naming.go:25 (`ToSnakeCase`) and pkg/generator/internal/naming/naming.go:104-108 (`SnakeCase`) — neither guarantees a non-empty `^[a-z_][a-z0-9_]*$` result; nothing downstream checks the emitted `tfsdk` name (contrast `GoFieldName`, which maps the same input to `X`)
- Evidence: reproduced     Confidence: confirmed
- What: both snake-casers drop every non-alphanumeric rune, so an all-symbol name yields `""`. Leading digits and reserved names are handled (`2fa` → `x2_fa`, `count` → `count_`, `+1` → `plus1`), but the empty case falls through and is emitted as `"": schema.StringAttribute{...}` with `tfsdk:""`. Two such properties in one object would also collide. The framework rejects the schema at runtime (every plan/apply using the provider), the generated acceptance-test HCL contains `   = "..."`, and in one layout `go vet` fails because the empty attribute is treated as the substituted name attribute (`fmt.Sprintf format %s reads arg #3, but call has 2 args`). Generation exits 0 with no diagnostic.
- Trigger: properties `'$': {type: string}` or a nested `'***': {type: string}`.
- Repro (scratch `gen-schema-2/names/`, `gen-schema-2/names2/`):
  ```
  "": schema.StringAttribute{Optional: true, Computed: true}, ... "meta": schema.SingleNestedAttribute{... Attributes: {"": schema.StringAttribute{...}, "plus1": ...}}
  $ go test ./internal/provider/
  --- FAIL: TestWidgetResourceSchemaValidation
      "" at schema path "" is an invalid attribute/block name. Names must only contain lowercase alphanumeric characters (a-z, 0-9) and underscores (_). Invalid Attribute/Block Name
  $ go vet ./...   (names2)
  internal/provider/resource_widget_acceptance_test.go:20:166: fmt.Sprintf format %s reads arg #3, but call has 2 args
  ```
- Duplicate of: [XFC-19](transformer-core.md#xfc-19) — same root cause; kept here for its additional evidence, not counted separately.

<a id="sch-14"></a>

### SCH-14 Enum members whose YAML type differs from the schema type are dropped one-by-one, narrowing (or silently removing) the generated `OneOf`
- Severity: low
- Category: silent-drop
- Location: pkg/generator/internal/schema/standard_validators.go:282-295 (`enumOneOfArgs`), :121-128 (string renderer), :161-169 (int renderer), :213-223 (`boolStandardValidatorExprs`)
- Evidence: reproduced     Confidence: confirmed
- What: each enum member that the per-type renderer cannot represent is skipped with no diagnostic. On a `type: string` schema, unquoted YAML numbers (`enum: [auto, 1, 2]`, very common for version/size codes) are skipped, so the generated `stringvalidator.OneOf("auto")` rejects `"1"`/`"2"`; if every member is non-string (`enum: [1.0, 2.0]`) the validator disappears entirely. (Strict JSON Schema would also reject the string `"1"`, but the generator neither honours the spec literally — Terraform cannot even express the number — nor tells the author; a Warning, or stringifying scalars, is what fail-loud requires.) A boolean `enum: [true, null]` (OpenAPI 3.1 nullable idiom) has two members and therefore emits no `boolvalidator.Equals(true)`.
- Repro (scratch `gen-schema-2/enummix/`):
  ```
  mode: {type: string, enum: [auto, 1, 2]}   -> "mode": ...Validators: []validator.String{stringvalidator.OneOf("auto")}
  ver:  {type: string, enum: [1.0, 2.0]}     -> "ver": schema.StringAttribute{Optional: true, Computed: true}
  flag: {type: boolean, enum: [true, null]}  -> "flag": schema.BoolAttribute{Optional: true, Computed: true}
  ```
  no warning in the generation output.

<a id="sch-15"></a>

### SCH-15 Arrays of objects lose `minItems`/`maxItems`, and oneOf/anyOf array elements lose their `UnionVariantValidator` (both silently)
- Severity: medium
- Category: silent-drop
- Location: pkg/generator/resource.go:1110-1122 (`resourceListElementAttributeExpr`: `d = schema.AddValidators(d, attr, "Object")` on a `List/SetNestedAttribute`); pkg/generator/internal/schema/validators.go:1203-1216 (`attributeValidatorExprs`), standard_validators.go:35-52 (`standardValidatorExprs` returns nil for kind `"Object"`)
- Evidence: reproduced     Confidence: confirmed
- What: for a list/set whose element is an object, validators are requested with kind `"Object"` and computed from the *collection's* schema. `standardValidatorExprs` has no `"Object"` case, so the collection's `minItems`/`maxItems` (which `listvalidator.SizeBetween` etc. would enforce, as they do for primitive lists) are dropped; `ObjectValidatorExprs` looks at the list schema's `VariantUnion`/`Union`, which live on the element, so the element-level `UnionVariantValidator()` that a single oneOf object gets is never attached to `NestedObject.Validators` either. (Had a list-level object validator ever been produced it would also not compile: `ListNestedAttribute.Validators` is `[]validator.List`.) Consequences: size bounds are not checked at plan time, and a oneOf array element with two alternatives set passes `plan` and then fails at apply in `unionToJSON` ("only one of string, integer may be set"); an element with none set is sent as JSON `null`. No diagnostic either way.
- Trigger / Repro (scratch `gen-schema-2/listobj/`):
  ```yaml
        rules: {type: array, minItems: 1, maxItems: 3, items: {type: object, properties: {port: {type: integer}}}}
        vals:  {type: array, items: {oneOf: [{type: string}, {type: integer}]}}
        tags:  {type: array, minItems: 1, items: {type: string}}
  ```
  generates
  ```
  "rules": schema.ListNestedAttribute{Optional: true, Computed: true, NestedObject: schema.NestedAttributeObject{Attributes: {"port": ...}}}          // no SizeBetween(1, 3)
  "vals":  schema.ListNestedAttribute{..., NestedObject: schema.NestedAttributeObject{Attributes: {"string": ..., "integer": ...}}}               // no UnionVariantValidator
  "tags":  schema.ListAttribute{..., Validators: []validator.List{listvalidator.SizeAtLeast(1)}}                                                   // primitive list keeps it
  ```

<a id="sch-16"></a>

### SCH-16 docs/usage.md overstates union and constraint support
- Severity: low
- Category: docs
- Location: docs/usage.md:1360, :1363
- Evidence: reproduced (see the findings above)     Confidence: confirmed
- What: three statements do not match generated output: (1) :1363 says a nested oneOf/anyOf renders with "a validator that requires exactly one to be set. ... This works inside lists" — inside a list the `UnionVariantValidator` is not attached (array-of-objects finding), and the round-trip inside or outside lists is not stable (union round-trip finding); (2) :1363 says "`EnumValues` is not rendered as a `stringvalidator` (the allowed-keys check is covered by `DiscriminatorValidator`)" — the discriminator attribute does get `stringvalidator.OneOf(<mapping keys>)` (scratch `gen-schema-2/multi/`); (3) :1360 lists `minItems/maxItems` as "carried end to end ... on managed-resource attributes" — dropped for arrays of objects.

<a id="sch-17"></a>

### SCH-17 (cross-scope, resource.go) A spec property named `timeouts` plus configured timeouts produces a duplicate `Timeouts` field and duplicate `timeouts` schema name (provider does not compile)
- Severity: medium
- Category: bug
- Location: pkg/generator/resource.go:115-124 (model gets a hard-coded `Timeouts *<Name>TimeoutsModel \`tfsdk:"timeouts"\``) — the reserved field/attribute name is never checked against the spec's attributes, and `ResolveFieldNames` (internal/schema/schema.go:47) does not include it; the transformer's reserved-name renaming (`count` → `count_`, `provider` → `provider_`) does not cover `timeouts`
- Evidence: reproduced     Confidence: confirmed
- What: with `global_timeouts` (or per-resource `timeouts`) in generator.yaml, every resource gets a `timeouts` block and `Timeouts` model field. A resource that also has a `timeouts` property (a natural name for job/check/health-probe APIs) gets two `Timeouts` fields and both a `"timeouts"` attribute and a `"timeouts"` block in the schema. Generation exits 0.
- Repro (scratch `gen-schema-2/tmo/`): property `timeouts: {type: integer}`, generator.yaml `provider: {name: tapi, version: 0.1.0}` + `global_timeouts: {create: 20m}`:
  ```
  internal/provider/resource_widget.go:39:2: Timeouts redeclared
  	internal/provider/resource_widget.go:38:2: other declaration of Timeouts
  internal/provider/resource_widget.go:65:22: invalid operation: plan.Timeouts != nil (mismatched types types.Int64 and untyped nil)
  ```

**Checked and found sound (second reviewer, for the record)**
- astgen comments: only generator-built identifiers reach `AddComment`; spec descriptions go through `astgen.Lit` (`%q`, safe for quotes, backslashes, newlines, NUL, invalid UTF-8). No comment/directive injection path found. Struct tags are the one raw-literal sink (critical finding above).
- Import blocks are sorted; generation of constraint-validators / nested-unions / complex-polymorphism / parameter-types / circular-references is byte-identical across 3 runs, and the first three build and vet cleanly.
- Int64/Float64 exclusive-bound validators (`<=`/`>=`), null/unknown skipping in every custom validator, OpenAPI 3.0 boolean `exclusiveMinimum/Maximum` conversion, reserved Terraform names (`count`, `provider`, `lifecycle` → `_` suffix) and leading-digit names (`2fa` → `x2_fa`).
- `plan_modifiers.go`: in the live pipeline only `use_state_for_unknown` overrides (Computed-only, generic type) and the stable-id injection produce entries, so the kind-mismatch panics cannot fire from a spec. (The comment in pkg/transformer/plan_modifier_inference.go:20-23 claiming the live pipeline infers modifiers in `schemaIRFromSpecRecursive` is stale: nothing there does.)
- Duplicate of: [RES-15](gen-resource.md#res-15) — same root cause; kept here for its additional evidence, not counted separately.

## Not reviewed in this area

- `json_convert.go` XML branch (`mapToXML`/`writeXMLValue`) only read, not exercised: by reading, practitioner map keys are written as XML element names unvalidated (malformed XML for keys with spaces/leading digits) and nested nulls become empty elements.
- Set decoding with duplicate elements from the API, Float64 overflow (`1e400`) and integers beyond int64 in responses: read only, not reproduced.
- Data-source/action/ephemeral/list/function validator emission was not audited beyond the documented "not yet emitted" statement.
- `IsDynamicAttribute` / `ContainsNestedDynamic` mirroring of the resource emitter's degradation rules was read but not exhaustively cross-checked against resource.go.
