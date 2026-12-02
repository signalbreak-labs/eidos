# Audit findings — Transformer — CRUD inference, schema derivation, naming

Part of the [Eidos audit register](../AUDIT_FINDINGS.md) (summary, index and cross-cutting findings live there). Tracking only — nothing here has been fixed.

- Scope: `pkg/transformer/from_parser.go`, `resource_schema.go`, `crud.go`, `datasource.go`, `type_mapping.go`, `normalizer_*.go`
- Review status: complete
- Lead check: High findings 2–9 re-run and reproduced; finding 1 corroborated by the generator review.
- Findings: 26 (plus 3 recorded here that duplicate a finding in another area)

Paths such as `$S/...` and `$W/...` in reproductions are the reviewer's throwaway work directories, not part of the repository; the triggering spec fragment and the observed output are quoted inline.

## Reviewer's method notes

Scope: `from_parser.go`, `resource_schema.go`, `crud.go`, `datasource.go`, `type_mapping.go`, `schema.go`,
`sort.go`, `operation.go`, `doc.go`, `normalizer_*.go` (+ `pkg/ir` skimmed as the target model).

All repros use the prebuilt CLI (`$S/bin/eidos`, `S=$S`).
Repro specs live in `$S/work/transformer-core/specs/<name>.yaml`, generated output in
`$S/work/transformer-core/out/<name>/`. Unless a spec is shown in full, it is the "standard CRUD harness":
`POST /pets` (body + 201 `Pet`), `GET|PUT /pets/{petId}` (`Pet`), `DELETE /pets/{petId}` (204), with only
`components.schemas` varying (shown per finding).

Totals: 29 findings — 9 high, 12 medium, 8 low. Ordered most severe first.

## Findings

<a id="xfc-01"></a>

### XFC-01 Query/header parameters folded into a resource schema are also serialized into the JSON request body
- Severity: high
- Category: bug (wrong HTTP calls in generated code; header values leak into the body)
- Location: pkg/transformer/resource_schema.go:1462-1484 (`reconcileOperationParameters`), :1496-1545 (`collectOperationParameters`), :1571-1592 (`newAttributeFromParam`: only `PathParam: strings.EqualFold(p.in, "path")` marks a non-body attribute); pkg/ir/schema.go:49-55 (`AttributeIR.PathParam` — no equivalent for query/header); generator side: the CRUD body is `modelToJSONMap(&plan)` minus `PathParam` attributes only
- Evidence: reproduced (runtime, against an httptest server)     Confidence: confirmed
- What: every query and header parameter declared on *any* of the resource's create/read/update/delete operations
  becomes a top-level model attribute carrying `WireName: <param name>`. The IR has a marker to keep folded *path*
  parameters out of the request body, but none for query/header parameters, so the generated create/update body — which
  marshals the whole model — includes them all: the operation's own header and query values (sent twice: once correctly,
  once in the body) and the *other* operations' parameters (a read filter, a delete `force` flag). APIs that validate
  bodies (`additionalProperties: false`) reject the request; header parameters that carry credentials or idempotency keys
  are copied into the payload.
- Trigger: any managed resource whose CRUD operations declare query or header parameters and whose create/update has a JSON body.
- Repro: `specs/params.yaml` — `POST /pets` (header `Idempotency-Key`, query `api-version`), `GET /pets/{id}` (query `name`, `fields`),
  `DELETE /pets/{id}` (query `force`, `status`); `Pet: {id, name, status (readOnly), label}`. A throwaway test in the
  generated provider (`out/params/internal/provider/zz_body_test.go`) calls `createRemote` with all attributes set:
  ```
  POST /pets?api-version=2024 body={"Idempotency-Key":"secret-key-123","api-version":2024,"force":true,"label":"x","name":"filter-name","status":"deleted-status-filter"}
  ```
  Only `label` belongs in the body.
- Related (same functions, lower severity): parameters are merged across the four operations by sanitized name with the
  *type* taken from the first operation that declares it and `required` OR-ed over all of them, without a diagnostic on
  disagreement — in the same spec `api-version` is `integer`/optional on POST and `string`/required elsewhere, and the
  result is `"api_version": Int64Attribute{Required: true}`.
- Also observed as: [RES-08](gen-resource.md#res-08).

<a id="xfc-02"></a>

### XFC-02 Canonical nested resource (`/orgs/{org}/repos/{repoId}`) is generated fully unwired, with no parent attribute and no diagnostic saying so
- Severity: high
- Category: gap + silent-drop (silent downgrade to scaffold)
- Location: pkg/transformer/resource_schema.go:1496-1545 (`collectOperationParameters`, the `in != "query" && in != "header" && (!childRead || in != "path")` filter at :1514); :681-721 (`appendRenamedParentPathParams` only handles the name-collision case); :478-481 + :1096-1126 and pkg/transformer/crud.go:513-543 (`detectID`: a composite id has no `AttributeName`, so `idAttribute` defaults to `"id"` and nothing binds the leaf placeholder to it)
- Evidence: reproduced     Confidence: confirmed
- What: for a managed resource, path parameters are deliberately *not* folded into the schema ("resolved by the
  generator's substitution logic against an attribute the body/response already carries (or the id fallback)"), except
  (a) `childRead` override resources and (b) a parent placeholder whose name collides with a Computed-only attribute
  (commit 8a5a7ef, `project_id`). For a path with two or more placeholders the id fallback does not apply either, so a
  nested resource is wired only when **every** placeholder name-matches a body/response property. In the ordinary REST
  shape the parent id lives only in the URL and the leaf placeholder is called `{repoId}` while the body field is `id`,
  so neither binds. The result is a resource with no `org` attribute whose Create/Read/Update/Delete are all the
  "is not wired to a remote API endpoint" scaffold. Generation reports success and emits **no** diagnostic that the
  resource is scaffolded or which placeholder could not be resolved; the one warning that does appear is about import
  and calls `org` an "attribute" although the schema has none.
  Only specs that echo every path parameter in the body under the same name (the Kubernetes-style shape the `mycloud`
  reference spec uses) wire nested resources. `docs/usage.md` "Parent path parameters" describes only the collision case.
- Trigger: any child resource whose parent path parameter is not also a body/response property, or whose leaf
  placeholder is not literally the name of a body property.
- Repro (all: `POST <collection>`, `GET|DELETE <instance>`, `Repo: {required: [name], properties: {id: {type: string, readOnly: true}, name, private}}`;
  `eidos generate --spec specs/<n>.yaml --output out/<n> --skip-build` exits 0; the only diagnostic in every case is the
  `import suppressed` warning):
  | spec | instance path | body also has | `grep -c "is not wired" resource_repo.go` |
  |---|---|---|---|
  | `nested_id` | `/orgs/{org}/repos/{repoId}` | — | 4 (everything scaffolded; schema: `id`, `name`, `private`) |
  | `nested_v1` | `/orgs/{org}/repos/{id}` | — | 4 (`{org}` unbound) |
  | `nested_id_echo` | `/orgs/{org}/repos/{repoId}` | `org` | 4 (`{repoId}` unbound although the body has `id`) |
  | `nested_v2` | `/orgs/{org}/repos/{id}` | `org` | 1 (only the absent Update) — wired |
  ```
  $ grep -c reqPath out/nested_id/internal/provider/resource_repo.go
  0
  [warning] import suppressed: import target is computed-only: Resource "repo" stays non-importable because its
            composite path parameter attribute "org" is Computed-only — …        # there is no "org" attribute
  ```
  Even in the wired case (`nested_v2`) the parent attribute keeps the body's flags — `"org": StringAttribute{Optional: true, Computed: true}` —
  so a configuration that omits it posts to `/orgs//repos` (`reqPath = strings.ReplaceAll(reqPath, "{org}", url.PathEscape(plan.Org.ValueString()))`).
  `specs/name_id.yaml` (`/orgs/{org}/repos/{repo}`, body `{name, private}`) behaves like `nested_id` and additionally
  gets a synthetic Computed `id` that nothing populates.

<a id="xfc-03"></a>

### XFC-03 `readOnly` is honored only at the top level: nested `readOnly` properties become Required / settable
- Severity: high
- Category: bug
- Location: pkg/transformer/resource_schema.go:263-334 (`reconcileNestedRequestFlags`); contrast with the top-level handling in :1602-1626 (`requestPropertySets`) and :1417 (`appendRequestOnlyAttributes`)
- Evidence: reproduced     Confidence: confirmed
- What: the top-level reconciliation skips `ReadOnly` request properties (`if prop.ReadOnly { continue }`) so they stay
  Computed. The nested reconciliation has no such check — it derives flags purely from membership in the request
  property set and `required`:
  ```go
  case reqRequired[a.WireName]: a.Required = true; a.Optional = false; a.Computed = false
  case inReq:                   a.Optional = true; … a.Computed = responseEchoes
  ```
  With the (normal) pattern of one component schema shared by request and response, every nested `readOnly` property is
  "in the request", so a nested `required` + `readOnly` id becomes `Required: true` and a plain nested `readOnly` field
  becomes `Optional+Computed` (practitioner-settable and sent in the create/update body).
- Trigger: a shared request/response schema with a nested object or array-of-objects whose server-assigned fields are
  `readOnly` (and typically listed in `required`, which is valid OpenAPI for response-always-present fields). The
  practitioner is forced to supply server-generated ids for every nested element.
- Repro: `specs/nested_readonly.yaml`
  ```yaml
  Pet:
    type: object
    required: [name, createdAt]
    properties:
      id: {type: string, readOnly: true}
      name: {type: string}
      createdAt: {$ref: '#/components/schemas/Stamp'}   # Stamp: string, readOnly: true
      owner:
        type: object
        required: [id, name]
        properties:
          id: {type: string, readOnly: true}
          name: {type: string}
          verifiedAt: {type: string, readOnly: true}
      toys:
        type: array
        items:
          type: object
          required: [id]
          properties:
            id: {type: string, readOnly: true}
            label: {type: string}
  ```
  Generated schema (top-level `created_at`/`id` are correctly Computed; the nested ones are not):
  ```
  "owner": SingleNestedAttribute{Optional: true, Computed: true, Attributes: {
      "id": StringAttribute{Required: true}, "name": StringAttribute{Required: true},
      "verified_at": StringAttribute{Optional: true, Computed: true}}},
  "toys": ListNestedAttribute{… NestedObject: {Attributes: {"id": StringAttribute{Required: true}, "label": …}}}
  ```

<a id="xfc-04"></a>

### XFC-04 Properties wrapped in `allOf: [{$ref: …}]` lose readOnly / enum / bounds / uniqueItems / description (a required+readOnly field becomes Required)
- Severity: high
- Category: bug (wrong schema semantics) + silent-drop
- Location: pkg/transformer/from_parser.go:1185-1210 (`mergeAllOfSchemaSpec`), called from :1093-1115 (`flattenCompositionInto`)
- Evidence: reproduced     Confidence: confirmed
- What: the live allOf merge only copies `Type`/`Format`, `Items`, `AdditionalProperties`, `Properties` and `Required`
  from a member into the enclosing schema:
  ```go
  if dst.Type == "" && src.Type != "" { dst.Type = src.Type; dst.Format = src.Format }
  if dst.Items == nil && src.Items != nil { dst.Items = src.Items }
  …
  ```
  Every other `SchemaSpec` field carried by the member is discarded without a diagnostic: `ReadOnly`, `WriteOnly`,
  `Nullable`, `UniqueItems`, `ForceNew`, `Description`, `Enum`, `Const`, `Pattern`, `Min/MaxLength`, `Minimum/Maximum`,
  `Exclusive*`, `MultipleOf`, `Min/MaxItems`, `OneOf`/`AnyOf`/`Discriminator` (see finding 16). The function comment
  ("Bounds and other validation metadata are not carried on SchemaSpec, so this is a structural merge only") is stale —
  `SchemaSpec` has carried those since the G39 work, and §23.1 claims constraints are "carried end to end".
  `property: {allOf: [{$ref: X}], description: …}` is the standard OpenAPI 3.0 way to attach a description/nullable to a
  `$ref`, so this hits a large share of real specs.
- Trigger: any property (or schema) whose scalar metadata lives on an allOf member rather than on the wrapper.
  Worst case: a `required` property whose `readOnly: true` comes from the referenced schema is emitted as
  `Required: true` instead of `Computed` (the practitioner must supply a server-generated value, and it is sent in the body).
- Repro: `specs/allof_meta.yaml` — `Status: {type: string, enum: [available, sold], description: Lifecycle status}`,
  `Stamp: {type: string, format: date-time, readOnly: true}`, `Limit: {type: integer, minimum: 1, maximum: 10}`,
  `Tags: {type: array, uniqueItems: true, maxItems: 3, items: {type: string}}`; `Pet.required: [name, createdAt]`; each
  referenced once directly (`x_direct: {$ref}`) and once as `x: {allOf: [{$ref}]}`. Generated attributes:
  ```
  "created_at":    StringAttribute{Required: true}                                   # allOf→Stamp (readOnly lost; direct $ref gives Computed, see finding 3 repro)
  "status":        StringAttribute{Optional: true, Computed: true}                   # allOf: no description, no OneOf validator
  "status_direct": StringAttribute{MarkdownDescription: "Lifecycle status", …, Validators: {stringvalidator.OneOf("available", "sold")}}
  "limit":         Int64Attribute{MarkdownDescription: "wrapped limit", Optional: true, Computed: true}          # no Between
  "limit_direct":  Int64Attribute{…, Validators: {int64validator.Between(1, 10)}}
  "tags":          ListAttribute{…}                                                  # allOf: List, no size validator
  "tags_direct":   SetAttribute{…, Validators: {setvalidator.SizeAtMost(3)}}
  ```
  No diagnostics are emitted for any of the dropped keywords.
- Note (maintainability): the unreachable `normalizer_allof.go` (`mergeSchemaMetadata`/`foldObjectMetadata`) implements
  exactly this metadata fold (description, nullable, format, enum, pattern, bounds, "so it is not silently dropped (M-43)"),
  is covered by tests, and is not what runs. The tested behavior and the shipped behavior have drifted apart.

<a id="xfc-05"></a>

### XFC-05 `properties` + `oneOf`/`anyOf` on the same schema: every declared property is silently dropped
- Severity: high
- Category: silent-drop
- Location: pkg/transformer/resource_schema.go:24-33 (`schemaIRFromSpecRecursive`), :69-102 (`typedUnionSchema`), :474-476 + :1675-1680 (`ManagedResourceSchemaWithDiagnostics` / `topLevelUnionSpec`)
- Evidence: reproduced     Confidence: confirmed
- What: union composition unconditionally "wins over the concrete type". `schemaIRFromSpecRecursive` does
  `if len(spec.OneOf) > 0 || len(spec.AnyOf) > 0 { return typedUnionSchema(unionSchemaIRFromSpec(spec), spec) }`
  and never looks at `spec.Properties`; `topLevelUnionSpec` returns the spec whenever `OneOf`/`AnyOf` is non-empty and the
  resource builder then returns a schema holding *only* the union wrapper attribute. The extremely common JSON-Schema idiom
  "object with properties, exactly/at least one of which is required" (`oneOf: [{required: [a]}, {required: [b]}]`) is
  therefore treated as a polymorphic union of two empty variants, and the real properties vanish. No diagnostic mentions
  the dropped properties.
- Trigger: any object schema that declares `properties` together with `oneOf`/`anyOf` (variants that only carry
  `required`, or that add properties to a common base).
  - Top level (resource root): the whole resource collapses to one `Computed` Dynamic attribute; the only diagnostic is a
    misleading "Managed resource has no writable attributes … create does not contribute a writable request body".
  - Nested object: the attribute becomes a `SingleNestedAttribute` with **zero** attributes plus `UnionVariantValidator()`
    (which requires exactly one variant attribute to be set — unsatisfiable).
  - Array of such objects: the whole list becomes a `DynamicAttribute`. Zero diagnostics in the nested cases.
- Repro:
  ```yaml
  # specs/oneof_required.yaml (components.schemas)
  Pet:
    type: object
    properties:
      id: {type: string, readOnly: true}
      name: {type: string}
      email: {type: string}
      phone: {type: string}
    oneOf:
      - required: [email]
      - required: [phone]
  ```
  `eidos generate --spec specs/oneof_required.yaml --output out/oneof_required --skip-build` →
  ```
  [warning] Managed resource has no writable attributes: Resource t1_pet has no Required or Optional attributes …
  resource_pet.go: Attributes: map[string]schema.Attribute{"pet": schema.DynamicAttribute{Computed: true}}
  ```
  Nested (`specs/oneof_nested.yaml`: `contact` object with `properties: {email, phone}` + `anyOf: [{required:[email]},{required:[phone]}]`,
  and `owners: array` of the same shape with `oneOf`) → no warnings, and
  ```
  "contact": schema.SingleNestedAttribute{Optional: true, Computed: true, Attributes: map[string]schema.Attribute{}, Validators: []validator.Object{UnionVariantValidator()}},
  "owners": schema.DynamicAttribute{Optional: true, Computed: true}
  ```

<a id="xfc-06"></a>

### XFC-06 Nested properties that collide after name sanitization produce duplicate map keys — generated provider does not compile
- Severity: high
- Category: bug (uncompilable output)
- Location: pkg/transformer/resource_schema.go:218-237 (`nestedAttributesFromSpec`)
- Evidence: reproduced     Confidence: confirmed
- What: the top-level builders dedupe sanitized names and warn (H-3: `seen[snake]` in `ManagedResourceSchemaWithDiagnostics`
  and `ObjectSchemaFromSpecWithDiagnostics`). `nestedAttributesFromSpec` — used for every nested object, list element and
  map value — has no such guard: it emits one `AttributeIR{Name: SanitizeAttributeName(name)}` per property.
- Trigger: a nested object with two properties that sanitize to the same Terraform name: `fooBar`/`foo_bar`,
  `_id`/`id`, `@type`/`type`, `Name`/`name`, `$ref`/`ref`, … (MongoDB-style `_id` next to `id`, and JSON-LD `@id`/`id`,
  are common in real specs).
- Repro: `specs/nested_collide.yaml`
  ```yaml
  Pet:
    type: object
    required: [name]
    properties:
      id: {type: string, readOnly: true}
      name: {type: string}
      meta:
        type: object
        properties:
          fooBar: {type: string}
          foo_bar: {type: integer}
          _id: {type: string}
          id: {type: string}
  ```
  Generation succeeds with no diagnostic about `meta`; the schema contains
  `"meta": SingleNestedAttribute{… Attributes: {"id": …, "foo_bar": StringAttribute{…}, "foo_bar": Int64Attribute{…}, "id": …}}` and
  ```
  $ cd out/nested_collide && GOFLAGS=-mod=mod go mod tidy && go build ./...
  internal/provider/resource_pet.go:48: duplicate key "foo_bar" in map literal
  internal/provider/resource_pet.go:48: duplicate key "id" in map literal
  ```

<a id="xfc-07"></a>

### XFC-07 Integer bounds are carried as `float64`: `maximum: 9223372036854775807` (MaxInt64), `format: uint64` maxima, or a fractional bound on an integer yield a provider that does not compile
- Severity: high
- Category: bug (uncompilable output)
- Location: pkg/transformer/type_mapping.go:70-76 (`SchemaSpec.Minimum/Maximum/Exclusive* *float64`), pkg/transformer/from_parser.go:795-796 + pkg/transformer/resource_schema.go:150-153,196-209 (`nonUnionSchemaIRFromSpec` "integer" → `TypeInt` + `applyScalarConstraints` copies the float bounds unchecked); rendered by the generator's int64 validator emitter (other reviewer's scope)
- Evidence: reproduced     Confidence: confirmed
- What: every integer schema maps to `ir.TypeInt` (Int64) regardless of `format`, and its bounds travel as `*float64`
  with no range or integrality check and no diagnostic. MaxInt64 is not representable as a float64 (it rounds to 2^63),
  and the generator prints the float into an `int64` parameter, so the Go compiler rejects the constant. `format: int64`
  with `maximum: 9223372036854775807` is what many spec exporters (protobuf/gRPC-gateway, Go/Java reflection) emit for
  every 64-bit field.
- Trigger: an integer property/element with `maximum` ≥ 2^63−1, any `uint64`-range bound, or a non-integral bound.
- Repro: `specs/maxint.yaml` (standard harness; `size: {type: integer, format: int64, minimum: 0, maximum: 9223372036854775807}`,
  `ratio: {type: integer, minimum: 0.5, maximum: 10}`) — generation exits 0 with no diagnostic;
  ```
  "size":  schema.Int64Attribute{…, Validators: []validator.Int64{int64validator.Between(0, 9.223372036854776e+18)}}
  "ratio": schema.Int64Attribute{…, Validators: []validator.Int64{int64validator.Between(0.5, 10)}}
  $ go build ./...
  internal/provider/resource_pet.go:50: cannot use 0.5 (untyped float constant) as int64 value in argument to int64validator.Between (truncated)
  internal/provider/resource_pet.go:50: cannot use 9.223372036854776e+18 (untyped float constant 9.22337e+18) as int64 value in argument to int64validator.Between (truncated)
  ```
  (`specs/shapes.yaml`: `big: {type: integer, format: uint64, maximum: 18446744073709551615}` fails the same way with `int64validator.AtMost(1.8446744073709552e+19)`.)
- Also observed as: [ADV-06](e2e-adversarial.md#adv-06), [SCH-02](gen-schema.md#sch-02).

<a id="xfc-08"></a>

### XFC-08 Data source attributes: colliding response property names resolve by map-iteration order (nondeterministic output, no diagnostic)
- Severity: high
- Category: nondeterminism (hard-rule violation) + silent-drop
- Location: pkg/transformer/resource_schema.go:1871-1885 (`DataSourceSchema`, `for propName, prop := range op.ResponseSchema.Properties`)
- Evidence: reproduced     Confidence: confirmed
- What: response properties are upserted into `attrs[snake]` while ranging the Go map directly. When two properties
  sanitize to the same name the last one iterated overwrites `Schema` and `WireName` (and wins the description), so the
  attribute's type and wire binding change from run to run. Unlike the managed-resource builder (sorted names +
  H-3 warning) there is neither sorting nor a diagnostic.
- Trigger: a data-source (any non-CRUD GET) response object with properties that sanitize to the same name.
- Repro: `specs/ds_collide.yaml` — `GET /status` returning `{fooBar: string, foo_bar: integer, FooBar: boolean, other: string}`.
  Eight consecutive `eidos generate --spec specs/ds_collide.yaml --output out/dscN --skip-build` runs, then
  `grep -o '"foo_bar": schema\.[A-Za-z0-9]*Attribute{[^}]*}' out/dscN/internal/provider/data_source_get_status.go`:
  ```
  "foo_bar": schema.BoolAttribute{MarkdownDescription: "pascal", Computed: true}     (runs 1-6)
  "foo_bar": schema.Int64Attribute{MarkdownDescription: "snake", Computed: true}     (run 7)
  "foo_bar": schema.StringAttribute{MarkdownDescription: "camel", Computed: true}    (run 8)
  ```
  The log has no "duplicate attribute" warning in any run.

<a id="xfc-09"></a>

### XFC-09 Specs without `operationId`: collection GET and instance GET derive the same name, so generation fails outright
- Severity: high
- Category: bug
- Location: pkg/transformer/normalizer_naming.go:125-151 (`DeriveOperationID`: `path = pathParamRegex.ReplaceAllString(path, "")`), reached via `NormalizeOperationID` (:156-163)
- Evidence: reproduced     Confidence: confirmed
- What: the fallback name for an operation without `operationId` strips every `{param}` segment, "so the derived name is
  stable across placeholder naming differences". That makes `GET /pets` and `GET /pets/{id}` (and
  `GET /pets/{id}/toys` vs `GET /pets/{id}/toys/{toyId}`) derive the identical name `get_pets`; the downstream duplicate
  check then turns the collision into an error and the CLI exits 1. `operationId` is optional in OpenAPI, and a
  list+get pair that is not part of a full CRUD group (read-only APIs, partially-specified resources) is the most
  ordinary shape there is. `docs/PROJECT_DESIGN.md` §23.3 lists "collision behavior on a spec that omits operationId"
  as *unverified residual risk*; it is in fact a hard failure.
- Trigger: any spec with no operationIds containing a collection GET and its instance GET that do not form a complete
  create+read+delete group.
- Repro: `specs/no_opid.yaml` (`GET /pets`, `GET /pets/{id}`, `GET /pets/{id}/toys`, `GET /pets/{id}/toys/{toyId}`, no operationIds)
  ```
  $ eidos generate --spec specs/no_opid.yaml --output out/no_opid --skip-build ; echo $?
  error: duplicate data source name "get_pets": The following operations all produce the data source name "get_pets": GET /pets and GET /pets/{id}. …
  error: duplicate data source name "get_pets_toys": … GET /pets/{id}/toys and GET /pets/{id}/toys/{toyId}. …
  spec cannot be generated: the provider IR contains error diagnostics (see above)
  1
  ```

<a id="xfc-10"></a>

### XFC-10 Request/response type conflicts for the same property are resolved in favor of the response with no diagnostic (wrong attribute type, wrong request body)
- Severity: medium
- Category: bug + silent-drop
- Location: pkg/transformer/resource_schema.go:522-555 (`ManagedResourceSchemaWithDiagnostics`: `Schema: schemaIRFromSpecRecursive(prop)` from the state/response property; the request property only contributes flags via `applyManagedAttributeFlags` :367-414 and, when it has nested shape, `reconcileNestedRequestFlags`)
- Evidence: reproduced     Confidence: confirmed
- What: each attribute's type comes from the read response; the create/update request schema is consulted only for
  Required/Optional and (if it has `properties`/`items`) nested flags. Nothing compares the two shapes. When they differ
  the attribute takes the response type while keeping the request's Required/Optional flag, the request-side constraints
  (enum, bounds) are lost, and the generated create/update body serializes the response-shaped value into a field the
  API expects in the request shape. No warning is emitted.
- Trigger: the common "reference on write, expanded object on read" pattern (`owner: "<id>"` in the POST body,
  `owner: {id, name}` in the response); or scalar type drift (`size: string enum` on write, `size: integer` on read).
- Repro: `specs/conflict2.yaml` — `PetCreate: {required: [name, owner], properties: {name: string, owner: {type: string, description: Owner id}}}`,
  `Pet: {properties: {id: integer, name: string, owner: {type: object, properties: {id: string, name: string}}}}`:
  ```
  "owner": SingleNestedAttribute{MarkdownDescription: "Owner id", Required: true,
           Attributes: {"id": StringAttribute{Computed: true}, "name": StringAttribute{Computed: true}}}
  ```
  i.e. a Required object whose every child is Computed (the practitioner can neither omit it nor fill it), described
  with the request's "Owner id" text, and sent as an object where the API takes a string. Diagnostics: none.
  `specs/conflict.yaml`: request `size: {type: string, enum: [small, large]}` (required) vs response `size: integer` →
  `"size": Int64Attribute{Required: true}`; request `tags: [string]` vs response `tags: [integer]` → `ListAttribute{ElementType: types.Int64Type}`;
  request `owner: object` vs response `owner: string` → `StringAttribute`. Diagnostics: none.

<a id="xfc-11"></a>

### XFC-11 Response-envelope heuristic misfires: `$ref`-to-scalar counts as a payload, `{data: …}` is unwrapped even when the request is wrapped the same way, and a property-less read shape discards the create body
- Severity: medium
- Category: bug
- Location: pkg/transformer/from_parser.go:506-549 (`UnwrapResponseEnvelope`: `isPayload := p.RefName != "" || …` at :520; the request-shape guard at :540 is skipped for `data`); pkg/transformer/resource_schema.go:464-466, :483-492 (`ManagedResourceSchemaWithDiagnostics`: array state → items, then `resourceSchemaEmpty` early return) and :2064-2078 (`resourceStateSpec` falls back to the create shapes only when the read schema is *nil*)
- Evidence: reproduced     Confidence: confirmed
- What: three related defects, all silent or mis-reported:
  1. `p.RefName != ""` is meant to accept "an unresolved $ref to [an object]", but `RefName` is stamped on every
     *resolved* `$ref`, including refs to scalars/enums. A single-property response whose property `$ref`s a scalar is
     treated as an envelope around that scalar, and the construct ends up with no attributes at all.
  2. The "request and response are both wrapped with the same key ⇒ not an envelope" guard is bypassed for the key
     `data` ("always unwrapped"). A resource whose real body is `{data: {...}}` in both directions (Secret/ConfigMap-style)
     gets `data` as a request-only attribute *plus* duplicated top-level Computed copies of its children; reads never
     refresh `data`.
  3. When the (unwrapped) read response is an array of scalars or an object without `properties`, the builder returns an
     empty schema even though the create request body is fully specified — the fallback to create response/request only
     happens when the read response schema is nil. The emitted warning blames the create operation ("does not contribute
     a writable request body"), which is false.
- Trigger / Repro: `specs/envelope.yaml`
  - `GET /health` → `{type: object, properties: {state: {$ref: '#/components/schemas/State'}}}`, `State: {type: string, enum: [up, down]}`
    → `data_source_get_health.go: resp.Schema = Schema{MarkdownDescription: "Reads the get health data source."}` (no attributes, no diagnostic).
  - `Secret: {required: [data], properties: {data: {type: object, required: [key], properties: {key, value}}}}` used as request and
    response of a CRUD group → `Attributes: {"data": SingleNestedAttribute{Required: true, Attributes: {"key": …Required, "value": …Optional}}, "id": …, "key": StringAttribute{Computed: true}, "value": StringAttribute{Computed: true}}`.
  - `POST /rulesets` body `{name (required), rules: [string]}`, read response `Ruleset: {properties: {rules: [string]}}` →
    `resource_ruleset.go: resp.Schema = Schema{MarkdownDescription: "Manages the ruleset resource."}` (zero attributes) and
    `[warning] Managed resource has no writable attributes: … The inferred create (operation createRuleset) does not contribute a writable request body`.

<a id="xfc-12"></a>

### XFC-12 CRUD grouping picks the *deepest* parameterized path as the instance path: one extra sibling path silently destroys the resource
- Severity: medium
- Category: bug
- Location: pkg/transformer/crud.go:390-406 (`buildResourceCRUD`: `if instancePath == "" || len(segs) > len(instanceSegs)`), grouping key from `prefixSegments` (:486-492, strips *all* trailing params)
- Evidence: reproduced     Confidence: confirmed
- What: every path that equals the collection prefix followed only by parameters lands in the same group
  (`/files/{fileId}` and `/files/{fileId}/{version}` both have prefix `/files`), and the instance path is the one with
  the most segments, not the one that is exactly one parameter deeper than the collection. Read/Update/Delete are then
  taken only from that deepest path. If the deeper path lacks GET or DELETE the group is "incomplete", no resource is
  emitted, and the real create/read/delete operations fall through to per-operation classification as actions and data
  sources. Nothing is reported.
- Trigger: a collection + instance pair with any additional `…/{a}/{b}` sibling (`/files/{id}/{version}`,
  `/packages/{name}/{version}`, `/servers/{id}/{action}`).
- Repro: `specs/crud_deepest.yaml` — `POST /files`, `GET|DELETE /files/{fileId}`, `GET /files/{fileId}/{version}`:
  ```
  Generated constructs: Data sources: 2, Actions: 2            (Resources: 0)
  action_create_file.go  action_delete_file.go  data_source_get_file.go  data_source_get_file_version.go
  ```
  no diagnostics. Removing the `/files/{fileId}/{version}` path yields the expected `t1_file` resource.

<a id="xfc-13"></a>

### XFC-13 Parameter `schema: {$ref: …}` and `content`-typed parameters are silently typed as String (arrays included)
- Severity: medium
- Category: silent-drop
- Location: pkg/transformer/from_parser.go:248-296 (`parametersFromParser`: `paramType = schemaTypeString(resolved.Schema.Type)` with no `resolveSchemaRef`; `content` never consulted); consumed by `paramSchemaIR` (resource_schema.go:2000-2040, `default: TypeString`)
- Evidence: reproduced     Confidence: confirmed
- What: the parameter itself is `$ref`-resolved, but its `schema` is read as-is. When the schema is a `$ref` to a
  component (the usual way to share `Limit`/`Offset`/id schemas) `Type` is empty and the attribute falls through to
  String. An array schema behind a `$ref` loses its List shape (only one value can be sent), and a parameter that uses
  `content` instead of `schema` is typed String with no diagnostic. `paramSchemaIR` only warns for inline arrays.
- Trigger: `parameters: [{name: limit, in: query, schema: {$ref: '#/components/schemas/Limit'}}]`.
- Repro: `specs/param_ref.yaml` (OpenAPI 3.1; `WidgetId: {type: integer, format: int64}`, `Limit: {type: integer, minimum: 1}`,
  `Tags: {type: array, items: {type: string}}`; `GET /widgets/{widgetId}` with params `widgetId`→`$ref WidgetId`,
  `limit`→`$ref Limit`, `direct`→`{type: integer}`, `tags`→`$ref Tags`, `filter`→`content: application/json` object)
  ```
  "direct": Int64Attribute{Optional: true}, "limit": StringAttribute{Optional: true}, "tags": StringAttribute{Optional: true},
  "filter": StringAttribute{Optional: true}, "widget_id": StringAttribute{Required: true}
  ```
  exit 0, no diagnostics.

<a id="xfc-14"></a>

### XFC-14 Live schema conversion silently drops keywords the design doc says are carried or mapped (`deprecated`, `default`, `dependentRequired`, `patternProperties`, `if/then/else`, `not`, `min/maxProperties`, `prefixItems`, …)
- Severity: medium
- Category: silent-drop + docs
- Location: pkg/transformer/from_parser.go:960-1041 (`schemaSpecFromParserDepthInner` / `applyConstraintsFromParser`), pkg/transformer/type_mapping.go:16-80 (`SchemaSpec` has no field for any of them); docs/PROJECT_DESIGN.md §5.4 feature matrix
- Evidence: reproduced     Confidence: confirmed
- What: `SchemaSpec` — the only schema model on the live path — carries type/format/description, readOnly/writeOnly,
  required, enum/const/pattern and the numeric/length/item bounds. Everything else on `parser.Schema` is dropped at this
  boundary without any diagnostic. The rich handling in `keywords_advanced.go` / `normalizer_polymorphism.go`
  (`ApplyAdvancedKeywords`, `schemaToIR`) is unreachable from the CLI (their own doc comments and `doc.go` say so), so:
  | keyword | PROJECT_DESIGN §5.4 says | live result |
  |---|---|---|
  | `deprecated: true` on a property | "`DeprecationMessage: "..."` schema field" | nothing emitted |
  | `default` | "Carried in the IR" | not in the IR |
  | `dependentRequired` | "Custom `ConditionalValidator`, one per trigger attribute" | nothing emitted |
  | `patternProperties` | "Custom `PatternPropertiesValidator`" | dropped; an object with only patternProperties becomes Dynamic |
  | `not`, `if/then/else`, `dependentSchemas`, `min/maxProperties`, `propertyNames`, `unevaluatedProperties` | "Carried in the IR" | not in the IR |
  | `prefixItems` (tuple), `contains` | — | array becomes Dynamic |
  This violates "Unsupported or ambiguous OpenAPI constructs must emit a diagnostic … never be dropped silently", and the
  doc matrix describes behavior the shipped pipeline does not have. (The same matrix row "`readOnly: true` — parsed but
  not mapped" is stale in the other direction: top-level readOnly *is* honored, see finding 3.)
- Trigger: any of the keywords above on a request/response schema.
- Repro: `specs/adv.yaml` (OpenAPI 3.1 harness; `Pet` adds `card`, `billing`, `attrs: {properties: {a}, patternProperties: {"^x-": {type: string}}, minProperties: 1}`,
  `dependentRequired: {card: [billing]}`, `if/then`) → only the unrelated import warning;
  `grep -c "ConditionalValidator\|PatternPropertiesValidator" out/adv/internal/provider/resource_pet.go` → `0`; `attrs` has only `a`.
  `specs/shapes.yaml`: `with_default: {type: integer, default: 5}` → `Int64Attribute{Optional: true, Computed: true}`;
  `old_field: {type: string, deprecated: true}` → `StringAttribute{Optional: true, Computed: true}` (no `DeprecationMessage`);
  `pat` (patternProperties only), `tuple` (prefixItems) → `DynamicAttribute`; zero diagnostics.
- Duplicate of: [ARCH-01](../AUDIT_FINDINGS.md#arch-01) — same root cause; kept here for its additional evidence, not counted separately.

<a id="xfc-15"></a>

### XFC-15 Spec-driven pagination detection is computed and thrown away; list data sources read one page with no diagnostic (docs claim otherwise)
- Severity: medium
- Category: gap + docs (dead logic; silent truncation of list results)
- Location: pkg/transformer/datasource.go:136-171 (`DetectPaginationStyle`), :203-230 (`paginationFromExtension`), result stored on `ListResource.PaginationStyle` (:115) and never read by the only production caller (pkg/api/handler.go:862-866 uses `CollectionPath`/`InstancePath` only); docs/PROJECT_DESIGN.md §7.8 ("`DetectPaginationStyle` in the transformer examines the `x-pagination` extension, response `Link` headers, and query parameter names")
- Evidence: reproduced     Confidence: confirmed
- What: the generated client's pagination strategy comes exclusively from `generator.yaml` `pagination:`. The
  transformer's detection (an explicit `x-pagination` extension, a declared `Link` response header, `cursor`/`page`/`offset`
  query parameters) populates a field nobody consumes, so an operation that explicitly declares its pagination style is
  generated as single-page, and neither the ignored `x-pagination` extension nor the unpaginated list is reported.
  (Were it wired, it would also need fixing: `paramNameMatchesToken(p.Name, "page")` classifies Google-style
  `pageToken`/`page_token` cursors as *offset* pagination, and an unrecognized `x-pagination` value is mapped to `none`
  without a diagnostic.)
- Trigger: any list endpoint in a spec without a `pagination:` block in generator.yaml.
- Repro: `specs/pagination.yaml` — `GET /pets` with `x-pagination: {style: link_header}`, a `Link` response header and
  `cursor`/`limit` query params. No diagnostics; `out/pagination/internal/provider/data_source_list_pets.go:97`:
  ```go
  pages, err := client.ListAllPages(ctx, params, fetch, nil)     // next == nil → returns after the first page
  ```

<a id="xfc-16"></a>

### XFC-16 `allOf` member that is itself a `oneOf`/`anyOf` is silently discarded
- Severity: medium
- Category: silent-drop
- Location: pkg/transformer/from_parser.go:1185-1210 (`mergeAllOfSchemaSpec` ignores `src.OneOf`/`src.AnyOf`/`src.Discriminator`)
- Evidence: reproduced     Confidence: confirmed
- What: `flattenCompositionInto` converts each allOf member (which correctly captures the member's own `OneOf`) and then
  merges it with `mergeAllOfSchemaSpec`, which never copies `OneOf`/`AnyOf`/`Discriminator` to `dst`. The classic
  "base + polymorphic part" composition loses the polymorphic part entirely with no diagnostic.
- Trigger: `allOf: [{$ref: Base}, {oneOf: [{$ref: Cat}, {$ref: Dog}]}]`.
- Repro: `specs/allof_oneof.yaml` (Base: `id`, `name`; Cat: `kind`, `lives`; Dog: `kind`, `bark`; `Pet` as above) →
  ```
  Attributes: {"id": StringAttribute{Computed: true, …}, "name": StringAttribute{Required: true}}
  ```
  `kind`, `lives`, `bark` are gone; the log contains only the unrelated import warning.

<a id="xfc-17"></a>

### XFC-17 List-resource config schema emits duplicate attributes for parameters that sanitize to the same name — generated provider does not compile
- Severity: medium
- Category: bug (uncompilable output)
- Location: pkg/transformer/resource_schema.go:1948-1976 (`ListResourceConfigSchema`)
- Evidence: reproduced     Confidence: confirmed
- What: `DataSourceSchema` merges same-named parameters through its `upsert` map (and documents the GitLab
  `id` path param + `ID` query param case at :1833-1859). `ListResourceConfigSchema` applies "the same input-attribute
  mapping" but appends one attribute per parameter with no dedupe.
- Trigger: a collection GET that is promoted to a list resource and whose parameters include two that sanitize alike
  (`id` path + `ID` query; `pageSize` + `page_size`).
- Repro: `specs/list_dup.yaml` — `POST|GET /projects/{id}/pets`, `GET|DELETE /projects/{id}/pets/{petId}`; the list GET
  declares query params `ID`, `pageSize`, `page_size`. Generation exits 0 with no relevant diagnostic;
  ```
  list_pet.go:51: Attributes: map[string]listAttribute{"id": listStringAttribute{Optional: true}, "id": listStringAttribute{Required: true},
                  "page_size": listInt64Attribute{Optional: true}, "page_size": listInt64Attribute{Optional: true}}
  $ go build ./...
  internal/provider/list_pet.go:34:2: Id redeclared
  internal/provider/list_pet.go:36:2: PageSize redeclared
  internal/provider/list_pet.go:51:179: duplicate key "id" in map literal
  internal/provider/list_pet.go:51: duplicate key "page_size" in map literal
  ```
  (In the same run the data source silently merges `pageSize` and `page_size` into one `page_size` attribute — only one of
  the two query parameters can ever be sent — also without a diagnostic.)

<a id="xfc-18"></a>

### XFC-18 Diagnostics are emitted in map-iteration order: dry-run summary / validate output differs between identical runs
- Severity: medium
- Category: nondeterminism (hard-rule violation: "nondeterministic ordering")
- Location: pkg/transformer/from_parser.go:1053 (`convertPropertiesInto`: `for name, prop := range s.Properties` drives diagnostic-emitting recursion); :1225-1243 (`mergeAllOfSpecProperties` returns `conflicts` in map order, emitted in that order at :1106-1113); :1437 and :1446 (`warnFormDataRequestBody` ranges `body.Content` and `mt.Schema.Properties` while emitting)
- Evidence: reproduced     Confidence: confirmed
- What: `OperationsFromSpecWithOptions` sorts paths "so diagnostics are appended deterministically (L-3)", but inside a
  schema the property walk and the allOf-conflict list still follow Go map order, and every diagnostic produced below
  them is appended in that order. The dry-run summary (stdout and `--dry-run-output`) and the `/api/v1/validate` /
  MCP responses list diagnostics in emission order, so two runs over the same spec are not byte-identical.
  (Generated Go files were not observed to differ from this cause.)
- Trigger: a schema where ≥ 2 properties each produce a diagnostic (boolean `items`, `additionalProperties: true`,
  recursion truncation, allOf conflicts), or an allOf member conflicting on ≥ 2 properties.
- Repro: `specs/diag_order.yaml` (OpenAPI 3.1 harness; `Pet` has `t1…t6: {type: array, items: false}` and
  `merged: {allOf: [{$ref: A}, {$ref: B}]}` where A/B both define `p1…p5` with different types)
  ```
  $ for i in 1 2 3 4 5 6; do eidos generate --spec specs/diag_order.yaml --dry-run 2>&1 | grep -v '^  [a-zA-Z.]' | md5sum; done
  8c52ed20…  d2a9da6e…  1c921372…  800447a9…  80b139ea…  fdd6a434…      # six different outputs
  ```
  e.g. one run lists the conflicts as `p4, p5, p1, p2, p3`, the next as `p1 … p5`, with the `items` warnings interleaved
  differently. (Side observation from the same run: each schema-level diagnostic is repeated once per operation that
  references the schema — 5× here — and the text carries no property name, so the 120-line output cannot be mapped back
  to the spec.)
- Also observed as: [E2E-14](e2e-realworld.md#e2e-14).

<a id="xfc-19"></a>

### XFC-19 `ToSnakeCase`/`SanitizeAttributeName` emit names Terraform rejects: non-ASCII letters pass through (runtime panic), symbol-only names become `""`
- Severity: medium
- Category: bug
- Location: pkg/transformer/normalizer_naming.go:25-41 (`ToSnakeCase`), :77-83 (`SanitizeAttributeName`), :220-222 (`isWordRune` = `unicode.IsLetter || unicode.IsDigit`)
- Evidence: reproduced     Confidence: confirmed
- What: `SanitizeAttributeName` is documented as returning "a Terraform-valid attribute name", but the word splitter keeps
  any Unicode letter/digit, and a name with no letters/digits at all sanitizes to the empty string. terraform-plugin-framework
  v1.19.0 requires `^[a-z_][a-z0-9_]*$` (`internal/fwschema/attribute_name_validation.go:61`). Neither case produces a
  diagnostic (two empty names only produce the generic "both normalize to \"\"" duplicate warning).
  A property written in a caseless script additionally yields an *unexported* Go model field (`名前 types.String`), which
  makes the generated provider panic on first use.
- Trigger: property/parameter names such as `größe`, `名前`, `$`, `_`, `*`.
- Repro: `specs/names.yaml` (standard harness; `Pet.properties` adds `"größe"`, `"名前"`, `"$"`, `"_"`, …)
  ```
  resp.Schema … "": StringAttribute, "größe": StringAttribute, "名前": StringAttribute …
  type PetResourceModel struct {
      X     types.String `tfsdk:"" json:"$"`
      Größe types.String `tfsdk:"größe"`
      名前    types.String `tfsdk:"名前"`
  $ cd out/names && GOFLAGS=-mod=mod go mod tidy && go build ./...   # builds
  $ go test ./internal/provider
  --- FAIL: TestPetResource_Create_Happy
  panic: reflect.Value.Interface: cannot return value obtained from unexported field or method
      …/internal/provider.modelToJSONMap  json_convert.go:60
      …/internal/provider.(*PetResource).createRemote  resource_pet.go:78
  ```
- Also observed as: [ADV-12](e2e-adversarial.md#adv-12), [SCH-13](gen-schema.md#sch-13).

<a id="xfc-20"></a>

### XFC-20 Collection and instance paths that name the same parent parameter differently are never paired (and the only diagnostic is misleading and emitted twice)
- Severity: medium
- Category: gap
- Location: pkg/transformer/crud.go:474-484 (`keyForSegments` embeds the parameter *name* in the grouping key: `parts[i] = "{" + s.Value + "}"`), :284-342 (`dedupCRUDByName` / `renameCRUDGroup`)
- Evidence: reproduced     Confidence: confirmed
- What: groups are keyed by the literal prefix including placeholder names, so `/users/{id}/keys` and
  `/users/{userId}/keys/{keyId}` are two different groups (prefixes `/users/{id}/keys` vs `/users/{userId}/keys`).
  Each is incomplete, so no resource is inferred; both infer the name `key`, so `dedupCRUDByName` renames one and emits
  an Info claiming "both generate managed resources instead of one being dropped" — neither does. Parameter names are
  not significant in OpenAPI path matching, and hand-written specs are frequently inconsistent about them.
  (The Info is also appended twice per run, because `InferResourceCRUDWithDiagnostics` is invoked with the diagnostics
  sink from both `buildGroupedResources` and the list-pairing pass, pkg/api/handler.go:2102 and :862.)
- Trigger / Repro: `specs/crud_mismatch.yaml` — `POST /users/{id}/keys`, `GET|DELETE /users/{userId}/keys/{keyId}`:
  ```
  Generated constructs: Data sources: 1, Actions: 2            (Resources: 0)
  [info] resource name collision "key": CRUD group at /users/{id}/keys renamed to "users_key": Two OpenAPI path groups both infer the resource name "key"; …   (printed twice)
  ```

<a id="xfc-21"></a>

### XFC-21 Server templates are passed through untouched: variables are never substituted, relative URLs and "no servers" yield an unusable base URL, and a null variable panics — all without diagnostics
- Severity: medium
- Category: bug + docs (cross-scope: the normalizer in my scope only copies; the defects are in pkg/api and pkg/generator)
- Location: pkg/transformer/normalizer_servers.go:52-106 (`parserServersToTransformer`/`toServerIR`, variables carried into `ir.ServerIR.Variables`); pkg/api/handler.go:955-977 (`providerServersIR`, duplicate of the transformer conversion without its `if v == nil { continue }` guard); pkg/generator/client.go:88-89 (`cfg.BaseURL = goString(p.Servers[0].URL)`); docs/PROJECT_DESIGN.md §5.4 ("`servers` / `serverVariables` … Variable substitution in URL templates")
- Evidence: reproduced     Confidence: confirmed
- What / Repro:
  1. Variables: `servers: [{url: "https://{region}.api.example.com/{version}", variables: {version: {default: v2}, region: {default: eu}}}]`
     (`specs/servers.yaml`) → `out/servers/internal/client/client.go:188: baseURL: "https://{region}.api.example.com/{version}"`;
     no provider attribute for `region`/`version`, no substitution of defaults, no diagnostic. Every request fails until the
     practitioner overrides `endpoint`.
  2. Relative URL: `servers: [{url: "/api/{version}"}]` (`specs/params.yaml`) → `baseURL: "/api/{version}"` (no host), no diagnostic.
  3. No `servers` (`specs/srv_none.yaml`) → `baseURL: ""`, no diagnostic; and because the `endpoint` override attribute is
     only added when the provider has managed resources (handler.go:873), this data-source-only provider has no way to set
     a base URL at all: its provider schema contains only `log_*` and `tls_skip_verify` attributes and `Configure` calls
     `client.New(opts...)` with no `WithBaseURL`, so no request can ever succeed.
  4. Null variable (`specs/srv_nil.yaml`: `variables: {region: }`) →
     ```
     $ eidos generate --spec specs/srv_nil.yaml --dry-run
     eidos: internal panic in "generate":
     runtime error: invalid memory address or nil pointer dereference
     github.com/signalbreak-labs/eidos/pkg/api.providerServersIR(...)  pkg/api/handler.go:966
     ```
     The transformer's copy of the same loop guards the nil; the pkg/api duplicate drifted.

<a id="xfc-22"></a>

### XFC-22 List-resource dedup runs on the raw collection segment, so the list for a *renamed* CRUD group is dropped even though its managed resource exists
- Severity: low
- Category: bug (construct dropped; warning does not identify it)
- Location: pkg/transformer/datasource.go:103-123 (`InferListResourcesWithDiagnostics`: `Name: collectionName(r.CollectionPath)` + `dedupByName`), pkg/transformer/sort.go:31-53 (`dedupByName`, `Summary: fmt.Sprintf("duplicate %T name %q dropped", …)`); contrast pkg/transformer/crud.go:284-319 (`dedupCRUDByName` renames instead of dropping)
- Evidence: reproduced     Confidence: confirmed
- What: same-named CRUD groups are deliberately *renamed* ("a drop removes an entire API area's managed-resource
  lifecycle … which no diagnostic can repair"), but the list-resource pass names each list by the unqualified last path
  segment and drops later duplicates. The final list-resource type name is the paired managed resource's name anyway
  (`pet`, `v2_pet`), so there was no real collision to resolve. The warning leaks the Go type name and names neither path.
- Trigger: two complete CRUD groups whose collection paths end in the same segment (`/v1/pets` + `/v2/pets`,
  `/orgs/{org}/members` + `/teams/{team}/members`).
- Repro: `specs/misc2.yaml` (full CRUD + list GET at `/v1/pets` and `/v2/pets`)
  ```
  [info] resource name collision "pet": CRUD group at /v2/pets renamed to "v2_pet": …
  [warning] duplicate transformer.ListResource name "pets" dropped: A construct named "pets" collides with an earlier construct of the same name; the later one is dropped …
  Resources: 3   List resources: 2
  resource_pet.go  resource_v2_pet.go  list_pet.go            # no list_v2_pet.go
  ```

<a id="xfc-23"></a>

### XFC-23 `singularize` mangles common collection names into nonsense resource type names
- Severity: low
- Category: bug (naming quality; resource type names are public provider surface and breaking to change later)
- Location: pkg/transformer/crud.go:584-607 (`singularize`), used by `resourceNameFromPath` (:503) and `parentPathParamRenames` (resource_schema.go:767)
- Evidence: reproduced     Confidence: confirmed
- What: (a) the generic trailing-`s` strip fires on words that are already singular or uncountable (`status`, `dns`,
  `news`, `kubernetes`); only `statuses` etc. are special-cased, not `status` itself. (b) the `ies → y` rule fires whenever
  the letter before `ies` is a consonant (`movies`, `cookies`). (c) the `ches/shes/xes/sses` rule strips `es` from words
  whose singular ends in `e` (`caches`). (d) no handling of `-oes`, `-ves`, `-ices`, `-yses`.
- Trigger / Repro: `specs/singular.yaml` — full CRUD groups at `/status`, `/movies`, `/caches`, `/cookies`, `/analyses`,
  `/dns`, `/news`, `/kubernetes`, `/leaves`, `/heroes`, `/indices` generate
  ```
  resource_statu.go  resource_movy.go  resource_cach.go  resource_cooky.go  resource_analyse.go  resource_dn.go
  resource_new.go    resource_kubernete.go  resource_leave.go  resource_heroe.go  resource_indice.go
  ```
  i.e. Terraform types `t1_statu`, `t1_movy`, `t1_cach`, `t1_cooky`, `t1_dn`, `t1_new`, `t1_kubernete`, … with no diagnostic.

<a id="xfc-24"></a>

### XFC-24 Word splitting mangles plural acronyms and mixed-case tokens (`userIDs` → `user_i_ds`, `APIs` → `ap_is`, `IPv4Address` → `i_pv4_address`)
- Severity: low
- Category: bug (naming quality; names are public provider surface)
- Location: pkg/transformer/normalizer_naming.go:170-217 (`splitWords`, the `unicode.IsUpper(prev) && unicode.IsLower(next)` rule)
- Evidence: reproduced     Confidence: confirmed
- What: the "upper followed by lower starts a new word" rule treats the last capital of an acronym as the start of the
  next word even when the lowercase tail is just a plural `s` or a version suffix.
- Trigger: `userIDs`, `APIs`, `URLs`, `IPv4Address`, `OAuth2Token`.
- Repro: same `specs/names.yaml` run → attributes `"user_i_ds"`, `"ap_is"`, `"i_pv4_address"`.

<a id="xfc-25"></a>

### XFC-25 Other schema shapes silently downgraded: `properties` + `additionalProperties: <schema>`, multi-type unions, item-less arrays
- Severity: low
- Category: silent-drop
- Location: pkg/transformer/resource_schema.go:174-186 (`nonUnionSchemaIRFromSpec`: `additionalProperties` is consulted only when there are no `properties`; item-less array / unknown type → `TypeDynamic`); pkg/transformer/from_parser.go:1480-1505 (`schemaTypeString`: multi-type → `""`)
- Evidence: reproduced     Confidence: confirmed
- What: (a) an object declaring both fixed `properties` and a typed `additionalProperties` schema keeps the properties and
  drops the map part — values under undeclared keys are unmanageable and lost on read — with no diagnostic (only the
  boolean `additionalProperties: true` form gets an Info). (b) `type: [string, integer]` (3.1) is mapped to the empty type
  and rendered Dynamic; the code comment says "fall back to Dynamic" but nothing is reported. (c) `type: array` without
  `items` → Dynamic, unreported.
- Trigger / Repro: `specs/shapes.yaml` —
  `mixed: {type: object, properties: {known: {type: string}}, additionalProperties: {type: integer}}` →
  `"mixed": SingleNestedAttribute{… Attributes: {"known": …}}`; `multi: {type: [string, integer]}` → `DynamicAttribute`;
  `bare_array: {type: array}` → `DynamicAttribute`. The run's only diagnostic is the unrelated import warning.
  (Cross-scope observation from the same run, generator side: `matrix: {type: array, items: {type: array, items: {type: integer}}}`
  is also rendered as `DynamicAttribute` without a diagnostic.)

<a id="xfc-26"></a>

### XFC-26 PUT-as-create is only recognized on paths that end in a parameter: upsert sub-resources and singletons are never inferred
- Severity: low
- Category: gap
- Location: pkg/transformer/crud.go:379-441 (`buildResourceCRUD`: Read/Update/Delete and the PUT-as-create fallback are taken only from an `instancePath` that "contains path parameters and is not the collection path itself")
- Evidence: reproduced     Confidence: confirmed
- What: `use_put_as_create` (default on) is documented as "an instance-path PUT with no collection POST is used as the
  Create (upsert)". A path whose last segment is static is always its own *collection* path, so a complete
  PUT+GET+DELETE lifecycle on e.g. `/buckets/{bucket}/policy` (bucket policy, branch protection, IAM policy — the most
  common upsert shape) or a GET+PUT singleton such as `/settings` has no instance path and is never a resource. The
  operations become a data source plus actions with no hint that an override (`generate_resource` + `*_operation`) is
  needed. `docs/usage.md` §Current limitations only mentions create-path ≠ read-path entities.
- Trigger / Repro: `specs/crud_static_tail.yaml` — `PUT|GET|DELETE /buckets/{bucket}/policy`, `PUT|GET /settings`:
  ```
  Generated constructs: Data sources: 2, Actions: 3            (Resources: 0)
  action_put_bucket_policy.go  action_delete_bucket_policy.go  action_put_settings.go  data_source_get_bucket_policy.go  data_source_get_settings.go
  ```
  no diagnostics.

<a id="xfc-27"></a>

### XFC-27 HEAD / OPTIONS / TRACE operations are dropped without a diagnostic
- Severity: low
- Category: silent-drop
- Location: pkg/transformer/from_parser.go:56-66 (`OperationsFromSpecWithOptions` registers only `pi.Get/Put/Post/Delete/Patch`; `parser.PathItem` also carries `Options`, `Head`, `Trace` — pkg/parser/spec.go:104-107)
- Evidence: reproduced     Confidence: confirmed
- What: the three remaining OpenAPI methods are parsed and then ignored by the operation map (and by the per-path pass in
  pkg/api). Callbacks, links and server overrides get explicit "not mapped" warnings; these operations get nothing.
- Trigger / Repro: `specs/misc2.yaml` declares `/ping` with only `head`, `options` and `trace` operations — the run's
  diagnostics contain no mention of `/ping`, `headPing`, `optPing` or `tracePing`, and nothing is generated for them.
- Duplicate of: [E2E-10](e2e-realworld.md#e2e-10) — same root cause; kept here for its additional evidence, not counted separately.

<a id="xfc-28"></a>

### XFC-28 CRUD name dedup compares un-normalized names; groups that only collide after snake-casing abort generation with advice that cannot work
- Severity: low
- Category: bug
- Location: pkg/transformer/crud.go:214-217, :284-319 (`dedupCRUDByName` keys on `ResourceCRUD.Name`, the raw singularized segment); the snake-casing happens afterwards in pkg/api/handler.go:2125
- Evidence: reproduced     Confidence: confirmed
- What: `/alert-policies` → `alert-policy` and `/alertPolicies` → `alertPolicy` are distinct to the dedup, then both become
  `alert_policy`. The rename machinery that exists for exactly this purpose never runs and the pipeline stops with an
  error telling the user to "rename the colliding operationIds" — the names are derived from the paths, not from operationIds.
- Trigger / Repro: `specs/misc.yaml` (full CRUD at `/alert-policies` and `/alertPolicies`)
  ```
  error: duplicate resource name "alert_policy": The following operations all produce the resource name "alert_policy": POST /alert-policies (operationId createAP1) and POST /alertPolicies (operationId createAP2). Rename the colliding operationIds in the spec, …
  spec cannot be generated: the provider IR contains error diagnostics (see above)
  ```

<a id="xfc-29"></a>

### XFC-29 Four normalizer files are dead but carry the tests; the code that actually runs is thinner, differently behaved, and partly duplicated in pkg/api
- Severity: low
- Category: maintainability + tests + docs
- Location: pkg/transformer/normalizer_allof.go, normalizer_polymorphism.go, normalizer_params.go, normalizer_security.go (every function unreachable from `cmd/eidos`: `scratchpad/out/deadcode.txt` lines 150-180; also `InferDataSources`, `InferListResources`, `HasFullCRUD`, `ToPascalCase`); live counterparts: pkg/transformer/from_parser.go:1093-1244 (allOf), :248-296 (parameter merge), pkg/api/handler.go (`mergePathParams`, `paramsFromOperation`, `providerServersIR`); pkg/transformer/doc.go:36-58
- Evidence: read-only (reachability confirmed with the deadcode listing and `grep` for non-test callers)     Confidence: confirmed
- What:
  - The live pipeline flattens `allOf` in `flattenCompositionInto`/`mergeAllOfSchemaSpec`, merges path/operation parameters
    in `parametersFromParser`, and converts unions in `unionSpecsFromParser`; the four normalizer files are only called by
    their own tests (51 `Test*` functions across `normalizer_{allof,polymorphism,params,security}_test.go`).
  - The tested dead code and the untested-by-name live code have drifted: the dead allOf merge folds
    description/nullable/format/enum/pattern/bounds and errors on conflicts (M-43/M-44), the live one drops them
    (findings 4, 16); the dead `propertiesToAttributes` dedupes colliding names at every depth, the live nested builder does
    not (finding 6); the dead `schemaToIR` applies `ApplyAdvancedKeywords`, the live path drops those keywords (finding 14).
    A green test suite therefore says little about shipped behavior in exactly these areas.
  - Live logic is duplicated across packages and has drifted too: server conversion exists in
    `parserServersToTransformer` (nil-guarded) and `pkg/api.providerServersIR` (panics on a null variable, finding 21);
    parameter merging exists in `parametersFromParser` and in `pkg/api` `mergePathParams`/`paramsFromOperation`.
  - `doc.go` lists `NormalizeOperationServers` as test-only although `warnOperationServerOverride` calls it in production,
    and omits `FlattenAllOf`, `ResolveOpenAPIParameterRefs`, `MergeOpenAPIParameters`, `NormalizeOperationOpenAPIParameters`,
    `HasFullCRUD` from its test-only list.
  - Comments point at documents that do not exist: "See AUDIT.md" (12 occurrences in Go sources; no tracked
    `AUDIT.md` exists in the repository) and "REMAINING_GAPS §N" (17 occurrences in pkg/transformer; the register was folded
    into PROJECT_DESIGN §23).
- Trigger: n/a (structural).

- Duplicate of: [ARCH-02](../AUDIT_FINDINGS.md#arch-02) — same root cause; kept here for its additional evidence, not counted separately.

## Not reviewed in this area

- `normalizer_allof.go`, `normalizer_polymorphism.go`, `normalizer_params.go`, `normalizer_security.go`: read once and
  confirmed unreachable from the CLI (deadcode listing + no non-test callers); not audited line by line for internal
  correctness (finding 29 covers the consequence). `InferDataSources`, `HasFullCRUD`, `ToPascalCase` likewise.
- Everything was exercised through the prebuilt CLI and generated providers; I did not run the package's unit tests or
  add throwaway tests in a scratch copy of the repo, so unexported helpers were only tested end to end.
- Read but not exercised: Swagger 2.0-specific paths (`createFormDataParams`, `formDataParamsFromRequestSchema`,
  `warnFormDataParameters`/`warnFormDataRequestBody`), `promoteNestedPathParameters`/`promoteNestedProperties`,
  `AddCreateResponseAttributes`, the `childRead` branch, `forcePutAsCreateIdentifiers` and PUT-as-create schemas, the
  top-level union wrapper (`unionWrapperAttribute`) and discriminated-union paths, `successfulResponse` selection
  (2XX wildcards, `default`-only), media-type selection, write-only/sensitive interplay, and the identifier heuristics
  `userSettableIdentifier`/`computedEchoedIdentifier` (suffix/prefix name matching looked false-positive-prone, e.g.
  `{username}` ↔ a `name` property, but I did not build a case).
- Read-only observations I could not turn into a reproduction (treat as leads, confidence uncertain):
  - `mergeAllOfSchemaSpec` (from_parser.go:1197-1208) appends to `dst.Required`, which still aliases the parser
    schema's `Required` slice (`out.Required = s.Required`; the aliasing is acknowledged only in `convertPropertiesInto`).
    If that slice has spare capacity, conversions of the same schema at different `cycleDepth` write the same backing array.
  - The schema memo is keyed on `(schema, cycleDepth)` but the result also depends on the path-local `visited` set
    (from_parser.go:891-902); sound only if the parser marks every cycle `Opaque`.
  - `mergeUpdateRequestSpec` returns the update body unchanged (including its `Required`) when the create has no body,
    which contradicts its own comment that update-required-only properties stay Optional.
  - `applyParamFlags` turns a request-only (Optional) attribute that shares a name with an optional query/header
    parameter into Optional+Computed although no response populates it.
- `pkg/ir`: `resource.go`, `schema.go`, `types.go`, `provider.go`, `datasource.go`, `server.go`, `validate.go` read as the
  target model only; the remaining IR files were not opened.
- Findings 21 and parts of 1, 7, 9 and 15 have their visible effect in `pkg/api` / `pkg/generator` (other reviewers'
  scope); I traced only as far as needed to confirm the trigger and the transformer-side cause.
