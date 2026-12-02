package generator

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/schema"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// ResourceAcceptanceTestFile returns the generated
// internal/provider/resource_<name>_acceptance_test.go file containing an
// acceptance test that exercises the resource lifecycle against an httptest
// mock API. A malformed ImportIDFormat on an importable resource is surfaced as
// a generation error (ErrorFile) rather than silently dropping the import step,
// mirroring the fail-loud validateImportIDFormat check in ResourceFile.
func ResourceAcceptanceTestFile(pir ir.ProviderIR, r ir.ResourceIR, cfg BuildConfig) File {
	path := constructGoPath(kindResourceFile, r.Name, acceptanceTestSuffix)
	file, err := renderEntitySafely(func() (*ast.File, error) { return generateResourceAcceptanceTestFile(pir, r, cfg) })
	if err != nil {
		return ErrorFile(path, err)
	}
	return GoCodeAST(path, file)
}

// ResourceAcceptanceTestFiles returns the generated resource acceptance test
// files for every wired ResourceIR in the provider. Files are emitted in the
// order supplied. A scaffolded (unwired) resource's CRUD bodies report "is not
// wired to a remote API endpoint", so a lifecycle acceptance test against a mock
// server could never pass; skipping it keeps the generated provider's own
// `go test ./...` green while the scaffold's honest runtime diagnostic still
// surfaces when the resource is used.
//
// A resource whose wired create sends a multipart/form-data body with a binary
// formData parameter (a file upload, OpenAPI format: binary) is also skipped:
// the generated client reads each such attribute's value as a local file path
// via os.Open, so a placeholder-driven acceptance lifecycle cannot round-trip a
// file upload. The
// resource keeps its (non-acceptance) schema test; skipping the lifecycle here
// is honest rather than emitting a test that fails at runtime.
func ResourceAcceptanceTestFiles(pir ir.ProviderIR, cfg BuildConfig) []File {
	files := make([]File, 0, len(pir.Resources))
	for _, r := range pir.Resources {
		if hasAcceptanceTest(r) {
			files = append(files, ResourceAcceptanceTestFile(pir, r, cfg))
		}
	}
	if len(files) > 0 {
		files = append(files, MockServerFile())
	}
	return files
}

// resourceCreateHasBinaryUpload reports whether the resource's wired create
// operation sends a multipart/form-data body with at least one binary formData
// parameter (a file upload, OpenAPI format: binary). Such resources cannot be
// exercised by the placeholder-driven mock acceptance lifecycle (see
// ResourceAcceptanceTestFiles).
func resourceCreateHasBinaryUpload(r ir.ResourceIR) bool {
	for _, p := range r.CRUDMapping.Create.FormDataParams {
		if strings.EqualFold(p.Schema.Format, "binary") {
			return true
		}
	}
	return false
}

func generateResourceAcceptanceTestFile(pir ir.ProviderIR, r ir.ResourceIR, cfg BuildConfig) (*ast.File, error) {
	f := astgen.NewFile("provider")
	r, err := withImportableExamples(r)
	if err != nil {
		return nil, err
	}

	structName := resourceStructName(r)
	providerName := cfg.providerName()
	resourceAddr := resourceTypeName(r) + ".example"
	testFuncName := "TestAcc" + structName + "Lifecycle"
	configFuncName := "testAcc" + structName + "Config"
	caseFuncName := "testAcc" + structName + "Case"
	mockFuncName := "new" + structName + "MockServer"

	paramAttr, paramCreate, paramUpdated, hasParam := acceptanceParamAttribute(r)
	hasEndpoint := providerHasEndpointAttr(pir)
	// The token URL placeholders are only injected when the provider config
	// schema actually carries the attribute (the real pipeline merges the auth
	// attributes into ConfigSchema); gating the flags on attribute presence
	// keeps the config function's parameter list and the template's fmt
	// placeholders in lockstep.
	hasTokenURL := providerHasOAuth2TokenFlow(pir) && findAcceptancePlaceholderAttr(pir, "token_url") != nil
	hasOIDCTokenURL := providerHasOpenIDConnect(pir) && findAcceptancePlaceholderAttr(pir, "oidc_token_url") != nil
	configTmpl := generateResourceAcceptanceConfigTemplate(pir, r, paramAttr, hasTokenURL, hasOIDCTokenURL)

	f.AddImport("testing", "")
	f.AddImport("github.com/hashicorp/terraform-plugin-testing/helper/resource", "resource")
	f.AddImport("github.com/hashicorp/terraform-plugin-go/tfprotov6", "tfprotov6")
	f.AddImport("github.com/hashicorp/terraform-plugin-framework/providerserver", "providerserver")
	if hasEndpoint || hasTokenURL || hasOIDCTokenURL || hasParam {
		f.AddImport("fmt", "")
	}

	generateAcceptanceConfigFunction(f, configFuncName, configTmpl, hasEndpoint, hasTokenURL, hasOIDCTokenURL, hasParam)
	f.AddDecl(mockServerFunc(pir, r, mockFuncName))

	steps, err := acceptanceTestSteps(r, resourceAddr, configFuncName, hasEndpoint, hasTokenURL, hasOIDCTokenURL, hasParam, paramAttr, paramCreate, paramUpdated)
	if err != nil {
		return nil, err
	}
	testCase := []ast.Expr{
		astgen.KeyValue("ProtoV6ProviderFactories", protoV6ProviderFactories(providerName)),
		astgen.KeyValue("CheckDestroy", astgen.Selector(astgen.Ident("server"), "checkDestroy")),
		astgen.KeyValue("Steps", steps),
	}

	if hasWriteOnly(r.Schema.Attributes) {
		// Older versions refuse configurations with write-only arguments.
		f.AddImport("github.com/hashicorp/terraform-plugin-testing/tfversion", "tfversion")
		testCase = append(testCase, astgen.KeyValue("TerraformVersionChecks", astgen.CompositeLit(
			astgen.SliceType(astgen.QualExpr("tfversion", "TerraformVersionCheck")),
			astgen.Call(astgen.QualExpr("tfversion", "SkipBelow"), astgen.QualExpr("tfversion", "Version1_11_0")),
		)))
	}

	caseFn := astgen.FuncDeclFull(caseFuncName,
		astgen.Params(astgen.Field("server", astgen.StarExpr(astgen.Ident("mockServer")), "")),
		astgen.Results(astgen.Field("", astgen.QualExpr("resource", "TestCase"), "")),
		astgen.Block(astgen.Return(astgen.CompositeLit(astgen.QualExpr("resource", "TestCase"), testCase...))),
	)
	caseFn.Doc = &ast.CommentGroup{List: []*ast.Comment{
		{Text: "// " + caseFuncName + " creates, updates, imports and destroys the resource."},
	}}
	f.AddDecl(caseFn)

	// resource.Test skips the test unless the user has set TF_ACC. The test must
	// not set it itself: it downloads Terraform when there is none on PATH, and
	// runs it.
	testFn := astgen.FuncDeclFull(testFuncName,
		astgen.Params(astgen.Field("t", astgen.StarExpr(astgen.QualExpr("testing", "T")), "")),
		nil,
		astgen.Block(
			astgen.AssignSingle(astgen.Ident("server"), astgen.Call(astgen.Ident(mockFuncName))),
			astgen.Defer(astgen.Call(astgen.Selector(astgen.Ident("server"), "Close"))),
			astgen.ExprStmt(astgen.Call(astgen.QualExpr("resource", "Test"), astgen.Ident("t"),
				astgen.Call(astgen.Ident(caseFuncName), astgen.Ident("server")))),
		),
	)
	testFn.Doc = &ast.CommentGroup{
		List: []*ast.Comment{
			{Text: "// " + fmt.Sprintf("%s verifies create, update, delete, and import flows against a mock API.", testFuncName)},
			{Text: "// It runs Terraform, so it is skipped unless TF_ACC is set (see make testacc)."},
		},
	}
	f.AddDecl(testFn)

	return f.AST(), nil
}

// protoV6ProviderFactories returns the map expression used by acceptance tests
// to wire the generated provider into terraform-plugin-testing.
func protoV6ProviderFactories(providerName string) ast.Expr {
	return astgen.CompositeLit(
		astgen.MapType(
			astgen.Ident("string"),
			astgen.FuncType(
				astgen.Params(),
				astgen.Results(
					astgen.Field("", astgen.QualExpr("tfprotov6", "ProviderServer"), ""),
					astgen.Field("", astgen.Ident("error"), ""),
				),
			),
		),
		astgen.KeyValueExpr(
			astgen.Lit(providerName),
			astgen.Call(
				astgen.QualExpr("providerserver", "NewProtocol6WithError"),
				astgen.Call(astgen.Call(astgen.Ident("New"), astgen.Lit("test"))),
			),
		),
	)
}

// acceptanceTestSteps builds the []resource.TestStep slice for the lifecycle
// test. It always emits a create step, emits an update step when a configurable
// primitive attribute can be varied, and emits an import step when the resource
// is importable. When the resource is importable but its ImportIDFormat cannot
// be parsed, the error is returned (and surfaced as a generation error by
// ResourceAcceptanceTestFile) rather than silently dropping the import step,
// which would invisibly lose import test coverage.
func acceptanceTestSteps(r ir.ResourceIR, resourceAddr, configFuncName string, hasEndpoint, hasTokenURL, hasOIDCTokenURL, hasParam bool, paramAttr, paramCreate, paramUpdated string) (ast.Expr, error) {
	elems := []ast.Expr{createTestStep(r, resourceAddr, configFuncName, hasEndpoint, hasTokenURL, hasOIDCTokenURL, hasParam, paramAttr, paramCreate)}
	// The update step applies a changed config and expects the resource to be
	// updated. A resource whose Update is a scaffold (no update operation in the
	// spec, or an unresolvable mapping) reports "Update is not wired to a remote
	// API endpoint" as a diagnostic, so the step could never pass; skip it and
	// keep the lifecycle test to create/import/destroy.
	if hasParam && planResourceWiring(r).update {
		elems = append(elems, updateTestStep(r, resourceAddr, configFuncName, hasEndpoint, hasTokenURL, hasOIDCTokenURL, paramAttr, paramUpdated))
	}
	if r.Importable {
		step, err := importTestStep(r, resourceAddr)
		if err != nil {
			return nil, err
		}
		if step != nil {
			elems = append(elems, step)
		}
	}
	return astgen.CompositeLit(
		astgen.SliceType(astgen.QualExpr("resource", "TestStep")),
		elems...,
	), nil
}

func createTestStep(r ir.ResourceIR, resourceAddr, configFuncName string, hasEndpoint, hasTokenURL, hasOIDCTokenURL, hasParam bool, paramAttr, paramCreate string) ast.Expr {
	paramValue := ""
	if hasParam {
		paramValue = paramCreate
	}
	args := configFuncCallArgs(hasEndpoint, hasTokenURL, hasOIDCTokenURL, hasParam, paramValue)
	checks := []ast.Expr{}
	if idInfo := resourceIDFieldInfo(r); idInfo.found {
		// Use the actual ID attribute name (r.IDAttribute, falling back to
		// "id") rather than a hardcoded "id", so a resource whose ID is
		// exposed as e.g. pet_id does not assert a nonexistent attribute.
		checks = append(checks, astgen.Call(
			astgen.QualExpr("resource", "TestCheckResourceAttrSet"),
			astgen.Lit(resourceAddr),
			astgen.Lit(idInfo.attr),
		))
	}
	if hasParam {
		checks = append(checks, astgen.Call(
			astgen.QualExpr("resource", "TestCheckResourceAttr"),
			astgen.Lit(resourceAddr),
			astgen.Lit(paramAttr),
			astgen.Lit(paramCreate),
		))
	}
	return astgen.CompositeLit(
		astgen.QualExpr("resource", "TestStep"),
		astgen.KeyValue("Config", astgen.Call(astgen.Ident(configFuncName), args...)),
		astgen.KeyValue("Check", composeAggregateCheckFunc(checks)),
	)
}

func updateTestStep(r ir.ResourceIR, resourceAddr, configFuncName string, hasEndpoint, hasTokenURL, hasOIDCTokenURL bool, paramAttr, paramUpdated string) ast.Expr {
	args := configFuncCallArgs(hasEndpoint, hasTokenURL, hasOIDCTokenURL, true, paramUpdated)
	checks := []ast.Expr{}
	if idInfo := resourceIDFieldInfo(r); idInfo.found {
		checks = append(checks, astgen.Call(
			astgen.QualExpr("resource", "TestCheckResourceAttrSet"),
			astgen.Lit(resourceAddr),
			astgen.Lit(idInfo.attr),
		))
	}
	checks = append(checks, astgen.Call(
		astgen.QualExpr("resource", "TestCheckResourceAttr"),
		astgen.Lit(resourceAddr),
		astgen.Lit(paramAttr),
		astgen.Lit(paramUpdated),
	))
	return astgen.CompositeLit(
		astgen.QualExpr("resource", "TestStep"),
		astgen.KeyValue("Config", astgen.Call(astgen.Ident(configFuncName), args...)),
		astgen.KeyValue("Check", composeAggregateCheckFunc(checks)),
	)
}

// withImportableExamples returns the resource without the examples that an
// import ID would be split at, because they contain its separator.
func withImportableExamples(r ir.ResourceIR) (ir.ResourceIR, error) {
	format, err := parseImportIDFormat(r.ImportIDFormat, r.IDAttribute)
	if err != nil {
		if r.Importable {
			return r, fmt.Errorf("resource %q acceptance import step: %w", r.Name, err)
		}
		return r, nil
	}
	r.Schema.Attributes = slices.Clone(r.Schema.Attributes)
	for i := range r.Schema.Attributes {
		attr := &r.Schema.Attributes[i]
		if text, ok := attr.Schema.Example.(string); ok && slices.Contains(format.attrs, attr.Name) &&
			format.delimiter != "" && strings.Contains(text, format.delimiter) {
			attr.Schema.Example = nil
		}
	}
	return r, nil
}

// importTestStep returns the step that imports the resource and compares the
// result with its state, or nil if an import cannot work: the import ID does
// not have a parameter that every read request needs.
func importTestStep(r ir.ResourceIR, resourceAddr string) (ast.Expr, error) {
	format, err := parseImportIDFormat(r.ImportIDFormat, r.IDAttribute)
	if err != nil {
		return nil, err
	}
	imported := map[string]bool{}
	for _, name := range format.attrs {
		imported[name] = true
	}
	read := planResourceWiring(r).read
	for _, p := range slices.Concat(read.queryParams, read.headerParams, read.cookieParams) {
		if p.required && !imported[p.attr] {
			return nil, nil
		}
	}
	var ignored []string
	for _, attr := range r.Schema.Attributes {
		if !imported[attr.Name] {
			ignored = append(ignored, notReturned(attr, attr.Name)...)
		}
	}
	elems := []ast.Expr{
		astgen.KeyValue("ResourceName", astgen.Lit(resourceAddr)),
		astgen.KeyValue("ImportState", astgen.Ident("true")),
		astgen.KeyValue("ImportStateIdFunc", astgen.Call(astgen.Ident("importID"),
			append([]ast.Expr{astgen.Lit(resourceAddr), astgen.Lit(format.delimiter)}, stringLits(format.attrs)...)...)),
		astgen.KeyValue("ImportStateVerify", astgen.Ident("true")),
	}
	if identifier := format.attrs[len(format.attrs)-1]; identifier != "id" {
		elems = append(elems, astgen.KeyValue("ImportStateVerifyIdentifierAttribute", astgen.Lit(identifier)))
	}
	if len(ignored) > 0 {
		elems = append(elems, astgen.KeyValue("ImportStateVerifyIgnore", stringSliceExpr(ignored)))
	}
	return astgen.CompositeLit(astgen.QualExpr("resource", "TestStep"), elems...), nil
}

// notReturned returns the paths, in the state of the acceptance test, of attr
// (which is at path) and the attributes in it whose configured values are not
// there after an import: the API does not return parameters and properties that
// are only for requests, and does not know the versions of write-only values.
func notReturned(attr ir.AttributeIR, path string) []string {
	if !includeInExample(attr) {
		return nil
	}
	if attr.PathParam || attr.Parameter != "" || attr.WriteOnly || attr.VersionOf != "" || attr.WireDirection == ir.WireRequest {
		return []string{path}
	}
	objects, paths := []ir.SchemaIR{attr.Schema}, []string{path}
	if c := attr.Schema.Collection; c != nil && schema.IsObjectLike(c.ElementType) {
		objects, paths = nil, nil
		if c.Kind == ir.Map {
			for _, key := range exampleKeys(attr.Schema, "key") {
				objects, paths = append(objects, c.ElementType), append(paths, path+"."+key)
			}
		} else {
			for i, element := range exampleElements(attr.Schema) {
				objects, paths = append(objects, element), append(paths, path+"."+strconv.Itoa(i))
			}
		}
	}
	var out []string
	for i, object := range objects {
		for _, nested := range schema.ExampleBody(object).Attributes {
			out = append(out, notReturned(nested, paths[i]+"."+nested.Name)...)
		}
	}
	return out
}

func composeAggregateCheckFunc(checks []ast.Expr) ast.Expr {
	if len(checks) == 0 {
		return astgen.Call(astgen.QualExpr("resource", "ComposeAggregateTestCheckFunc"))
	}
	return astgen.Call(astgen.QualExpr("resource", "ComposeAggregateTestCheckFunc"), checks...)
}

// configFuncCallArgs builds the argument expressions passed to the generated
// config helper at a test step's call site, in the same fixed order the config
// template writes its fmt placeholders: the mock server URL (endpoint), the
// mock token URL (token_url, when the provider has a token-fetching OAuth2
// flow), the mock token URL again (oidc_token_url, when the provider has an
// OpenID Connect scheme), then the parameterized attribute value. The token
// URL is the mock server URL with the /oauth/token path appended, matching the
// endpoint the mock token stub (mockTokenEndpointStmts) registers; the same
// stub serves every grant, so both token URL attributes point at it.
func configFuncCallArgs(hasEndpoint, hasTokenURL, hasOIDCTokenURL, hasParam bool, paramValue string) []ast.Expr {
	args := []ast.Expr{}
	mockTokenURL := astgen.Binary(
		astgen.Selector(astgen.Ident("server"), "URL"),
		token.ADD,
		astgen.Lit("/oauth/token"),
	)
	if hasEndpoint {
		args = append(args, astgen.Selector(astgen.Ident("server"), "URL"))
	}
	if hasTokenURL {
		args = append(args, mockTokenURL)
	}
	if hasOIDCTokenURL {
		args = append(args, mockTokenURL)
	}
	if hasParam {
		args = append(args, astgen.Lit(hclEscape(paramValue)))
	}
	return args
}

// generateAcceptanceConfigFunction emits the helper that returns the HCL config
// for a test step. It accepts a server URL placeholder when the provider has an
// "endpoint" attribute, a token URL placeholder when the provider has a
// token-fetching OAuth2 flow, an OIDC token URL placeholder when the provider
// has an OpenID Connect scheme, and a name placeholder when a configurable
// primitive attribute was selected for the update step. The params mirror the
// fixed placeholder order in the template (endpoint, token_url, oidc_token_url,
// name).
func generateAcceptanceConfigFunction(f *astgen.File, name, tmpl string, hasEndpoint, hasTokenURL, hasOIDCTokenURL, hasParam bool) {
	params := []*ast.Field{}
	args := []ast.Expr{}
	if hasEndpoint {
		params = append(params, astgen.Field("serverURL", astgen.Ident("string"), ""))
		args = append(args, astgen.Ident("serverURL"))
	}
	if hasTokenURL {
		params = append(params, astgen.Field("tokenURL", astgen.Ident("string"), ""))
		args = append(args, astgen.Ident("tokenURL"))
	}
	if hasOIDCTokenURL {
		params = append(params, astgen.Field("oidcTokenURL", astgen.Ident("string"), ""))
		args = append(args, astgen.Ident("oidcTokenURL"))
	}
	if hasParam {
		params = append(params, astgen.Field("name", astgen.Ident("string"), ""))
		args = append(args, astgen.Ident("name"))
	}
	if len(args) > 0 {
		formatArgs := append([]ast.Expr{astgen.Lit(tmpl)}, args...)
		f.AddDecl(astgen.FuncDeclFull(name,
			astgen.Params(params...),
			astgen.Results(astgen.Field("", astgen.Ident("string"), "")),
			astgen.Block(astgen.Return(astgen.Call(astgen.QualExpr("fmt", "Sprintf"), formatArgs...))),
		))
		return
	}
	f.AddDecl(astgen.FuncDeclFull(name,
		nil,
		astgen.Results(astgen.Field("", astgen.Ident("string"), "")),
		astgen.Block(astgen.Return(astgen.Lit(tmpl))),
	))
}

// configArgument marks the place of an argument in the text of an acceptance
// configuration. No value in the text can contain it, because HCL strings escape
// control characters, so a "%" in a value is never taken for a placeholder.
const configArgument = "\x01"

// generateResourceAcceptanceConfigTemplate builds an HCL config string with Go
// fmt placeholders for the server URL ("%s"), the OAuth2 token URL ("%s", when
// the provider has a client_credentials scheme), and the parameterized attribute
// value ("%s"). The placeholder order is fixed: endpoint, token_url,
// oidc_token_url, then the parameterized resource attribute;
// configFuncCallArgs emits args in that order.
func generateResourceAcceptanceConfigTemplate(pir ir.ProviderIR, r ir.ResourceIR, paramAttr string, hasTokenURL, hasOIDCTokenURL bool) string {
	var h hclBuilder
	writeProviderAcceptanceConfig(&h, pir, hasTokenURL, hasOIDCTokenURL)
	h.writeLinef(`resource "%s" "example" {`, resourceTypeName(r))
	h.indent++
	writeHCLAcceptanceBody(&h, r.Schema, paramAttr)
	h.indent--
	h.writeLinef("}")
	text := h.b.String()
	if !strings.Contains(text, configArgument) {
		return text // used as it is, without fmt.Sprintf
	}
	return strings.ReplaceAll(strings.ReplaceAll(text, "%", "%%"), configArgument, "%s")
}

func writeProviderAcceptanceConfig(h *hclBuilder, pir ir.ProviderIR, hasTokenURL, hasOIDCTokenURL bool) {
	h.writeLinef(`provider "%s" {`, providerTypeName(pir))
	h.indent++
	// endpoint, token_url, and oidc_token_url carry fmt placeholders that
	// configFuncCallArgs fills positionally. Write them in a fixed order
	// (endpoint, then token_url, then oidc_token_url) before the remaining
	// attributes so the %s ordering in the template is deterministic regardless
	// of ConfigSchema attribute order; the matching configFuncCallArgs /
	// generateAcceptanceConfigFunction emit their args and params in this same
	// order.
	if findAcceptancePlaceholderAttr(pir, "endpoint") != nil {
		h.writeLinef(`endpoint = "%s"`, configArgument)
	}
	if hasTokenURL && findAcceptancePlaceholderAttr(pir, "token_url") != nil {
		h.writeLinef(`token_url = "%s"`, configArgument)
	}
	if hasOIDCTokenURL && findAcceptancePlaceholderAttr(pir, "oidc_token_url") != nil {
		h.writeLinef(`oidc_token_url = "%s"`, configArgument)
	}
	for _, attr := range pir.ConfigSchema.Attributes {
		if attr.Schema.Type == ir.TypeString && includeInExample(attr) {
			if attr.Name == "endpoint" {
				continue
			}
			if hasTokenURL && attr.Name == "token_url" {
				continue
			}
			if hasOIDCTokenURL && attr.Name == "oidc_token_url" {
				continue
			}
		}
		writeHCLAcceptanceAttribute(h, attr, "")
	}
	for _, block := range pir.ConfigSchema.Blocks {
		writeHCLAcceptanceBlock(h, block)
	}
	h.indent--
	h.writeLinef("}")
}

// writeHCLAcceptanceBody writes configurable attributes and blocks to the HCL
// template, substituting the parameterized attribute value with a fmt
// placeholder so the acceptance test can vary it between create and update
// steps.
//
// Attribute names are emitted directly as HCL identifiers. Terraform attribute
// names are always valid HCL identifiers, so no additional escaping is needed.
func writeHCLAcceptanceBody(h *hclBuilder, obj ir.ObjectSchemaIR, paramAttr string) {
	for _, attr := range obj.Attributes {
		if !includeInExample(attr) {
			continue
		}
		if attr.Name == paramAttr && schema.IsPrimitiveSchema(attr.Schema) {
			if attr.Schema.Type == ir.TypeString {
				h.writeLinef(`%s = "%s"`, attr.Name, configArgument)
			} else {
				h.writeLinef("%s = %s", attr.Name, configArgument)
			}
			continue
		}
		writeHCLAcceptanceAttribute(h, attr, "")
	}
	for _, block := range obj.Blocks {
		writeHCLAcceptanceBlock(h, block)
	}
}

func writeHCLAcceptanceAttribute(h *hclBuilder, attr ir.AttributeIR, _ string) {
	s := attr.Schema
	// A DynamicAttribute (a primitive dynamic, or a collection degraded to
	// dynamic because its element is/nests a dynamic) carries arbitrary JSON.
	// Configure it with a SCALAR placeholder, never a collection literal: a list
	// literal on a DynamicAttribute is parsed by the framework as a Tuple, whose
	// concrete element types the response mapping (dynamicValueFromRaw ->
	// inferTFTypes) cannot reliably reproduce, causing "wrong final value type:
	// tuple required" at apply. null round-trips for an Optional Dynamic
	// (omitted from the request body, absent from the echoed response); a string
	// literal round-trips for a Required Dynamic (the request side unwraps
	// UnderlyingValue, the response side rebuilds via dynamicValueFromRaw). Seen
	// on GitLab application.scopes (Required) and protected_branch.allowed_to_*
	// (Optional, degraded from array), and Grafana alert_rule.data.
	if schema.IsDynamicAttribute(s) {
		if attr.Required {
			h.writeLinef("%s = %s", attr.Name, `"example"`)
		} else {
			h.writeLinef("%s = %s", attr.Name, "null")
		}
		return
	}
	if s.Collection != nil {
		writeHCLAcceptanceCollectionAttribute(h, attr)
		return
	}
	// Union types (oneOf/anyOf): a discriminated union renders as a
	// SingleNestedAttribute merging variant fields plus the discriminator, with
	// a DiscriminatorValidator; any other union degrades to a
	// DynamicAttribute and is emitted as a scalar placeholder. Mirrors the
	// resource schema emission order (resource.go) so the config matches the
	// generated schema shape. Without this branch a union attribute (empty
	// Attributes in the IR) falls through to primitiveExampleValue and emits a
	// string for an object attribute, failing schema validation at plan time.
	if s.Union != nil {
		if writeHCLDiscriminatedUnion(h, attr, func(hh *hclBuilder, a ir.AttributeIR) {
			writeHCLAcceptanceAttribute(hh, a, "")
		}) {
			return
		}
		if attr.Required {
			h.writeLinef("%s = %s", attr.Name, `"example"`)
		} else {
			h.writeLinef("%s = %s", attr.Name, "null")
		}
		return
	}
	if schema.IsObjectLike(s) {
		h.writeLinef("%s = {", attr.Name)
		h.indent++
		writeHCLAcceptanceBody(h, schema.ExampleBody(s), "")
		h.indent--
		h.writeLinef("}")
		return
	}
	// The placeholder honors the schema's constraints (enum/const/bounds/
	// length/pattern) so the acceptance config satisfies the validators the
	// schema emits at plan time; an unconstrained schema keeps the type-only
	// placeholder.
	h.writeLinef("%s = %s", attr.Name, schemaExampleLiteral(s))
}

func writeHCLAcceptanceCollectionAttribute(h *hclBuilder, attr ir.AttributeIR) {
	s := attr.Schema
	elem := s.Collection.ElementType
	if elem.Collection != nil {
		h.writeLinef("%s = %s", attr.Name, typedLiteral(s))
		return
	}

	switch s.Collection.Kind {
	case ir.List, ir.Set:
		if schema.IsPrimitiveSchema(elem) {
			h.writeLinef("%s = %s", attr.Name, exampleList(s, schemaExampleLiteral))
			return
		}
		if schema.IsObjectLike(elem) {
			writeExampleObjects(h, attr, func(element ir.SchemaIR) { writeHCLAcceptanceBody(h, schema.ExampleBody(element), "") })
			return
		}
	case ir.Map:
		if schema.IsPrimitiveSchema(elem) || schema.IsObjectLike(elem) {
			writeExampleMap(h, attr, "key", func(key string) {
				if schema.IsPrimitiveSchema(elem) {
					h.writeLinef("%s = %s", key, schemaExampleLiteral(elem))
					return
				}
				h.writeLinef("%s = {", key)
				h.indent++
				writeHCLAcceptanceBody(h, schema.ExampleBody(elem), "")
				h.indent--
				h.writeLinef("}")
			})
			return
		}
	}

	h.writeLinef("%s = []", attr.Name)
}

func writeHCLAcceptanceBlock(h *hclBuilder, block ir.BlockIR) {
	h.writeLinef("%s {", block.Name)
	h.indent++
	writeHCLAcceptanceBody(h, block.Schema, "")
	h.indent--
	h.writeLinef("}")
}

// acceptanceParamAttribute selects the first configurable primitive attribute to
// vary across the create and update test steps, along with the constraint-aware
// create and updated values for it. It prefers a required or optional string
// attribute and falls back to any primitive attribute. An attribute whose
// constraints admit no two distinct valid values (const, a one-member enum, a
// degenerate numeric range, an unmatchable pattern) is skipped, so the update
// step never varies a value the generated validators would reject.
func acceptanceParamAttribute(r ir.ResourceIR) (name, create, updated string, ok bool) {
	// The update step mutates this attribute to verify the resource was
	// updated. The identifier (id) attribute must never be the mutation target:
	// changing it rewrites the resource's identity and, for a PUT-as-create
	// upsert, the instance path the Create/Update PUT substitutes, so the step
	// would not exercise a real update. Skip it regardless of Required/Optional.
	// The same goes for the other attributes that address it. A write-only
	// value is not in the state, so the step could not check it.
	identity := addressFields(r)
	// candidate reports whether the attribute can serve as the create/update
	// mutation parameter: a configurable scalar (not a collection or object),
	// included in the example config, not the identifier, and admitting two
	// distinct values its validators accept (acceptanceParamPair). A Required
	// Dynamic is excluded: Terraform rejects null for a Required attribute at
	// plan time ("Missing Configuration for Required Attribute"), and
	// writeHCLAcceptanceAttribute configures a Required Dynamic with a string
	// scalar ("example") instead, so it round-trips without needing a parameter
	// placeholder.
	candidate := func(attr ir.AttributeIR) bool {
		if !includeInExample(attr) || identity[naming.GoFieldName(attr.Name)] || attr.WriteOnly || attr.VersionOf != "" {
			return false
		}
		if attr.Schema.Collection != nil || schema.IsObjectLike(attr.Schema) {
			return false
		}
		if attr.Required && schema.IsDynamicAttribute(attr.Schema) {
			return false
		}
		var createVal, updatedVal string
		var pairOK bool
		createVal, updatedVal, pairOK = acceptanceParamPair(attr.Schema)
		if !pairOK {
			return false
		}
		create, updated = createVal, updatedVal
		return true
	}
	for _, attr := range r.Schema.Attributes {
		if candidate(attr) && attr.Schema.Type == ir.TypeString {
			return attr.Name, create, updated, true
		}
	}
	for _, attr := range r.Schema.Attributes {
		if candidate(attr) && attr.Schema.Type != "" {
			return attr.Name, create, updated, true
		}
	}
	return "", "", "", false
}

func providerHasEndpointAttr(pir ir.ProviderIR) bool {
	for _, attr := range pir.ConfigSchema.Attributes {
		if attr.Name == EndpointAttribute && attr.Schema.Type == ir.TypeString {
			return true
		}
	}
	return false
}

// providerHasOAuth2TokenFlow reports whether the provider declares an OAuth2
// scheme with a token-fetching flow whose interceptor reads the token_url
// config attribute: client_credentials, password, or authorization_code
// (refresh path). Such providers need the mock token endpoint and a token_url
// placeholder in the acceptance config.
func providerHasOAuth2TokenFlow(pir ir.ProviderIR) bool {
	for _, s := range pir.SecurityIR.Schemes {
		if s.Type != ir.SecuritySchemeOAuth2 || s.Flows == nil {
			continue
		}
		if s.Flows.ClientCredentials != nil || s.Flows.Password != nil || s.Flows.AuthorizationCode != nil {
			return true
		}
	}
	return false
}

// providerHasOpenIDConnect reports whether the provider declares an OpenID
// Connect scheme. Its generated interceptor reads the oidc_token_url config
// attribute (a token endpoint override that skips discovery), so such
// providers need the mock token endpoint and an oidc_token_url placeholder in
// the acceptance config.
func providerHasOpenIDConnect(pir ir.ProviderIR) bool {
	for _, s := range pir.SecurityIR.Schemes {
		if s.Type == ir.SecuritySchemeOpenIDConnect {
			return true
		}
	}
	return false
}

// findAcceptancePlaceholderAttr returns the first ConfigSchema attribute named
// name that is a string included in example output, or nil. Such attributes are
// written as fmt "%s" placeholders in the acceptance config (endpoint and
// token_url) rather than literal example values, so configFuncCallArgs can
// inject the mock server URL.
func findAcceptancePlaceholderAttr(pir ir.ProviderIR, name string) *ir.AttributeIR {
	for i := range pir.ConfigSchema.Attributes {
		attr := &pir.ConfigSchema.Attributes[i]
		if attr.Name == name && attr.Schema.Type == ir.TypeString && includeInExample(*attr) {
			return attr
		}
	}
	return nil
}

// firstSuccessCode returns the first declared success code for an operation,
// falling back to conventional default when the spec declares none.
func firstSuccessCode(codes []int, fallback int) int {
	if len(codes) == 0 {
		return fallback
	}
	return codes[0]
}
