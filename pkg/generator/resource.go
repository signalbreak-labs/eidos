package generator

import (
	"errors"
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strings"
	"time"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/schema"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// ErrUnknownResourceBlockNesting is the sentinel returned (via panic, then
// recovered into an ErrorFile by ResourceFile) when a resource block has a
// NestingMode the generator does not recognize. Resource blocks fail closed —
// like the provider-config equivalent in provider.go, which returns an error
// for an unsupported nesting mode — rather than silently degrading to
// SingleNestedBlock, so an unexpected IR shape is surfaced instead of
// producing a wrong schema.
var ErrUnknownResourceBlockNesting = errors.New("unknown resource block nesting mode")

// ResourceFile returns the generated internal/provider/resource_<name>.go file for
// a single Terraform managed resource built from the supplied ResourceIR.
// clientImport is the import path of the generated internal/client package,
// used by resources whose CRUD mapping is complete enough to wire their
// Create/Read/Update/Delete bodies to the generated API client.
func ResourceFile(r ir.ResourceIR, clientImport string) File {
	path := constructGoPath(kindResourceFile, r.Name, "")
	file, err := renderEntitySafely(func() (*ast.File, error) {
		return generateResourceFile(r, clientImport)
	})
	if err != nil {
		return ErrorFile(path, err)
	}
	return GoCodeAST(path, file)
}

// ResourceFiles returns the generated resource files for every ResourceIR in the
// provider. Files are emitted in the order the resources are supplied.
// clientImport is the import path of the generated internal/client package.
func ResourceFiles(resources []ir.ResourceIR, clientImport string) []File {
	files := make([]File, 0, len(resources))
	for _, r := range resources {
		files = append(files, ResourceFile(r, clientImport))
	}
	return files
}

// generateResourceFile builds the *ast.File for a managed resource file.
func generateResourceFile(r ir.ResourceIR, clientImport string) (*ast.File, error) {
	if err := validateStateUpgrades(r); err != nil {
		return nil, err
	}
	if err := validateImportIDFormat(r); err != nil {
		return nil, err
	}

	f := astgen.NewFile("provider")

	structName := resourceStructName(r)
	modelName := resourceModelName(r)
	wiring := planResourceWiring(r)
	r = resourceWithReplacement(r, wiring)

	f.AddComment("Compile-time interface assertions.")
	f.AddDecl(astgen.VarDeclGen(resourceAssertSpecs(r, wiring, structName)...))

	// Resource struct. Wired resources carry the API client supplied by the
	// provider's Configure method via the framework provider-data mechanism.
	f.AddCommentf("%s is the generated Terraform managed resource implementation.", structName)
	if wiring.wired {
		f.AddDecl(astgen.TypeDecl(structName, astgen.StructType(
			astgen.Field("client", astgen.StarExpr(astgen.QualExpr("client", "Client")), ""),
		)))
	} else {
		f.AddDecl(astgen.TypeDecl(structName, astgen.StructType()))
	}

	// Resource model.
	f.AddCommentf("%s describes the Terraform state and plan shape for %s.", modelName, structName)
	modelFields := make([]*ast.Field, 0, len(r.Schema.Attributes)+len(r.Schema.Blocks))
	for _, attr := range r.Schema.Attributes {
		if schema.SkipAttrForModel(attr) {
			continue
		}
		modelFields = append(modelFields, astgen.Field(
			naming.GoFieldName(attr.Name),
			modelFieldType(attr),
			modelFieldTags(attr),
		))
	}
	// Blocks are always materialized in the model struct because they carry
	// Terraform state; skipAttrForModel is a no-op today but is not applied to
	// blocks because there is no corresponding skipBlockForModel helper yet.
	for _, block := range r.Schema.Blocks {
		modelFields = append(modelFields, astgen.Field(
			naming.GoFieldName(block.Name),
			blockModelFieldType(block),
			fmt.Sprintf("tfsdk:%q", block.Name),
		))
	}
	// A resource with configured timeouts carries a timeouts block in its schema
	// and a matching *<Name>TimeoutsModel model field so the framework round-trips
	// the practitioner's per-operation timeout configuration in seconds.
	if r.HasTimeoutsBlock() {
		modelFields = append(modelFields, astgen.Field(
			"Timeouts",
			astgen.StarExpr(astgen.Ident(resourceTimeoutsModelName(r))),
			`tfsdk:"timeouts"`,
		))
	}
	f.AddDecl(astgen.TypeDecl(modelName, astgen.StructType(modelFields...)))
	if r.HasTimeoutsBlock() {
		f.AddCommentf("%s describes the per-operation timeout configuration (in seconds) for the %s resource.", resourceTimeoutsModelName(r), resourceTypeName(r))
		f.AddDecl(astgen.TypeDecl(resourceTimeoutsModelName(r), timeoutsModelStructType(r)))
	}

	// Metadata method.
	f.AddComment("Metadata returns the resource type name.")
	f.AddDecl(astgen.MethodDecl(
		"Metadata", "r", astgen.StarExpr(astgen.Ident(structName)),
		astgen.Params(
			astgen.Field("_", astgen.QualExpr("context", "Context"), ""),
			astgen.Field("_", astgen.QualExpr("resource", "MetadataRequest"), ""),
			astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("resource", "MetadataResponse")), ""),
		),
		astgen.Results(),
		astgen.Block(astgen.AssignStmt(
			[]ast.Expr{astgen.Selector(astgen.Ident("resp"), "TypeName")},
			[]ast.Expr{astgen.Lit(resourceTypeName(r))},
			token.ASSIGN,
		)),
	))

	// Schema method.
	f.AddComment("Schema returns the Terraform schema for this resource.")
	schemaValues := resourceSchemaValues(r)
	f.AddDecl(astgen.MethodDecl(
		"Schema", "r", astgen.StarExpr(astgen.Ident(structName)),
		astgen.Params(
			astgen.Field("_", astgen.QualExpr("context", "Context"), ""),
			astgen.Field("_", astgen.QualExpr("resource", "SchemaRequest"), ""),
			astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("resource", "SchemaResponse")), ""),
		),
		astgen.Results(),
		astgen.Block(astgen.AssignStmt(
			[]ast.Expr{astgen.Selector(astgen.Ident("resp"), "Schema")},
			[]ast.Expr{astgen.CompositeLit(astgen.QualExpr("schema", "Schema"), schemaValues...)},
			token.ASSIGN,
		)),
	))

	// IdentitySchema method. A managed resource paired with a list resource
	// (shared type name) carries the list resource's identity schema so
	// terraform query can type the identities the list streams. Without this
	// method terraform query fails with "Identity schema not found for resource
	// type". Only emitted when the resource has identity attributes, so the
	// common case (no paired list resource) is unaffected.
	if resourceHasIdentity(r) {
		f.AddComment("IdentitySchema returns the resource identity schema shared with the paired list resource.")
		f.AddDecl(astgen.MethodDecl(
			"IdentitySchema", "r", astgen.StarExpr(astgen.Ident(structName)),
			astgen.Params(
				astgen.Field("_", astgen.QualExpr("context", "Context"), ""),
				astgen.Field("_", astgen.QualExpr("resource", "IdentitySchemaRequest"), ""),
				astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("resource", "IdentitySchemaResponse")), ""),
			),
			astgen.Results(),
			astgen.Block(astgen.AssignStmt(
				[]ast.Expr{astgen.Selector(astgen.Ident("resp"), "IdentitySchema")},
				[]ast.Expr{astgen.CompositeLit(astgen.QualExpr("identityschema", "Schema"), resourceIdentitySchemaValues(r)...)},
				token.ASSIGN,
			)),
		))
	}

	// Create method. Wired resources call the create endpoint and store the API
	// response as state; resources without a complete CRUD mapping keep the
	// honest scaffold body.
	f.AddComment("Create provisions the remote resource and stores the resulting state.")
	createBody := scaffoldBody("Create")
	if wiring.wired {
		createBody = wiredCreateBody(r, wiring, modelName)
	}
	f.AddDecl(astgen.MethodDecl(
		"Create", "r", astgen.StarExpr(astgen.Ident(structName)),
		astgen.Params(
			astgen.Field("ctx", astgen.QualExpr("context", "Context"), ""),
			astgen.Field("req", astgen.QualExpr("resource", "CreateRequest"), ""),
			astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("resource", "CreateResponse")), ""),
		),
		astgen.Results(),
		astgen.Block(createBody...),
	))
	if wiring.wired {
		f.AddComment("createRemote sends the create request and fills the unknown values of plan from the response. It returns true when the API accepted the request, also when there are errors: the object exists then, and plan is its state.")
		f.AddDecl(wiredCreateHelperDecl(r, wiring, modelName, structName))
	}

	// Read method.
	f.AddComment("Read refreshes the Terraform state with the latest remote values.")
	readBody := scaffoldBody("Read")
	if wiring.wired {
		readBody = wiredReadBody(r, wiring, modelName)
	}
	f.AddDecl(astgen.MethodDecl(
		"Read", "r", astgen.StarExpr(astgen.Ident(structName)),
		astgen.Params(
			astgen.Field("ctx", astgen.QualExpr("context", "Context"), ""),
			astgen.Field("req", astgen.QualExpr("resource", "ReadRequest"), ""),
			astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("resource", "ReadResponse")), ""),
		),
		astgen.Results(),
		astgen.Block(readBody...),
	))
	if wiring.wired {
		f.AddComment("readRemote sends the read request and updates state from the response. It returns removed=true when the object does not exist anymore.")
		f.AddDecl(wiredReadHelperDecl(r, wiring, modelName, structName))
	}

	// Update method. When the API exposes no update operation, the method of an
	// otherwise wired resource only takes over changed timeouts.
	f.AddComment("Update modifies the remote resource to match the desired plan.")
	updateBody := scaffoldBody("Update")
	switch {
	case wiring.wired && wiring.update:
		updateBody = wiredUpdateBody(r, wiring, modelName)
	case wiring.wired:
		updateBody = localUpdateBody(r, modelName)
	}
	f.AddDecl(astgen.MethodDecl(
		"Update", "r", astgen.StarExpr(astgen.Ident(structName)),
		astgen.Params(
			astgen.Field("ctx", astgen.QualExpr("context", "Context"), ""),
			astgen.Field("req", astgen.QualExpr("resource", "UpdateRequest"), ""),
			astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("resource", "UpdateResponse")), ""),
		),
		astgen.Results(),
		astgen.Block(updateBody...),
	))
	if wiring.wired && wiring.update {
		f.AddComment("updateRemote sends the update request for the object in state, and fills the unknown values of plan from the response and state. It returns true when the API accepted the request, also when there are errors: plan is the new state then.")
		f.AddDecl(wiredUpdateHelperDecl(r, wiring, modelName, structName))
	}

	// Delete method. Wired resources call the delete endpoint, treating an HTTP
	// 404 as already deleted; resources without a complete CRUD mapping keep
	// the honest scaffold body.
	f.AddComment("Delete destroys the remote resource.")
	deleteBody := scaffoldBody("Delete")
	if wiring.wired {
		deleteBody = wiredDeleteBody(r, wiring, modelName)
	}
	f.AddDecl(astgen.MethodDecl(
		"Delete", "r", astgen.StarExpr(astgen.Ident(structName)),
		astgen.Params(
			astgen.Field("ctx", astgen.QualExpr("context", "Context"), ""),
			astgen.Field("req", astgen.QualExpr("resource", "DeleteRequest"), ""),
			astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("resource", "DeleteResponse")), ""),
		),
		astgen.Results(),
		astgen.Block(deleteBody...),
	))
	if wiring.wired {
		f.AddComment("deleteRemote sends the delete request. An object that does not exist anymore counts as deleted.")
		f.AddDecl(wiredDeleteHelperDecl(r, wiring, modelName, structName))
	}

	// Configure method. Wired resources implement ResourceWithConfigure to
	// receive the API client constructed by the provider's Configure method.
	if wiring.wired {
		f.AddComment("Configure stores the API client supplied by the provider.")
		f.AddDecl(resourceConfigureDecl(structName))
	}

	// ImportState method. A scaffolded (unwired) resource's Read always fails
	// with the honest scaffold diagnostic, so an emitted import could never
	// succeed — the mandatory post-import refresh errors. Suppress the import
	// (and its docs section) so the resource stays honest.
	if ResourceImportable(r) {
		f.AddComment("ImportState imports an existing remote resource into Terraform state.")
		f.AddDecl(astgen.MethodDecl(
			"ImportState", "r", astgen.StarExpr(astgen.Ident(structName)),
			astgen.Params(
				astgen.Field("ctx", astgen.QualExpr("context", "Context"), ""),
				astgen.Field("req", astgen.QualExpr("resource", "ImportStateRequest"), ""),
				astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("resource", "ImportStateResponse")), ""),
			),
			astgen.Results(),
			astgen.Block(importStateBody(r)...),
		))
	}

	// State upgrade method and versioned model structs.
	if hasStateUpgrades(r) {
		generatePriorModelStructs(f, r)
		f.AddComment("UpgradeState returns the state upgraders for this resource.")
		if decl := upgradeStateMethod(r); decl != nil {
			f.AddDecl(decl)
		}
	}

	// Register imports used by the generated file.
	if err := registerResourceImports(f, r, wiring, clientImport, schemaValues); err != nil {
		return nil, err
	}

	return f.AST(), nil
}

// resourceAssertSpecs returns the compile-time interface assertions for a
// resource: the base resource.Resource interface plus optional assertions for
// import support, state upgrades, and — for wired resources — Configure.
func resourceAssertSpecs(r ir.ResourceIR, wiring resourceWiringPlan, structName string) []*ast.ValueSpec {
	specFor := func(iface string) *ast.ValueSpec {
		return astgen.VarSpec(
			"_",
			astgen.QualExpr("resource", iface),
			astgen.Call(
				astgen.Parens(astgen.StarExpr(astgen.Ident(structName))),
				astgen.Nil(),
			),
		)
	}
	specs := []*ast.ValueSpec{specFor("Resource")}
	if resourceHasIdentity(r) {
		specs = append(specs, specFor("ResourceWithIdentity"))
	}
	if ResourceImportable(r) {
		specs = append(specs, specFor("ResourceWithImportState"))
	}
	if hasStateUpgrades(r) {
		specs = append(specs, specFor("ResourceWithUpgradeState"))
	}
	if wiring.wired {
		specs = append(specs, specFor("ResourceWithConfigure"))
	}
	return specs
}

// registerResourceImports registers every import the generated resource file
// needs, including the generated client and JSON/HTTP packages used by wired
// CRUD bodies. It returns an error when the resource's import ID format is
// invalid.
func registerResourceImports(f *astgen.File, r ir.ResourceIR, wiring resourceWiringPlan, clientImport string, schemaValues []ast.Expr) error {
	f.AddImport("context", "")
	f.AddImport("github.com/hashicorp/terraform-plugin-framework/resource", "resource")
	f.AddImport("github.com/hashicorp/terraform-plugin-framework/resource/schema", "schema")
	if resourceHasIdentity(r) {
		f.AddImport("github.com/hashicorp/terraform-plugin-framework/resource/identityschema", "identityschema")
	}
	// Wired CRUD bodies populate resp.Identity via path.Root after Create/Read/
	// Update so the framework does not reject the response with "Missing Resource
	// Identity After Create/Read". Only needed when the resource has identity and
	// is wired (a non-wired resource keeps its scaffold body and never sets it).
	if resourceHasIdentity(r) && wiring.wired {
		f.AddImport("github.com/hashicorp/terraform-plugin-framework/path", "path")
	}
	// The model struct references types.* for every attribute and block field.
	// Auto-inferred resources with an empty schema (no attributes or blocks)
	// produce an empty model and must not import types, or the import is unused
	// and the generated provider does not compile. A resource with configured
	// timeouts is the exception: its schema may be empty, but the synthesized
	// <Name>TimeoutsModel struct still references types.Int64.
	if len(r.Schema.Attributes) > 0 || len(r.Schema.Blocks) > 0 || resourceHasTimeouts(r) {
		f.AddImport("github.com/hashicorp/terraform-plugin-framework/types", "types")
	}
	if wiring.wired {
		registerWiredResourceImports(f, wiring, clientImport)
	}
	for _, imp := range schema.UsedSchemaImports(schemaValues) {
		f.AddImport(imp[0], imp[1])
	}
	// Plan modifiers are typed per attribute kind (stringplanmodifier, ...),
	// plus the shared planmodifier interface package that names the slice
	// type. Derived from the rendered schema so an attribute the renderer
	// drops (e.g. a nested dynamic inside a collection) registers no import.
	for _, imp := range schema.UsedPlanModifierImports(schemaValues) {
		f.AddImport(imp[0], imp[1])
	}
	if ResourceImportable(r) {
		f.AddImport("github.com/hashicorp/terraform-plugin-framework/path", "path")
		if _, err := parseImportIDFormat(r.ImportIDFormat, r.IDAttribute); err != nil {
			return fmt.Errorf("resource %q has invalid import ID format: %w", r.Name, err)
		}
		body := astgen.Block(importStateBody(r)...)
		for _, pkg := range []string{"fmt", "slices", "strconv", "strings"} {
			if usesPackage(body, pkg) {
				f.AddImport(pkg, "")
			}
		}
	}
	if hasStateUpgrades(r) && usesPackage(upgradeStateMethod(r), "attr") {
		f.AddImport("github.com/hashicorp/terraform-plugin-framework/attr", "attr")
	}
	// Configured timeouts emit a plain schema block and model struct, so they
	// reference no external package. The time package is only needed when a
	// wired CRUD body actually wires a timeout (its default is rendered as
	// "N * time.Minute" etc. and the practitioner's seconds value is converted
	// with time.Duration); a scaffolded resource keeps its honest scaffold body
	// and never references time.
	if resourceHasTimeouts(r) && resourceTimeoutWiringNeedsTime(r, wiring) {
		f.AddImport("time", "")
	}
	return nil
}

// resourceModelName returns the generated model struct name for a resource.
func resourceModelName(r ir.ResourceIR) string {
	return constructTypeStem(kindResourceFile, r.Name) + "ResourceModel"
}

// ResourceImportable reports whether the resource emits an ImportState method.
// Importable alone is not enough: a scaffolded (unwired) resource's Read always
// fails with the honest scaffold diagnostic, so an emitted import could never
// succeed — the mandatory post-import refresh errors. A scaffolded resource
// therefore stays non-importable in both code and docs.
func ResourceImportable(r ir.ResourceIR) bool {
	return r.Importable && planResourceWiring(r).wired
}

// registerWiredResourceImports adds the imports a wired CRUD body needs to build
// and send HTTP requests through the generated client. encoding/json is always
// imported because every wired Read (and the create/update response decode) uses
// json.NewDecoder to decode the response body. bytes is only imported when a
// wired create/update sends a JSON request body (bytes.NewReader); a form-encoded
// body (url.Values + strings.NewReader, used when the operation carries formData
// parameters) imports net/url instead. A resource with a JSON create and a form
// update imports both bytes and net/url.
func registerWiredResourceImports(f *astgen.File, wiring resourceWiringPlan, clientImport string) {
	f.AddImport(clientImport, "client")
	f.AddImports("fmt", "net/http")
	// bytes wraps the encoded payload as the request body reader for JSON
	// (bytes.NewReader) and XML (bytes.NewReader), and holds the multipart
	// body buffer (bytes.Buffer). A form-encoded body uses strings.NewReader
	// instead (net/url), so bytes is gated on JSON/XML/multipart.
	if wiring.needsJSONBody || wiring.needsXMLBody || wiring.needsMultipartBody {
		f.AddImport("bytes", "")
	}
	if wiring.needsJSONBody {
		f.AddImport("encoding/json", "")
	}
	if wiring.needsFormBody || wiring.needsURL {
		f.AddImport("net/url", "")
	}
	// multipart/form-data bodies are built with mime/multipart.NewWriter.
	if wiring.needsMultipartBody {
		f.AddImport("mime/multipart", "")
	}
	if wiring.needsStrings {
		f.AddImport("strings", "")
	}
	if wiring.needsStrconv {
		f.AddImport("strconv", "")
	}
}

// blockModelFieldType returns the Terraform Plugin Framework model field type for
// a nested block. List and set nested blocks use types.List / types.Set; single
// nested blocks use types.Object. These framework value types are concrete
// aliases (not Go generics), so the returned statement is a bare type reference.
func blockModelFieldType(block ir.BlockIR) ast.Expr {
	switch block.NestingMode {
	case ir.NestingList:
		return astgen.QualExpr("types", "List")
	case ir.NestingSet:
		return astgen.QualExpr("types", "Set")
	default:
		return astgen.QualExpr("types", "Object")
	}
}

// resourceTypeName returns the Terraform resource type name. It prefers
// ResourceIR.TypeName and falls back to a snake_cased ResourceIR.Name so that
// generated type names are always valid Terraform identifiers.
func resourceTypeName(r ir.ResourceIR) string {
	if strings.TrimSpace(r.TypeName) != "" {
		return strings.TrimSpace(r.TypeName)
	}
	return typeNameFallback(r.Name)
}

// resourceIDFieldInfo locates the identifier attribute used to track a resource
// instance in Terraform state. It returns the Terraform attribute name, the
// generated Go model field name, the primitive type, and whether a matching
// attribute was found. If ResourceIR.IDAttribute is empty it falls back to
// "id".
type idFieldInfo struct {
	attr string
	wire string
	// wirePath is the object that has the property on the wire, if any.
	wirePath  string
	field     string
	primitive ir.PrimitiveType
	found     bool
}

func resourceIDFieldInfo(r ir.ResourceIR) idFieldInfo {
	attr := strings.TrimSpace(r.IDAttribute)
	if attr == "" {
		attr = "id"
	}
	for _, a := range r.Schema.Attributes {
		if a.Name != attr {
			continue
		}
		// wire is the request/response JSON key the API uses for the identity,
		// which can differ from the tfsdk attribute name (camelCase policyName
		// vs snake_case policy_name). Generated request bodies are keyed by the
		// wire name, so mocks must inspect the body under this key; the tfsdk
		// name only addresses Terraform state attributes.
		wire := a.WireName
		if wire == "" {
			wire = attr
		}
		return idFieldInfo{
			attr:      attr,
			wire:      wire,
			wirePath:  a.WirePath,
			field:     naming.GoFieldName(attr),
			primitive: a.Schema.Type,
			found:     true,
		}
	}
	return idFieldInfo{}
}

// resourceSchemaValues builds the []ast.Expr key/value elements for
// resource/schema.Schema{...}.
// resourceHasIdentity reports whether the resource carries a resource
// identity schema (the schema shared with its paired list resource). The
// generator only emits the IdentitySchema method and the ResourceWithIdentity
// assertion when this is true, so resources without a paired list resource
// are unaffected.
func resourceHasIdentity(r ir.ResourceIR) bool {
	return r.IdentitySchema != nil && len(r.IdentitySchema.Attributes) > 0
}

// resourceIdentitySchemaValues builds the identityschema.Schema composite
// literal elements for the resource's identity schema. Identity schemas only
// hold primitive (and list-of-primitive) attributes; the identity derivation
// (pkg/api) only ever produces primitive identity attributes from instance
// path parameters or the item "id", so each attribute maps to the matching
// identityschema primitive attribute type. Every identity attribute is
// RequiredForImport: importing a resource by its identity requires the fields
// that uniquely identify it.
func resourceIdentitySchemaValues(r ir.ResourceIR) []ast.Expr {
	attrs := r.IdentitySchema.Attributes
	attrElems := make([]ast.Expr, 0, len(attrs))
	for _, attr := range attrs {
		attrElems = append(attrElems, astgen.KeyValueExpr(
			astgen.Lit(attr.Name),
			resourceIdentityAttributeExpr(attr),
		))
	}
	return []ast.Expr{astgen.KeyValue("Attributes", astgen.CompositeLit(
		astgen.MapType(astgen.Ident("string"), astgen.QualExpr("identityschema", "Attribute")),
		attrElems...,
	))}
}

// resourceIdentityAttributeExpr returns an identityschema attribute composite
// literal for a primitive identity attribute. Non-primitive types fall back to
// StringAttribute; identity derivation only produces primitives, so this is a
// defensive default rather than an expected path. identityschema attributes
// carry a single Description field (no MarkdownDescription variant), populated
// from the item property the identity was derived from when the spec described
// it.
func resourceIdentityAttributeExpr(attr ir.AttributeIR) ast.Expr {
	var attrType ast.Expr
	switch attr.Schema.Type {
	case ir.TypeInt:
		attrType = astgen.QualExpr("identityschema", "Int64Attribute")
	case ir.TypeFloat:
		attrType = astgen.QualExpr("identityschema", "Float64Attribute")
	case ir.TypeBool:
		attrType = astgen.QualExpr("identityschema", "BoolAttribute")
	default:
		attrType = astgen.QualExpr("identityschema", "StringAttribute")
	}
	elems := []ast.Expr{astgen.KeyValue("RequiredForImport", astgen.Ident("true"))}
	if v := litOrOmit(attr.Description); v != nil {
		elems = append(elems, astgen.KeyValue("Description", v))
	}
	return astgen.CompositeLit(attrType, elems...)
}

// resourceWithReplacement returns a copy of r with the plan modifiers that
// decide between updating and replacing the remote object:
//
//   - A resource that the API cannot update (its spec has no update operation,
//     or one that cannot be wired) is replaced by every change. Only its
//     timeouts can change in place, so all its computed values are stable.
//   - Otherwise, an attribute that identifies the object forces replacement
//     when the practitioner sets it: requests with a new value would be about
//     another object. Its value is stable, and so is an identifier that the API
//     assigns.
//   - The version of a write-only value that the update does not accept
//     replaces the object, because an update could not send the new value.
//
// The copy keeps the provider IR that other renderers (docs, generate-config)
// share unchanged.
func resourceWithReplacement(r ir.ResourceIR, wiring resourceWiringPlan) ir.ResourceIR {
	if !wiring.wired {
		return r
	}
	noUpdate := !wiring.update
	if noUpdate {
		r.Schema = objectSchemaWithRequiresReplace(r.Schema)
	} else {
		r.Schema.Attributes = versionsWithRequiresReplace(r.Schema.Attributes, wiring.updateOp, nil)
	}
	identity := resourceIdentityFields(r)
	for i := range r.Schema.Attributes {
		attr := &r.Schema.Attributes[i]
		if attr.WriteOnly {
			continue
		}
		identifies := identity[naming.GoFieldName(attr.Name)]
		if identifies && (attr.Required || attr.Optional) {
			addPlanModifier(attr, ir.PlanModifierTypeRequiresReplace)
		}
		if noUpdate || identifies || attr.ForceNew || hasRequiresReplace(attr.PlanModifiers) {
			keepStableState(attr)
		}
	}
	return r
}

// addPlanModifier adds a plan modifier to attr, unless it has it already, and
// leaves the slice it shares with other copies alone.
func addPlanModifier(attr *ir.AttributeIR, modifier string) {
	if modifier == ir.PlanModifierTypeRequiresReplace && (attr.ForceNew || hasRequiresReplace(attr.PlanModifiers)) {
		return
	}
	if slices.ContainsFunc(attr.PlanModifiers, func(pm ir.PlanModifierIR) bool { return pm.Type == modifier }) {
		return
	}
	attr.PlanModifiers = append(slices.Clip(attr.PlanModifiers), ir.PlanModifierIR{Type: modifier})
}

// keepStableState adds the plan modifier that keeps attr's computed values
// when the object is not replaced.
func keepStableState(attr *ir.AttributeIR) {
	switch {
	case rendersAsNested(*attr) && hasComputed(*attr):
		addPlanModifier(attr, ir.PlanModifierTypeKeepComputed)
	case attr.Computed:
		addPlanModifier(attr, ir.PlanModifierTypeUseStateForUnknown)
	}
}

// rendersAsNested reports whether attr becomes an object or a collection of
// objects.
func rendersAsNested(attr ir.AttributeIR) bool {
	s := attr.Schema
	if schema.IsDynamicAttribute(s) {
		return false
	}
	for s.Collection != nil {
		s = s.Collection.ElementType
	}
	return schema.IsObjectLike(s)
}

// hasComputed reports whether attr or something in it is computed.
func hasComputed(attr ir.AttributeIR) bool {
	s := attr.Schema
	for s.Collection != nil {
		s = s.Collection.ElementType
	}
	return attr.Computed || slices.ContainsFunc(s.Attributes, hasComputed)
}

// versionsWithRequiresReplace returns a copy of attrs in which the version of
// each write-only value that the update operation does not send forces
// replacement. parent is the path of wire names to attrs.
func versionsWithRequiresReplace(attrs []ir.AttributeIR, update crudOperationPlan, parent []string) []ir.AttributeIR {
	out := slices.Clone(attrs)
	for i := range out {
		attr := &out[i]
		if attr.VersionOf != "" {
			j := slices.IndexFunc(attrs, func(a ir.AttributeIR) bool { return a.Name == attr.VersionOf })
			if j >= 0 && !update.sends(attrs[j], parent) {
				addPlanModifier(attr, ir.PlanModifierTypeRequiresReplace)
			}
			continue
		}
		attr.Schema = schemaWithVersionReplacement(attr.Schema, update, attributeWirePath(*attr, parent))
	}
	return out
}

// schemaWithVersionReplacement is versionsWithRequiresReplace for the schema
// at path.
func schemaWithVersionReplacement(s ir.SchemaIR, update crudOperationPlan, path []string) ir.SchemaIR {
	if s.Collection != nil {
		c := *s.Collection
		c.ElementType = schemaWithVersionReplacement(c.ElementType, update, append(slices.Clip(path), "*"))
		s.Collection = &c
	} else if len(s.Attributes) > 0 {
		s.Attributes = versionsWithRequiresReplace(s.Attributes, update, path)
	}
	return s
}

// sends reports whether the operation's request has the value of attr, which
// is in the object at the path parent of wire names.
func (op crudOperationPlan) sends(attr ir.AttributeIR, parent []string) bool {
	if len(parent) == 0 {
		field := naming.GoFieldName(attr.Name)
		isField := func(p paramSubstitution) bool { return p.field == field }
		if slices.ContainsFunc(slices.Concat(op.queryParams, op.headerParams, op.cookieParams, op.formDataParams), isField) {
			return true
		}
	}
	if !op.hasBody || len(op.formDataParams) > 0 {
		return false
	}
	path := attributeWirePath(attr, parent)
	return !slices.ContainsFunc(op.bodyOmit, func(omitted []string) bool {
		return len(omitted) <= len(path) && slices.Equal(omitted, path[:len(omitted)])
	})
}

// objectSchemaWithRequiresReplace deep-copies s, adding a RequiresReplace plan
// modifier to every config-settable attribute and recursing into nested
// attribute schemas and blocks so a change at any depth forces replacement.
func objectSchemaWithRequiresReplace(s ir.ObjectSchemaIR) ir.ObjectSchemaIR {
	if len(s.Attributes) == 0 && len(s.Blocks) == 0 {
		return s
	}
	attrs := make([]ir.AttributeIR, len(s.Attributes))
	for i, attr := range s.Attributes {
		attrs[i] = attrWithRequiresReplace(attr)
	}
	blocks := make([]ir.BlockIR, len(s.Blocks))
	for i, block := range s.Blocks {
		blocks[i] = block
		blocks[i].Schema = objectSchemaWithRequiresReplace(block.Schema)
	}
	s.Attributes = attrs
	s.Blocks = blocks
	return s
}

// attrWithRequiresReplace deep-copies attr, recursing into its nested object
// schema and appending a RequiresReplace plan modifier when the attribute is
// config-settable (Required or Optional) and does not already carry one.
func attrWithRequiresReplace(attr ir.AttributeIR) ir.AttributeIR {
	if len(attr.Schema.Attributes) > 0 || len(attr.Schema.Blocks) > 0 {
		attr.Schema = schemaWithRequiresReplace(attr.Schema)
	}
	if !attr.Required && !attr.Optional {
		return attr
	}
	if attr.ForceNew || hasRequiresReplace(attr.PlanModifiers) {
		return attr
	}
	modifiers := make([]ir.PlanModifierIR, 0, len(attr.PlanModifiers)+1)
	modifiers = append(modifiers, attr.PlanModifiers...)
	modifiers = append(modifiers, ir.PlanModifierIR{Type: ir.PlanModifierTypeRequiresReplace})
	attr.PlanModifiers = modifiers
	return attr
}

// schemaWithRequiresReplace is the SchemaIR counterpart of
// objectSchemaWithRequiresReplace for an attribute's nested schema, which
// stores its attributes and blocks as a plain ObjectSchemaIR.
func schemaWithRequiresReplace(s ir.SchemaIR) ir.SchemaIR {
	nested := objectSchemaWithRequiresReplace(ir.ObjectSchemaIR{Attributes: s.Attributes, Blocks: s.Blocks})
	s.Attributes = nested.Attributes
	s.Blocks = nested.Blocks
	return s
}

func resourceSchemaValues(r ir.ResourceIR) []ast.Expr {
	elems := []ast.Expr{}
	if v := litOrOmit(r.Description); v != nil {
		elems = append(elems, astgen.KeyValue("MarkdownDescription", v))
	}

	// A resource whose source operation is deprecated carries a deprecation
	// message on the schema so practitioners see it in plan output.
	if v := litOrOmit(r.DeprecationMessage); v != nil {
		elems = append(elems, astgen.KeyValue("DeprecationMessage", v))
	}

	if v := resourceSchemaVersion(r); v > 0 {
		elems = append(elems, astgen.KeyValue("Version", astgen.Call(astgen.Ident("int64"), astgen.IntLit(int(v)))))
	}

	attrs := schema.WithSettableRequirements(r.Schema.Attributes)
	blocks := r.Schema.Blocks

	if len(attrs) > 0 || len(blocks) > 0 {
		attrElems := make([]ast.Expr, 0, len(attrs))
		for _, attr := range attrs {
			attrElems = append(attrElems, astgen.KeyValueExpr(
				astgen.Lit(attr.Name),
				resourceAttributeExprWithPath(attr, ""),
			))
		}
		elems = append(elems, astgen.KeyValue("Attributes", astgen.CompositeLit(
			astgen.MapType(astgen.Ident("string"), astgen.QualExpr("schema", "Attribute")),
			attrElems...,
		)))
	}

	if len(blocks) > 0 || r.HasTimeoutsBlock() {
		blockElems := make([]ast.Expr, 0, len(blocks)+1)
		for _, block := range blocks {
			blockElems = append(blockElems, astgen.KeyValueExpr(
				astgen.Lit(block.Name),
				resourceBlockExpr(block, ""),
			))
		}
		// Configured timeouts emit a plain single nested block of Int64 seconds
		// attributes so practitioners can override the generator.yaml defaults
		// per resource with plain numbers.
		if r.HasTimeoutsBlock() {
			blockElems = append(blockElems, astgen.KeyValueExpr(
				astgen.Lit("timeouts"),
				resourceBlockExpr(resourceTimeoutsBlock(r), ""),
			))
		}
		elems = append(elems, astgen.KeyValue("Blocks", astgen.CompositeLit(
			astgen.MapType(astgen.Ident("string"), astgen.QualExpr("schema", "Block")),
			blockElems...,
		)))
	}

	return elems
}

// resourceHasTimeouts reports whether the resource has any configured CRUD
// timeout. When true, the generated resource emits a timeouts schema block, a
// *<Name>TimeoutsModel model field, and per-operation context timeout wiring
// in the wired CRUD methods.
func resourceHasTimeouts(r ir.ResourceIR) bool {
	return r.Timeouts != nil && (r.Timeouts.Create != nil || r.Timeouts.Read != nil || r.Timeouts.Update != nil || r.Timeouts.Delete != nil)
}

// resourceTimeoutsModelName returns the name of the generated timeouts model
// struct for a resource, e.g. "WorkspaceTimeoutsModel".
func resourceTimeoutsModelName(r ir.ResourceIR) string {
	return constructTypeStem(kindResourceFile, r.Name) + "TimeoutsModel"
}

// resourceConfiguredTimeoutOps returns the resource's configured timeout
// operations in fixed create/read/update/delete order so generation stays
// deterministic.
func resourceConfiguredTimeoutOps(r ir.ResourceIR) []struct {
	name     string
	duration *time.Duration
} {
	ops := []struct {
		name     string
		duration *time.Duration
	}{
		{"create", r.Timeouts.Create},
		{"read", r.Timeouts.Read},
		{"update", r.Timeouts.Update},
		{"delete", r.Timeouts.Delete},
	}
	out := ops[:0]
	for _, op := range ops {
		if op.duration != nil {
			out = append(out, op)
		}
	}
	return out
}

// timeoutsModelStructType returns the struct type for the resource's timeouts
// model: one types.Int64 field per configured operation, carrying the
// practitioner's per-operation timeout in seconds.
func timeoutsModelStructType(r ir.ResourceIR) ast.Expr {
	fields := make([]*ast.Field, 0, 4)
	for _, op := range resourceConfiguredTimeoutOps(r) {
		fields = append(fields, astgen.Field(
			naming.GoFieldName(op.name),
			astgen.QualExpr("types", "Int64"),
			fmt.Sprintf("tfsdk:%q", op.name),
		))
	}
	return astgen.StructType(fields...)
}

// resourceTimeoutsBlock returns the synthesized timeouts nested block for the
// resource's configured operations: a single optional block whose Int64
// attributes carry per-operation timeouts in seconds.
func resourceTimeoutsBlock(r ir.ResourceIR) ir.BlockIR {
	attrs := make([]ir.AttributeIR, 0, 4)
	for _, op := range resourceConfiguredTimeoutOps(r) {
		attrs = append(attrs, ir.AttributeIR{
			Name:        op.name,
			Optional:    true,
			Description: fmt.Sprintf("Maximum time in seconds for the %s operation. Defaults to %d.", op.name, int(op.duration.Seconds())),
			Schema:      ir.SchemaIR{Type: ir.TypeInt},
		})
	}
	return ir.BlockIR{
		Name:        "timeouts",
		NestingMode: ir.NestingSingle,
		Description: "Per-operation timeouts in seconds.",
		Schema:      ir.ObjectSchemaIR{Attributes: attrs},
	}
}

// resourceAttributeExpr returns an ast expression for a resource/schema Attribute.
func resourceAttributeExpr(attr ir.AttributeIR) ast.Expr {
	return resourceAttributeExprWithPath(attr, "")
}

// resourceAttributeExprWithPath returns an ast expression for a resource/schema
// Attribute, tracking the dotted parent path so that unsupported nested
// attributes can be reported with their full location.
func resourceAttributeExprWithPath(attr ir.AttributeIR, parentPath string) ast.Expr {
	path := fullAttrPath(parentPath, attr.Name)
	expr := frameworkResourceAttributeExpr(attr, path)
	if expr == nil {
		// A nested attribute that cannot be represented (e.g. a nested
		// collection) is dropped by the nested map builder; a top-level
		// attribute should never be nil because the framework expr falls back
		// to DynamicAttribute.
		if parentPath == "" {
			panic(fmt.Sprintf("unsupported resource attribute %q: schema has no recognizable type or nested shape", path))
		}
		return nil
	}
	return expr
}

// frameworkResourceAttributeExpr maps an IR attribute to a Terraform Plugin Framework
// resource/schema attribute expression. attrPath is the dotted path to the
// current attribute and is propagated to nested attribute maps.
func frameworkResourceAttributeExpr(attr ir.AttributeIR, attrPath string) ast.Expr {
	s := attr.Schema

	// Collection types.
	if s.Collection != nil {
		if expr := resourceCollectionAttributeExpr(attr, attrPath); expr != nil {
			return expr
		}
	}

	// Primitive types.
	if s.Type != "" {
		if expr := resourcePrimitiveAttributeExpr(attr, attrPath); expr != nil {
			return expr
		}
	}

	// Union types (oneOf/anyOf): a discriminated union renders via the
	// dynamic-union strategy as a SingleNestedAttribute merging all variant
	// fields plus the discriminator attribute, with a DiscriminatorValidator;
	// any other union falls back to DynamicAttribute because the
	// plugin-framework resource schema has no first-class union attribute. When
	// a schema has both Type and Union set, the primitive Type branch wins.
	if s.Union != nil {
		if merged := schema.MergedDiscriminatedUnion(s); merged != nil {
			d := resourceAttributeValues(attr, []ast.Expr{
				astgen.KeyValue("Attributes", nestedResourceAttributesMapFromSchema(*merged, attrPath)),
			})
			d = append(d, schema.DiscriminatedUnionValidators(s))
			d = schema.AddPlanModifiers(d, attr, "Object")
			return astgen.CompositeLit(astgen.QualExpr("schema", "SingleNestedAttribute"), d...)
		}
		return dynamicResourceAttributeExpr(attr)
	}

	// Object-like types (Attributes or Blocks present without explicit primitive type).
	if schema.IsObjectLike(s) {
		d := resourceAttributeValues(attr, []ast.Expr{
			astgen.KeyValue("Attributes", nestedResourceAttributesMapFromSchema(s, attrPath)),
		})
		d = schema.AddValidators(d, attr, "Object")
		d = schema.AddPlanModifiers(d, attr, "Object")
		return astgen.CompositeLit(astgen.QualExpr("schema", "SingleNestedAttribute"), d...)
	}

	// Other shapes become a DynamicAttribute, which is valid at the top level
	// and in objects. The framework rejects it inside a collection, so the
	// nested map builder drops it there and droppedAttributes reports it.
	if insideCollection(attrPath) {
		return nil
	}
	return dynamicResourceAttributeExpr(attr)
}

// collectionPathSuffix marks the elements of a collection in an attribute path.
const collectionPathSuffix = ".*"

// dynamicResourceAttributeExpr renders a DynamicAttribute, carrying any plan
// modifiers (typed dynamicplanmodifier) the attribute declares. All
// DynamicAttribute fallbacks route through here so force_new and the
// unwired-update RequiresReplace injection apply uniformly.
func dynamicResourceAttributeExpr(attr ir.AttributeIR) ast.Expr {
	d := resourceAttributeValues(attr, nil)
	d = schema.AddValidators(d, attr, "Dynamic")
	d = schema.AddPlanModifiers(d, attr, "Dynamic")
	return astgen.CompositeLit(astgen.QualExpr("schema", "DynamicAttribute"), d...)
}

// resourceCollectionAttributeExpr maps a collection-typed attribute to its
// framework attribute, or nil when the shape falls through to the
// primitive/union/unrepresentable handling below.
func resourceCollectionAttributeExpr(attr ir.AttributeIR, attrPath string) ast.Expr {
	elem := schema.DynamicUnionElement(attr.Schema.Collection.ElementType)
	// A collection whose element is directly dynamic/null cannot be represented
	// as a typed framework collection (List{ElementType: DynamicType} is
	// rejected). At the top level it degrades to DynamicAttribute; nested, it is
	// dropped (nil) so the enclosing collection's ContainsNestedDynamic check
	// can promote the ancestor.
	if elem.Type == ir.TypeDynamic || elem.Type == ir.TypeNull {
		if insideCollection(attrPath) {
			return nil
		}
		return dynamicResourceAttributeExpr(attr)
	}
	// A collection whose element is an object (or nested collection) that
	// contains a dynamic at any depth cannot be rendered as a typed framework
	// collection either: the terraform-plugin-framework rejects any collection
	// whose element type contains a dynamic (fwtype.ContainsCollectionWithDynamic).
	// Emit the whole collection as a DynamicAttribute, per the framework's own
	// guidance. This is valid in an object-or-top-level context; when this
	// collection is itself nested inside another collection's element, the
	// enclosing collection's ContainsNestedDynamic check has already promoted that
	// ancestor, so this emission is never reached inside a collection.
	if schema.ContainsNestedDynamic(elem) {
		return dynamicResourceAttributeExpr(attr)
	}
	switch attr.Schema.Collection.Kind {
	case ir.List:
		return resourceListElementAttributeExpr(attr, elem, attrPath, "List")
	case ir.Set:
		return resourceListElementAttributeExpr(attr, elem, attrPath, "Set")
	case ir.Map:
		return resourceMapElementAttributeExpr(attr, elem, attrPath)
	}
	return nil
}

// resourceListElementAttributeExpr maps a List/Set element to its framework
// attribute (List*Attribute or Set*Attribute).
func resourceListElementAttributeExpr(attr ir.AttributeIR, elem ir.SchemaIR, attrPath, kind string) ast.Expr {
	if schema.HasElementType(elem) {
		d := resourceAttributeValues(attr, []ast.Expr{
			astgen.KeyValue("ElementType", schemaTypeExpr(elem)),
		})
		d = schema.AddValidators(d, attr, kind)
		d = schema.AddPlanModifiers(d, attr, kind)
		return astgen.CompositeLit(astgen.QualExpr("schema", kind+"Attribute"), d...)
	}
	if schema.IsObjectLike(elem) {
		d := resourceAttributeValues(attr, []ast.Expr{
			resourceNestedObject(attr, elem, attrPath),
		})
		// Validators and plan modifiers are typed by the attribute's own
		// collection kind: a ListNestedAttribute takes []validator.List and
		// []planmodifier.List, a SetNestedAttribute the Set types.
		d = schema.AddValidators(d, attr, kind)
		d = schema.AddPlanModifiers(d, attr, kind)
		return astgen.CompositeLit(astgen.QualExpr("schema", kind+"NestedAttribute"), d...)
	}
	return nil
}

// resourceNestedObject returns the NestedObject field for the elements of the
// collection attr, which are objects of schema elem.
func resourceNestedObject(attr ir.AttributeIR, elem ir.SchemaIR, attrPath string) ast.Expr {
	fields := schema.AddNestedObjectValidators([]ast.Expr{
		astgen.KeyValue("Attributes", nestedResourceAttributesMapFromSchema(elem, attrPath+collectionPathSuffix)),
	}, attr)
	return astgen.KeyValue("NestedObject", astgen.CompositeLit(astgen.QualExpr("schema", "NestedAttributeObject"), fields...))
}

// resourceMapElementAttributeExpr maps a Map element to its framework
// attribute (MapAttribute or MapNestedAttribute).
func resourceMapElementAttributeExpr(attr ir.AttributeIR, elem ir.SchemaIR, attrPath string) ast.Expr {
	if schema.HasElementType(elem) {
		d := resourceAttributeValues(attr, []ast.Expr{
			astgen.KeyValue("ElementType", schemaTypeExpr(elem)),
		})
		d = schema.AddValidators(d, attr, "Map")
		d = schema.AddPlanModifiers(d, attr, "Map")
		return astgen.CompositeLit(astgen.QualExpr("schema", "MapAttribute"), d...)
	}
	if schema.IsObjectLike(elem) {
		d := resourceAttributeValues(attr, []ast.Expr{
			resourceNestedObject(attr, elem, attrPath),
		})
		d = schema.AddValidators(d, attr, "Map")
		d = schema.AddPlanModifiers(d, attr, "Map")
		return astgen.CompositeLit(astgen.QualExpr("schema", "MapNestedAttribute"), d...)
	}
	return nil
}

// resourcePrimitiveAttributeExpr maps a primitive-typed attribute to its
// framework attribute, or nil when the type is not a recognized primitive.
func resourcePrimitiveAttributeExpr(attr ir.AttributeIR, attrPath string) ast.Expr {
	switch attr.Schema.Type {
	case ir.TypeString:
		d := resourceAttributeValues(attr, nil)
		d = schema.AddValidators(d, attr, "String")
		d = schema.AddPlanModifiers(d, attr, "String")
		return astgen.CompositeLit(astgen.QualExpr("schema", "StringAttribute"), d...)
	case ir.TypeInt:
		d := resourceAttributeValues(attr, nil)
		d = schema.AddValidators(d, attr, "Int64")
		d = schema.AddPlanModifiers(d, attr, "Int64")
		return astgen.CompositeLit(astgen.QualExpr("schema", "Int64Attribute"), d...)
	case ir.TypeFloat:
		d := resourceAttributeValues(attr, nil)
		d = schema.AddValidators(d, attr, "Float64")
		d = schema.AddPlanModifiers(d, attr, "Float64")
		return astgen.CompositeLit(astgen.QualExpr("schema", "Float64Attribute"), d...)
	case ir.TypeBool:
		d := resourceAttributeValues(attr, nil)
		d = schema.AddValidators(d, attr, "Bool")
		d = schema.AddPlanModifiers(d, attr, "Bool")
		return astgen.CompositeLit(astgen.QualExpr("schema", "BoolAttribute"), d...)
	case ir.TypeDynamic:
		// The framework rejects a DynamicAttribute inside a collection, so the
		// nested map builder drops it there.
		if insideCollection(attrPath) {
			return nil
		}
		return dynamicResourceAttributeExpr(attr)
	}
	return nil
}

// resourceBlockExpr returns an ast expression for a resource/schema Block.
// parentPath is the dotted path of the enclosing attribute and is propagated to
// the block's nested attribute maps so panics can report the full dotted location.
func resourceBlockExpr(block ir.BlockIR, parentPath string) ast.Expr {
	var kind string
	path := fullAttrPath(parentPath, block.Name)
	if block.NestingMode != ir.NestingSingle {
		path += collectionPathSuffix
	}
	attrs := nestedResourceAttributesMap(block.Schema, path)

	var elems []ast.Expr
	switch block.NestingMode {
	case ir.NestingList:
		kind = "ListNestedBlock"
		elems = append(elems, astgen.KeyValue("NestedObject", astgen.CompositeLit(
			astgen.QualExpr("schema", "NestedBlockObject"),
			astgen.KeyValue("Attributes", attrs),
		)))
		if exprs := blockSizeValidatorExprs(block, "List", "listvalidator"); len(exprs) > 0 {
			elems = append(elems, astgen.KeyValueExpr(
				astgen.Ident("Validators"),
				astgen.CompositeLit(astgen.SliceType(astgen.QualExpr("validator", "List")), exprs...),
			))
		}
	case ir.NestingSet:
		kind = "SetNestedBlock"
		elems = append(elems, astgen.KeyValue("NestedObject", astgen.CompositeLit(
			astgen.QualExpr("schema", "NestedBlockObject"),
			astgen.KeyValue("Attributes", attrs),
		)))
		if exprs := blockSizeValidatorExprs(block, "Set", "setvalidator"); len(exprs) > 0 {
			elems = append(elems, astgen.KeyValueExpr(
				astgen.Ident("Validators"),
				astgen.CompositeLit(astgen.SliceType(astgen.QualExpr("validator", "Set")), exprs...),
			))
		}
	case ir.NestingSingle:
		kind = "SingleNestedBlock"
		elems = append(elems, astgen.KeyValue("Attributes", attrs))
	default:
		panic(fmt.Errorf("%w: %q for block %q", ErrUnknownResourceBlockNesting, block.NestingMode, block.Name))
	}

	if block.Description != "" {
		elems = append(elems, astgen.KeyValue("MarkdownDescription", astgen.Lit(block.Description)))
	}
	if block.DeprecationMessage != "" {
		elems = append(elems, astgen.KeyValue("DeprecationMessage", astgen.Lit(block.DeprecationMessage)))
	}

	return astgen.CompositeLit(astgen.QualExpr("schema", kind), elems...)
}

// blockSizeValidatorExprs returns the plugin-framework validator expressions for
// a block's MinItems/MaxItems cardinality constraints. pkg is the validator
// package path segment ("listvalidator" or "setvalidator"), chosen by the
// caller based on the block's NestingMode. The second parameter is unused
// (the prior doc described a `kind` parameter that was removed from the
// signature).
func blockSizeValidatorExprs(block ir.BlockIR, _, pkg string) []ast.Expr {
	if block.MinItems == nil && block.MaxItems == nil {
		return nil
	}
	var exprs []ast.Expr
	if block.MinItems != nil {
		exprs = append(exprs, astgen.Call(
			astgen.QualExpr(pkg, "SizeAtLeast"),
			astgen.Call(astgen.Ident("int64"), astgen.IntLit(int(*block.MinItems))),
		))
	}
	if block.MaxItems != nil {
		exprs = append(exprs, astgen.Call(
			astgen.QualExpr(pkg, "SizeAtMost"),
			astgen.Call(astgen.Ident("int64"), astgen.IntLit(int(*block.MaxItems))),
		))
	}
	return exprs
}

// resourceAttributeValues builds the common field dictionary for a resource attribute.
func resourceAttributeValues(attr ir.AttributeIR, extra []ast.Expr) []ast.Expr {
	// Resolve a Required+Computed conflict before emitting flags so the render
	// never produces a framework-invalid schema.
	attr = normalizeAttributeFlags(attr)

	elems := []ast.Expr{}

	if attr.MarkdownDescription != "" {
		elems = append(elems, astgen.KeyValue("MarkdownDescription", astgen.Lit(attr.MarkdownDescription)))
	} else if attr.Description != "" {
		elems = append(elems, astgen.KeyValue("MarkdownDescription", astgen.Lit(attr.Description)))
	}

	if attr.Required {
		elems = append(elems, astgen.KeyValue("Required", astgen.BoolLit(true)))
	} else if attr.Optional {
		elems = append(elems, astgen.KeyValue("Optional", astgen.BoolLit(true)))
	}
	if attr.Computed {
		elems = append(elems, astgen.KeyValue("Computed", astgen.BoolLit(true)))
	}
	if attr.Sensitive {
		elems = append(elems, astgen.KeyValue("Sensitive", astgen.BoolLit(true)))
	}
	if attr.WriteOnly {
		elems = append(elems, astgen.KeyValue("WriteOnly", astgen.BoolLit(true)))
	}
	if attr.DeprecationMessage != "" {
		elems = append(elems, astgen.KeyValue("DeprecationMessage", astgen.Lit(attr.DeprecationMessage)))
	} else if attr.Deprecated {
		elems = append(elems, astgen.KeyValue("DeprecationMessage", astgen.Lit("Deprecated")))
	}

	return append(elems, extra...)
}

// nestedResourceAttributesMap returns map[string]schema.Attribute{...} for the given
// object schema. parentPath is the dotted path of the enclosing attribute or block.
func nestedResourceAttributesMap(s ir.ObjectSchemaIR, parentPath string) ast.Expr {
	elems := make([]ast.Expr, 0, len(s.Attributes))
	for _, attr := range schema.WithSettableRequirements(s.Attributes) {
		expr := resourceAttributeExprWithPath(attr, parentPath)
		if expr == nil {
			// Nested attribute is unrepresentable (e.g. a nested collection);
			// drop it from the schema rather than emitting a framework-invalid
			// DynamicAttribute inside a collection.
			continue
		}
		elems = append(elems, astgen.KeyValueExpr(
			astgen.Lit(attr.Name),
			expr,
		))
	}
	return astgen.CompositeLit(
		astgen.MapType(astgen.Ident("string"), astgen.QualExpr("schema", "Attribute")),
		elems...,
	)
}

// nestedResourceAttributesMapFromSchema converts a SchemaIR object-like value to a nested
// attributes map expression. It is used for collection element types that are
// represented as SchemaIR rather than ObjectSchemaIR. parentPath is the dotted path
// of the enclosing attribute and is propagated to nested attribute panics.
//
// Blocks are intentionally omitted from the resulting nested attributes map
// because NestedAttributeObject only supports Attributes, not Blocks.
func nestedResourceAttributesMapFromSchema(s ir.SchemaIR, parentPath string) ast.Expr {
	return nestedResourceAttributesMap(ir.ObjectSchemaIR{Attributes: s.Attributes}, parentPath)
}

// typeNameFallback returns a normalized Terraform type name for an IR entity
// when no explicit TypeName is provided. It trims surrounding whitespace and
// snake_cases the name so the generated identifier is always valid HCL.
func typeNameFallback(name string) string {
	return naming.SnakeCase(strings.TrimSpace(name))
}
