# Audit findings — Transformer — overrides, security, polymorphism, inference

Part of the [Eidos audit register](../AUDIT_FINDINGS.md) (summary, index and cross-cutting findings live there). Tracking only — nothing here has been fixed.

- Scope: `pkg/transformer/override.go`, `security.go`, `polymorphism.go`, `sensitive.go`, `writeonly.go`, `action.go`, `ephemeral.go`, `conditional.go`, `filter.go`
- Review status: complete (two reviewers)
- Lead check: Independently reproduced with a fresh spec: a capitalised `scheme: Bearer` generates a provider that never sends the token (only a runtime warning in Configure, no generation-time diagnostic). Other findings carry the reviewers' own reproductions.
- Findings: 20 (plus 1 recorded here that duplicate a finding in another area)

Paths such as `$S/...` and `$W/...` in reproductions are the reviewer's throwaway work directories, not part of the repository; the triggering spec fragment and the observed output are quoted inline.

## Reviewer's method notes

Scope: `pkg/transformer/{override,keywords_advanced,security,validator_inference,action,ephemeral,polymorphism,plan_modifier_inference,sensitive,conditional,filter,writeonly}.go`
(+ skim of `pkg/ir`, `pkg/config/config.go`; calls followed into `pkg/api/handler.go` / `pkg/generator` where needed).

Repro conventions: `EIDOS=<scratchpad>/bin/eidos`; specs/configs live in
`<scratchpad>/work/transformer-features/specs/`, outputs in `.../out/`.
Findings are listed in the order they were found, not by severity.

## Findings

<a id="xff-01"></a>

### XFF-01 camelCase `*Token` properties are not marked Sensitive (token rule only works on snake_case wire names)
- Severity: high
- Category: security
- Location: pkg/transformer/sensitive.go:44-72 (`looksSensitive`), :76-81 (`attrWireName`), :104 (`InferSensitiveAttributes`)
- Evidence: reproduced     Confidence: confirmed
- What: the "token" rule splits the lower-cased **wire** name on `_` and tests the last segment:
  ```go
  lower := strings.ToLower(name)            // name = attrWireName(attr) → "accessToken"
  ...
  segs := strings.Split(lower, "_")         // ["accesstoken"]
  if len(segs) > 0 && segs[len(segs)-1] == "token" { return true }
  ```
  `InferSensitiveAttributes` passes `attrWireName(*attr)`, i.e. the original OpenAPI property name whenever one was recorded. For a camelCase API (`accessToken`, `refreshToken`, `authToken`, `sessionToken`, `idToken`, `apiToken`, `bearerToken`) the lower-cased name has no `_`, so the rule never fires and the attribute is emitted without `Sensitive: true`. The same property spelled `access_token` is marked. The doc comment on `sensitiveSubstrings` claims "both camelCase and snake_case forms are caught"; that is true for the substring list only. Kebab-case wire names (`api-key`, `access-key`, `private-key`, `X-Auth-Token`) miss both rules for the same reason (the substring list has only `apikey`/`api_key` etc.).
  The inconsistency is visible in a single run: the paired list resource (whose attributes carry no WireName, so the snake_case name is checked) *does* warn that `access_token` is secret-named, while the managed resource built from the same schema leaves it in plain text.
- Trigger: any string property named `<something>Token` in camelCase on a managed resource, data source or ephemeral result → value shown in plan output / not redacted.
- Repro: `specs/base.yaml` (Pet with `accessToken: {type: string}` and `refresh_token: {type: string}`), `eidos generate --spec specs/base.yaml --output out/base`:
  ```
  out/base/internal/provider/resource_pet.go:
    "access_token":  schema.StringAttribute{Optional: true, Computed: true},
    "refresh_token": schema.StringAttribute{Optional: true, Computed: true, Sensitive: true},
  diagnostics:
    [warning] Secret-named attribute cannot be marked Sensitive: list resource acme_list_pets has a string attribute access_token whose name indicates a secret ...
  ```

<a id="xff-02"></a>

### XFF-02 `id_attribute` naming a missing (or camelCase-spelled) attribute silently un-wires the whole resource
- Severity: high
- Category: silent-drop
- Location: pkg/transformer/override.go:273-302 (`applyResourceIDOverride`), :306-313 (`schemaHasAttribute`)
- Evidence: reproduced     Confidence: confirmed
- What: the override is applied unconditionally and never validated against the schema:
  ```go
  if strings.TrimSpace(override.IDAttribute) != "" {
      old := r.IDAttribute
      r.IDAttribute = override.IDAttribute        // no existence check, no normalization
  ```
  `schemaHasAttribute` is consulted only to decide whether to *add* import wiring; nothing warns when the name is absent. Every other attribute-addressing override (`force_new`, `computed_attributes`, …) matches case-/underscore-insensitively, but `id_attribute` is compared exactly (`a.Name == name`), so the spec's own spelling (`accessToken`) does not match the sanitized attribute (`access_token`). Downstream, the generator cannot resolve the identifier and emits the unwired scaffold for all CRUD methods — with no generation-time diagnostic and exit code 0.
- Trigger: `id_attribute: identifier_typo` or `id_attribute: accessToken` on a resource that was fully wired by inference. Result: `Create/Read/Update/Delete` all become `resp.Diagnostics.AddError("Generated provider scaffold", "Create is not wired to a remote API endpoint.")`, the client field/Configure are dropped, and the `id` attribute loses `UseStateForUnknown`. Output lists no warning.
- Repro: `specs/base.yaml` + `specs/idcamel.gen.yaml`:
  ```yaml
  provider: {name: acme, version: 0.1.0}
  resource_overrides:
    - schema: pet
      id_attribute: accessToken     # attribute exists as access_token
  ```
  `eidos generate --spec specs/base.yaml --config specs/idcamel.gen.yaml --output out/x` → Diagnostics contain nothing about the override; `grep -c "not wired" out/x/internal/provider/resource_pet.go` → `4` (it is `0` without the override). Same with `id_attribute: identifier_typo` (`specs/typos.gen.yaml`).

<a id="xff-03"></a>

### XFF-03 `import_format` placeholders are not validated: a typo generates an ImportState that writes a nonexistent attribute
- Severity: medium
- Category: bug
- Location: pkg/transformer/override.go:643-658 (`applyResourceImportFormatOverride`), :739-764 (`warnComputedOnlyImportTarget` only inspects attributes that exist)
- Evidence: reproduced     Confidence: confirmed
- What: `r.ImportIDFormat = override.ImportFormat` is stored and `r.Importable = true` set whenever a read exists; the brace placeholders are only cross-checked for "Computed-only" (which iterates existing attributes, so an unknown name falls through silently). The comment in `applyResourceIDOverride` explicitly notes "a missing attribute would emit an ImportState that references a nonexistent model field" and guards the id path with `schemaHasAttribute`, but the import_format path has no such guard.
- Trigger: `import_format: "{nmae}:{species}"` (typo of `name`). Generation succeeds with no diagnostic; the provider compiles; `terraform import` then fails at runtime with a framework "attribute not found" error from `resp.State.SetAttribute(ctx, path.Root("nmae"), …)`.
- Repro: `specs/base.yaml` + `specs/importbad.gen.yaml` → `out/base__importbad/internal/provider/resource_pet.go:350`:
  ```go
  resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("nmae"), petImportIDParts[0])...)
  ```
- Duplicate of: [RES-23](gen-resource.md#res-23) — same root cause; kept here for its additional evidence, not counted separately.

<a id="xff-04"></a>

### XFF-04 `resource_name` (and the other `*_name` overrides) are written into the Terraform type name unsanitized
- Severity: medium
- Category: bug
- Location: pkg/transformer/override.go:263-271 (`applyResourceNameOverride`); same pattern at :1555-1560 (data source), :1587-1592 (action), :1616-1621 (ephemeral), :1737-1742 (function), :1886-1889 / :1904-1907 (variant renames)
- Evidence: reproduced     Confidence: confirmed
- What: `r.Name = override.ResourceName; r.TypeName = prefix + override.ResourceName` — no snake_case normalization and no validation, although `config.Validate` does not constrain the value either. File names are sanitized later by the generator, which hides the problem until `terraform validate`.
- Trigger: `resource_name: "My-Pet Store"` (or simply `MyPet`, `my-pet`). Terraform type names must match `[a-z0-9_]`; the generated provider registers an unusable type and no diagnostic is emitted.
- Repro: `specs/base.yaml` + `specs/badname.gen.yaml` (`resource_name: "My-Pet Store"`):
  ```
  out/base__badname/internal/provider/resource_my_pet_store.go:50:  resp.TypeName = "acme_My-Pet Store"
  out/base__badname/internal/provider/list_my_pet_store.go:35:      resp.TypeName = "acme_My-Pet Store"
  ```

<a id="xff-05"></a>

### XFF-05 `naming.resource_prefix` / `datasource_prefix` / `resource_suffix` corrupt the Terraform type name and silently disable `schema:`-matched overrides
- Severity: high
- Category: bug
- Location: pkg/transformer/override.go:71-103 (`applyNamingOverrides`, `withPrefixSuffix`); knock-on at :263-271 (`applyResourceNameOverride`), :159-167 (`resourceMatchesOverride`); pre-scan in pkg/api/handler.go:1047-1059
- Evidence: reproduced     Confidence: confirmed
- What: the prefix/suffix is concatenated onto `TypeName` as a whole, but `TypeName` already carries the provider prefix (`acme_pet`):
  ```go
  r.Name = withPrefixSuffix(r.Name, naming.ResourcePrefix, naming.ResourceSuffix)
  if r.TypeName != "" {
      r.TypeName = withPrefixSuffix(r.TypeName, naming.ResourcePrefix, naming.ResourceSuffix)   // "x_" + "acme_pet"
  ```
  Three separate consequences:
  1. The registered type is `x_acme_pet`, not `acme_x_pet`. Terraform derives the provider from the type's first `_`-segment, so the resource no longer belongs to provider `acme` by default. (The usage.md example `resource_prefix: mycloud_` yields `mycloud_mycloud_pet`.)
  2. Naming runs *before* per-resource overrides, so `Name` is now `x_pet` and a `resource_overrides` entry with `schema: pet` no longer matches in `applyResourceOverrides`. The "override did not match" warning is computed in `applyConfigOverrides` *before* `ApplyOverridesWithDiagnostics` (i.e. against the un-prefixed names), so nothing is reported: the override is dropped silently.
  3. `applyResourceNameOverride` derives the provider prefix with `strings.TrimSuffix(r.TypeName, r.Name)`; after naming, `x_pet` is not a suffix of `x_acme_pet`, so the "prefix" is the whole old type name and the result is `x_acme_pet` + `animal`.
- Trigger: any `naming:` block with a non-empty prefix/suffix.
- Repro (all with `specs/base.yaml`):
  ```yaml
  # specs/naming.gen.yaml
  naming: {resource_prefix: x_, datasource_prefix: d_}
  ```
  → `resource_x_pet.go: resp.TypeName = "x_acme_pet"`, `data_source_d_list_pets.go: resp.TypeName = "d_acme_list_pets"`.
  ```yaml
  # specs/namingov.gen.yaml
  naming: {resource_prefix: x_}
  resource_overrides:
    - schema: pet
      sensitive_attributes: [species]
      force_new: [species]
  ```
  → `"species": schema.StringAttribute{Optional: true, Computed: true}` (no Sensitive, no RequiresReplace) and **no diagnostic**; without the `naming:` block (`specs/noprefix.gen.yaml`) the same override yields `Sensitive: true, PlanModifiers: …RequiresReplace()`.
  ```yaml
  # specs/namingov2.gen.yaml
  naming: {resource_prefix: x_}
  resource_overrides:
    - operation: createPet
      resource_name: animal
  ```
  → `resource_animal.go: resp.TypeName = "x_acme_petanimal"`.


<!-- Findings below appended by a second reviewer (transformer-features-2). Repro specs/configs live in
<scratchpad>/work/transformer-features-2/specs/, outputs in .../out/, runner .../run.sh (`run.sh <spec> <cfg>` → generate --output --skip-build). -->

<a id="xff-06"></a>

### XFF-06 `split_resources` emits variant resources whose every attribute is Computed-only and whose create body never carries the discriminator
- Severity: high
- Category: bug
- Location: pkg/transformer/override.go:1820-1863 (`splitPolymorphicResources`), :1865-1874 (`topLevelUnionAttribute`); pkg/transformer/polymorphism.go:207-254 (`SplitResources`)
- Evidence: reproduced     Confidence: confirmed
- What: the split operates on the resource's single synthetic wrapper attribute, which `topLevelUnionAttribute` requires to be `Computed` (`if !attr.Computed || attr.Schema.Union == nil`). `SplitResources` copies each variant's attributes verbatim (`obj.Attributes = append(obj.Attributes, variant.Attributes...)`), i.e. the Computed-only, response-shaped nested attributes of that wrapper. No attribute is re-derived from the create request body, so spec-`required` inputs (`name`) become `Computed: true`. The discriminator attribute is then deleted (`filterAttributeByName(obj.Attributes, discProp)`) on the theory that "the Terraform resource type itself encodes the selected variant", but nothing injects the discriminator value into the request: both `acme_cat` and `acme_dog` POST the same generic `modelToJSONMap(&plan)` to `/pets`, so the API cannot tell which variant to create. The only diagnostic is the pre-split "no writable attributes" warning naming `acme_pet`, a resource that no longer exists in the output.
- Trigger: a top-level discriminated `oneOf` resource schema with `polymorphism.strategy: split_resources`, or any `polymorphism:` block at all (the named-object-variants heuristic then selects split). Result: `acme_cat`/`acme_dog` cannot be configured (every attribute Computed, `terraform apply` of `resource "acme_cat" { name = "x" }` fails with "Invalid Configuration for Read-Only Attribute"), and even if they could, the create payload omits `petType`. Exit code 0.
- Repro: `specs/poly.yaml` (Pet = oneOf[Cat, Dog] with `discriminator: {propertyName: petType}`, Cat/Dog `required: [petType, name]`) + `specs/split.gen.yaml` (`polymorphism: {strategy: split_resources}`): `run.sh poly split` →
  ```
  out/poly__split/internal/provider/resource_cat.go:48:
    Attributes: {"id": {Computed, UseStateForUnknown}, "meows": {Computed: true}, "name": {Computed: true}, "password": {Computed: true, Sensitive: true}}
  resource_cat.go:71-82:  body, err := modelToJSONMap(&plan) ... NewRequest(ctx, http.MethodPost, "/pets", ...)   // no petType anywhere
  Diagnostics:
    [warning] Managed resource has no writable attributes: Resource acme_pet has no Required or Optional attributes ...
  ```

<a id="xff-07"></a>

### XFF-07 `polymorphism` config surface: `discriminator` keys are parsed and ignored, per-schema `strategy` is documented but rejected, and the "default" split heuristic only runs when a `polymorphism:` block exists
- Severity: medium
- Category: docs
- Location: pkg/config/config.go:663-682 (`DiscriminatorConfig`, `OneOfOverride.Discriminator`, `Variant.Discriminator`); pkg/transformer/override.go:1785-1791 (`applyPolymorphismOverrides` — `if cfg == nil { return }`), :1915-1937 (`toPolymorphismConfig` drops `Discriminator`); docs/usage.md:864-880; docs/PROJECT_DESIGN.md §12.2 ("Strategy selection precedence is: a per-schema `polymorphism.oneOf[i].strategy` override …")
- Evidence: reproduced     Confidence: confirmed
- What: three config/doc mismatches around the same feature:
  1. `polymorphism.oneOf[].discriminator` and `variants[].discriminator` (`property_name`, `mapping`) are documented in usage.md ("Each `oneOf` entry may declare a `discriminator` …") and unmarshalled into `config.DiscriminatorConfig`, but no non-test code reads them (`grep -rn Discriminator pkg/config pkg/api pkg/transformer` finds only the struct definitions; `toPolymorphismConfig` copies only `Schema`/`ResourceName`/`DatasourceName`). A user who supplies a discriminator for a spec that lacks one gets no effect and no diagnostic.
  2. PROJECT_DESIGN.md documents `polymorphism.oneOf[i].strategy` as the highest-precedence selector and `SelectStrategy` implements it (`o.Strategy`), but `config.OneOfOverride` has no `Strategy` field, so the strict YAML loader rejects the documented key and the code path is unreachable from `generator.yaml`.
  3. usage.md: "When no strategy is configured, a top-level `oneOf` whose variants are named object schemas splits by default". In fact the heuristic lives inside `applyPolymorphismOverrides`, which returns early when `cfg.Polymorphism == nil`; with no `polymorphism:` block (including no generator.yaml at all) the same spec produces the single `acme_pet` union resource. Adding an empty-strategy `polymorphism:` block silently switches the output to `acme_cat`/`acme_dog`.
- Trigger / Repro (spec `specs/poly.yaml`):
  ```
  run.sh poly heur        # generator.yaml with only provider: → internal/provider/resource_pet.go (no split)
  run.sh poly disc        # polymorphism: {oneOf: [{schema: Pet, discriminator: {property_name: kind, mapping: {c: Cat}}}]}
                          # → resource_cat.go / resource_dog.go (split by heuristic); "kind"/"c" appear nowhere in the output
  run.sh poly perschema   # adds `strategy: dynamic_union` under oneOf[0]
                          # → failed to load config ... yaml: unmarshal errors   EXIT=1
  ```

<a id="xff-08"></a>

### XFF-08 `sensitive_attributes` / `computed_attributes` / `exclude_attributes` entries and `datasource_overrides` that match nothing are silent no-ops
- Severity: medium
- Category: silent-drop
- Location: pkg/transformer/override.go:889-917 (`applyResourceAttributeOverrides`), :1199-1264 (`setAttributeFlag*` — no "matched nothing" accounting), :1089-1149 (`excludeAttributesAtPath`), :1548-1566 (`applyDatasourceOverrides` — takes no `diags`); contrast :928-952 (`applyForceNewOverride`) and :954-979 (`applyUseStateForUnknownOverride`), which do warn
- Evidence: reproduced     Confidence: confirmed
- What: `force_new` and `use_state_for_unknown` resolve each entry and emit "… entry matched no attribute" when it resolves to nothing. The sibling lists do not: `setAttributeFlag(&r.Schema, override.SensitiveAttributes, "sensitive")` is called without a diagnostics channel and returns `nil` whether or not any attribute matched; `computed_attributes` only warns for the "required request input" refusal; `excludeAttributesAtPath` filters and returns nothing. `applyDatasourceOverrides` has no `diags` parameter at all, and unlike `resource_overrides` (pre-scanned in `pkg/api/handler.go:1047-1059`) there is no no-match pre-scan for data source overrides. The `sensitive_attributes` case is the security-relevant one: the practitioner believes a secret is redacted and it is not, with nothing in the output to say so. `exclude_attributes` also cannot address a nested attribute by path (`owner.email` matches nothing, silently) — only bare names, which match at every depth.
- Trigger: a misspelled entry (`sensitive_attributes: [speceis]`, `computed_attributes: [nmae]`, `exclude_attributes: [ownr]`) or `datasource_overrides: [{operation: listPetz, datasource_name: all_pets}]`. Result: `species` stays non-Sensitive, `name` stays Required, `owner` stays, the data source keeps the name `list_pets`; no diagnostic, exit 0.
- Repro: `specs/base.yaml` + `specs/typos.gen.yaml` (above entries): `run.sh base typos` → Diagnostics list only the unrelated list-resource notes; `resource_pet.go`: `"species": schema.StringAttribute{Optional: true, Computed: true}`, `"name": schema.StringAttribute{Required: true}`, `"owner": schema.SingleNestedAttribute{...}`; `data_source_list_pets.go` still emitted.

<a id="xff-09"></a>

### XFF-09 A misspelled `operation` in action / ephemeral / list / function overrides fabricates a new, unwired construct instead of reporting a no-match
- Severity: medium
- Category: silent-drop
- Location: pkg/api/handler.go:1060-1102 (`applyConfigOverrides` — the `*FromOverride` fallbacks), :1793-1819 (`actionFromOverride`), :1821ff (`ephemeralFromOverride`); pkg/transformer/override.go:1660-1726 (`applyListResourceConfigSchema` / `primitiveTypeFromConfig`)
- Evidence: reproduced     Confidence: confirmed
- What: for every non-resource override, "no existing construct matched" is interpreted as "declare a new one": `preview.Actions = append(preview.Actions, actionFromOverride(ao, providerName))`. The only guard is `overrideOperationDoubleClaimed`, which fires only when the operation *does* resolve in the spec and is claimed by a resource. An operationId or `METHOD /path` that resolves to **no spec operation** is never checked, so a typo yields a new construct named after the typo, with no schema or mapping, whose body is the "not wired" scaffold. For actions and functions nothing is reported at generation time; for ephemerals the only signal is the generic "is not wired" warning, and for list resources "cannot be registered" — neither says the override referenced a nonexistent operation. Meanwhile the construct the user meant to modify is left untouched. Relatedly, `list_resource_overrides[].config_schema[].type` falls through `primitiveTypeFromConfig`'s `default: return ir.TypeDynamic`, so `type: strng` (or `array`/`object`) silently becomes a `DynamicAttribute`; `config.Validate` does not check the value.
- Trigger / Repro (`specs/base.yaml`):
  ```
  # specs/actiontypo.gen.yaml: action_overrides: [{operation: "POST /pets/{petId}/feeed"}]
  run.sh base actiontypo → new file action_post_pets_pet_id_feeed.go (TypeName "acme_post_pets_pet_id_feeed",
                           Invoke: AddError("Generated provider scaffold", "Invoke is not wired ...")); no diagnostic about it
  # specs/othertypo.gen.yaml: ephemeral createTokn, function lookupIpp, list resource "pett", config_schema type "strng"
  run.sh base othertypo → ephemeral_create_tokn.go, function_lookup_ipp.go (NewFuncError("Run is not wired ...")), list_pett.go;
                          list_pet.go: "status": listschema.DynamicAttribute{Required: true}
  ```

<a id="xff-10"></a>

### XFF-10 `write_only_attributes[].path` is documented for nested attributes but never read: the nested secret stays in state and an unrelated top-level attribute is invented
- Severity: medium
- Category: bug
- Location: pkg/config/config.go:419-424 (`WriteOnlyAttribute.Path`); pkg/transformer/override.go:1456-1494 (`addWriteOnlyAttributes` — only `add.Name`, only `obj.Attributes` at the top level); docs/usage.md:538-545
- Evidence: reproduced     Confidence: confirmed
- What: usage.md: "`path` | Dotted location within the resource schema (e.g. `owner.password` for a nested attribute)". No code reads `Path` (`grep -rn WriteOnlyAttribute pkg cmd` → only config + `addWriteOnlyAttributes`). `addWriteOnlyAttributes` looks the name up with `findAttributeIndex(obj.Attributes, name)` at the top level only; when absent it *appends* a new top-level `Optional` string attribute with that leaf name, which the generator then renders as `<name>_wo` + `<name>_wo_version`. The nested attribute the user pointed at is not touched.
- Trigger: `write_only_attributes: [{name: password, path: owner.password, sensitive: true}]` on a resource whose `owner` object has a `password` property. Result: `owner.password` remains `Optional+Computed` and is persisted in state (Sensitive only because of name inference), and a new top-level `password_wo`/`password_wo_version` pair appears that maps to no API field. No diagnostic.
- Repro: `specs/base.yaml` + `specs/wo.gen.yaml`: `run.sh base wo` → `resource_pet.go`:
  ```
  "owner": schema.SingleNestedAttribute{Optional: true, Computed: true, Attributes: {..., "password": schema.StringAttribute{Optional: true, Computed: true, Sensitive: true}}},
  "password_wo": schema.StringAttribute{Optional: true, Sensitive: true, WriteOnly: true},
  "password_wo_version": schema.Int64Attribute{... Optional: true}
  ```

<a id="xff-11"></a>

### XFF-11 HTTP auth scheme names are matched case-sensitively by the interceptor generator: `scheme: Bearer` / `Basic` exposes the credential attribute but never sends it
- Severity: high
- Category: bug
- Location: pkg/generator/provider_auth.go:213-239 (`httpAuthStmts`: `switch scheme.Scheme { case "basic": … case "bearer": …`); contrast pkg/transformer/security.go:177 (`mapHTTP`: `switch strings.ToLower(scheme.Scheme)`), :220 (`bearerSchemeCount`: `strings.EqualFold`), :445-450 (`findSchemeByAuthConfig`: `EqualFold`)
- Evidence: reproduced     Confidence: confirmed
- What: HTTP auth-scheme tokens are case-insensitive (RFC 7235 §2.1; OpenAPI's `scheme` field refers to the IANA registry) and `Bearer`/`Basic` capitalisation is common in real specs. The transformer lowercases before mapping, so the provider schema gets `bearer_token` (or `username`/`password`), but the generator's interceptor switch compares the raw value, falls to `default: return nil`, and the scheme is then treated as unsupported. The generated provider accepts the token and sends every request unauthenticated; the only signal is a runtime `AddWarning("Unsupported authentication scheme", …)` in `Configure` — nothing at generation time, exit code 0. The same mismatch affects `scheme: Basic`.
- Trigger: `components.securitySchemes.tok: {type: http, scheme: Bearer}` with `security: [{tok: []}]`.
- Repro: `specs/bearercap.yaml` (base.yaml + that scheme): `run.sh bearercap ""` → generation diagnostics mention nothing about auth;
  ```
  out/bearercap/internal/provider/provider.go:51:  "bearer_token": schema.StringAttribute{... Optional: true, Sensitive: true}
  out/bearercap/internal/provider/provider.go:66:  resp.Diagnostics.AddWarning("Unsupported authentication scheme", "Security scheme \"tok\" (type http) ... eidos has no generated interceptor for it, so requests will not be authenticated by this scheme. Supported schemes: ... HTTP bearer ...")
  grep -c BearerAuth out/bearercap/internal/provider/provider.go → 0
  ```

<a id="xff-12"></a>

### XFF-12 `security.scheme` naming no declared scheme silently produces a provider with no authentication (and the documented example uses a scheme *type*, not a name)
- Severity: high
- Category: silent-drop
- Location: pkg/api/handler.go:1690-1695 (`buildSecuritySchemes`: `if selectedScheme != "" && name != selectedScheme { continue }`), :1650ff (`warnUndeclaredSecuritySchemes` — skips validation when a scheme is selected); docs/usage.md:771-780
- Evidence: reproduced     Confidence: confirmed
- What: the selector is compared exactly against `components.securitySchemes` keys and nothing checks that it matched. A value that matches no key filters out every scheme, so the provider is generated with no auth attributes and no interceptors. The undeclared-scheme validator explicitly skips this case ("When generator.yaml selects a single scheme, requirements naming other schemes are intentionally not applied and are not validated"). The usage.md example is `security: {scheme: apiKey}` — `apiKey` is a scheme *type*; for a spec whose apiKey scheme is named `ApiKeyAuth`/`api_key`/`key`, copying the documented example yields an unauthenticated provider.
- Trigger: `security: {scheme: kye}` (typo) or `security: {scheme: apiKey}` with a spec that declares `key: {type: apiKey, ...}`. Result: no `api_key` provider attribute, no `APIKeyAuth` interceptor, no diagnostic, exit 0; every request goes out unauthenticated.
- Repro: `specs/key.yaml` (base.yaml + `securitySchemes.key: {type: apiKey, in: header, name: X-Key}`, `security: [{key: []}]`) + `specs/selbad.gen.yaml`: `run.sh key selbad` → no auth-related diagnostic; `grep -c 'api_key\|APIKeyAuth' out/key__selbad/internal/provider/provider.go` → `0` (without the config the attribute and interceptor are present).

<a id="xff-13"></a>

### XFF-13 Declaring an unsupported security scheme (mutualTLS, HTTP digest/other) aborts generation even when no operation uses it
- Severity: medium
- Category: gap
- Location: pkg/transformer/security.go:33-45 (`MapSecuritySchemeToProviderConfig` default branch), :175-196 (`mapHTTP` default); pkg/api/handler.go:1754-1762 (`applySecurityConfigAttributes` → `diagnostics.Error`)
- Evidence: reproduced     Confidence: confirmed
- What: every scheme in `components.securitySchemes` is mapped, used or not, and an unmapped type returns an error that the handler turns into an `Error` diagnostic, so the whole spec "cannot be generated". OpenAPI 3.1 `mutualTLS` and HTTP schemes other than basic/bearer (`digest`, `hoba`, `negotiate`, `aws4-hmac-sha256`-style custom values) are common as *additional* declarations next to a supported scheme. The project's own pattern for other unsupported schemes (OAuth2 implicit, per the runtime "Unsupported authentication scheme" warning) is to warn and continue; here the generator refuses outright. Neither `mutualTLS` nor `digest` is mentioned in docs/usage.md or PROJECT_DESIGN.md. The only workaround, `security.scheme`, can select exactly one scheme, so a spec with two supported schemes plus an mTLS declaration cannot be generated with both supported schemes.
- Trigger / Repro: base.yaml + `securitySchemes: {key: {type: apiKey, in: header, name: X-Key}, dig: {type: http, scheme: digest}}`, `security: [{key: []}]` (`specs/digest.yaml`; `specs/mtls.yaml` is the 3.1 `mutualTLS` variant):
  ```
  run.sh digest "" --dry-run → error: Failed to map security scheme to provider config: scheme "dig": unsupported HTTP security scheme "digest"
                               spec cannot be generated ...   EXIT=1
  run.sh mtls "" --dry-run   → error: ... scheme "mtls": unsupported security scheme type "mutualTLS"   EXIT=1
  ```

<a id="xff-14"></a>

### XFF-14 Secret-named list/set/map-of-string attributes are never marked Sensitive and are not warned about
- Severity: medium
- Category: security
- Location: pkg/transformer/sensitive.go:44-56 (`looksSensitive` — `if schema.Collection != nil || … { return false }`), :104-121 (`InferSensitiveAttributes`)
- Evidence: reproduced     Confidence: confirmed
- What: the type guard excludes every collection to avoid "redacting a whole object", but a list/set/map whose *elements are strings* is exactly the shape of `apiKeys`, `secrets`, `passwords`, `credentials`, `client_secrets`, `env`-style secret maps. Terraform's `Sensitive` is an attribute-level flag that is valid on `ListAttribute`/`SetAttribute`/`MapAttribute`, so these could be marked; instead they are left in plain text in plan output with no diagnostic (unlike action/list-resource attributes, which at least get `WarnUnmarkableSensitive`). Related: there is no spec-level escape hatch — the parser honours `x-terraform-force-new` (pkg/transformer/from_parser.go:969) but no `x-sensitive`/`x-terraform-sensitive`-style extension, so the only fix is a `sensitive_attributes` override (whose typos are silent, see above). Also note that a property declared `writeOnly: true` with a non-secret name (`pin`) gets neither WriteOnly nor Sensitive and is persisted in state in plain text (root cause already recorded: `writeOnly` is not auto-detected).
- Trigger: `apiKeys: {type: array, items: {type: string}}`, `secrets: {type: object, additionalProperties: {type: string}}` on a managed resource.
- Repro: `specs/sens.yaml` (base.yaml + those properties + `pin: {type: string, writeOnly: true}`): `run.sh sens ""` → no related diagnostic;
  ```
  "api_keys": schema.ListAttribute{Optional: true, Computed: true, ElementType: types.StringType}
  "secrets":  schema.MapAttribute{Optional: true, Computed: true, ElementType: types.StringType}
  "pin":      schema.StringAttribute{Optional: true, Computed: true}
  ```

<a id="xff-15"></a>

### XFF-15 `path_params` / `path_param_transforms` warnings are emitted in random map-iteration order
- Severity: low
- Category: nondeterminism
- Location: pkg/transformer/override.go:417-438 (`applyResourcePathParamOverride`: `for op, m := range override.PathParams` / `for placeholder, attr := range m`), :465-483 (`applyResourcePathParamTransforms`: `for placeholder, transform := range override.PathParamTransforms`)
- Evidence: reproduced     Confidence: confirmed
- What: both loops range directly over YAML-sourced maps and append a Warning per bad entry, so the diagnostics list (printed by `generate`, returned by `POST /api/v1/validate` and the MCP tools) changes order run to run. Diagnostics are not sorted downstream (no sort in pkg/diagnostics or cmd/eidos/generate.go). The generated files themselves were byte-identical across runs (the IR maps are consumed sorted), so this is limited to diagnostic output — but it breaks golden/snapshot testing of diagnostics and diff-based CI checks of `--dry-run` output.
- Trigger: a `path_params` / `path_param_transforms` override with two or more invalid entries.
- Repro: `specs/pp.gen.yaml` (`path_params: {read: {a: x, b: y, c: z, d: w}, delete: {e: x, f: y}}`, four transforms on unknown placeholders):
  ```
  for i in 1..6: run.sh base pp --dry-run | grep path_param | md5sum
  → c670bf…, f6c1f7…, 84b1f2…, 420b62…, a68dd9…, ed328a…   (six different orders)
  ```

<a id="xff-16"></a>

### XFF-16 Polymorphic split runs after every resource override: split resources cannot be targeted by `resource_overrides`, and most of the parent's overrides are silently discarded
- Severity: medium
- Category: silent-drop
- Location: pkg/transformer/override.go:37-63 (`ApplyOverridesWithDiagnostics` — `applyResourceOverrides` before `applyPolymorphismOverrides`), :1850-1860 (`splitPolymorphicResources` copies only `CRUDMapping`, `Importable`, `ImportIDFormat`, `Timeouts`, `SourceOperation`)
- Evidence: reproduced     Confidence: confirmed
- What: the split replaces the parent `ResourceIR` with fresh `ResourceIR{Name, TypeName, Description: variant.Description, Schema}` values, after per-resource overrides have already been applied to the parent. Everything else the parent carried is dropped without a diagnostic: `Description` (override or spec), `IDAttribute`, `AllowComputedImport`, `DeprecationMessage`, `SchemaVersion`/`StateUpgrades`, `PathParamOverrides`, `PathParamTransforms`, `ConditionalDelete`/`ETagTrackingDisabled`, `ExcludedAttributes`, `IncludeCreateResponseAttributes`, `Tags`, `IdentitySchema`, `OverrideCreated`, `CollectionPath`. Conversely, a `resource_overrides` entry that names a variant (`schema: cat`) is evaluated before the variant exists, so it is reported as "did not match any generated resource" although `acme_cat` is in the output — there is no way to apply `force_new`, `sensitive_attributes`, `id_attribute`, `import_format`, etc. to a split resource.
- Trigger: `polymorphism: {strategy: split_resources}` plus `resource_overrides` on either the parent (`schema: pet`) or a variant (`schema: cat`).
- Repro: `specs/poly.yaml` + `specs/splitov.gen.yaml` (`schema: cat` → `sensitive_attributes: [name]`; `schema: pet` → `description: "Custom pet"`, `timeouts`): `run.sh poly splitov` →
  ```
  [warning] resource override did not match any generated resource: resource_overrides entry schema=cat matched no resource; it is ignored.
  grep -rl "Custom pet" out/poly__splitov/ → (nothing)    # parent description override lost; timeouts survive (copied)
  ```

<a id="xff-17"></a>

### XFF-17 `list_resource_overrides`: the documented-required `resource:` key never matches, so the override fabricates an unwired list resource that evicts the real one; per-list `pagination` params are ignored
- Severity: medium
- Category: bug
- Location: pkg/api/handler.go:1357-1364 (`matchingListResourceIndex` — matches on `lo.Operation` only, never `lo.Resource`), :1085-1093 (`applyConfigOverrides` list branch); pkg/transformer/override.go:1633-1648 (`applyListResourceOverrides` — copies only `Pagination.Style`); pkg/generator/list_crud.go:417-433 (hard-coded `"page"` / `"cursor"` / `"next"`); docs/usage.md:622-650
- Evidence: reproduced     Confidence: confirmed
- What: usage.md documents `resource` as "**Required.** Type name of the matching managed resource" and `operation` as optional. In the API layer the existing-construct check ignores `resource`, so a `resource:`-only entry is always treated as "declare a new list resource": `listResourceFromOverride` appends an unwired scaffold named `pet`, which then claims the managed-resource pairing; the inferred, wired list resource is demoted to `list_pets` and dropped from registration ("cannot be registered; terraform query will not expose it"). The override's `config_schema` lands on the scaffold. Following the doc example literally (both `resource` and `operation`) instead triggers a config warning "both operation and resource are set; operation takes precedence and resource is ignored". Separately, of the per-list `pagination` block only `style` is consumed: `page_param`, `per_page_param`, `cursor_field`, `next_link_header`, `total_count_header` are validated but never reach the list resource, whose generated code hard-codes `params.Set("page", …)`.
- Trigger / Repro (`specs/base.yaml`):
  ```
  # specs/listov2.gen.yaml: list_resource_overrides: [{resource: pet, config_schema: [{name: status, type: string, optional: true}]}]
  run.sh base listov2 →
    [warning] list resource "list_pets" cannot be registered; terraform query will not expose it ... already claimed by another list resource.
    list_pet.go:35  stream.Results = ... NewErrorDiagnostic("Generated provider scaffold", "List is not wired to a remote API endpoint.")
    (without the override, the same spec yields a wired, registered list_pet.go calling client.ListAllPages)
  # specs/listov.gen.yaml: the usage.md example (resource+operation, pagination {style: offset, page_param: pg, per_page_param: sz})
  run.sh base listov →
    warning: list_resource_overrides[0]: both operation and resource are set; operation takes precedence and resource is ignored
    list_pet.go:140 params.Set("page", "1") / :170 p.Set("page", ...)   # "pg"/"sz" appear nowhere
  ```
- Also observed as: [DCS-08](docs.md#dcs-08).

<a id="xff-18"></a>

### XFF-18 `include_operations` allow-list is bypassed by every operation without an `operationId` (and `skip_operations` cannot target them)
- Severity: medium
- Category: bug
- Location: pkg/transformer/filter.go:93-123 (`FilterSpecOperations`: `if op == nil || strings.TrimSpace(op.OperationID) == "" { continue }`)
- Evidence: reproduced     Confidence: confirmed
- What: operations lacking an `operationId` are skipped *before* the include/skip test, so they are always kept. For `skip_operations` that is merely a gap (there is no way to name them — patterns match the operationId only, not `METHOD /path` as the other override families accept). For `include_operations`, documented as "when non-empty, only matching operations are kept", it inverts the guarantee: the user restricts the provider to five operations and still gets every un-named operation in the spec, including mutating ones wired to real HTTP calls. No diagnostic says operations were kept because they had no id.
- Trigger: `include_operations: [listPets, getPet, createPet, updatePet, deletePet]` on a spec that also has `POST /admin/wipe` and `GET /secrets` without `operationId` (common in hand-written and Swagger 2.0 specs).
- Repro: `specs/noopid.yaml` + `specs/incl.gen.yaml`: `run.sh noopid incl` → output includes `action_post_admin_wipe.go` (Invoke wired: `r.client.NewRequest(ctx, http.MethodPost, "/admin/wipe", nil)`) and `data_source_get_secrets.go`; diagnostics say nothing about them.

<a id="xff-19"></a>

### XFF-19 `exclude_attributes` may remove the identifier (or a create-required body field) with no diagnostic; excluding the id silently un-wires all CRUD
- Severity: medium
- Category: silent-drop
- Location: pkg/transformer/override.go:910-915 (`applyResourceAttributeOverrides` → `excludeAttributesAtPath`), :1089-1149 (`excludeAttributesAtPath` — no check against `r.IDAttribute`, path placeholders, import format, or the create body's `required` list)
- Evidence: reproduced     Confidence: confirmed
- What: exclusion removes the attribute from every level of the schema without asking whether anything depends on it. Excluding the resource's `IDAttribute` (or the attribute that fills a `{petId}` placeholder) leaves the generator unable to build the read/update/delete paths, so every CRUD body falls back to the "not wired" scaffold — the same silent outcome as the already-reported `id_attribute` typo, but reached via a different override. Excluding a property the create request body lists as `required` produces a provider whose Create always omits it (the API rejects it), again with no warning. Bare names also match at every depth (unlike `force_new`, which was deliberately scoped to top-level for exactly this reason), so `exclude_attributes: [name]` would also strip any nested `name`.
- Trigger: `exclude_attributes: [id]` (`specs/exid2.gen.yaml`) or `exclude_attributes: [name]` where Pet `required: [name]` (`specs/exid.gen.yaml`).
- Repro: `run.sh base exid2` → no related diagnostic, `grep -c "not wired" out/base__exid2/internal/provider/resource_pet.go` → `4` (0 without the override). `run.sh base exid` → no diagnostic; `name` gone from the schema and therefore from the create body.

<a id="xff-20"></a>

### XFF-20 Discriminated union whose variants declare the same property with different types is silently downgraded to a Dynamic attribute
- Severity: low
- Category: silent-drop
- Location: pkg/transformer/polymorphism.go:150-158 (`ApplyDynamicUnion` returns `conflicting attribute %q across union variants`); error discarded at pkg/transformer/resource_schema.go:70-73 (`typedUnionSchema`: `if merged, err := ApplyDynamicUnion(&s); err == nil && …`) and pkg/generator/internal/schema/polymorphism.go:21-24 (`if err != nil || … { return nil }`)
- Evidence: reproduced     Confidence: confirmed
- What: `ApplyDynamicUnion` correctly detects that two variants declare the same property with incompatible types and returns an error, but both callers treat any error as "not mergeable" and fall back without emitting a diagnostic. At top level the union then renders as an untyped `DynamicAttribute`, losing all variant structure, the discriminator validator and per-attribute typing; the only clue in the output is the generic "no writable attributes" warning. The specific reason (which property conflicts, in which variants) never reaches the user. Same for the `discriminator with an empty property name` error (L-103), which the comment says is "surfaced as an explicit error" but is likewise swallowed by these callers.
- Trigger: `Pet: oneOf [Cat, Dog]` with discriminator `petType`, where `Cat.meows: boolean` and `Dog.meows: integer`.
- Repro: `specs/polyconf.yaml`: `run.sh polyconf ""` → `resource_pet.go: Attributes: {"pet": schema.DynamicAttribute{Computed: true}}` (the non-conflicting `specs/poly.yaml` yields a `SingleNestedAttribute` with `DiscriminatorValidator("pet_type", "cat", "dog")`); no diagnostic mentions `meows` or the conflict.

<a id="xff-21"></a>

### XFF-21 Documented override keys that are parsed but never applied: `ephemeral_resource_overrides[].result_fields` (incl. `sensitive`), `function_overrides[].return_type` / `type`
- Severity: medium
- Category: gap
- Location: pkg/config/config.go:494 (`EphemeralOverride.ResultFields`), `FunctionOverride.ReturnType`/`.Type`; consumers: none outside pkg/config and the round-trip writer pkg/generator/config_generator.go:376/682 (`grep -rn "ResultFields\|fo.ReturnType\|fo.Type" pkg/api pkg/transformer` → nothing); pkg/transformer/override.go:1609-1631 (`applyEphemeralOverrides`), :1728-1748 (`applyFunctionOverrides`); pkg/api/handler.go:1388-1406 (`applyFunctionOverrideExtras` — arguments only); docs/usage.md:597-620, :654-672
- Evidence: reproduced (result_fields); read-only (function keys)     Confidence: confirmed
- What: usage.md's `ephemeral_resource_overrides` example declares `result_fields: [{name: access_key_id, type: string, sensitive: true}]` and the table lists `result_fields | Output fields exposed by the ephemeral resource`. Neither the API layer nor the transformer reads the field: no attribute is added, no type is changed, and `sensitive: true` is not applied — the round-trip config generator even *writes* `result_fields` back out, reinforcing the impression that it is honoured. Likewise `function_overrides[].return_type` and `type` are documented but only `name` and `arguments` are consumed. No diagnostic is emitted for any of them.
- Trigger: `specs/eph.yaml` (base.yaml + `POST /credentials/temporary` returning `{sessionName, expiresIn}`) + `specs/eph.gen.yaml`:
  ```yaml
  ephemeral_resource_overrides:
    - operation: createTempCreds
      name: temp_creds
      result_fields:
        - {name: session_name, type: string, sensitive: true}
        - {name: region, type: string}
  ```
- Repro: `run.sh eph eph` → no diagnostic; `ephemeral_temp_creds.go`:
  ```
  Attributes: {"expires_in": ephemeralschema.Int64Attribute{Computed: true}, "session_name": ephemeralschema.StringAttribute{Computed: true}}
  ```
  (rename applied; `session_name` not Sensitive; `region` absent.)
- Also observed as: [DCS-01](docs.md#dcs-01).

## Not reviewed in this area

(Second reviewer; the first reviewer's run ended without a Not covered section.)

- `pkg/transformer/security.go`: the scheme→attribute mapping, `ApplyAuthOverrides` and its flow checks were read in full. Not exercised end to end: Swagger 2.0 `securityDefinitions` (`basic`, `oauth2` `application`/`accessCode` flows), how OAuth2 scopes reach the runtime token request, and AND-vs-OR requirement semantics. A quick run with global `[{key, tok}]` (AND), operation `security: []` and a per-operation `[{tok}]` produced plausible wiring (`client.WithSchemes("tok")` on the delete), but I did not check the runtime selection logic in the generated client.
- `pkg/transformer/conditional.go`: read in full, plus the `applyConditionalHeaders` call site in `pkg/api/handler.go`. No defect found. Note that only resource CRUD mappings get If-Match/If-None-Match handling, and other conditional headers (`If-Unmodified-Since`, `If-Modified-Since`) stay ordinary header attributes.
- `pkg/transformer/action.go` live helpers (`ObjectSchemaFromOperationWithDiagnostics`, `disambiguateBodyCollision`, `requestBodyAttributes`, `schemaIRFromSpec`, `requestNestedAttributesFromSpec`) and `ephemeral.go` `ResultSchemaFromResponseWithDiagnostics`: skimmed only, with no targeted repros.
- `writeonly.go` `ApplyWriteOnlyAttributesWithDiagnostics`: read in full. I found no separate defect: it forces `Sensitive=true`, so `write_only_attributes[].sensitive: false` has no effect, which is harmless. Nested write-only inside set-nested attributes (a framework restriction) is unreachable today because `writeOnly` is not auto-detected and the override is top-level only.
- `override.go`: `state_upgrades` entries that name nonexistent attributes, `timeouts` / `global_timeouts` edge cases, and the `applyResourceDescriptionOverride` / `allow_computed_import` paths were not exercised. `polymorphism.go` `findVariantOverride` matches `o.Schema != baseName` case-sensitively (unlike the variant compare), which I did not reproduce. With a discriminator but no `mapping`, the generated `DiscriminatorValidator("pet_type")` accepts any value, because implicit schema-name mapping is not derived. I noted that but did not write it up.
- `generation.<kind>.include/exclude` filtering is live in `pkg/generator` (`ProviderFilterFromConfig`), which is outside this scope. Not reviewed.
