package generator

// This file emits the generated "coverage" test files: a shared helpers file
// (testing_helpers_test.go) and one resource_<name>_remote_test.go per wired
// resource. The coverage tests exercise the extracted *Remote helper methods
// (createRemote/readRemote/updateRemote/deleteRemote) directly against an
// httptest mock, covering every reachable happy and unhappy HTTP branch without
// requiring TF_ACC acceptance mode or a tfsdk.Plan (whose Schema is built from
// an internal fwschema type generated code cannot instantiate).
//
// Generation stays deterministic: test function names derive only from the
// resource struct name and a fixed case taxonomy, and the emitted bodies carry
// no timestamps or random data.

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/token"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// retryDisabledOpt emits the client.WithRetry option that disables retries
// (maxRetries=0). The coverage tests exercise each construct's own error
// handling against a single mock response, not the client's retry/backoff
// loop — which is covered separately by client_test.go. Without this, every
// error-status and transport-error case would sleep through the default
// 3-retry exponential backoff (~10s each), making the suite unusably slow.
// A non-nil policy is required because DoWithRetry evaluates it before the
// attempt==maxRetries short-circuit; the backoff is never invoked at zero
// retries but is passed for clarity.
func retryDisabledOpt() ast.Expr {
	return astgen.Call(astgen.QualExpr("client", "WithRetry"),
		astgen.IntLit(0),
		astgen.QualExpr("client", "DefaultRetryPolicy"),
		astgen.QualExpr("client", "DefaultBackoff"),
	)
}

// SharedTestHelpersFile returns internal/provider/testing_helpers_test.go, a
// package-level test helper file emitted once per provider. It builds httptest
// mock clients and diagnostic assertions shared by every resource coverage test
// file. It is only emitted when at least one coverage test file is produced, so
// the helpers are never left unused (staticcheck U1000).
func SharedTestHelpersFile(clientImport string) File {
	relPath := path.Join("internal", "provider", "testing_helpers_test.go")
	return safeFile(relPath, func() File { return GoCodeAST(relPath, generateSharedTestHelpersFile(clientImport)) })
}

// generateSharedTestHelpersFile builds the *ast.File for the shared helpers.
func generateSharedTestHelpersFile(clientImport string) *ast.File {
	f := astgen.NewFile("provider")
	f.AddImport("errors", "")
	f.AddImport("net/http", "")
	f.AddImport("net/http/httptest", "")
	f.AddImport("strings", "")
	f.AddImport("testing", "")
	f.AddImport("github.com/hashicorp/terraform-plugin-framework/diag", "")
	f.AddImport(clientImport, "client")

	// newMockClient returns a *client.Client backed by an httptest server. The
	// server is closed via t.Cleanup so each test gets an isolated endpoint.
	f.AddComment("newMockClient returns a *client.Client backed by an httptest server using the supplied handler.")
	f.AddDecl(astgen.FuncDeclFull("newMockClient",
		astgen.Params(
			astgen.Field("t", astgen.StarExpr(astgen.QualExpr("testing", "T")), ""),
			astgen.Field("handler", astgen.QualExpr("http", "HandlerFunc"), ""),
		),
		astgen.Results(astgen.Field("", astgen.StarExpr(astgen.QualExpr("client", "Client")), "")),
		astgen.Block(
			astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("t"), "Helper"))),
			astgen.AssignSingle(astgen.Ident("ts"), astgen.Call(astgen.QualExpr("httptest", "NewServer"), astgen.Ident("handler"))),
			astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("t"), "Cleanup"), astgen.Selector(astgen.Ident("ts"), "Close"))),
			astgen.Return(astgen.Call(astgen.QualExpr("client", "New"),
				astgen.Call(astgen.QualExpr("client", "WithBaseURL"), astgen.Selector(astgen.Ident("ts"), "URL")),
				astgen.Call(astgen.QualExpr("client", "WithHTTPClient"), astgen.Call(astgen.Selector(astgen.Ident("ts"), "Client"))),
				retryDisabledOpt(),
			)),
		),
	))

	// newMockClientStatus returns a client whose server responds with a fixed
	// status code and body for every request, ignoring method/path/body.
	f.AddComment("newMockClientStatus returns a *client.Client whose server responds with the given status code and body for every request.")
	f.AddDecl(astgen.FuncDeclFull("newMockClientStatus",
		astgen.Params(
			astgen.Field("t", astgen.StarExpr(astgen.QualExpr("testing", "T")), ""),
			astgen.Field("status", astgen.Ident("int"), ""),
			astgen.Field("body", astgen.Ident("string"), ""),
		),
		astgen.Results(astgen.Field("", astgen.StarExpr(astgen.QualExpr("client", "Client")), "")),
		astgen.Block(
			astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("t"), "Helper"))),
			astgen.Return(astgen.Call(astgen.Ident("newMockClient"), astgen.Ident("t"),
				mockStatusHandlerLit("status", "body", ""),
			)),
		),
	))

	// newMockClientWithLocation is like newMockClientStatus but also sets a
	// Location response header, exercising the create identifier fallback for
	// string-identifier resources whose create response carries no body id.
	f.AddComment("newMockClientWithLocation returns a *client.Client whose server responds with the given status, Location header, and body.")
	f.AddDecl(astgen.FuncDeclFull("newMockClientWithLocation",
		astgen.Params(
			astgen.Field("t", astgen.StarExpr(astgen.QualExpr("testing", "T")), ""),
			astgen.Field("status", astgen.Ident("int"), ""),
			astgen.Field("location", astgen.Ident("string"), ""),
			astgen.Field("body", astgen.Ident("string"), ""),
		),
		astgen.Results(astgen.Field("", astgen.StarExpr(astgen.QualExpr("client", "Client")), "")),
		astgen.Block(
			astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("t"), "Helper"))),
			astgen.Return(astgen.Call(astgen.Ident("newMockClient"), astgen.Ident("t"),
				mockStatusHandlerLit("status", "body", "location"),
			)),
		),
	))

	// newTransportErrorClient returns a client whose server is already closed,
	// so every request fails with a transport error (connection refused),
	// exercising the "Could not send request" branch.
	f.AddComment("newTransportErrorClient returns a *client.Client whose backing server is closed, so every request fails with a transport error.")
	f.AddDecl(astgen.FuncDeclFull("newTransportErrorClient",
		astgen.Params(astgen.Field("t", astgen.StarExpr(astgen.QualExpr("testing", "T")), "")),
		astgen.Results(astgen.Field("", astgen.StarExpr(astgen.QualExpr("client", "Client")), "")),
		astgen.Block(
			astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("t"), "Helper"))),
			astgen.AssignSingle(astgen.Ident("ts"), astgen.Call(astgen.QualExpr("httptest", "NewServer"),
				astgen.Call(astgen.QualExpr("http", "HandlerFunc"),
					astgen.FuncLit(
						astgen.FuncType(
							astgen.Params(
								astgen.Field("w", astgen.QualExpr("http", "ResponseWriter"), ""),
								astgen.Field("r", astgen.StarExpr(astgen.QualExpr("http", "Request")), ""),
							),
							astgen.Results(),
						),
						astgen.Block(),
					),
				),
			)),
			astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("ts"), "Close"))),
			astgen.Return(astgen.Call(astgen.QualExpr("client", "New"),
				astgen.Call(astgen.QualExpr("client", "WithBaseURL"), astgen.Selector(astgen.Ident("ts"), "URL")),
				astgen.Call(astgen.QualExpr("client", "WithHTTPClient"), astgen.Call(astgen.Selector(astgen.Ident("ts"), "Client"))),
				retryDisabledOpt(),
			)),
		),
	))

	// newMalformedBaseURLClient returns a client with an unparseable base URL,
	// so NewRequest fails (url.JoinPath error), exercising the "Could not build
	// request" branch without a network round-trip.
	f.AddComment("newMalformedBaseURLClient returns a *client.Client whose base URL is unparseable, so NewRequest always fails.")
	f.AddDecl(astgen.FuncDeclFull("newMalformedBaseURLClient",
		astgen.Params(astgen.Field("t", astgen.StarExpr(astgen.QualExpr("testing", "T")), "")),
		astgen.Results(astgen.Field("", astgen.StarExpr(astgen.QualExpr("client", "Client")), "")),
		astgen.Block(
			astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("t"), "Helper"))),
			astgen.Return(astgen.Call(astgen.QualExpr("client", "New"),
				astgen.Call(astgen.QualExpr("client", "WithBaseURL"), astgen.Lit(":")),
				retryDisabledOpt(),
			)),
		),
	))

	// newMockClientReadErrorBody returns a client whose every response carries a
	// body that fails on Read, so a non-success status surfaces "Could not read
	// error response" (client.NewAPIError's io.ReadAll returns an error). A
	// custom RoundTripper supplies the response directly, bypassing the network,
	// because an httptest server always serves a fully-readable body.
	f.AddComment("newMockClientReadErrorBody returns a *client.Client whose responses carry a body that errors on Read, exercising the Could not read error response branch.")
	f.AddDecl(astgen.FuncDeclFull("newMockClientReadErrorBody",
		astgen.Params(
			astgen.Field("t", astgen.StarExpr(astgen.QualExpr("testing", "T")), ""),
			astgen.Field("status", astgen.Ident("int"), ""),
		),
		astgen.Results(astgen.Field("", astgen.StarExpr(astgen.QualExpr("client", "Client")), "")),
		astgen.Block(
			astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("t"), "Helper"))),
			astgen.Return(astgen.Call(astgen.QualExpr("client", "New"),
				astgen.Call(astgen.QualExpr("client", "WithBaseURL"), astgen.Lit("http://read-error.test")),
				astgen.Call(astgen.QualExpr("client", "WithHTTPClient"),
					astgen.UnaryPtr(astgen.CompositeLit(astgen.QualExpr("http", "Client"),
						astgen.KeyValue("Transport", astgen.CompositeLit(astgen.Ident("readErrorTransport"),
							astgen.KeyValue("status", astgen.Ident("status")),
						)),
					)),
				),
				retryDisabledOpt(),
			)),
		),
	))

	// requireNoErrors fails the test if diags contains any error.
	f.AddComment("requireNoErrors fails the test if diags contains any error-level diagnostic.")
	f.AddDecl(astgen.FuncDeclFull("requireNoErrors",
		astgen.Params(
			astgen.Field("t", astgen.StarExpr(astgen.QualExpr("testing", "T")), ""),
			astgen.Field("diags", astgen.QualExpr("diag", "Diagnostics"), ""),
		),
		astgen.Results(),
		astgen.Block(
			astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("t"), "Helper"))),
			astgen.If(
				astgen.Call(astgen.Selector(astgen.Ident("diags"), "HasError")),
				astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("t"), "Fatalf"),
					astgen.Lit("expected no diagnostics errors, got: %s"),
					astgen.Ident("diags"),
				)),
			),
		),
	))

	// hasErrorContaining passes when some diagnostic's Summary or Detail
	// contains substr; otherwise it fails. Asserting on substrings keeps the
	// tests robust to fmt.Sprintf formatting and apiErr.Error() variance.
	f.AddComment("hasErrorContaining fails the test unless some diagnostic's Summary or Detail contains substr.")
	f.AddDecl(astgen.FuncDeclFull("hasErrorContaining",
		astgen.Params(
			astgen.Field("t", astgen.StarExpr(astgen.QualExpr("testing", "T")), ""),
			astgen.Field("diags", astgen.QualExpr("diag", "Diagnostics"), ""),
			astgen.Field("substr", astgen.Ident("string"), ""),
		),
		astgen.Results(),
		astgen.Block(
			astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("t"), "Helper"))),
			astgen.RangeStmt(astgen.Ident("_"), astgen.Ident("d"), token.DEFINE, astgen.Ident("diags"),
				astgen.Block(
					astgen.If(
						astgen.Binary(
							astgen.Call(astgen.QualExpr("strings", "Contains"), astgen.Call(astgen.Selector(astgen.Ident("d"), "Summary")), astgen.Ident("substr")),
							token.LOR,
							astgen.Call(astgen.QualExpr("strings", "Contains"), astgen.Call(astgen.Selector(astgen.Ident("d"), "Detail")), astgen.Ident("substr")),
						),
						astgen.Return(),
					),
				),
			),
			astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("t"), "Fatalf"),
				astgen.Lit("expected a diagnostic containing %q, got: %s"),
				astgen.Ident("substr"),
				astgen.Ident("diags"),
			)),
		),
	))

	// readErrorTransport is an http.RoundTripper that returns a response whose
	// body fails on Read, so client.NewAPIError surfaces a read error instead of
	// parsing a body. failingReadBody is the erroring io.ReadCloser it serves.
	f.AddComment("readErrorTransport is an http.RoundTripper that returns a response with a failing body for every request.")
	f.AddDecl(astgen.TypeDecl("readErrorTransport", astgen.StructType(
		astgen.Field("status", astgen.Ident("int"), ""),
	)))
	f.AddDecl(astgen.MethodDecl("RoundTrip", "r", astgen.Ident("readErrorTransport"),
		astgen.Params(astgen.Field("_", astgen.StarExpr(astgen.QualExpr("http", "Request")), "")),
		astgen.Results(
			astgen.Field("", astgen.StarExpr(astgen.QualExpr("http", "Response")), ""),
			astgen.Field("", astgen.Ident("error"), ""),
		),
		astgen.Block(
			astgen.Return(
				astgen.UnaryPtr(astgen.CompositeLit(astgen.QualExpr("http", "Response"),
					astgen.KeyValue("StatusCode", astgen.Selector(astgen.Ident("r"), "status")),
					astgen.KeyValue("Header", astgen.CompositeLit(astgen.QualExpr("http", "Header"))),
					astgen.KeyValue("Body", astgen.CompositeLit(astgen.Ident("failingReadBody"))),
				)),
				astgen.Nil(),
			),
		),
	))
	f.AddComment("failingReadBody is an io.ReadCloser whose Read always errors, so io.ReadAll fails.")
	f.AddDecl(astgen.TypeDecl("failingReadBody", astgen.StructType()))
	f.AddDecl(astgen.MethodDecl("Read", "_", astgen.Ident("failingReadBody"),
		astgen.Params(astgen.Field("_", astgen.SliceType(astgen.Ident("byte")), "")),
		astgen.Results(
			astgen.Field("", astgen.Ident("int"), ""),
			astgen.Field("", astgen.Ident("error"), ""),
		),
		astgen.Block(
			astgen.Return(astgen.IntLit(0), astgen.Call(astgen.QualExpr("errors", "New"), astgen.Lit("read boom"))),
		),
	))
	f.AddDecl(astgen.MethodDecl("Close", "_", astgen.Ident("failingReadBody"),
		astgen.Params(),
		astgen.Results(astgen.Field("", astgen.Ident("error"), "")),
		astgen.Block(
			astgen.Return(astgen.Nil()),
		),
	))

	return f.AST()
}

// mockStatusHandlerLit returns a func(http.ResponseWriter, *http.Request) that
// writes the optional Location header, the status code, and the body. statusVar
// and bodyVar name the enclosing identifiers to reference; locationVar is empty
// when no Location header should be set.
func mockStatusHandlerLit(statusVar, bodyVar, locationVar string) *ast.FuncLit {
	body := make([]ast.Stmt, 0, 3)
	if locationVar != "" {
		body = append(body,
			astgen.If(
				astgen.NotEqual(astgen.Ident(locationVar), astgen.Lit("")),
				astgen.Block(astgen.ExprStmt(astgen.Call(
					astgen.Selector(astgen.Call(astgen.Selector(astgen.Ident("w"), "Header")), "Set"),
					astgen.Lit("Location"),
					astgen.Ident(locationVar),
				))),
			),
		)
	}
	body = append(body,
		astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("w"), "WriteHeader"), astgen.Ident(statusVar))),
		astgen.AssignStmt(
			[]ast.Expr{astgen.Ident("_"), astgen.Ident("_")},
			[]ast.Expr{astgen.Call(astgen.Selector(astgen.Ident("w"), "Write"), byteSliceCall(astgen.Ident(bodyVar)))},
			token.ASSIGN,
		),
	)
	return astgen.FuncLit(
		astgen.FuncType(
			astgen.Params(
				astgen.Field("w", astgen.QualExpr("http", "ResponseWriter"), ""),
				astgen.Field("r", astgen.StarExpr(astgen.QualExpr("http", "Request")), ""),
			),
			astgen.Results(),
		),
		astgen.Block(body...),
	)
}

// byteSliceCall returns the conversion expression []byte(arg).
func byteSliceCall(arg ast.Expr) *ast.CallExpr {
	return &ast.CallExpr{Fun: astgen.SliceType(astgen.Ident("byte")), Args: []ast.Expr{arg}}
}

// ResourceCoverageTestFile returns internal/provider/resource_<name>_remote_test.go
// for a single wired resource, or nil if the resource is not coverage-eligible
// (unwired, or a binary file-upload create whose body the mock cannot round-trip).
func ResourceCoverageTestFile(r ir.ResourceIR, clientImport string) File {
	relPath := constructGoPath(kindResourceFile, r.Name, remoteTestSuffix)
	file, err := renderEntitySafely(func() (*ast.File, error) { return generateResourceCoverageTestFile(r, clientImport) })
	if err != nil {
		return ErrorFile(relPath, err)
	}
	return GoCodeAST(relPath, file)
}

// ResourceCoverageTestFiles returns the coverage test files for every
// coverage-eligible (wired, non-binary-upload) resource, in the order supplied.
func ResourceCoverageTestFiles(resources []ir.ResourceIR, clientImport string) []File {
	files := make([]File, 0, len(resources))
	for _, r := range resources {
		if !planResourceWiring(r).wired || resourceCreateHasBinaryUpload(r) {
			continue
		}
		files = append(files, ResourceCoverageTestFile(r, clientImport))
	}
	return files
}

// generateResourceCoverageTestFile builds the *ast.File for a single resource's
// coverage tests. It returns an error when the resource is not coverage-eligible
// (unwired, or a binary file-upload create); ResourceCoverageTestFiles filters
// those out so the public file emitter is never invoked on them in normal flows,
// and a direct call fails loudly rather than emitting a stub.
func generateResourceCoverageTestFile(r ir.ResourceIR, _ string) (*ast.File, error) {
	plan := planResourceWiring(r)
	if !plan.wired {
		return nil, fmt.Errorf("resource %q is not wired to a remote API endpoint", r.Name)
	}
	if resourceCreateHasBinaryUpload(r) {
		return nil, fmt.Errorf("resource %q create is a binary file upload and cannot be exercised by the mock coverage tests", r.Name)
	}

	f := astgen.NewFile("provider")
	f.AddImport("context", "")
	f.AddImport("testing", "")
	f.AddImport("github.com/hashicorp/terraform-plugin-framework/resource", "")

	structName := resourceStructName(r)
	modelName := resourceModelName(r)
	info := resourceIDFieldInfo(r)

	cases := withoutImpossibleBodies(buildResourceCoverageCases(r, plan, info), plan)
	cases = adaptETagCoverageCases(cases, plan)
	cases = append(cases, etagCoverageCases(r, plan, info)...)
	for i := range cases {
		addCoverageModels(&cases[i], r, plan, modelName)
	}
	for _, c := range cases {
		if c.needsHTTP {
			f.AddImport("net/http", "")
		}
	}
	addCoverageTests(f, structName, cases, func(c coverageCase) *ast.FuncDecl {
		return coverageTestDecl(structName, modelName, "resource", c)
	})

	return f.AST(), nil
}

// coverageCase describes one generated TestXxx coverage function.
type coverageCase struct {
	suffix  string // e.g. "Create_Happy"
	method  string // receiver method, e.g. "createRemote"
	resp    string // resource response type, e.g. "CreateResponse"
	capture string // variable that the helper's own result is assigned to, "" to discard it
	intent  string // human description for the doc comment
	client  ast.Expr
	asserts []ast.Stmt
	// args are extra helper arguments passed between the model and resp (the
	// ifMatch ETag of updateRemote/deleteRemote). lhs, when set, names the
	// variables the call's results are assigned to ("_" discards one); it
	// overrides capture. needsHTTP marks a case whose client is
	// built from an inline http handler, requiring the net/http import.
	args      []ast.Expr
	lhs       []string
	needsHTTP bool
	// fields are the fields that are set in the model, and modelArgs the other
	// models passed after it. emptyModel keeps both without values.
	fields     []ast.Expr
	modelArgs  []ast.Expr
	emptyModel bool
	// setup changes the model m before it is used.
	setup []ast.Stmt
	// listed is the number of objects that a list resource has to return.
	listed int
}

func (c coverageCase) funcName(structName string) string {
	return "Test" + structName + "_" + c.suffix
}

// buildResourceCoverageCases assembles the happy + unhappy taxonomy for each
// wired CRUD operation of a resource. The taxonomy maps 1:1 to the reachable
// AddError branches in the generated *Remote helpers.
func buildResourceCoverageCases(r ir.ResourceIR, plan resourceWiringPlan, info idFieldInfo) []coverageCase {
	var cases []coverageCase

	// Create.
	createHappy := createdBodyJSON(r, plan, info, true)
	cases = append(cases,
		coverageCase{suffix: "Create_Happy", method: "createRemote", resp: "CreateResponse",
			intent:  "happy path returns the success status and an identifier in the body",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan.create)), astgen.Lit(createHappy)),
			asserts: []ast.Stmt{requireNoErrorsStmt()},
		},
		coverageCase{suffix: "Create_NilClient", method: "createRemote", resp: "CreateResponse",
			intent:  "nil client surfaces the Client Not Configured diagnostic",
			client:  nil,
			asserts: []ast.Stmt{hasErrorContainingStmt("Client Not Configured")},
		},
		coverageCase{suffix: "Create_BuildError", method: "createRemote", resp: "CreateResponse",
			intent:  "malformed base URL surfaces Could not build request",
			client:  astgen.Call(astgen.Ident("newMalformedBaseURLClient"), astgen.Ident("t")),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not build request")},
		},
		coverageCase{suffix: "Create_SendError", method: "createRemote", resp: "CreateResponse",
			intent:  "transport error surfaces Could not send request",
			client:  astgen.Call(astgen.Ident("newTransportErrorClient"), astgen.Ident("t")),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not send request")},
		},
		coverageCase{suffix: "Create_APIError", method: "createRemote", resp: "CreateResponse",
			intent:  "non-success status surfaces the API error summary",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(coverageErrorStatus(plan.create)), astgen.Lit(`{"message":"boom"}`)),
			asserts: []ast.Stmt{hasErrorContainingStmt(fmt.Sprintf("Error creating %s", resourceTypeName(r)))},
		},
		coverageCase{suffix: "Create_APIErrorReadBody", method: "createRemote", resp: "CreateResponse",
			intent:  "non-success status whose error body cannot be read surfaces Could not read error response",
			client:  astgen.Call(astgen.Ident("newMockClientReadErrorBody"), astgen.Ident("t"), astgen.IntLit(coverageErrorStatus(plan.create))),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not read error response")},
		},
		coverageCase{suffix: "Create_InvalidJSON", method: "createRemote", resp: "CreateResponse",
			intent:  "success status with a malformed body surfaces Could not decode response body",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan.create)), astgen.Lit(`{{`)),
			capture: createdResult,
			asserts: []ast.Stmt{acceptedStmt(createdResult), hasErrorContainingStmt("Could not decode response body")},
		},
	)
	cases = append(cases, missingPathValueCases("createRemote", "CreateResponse", plan.create)...)
	// The API decides the identifier when it can be computed and the create
	// request does not need it.
	assigned := info.found && isComputedField(r, info.field) && !setsField(plan.create, info.field)
	if body, ok := mapErrBody(info); ok && assigned {
		cases = append(cases, coverageCase{suffix: "Create_MapError", method: "createRemote", resp: "CreateResponse",
			intent:  "a wrong-typed identifier surfaces Could not map response to state, and the object still counts as created",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan.create)), astgen.Lit(body)),
			capture: createdResult,
			asserts: []ast.Stmt{acceptedStmt(createdResult), hasErrorContainingStmt("Could not map response to state")},
		})
	}
	assigned = assigned && idIsAddress(r, info)
	if assigned {
		cases = append(cases, coverageCase{suffix: "Create_MissingID", method: "createRemote", resp: "CreateResponse",
			intent:  "a response without an identifier surfaces the missing-identifier diagnostic, and the object still counts as created",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan.create)), astgen.Lit(`{}`)),
			capture: createdResult,
			asserts: []ast.Stmt{acceptedStmt(createdResult), hasErrorContainingStmt("which identifies the new object")},
		})
	}
	if assigned && info.primitive == ir.TypeString {
		// createRemote's Location fallback extracts the trailing path segment
		// from the header, so the test must expect that segment, not the
		// full URL. Mirror the extraction here so the two cannot drift.
		loc := "http://example.test/folders/example-id"
		want := loc
		want = strings.TrimRight(want, "/")
		if i := strings.LastIndex(want, "/"); i >= 0 {
			want = want[i+1:]
		}
		cases = append(cases, coverageCase{suffix: "Create_LocationFallback", method: "createRemote", resp: "CreateResponse",
			intent: "success status with no body id but a Location header sets the string identifier from the header's trailing path segment",
			client: astgen.Call(astgen.Ident("newMockClientWithLocation"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan.create)), astgen.Lit(loc), astgen.Lit(createdBodyJSON(r, plan, info, false))),
			asserts: []ast.Stmt{
				requireNoErrorsStmt(),
				astgen.If(
					astgen.NotEqual(
						astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("m"), info.field), "ValueString")),
						astgen.Lit(want),
					),
					astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("t"), "Fatalf"),
						astgen.Lit("identifier = %q, want %q"),
						astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("m"), info.field), "ValueString")),
						astgen.Lit(want),
					)),
				),
			},
		})
	}

	// Read.
	readCases := []coverageCase{
		{suffix: "Read_Happy", method: "readRemote", resp: "ReadResponse", capture: "removed",
			intent: "happy path returns the success status and reports removed=false with no errors",
			client: astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan.read)), astgen.Lit(readBodyJSON(plan.read, idBodyJSON(info)))),
			asserts: []ast.Stmt{
				astgen.If(astgen.Ident("removed"), astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("t"), "Fatalf"), astgen.Lit("expected removed=false on happy path")))),
				requireNoErrorsStmt(),
			},
		},
		{suffix: "Read_NilClient", method: "readRemote", resp: "ReadResponse",
			intent:  "nil client surfaces the Client Not Configured diagnostic",
			client:  nil,
			asserts: []ast.Stmt{hasErrorContainingStmt("Client Not Configured")},
		},
		{suffix: "Read_BuildError", method: "readRemote", resp: "ReadResponse",
			intent:  "malformed base URL surfaces Could not build request",
			client:  astgen.Call(astgen.Ident("newMalformedBaseURLClient"), astgen.Ident("t")),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not build request")},
		},
		{suffix: "Read_SendError", method: "readRemote", resp: "ReadResponse",
			intent:  "transport error surfaces Could not send request",
			client:  astgen.Call(astgen.Ident("newTransportErrorClient"), astgen.Ident("t")),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not send request")},
		},
		{suffix: "Read_NotFound", method: "readRemote", resp: "ReadResponse", capture: "removed",
			intent: "404 reports removed=true with no error so the framework drops the resource from state",
			client: astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(404), astgen.Lit(``)),
			asserts: []ast.Stmt{
				astgen.If(astgen.Unary(token.NOT, astgen.Ident("removed")), astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("t"), "Fatalf"), astgen.Lit("expected removed=true on 404")))),
				requireNoErrorsStmt(),
			},
		},
		{suffix: "Read_APIError", method: "readRemote", resp: "ReadResponse",
			intent:  "non-success status surfaces the API error summary",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(coverageErrorStatus(plan.read)), astgen.Lit(`{"message":"boom"}`)),
			asserts: []ast.Stmt{hasErrorContainingStmt(fmt.Sprintf("Error reading %s", resourceTypeName(r)))},
		},
		{suffix: "Read_APIErrorReadBody", method: "readRemote", resp: "ReadResponse",
			intent:  "non-success status whose error body cannot be read surfaces Could not read error response",
			client:  astgen.Call(astgen.Ident("newMockClientReadErrorBody"), astgen.Ident("t"), astgen.IntLit(coverageErrorStatus(plan.read))),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not read error response")},
		},
		{suffix: "Read_InvalidJSON", method: "readRemote", resp: "ReadResponse",
			intent:  "success status with a malformed body surfaces Could not decode response body",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan.read)), astgen.Lit(`{{`)),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not decode response body")},
		},
	}
	if plan.read.responseIsCollection {
		readCases = append(readCases, coverageCase{suffix: "Read_NotListed", method: "readRemote", resp: "ReadResponse", capture: "removed",
			intent: "a list without the object reports removed=true",
			client: astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan.read)), astgen.Lit(readBodyJSON(plan.read, ""))),
			asserts: []ast.Stmt{
				astgen.If(astgen.Unary(token.NOT, astgen.Ident("removed")), astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("t"), "Fatalf"), astgen.Lit("expected removed=true when the list does not have the object")))),
				requireNoErrorsStmt(),
			},
		})
	} else if body, ok := mapErrBody(info); ok {
		readCases = append(readCases, coverageCase{suffix: "Read_MapError", method: "readRemote", resp: "ReadResponse",
			intent:  "success status with a wrong-typed identifier surfaces Could not map response to state",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan.read)), astgen.Lit(readBodyJSON(plan.read, body))),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not map response to state")},
		})
	}
	cases = append(cases, readCases...)
	cases = append(cases, missingPathValueCases("readRemote", "ReadResponse", plan.read)...)

	// Update (only when wired).
	if plan.update {
		cases = append(cases, missingPathValueCases("updateRemote", "UpdateResponse", plan.updateOp)...)
		updateCases := []coverageCase{
			{suffix: "Update_Happy", method: "updateRemote", resp: "UpdateResponse",
				intent:  "happy path returns the success status with no errors",
				client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan.updateOp)), astgen.Lit(`{}`)),
				asserts: []ast.Stmt{requireNoErrorsStmt()},
			},
			{suffix: "Update_NilClient", method: "updateRemote", resp: "UpdateResponse",
				intent:  "nil client surfaces the Client Not Configured diagnostic",
				client:  nil,
				asserts: []ast.Stmt{hasErrorContainingStmt("Client Not Configured")},
			},
			{suffix: "Update_BuildError", method: "updateRemote", resp: "UpdateResponse",
				intent:  "malformed base URL surfaces Could not build request",
				client:  astgen.Call(astgen.Ident("newMalformedBaseURLClient"), astgen.Ident("t")),
				asserts: []ast.Stmt{hasErrorContainingStmt("Could not build request")},
			},
			{suffix: "Update_SendError", method: "updateRemote", resp: "UpdateResponse",
				intent:  "transport error surfaces Could not send request",
				client:  astgen.Call(astgen.Ident("newTransportErrorClient"), astgen.Ident("t")),
				asserts: []ast.Stmt{hasErrorContainingStmt("Could not send request")},
			},
			{suffix: "Update_APIError", method: "updateRemote", resp: "UpdateResponse",
				intent:  "non-success status surfaces the API error summary",
				client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(coverageErrorStatus(plan.updateOp)), astgen.Lit(`{"message":"boom"}`)),
				asserts: []ast.Stmt{hasErrorContainingStmt(fmt.Sprintf("Error updating %s", resourceTypeName(r)))},
			},
			{suffix: "Update_APIErrorReadBody", method: "updateRemote", resp: "UpdateResponse",
				intent:  "non-success status whose error body cannot be read surfaces Could not read error response",
				client:  astgen.Call(astgen.Ident("newMockClientReadErrorBody"), astgen.Ident("t"), astgen.IntLit(coverageErrorStatus(plan.updateOp))),
				asserts: []ast.Stmt{hasErrorContainingStmt("Could not read error response")},
			},
			{suffix: "Update_InvalidJSON", method: "updateRemote", resp: "UpdateResponse",
				intent:  "success status with a malformed body surfaces Could not decode response body",
				client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan.updateOp)), astgen.Lit(`{{`)),
				capture: updatedResult,
				asserts: []ast.Stmt{acceptedStmt(updatedResult), hasErrorContainingStmt("Could not decode response body")},
			},
		}
		if body, ok := mapErrBody(info); ok && isComputedField(r, info.field) && !setsField(crudOperationPlan{queryParams: plan.updateOp.queryParams, headerParams: plan.updateOp.headerParams, cookieParams: plan.updateOp.cookieParams}, info.field) {
			updateCases = append(updateCases, coverageCase{suffix: "Update_MapError", method: "updateRemote", resp: "UpdateResponse",
				intent:  "success status with a wrong-typed identifier surfaces Could not map response to state",
				client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan.updateOp)), astgen.Lit(body)),
				asserts: []ast.Stmt{hasErrorContainingStmt("Could not map response to state")},
			})
		}
		cases = append(cases, updateCases...)
	}

	cases = append(cases, missingPathValueCases("deleteRemote", "DeleteResponse", plan.delete)...)

	// Delete. Delete does not decode a response body, so there are no
	// InvalidJSON/MapError cases; a 404 is a silent success (already deleted).
	cases = append(cases,
		coverageCase{suffix: "Delete_Happy", method: "deleteRemote", resp: "DeleteResponse",
			intent:  "happy path returns the success status with no errors",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan.delete)), astgen.Lit(``)),
			asserts: []ast.Stmt{requireNoErrorsStmt()},
		},
		coverageCase{suffix: "Delete_NilClient", method: "deleteRemote", resp: "DeleteResponse",
			intent:  "nil client surfaces the Client Not Configured diagnostic",
			client:  nil,
			asserts: []ast.Stmt{hasErrorContainingStmt("Client Not Configured")},
		},
		coverageCase{suffix: "Delete_BuildError", method: "deleteRemote", resp: "DeleteResponse",
			intent:  "malformed base URL surfaces Could not build request",
			client:  astgen.Call(astgen.Ident("newMalformedBaseURLClient"), astgen.Ident("t")),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not build request")},
		},
		coverageCase{suffix: "Delete_SendError", method: "deleteRemote", resp: "DeleteResponse",
			intent:  "transport error surfaces Could not send request",
			client:  astgen.Call(astgen.Ident("newTransportErrorClient"), astgen.Ident("t")),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not send request")},
		},
		coverageCase{suffix: "Delete_NotFoundSuccess", method: "deleteRemote", resp: "DeleteResponse",
			intent:  "404 is treated as already deleted and surfaces no error",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(404), astgen.Lit(``)),
			asserts: []ast.Stmt{requireNoErrorsStmt()},
		},
		coverageCase{suffix: "Delete_APIError", method: "deleteRemote", resp: "DeleteResponse",
			intent:  "non-success status surfaces the API error summary",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(coverageErrorStatus(plan.delete)), astgen.Lit(`{"message":"boom"}`)),
			asserts: []ast.Stmt{hasErrorContainingStmt(fmt.Sprintf("Error deleting %s", resourceTypeName(r)))},
		},
		coverageCase{suffix: "Delete_APIErrorReadBody", method: "deleteRemote", resp: "DeleteResponse",
			intent:  "non-success status whose error body cannot be read surfaces Could not read error response",
			client:  astgen.Call(astgen.Ident("newMockClientReadErrorBody"), astgen.Ident("t"), astgen.IntLit(coverageErrorStatus(plan.delete))),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not read error response")},
		},
	)

	return cases
}

// missingPathValueCases returns the case that the helper refuses to send a
// request whose path would be incomplete.
func missingPathValueCases(method, resp string, op crudOperationPlan) []coverageCase {
	if !hasPathValue(op) {
		return nil
	}
	verb := strings.TrimSuffix(method, "Remote")
	return []coverageCase{{
		suffix: strings.ToUpper(verb[:1]) + verb[1:] + "_MissingPathValue", method: method, resp: resp, emptyModel: true,
		intent:  "a missing value for the request path is reported instead of sending the request",
		client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(404), astgen.Lit("")),
		asserts: []ast.Stmt{hasErrorContainingStmt("so the request path")},
	}}
}

// idIsAddress reports whether later requests need the identifier.
func idIsAddress(r ir.ResourceIR, info idFieldInfo) bool {
	for _, attr := range r.Schema.Attributes {
		if attr.Name == info.attr && attr.Required {
			return false
		}
	}
	return resourceAddressFields(r)[info.field]
}

// acceptedStmt asserts that createRemote or updateRemote reported that the API
// accepted the request.
func acceptedStmt(result string) ast.Stmt {
	return astgen.If(astgen.Unary(token.NOT, astgen.Ident(result)), astgen.ExprStmt(astgen.Call(
		astgen.Selector(astgen.Ident("t"), "Fatalf"),
		astgen.Lit("the API accepted the request, so "+result+" must be true"),
	)))
}

// coverageTestDecl emits a single TestXxx function for one coverage case. It
// constructs the receiver (with the case's client or nil), a zero-value model,
// a bare framework response, invokes the *Remote helper, and runs the case's
// assertions. respPkg is the import qualifier of the framework response type
// ("resource" for resources, "datasource" for data sources, etc.).
func coverageTestDecl(structName, modelName, respPkg string, c coverageCase) *ast.FuncDecl {
	recvLit := astgen.CompositeLit(astgen.Ident(structName))
	if c.client != nil {
		recvLit = astgen.CompositeLit(astgen.Ident(structName), astgen.KeyValue("client", c.client))
	}

	body := make([]ast.Stmt, 0, 4+len(c.asserts))
	body = append(body,
		astgen.AssignSingle(astgen.Ident("r"), astgen.UnaryPtr(recvLit)),
		astgen.AssignSingle(astgen.Ident("m"), astgen.CompositeLit(astgen.Ident(modelName), c.fields...)),
	)
	body = append(body, c.setup...)
	body = append(body, astgen.AssignSingle(astgen.Ident("resp"), astgen.UnaryPtr(astgen.CompositeLit(astgen.QualExpr(respPkg, c.resp)))))

	callArgs := make([]ast.Expr, 0, len(c.args)+len(c.modelArgs)+3)
	callArgs = append(callArgs,
		astgen.Call(astgen.QualExpr("context", "Background")),
		astgen.UnaryPtr(astgen.Ident("m")),
	)
	callArgs = append(callArgs, c.modelArgs...)
	callArgs = append(callArgs, c.args...)
	callArgs = append(callArgs, astgen.Ident("resp"))
	call := astgen.Call(astgen.Selector(astgen.Ident("r"), c.method), callArgs...)
	switch {
	case len(c.lhs) > 0:
		lhs := make([]ast.Expr, len(c.lhs))
		for i, name := range c.lhs {
			lhs[i] = astgen.Ident(name)
		}
		body = append(body, astgen.Assign(lhs, []ast.Expr{call}))
	case c.capture != "":
		body = append(body, astgen.AssignSingle(astgen.Ident(c.capture), call))
	default:
		body = append(body, astgen.ExprStmt(call))
	}
	body = append(body, c.asserts...)

	return astgen.FuncDeclFull(c.funcName(structName),
		astgen.Params(astgen.Field("t", astgen.StarExpr(astgen.QualExpr("testing", "T")), "")),
		astgen.Results(),
		astgen.Block(body...),
	)
}

// requireNoErrorsStmt returns requireNoErrors(t, resp.Diagnostics). The
// response variable in every coverage test is named "resp".
func requireNoErrorsStmt() ast.Stmt {
	return astgen.ExprStmt(astgen.Call(astgen.Ident("requireNoErrors"), astgen.Ident("t"), astgen.Selector(astgen.Ident("resp"), "Diagnostics")))
}

// hasErrorContainingStmt returns hasErrorContaining(t, resp.Diagnostics, substr).
func hasErrorContainingStmt(substr string) ast.Stmt {
	return astgen.ExprStmt(astgen.Call(astgen.Ident("hasErrorContaining"), astgen.Ident("t"), astgen.Selector(astgen.Ident("resp"), "Diagnostics"), astgen.Lit(substr)))
}

// happyStatus returns the success status code the happy-path mock should serve:
// the operation's first declared success code that allows a response body, or
// else the first one, falling back to 200 when the spec surfaced none (matching
// the generated 2xx-range success condition).
func happyStatus(op crudOperationPlan) int {
	if i := slices.IndexFunc(op.successCodes, allowsBody); i >= 0 {
		return op.successCodes[i]
	}
	return firstSuccessCode(op.successCodes, 200)
}

// coverageErrorStatus returns a 5xx status code the unhappy-path mock should
// serve: one that is not a success code, not a 404 (handled specially by
// read/delete), and not a code with a declared error mapping (which would
// bypass the generic client.NewAPIError path the test exercises). Iterating the
// 5xx range guarantees such a code exists for any realistic spec.
func coverageErrorStatus(op crudOperationPlan) int {
	banned := map[int]bool{404: true}
	for _, c := range op.successCodes {
		banned[c] = true
	}
	for c := range op.errorMappings {
		banned[c] = true
	}
	for s := 500; s < 600; s++ {
		if !banned[s] {
			return s
		}
	}
	return 599
}

// idBodyJSON returns the JSON object that has the resource's identifier, or
// an empty one when the resource has no recognizable identifier.
func idBodyJSON(info idFieldInfo) string {
	switch info.primitive {
	case ir.TypeInt, ir.TypeFloat:
		return identifierObject(info, "1")
	case ir.TypeBool:
		return identifierObject(info, "true")
	default: // TypeString, TypeDynamic
		return identifierObject(info, `"example-id"`)
	}
}

// identifierObject returns the JSON object that has the given JSON value as
// the resource's identifier.
func identifierObject(info idFieldInfo, value string) string {
	if !info.found {
		return `{}`
	}
	object := fmt.Sprintf("{%q:%s}", info.wire, value)
	if info.wirePath != "" {
		object = fmt.Sprintf("{%q:%s}", info.wirePath, object)
	}
	return object
}

// createdBodyJSON returns the response to a create request: what the API has
// to return for Terraform to address the new object. Without withID, it does
// not have the identifier.
func createdBodyJSON(r ir.ResourceIR, plan resourceWiringPlan, info idFieldInfo, withID bool) string {
	object := map[string]any{}
	set := func(parent, name string, value any) {
		if parent == "" {
			object[name] = value
			return
		}
		nested, ok := object[parent].(map[string]any)
		if !ok {
			nested = map[string]any{}
			object[parent] = nested
		}
		nested[name] = value
	}
	needed := resourceAddressFields(r)
	for _, attr := range r.Schema.Attributes {
		field := naming.GoFieldName(attr.Name)
		switch {
		case field == info.field && withID:
		case field == info.field || !needed[field] || attr.Required || setsField(plan.create, field):
			continue
		}
		wire := attr.WireName
		if wire == "" {
			wire = attr.Name
		}
		set(attr.WirePath, wire, exampleJSONValue(attr.Schema.Type))
	}
	out, err := json.Marshal(object)
	if err != nil {
		return "{}"
	}
	return string(out)
}

// exampleJSONValue returns the JSON value that matches exampleValueExpr.
func exampleJSONValue(primitive ir.PrimitiveType) any {
	switch primitive {
	case ir.TypeInt, ir.TypeFloat:
		return 1
	case ir.TypeBool:
		return true
	default:
		return "example-id"
	}
}

// readBodyJSON returns the response to a read request: object, in the list
// and envelope that the operation returns it in. An empty object stands for an
// empty list.
func readBodyJSON(op crudOperationPlan, object string) string {
	if op.responseIsCollection {
		object = "[" + object + "]"
	}
	if op.nestedCollectionPath != "" {
		segments := strings.Split(op.nestedCollectionPath, ".")
		for i := len(segments) - 1; i >= 0; i-- {
			name := segments[i]
			if name == "*" {
				name = "items"
			}
			object = fmt.Sprintf("{%q:%s}", name, object)
		}
	}
	if op.responseEnvelope != "" {
		object = fmt.Sprintf("{%q:%s}", op.responseEnvelope, object)
	}
	return object
}

// exampleValueExpr returns the framework value that matches idBodyJSON.
func exampleValueExpr(primitive ir.PrimitiveType) ast.Expr {
	switch primitive {
	case ir.TypeInt:
		return astgen.Call(astgen.QualExpr("types", "Int64Value"), astgen.IntLit(1))
	case ir.TypeFloat:
		return astgen.Call(astgen.QualExpr("types", "Float64Value"), astgen.IntLit(1))
	case ir.TypeBool:
		return astgen.Call(astgen.QualExpr("types", "BoolValue"), astgen.BoolLit(true))
	default:
		return astgen.Call(astgen.QualExpr("types", "StringValue"), astgen.Lit("example-id"))
	}
}

// addCoverageModels gives the models that a case passes to its helper what the
// operation needs to be sent, and leaves what the API decides unknown, as in a
// plan.
func addCoverageModels(c *coverageCase, r ir.ResourceIR, plan resourceWiringPlan, modelName string) {
	if c.emptyModel {
		plan.create.subs, plan.updateOp.subs = nil, nil
	}
	info := resourceIDFieldInfo(r)
	values := map[string]ast.Expr{}
	model := func(fields map[string]ast.Expr) ast.Expr {
		return astgen.UnaryPtr(astgen.CompositeLit(astgen.Ident(modelName), fieldValueExprs(fields)...))
	}
	switch c.method {
	case "createRemote":
		addPathValues(values, plan.create)
		addParamValues(values, plan.create)
		addUnknownAddress(values, r)
	case "readRemote":
		if !c.emptyModel {
			addPathValues(values, plan.read)
			addParamValues(values, plan.read)
			if plan.read.responseIsCollection {
				values[info.field] = exampleValueExpr(info.primitive)
			}
		}
	case "updateRemote":
		addParamValues(values, plan.updateOp)
		addUnknownAddress(values, r)
		state := map[string]ast.Expr{}
		addPathValues(state, plan.updateOp)
		c.modelArgs = []ast.Expr{model(state)}
	case "deleteRemote":
		if !c.emptyModel {
			addPathValues(values, plan.delete)
			addParamValues(values, plan.delete)
		}
	}
	if c.method == "createRemote" || c.method == "updateRemote" {
		if plan.etagBodyField != "" && values[plan.etagBodyField] == nil {
			values[plan.etagBodyField] = unknownValueExpr(ir.TypeString)
		}
		if plan.writeOnly {
			c.modelArgs = append(c.modelArgs, model(nil))
		}
	}
	checkResourceExchange(c, r, plan, values)
	c.fields = fieldValueExprs(values)
}

// fieldValueExprs returns the values as elements of a struct literal.
func fieldValueExprs(values map[string]ast.Expr) []ast.Expr {
	elems := make([]ast.Expr, 0, len(values))
	for _, name := range slices.Sorted(maps.Keys(values)) {
		elems = append(elems, astgen.KeyValue(name, values[name]))
	}
	return elems
}

// addPathValues sets the fields that fill the path of op's request.
func addPathValues(values map[string]ast.Expr, op crudOperationPlan) {
	for _, sub := range op.subs {
		if sub.field != "" {
			values[sub.field] = exampleValueExpr(sub.primitive)
		}
	}
}

// addParamValues sets the fields that supply op's required parameters.
func addParamValues(values map[string]ast.Expr, op crudOperationPlan) {
	for _, p := range slices.Concat(op.queryParams, op.headerParams, op.cookieParams) {
		switch {
		case p.required && p.collection:
			values[p.field] = astgen.Call(astgen.QualExpr("types", "ListValueMust"), primitiveAttrType(p.primitive), astgen.Nil())
		case p.required:
			values[p.field] = exampleValueExpr(p.primitive)
		}
	}
}

// addUnknownAddress sets the fields that identify or address the object, and
// that the API assigns, to unknown.
func addUnknownAddress(values map[string]ast.Expr, r ir.ResourceIR) {
	identity := resourceIdentityFields(r)
	for _, attr := range r.Schema.Attributes {
		field := naming.GoFieldName(attr.Name)
		if value := unknownValueExpr(attr.Schema.Type); identity[field] && !attr.Required && value != nil && values[field] == nil {
			values[field] = value
		}
	}
}

// unknownValueExpr returns the unknown framework value of the type, or nil
// when it has none that can be built without more information.
func unknownValueExpr(primitive ir.PrimitiveType) ast.Expr {
	switch primitive {
	case ir.TypeString:
		return astgen.Call(astgen.QualExpr("types", "StringUnknown"))
	case ir.TypeInt:
		return astgen.Call(astgen.QualExpr("types", "Int64Unknown"))
	case ir.TypeFloat:
		return astgen.Call(astgen.QualExpr("types", "Float64Unknown"))
	case ir.TypeBool:
		return astgen.Call(astgen.QualExpr("types", "BoolUnknown"))
	}
	return nil
}

// hasPathValue reports whether a request's path contains a value of the
// model.
func hasPathValue(op crudOperationPlan) bool {
	return slices.ContainsFunc(op.subs, func(sub pathSubstitution) bool { return sub.field != "" })
}

// setsField reports whether the operation's request needs a value for the
// model field, so that it is set before the request.
func setsField(op crudOperationPlan, field string) bool {
	if slices.ContainsFunc(op.subs, func(sub pathSubstitution) bool { return sub.field == field }) {
		return true
	}
	return slices.ContainsFunc(slices.Concat(op.queryParams, op.headerParams, op.cookieParams),
		func(p paramSubstitution) bool { return p.required && p.field == field })
}

// isComputedField reports whether the API can decide the value of a model
// field. Any other value is the configured one, whatever a response says.
func isComputedField(r ir.ResourceIR, field string) bool {
	return slices.ContainsFunc(r.Schema.Attributes, func(a ir.AttributeIR) bool {
		return a.Computed && naming.GoFieldName(a.Name) == field
	})
}

// mapErrBody returns a JSON response body whose identifier value has the wrong
// JSON type for the field, so that the response cannot be mapped to state. It
// returns ok=false when no such body can be built (no scalar identifier).
func mapErrBody(info idFieldInfo) (string, bool) {
	if !comparableIdentifier(info) {
		return "", false
	}
	if info.primitive == ir.TypeString {
		return identifierObject(info, "12345"), true
	}
	return identifierObject(info, `"not-valid"`), true // int/float/bool
}

// DataSourceCoverageTestFile returns internal/provider/data_source_<name>_remote_test.go
// for a single wired data source, or nil if the data source is not coverage-eligible
// (unwired). Both single-object and list data sources are supported.
func DataSourceCoverageTestFile(ds ir.DataSourceIR, clientImport string) File {
	relPath := constructGoPath(kindDataSourceFile, ds.Name, remoteTestSuffix)
	file, err := renderEntitySafely(func() (*ast.File, error) { return generateDataSourceCoverageTestFile(ds, clientImport) })
	if err != nil {
		return ErrorFile(relPath, err)
	}
	return GoCodeAST(relPath, file)
}

// DataSourceCoverageTestFiles returns the coverage test files for every
// coverage-eligible (wired) data source, in the order supplied.
func DataSourceCoverageTestFiles(dataSources []ir.DataSourceIR, clientImport string) []File {
	files := make([]File, 0, len(dataSources))
	for _, ds := range dataSources {
		if !planDataSourceWiring(ds).wired {
			continue
		}
		files = append(files, DataSourceCoverageTestFile(ds, clientImport))
	}
	return files
}

// generateDataSourceCoverageTestFile builds the *ast.File for a single data
// source's coverage tests. It returns an error when the data source is not
// coverage-eligible (unwired); DataSourceCoverageTestFiles filters those out so
// the public emitter is never invoked on them in normal flows, and a direct
// call fails loudly rather than emitting a stub.
func generateDataSourceCoverageTestFile(ds ir.DataSourceIR, _ string) (*ast.File, error) {
	plan := planDataSourceWiring(ds)
	if !plan.wired {
		return nil, fmt.Errorf("data source %q is not wired to a remote API endpoint", ds.Name)
	}

	f := astgen.NewFile("provider")
	f.AddImport("context", "")
	f.AddImport("testing", "")
	f.AddImport("github.com/hashicorp/terraform-plugin-framework/datasource", "")

	structName := dataSourceStructName(ds)
	modelName := dataSourceAPIModelName(ds)

	cases := buildDataSourceCoverageCases(ds, plan)
	if plan.list {
		checkListDataSource(cases, ds, plan)
	} else {
		checkExchange(cases, plan.read, nil, ds.Schema.Attributes)
	}
	addCoverageTests(f, structName, cases, func(c coverageCase) *ast.FuncDecl {
		return coverageTestDecl(structName, modelName, "datasource", c)
	})

	return f.AST(), nil
}

// buildDataSourceCoverageCases assembles the happy + unhappy taxonomy for a
// wired data source. A single-object data source exercises readRemote (404 is
// an error, not a removal); a list data source exercises readListRemote
// (non-2xx responses surface as Could not read list response errors carrying
// the API error body; empty or non-array 2xx bodies surface as decode errors).
// The taxonomy maps 1:1 to the reachable AddError branches in the generated helper.
func buildDataSourceCoverageCases(ds ir.DataSourceIR, plan dataSourceWiringPlan) []coverageCase {
	summary := fmt.Sprintf("Error reading %s", dataSourceTypeName(ds))
	if plan.list {
		// A list data source decodes each page into a bare []any when the
		// response is a top-level array, or into a map[string]any and then
		// extracts the <envelope> array when the response is enveloped. The
		// happy-path body must match: a bare array, or an object wrapping the
		// array under the envelope key.
		happyBody := `[]`
		if plan.read.responseEnvelope != "" {
			happyBody = fmt.Sprintf(`{%q:[]}`, plan.read.responseEnvelope)
		}
		// These styles look for the next page in the body, before it is decoded
		// for the data source.
		invalidError := "Could not decode list page"
		if p := ds.Pagination; p != nil && (p.Style == ir.PaginationStyleOffset || p.Style == ir.PaginationStyleCursor) {
			invalidError = "Could not read list response"
		}
		return []coverageCase{
			{suffix: "Read_Happy", method: "readListRemote", resp: "ReadResponse",
				intent:  "happy path returns the success status with a JSON array body and no errors",
				client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan.read.crudOperationPlan)), astgen.Lit(happyBody)),
				asserts: []ast.Stmt{requireNoErrorsStmt()},
			},
			{suffix: "Read_NilClient", method: "readListRemote", resp: "ReadResponse",
				intent:  "nil client surfaces the Client Not Configured diagnostic",
				client:  nil,
				asserts: []ast.Stmt{hasErrorContainingStmt("Client Not Configured")},
			},
			{suffix: "Read_APIError", method: "readListRemote", resp: "ReadResponse",
				intent:  "non-success status surfaces Could not read list response carrying the API error status and body",
				client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(coverageErrorStatus(plan.read.crudOperationPlan)), astgen.Lit(`{"message":"boom"}`)),
				asserts: []ast.Stmt{hasErrorContainingStmt("Could not read list response"), hasErrorContainingStmt(`{"message":"boom"}`)},
			},
			{suffix: "Read_BuildError", method: "readListRemote", resp: "ReadResponse",
				intent:  "malformed base URL surfaces Could not read list response",
				client:  astgen.Call(astgen.Ident("newMalformedBaseURLClient"), astgen.Ident("t")),
				asserts: []ast.Stmt{hasErrorContainingStmt("Could not read list response")},
			},
			{suffix: "Read_SendError", method: "readListRemote", resp: "ReadResponse",
				intent:  "transport error surfaces Could not read list response",
				client:  astgen.Call(astgen.Ident("newTransportErrorClient"), astgen.Ident("t")),
				asserts: []ast.Stmt{hasErrorContainingStmt("Could not read list response")},
			},
			{suffix: "Read_InvalidJSON", method: "readListRemote", resp: "ReadResponse",
				intent:  "success status with a malformed body surfaces " + invalidError,
				client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan.read.crudOperationPlan)), astgen.Lit(`{{`)),
				asserts: []ast.Stmt{hasErrorContainingStmt(invalidError)},
			},
		}
	}

	happyBody, invalidBody := coverageBodies(ds.Schema)
	return []coverageCase{
		{suffix: "Read_Happy", method: "readRemote", resp: "ReadResponse",
			intent:  "happy path returns the success status with no errors",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan.read.crudOperationPlan)), astgen.Lit(happyBody)),
			asserts: []ast.Stmt{requireNoErrorsStmt()},
		},
		{suffix: "Read_NilClient", method: "readRemote", resp: "ReadResponse",
			intent:  "nil client surfaces the Client Not Configured diagnostic",
			client:  nil,
			asserts: []ast.Stmt{hasErrorContainingStmt("Client Not Configured")},
		},
		{suffix: "Read_BuildError", method: "readRemote", resp: "ReadResponse",
			intent:  "malformed base URL surfaces Could not build request",
			client:  astgen.Call(astgen.Ident("newMalformedBaseURLClient"), astgen.Ident("t")),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not build request")},
		},
		{suffix: "Read_SendError", method: "readRemote", resp: "ReadResponse",
			intent:  "transport error surfaces Could not send request",
			client:  astgen.Call(astgen.Ident("newTransportErrorClient"), astgen.Ident("t")),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not send request")},
		},
		{suffix: "Read_NotFound", method: "readRemote", resp: "ReadResponse",
			intent:  "404 surfaces the requested-resource-not-found error",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(404), astgen.Lit(``)),
			asserts: []ast.Stmt{hasErrorContainingStmt("The requested resource was not found.")},
		},
		{suffix: "Read_APIError", method: "readRemote", resp: "ReadResponse",
			intent:  "non-success status surfaces the API error summary",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(coverageErrorStatus(plan.read.crudOperationPlan)), astgen.Lit(`{"message":"boom"}`)),
			asserts: []ast.Stmt{hasErrorContainingStmt(summary)},
		},
		{suffix: "Read_APIErrorReadBody", method: "readRemote", resp: "ReadResponse",
			intent:  "non-success status whose error body cannot be read surfaces Could not read error response",
			client:  astgen.Call(astgen.Ident("newMockClientReadErrorBody"), astgen.Ident("t"), astgen.IntLit(coverageErrorStatus(plan.read.crudOperationPlan))),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not read error response")},
		},
		{suffix: "Read_InvalidJSON", method: "readRemote", resp: "ReadResponse",
			intent:  "success status with a malformed body surfaces Could not decode response body",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan.read.crudOperationPlan)), astgen.Lit(invalidBody)),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not decode response body")},
		},
	}
}

// coverageBodies returns a response body that can be read into outputs and one
// that cannot be decoded.
func coverageBodies(outputs ir.ObjectSchemaIR) (happy, invalid string) {
	for _, attr := range outputs.Attributes {
		if !attr.WholeBody || !attr.Computed {
			continue
		}
		switch attr.Schema.Type {
		case ir.TypeString:
			// Any text is valid, but there has to be one.
			return `"value"`, ""
		case ir.TypeInt, ir.TypeFloat, ir.TypeDynamic:
			return "1", "{{"
		case ir.TypeBool:
			return "true", "{{"
		}
		if c := attr.Schema.Collection; c != nil && c.Kind != ir.Map {
			return "[]", "{{"
		}
	}
	return "{}", "{{"
}

// ActionCoverageTestFile returns internal/provider/action_<name>_remote_test.go
// for a single wired action, or nil if the action is not coverage-eligible
// (unwired). Actions carry no result surface, so invokeRemote has no decode or
// state-setting branches; the taxonomy covers the request issue and the
// non-success error surfacing.
func ActionCoverageTestFile(a ir.ActionIR, clientImport string) File {
	relPath := constructGoPath(kindActionFile, a.Name, remoteTestSuffix)
	file, err := renderEntitySafely(func() (*ast.File, error) { return generateActionCoverageTestFile(a, clientImport) })
	if err != nil {
		return ErrorFile(relPath, err)
	}
	return GoCodeAST(relPath, file)
}

// ActionCoverageTestFiles returns the coverage test files for every
// coverage-eligible (wired) action, in the order supplied.
func ActionCoverageTestFiles(actions []ir.ActionIR, clientImport string) []File {
	files := make([]File, 0, len(actions))
	for _, a := range actions {
		if !planActionWiring(a).wired {
			continue
		}
		files = append(files, ActionCoverageTestFile(a, clientImport))
	}
	return files
}

// generateActionCoverageTestFile builds the *ast.File for a single action's
// coverage tests. It returns an error when the action is not coverage-eligible
// (no resolvable invoke mapping); ActionCoverageTestFiles filters those out so
// the public emitter is never invoked on them in normal flows, and a direct
// call fails loudly rather than emitting a stub.
func generateActionCoverageTestFile(a ir.ActionIR, _ string) (*ast.File, error) {
	wiring := planActionWiring(a)
	if !wiring.wired || wiring.invoke == nil {
		return nil, fmt.Errorf("action %q is not wired to a remote API endpoint", a.Name)
	}

	f := astgen.NewFile("provider")
	f.AddImport("context", "")
	f.AddImport("testing", "")
	f.AddImport("github.com/hashicorp/terraform-plugin-framework/action", "")

	structName := actionStructName(a)
	modelName := actionModelName(a)

	cases := buildActionCoverageCases(a, wiring.invoke.crudOperationPlan)
	checkExchange(cases, *wiring.invoke, a.ConfigSchema.Attributes, nil)
	addCoverageTests(f, structName, cases, func(c coverageCase) *ast.FuncDecl {
		return coverageTestDecl(structName, modelName, "action", c)
	})

	return f.AST(), nil
}

// buildActionCoverageCases assembles the happy + unhappy taxonomy for a wired
// action's invokeRemote helper. An action has no response decode and no state
// to set, so the taxonomy covers only the request-issue and non-success error
// branches: nil client, malformed base URL, transport error, non-success
// status with a readable API error, and non-success status with a malformed
// error body. The taxonomy maps 1:1 to the reachable AddError branches in
// invokeRemote.
func buildActionCoverageCases(a ir.ActionIR, plan crudOperationPlan) []coverageCase {
	summary := fmt.Sprintf("Error invoking %s", actionTypeName(a))
	return []coverageCase{
		{suffix: "Invoke_Happy", method: "invokeRemote", resp: "InvokeResponse",
			intent:  "happy path returns the success status with no errors; the response body is not decoded",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan)), astgen.Lit(`{}`)),
			asserts: []ast.Stmt{requireNoErrorsStmt()},
		},
		{suffix: "Invoke_NilClient", method: "invokeRemote", resp: "InvokeResponse",
			intent:  "nil client surfaces the Client Not Configured diagnostic",
			client:  nil,
			asserts: []ast.Stmt{hasErrorContainingStmt("Client Not Configured")},
		},
		{suffix: "Invoke_BuildError", method: "invokeRemote", resp: "InvokeResponse",
			intent:  "malformed base URL surfaces Could not build request",
			client:  astgen.Call(astgen.Ident("newMalformedBaseURLClient"), astgen.Ident("t")),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not build request")},
		},
		{suffix: "Invoke_SendError", method: "invokeRemote", resp: "InvokeResponse",
			intent:  "transport error surfaces Could not send request",
			client:  astgen.Call(astgen.Ident("newTransportErrorClient"), astgen.Ident("t")),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not send request")},
		},
		{suffix: "Invoke_APIError", method: "invokeRemote", resp: "InvokeResponse",
			intent:  "non-success status surfaces the API error summary",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(coverageErrorStatus(plan)), astgen.Lit(`{"message":"boom"}`)),
			asserts: []ast.Stmt{hasErrorContainingStmt(summary)},
		},
		{suffix: "Invoke_APIErrorReadBody", method: "invokeRemote", resp: "InvokeResponse",
			intent:  "non-success status whose error body cannot be read surfaces Could not read error response",
			client:  astgen.Call(astgen.Ident("newMockClientReadErrorBody"), astgen.Ident("t"), astgen.IntLit(coverageErrorStatus(plan))),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not read error response")},
		},
	}
}

// EphemeralCoverageTestFile returns internal/provider/ephemeral_<name>_remote_test.go
// for a single wired ephemeral resource, or nil if the ephemeral is not
// coverage-eligible (unwired). Only the Open exchange is extracted; Renew/Close
// read ephemeral private state (req.Private), a framework surface the helper
// cannot reconstruct, so they stay framework-side and are not exercised here.
func EphemeralCoverageTestFile(er ir.EphemeralResourceIR, clientImport string) File {
	relPath := constructGoPath(kindEphemeralFile, er.Name, remoteTestSuffix)
	file, err := renderEntitySafely(func() (*ast.File, error) { return generateEphemeralCoverageTestFile(er, clientImport) })
	if err != nil {
		return ErrorFile(relPath, err)
	}
	return GoCodeAST(relPath, file)
}

// EphemeralCoverageTestFiles returns the coverage test files for every
// coverage-eligible (wired) ephemeral resource, in the order supplied.
func EphemeralCoverageTestFiles(ers []ir.EphemeralResourceIR, clientImport string) []File {
	files := make([]File, 0, len(ers))
	for _, er := range ers {
		if !planEphemeralWiring(er).wired {
			continue
		}
		files = append(files, EphemeralCoverageTestFile(er, clientImport))
	}
	return files
}

// generateEphemeralCoverageTestFile builds the *ast.File for a single ephemeral
// resource's coverage tests. It returns an error when the ephemeral is not
// coverage-eligible (no resolvable open mapping); EphemeralCoverageTestFiles
// filters those out so the public emitter is never invoked on them in normal
// flows, and a direct call fails loudly rather than emitting a stub.
func generateEphemeralCoverageTestFile(er ir.EphemeralResourceIR, _ string) (*ast.File, error) {
	wiring := planEphemeralWiring(er)
	if !wiring.wired {
		return nil, fmt.Errorf("ephemeral resource %q is not wired to a remote API endpoint", er.Name)
	}

	f := astgen.NewFile("provider")
	f.AddImport("context", "")
	f.AddImport("testing", "")
	f.AddImport("github.com/hashicorp/terraform-plugin-framework/ephemeral", "")

	structName := ephemeralResourceStructName(er)
	modelName := ephemeralResourceModelName(er)

	cases := buildEphemeralCoverageCases(er, wiring.open.crudOperationPlan)
	checkExchange(cases, wiring.open, er.ConfigSchema.Attributes, ephemeralMergedAttributes(er))
	addCoverageTests(f, structName, cases, func(c coverageCase) *ast.FuncDecl {
		return coverageTestDecl(structName, modelName, "ephemeral", c)
	})

	return f.AST(), nil
}

// buildEphemeralCoverageCases assembles the happy + unhappy taxonomy for a
// wired ephemeral resource's openRemote helper. The taxonomy mirrors the
// single-object data source read: a 404 is not special-cased (an ephemeral
// Open has no state to drop), so it surfaces as a generic API error. The
// taxonomy maps 1:1 to the reachable AddError branches in openRemote.
func buildEphemeralCoverageCases(er ir.EphemeralResourceIR, plan crudOperationPlan) []coverageCase {
	summary := fmt.Sprintf("Error opening ephemeral resource %s", ephemeralResourceTypeName(er))
	happyBody, invalidBody := coverageBodies(er.ResultSchema)
	return []coverageCase{
		{suffix: "Open_Happy", method: "openRemote", resp: "OpenResponse",
			intent:  "happy path returns the success status and decodes the response body with no errors",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan)), astgen.Lit(happyBody)),
			asserts: []ast.Stmt{requireNoErrorsStmt()},
		},
		{suffix: "Open_NilClient", method: "openRemote", resp: "OpenResponse",
			intent:  "nil client surfaces the Client Not Configured diagnostic",
			client:  nil,
			asserts: []ast.Stmt{hasErrorContainingStmt("Client Not Configured")},
		},
		{suffix: "Open_BuildError", method: "openRemote", resp: "OpenResponse",
			intent:  "malformed base URL surfaces Could not build request",
			client:  astgen.Call(astgen.Ident("newMalformedBaseURLClient"), astgen.Ident("t")),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not build request")},
		},
		{suffix: "Open_SendError", method: "openRemote", resp: "OpenResponse",
			intent:  "transport error surfaces Could not send request",
			client:  astgen.Call(astgen.Ident("newTransportErrorClient"), astgen.Ident("t")),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not send request")},
		},
		{suffix: "Open_APIError", method: "openRemote", resp: "OpenResponse",
			intent:  "non-success status surfaces the API error summary",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(coverageErrorStatus(plan)), astgen.Lit(`{"message":"boom"}`)),
			asserts: []ast.Stmt{hasErrorContainingStmt(summary)},
		},
		{suffix: "Open_APIErrorReadBody", method: "openRemote", resp: "OpenResponse",
			intent:  "non-success status whose error body cannot be read surfaces Could not read error response",
			client:  astgen.Call(astgen.Ident("newMockClientReadErrorBody"), astgen.Ident("t"), astgen.IntLit(coverageErrorStatus(plan))),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not read error response")},
		},
		{suffix: "Open_InvalidJSON", method: "openRemote", resp: "OpenResponse",
			intent:  "success status with a malformed body surfaces Could not decode response body",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan)), astgen.Lit(invalidBody)),
			asserts: []ast.Stmt{hasErrorContainingStmt("Could not decode response body")},
		},
	}
}

// ListCoverageTestFile returns internal/provider/list_<name>_remote_test.go for
// a single wired list resource, or nil if the list resource is not
// coverage-eligible (unwired). Only the listRemote helper (HTTP fetch + page
// decode) is exercised; the per-item identity/tftypes/push logic stays in the
// framework List closure (it needs req.NewListResult/req.ResourceIdentitySchema,
// whose types are built from an internal fwschema type generated code cannot
// instantiate) and is covered by acceptance tests.
func ListCoverageTestFile(lr ir.ListResourceIR, clientImport string) File {
	relPath := constructGoPath(kindListFile, lr.Name, remoteTestSuffix)
	file, err := renderEntitySafely(func() (*ast.File, error) { return generateListCoverageTestFile(lr, clientImport) })
	if err != nil {
		return ErrorFile(relPath, err)
	}
	return GoCodeAST(relPath, file)
}

// ListCoverageTestFiles returns the coverage test files for every
// coverage-eligible (wired) list resource, in the order supplied.
func ListCoverageTestFiles(lrs []ir.ListResourceIR, clientImport string) []File {
	files := make([]File, 0, len(lrs))
	for _, lr := range lrs {
		if !planListResourceWiring(lr).wired {
			continue
		}
		files = append(files, ListCoverageTestFile(lr, clientImport))
	}
	return files
}

// generateListCoverageTestFile builds the *ast.File for a single list
// resource's coverage tests. It returns an error when the list resource is not
// coverage-eligible (no resolvable list mapping); ListCoverageTestFiles filters
// those out so the public emitter is never invoked on them in normal flows, and
// a direct call fails loudly rather than emitting a stub.
func generateListCoverageTestFile(lr ir.ListResourceIR, _ string) (*ast.File, error) {
	plan := planListResourceWiring(lr)
	if !plan.wired {
		return nil, fmt.Errorf("list resource %q is not wired to a remote API endpoint", lr.Name)
	}

	f := astgen.NewFile("provider")
	f.AddImport("context", "")
	f.AddImport("testing", "")
	f.AddImport("github.com/hashicorp/terraform-plugin-framework/diag", "")

	structName := listResourceStructName(lr)
	modelName := structName + "Model"

	cases := buildListCoverageCases(plan)
	cases[0].listed, _ = checkListExchange(cases, plan.read, lr.Pagination, map[string]any{})
	addCoverageTests(f, structName, cases, func(c coverageCase) *ast.FuncDecl {
		return listCoverageTestDecl(structName, modelName, plan.hasConfigModel, c)
	})

	return f.AST(), nil
}

// buildListCoverageCases assembles the happy + unhappy taxonomy for a wired
// list resource's listRemote helper. Building and sending the request, and a
// status other than 2xx, fail with a "read list response" error, a malformed
// page with a "decode list page" error.
func buildListCoverageCases(plan listResourceWiringPlan) []coverageCase {
	// A list resource decodes each page into a bare []json.RawMessage when the
	// response is a top-level array, or into a map[string]json.RawMessage and
	// then extracts the <envelope> array when the response is enveloped. The
	// happy-path body must match: a bare array, or an object wrapping the array
	// under the envelope key.
	happyBody := `[]`
	if plan.read.responseEnvelope != "" {
		happyBody = fmt.Sprintf(`{%q:[]}`, plan.read.responseEnvelope)
	}
	return []coverageCase{
		{suffix: "List_Happy", method: "listRemote", resp: "",
			intent:  "happy path returns the success status with a JSON array body and no errors",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan.read.crudOperationPlan)), astgen.Lit(happyBody)),
			asserts: []ast.Stmt{requireNoErrorsDiagsStmt()},
		},
		{suffix: "List_APIError", method: "listRemote", resp: "",
			intent:  "non-success status is a read list response error carrying the API error status and body",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(coverageErrorStatus(plan.read.crudOperationPlan)), astgen.Lit(`{"message":"boom"}`)),
			asserts: []ast.Stmt{hasErrorContainingDiagsStmt("read list response"), hasErrorContainingDiagsStmt(`{"message":"boom"}`)},
		},
		{suffix: "List_BuildError", method: "listRemote", resp: "",
			intent:  "malformed base URL is a read list response error",
			client:  astgen.Call(astgen.Ident("newMalformedBaseURLClient"), astgen.Ident("t")),
			asserts: []ast.Stmt{hasErrorContainingDiagsStmt("read list response")},
		},
		{suffix: "List_SendError", method: "listRemote", resp: "",
			intent:  "transport error is a read list response error",
			client:  astgen.Call(astgen.Ident("newTransportErrorClient"), astgen.Ident("t")),
			asserts: []ast.Stmt{hasErrorContainingDiagsStmt("read list response")},
		},
		{suffix: "List_InvalidJSON", method: "listRemote", resp: "",
			intent:  "success status with a non-array body is a decode list page error",
			client:  astgen.Call(astgen.Ident("newMockClientStatus"), astgen.Ident("t"), astgen.IntLit(happyStatus(plan.read.crudOperationPlan)), astgen.Lit(`{{`)),
			asserts: []ast.Stmt{hasErrorContainingDiagsStmt("decode list page")},
		},
	}
}

// listCoverageTestDecl emits a single TestXxx function for one list resource
// coverage case. listRemote returns items and errors, so the test collects the
// errors as diagnostics for the shared assertions. Without arguments, a list
// resource has no model, and listRemote only takes the context.
func listCoverageTestDecl(structName, modelName string, hasConfigModel bool, c coverageCase) *ast.FuncDecl {
	recvLit := astgen.CompositeLit(astgen.Ident(structName))
	if c.client != nil {
		recvLit = astgen.CompositeLit(astgen.Ident(structName), astgen.KeyValue("client", c.client))
	}

	body := make([]ast.Stmt, 0, 4+len(c.asserts))
	body = append(body,
		astgen.AssignSingle(astgen.Ident("r"), astgen.UnaryPtr(recvLit)),
	)
	callArgs := []ast.Expr{astgen.Call(astgen.QualExpr("context", "Background"))}
	if hasConfigModel {
		body = append(body, astgen.AssignSingle(astgen.Ident("m"), astgen.CompositeLit(astgen.Ident(modelName), c.fields...)))
		callArgs = append(callArgs, astgen.UnaryPtr(astgen.Ident("m")))
	}
	body = append(body, astgen.VarDecl("diags", "diag.Diagnostics", nil))
	eachItem := []ast.Stmt{astgen.If(
		astgen.NotEqual(astgen.Ident("err"), astgen.Nil()),
		astgen.ExprStmt(astgen.Call(
			astgen.Selector(astgen.Ident("diags"), "AddError"),
			astgen.Lit("List error"), astgen.Call(astgen.Selector(astgen.Ident("err"), "Error")),
		)),
	)}
	if c.listed > 0 {
		body = append(body, astgen.AssignSingle(astgen.Ident("items"), astgen.IntLit(0)))
		eachItem = append(eachItem, astgen.Inc(astgen.Ident("items")))
	}
	body = append(body, astgen.RangeStmt(astgen.Ident("_"), astgen.Ident("err"), token.DEFINE,
		astgen.Call(astgen.Selector(astgen.Ident("r"), c.method), callArgs...),
		astgen.Block(eachItem...),
	))
	body = append(body, c.asserts...)
	if c.listed > 0 {
		body = append(body, astgen.If(
			astgen.NotEqual(astgen.Ident("items"), astgen.IntLit(c.listed)),
			astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("t"), "Errorf"),
				astgen.Lit("listed %d objects, want %d"), astgen.Ident("items"), astgen.IntLit(c.listed))),
		))
	}

	return astgen.FuncDeclFull(c.funcName(structName),
		astgen.Params(astgen.Field("t", astgen.StarExpr(astgen.QualExpr("testing", "T")), "")),
		astgen.Results(),
		astgen.Block(body...),
	)
}

// requireNoErrorsDiagsStmt returns requireNoErrors(t, diags). The list coverage
// tests name the returned diagnostics "diags" (listRemote returns them rather
// than writing to a resp).
func requireNoErrorsDiagsStmt() ast.Stmt {
	return astgen.ExprStmt(astgen.Call(astgen.Ident("requireNoErrors"), astgen.Ident("t"), astgen.Ident("diags")))
}

// hasErrorContainingDiagsStmt returns hasErrorContaining(t, diags, substr). The
// list coverage tests name the returned diagnostics "diags".
func hasErrorContainingDiagsStmt(substr string) ast.Stmt {
	return astgen.ExprStmt(astgen.Call(astgen.Ident("hasErrorContaining"), astgen.Ident("t"), astgen.Ident("diags"), astgen.Lit(substr)))
}
