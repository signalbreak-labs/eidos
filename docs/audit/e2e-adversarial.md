# Audit findings — End-to-end — adversarial synthetic specs

Part of the [Eidos audit register](../AUDIT_FINDINGS.md) (summary, index and cross-cutting findings live there). Tracking only — nothing here has been fixed.

- Scope: full pipeline on single-construct edge-case specs
- Review status: complete (two reviewers; about 300 single-construct variants, each generated, built and vetted)
- Lead check: Independently reproduced with fresh minimal specs: an RE2-incompatible `pattern` aborts write-mode generation while `--dry-run` exits 0; an `x-` extension key under `paths` is rejected (scalar) or becomes a data source (object); an `openIdConnect` scheme fails write mode. Re-ran the reviewer's framework probes: `x-terraform-force-new` on an unset optional attribute plans a replacement on an unrelated change; a union nested in a union fails to decode after a successful create.
- Findings: 15 (plus 8 recorded here that duplicate a finding in another area)

Paths such as `$S/...` and `$W/...` in reproductions are the reviewer's throwaway work directories, not part of the repository; the triggering spec fragment and the observed output are quoted inline.

## Reviewer's method notes

Scratch dir: `$S/work/e2e-adversarial`

- `specs/` — every variant spec (`base.yaml` is the full-CRUD base; variants are JSON unless the name starts with `y_`).
- `gen/mk_*.py` — the scripts that derive the variants from the base.
- `bin/run.sh <spec>` — dry-run + write + `go mod tidy` / `go build` / `go vet` / `go test` / `gofmt -l`; logs land in `runs/<variant>/` (`dry.out`, `gen.err`, `build.log`, `vet.log`, `test.log`, `out/`).
- `bin/diag.sh <variant>...` — prints the matrix row + non-boilerplate diagnostics.

Method note: the base spec (`specs/base.yaml`: `/widgets` GET+POST, `/widgets/{id}` GET+PUT+DELETE, one `Widget` schema, apiKey security) generates, builds, vets and passes its own generated tests, so every failure below is attributable to the single construct the variant adds.

Environment note (not a finding): generated `go test ./...` runs a `TestAcc…Lifecycle` test that starts a real provider over a Unix socket under `$TMPDIR`. The audit `TMPDIR` is 111 characters, over the 108-byte socket-path limit, so the test step is run with a short `TMPDIR` (`~/.cache/claude-eidos-build/tmp/adv`). With that, the base spec passes.

**Coverage matrix**

Two passes. Columns: `dry` / `gen` = exit code of `eidos generate --dry-run` / `--output`; `build` / `vet` = exit code in the generated provider after `GOFLAGS=-mod=mod go mod tidy`; `test` = generated `go test ./...` (short `TMPDIR`; `-` = not run); `gofmt` = `gofmt -l .` clean.

**Pass 1 (648 variants, scratch dir `work/e2e-adversarial`)**

Families run: operations/paths (`o_*`, 159), media types (`o_body_*`, `o_resp_*`), composition and scale (`c_*`, 59, including 2,000 properties, 30/60/120-level nesting, every recursion shape), types and constraints (`ty_*`, 139), text in every sink (`t_*`, 132), names and identifiers (`n_*`, 156), YAML lexer (`y_*`, 3). The per-variant rows are in `work/e2e-adversarial/full_*.txt` (build/vet/test), `dry_*.txt`, and `runs/<variant>/row.txt`. `work/e2e-adversarial-2/prev_rows.txt` has them with Terraform-CLI-install failures marked `test=env`. Every variant whose dry-run, generation, build or vet failed is attributed to a finding (the variant lists in ADV-01…ADV-14). The previous reviewer had not triaged the 74 generated-test failures (`test=1`). They were triaged in pass 2:

| Pass-1 variants with `test=1` | Cause | ID |
|---|---|---|
| `t_example_*` (15), `ty_pattern_enum`, `_minlen`, `_uuid`, `_slashes`, `_newline`, `_backtick`, `ty_minitems_required`, `ty_exclusive_degenerate` | placeholder value ignores the emitted pattern / size / bound validator | GTD-06, ADV-10 |
| `ty_arr_arr_*`, `ty_arr_map_*`, `ty_map_arr_*`, `ty_map_map_*`, `ty_unique` (array-of-array member) | Dynamic + tuple vs list | ADV-05 |
| `t_enum_*`, `t_all_ctrl`, `t_all_nul`, `t_all_hclinterp` | Go-quoted HCL literals | ADV-11 / GTD-05 |
| `n_empty`, `n_sym_19..21`, `n_uni_*`, `n_path_14`, `o_header_weird_name` | invalid attribute names | ADV-12 |
| `ty_enum_float` | float enum validator | ADV-07 |
| `ty_len_beyond_int` | int overflow of bound | ADV-06 |
| `ty_minmax_inverted`, `ty_minmax_len_inverted`, `ty_minmax_items_inverted`, `ty_minlen_negative` | inverted/negative bounds | **new** (this report: "Inverted or negative bounds …") |
| `c_oneof_nested` | nested union cannot be decoded | **new** (this report: "A `oneOf`/`anyOf` nested directly inside another union …") |
| `t_title_tfprefix` | provider type `terraform-provider-foo` | **new** (this report: "`info.title` starting with `terraform-provider-` …") |
| `o_body_xml`, `o_body_textxml`, `o_body_xml_keywords` | provider sends XML correctly (`mapToXML`); the generated mock JSON-decodes every body | GTD-27 |
| `o_update_204`, `o_create_204` | coverage tests mock a body on 204; 204-only create has no id | E2E-22 (+RES-04) |
| `o_composite_same_name_as_prop` | parent path param `{name}` = body `name`; update changes identity | RES-02 |
| `c_60res` | generated test suite exceeds `go test`'s 10 min default (TF_ACC forced) | GTD-02 |
| the remaining `test=env` rows | Terraform CLI download race when tests ran in parallel | environment, not a finding |

**Pass 2 (200 variants + probes, scratch dir `work/e2e-adversarial-2`)**

Families run: document level (`d_*`: servers, components, paths, info, webhooks, the same API written as JSON vs YAML vs Swagger 2.0 vs 3.1), security (`s_*`, `s20_*`: every scheme type and flow, AND/OR/optional/override/undeclared requirements), extensions (`x_*`, `xe*`, `x20_*`: every `x-*` Eidos honors, with legal and illegal values, near-miss spellings, misplacement, and placement on each object type), 3.1 type arrays and nullable everywhere (`n31_*`, `n30_*`), and text injection aimed at Go directives (`t_*`: `//go:build ignore`, `//go:generate`, `//nolint`, a newline followed by Go code, `*/` followed by Go code, a 20k-line description). Generated by `gen/mk_doc.py`, `mk_ext.py`, `mk_ext2.py`, `mk_text2.py`, `mk_eq2.py`, run with `bin/run.sh` (`NOTEST=1`), and generated tests then run for the 93 `d_/s_/n3x_/x20_/x_pag_/x_fn_*` variants. "Handled correctly?" = read the relevant generated file (schema, client wiring, docs/example) and judged it.

Additional notes:
- **Equivalence:** `d_eq_yaml`, `d_eq_json`, `d_eq_31`, `d_eq_20` (the base spec in four forms) and `eq2_30`/`eq2_30j`/`eq2_31`/`eq2_20` (a 13-property spec using nullable, exclusive bounds, formats, enum, set, map, nested object, readOnly/writeOnly, query/header params in each version's own syntax) produce **byte-identical** provider trees (`diff -r` empty). This was checked directly in `work/e2e-adversarial-2/eq/`.
- **Scale:** `c_500res` (500 CRUD resources, 1,002 paths) generates in 10.3 s at 443 MB RSS and produces 4,525 Go files. `go build` takes 2 m 33 s at 2.5 GB RSS; `go vet` passes (41 s); gofmt is clean.
- **Text:** none of the Go-directive payloads reaches column 0 of a generated `.go` file; descriptions land only in quoted string literals or safely prefixed comments. The HCL/Markdown sinks behave as already recorded (ADV-11, GTD-05, GTD-14).

| Variant | dry | gen | build | vet | test | gofmt | Handled correctly? | Known ID / note |
|---|---|---|---|---|---|---|---|---|
| `c_union_in_union` | 0 | 0 | 0 | 0 | - | ok | NEW | **new: nested union cannot be decoded (create orphans object)** |
| `d_31_dialect` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `d_31_webhooks_only` | 0 | 0 | 0 | 0 | 0 | ok | yes | warning: webhook not mapped |
| `d_components_empty_schemas` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `d_eq_20` | 0 | 0 | 0 | 0 | 0 | ok | yes | JSON/YAML/3.1/2.0 forms of base: byte-identical output (also `eq2_*` richer spec, see Notes) |
| `d_eq_31` | 0 | 0 | 0 | 0 | 0 | ok | yes | JSON/YAML/3.1/2.0 forms of base: byte-identical output (also `eq2_*` richer spec, see Notes) |
| `d_eq_json` | 0 | 0 | 0 | 0 | 0 | ok | yes | JSON/YAML/3.1/2.0 forms of base: byte-identical output (also `eq2_*` richer spec, see Notes) |
| `d_eq_yaml` | 0 | 0 | 0 | 0 | 0 | ok | yes | JSON/YAML/3.1/2.0 forms of base: byte-identical output (also `eq2_*` richer spec, see Notes) |
| `d_info_empty` | 1 | 1 | - | - | - | - | yes | correct errors: info.title / info.version required |
| `d_info_minimal` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `d_many_servers` | 0 | 0 | 0 | 0 | 0 | ok | yes | first server used; `endpoint` overrides |
| `d_no_components` | 0 | 0 | 0 | 0 | 0 | ok | yes | inline schemas |
| `d_no_servers` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-21 (empty base URL, no diagnostic) |
| `d_paths_empty` | 0 | 0 | 0 | 0 | 0 | ok | yes | empty provider, no warning |
| `d_paths_empty_nocomp` | 0 | 0 | 0 | 0 | 0 | ok | yes | empty provider, no warning |
| `d_server_relative` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-21 |
| `d_server_trailing_slash` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `d_server_userinfo_query` | 0 | 0 | 0 | 0 | 0 | ok | known | PRV-22 (userinfo kept in base URL) |
| `d_server_vars` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-21 (`{region}` left in base URL) |
| `d_servers_empty` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-21 |
| `d_tags_extdocs` | 0 | 0 | 0 | 0 | 0 | ok | known | DCS-16 (tags/externalDocs ignored) |
| `n30_allof_ref_nullable` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `n30_arr_items_nullable` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `n30_enum_null` | 0 | 0 | 0 | 0 | 0 | ok | yes | null member dropped |
| `n30_id_nullable` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `n30_map_values_nullable` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `n30_obj_nullable` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `n30_required_nullable` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `n30_root_nullable` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `n31_anyof_ref_null` | 0 | 0 | 0 | 0 | 0 | ok | NEW | **new: same (`size.size`)** |
| `n31_arr_null_items_null` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `n31_const_untyped` | 0 | 0 | 0 | 0 | 0 | ok | known | SCH-05 / XFC-25 (untyped const → Dynamic) |
| `n31_content_encoding` | 0 | 0 | 0 | 0 | 0 | ok | yes | plain string |
| `n31_dependent_required` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-14 |
| `n31_enum_null` | 0 | 0 | 0 | 0 | 0 | ok | yes | null member dropped from OneOf |
| `n31_examples_array` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `n31_exclusive_numeric` | 0 | 0 | 0 | 0 | 0 | ok | yes | Int64ExclusiveMinimum/Maximum |
| `n31_fastapi_optional` | 0 | 0 | 0 | 0 | - | ok | NEW | **new: same** |
| `n31_if_then` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-14 |
| `n31_int_null` | 0 | 0 | 0 | 0 | 0 | ok | yes | `type: [integer, null]` → Int64 |
| `n31_multi_type` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-25 (multi-type → Dynamic) |
| `n31_multi_type_null` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-25 |
| `n31_nullable_keyword` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `n31_obj_null` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `n31_oneof_null` | 0 | 0 | 0 | 0 | 0 | ok | NEW | **new: nullable union → one-member union object** |
| `n31_pattern_props` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-14 / ARCH-01 |
| `n31_prefix_items` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-25 / PRS-17 (prefixItems → Dynamic, then ADV-05 tuple) |
| `n31_ref_sibling` | 0 | 0 | 0 | 0 | 0 | ok | yes | 3.1 `$ref` sibling description kept |
| `n31_required_str_null` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `n31_root_obj_null` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `n31_type_null` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-25 (shape downgraded to Dynamic, no diagnostic) |
| `n31_type_null_arr` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-25 |
| `n31_uneval_props` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-14 (boolean-schema warning only) |
| `s20_apikey_query` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `s20_basic` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `s20_oauth_accesscode` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `s20_oauth_application` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `s_and` | 0 | 0 | 0 | 0 | 0 | ok | yes | both interceptors |
| `s_apikey_authz_header` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `s_apikey_cookie` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `s_apikey_query` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `s_basic` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `s_bearer` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `s_declared_unused` | 0 | 0 | 0 | 0 | 0 | ok | known | PRV-27 (unused basic scheme also applied when configured) |
| `s_digest` | 1 | 1 | - | - | - | - | known | XFF-13 (unsupported scheme aborts) |
| `s_mtls` | 1 | 1 | - | - | - | - | known | XFF-13 |
| `s_no_security_with_scheme` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `s_none_global_op` | 0 | 0 | 0 | 0 | 0 | ok | yes | single op-level requirement applied |
| `s_oauth_all_flows` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `s_oauth_authcode` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `s_oauth_cc` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `s_oauth_implicit` | 0 | 1 | - | - | - | - | known | E2E-01 |
| `s_oauth_password` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `s_oauth_relative_tokenurl` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `s_oidc` | 0 | 1 | - | - | - | - | NEW | **new: openIdConnect cannot be generated** |
| `s_op_disables` | 0 | 0 | 0 | 0 | 0 | ok | known | PRV-27 (CRUD ignores per-operation security; `security: []` op still sends key) |
| `s_optional` | 0 | 0 | 0 | 0 | 0 | ok | yes | `WithDefaultSecurity([]string{}, {"k"})` resolves correctly |
| `s_or` | 0 | 0 | 0 | 0 | 1 | ok | NEW | **new: generated acceptance mock demands all OR'd schemes** |
| `s_scheme_name_weird` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `s_two_apikeys` | 0 | 0 | 0 | 0 | 0 | ok | yes |  |
| `s_two_apikeys_same_header` | 0 | 0 | 0 | 0 | 1 | ok | NEW | **new: same (OR'd mock)** |
| `s_undefined_req` | 0 | 0 | 0 | 0 | 0 | ok | yes | warning: requirement dropped |
| `t_all_gobuild` | 0 | 0 | 0 | 0 | - | ok | yes | Go literals quoted, comments safe, no directive reaches column 0 |
| `t_all_gobuild_only` | 0 | 0 | 0 | 0 | - | ok | yes | Go literals quoted, comments safe, no directive reaches column 0 |
| `t_all_gocode` | 0 | 0 | 0 | 0 | - | ok | yes | Go literals quoted, comments safe, no directive reaches column 0 |
| `t_all_gocode_cclose` | 0 | 0 | 0 | 0 | - | ok | yes | Go literals quoted, comments safe, no directive reaches column 0 |
| `t_all_godirective` | 0 | 0 | 0 | 0 | - | ok | yes | Go literals quoted, comments safe, no directive reaches column 0 |
| `t_all_gonolint` | 0 | 0 | 0 | 0 | - | ok | yes | Go literals quoted, comments safe, no directive reaches column 0 |
| `t_all_huge_20k_lines` | 0 | 0 | 0 | 0 | - | ok | yes | Go literals quoted, comments safe, no directive reaches column 0 |
| `t_all_tfmd_frontmatter` | 0 | 0 | 0 | 0 | - | ok | yes | Go literals quoted, comments safe, no directive reaches column 0 |
| `t_desc_gobuild` | 0 | 0 | 0 | 0 | - | ok | yes | Go literals quoted, comments safe, no directive reaches column 0 |
| `t_desc_gobuild_only` | 0 | 0 | 0 | 0 | - | ok | yes | Go literals quoted, comments safe, no directive reaches column 0 |
| `t_desc_gocode` | 0 | 0 | 0 | 0 | - | ok | yes | Go literals quoted, comments safe, no directive reaches column 0 |
| `t_desc_gocode_cclose` | 0 | 0 | 0 | 0 | - | ok | yes | Go literals quoted, comments safe, no directive reaches column 0 |
| `t_desc_godirective` | 0 | 0 | 0 | 0 | - | ok | yes | Go literals quoted, comments safe, no directive reaches column 0 |
| `t_desc_gonolint` | 0 | 0 | 0 | 0 | - | ok | yes | Go literals quoted, comments safe, no directive reaches column 0 |
| `t_desc_huge_20k_lines` | 0 | 0 | 0 | 0 | - | ok | yes | Go literals quoted, comments safe, no directive reaches column 0 |
| `t_desc_tfmd_frontmatter` | 0 | 0 | 0 | 0 | - | ok | yes | Go literals quoted, comments safe, no directive reaches column 0 |
| `x20_bare_nullable` | 0 | 0 | 0 | 0 | 0 | ok | yes | info: unsupported keyword |
| `x20_collfmt_pipes` | 0 | 0 | 0 | 0 | 0 | ok | known | ADV-08 (array style warning) |
| `x20_isnullable` | 0 | 0 | 0 | 0 | 0 | ok | yes | unknown extension ignored (correct) |
| `x20_nullable` | 0 | 0 | 0 | 0 | 0 | ok | yes | accepted (nullable has no TF effect) |
| `x20_nullable_str` | 0 | 0 | 0 | 0 | 0 | ok | yes | warning: must be boolean |
| `x_action_and_list` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): conflict resolved silently |
| `x_action_get_1` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): value ignored silently |
| `x_action_get_TRUE` | 0 | 0 | 0 | 0 | - | ok | yes | marker honored |
| `x_action_get_false` | 0 | 0 | 0 | 0 | - | ok | yes |  |
| `x_action_get_miss_case` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_action_get_miss_plural` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_action_get_miss_tf` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_action_get_miss_underscore` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_action_get_obj` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): value ignored silently |
| `x_action_get_strtrue` | 0 | 0 | 0 | 0 | - | ok | yes | marker honored |
| `x_action_get_true` | 0 | 0 | 0 | 0 | 0 | ok | yes | marker honored |
| `x_action_get_yes` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): value ignored silently |
| `x_action_on_create` | 0 | 0 | 0 | 0 | - | ok | known | E2E-04 mechanism (`groupIsResource`): whole resource silently removed |
| `x_action_on_pathitem` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): ignored silently |
| `x_action_post_true` | 0 | 0 | 0 | 0 | - | ok | yes | marker honored |
| `x_ephemeral_get_1` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): value ignored silently |
| `x_ephemeral_get_TRUE` | 0 | 0 | 0 | 0 | - | ok | yes | marker honored |
| `x_ephemeral_get_false` | 0 | 0 | 0 | 0 | - | ok | yes |  |
| `x_ephemeral_get_miss_case` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_ephemeral_get_miss_plural` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_ephemeral_get_miss_tf` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_ephemeral_get_miss_underscore` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_ephemeral_get_obj` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): value ignored silently |
| `x_ephemeral_get_strtrue` | 0 | 0 | 0 | 0 | - | ok | yes | marker honored |
| `x_ephemeral_get_true` | 0 | 0 | 0 | 0 | 0 | ok | yes | marker honored |
| `x_ephemeral_get_yes` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): value ignored silently |
| `x_ephemeral_post_true` | 0 | 0 | 0 | 0 | - | ok | yes | marker honored |
| `x_fn_bare_forceNew` | 0 | 0 | 0 | 0 | - | ok | yes | info: unsupported keyword |
| `x_fn_false` | 0 | 0 | 0 | 0 | - | ok | yes |  |
| `x_fn_miss_case` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_fn_miss_force_new` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_fn_miss_forcenew` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_fn_miss_immutable` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_fn_miss_underscore` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_fn_nested` | 0 | 0 | 0 | 0 | 0 | ok | NEW | **new: same shape (nested Optional+Computed + RequiresReplace)** |
| `x_fn_on_param` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): ignored silently |
| `x_fn_on_readonly` | 0 | 0 | 0 | 0 | - | ok | NEW | **new: same (RequiresReplace before UseStateForUnknown)** |
| `x_fn_on_schema` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): ignored silently |
| `x_fn_optional` | 0 | 0 | 0 | 0 | - | ok | NEW | **new: unset force-new optional attr → replacement on every update** |
| `x_fn_strtrue` | 0 | 0 | 0 | 0 | - | ok | yes | required attr: RequiresReplace correct |
| `x_fn_true` | 0 | 0 | 0 | 0 | 0 | ok | yes | required attr: RequiresReplace correct |
| `x_function_get_1` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): value ignored silently |
| `x_function_get_TRUE` | 0 | 0 | 0 | 0 | - | ok | yes | marker honored (function never wired: BOD-13) |
| `x_function_get_false` | 0 | 0 | 0 | 0 | - | ok | yes |  |
| `x_function_get_miss_case` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_function_get_miss_plural` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_function_get_miss_tf` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_function_get_miss_underscore` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_function_get_obj` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): value ignored silently |
| `x_function_get_strtrue` | 0 | 0 | 0 | 0 | - | ok | yes | marker honored (function never wired: BOD-13) |
| `x_function_get_true` | 0 | 0 | 0 | 0 | 0 | ok | yes | marker honored (function never wired: BOD-13) |
| `x_function_get_yes` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): value ignored silently |
| `x_function_on_read` | 0 | 0 | 0 | 0 | - | ok | known | E2E-04 mechanism |
| `x_function_post_true` | 0 | 0 | 0 | 0 | - | ok | yes | marker honored (function never wired: BOD-13) |
| `x_list_get_1` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): value ignored silently |
| `x_list_get_TRUE` | 0 | 0 | 0 | 0 | - | ok | yes | marker honored (list w/o managed resource: warning, BOD-21/DCS-15) |
| `x_list_get_false` | 0 | 0 | 0 | 0 | - | ok | yes |  |
| `x_list_get_miss_case` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_list_get_miss_plural` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_list_get_miss_tf` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_list_get_miss_underscore` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): misspelling ignored silently |
| `x_list_get_obj` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): value ignored silently |
| `x_list_get_strtrue` | 0 | 0 | 0 | 0 | - | ok | yes | marker honored (list w/o managed resource: warning, BOD-21/DCS-15) |
| `x_list_get_true` | 0 | 0 | 0 | 0 | 0 | ok | yes | marker honored (list w/o managed resource: warning, BOD-21/DCS-15) |
| `x_list_get_yes` | 0 | 0 | 0 | 0 | - | ok | NEW | new (low): value ignored silently |
| `x_list_on_collection` | 0 | 0 | 0 | 0 | - | ok | yes | data source replaced by list resource (explicit) |
| `x_list_post_true` | 0 | 0 | 0 | 0 | - | ok | yes | marker honored (list w/o managed resource: warning, BOD-21/DCS-15) |
| `x_pag_bogus` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-15 (pagination detection discarded) |
| `x_pag_cursor` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-15 (pagination detection discarded) |
| `x_pag_link` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-15 (pagination detection discarded) |
| `x_pag_miss_paginated` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-15 (pagination detection discarded) |
| `x_pag_offset` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-15 (pagination detection discarded) |
| `x_pag_string` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-15 (pagination detection discarded) |
| `x_pag_true` | 0 | 0 | 0 | 0 | 0 | ok | known | XFC-15 (pagination detection discarded) |
| `x_unknown_everywhere` | 1 | 1 | - | - | - | - | NEW | **new: `paths.x-*` rejected** |
| `xe20_paths_scalar` | 1 | 1 | - | - | - | - | NEW | **new** |
| `xe20_responses_obj` | 1 | 1 | - | - | - | - | NEW | **new** |
| `xe31_components` | 1 | 1 | - | - | - | - | NEW | **new** |
| `xe31_paths_obj_get` | 0 | 0 | 0 | 0 | - | ok | NEW | **new** |
| `xe31_responses_obj` | 0 | 0 | 0 | 0 | - | ok | known | accepted only via PRS-08 (3.1 response description not required) |
| `xe_components` | 1 | 1 | - | - | - | - | NEW | **new: x-* under components** |
| `xe_components_schemas_scalar` | 0 | 0 | - | - | - | ok | yes | x-sch is a legal schema name; scalar is invalid (warning) |
| `xe_info` | 0 | 0 | - | - | - | ok | yes | x-* at this level ignored (correct) |
| `xe_mediatype` | 0 | 0 | - | - | - | ok | yes | x-* at this level ignored (correct) |
| `xe_op` | 0 | 0 | - | - | - | ok | yes | x-* at this level ignored (correct) |
| `xe_param` | 0 | 0 | - | - | - | ok | yes | x-* at this level ignored (correct) |
| `xe_pathitem` | 0 | 0 | - | - | - | ok | yes | x-* at this level ignored (correct) |
| `xe_paths_obj` | 0 | 0 | - | - | - | ok | NEW | **new: x-* under paths** |
| `xe_paths_obj_get` | 0 | 0 | 0 | 0 | - | ok | NEW | **new: x-* under paths** |
| `xe_paths_scalar` | 1 | 1 | - | - | - | - | NEW | **new: x-* under paths** |
| `xe_requestbody` | 0 | 0 | - | - | - | ok | yes | x-* at this level ignored (correct) |
| `xe_responses_obj` | 1 | 1 | - | - | - | - | NEW | **new: x-* under responses** |
| `xe_responses_scalar` | 0 | 0 | - | - | - | ok | NEW | **new**: accepted with a misleading `response has unexpected type` warning |
| `xe_root` | 0 | 0 | - | - | - | ok | yes | x-* at this level ignored (correct) |
| `xe_schema` | 0 | 0 | - | - | - | ok | yes | x-* at this level ignored (correct) |
| `xe_secscheme` | 0 | 0 | - | - | - | ok | yes | x-* at this level ignored (correct) |
| `xe_server` | 0 | 0 | - | - | - | ok | yes | x-* at this level ignored (correct) |

## Findings

<a id="adv-01"></a>

### ADV-01 Two properties that normalize to the same attribute name produce a non-compiling data source
- Severity: high
- Category: bug
- Location: pkg/transformer/resource_schema.go:218-236 (`nestedAttributesFromSpec`), pkg/transformer/action.go:454-475 (`requestNestedAttributesFromSpec`), pkg/transformer/resource_schema.go:1948-1975 (`ListResourceConfigSchema`) — none has the `seen` map that the top-level builders at resource_schema.go:521-534 and :1733-1745 have
- Evidence: reproduced     Confidence: confirmed
- What: When two properties of one schema normalize to the same Terraform attribute name (`fooBar` + `foo_bar`), the top-level attribute builders drop one and report `[warning] duplicate attribute after name normalization: properties "fooBar" and "foo_bar" both normalize to "foo_bar"; dropping "foo_bar"`. The nested builders do not: every object nested under a list/object attribute (here the `items` list of the collection data source) gets both attributes in one `map[string]schema.Attribute` literal, so the provider does not compile. Generation exits 0 and the only diagnostic is the top-level warning, which claims the collision was handled.
  ```go
  // resource_schema.go:218 nestedAttributesFromSpec — no dedupe
  for _, name := range names {
      prop := spec.Properties[name]
      attrs = append(attrs, ir.AttributeIR{Name: SanitizeAttributeName(name), WireName: name, …
  ```
  The same gap exists for list-resource config attributes built from operation parameters (`ListResourceConfigSchema`): query parameters `id`, `Id`, `ID` (parameter names are case-sensitive in OpenAPI) produce a model struct with three `Id` fields and a duplicate `"id"` map key, with no diagnostic at all.
- Trigger: any schema with two properties equal after snake_casing that is reachable as a nested object (array items of a collection GET, a nested object property), or two same-normalizing query parameters on a collection GET. Hit by `fooBar`/`foo_bar`, `ID`/`Id`/`id`, `Schema`/`schema`, `x`/`X`, `a.b`/`a b`/`a/b`/`a:b` (variants `n_collide_props`, `n_collide_props2`, `n_genident_props`, `n_single`, `n_sym_combo`, `n_param_query_list`).
- Repro: `specs/n_collide_props2.json` = base + two properties on `Widget`:
  ```yaml
  fooBar:  {type: string}
  foo_bar: {type: string}
  ```
  ```
  $ eidos generate --spec n_collide_props2.json --output out      # exit 0
  $ cd out && GOFLAGS=-mod=mod go mod tidy && go build ./...
  internal/provider/data_source_list_widgets.go:46: duplicate key "foo_bar" in map literal
  ```
  `specs/n_param_query_list.json` (query params `id`, `Id`, `ID`, `limit`, `LIMIT` on `GET /widgets`) → `internal/provider/list_widget.go:36:2: Id redeclared … list_widget.go:61: duplicate key "id" in map literal`, no diagnostic.

  Secondary issue in the same path: the survivor is chosen by sort order, not by exact match, so with `ID` + `id` the warning reads `properties "ID" and "id" both normalize to "id"; dropping "id"` — the real `id` property (the resource identifier) is the one dropped and the attribute's wire name becomes `ID`.

<a id="adv-02"></a>

### ADV-02 `--dry-run` reports success (exit 0, no error diagnostic) for specs whose real generation fails
- Severity: high
- Category: bug
- Location: pkg/generator/recorder.go:88-90 (`Run`: `case ModeRecord: return CollectFromProviderIR(provider, opts.CollectOptions), nil` — record mode only lists paths; `BuildConfigFromIR` validation, `FilesForProviderIR`, every `Render`, and `Harness.Generate`'s duplicate-path check run in `ModeWrite` only, recorder.go:91-113). The comment at recorder.go:78-80 states the intent that "a dry run fails the same way a write would", but only the schema-size check is shared.
- Evidence: reproduced     Confidence: confirmed
- What: `eidos generate --dry-run` exits 0 and prints a normal file list with only warning/info diagnostics, while `eidos generate --output` on the same spec exits 1 with `generation failed: …`. The docs position dry-run as the way to "preview the generated provider layout first" and the HTTP/MCP validation surfaces build on the same record mode, so a spec validated as good cannot actually be generated. Every failure below is also not a `pkg/diagnostics` diagnostic — it is a bare render/write error with no source location.
- Trigger / Repro (each is base + one construct; all `dry=0 gen=1`):
  | Variant | Construct | Write-mode error |
  |---|---|---|
  | `ty_pattern_lookahead` | `pattern: "^(?=.*[A-Z])(?=.*[0-9]).{8,}$"` (legal ECMA-262) | `render "internal/provider/resource_widget.go": invalid validator constraint: invalid pattern …: invalid or unsupported Perl syntax: (?=` |
  | `ty_pattern_backref`, `_possessive`, `_atomic`, `_lookbehind`, `_control`, `_unicode_escape`, `_huge_rep`, `_badrep`, `_invalid` | other non-RE2 / invalid patterns | same render error |
  | `ty_multipleof` | `type: integer, multipleOf: 0.5` | `invalid validator constraint: non-integer bound 0.5 for multiple_of on integer schema would be silently truncated` |
  | `n_sym_11` | property named ``a`b`` | ``render "internal/provider/resource_widget.go": reformat source: 35:41: expected ';', found b`` |
  | `n_test_suffix_res` | resources `widget` and `widget_test` | `duplicate output path: "internal/provider/resource_widget_test.go"` |
  | `n_opid_long` | 300-char operationId | `open …/docs/data-sources/list_www…_ws.md: file name too long` |
  | `t_title_accent`, `t_title_unicode` | `info.title: "Café API"` / `"名前 API"` | `invalid BuildConfig: ProviderName "café-api" must match "^[a-zA-Z0-9][a-zA-Z0-9-]*$"` |
  | `t_title_dotdot`, `_symbols`, `_underscore` | `info.title: ".."` / `"!!! ???"` / `"_"` | `render "generator.yaml": … provider.name is required` (plus a stray `log` line `sanitizeEnvSuffix: input "" sanitized to empty string, falling back to UNKNOWN`) |
  ```
  $ eidos generate --spec ty_pattern_lookahead.json --dry-run ; echo $?
  …Files that would be written (39): …
  0
  $ eidos generate --spec ty_pattern_lookahead.json --output out ; echo $?
  generation failed: write generated files: render "internal/provider/resource_widget.go": invalid validator constraint: invalid validator constraint: invalid pattern "^(?=.*[A-Z])(?=.*[0-9]).{8,}$": error parsing regexp: invalid or unsupported Perl syntax: `(?=`
  1
  ```
- Also observed as: [E2E-12](e2e-realworld.md#e2e-12), [PRV-16](gen-provider.md#prv-16).

<a id="adv-03"></a>

### ADV-03 A `pattern` that Go's RE2 cannot compile aborts the whole generation instead of emitting a diagnostic
- Severity: high
- Category: bug
- Location: pkg/generator/internal/schema/standard_validators.go:144-147 (`regexp.Compile(s.Pattern)` failure → `panic(ErrInvalidValidatorConstraint)`), converted to a render error in pkg/generator/harness.go:175-179 (`recoverRenderPanic`); same pattern for `multipleOf` at pkg/generator/internal/schema/validators.go:1345
- Evidence: reproduced     Confidence: confirmed
- What: OpenAPI `pattern` is an ECMA-262 regex. Lookahead (`(?=`), lookbehind, backreferences (`\1`), possessive/atomic groups, `\cA`, `\uXXXX` escapes and repeat counts above 1000 are all legal there but not in RE2. One such pattern on one managed-resource attribute fails generation of the entire provider with a render error (no `pkg/diagnostics` entry, no spec location, no way to continue). Password-complexity lookaheads are common in real specs. The fail-loud rule asks for a diagnostic on unsupported constructs; here the outcome is a hard failure that names a generated file rather than the spec property, and there is no documented `generator.yaml` escape hatch for a single attribute's pattern.
- Trigger: any string property with a non-RE2 pattern on a managed resource (see the table in the previous finding; 10 pattern variants affected). `\p{L}` (`ty_pattern_unicode_class`), named groups `(?<year>…)`, `\z` and the remaining RE2-compatible patterns generate fine.
- Repro: base + `p: {type: string, pattern: "^(a)\\1$"}` required on `Widget` → `eidos generate --output out` exits 1 with `invalid pattern "^(a)\\1$": error parsing regexp: invalid escape sequence: \1`.
- Duplicate of: [SCH-03](gen-schema.md#sch-03) — same root cause; kept here for its additional evidence, not counted separately.

<a id="adv-04"></a>

### ADV-04 Resource/list names ending in `_test` or a GOOS/GOARCH word produce Go files that the toolchain excludes: provider does not compile (or compiles only on one platform)
- Severity: high
- Category: bug
- Location: pkg/generator/resource.go:32 (`fmt.Sprintf("internal/provider/resource_%s.go", naming.SnakeCase(r.Name))`), pkg/generator/list.go:33 (`list_%s.go`), pkg/generator/datasource.go:30 (`data_source_%s.go`), pkg/generator/recorder.go:404/432 (same paths in record mode)
- Evidence: reproduced     Confidence: confirmed
- What: Generated file names embed the construct name verbatim. Go gives file-name suffixes meaning: `*_test.go` is a test file, and `*_<GOOS>.go` / `*_<GOARCH>.go` / `*_<GOOS>_<GOARCH>.go` carry an implicit build constraint. A resource whose name ends that way has its implementation file dropped from the build, while `provider.go` still references the type. No diagnostic is emitted and generation exits 0.
- Trigger:
  - a resource named `test` or `<x>_test` (any `/tests`, `/load_tests`, `/ab-tests` collection): `resource_test.go` / `list_test.go` are test files → `undefined: TestResource`. (`n_res_named_test`, `n_resname_provider_test`)
  - a resource `widget` plus a resource `widget_test`: both want `internal/provider/resource_widget_test.go` → write mode fails with `duplicate output path`, dry-run exits 0. (`n_test_suffix_res`)
  - a resource ending in `_wasm`, `_darwin_arm64`, …: file excluded on the build host → `undefined: ThingWasmResource`. (`n_ossuffix_wasm`, `n_ossuffix_darwin_arm64`)
  - a resource ending in `_linux` / `_amd64`: builds on the generating host but fails for every other target, i.e. the generated `.goreleaser.yml` cross-builds fail. (`n_ossuffix_linux`, `n_ossuffix_amd64`)
- Repro: `specs/n_res_named_test.json` = base + a second full-CRUD resource on `/tests` and `/tests/{id}`:
  ```
  $ eidos generate --spec n_res_named_test.json --output out   # exit 0, no diagnostic
  $ cd out && GOFLAGS=-mod=mod go mod tidy && go build ./...
  internal/provider/provider.go:115:11: undefined: TestResource
  internal/provider/provider.go:134:11: undefined: TestListResource
  $ cd runs/n_ossuffix_linux/out && go build ./... && GOOS=darwin go build ./...
  internal/provider/provider.go:115:11: undefined: ThingLinuxResource
  ```
- Duplicate of: [PRV-01](gen-provider.md#prv-01) — same root cause; kept here for its additional evidence, not counted separately.

<a id="adv-05"></a>

### ADV-05 A `DynamicAttribute` configured with a list always fails apply ("wrong final value type: tuple required"); arrays of arrays / arrays of maps are silently downgraded to it
- Severity: high
- Category: bug (+ silent-drop for the downgrade)
- Location: pkg/generator/internal/schema/json_convert.go:455-507 (generated `inferTFTypes`: a homogeneous JSON array becomes `tftypes.List`, an empty one `List{String}`); downgrade decided upstream of pkg/generator/internal/schema/model.go:95-100 (comment "nested collections (e.g. array of array)") with no diagnostic emitted anywhere
- Evidence: reproduced     Confidence: confirmed
- What: Two problems stack.
  1. A property typed `array` of `array` (or `array` of map / `additionalProperties`) is representable in the framework (`ListAttribute{ElementType: ListType{…}}`) but is emitted as `schema.DynamicAttribute{Optional: true, Computed: true}` / `types.Dynamic`. The dry-run and write output carry no diagnostic about the type loss (fail-loud violation), and the docs example for it is wrong (`m = ["example"]` for an array of arrays).
  2. A Dynamic attribute that the practitioner sets to a list literal is typed by Terraform as a **tuple**. After create, the provider rebuilds the value from the response JSON with `inferTFTypes`, which turns a homogeneous array into a **List**. Terraform then rejects the apply: the planned type and the final type differ. So every array-valued Dynamic attribute (the result of the downgrade above, and of any other Dynamic fallback) cannot be applied when set. The generated provider's own acceptance test fails for this reason.
- Trigger: `ty_arr_arr_str`, `ty_arr_arr_obj`, `ty_arr_arr_arr_int`, `ty_arr_map_str`, `ty_arr_map_obj`, `ty_map_arr_str`, `ty_map_arr_obj`, `ty_map_map_str`, `ty_map_map_obj` (all `build=0 vet=0 test=1`): every collection whose element is itself a collection.
- Repro: base + `m: {type: array, items: {type: array, items: {type: string}}}` on `Widget`.
  ```
  $ eidos generate --spec ty_arr_arr_str.json --output out     # exit 0; no diagnostic mentions "m"
  $ grep -o '"m": schema.DynamicAttribute{[^}]*}' out/internal/provider/resource_widget.go
  "m": schema.DynamicAttribute{Optional: true, Computed: true}
  $ cd out && go test ./internal/provider/ -run TestAccWidgetResourceLifecycle
  Error: Provider produced inconsistent result after apply
  When applying changes to advtest_widget.example, provider … produced an unexpected new value: .m: wrong final value type: tuple required.
  ```
  The generated test uses `m = []`; replacing it with `m = [["a", "b"], ["c"]]` (copy in `probe/dyn`) fails identically, so it is not an artifact of the empty placeholder.

<a id="adv-06"></a>

### ADV-06 Integer `minimum`/`maximum`/`enum` travel as float64: int64-limit and fractional bounds do not compile; large values are silently rounded or dropped
- Severity: high
- Category: bug (+ silent-drop)
- Location: pkg/generator/internal/schema/standard_validators.go:303-312 (`boundArg`: `if f == float64(int64(f)) { …INT… } return astgen.FloatLit(f)`), :161-171 (`intStandardValidatorExprs` enum closure: `f, ok := toFloat64(v); if !ok || f != float64(int64(f)) { return nil, false }` — member skipped, no diagnostic), :137-142 (`LengthBetween` from an already-overflowed int); the IR carries `Minimum`/`Maximum` as `*float64`
- Evidence: reproduced     Confidence: confirmed
- What: Integer constraints are converted through `float64` and back.
  1. `maximum: 9223372036854775807` (int64 max — the natural bound for `format: int64`) rounds to 2^63; `int64(f)` overflows, the integrality test fails, and the bound is emitted as a float literal: `int64validator.Between(-9223372036854775808, 9.223372036854776e+18)` → **does not compile**. Same for any bound beyond int64 (`18446744073709551615`, `1e30`).
  2. A fractional bound on an integer (`minimum: 0.5, maximum: 10.5`) is emitted verbatim: `int64validator.Between(0.5, 10.5)` → does not compile. (`multipleOf: 0.5` on an integer is caught as "would be silently truncated"; min/max are not.)
  3. Bounds above 2^53 are silently rounded: `minimum: 9007199254740993, maximum: 9007199254740995` → `Between(9007199254740992, 9007199254740996)`.
  4. Integer enum members that do not survive the round trip are silently dropped: `enum: [-9223372036854775808, 0, 9223372036854775807]` → `int64validator.OneOf(-9223372036854775808, 0)`. The generated validator now rejects a value the API documents as valid. No diagnostic.
  5. `maxLength: 9223372036854775808` → `stringvalidator.LengthBetween(1, -9223372036854775808)` → runtime `Invalid Validator Usage`.
- Trigger: `ty_int_at_limits`, `ty_int_required_min_big`, `ty_int_beyond_max`, `ty_int_beyond_min`, `ty_int_huge_bounds`, `ty_int_float_bounds` (all `build=1`); `ty_int_required_min`, `ty_int_enum_at_max`, `ty_int_enum_big`, `ty_len_beyond_int` (build ok, wrong validator).
- Repro: base + `n: {type: integer, format: int64, minimum: -9223372036854775808, maximum: 9223372036854775807}` (`specs/ty_int_at_limits.json`):
  ```
  $ eidos generate --spec ty_int_at_limits.json --output out    # exit 0, no diagnostic
  $ cd out && go build ./...
  internal/provider/resource_widget.go:53: cannot use 9.223372036854776e+18 (untyped float constant 9.22337e+18) as int64 value in argument to int64validator.Between (truncated)
  ```
- Duplicate of: [XFC-07](transformer-core.md#xfc-07) — same root cause; kept here for its additional evidence, not counted separately.

<a id="adv-07"></a>

### ADV-07 A `number` enum is emitted as `float64validator.OneOf`, which rejects valid members such as `0.1`
- Severity: medium
- Category: bug
- Location: pkg/generator/internal/schema/standard_validators.go:186-197 (`floatStandardValidatorExprs` → `float64validator.OneOf(args...)`)
- Evidence: reproduced     Confidence: confirmed
- What: `float64validator.OneOf` compares framework `Float64Value`s, whose equality is on the underlying `big.Float`. Terraform hands the provider a configured `0.1` at 512-bit precision, which is not equal to the 53-bit `0.1` baked into the validator, so every enum member that is not exactly representable in binary is rejected. The generated acceptance test fails on the generated example value.
- Trigger: `ty_enum_float`: `e: {type: number, enum: [0.1, 2.5, 1e10, 3]}`, required.
- Repro:
  ```
  $ grep -o 'float64validator[^)]*)' out/internal/provider/resource_widget.go
  float64validator.OneOf(0.1, 2.5, 1e+10, 3.0)
  $ go test ./internal/provider/ -run TestAccWidgetResourceLifecycle
  Error: Invalid Attribute Value Match
    16:   e = 0.1
  Attribute e value must be one of: ["0.100000" "2.500000" "10000000000.000000" "3.000000"], got: 0.100000
  ```

<a id="adv-08"></a>

### ADV-08 Operation inputs silently dropped or mis-serialized on managed resources: cookie parameters, DELETE request bodies, path `style`, `deepObject`, non-form array styles
- Severity: high
- Category: silent-drop
- Location: pkg/transformer/resource_schema.go:1514 (`collectOperationParameters`: `if in != "query" && in != "header" && (!childRead || in != "path") { continue }` — cookie parameters skipped, no diagnostic); :1795 and :1952 (`case "path", "query", "header": default: continue` — same for data sources / list config); :1575 (`newAttributeFromParam` calls `paramSchemaIR(p.in, p.typ, p.itemsType, p.style, nil, p.wireName)` — `diags == nil`, so the style warnings at :2003-2024 can never fire for managed-resource parameters); :2032-2040 (`paramSchemaIR` `default: return ir.SchemaIR{Type: ir.TypeString}` — an object-typed parameter becomes a String with no diagnostic); pkg/generator/resource_crud.go:2940-2949 (`wiredDeleteHelperBody` → `sendRequestStmts(plan.delete, "r", summary, "state", nil, …)` — the body argument is always nil)
- Evidence: reproduced     Confidence: confirmed
- What: Each of the following legal constructs disappears from (or is changed in) the generated HTTP request with exit 0 and **no diagnostic** — the dry-run shows only the two boilerplate base diagnostics. The provider builds and looks wired, so the failure only shows up as a 4xx from the real API.
  | Variant | Construct | What the generated provider does |
  |---|---|---|
  | `o_cookie_read`, `_create`, `_delete`, `_list` | `in: cookie, required: true` parameter | no attribute, no cookie sent; the string `session` does not occur in `resource_widget.go` or `client.go` |
  | `o_delete_body` | `DELETE` with `requestBody: {required: true, schema: {required: [reason]}}` | `r.client.NewRequest(ctx, http.MethodDelete, reqPath, nil)`; no `reason` attribute |
  | `o_path_style_matrix`, `o_path_style_label` | path parameter `style: matrix` / `label` | plain `url.PathEscape(id)` substitution (`/widgets/abc` instead of `/widgets/;id=abc` / `/widgets/.abc`) |
  | `o_query_object_deep_read` (also `_create`, `_list`, `o_query_object_form_*`) | query parameter `schema: {type: object, properties: {a, b}}`, `style: deepObject` | attribute `filter` is a `schema.StringAttribute`; request sends `?filter=<raw string>` instead of `?filter[a]=…&filter[b]=…` |
  | `o_query_array_pipe_read`, `o_query_array_space_read`, `…_create` | array query parameter `style: pipeDelimited` / `spaceDelimited`, `explode: false` | sent as repeated `tags=a&tags=b`. The same parameter on the collection GET (`o_query_array_pipe_list`) *does* get the warning "array query parameter serialized as repeated form values regardless of declared style" — the managed-resource path passes `nil` diagnostics |
- Trigger: any of the constructs above on an operation of a wired managed resource.
- Repro: base + on `GET /widgets/{id}`: `parameters: [{name: session, in: cookie, required: true, schema: {type: string}}]` (`specs/o_cookie_read.json`):
  ```
  $ eidos generate --spec o_cookie_read.json --dry-run | sed -n '/Diagnostics/,$p'
    [warning] import suppressed: …          # base boilerplate only
    [info] list resource "list_widgets" is paired …
  $ eidos generate --spec o_cookie_read.json --output out && grep -rci 'session\|cookie' out/internal/provider/resource_widget.go
  0
  ```
  `specs/o_delete_body.json` → `grep -n MethodDelete out/internal/provider/resource_widget.go` → `httpReq, err := r.client.NewRequest(ctx, http.MethodDelete, reqPath, nil)`.

<a id="adv-09"></a>

### ADV-09 Schema keywords `writeOnly`, `deprecated` and `additionalProperties` (next to `properties`) are dropped from managed resources with no diagnostic; the design doc says the first two are mapped
- Severity: medium
- Category: silent-drop (+ docs)
- Location: pkg/transformer/from_parser.go:967 (`WriteOnly: s.WriteOnly` is copied into `SchemaSpec`) but pkg/transformer/resource_schema.go:535-545 (`ManagedResourceSchema` builds `ir.AttributeIR{Name, WireName, WirePath, Schema, Description, ForceNew}` — no `WriteOnly`, no `Deprecated`); the only writers of `AttributeIR.WriteOnly` are the `generator.yaml` override path (pkg/transformer/override.go:1475, :1490) and the only writers of `Deprecated` are the *parameter* paths (resource_schema.go:1819-1821, :1968-1970); pkg/transformer/resource_schema.go:174-177 (`if len(spec.Properties) > 0 { return ir.SchemaIR{Attributes: nestedAttributesFromSpec(spec)} }` returns before `AdditionalProperties` is looked at). Docs: docs/PROJECT_DESIGN.md:281, :329 (`writeOnly: true` → `WriteOnly: true` + `Sensitive: true`, renamed `<name>_wo` with `<name>_wo_version`), :282, :348, :1554 (`deprecated: true` → `DeprecationMessage`)
- Evidence: reproduced     Confidence: confirmed
- What:
  | Variant | Spec | Generated attribute | Diagnostic |
  |---|---|---|---|
  | `ty_writeonly` | `pw: {type: string, writeOnly: true}` (required) | `"pw": schema.StringAttribute{Required: true}` — not `WriteOnly`, not `Sensitive`, not renamed; dry-run prints `Write-only attributes:0` | none |
  | `ty_writeonly_optional`, `ty_writeonly_obj` | optional string / object `writeOnly: true` | `Optional: true, Computed: true` | none |
  | `ty_deprecated` | `old: {type: string, deprecated: true}` | `"old": schema.StringAttribute{MarkdownDescription: "old", Optional: true, Computed: true}` — no `DeprecationMessage`, docs page does not mention deprecation | none |
  | `ty_deprecated_schema` | `deprecated: true` on the component schema | nothing | none |
  | `ty_deprecated_op` (control) | `deprecated: true` on the operations | handled: `DeprecationMessage: "This resource is deprecated."` | — |
  | `ty_ap_schema_props` | `m: {type: object, properties: {a: string}, additionalProperties: {type: integer}}` | `SingleNestedAttribute` with only `a`; the open-ended integer members cannot be set or read | none (the boolean form `additionalProperties: true` does get an Info "boolean additionalProperties schema dropped") |
  A `writeOnly` secret whose name is not on the secret-name list (`pw`, `initial_value`, …) is therefore stored in state and shown in plans in clear text, contrary to the documented mapping.
- Trigger: any `writeOnly` / `deprecated` schema property on a managed resource; any object with both `properties` and a schema-valued `additionalProperties`.
- Repro: base + `pw: {type: string, writeOnly: true}` required (`specs/ty_writeonly.json`):
  ```
  $ eidos generate --spec ty_writeonly.json --dry-run | grep -i write-only
    Write-only attributes:0
  $ grep -o '"pw": schema.StringAttribute{[^}]*}' out/internal/provider/resource_widget.go
  "pw": schema.StringAttribute{Required: true}
  ```
  (Probe `probe/wo`: with the mock changed to omit `pw` from every response the lifecycle test still passes, so the drop is a schema/secrecy problem, not an apply-time inconsistency.)

<a id="adv-10"></a>

### ADV-10 Example / acceptance-test placeholders ignore `minItems`: the generated config is rejected by the generated validator
- Severity: medium
- Category: bug (+ docs)
- Location: pkg/generator/example_values.go:35 (`schemaExampleLiteral`) — `MinItems`/`MaxItems` are not referenced anywhere in pkg/generator/example_values.go, examples.go or tests.go, while pkg/generator/internal/schema/standard_validators.go emits `listvalidator.SizeBetween` / `setvalidator.SizeAtLeast` from them
- Evidence: reproduced     Confidence: confirmed
- What: `docs/usage.md` §Current limitations and `PROJECT_DESIGN.md` §23.2 state that placeholder values "are derived from the same constraints the validators come from … so a generated config satisfies the generated validators by construction", with `pattern` as the only residual gap. Collection size is a second gap: a required list/set with `minItems > 1` gets a one-element placeholder (`["example"]`), so `examples/resources/<name>/resource.tf` is invalid and the generated `TestAcc…Lifecycle` fails at plan time.
- Trigger: `ty_minitems_required` (`a: {type: array, minItems: 3, maxItems: 3, items: string}`, `b: {type: array, minItems: 2, uniqueItems: true, …}`, both required).
- Repro:
  ```
  $ cat out/examples/resources/widget/resource.tf
    a = ["example"]
    b = ["example"]
  $ go test ./internal/provider/ -run TestAccWidgetResourceLifecycle
  Attribute a list must contain at least 3 elements and at most 3 elements, got: 1
  Attribute b set must contain at least 2 elements, got: 1
  ```
- Duplicate of: [GTD-06](gen-testsdocs.md#gtd-06) — same root cause; kept here for its additional evidence, not counted separately.

<a id="adv-11"></a>

### ADV-11 Spec strings are written into HCL with Go quoting: `${…}` / `%{…}` stay live template sequences, control characters become invalid escapes, and `%` breaks the acceptance test's `fmt.Sprintf`
- Severity: medium
- Category: security (injection of spec-controlled strings into generated HCL / Go) + bug
- Location: pkg/generator/example_values.go:38 (`return strconv.Quote(stringConstraintExample(s, "example"))` — a Go string literal used as an HCL string literal); pkg/generator/examples.go:453, :544 (`%q` for discriminator keys); pkg/generator/acceptance_tests.go:542 (`h.writeLinef("%s = %s", attr.Name, schemaExampleLiteral(s))`) feeding the text that becomes the format argument of the `fmt.Sprintf` emitted at :388, without doubling `%`
- Evidence: reproduced     Confidence: confirmed
- What: The placeholder for a constrained string attribute is the first enum member / const, i.e. a spec-controlled string. It is quoted with `strconv.Quote` and pasted into `examples/**/*.tf`, the docs example block, and the acceptance-test config.
  1. HCL template sequences are not escaped (HCL needs a doubled `$` / `%` before `{`): an enum member `value is ${var.x} and ${path.module}` is emitted verbatim inside the quoted string, so the published example contains a live interpolation; `%{if true}yes%{endif}` is emitted as a live template directive.
  2. Go-only escapes are not valid HCL: an enum member containing control characters is emitted as `mode = "a\x01b\ac\x1bd\x7f"`; Terraform rejects it (`The symbol "x" is not a valid escape sequence selector`).
  3. In `resource_<name>_acceptance_test.go` the same text is the `fmt.Sprintf` format string, so any `%` in the value is read as a verb: `go vet` fails and the config is corrupted at run time.
- Trigger: a required string property whose first enum member (or `const`) contains a dollar-brace or percent-brace sequence, a bare `%`, or a control character. Variants `t_all_hclinterp`, `t_all_hcldirective` (`vet=1`), `t_all_fmtverbs` (`vet=1`), `t_all_ctrl` (`test=1`); the enum-only variants `t_enum_*` isolate the same construct.
- Repro: base + `mode: {type: string, enum: ["value is ${var.x} and ${path.module}", "plain"]}` required (`specs/t_all_hclinterp.json`):
  ```
  $ grep mode out/examples/resources/widget/resource.tf
    mode  = "value is ${var.x} and ${path.module}"
  ```
  enum `["100% done %s %d %v %[1]s %!", "plain"]` (`specs/t_all_fmtverbs.json`):
  ```
  $ go vet ./...
  internal/provider/resource_widget_acceptance_test.go:20:192: fmt.Sprintf format % d reads arg #3, but call has 2 args
  ```
  enum `["a\u0001b\u0007c\u001bd\u007f", "plain"]` (`specs/t_all_ctrl.json`):
  ```
  $ go test ./internal/provider/
  Error: Invalid escape sequence
    18:   mode = "a\x01b\ac\x1bd\x7f"
  The symbol "x" is not a valid escape sequence selector.
  ```
- Duplicate of: [GTD-05](gen-testsdocs.md#gtd-05) — same root cause; kept here for its additional evidence, not counted separately.

<a id="adv-12"></a>

### ADV-12 Property / parameter names that do not normalize to `[a-z0-9_]+` are emitted as invalid Terraform attribute names (empty, non-ASCII), with no diagnostic
- Severity: medium
- Category: bug
- Location: pkg/transformer/normalizer_naming.go:77-83 (`SanitizeAttributeName`), :25-41 (`ToSnakeCase` returns `""` when `splitWords` finds no word rune), :220-222 (`isWordRune` = `unicode.IsLetter || unicode.IsDigit`, so non-ASCII letters pass through unchanged)
- Evidence: reproduced     Confidence: confirmed
- What: `SanitizeAttributeName` has no fallback when the normalized name is empty and no restriction to ASCII. A property named `""`, or made only of symbols (`_`, `-`, `$`, an emoji), becomes an attribute named `""`; a property or path parameter with non-ASCII letters (`naïve`, `名前`, `ａｂｃ`, `straße`, `ΑΒΓ`) keeps them (`tfsdk:"名前"`). Generation exits 0 with no diagnostic. The provider compiles, but the framework rejects the whole provider schema at `GetProviderSchema` (so every resource of the provider is unusable, not only the offending one), and the generated example / acceptance config is not valid HCL. `docs/PROJECT_DESIGN.md` §23.1 lists "invalid attribute names" among the framework-rejected classes that "are all fixed".
- Trigger: `n_empty` (`""`), `n_sym_19`/`_20`/`_21` (`_`, `-`, `$`), `n_uni_00`…`n_uni_08` (non-ASCII and emoji property names), `n_path_14` (path parameter `{名前}`).
- Repro: base + `properties: {"": {type: string}}` on `Widget`; `go test ./...` in the output:
  ```
  --- FAIL: TestWidgetResourceSchemaValidation
      "" at schema path "" is an invalid attribute/block name. Names must only contain lowercase alphanumeric characters (a-z, 0-9) and underscores (_).
  --- FAIL: TestAccWidgetResourceLifecycle
      Error: Argument or block definition required
        on terraform_plugin_test.tf line 16, in resource "advtest_widget" "example":
        16:    = "example"
  ```
- Duplicate of: [XFC-19](transformer-core.md#xfc-19) — same root cause; kept here for its additional evidence, not counted separately.

<a id="adv-13"></a>

### ADV-13 In-house YAML lexer rejects plain keys containing `:` (e.g. the path `/widgets:search`)
- Severity: medium
- Category: bug
- Location: pkg/parser/lexer.go:810-812 (`isValidYAMLKey` check → `unquoted key contains invalid character`)
- Evidence: reproduced     Confidence: confirmed
- What: In YAML a `:` not followed by whitespace is part of a plain scalar, so `/widgets:search:` is a valid mapping key (`/widgets:search`). Google-style custom-verb paths (`/v1/{name}:cancel`) are routinely written unquoted. Eidos' lexer aborts the load with `unquoted key contains invalid character`. The same document as JSON loads fine. A multi-line explicit key (`? 'a\n\n  b'` / `: value`, as emitted by PyYAML for a key containing a newline) is also rejected: `explicit key value must be at the same indentation as the key`.
- Trigger: `y_path_colon.yaml`, `y_key_colon.yaml`, `y_key_newline.yaml`.
- Repro:
  ```yaml
  paths:
    /widgets:search:
      get: …
  ```
  ```
  $ eidos generate --spec y_path_colon.yaml --dry-run
  failed to load spec: …/y_path_colon.yaml:11:3: unquoted key contains invalid character
  ```
- Duplicate of: [LEX-02](parser-lexer.md#lex-02) — same root cause; kept here for its additional evidence, not counted separately.

<a id="adv-14"></a>

### ADV-14 Unquoted numeric `info.version` produces two contradictory errors
- Severity: low
- Category: bug
- Location: pkg/parser/validate.go:737 (type-mismatch diagnostic) plus the required-field check that treats the non-string scalar as absent
- Evidence: reproduced     Confidence: confirmed
- What: `info.version: 1.0` (a YAML/JSON number — a very common authoring slip) is rejected with both `Missing required field: info.version is required.` and `Type mismatch: info.version must be a string, got non-string scalar`. The first message is false (the field is present) and the spec cannot be generated at all; most OpenAPI tooling coerces the scalar.
- Trigger: `t_version_number.json` (`"version": 1.0`).
- Repro: `eidos generate --spec t_version_number.json --dry-run` → both errors above, exit 1.

<!-- Findings below were added by the second pass (scratch dir work/e2e-adversarial-2). ; ordered by severity -->
- Duplicate of: [LEX-19](parser-lexer.md#lex-19) — same root cause; kept here for its additional evidence, not counted separately.

<a id="adv-15"></a>

### ADV-15 Specification extensions (`x-*`) on the Paths, Responses and Components objects are parsed as path items / responses / components: legal specs are rejected, and an `x-` key holding an object becomes a real data source
- Severity: high
- Category: bug
- Location: pkg/parser/validate.go:649 and :653 (`validateNamedMapObjectTypes(m, "paths", …)` / `(m, "components", …)`; the loop at :768-779 checks every child is a mapping, with no `x-` skip); pkg/parser/v30.go:380-390 (`convertPathItems`: every key, including `x-…`, becomes `out[path] = c.convertPathItem(value)`); pkg/parser/v30.go:562-571 (`convertResponses`: every key becomes a response); pkg/parser/v2.go:266-289 (`parsePaths`: same, Swagger 2.0). By contrast the code that does know the rule is pkg/parser/helpers.go:147 / spec.go:605 (`strings.HasPrefix(key, "x-")`), which is used for extensions on objects with fixed fields only.
- Evidence: reproduced     Confidence: confirmed
- What: OpenAPI 2.0, 3.0 and 3.1 all say the Paths Object, Responses Object and Components Object "MAY be extended with Specification Extensions" (keys matching `^x-`). Eidos treats such keys as ordinary map entries:
  - `paths: {x-…: <scalar>}` and `components: {x-…: <scalar>}` → hard `error: Invalid OpenAPI structure: paths.x-… must be an object` → exit 1 (3.0, 3.1 and 2.0).
  - `responses: {x-…: {…}}` → treated as a response with status code `x-…`: `error: Missing required field: Response in GET /widgets is missing the required 'description' field` → exit 1 (3.0 and 2.0; in 3.1 it passes only because of PRS-08's relaxed rule).
  - `paths: {x-…: {get: {…}}}` (an extension whose value happens to look like an operation, e.g. vendor "path templates" or `x-ms-paths`-style blocks) → a path item for the URL `x-paths-ext`: generation exits 0 with no diagnostic and emits a data source `advtest_sneaky` whose Read does `reqPath := "x-paths-ext"; d.client.NewRequest(ctx, http.MethodGet, reqPath, nil)`. An extension that only carries notes (`{note: …}`) is accepted with `info: Unsupported keyword: path item object does not support "note"`.
  `x-` keys on the other objects tried (root, info, path item, operation, parameter, request body, media type, schema, security scheme, server) are handled correctly. Azure specs use `x-ms-paths` at the root (fine) but many generators also emit `x-…` keys inside `paths` and `responses`; any such spec is either unloadable or grows bogus constructs.
- Trigger / Repro (each is the base spec + one key; specs in `work/e2e-adversarial-2/specs/xe_*.json`):
  | Variant | Added | Result |
  |---|---|---|
  | `xe_paths_scalar` / `xe20_paths_scalar` (2.0) | `paths: {"x-paths-ext": 1}` | dry=1: `paths.x-paths-ext must be an object` |
  | `xe_components` / `xe31_components` | `components: {"x-comp": 1}` | dry=1: `components.x-comp must be an object` |
  | `xe_responses_obj` / `xe20_responses_obj` | `responses: {"x-resp": {"a": 1}}` on GET /widgets | dry=1: `Response in GET /widgets is missing the required 'description' field` |
  | `xe_paths_obj_get` / `xe31_paths_obj_get` | `paths: {"x-paths-ext": {"get": {"operationId": "sneaky", responses: {200: …Widget}}}}` | exit 0, no diagnostic, builds; `Data sources: 2`, `internal/provider/data_source_sneaky.go:70: reqPath := "x-paths-ext"` |
  ```json
  "paths": {
    "x-paths-ext": {"get": {"operationId": "sneaky", "responses": {"200": {"description": "ok",
      "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Widget"}}}}}}},
    "/widgets": { … base … }
  }
  ```
  ```
  $ eidos generate --spec xe_paths_scalar.json --dry-run; echo $?
  error: Invalid OpenAPI structure: paths.x-paths-ext must be an object, got *parser.ScalarNode
  spec cannot be generated: the provider IR contains error diagnostics (see above)
  1
  ```

<a id="adv-16"></a>

### ADV-16 Any spec with an `openIdConnect` security scheme cannot be generated: write mode fails on its own starter `generator.yaml` (dry-run exits 0)
- Severity: high
- Category: bug
- Location: pkg/generator/config_generator.go:542-556 (`case ir.SecuritySchemeOpenIDConnect:` builds `config.AuthConfig{Scheme: "oauth2", Flow: "openIdConnect", DiscoveryURL: …}` with no `TokenURL`) + pkg/config/config.go:616-618 (`ValidateAuth`: `if strings.TrimSpace(ac.TokenURL) == "" { errs = append(errs, fmt.Errorf("oauth2 requires token_url")) }` for every oauth2 flow, OIDC included) + the self-validation of the rendered starter config (pkg/generator/config_generator.go:76-78)
- Evidence: reproduced     Confidence: confirmed
- What: The starter-config converter deliberately routes an OIDC scheme to `DiscoveryURL` ("OpenID Connect discovery URLs are not token endpoints"), but the config validator it then runs on its own output requires `token_url` for every `scheme: oauth2` entry. The all-or-nothing harness aborts the whole provider. `--dry-run` lists `generator.yaml` among the files that would be written and exits 0 (the ADV-02 pattern). Related to, but not covered by, E2E-01 (implicit OAuth2 flow): that finding's location is the `oauth2TokenURL` flow selection; OIDC never goes through `oauth2TokenURL`, so fixing E2E-01 there does not fix this — only relaxing `ValidateAuth` for discovery-based / token-less flows fixes both. The rest of the pipeline supports OIDC (the transformer maps it, `pkg/generator/provider_auth.go` emits an `OpenIDConnect` interceptor), so the generator rejects a scheme it otherwise implements.
- Trigger: any spec whose `securitySchemes` contains `type: openIdConnect` (`s_oidc`). Only one scheme is needed; it does not have to be used by an operation.
- Repro: base spec with
  ```json
  "securitySchemes": {"oi": {"type": "openIdConnect", "openIdConnectUrl": "https://auth.example/.well-known/openid-configuration"}},
  "security": [{"oi": []}]
  ```
  ```
  $ eidos generate --spec s_oidc.json --dry-run; echo $?        # file list incl. generator.yaml
  0
  $ eidos generate --spec s_oidc.json --output out; echo $?
  generation failed: write generated files: render "generator.yaml": failed to marshal generator.yaml: generated config is invalid: auth[0]: oauth2 requires token_url
  1
  ```

<a id="adv-17"></a>

### ADV-17 `x-terraform-force-new` (and `force_new`) on an Optional+Computed or read-only attribute makes every in-place update a destroy/recreate
- Severity: high
- Category: bug
- Location: pkg/generator/internal/schema/plan_modifiers.go:69-75 (`planModifierExprs`: `if attr.ForceNew { exprs = append(exprs, requiresReplaceExpr(typedPkg)) }` is emitted first, before any IR `UseStateForUnknown`); pkg/transformer/plan_modifier_inference.go:24-50 / :82-95 (an Optional+Computed attribute gets `UseStateForUnknown` only when `Computed` is set on its SchemaIR, so the common Optional+Computed property gets `RequiresReplace()` alone)
- Evidence: reproduced (in-process through the real terraform-plugin-framework protocol-6 server, emulating Terraform core's proposed-new-state)     Confidence: confirmed
- What: Eidos renders optional request properties as `Optional: true, Computed: true`. When such a property carries `x-terraform-force-new: true` it is emitted as
  ```go
  "zone": schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}}
  ```
  If the practitioner does not set `zone` (the server picks it), the framework marks the computed value unknown whenever any other attribute changes; `RequiresReplace` then sees `unknown != state` and forces replacement. A read-only property marked force-new gets `RequiresReplace(), UseStateForUnknown()` in that order, so the same happens: the unknown is seen before `UseStateForUnknown` can restore the prior value. The result is that renaming the resource (or changing any other updatable field) destroys and recreates the remote object. The correct emission is `UseStateForUnknown()` before `RequiresReplace()` (or `RequiresReplaceIfConfigured`). The same modifier path serves `generator.yaml` `force_new:` entries (`attr.ForceNew`), so the documented override behaves the same way on an optional attribute (read-only reasoning; only the spec extension was run). RES-09 describes the same framework mechanism for the synthesized "no Update operation" case only; this is the general force-new path and is not covered there.
- Trigger: `x_fn_optional` (base + optional `zone: {type: string, x-terraform-force-new: true}`), `x_fn_on_readonly` (`x-terraform-force-new` on the readOnly `id`), `x_fn_nested` (force-new on a nested optional property: emitted the same way). Generation exits 0, build/vet clean, no diagnostic.
- Repro: generated provider + an in-process harness test (`work/e2e-adversarial-2/probe_fn/internal/provider/zz_fn_test.go`, harness copied from the gen-resource reviewer): create with `{name: "a"}` (mock fills `zone: "eu-1"`), then plan `{name: "b"}`:
  ```
  [plan] planned = {id=(unknown), name="a", size=(unknown), zone=(unknown)}
  [apply] new state = {id="id-1", name="a", zone="eu-1"}
  HTTP> POST /widgets {"name":"a"}
  --- change only name a -> b
  [plan] requires replace: [AttributeName("zone")]
  ```
  `probe_fn_ro` (force-new on readOnly `id`): `[plan] requires replace: [AttributeName("id")]` for the same rename.

<a id="adv-18"></a>

### ADV-18 A `oneOf`/`anyOf` nested directly inside another union cannot be decoded: create succeeds remotely, then fails with "matches none of the alternatives" (object orphaned); any Read returning such a value fails
- Severity: high
- Category: bug
- Location: pkg/generator/internal/schema/json_convert.go:671-700 (generated `unionAlternativeAccepts`: `case basetypes.ObjectType: obj, ok := raw.(map[string]any); if !ok { return false }` — a nested union is rendered as an object-typed alternative, so it only ever "accepts" a JSON object), used by `jsonToUnion` :629-647. The encoder side (`unionToJSON`) does unwrap nested unions, so the two directions disagree.
- Evidence: reproduced (in-process through the framework, and by the generated provider's own acceptance test)     Confidence: confirmed
- What: since d9b4142 ("type nested oneOf/anyOf") a union member that is itself a `oneOf`/`anyOf` is rendered as a nested union object, e.g. `v = { object = { string = "hello" } }`. Writing works: the request body is `{"v":"hello"}`. Reading does not: the response value `"hello"` (or `7`) is checked against the outer alternatives `object` and `object_2`, both object types, so neither accepts a JSON scalar and decoding fails. On Create the API object already exists when the error is raised and no state is saved (the RES-03 orphaning), so re-apply creates a duplicate. The same decoder runs on Read and import: an existing remote object whose value is in the nested-union branch cannot be refreshed even when the practitioner never set the attribute, so the resource is unusable. Generation exits 0 with no diagnostic, and the generated acceptance test fails (`c_oneof_nested`, previous pass, `test=1`).
- Trigger: `c_union_in_union` (minimal, below); `c_oneof_nested` from the previous pass (`oneOf: [{oneOf: [string, integer]}, {anyOf: [object, array]}]`) fails its own `TestAccWidgetResourceLifecycle` with `Could not map response to state: attribute "v": JSON value of type string matches none of the alternatives object, object_2`.
- Repro: base + `v: {oneOf: [{oneOf: [{type: string}, {type: integer}]}, {type: object, properties: {a: {type: string}}}]}`, in-process harness `work/e2e-adversarial-2/probe_uu/internal/provider/zz_uu_test.go`:
  ```
  [plan] planned = {…, v={object={integer=(unknown), string="hello"}, object_2=(unknown)}}
  [apply] ERROR: Error creating advtest_widget — Could not map response to state: attribute "v": JSON value of type string matches none of the alternatives object, object_2
  [apply] new state = null
  HTTP> POST /widgets {"name":"a","v":"hello"}
  … v={object={integer=7}}  → same error for json.Number, POST /widgets {"name":"a","v":7}
  … v={object_2={a="x"}}    → OK (the non-nested branch round-trips)
  ```

<a id="adv-19"></a>

### ADV-19 OpenAPI 3.1 nullable unions (`anyOf`/`oneOf: [T, {type: "null"}]`, the form FastAPI/pydantic emit for every optional field) become a one-member union object: `note = { string = "x" }`, `meta = { meta = { … } }`
- Severity: medium
- Category: bug
- Location: pkg/transformer/from_parser.go:1116-1122 and :1129-1145 (`unionSpecsFromParser` keeps the union even when every member but one is `{type: "null"}`; there is no collapse to a nullable `T` comparable to the `type: [T, "null"]` handling in `schemaTypeString`, from_parser.go:1480-1500); rendered by the union-object path in pkg/generator (`SingleNestedAttribute` with one attribute per variant + `UnionVariantValidator()`)
- Evidence: reproduced     Confidence: confirmed
- What: `type: ["integer", "null"]` is correctly rendered as a nullable `Int64Attribute`, but the equivalent and more common 3.1 spelling `anyOf: [{type: integer}, {type: "null"}]` is not. The null member is discarded and the remaining single alternative is kept as a union, so the attribute becomes a nested object with one attribute named after the variant's type (`string`, `integer`) or `$ref` name (`meta`). Practitioners must write `note = { string = "hi" }` and `meta = { meta = { zone = "z" } }` instead of `note = "hi"` and `meta = { zone = "z" }`; the generated docs and example HCL document that wrapper shape. The wire format is right (the union encoder unwraps it: `POST /widgets {"meta":{"zone":"z"},"name":"a","note":"hi"}`), so this is a schema-shape bug rather than data loss. It breaks the Terraform interface of any provider generated from a FastAPI/pydantic-v2 3.1 spec (every `Optional[...]` field is emitted this way), and changing it later is a breaking schema change for users. There is no diagnostic in 3.1. In 3.0 (`c_oneof_null`, previous pass) the same shape is produced, with only `warning: Unsupported schema type: schema type "null"`.
- Trigger: `n31_oneof_null` (`size: {oneOf: [{type: integer}, {type: "null"}]}` → `"size": SingleNestedAttribute{… Attributes: {"integer": Int64Attribute…}, Validators: {UnionVariantValidator()}}`), `n31_anyof_ref_null` (`anyOf: [{$ref: Size}, {type: "null"}]` → `size.size`), `n31_fastapi_optional` (below). Contrast `n31_int_null` (`type: ["integer","null"]` → `Int64Attribute`, correct).
- Repro: `specs/n31_fastapi_optional.json` = base with `openapi: 3.1.0` plus
  ```yaml
  note: {anyOf: [{type: string}, {type: "null"}], description: Optional note.}
  meta: {anyOf: [{$ref: "#/components/schemas/Meta"}, {type: "null"}]}   # Meta: {type: object, properties: {zone: {type: string}}}
  ```
  ```
  $ eidos generate --spec n31_fastapi_optional.json --output out      # exit 0, no diagnostic
  $ cat out/examples/resources/widget/resource.tf
  resource "advtest_widget" "example" {
    meta = {
      meta = {
        zone = "example"
      }
    }
    name = "example"
    note = {
      string = "example"
    }
  ```

<a id="adv-20"></a>

### ADV-20 Generated acceptance test always fails for specs with OR'd global security requirements: the mock demands every scheme, the client sends only the first satisfied alternative
- Severity: medium
- Category: tests
- Location: pkg/generator/acceptance_tests.go:1238-1252 (`mockAuthCheckStmts`: one 401 check per declared scheme, i.e. AND semantics over all schemes); vs pkg/generator/provider.go:285-298 (registers `client.WithDefaultSecurity(alt1, alt2, …)` when the spec has more than one global requirement) and the generated client's `selectAlternative` (applies only the first fully configured alternative)
- Evidence: reproduced     Confidence: confirmed
- What: the acceptance-test config sets a credential for every scheme, and the mock rejects any request missing one of them. With `security: [{k: []}, {b: []}]` ("API key OR bearer", one of the most common shapes), the provider correctly sends only the first alternative it can satisfy (the API key). The mock then answers `401 missing bearer token`, so the generated `TestAccWidgetResourceLifecycle` fails on the first create. A provider that is correct fails its own test suite. The mock's comment documents only the AND case. The same assertions are emitted when two OR'd schemes differ only in location (`k1` header / `k2` query: `401 missing X-API-Key api key`).
- Trigger: `s_or` (`[{k}, {b}]`, apiKey + bearer) and `s_two_apikeys_same_header` (`[{k1}, {k2}]`): `build=0 vet=0 test=1`. AND (`s_and`), optional (`s_optional`: `[{}, {k}]`) and single-requirement variants pass.
- Repro: base with `securitySchemes: {k: {type: apiKey, in: header, name: X-API-Key}, b: {type: http, scheme: bearer}}`, `security: [{k: []}, {b: []}]`:
  ```
  $ cd out && go test ./internal/provider -run TestAcc        # TF_ACC is forced by the generated test (GTD-02)
  --- FAIL: TestAccWidgetResourceLifecycle
      Step 1/2 error: Error running apply: exit status 1
      Error: Error creating advtest_widget
      API error status=401 body=missing bearer token
  ```
  generated `provider.go`: `client.WithDefaultSecurity([]string{"k"}, []string{"b"})`; generated mock: `if r.Header.Get("Authorization") != "Bearer example" { http.Error(w, "missing bearer token", 401) }` plus the X-API-Key check.

<a id="adv-21"></a>

### ADV-21 Honored `x-terraform-*` extensions fail silently: non-boolean values, misspellings, conflicting markers and path-item placement are ignored with no diagnostic
- Severity: low
- Category: silent-drop
- Location: pkg/api/handler.go:3784-3817 (`extensionKind` / `extensionBool`: "Any other value (including "false", 1, or a non-bool object) is treated as not set, with no diagnostic"; first match wins in the fixed order action → ephemeral → list → function); pkg/transformer/from_parser.go:1537-1545 (`extensionTruthy`, same rule for `x-terraform-force-new`)
- Evidence: reproduced     Confidence: confirmed
- What: the five extensions Eidos honors (`x-terraform-action`, `-ephemeral`, `-list`, `-function`, `-force-new`; only the last is in usage.md, DCS-16) are explicit author intent, yet every way of getting them slightly wrong is silent: the operation or property is generated as if the marker were absent and the dry-run shows only the usual boilerplate diagnostics. Unknown `x-*` keys must of course be ignored, but a recognised key with an unusable value, or a key one character away from a recognised one, is exactly the "ambiguous construct" the fail-loud rule targets. Observed (each on base + `GET /reports`):
  | Variant | Marker | Result |
  |---|---|---|
  | `x_*_get_1`, `x_*_get_yes`, `x_*_get_obj` | `x-terraform-action: 1` / `"yes"` / `{enabled: true}` (all four kinds) | data source, no diagnostic (`true`, `"true"`, `"TRUE"` are honored) |
  | `x_*_get_miss_underscore`, `_miss_case`, `_miss_plural`, `_miss_tf` | `x-terraform_action`, `x-Terraform-Action`, `x-terraform-actions`, `x-tf-action` | data source, no diagnostic |
  | `x_action_and_list` | both `x-terraform-action: true` and `x-terraform-list: true` | action only, no diagnostic about the conflict |
  | `x_action_on_pathitem` | `x-terraform-action: true` on the path item instead of the operation | ignored, no diagnostic |
  | `x_fn_miss_forcenew`, `x_fn_miss_underscore`, `x_fn_miss_case`, `x_fn_miss_force_new` | `x-terraform-forcenew`, `x-terraform_force_new`, `X-Terraform-Force-New`, `x-force-new` | no `RequiresReplace`, no diagnostic (the bare `forceNew` keyword does get `info: Unsupported keyword`) |
  | `x_fn_on_schema`, `x_fn_on_param` | force-new on the schema object / on a path parameter | ignored, no diagnostic |
  Related: putting a classification marker on one operation of a complete CRUD group (`x_action_on_create`, `x_function_on_read`) silently removes the whole managed resource and turns its other operations into actions, by the `groupIsResource` mechanism already described for path keywords in E2E-04; not counted again here.
- Trigger / Repro: e.g. `specs/x_action_get_1.json` = base + `paths./reports.get` (`operationId: getReport`, 200 → `Report`) with `"x-terraform-action": 1`:
  ```
  $ eidos generate --spec x_action_get_1.json --dry-run
    Data sources: 2   Actions: 0        # same as without the marker; only the two boilerplate diagnostics
  $ eidos generate --spec x_action_get_true.json --dry-run
    Data sources: 1   Actions: 1
  ```

<a id="adv-22"></a>

### ADV-22 Inverted or negative bounds (`minimum > maximum`, `minLength > maxLength`, `minItems > maxItems`, negative `minLength`) are emitted as validators that fail every plan with "Invalid Validator Usage"; no diagnostic at generation time
- Severity: low
- Category: bug
- Location: pkg/generator/internal/schema/standard_validators.go:137 (`stringvalidator.LengthBetween`), :176 (`int64validator.Between`), :203 (`float64validator.Between`), :240 (`list/set/mapvalidator.SizeBetween`): bounds are passed through without checking `min <= max` or `>= 0`; the parser/validator (pkg/parser/validate.go) does not reject a negative `minLength`/`maxLength`/`minItems`, which the OpenAPI/JSON Schema spec requires to be non-negative
- Evidence: reproduced (previous pass's variants, triaged here)     Confidence: confirmed
- What: an unsatisfiable or invalid pair is emitted verbatim, e.g. `int64validator.Between(10, 3)`, `stringvalidator.LengthBetween(10, 3)`, `stringvalidator.LengthBetween(-1, -5)`, `listvalidator.SizeBetween(5, 2)`. The framework-validators library treats such arguments as a provider bug: whenever the attribute is set, plan fails with `Invalid Validator Usage … When validating the schema, an implementation issue was found. This is always an issue with the provider and should be reported to the provider developers.` The generator exits 0 with no diagnostic, so the spec mistake reaches end users as an apparent provider bug. The fail-loud rule asks for a diagnostic pointing at the spec property (and, for negative lengths, an invalid-spec error). Distinct from ADV-06, where in-range bounds overflow during float64 conversion.
- Trigger: `ty_minmax_inverted` (`minimum: 10, maximum: 3`), `ty_minmax_len_inverted` (`minLength: 10, maxLength: 3`), `ty_minmax_items_inverted` (`minItems: 5, maxItems: 2`), `ty_minlen_negative` (`minLength: -1, maxLength: -5`): all `dry=0 gen=0 build=0 vet=0 test=1`, failing in the generated `TestAccWidgetResourceLifecycle` with `Error: Invalid Validator Usage`.
- Repro: base + `a: {type: integer, minimum: 10, maximum: 3}` → `resource_widget.go`: `Validators: []validator.Int64{int64validator.Between(10, 3)}`; generated acceptance test: `Step 1/2 error: Error running pre-apply plan … Error: Invalid Validator Usage`.

<a id="adv-23"></a>

### ADV-23 `info.title` starting with `terraform-provider-` yields a provider type Terraform rejects (`hashicorp/terraform-provider-foo`) and a doubled module path
- Severity: low
- Category: bug
- Location: pkg/api/handler.go:1956-1961 (provider name = `transformer.ToProviderTypeName(spec.Info.Title)`), pkg/transformer/normalizer_naming.go:92 (`ToProviderTypeName`: no `terraform-provider-` handling); the BuildConfig regex `^[a-zA-Z0-9][a-zA-Z0-9-]*$` accepts the prefix
- Evidence: reproduced (previous pass's variant `t_title_tfprefix`, triaged here)     Confidence: confirmed
- What: a spec titled after its repository (`info.title: terraform-provider-foo`) produces provider type `terraform-provider-foo` and Go module `github.com/terraform-provider-foo/terraform-provider-terraform-provider-foo`. Terraform refuses that source address: `Provider source "hashicorp/terraform-provider-foo" has a type with the prefix "terraform-provider-", which isn't valid … Did you mean "hashicorp/foo"?`. Generation exits 0 without a warning; the generated provider's acceptance test fails at `terraform init`. Stripping the prefix (or rejecting it with a diagnostic) is what Terraform itself suggests.
- Trigger / Repro: `t_title_tfprefix.json` (base with `info.title: "terraform-provider-foo"`): `dry=0 gen=0 build=0 vet=0 test=1`; `test.log`: `Error: Invalid provider type … source = "registry.terraform.io/hashicorp/terraform-provider-foo"`.

## Not reviewed in this area

Pass 2 ran every variant family listed in the task. Variant families or checks that remain unrun or only partly run:
- **Terraform CLI end-to-end:** the generated acceptance tests ran where the Terraform CLI could be fetched. The in-process framework harness (`zz_harness_test.go`, from the gen-resource reviewer) was used only for the force-new, nullable-union and nested-union findings. Plan/apply against a real Terraform binary was not repeated for the pass-2 security variants beyond the generated lifecycle test.
- **`generator.yaml` interplay:** every variant ran without a config. `force_new:` as a config entry (expected to share the force-new finding's code path) was read, not run, and the starter config produced by `generate-config` was not round-tripped for these variants.
- **Server variables / `endpoint` override at runtime:** the relative, templated and query-bearing base URLs were checked only in the generated `client.go` (XFC-21, PRV-22); no request was sent.
- **Pagination extensions:** `x_pag_*` were confirmed to have no effect (XFC-15). Runtime paging was not exercised.
- **Webhooks / callbacks beyond `d_31_webhooks_only`**, `$anchor`/`$dynamicRef`, `jsonSchemaDialect` values other than the default, and `x-*` keys inside `securitySchemes.flows`, `callbacks` and `links` were not varied.
- **Pass-1 rows** (648) were triaged by failure signature (table above), not by reading every generated file. Variants that built and passed their own tests were not re-read for semantic correctness in pass 2.
