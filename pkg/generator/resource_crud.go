package generator

import (
	"fmt"
	"go/ast"
	"go/token"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/schema"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// This file builds the wired Create/Read/Update/Delete bodies for managed
// resources whose CRUDMapping carries enough information to emit real calls
// against the generated API client (internal/client). Resources without a
// complete create/read/delete mapping keep their honest scaffold bodies; the
// decision is made once by planResourceWiring so partial mappings never
// produce half-wired resources.

// pathSubstitution describes one {placeholder} in a CRUD path template and the
// model field whose value replaces it.
type pathSubstitution struct {
	placeholder string
	attr        string
	field       string
	primitive   ir.PrimitiveType
	// literal, when non-empty, is a static value substituted into the path
	// instead of a model field. It is derived from a path parameter's schema
	// (const → default → first enum value) for placeholders that have no
	// matching schema attribute and no usable ID fallback — typically a shared
	// path-versioning segment such as Linode's {apiVersion} (enum
	// ["v4","v4beta"]) that is not a resource attribute. The value is spec-
	// derived and deterministic, so wiring the operation with it is strictly
	// better than leaving it an honest scaffold.
	literal string
	// prefix precedes the value in the URL (ParamIR.PathPrefix).
	prefix string
	// choices are the values that the parameter can have, when literal is the
	// first one only because nothing says which one is right.
	choices []string
	// transform, when non-empty, names a rewrite applied to the attribute value
	// before URL-path escaping (config PathParamTransforms, e.g.
	// "slash_to_underscore" for GigaVUE-FM port IDs, whose body form "1/1/c4"
	// must become the underscore path form "1_1_c4"). Only attribute-sourced
	// substitutions carry a transform; static literals are emitted verbatim.
	transform string
}

// bodyKind identifies the request body encoding a wired operation emits.
type bodyKind int

const (
	// bodyJSON: application/json via modelToJSONMap + json.Marshal + bytes.NewReader.
	bodyJSON bodyKind = iota
	// bodyForm: application/x-www-form-urlencoded via url.Values + strings.NewReader.
	bodyForm
	// bodyMultipart: multipart/form-data via mime/multipart.NewWriter; the
	// Content-Type is set dynamically to writer.FormDataContentType(). Binary
	// formData params (format: binary) become file parts via CreateFormFile.
	bodyMultipart
	// bodyXML: application/xml via mapToXML (deterministic, sorted element order).
	bodyXML
)

// crudOperationPlan is the generation plan for one wired CRUD operation.
type crudOperationPlan struct {
	// bodyConstants are the properties that JSON and XML bodies always have.
	bodyConstants map[string]string
	method        string
	template      string
	subs          []pathSubstitution
	successCodes  []int
	// queryParams, headerParams, and cookieParams carry the operation's query,
	// header, and cookie parameters that are mapped to resource schema
	// attributes, so the wired body sends them on the request. Required
	// parameters with no matching attribute disable wiring for the whole
	// resource (see planOperation).
	queryParams  []paramSubstitution
	headerParams []paramSubstitution
	cookieParams []paramSubstitution
	// formDataParams carries the operation's formData parameters (OpenAPI 2.0
	// form-encoded request body) mapped to resource schema attributes, so a
	// wired create/update body sends them as application/x-www-form-urlencoded
	// instead of a JSON body. contentType is the request body media type:
	// "application/x-www-form-urlencoded" for a form body, "application/xml" for
	// an XML body, empty (defaulting to application/json) for a JSON body, and
	// empty for a multipart body (whose Content-Type is set dynamically via
	// writer.FormDataContentType()). formData is only resolved on body-bearing
	// methods (POST/PUT/PATCH); a bodiless GET/DELETE carrying formData cannot
	// send a form body and stays scaffolded.
	formDataParams []paramSubstitution
	contentType    string
	// hasBody is true when the operation declares a request body that the wired
	// body encodes. It is distinct from bodyEncoding because bodyJSON is the zero
	// value of bodyKind, so a bodiless operation would otherwise be
	// indistinguishable from a JSON-body operation. A body-bearing method
	// (POST/PUT/PATCH) with no BodySchema and no formData parameters is bodiless:
	// the wired create/update sends no body instead of serializing the entire
	// plan model as JSON to an endpoint that expects none.
	hasBody bool
	// bodyEncoding is the request body encoding derived from
	// OperationMappingIR.MediaType via transformer.RequestBodyKind. JSON is the
	// default (bodiless methods and empty media types). Unsupported media types
	// disable wiring (planOperation returns false) so the operation stays an
	// honest scaffold and the transformer's fail-loud Warning explains why.
	bodyEncoding bodyKind
	// xmlRoot is the XML root element name for a bodyXML operation (the resource
	// name, e.g. "pet"); the request body is wrapped as <xmlRoot>...</xmlRoot> by
	// the generated mapToXML helper. Custom XML element/attribute names from the
	// schema's xml keyword are out of scope.
	xmlRoot string
	// unsentBody is the media type of a delete's body that cannot be sent.
	unsentBody string
	// bodyOmit lists the properties that the request body must not have
	// (operationBodyOmissions).
	bodyOmit [][]string
	// errorMappings carries non-2xx response status codes to their spec
	// descriptions, surfaced as per-code diagnostics in the error branch.
	errorMappings map[int]string
	// securitySchemes carries the named security scheme interceptors a wired
	// operation applies via client.WithSchemes(...) (per-operation AND
	// resolution). securitySchemesSet is true when the
	// operation declared exactly one security requirement: the wired body then
	// applies only those scheme interceptors (an empty set marks the operation
	// unauthenticated and applies none). When securitySchemesSet is false the
	// operation declared no security (inherit the global default) or more than
	// one requirement; the wired body applies no WithSchemes. The names are
	// sorted at generation time so the emitted call is deterministic.
	securitySchemes    []string
	securitySchemesSet bool
	// securityAlternatives carries an operation's OR'd security requirements
	// (more than one), each the sorted scheme names of one requirement in
	// spec order. The wired body passes them as
	// client.WithSecurityAlternatives(...) so the first fully configured
	// alternative — and only it — authenticates the request.
	securityAlternatives [][]string
	// responseEnvelope is the {data: ...} response envelope key the transformer
	// flattened out of the response schema. When non-empty, the wired body
	// unwraps the decoded response by this key before applying it to the model,
	// keeping the schema and the response consistent.
	responseEnvelope string
	// responseIsCollection is true for a read whose response (after the
	// envelope unwrap) is an array of instances from a placeholder-free
	// collection GET. The generated readRemote selects the element whose
	// identifier matches the resource's identifier attribute — and reports the
	// resource removed when no element matches — instead of blindly applying
	// the first element.
	responseIsCollection bool
	// nestedCollectionPath is a dot-separated path into the read response
	// (after the envelope unwrap) that locates the collection array(s) for a
	// child resource whose read is a parent GET (e.g. a port filter rule read
	// via GET /portFilters/{portId}, with the rules at "portFilter.rules.*").
	// The last segment may be "*" to search every array value at that level.
	// When non-empty, the generated readRemote navigates the path and selects
	// the element whose identifier matches state instead of applying the
	// whole parent object.
	nestedCollectionPath string
	// responseInnerPath is the property name to navigate into AFTER the response
	// envelope is unwrapped, before applying the body to the model. It handles
	// create/update responses that nest the created/updated resource under a
	// named property alongside side-effect objects (e.g. SpaceTraders
	// purchase-ship {data:{ship:{...},transaction:{...},agent:{...}}}; after
	// unwrapping "data" the ship is still nested under "ship"). Empty when the
	// response applies directly after the envelope unwrap.
	responseInnerPath string
	// Conditional requests (ETag optimistic concurrency, see resource_etag.go).
	// ifMatch sends If-Match: from the ifMatch helper parameter when
	// ifMatchParam (a tracked ETag), with a "*" fallback when ifMatchRequired.
	// ifNoneMatch sends "If-None-Match: *". captureETag makes the helper
	// return the response ETag; etagFromHeader reads it from the ETag header
	// (false for collection reads, whose header describes the collection).
	ifMatch         bool
	ifMatchParam    bool
	ifMatchRequired bool
	ifNoneMatch     bool
	captureETag     bool
	etagFromHeader  bool
}

// paramSubstitution describes one query, header, or cookie parameter and the
// model field whose value supplies it on the request.
type paramSubstitution struct {
	name      string
	in        string // "query", "header", or "cookie"
	attr      string
	field     string
	primitive ir.PrimitiveType
	// required is true for an OpenAPI parameter marked required. Non-required
	// parameters are gated on their model field being non-null when emitted, so
	// an unset optional parameter is omitted from the request rather than sent as
	// the zero-value empty string (which the API may reject or misinterpret).
	required bool
	// binary is true for a formData parameter whose OpenAPI format is "binary"
	// (a file upload): the multipart body builder writes it as a file part via
	// CreateFormFile instead of a text field via WriteField.
	binary bool
	// collection is true for a query parameter modeled as a List attribute (an
	// OpenAPI array query parameter, items: <scalar>). The request builder emits
	// one url.Values.Add per element, or a single Set of the elements joined by
	// separator when the parameter declares such a serialization. Only query parameters can be collections:
	// matchParamAttribute scopes the collection match to query, so header/cookie/
	// formData substitutions always have collection == false.
	collection bool
	separator  string
	// objectStyle is set for an object query parameter, which is modeled as a
	// Map attribute: "deepObject" sends name[key]=value for each element, and
	// "form" sends key=value.
	objectStyle string
}

// resourceWiringPlan describes how a resource's CRUD methods are wired to the
// generated API client. wired is false when the CRUD mapping lacks the
// information needed to emit real calls; the resource then keeps its honest
// scaffold bodies. update is false when the API exposes no update operation,
// in which case only the Update method keeps its scaffold body.
type resourceWiringPlan struct {
	wired  bool
	update bool
	// unwired says why the resource is not wired, and unwiredUpdate why its
	// declared update operation is not.
	unwired       error
	unwiredUpdate error
	// writeOnly is set when the resource has write-only attributes, whose
	// values requests take from the configuration.
	writeOnly bool

	create   crudOperationPlan
	read     crudOperationPlan
	updateOp crudOperationPlan
	delete   crudOperationPlan

	needsStrings bool
	needsStrconv bool
	// needsURL is true when at least one wired operation has a path placeholder,
	// gating the net/url import for url.PathEscape on path substitution.
	needsURL bool
	// needsJSONBody is true when at least one wired create/update body is a JSON
	// body (modelToJSONMap + json.Marshal + bytes.NewReader), gating the bytes
	// and encoding/json imports. needsFormBody is true when at least one wired
	// create/update body is form-encoded (url.Values + strings.NewReader),
	// gating the net/url import. A bodiless create/update (rare) sets neither;
	// a formData create sets needsFormBody and clears needsJSONBody for that op.
	needsJSONBody bool
	needsFormBody bool
	// needsMultipartBody is true when at least one wired create/update body is
	// multipart/form-data (mime/multipart.NewWriter + bytes.Buffer), gating the
	// mime/multipart import; a binary formData part also gates os (os.Open for
	// the file part) — needsMultipartFile tracks that. needsXMLBody is true when
	// at least one wired create/update body is application/xml (mapToXML),
	// gating the encoding/xml import (which is otherwise only in json_convert.go
	// when present).
	needsMultipartBody bool
	needsMultipartFile bool
	needsXMLBody       bool

	// trackETag is true when the resource stores ETags in private state
	// (resource_etag.go). etagBodyField names the model field of a response
	// body ETag attribute used when a response carries no ETag header.
	trackETag     bool
	etagBodyField string
	etagBodyWire  string
}

// AnyResourceWired reports whether at least one resource has a complete enough
// CRUD mapping to wire its bodies to the generated API client. It gates
// emission of the JSON conversion helpers and the provider Configure client
// construction so providers with no wired resources carry no dead code.
func AnyResourceWired(resources []ir.ResourceIR) bool {
	for _, r := range resources {
		if planResourceWiring(r).wired {
			return true
		}
	}
	return false
}

// AnyResourceXMLBody reports whether any resource's wired CRUD bodies serialize
// a request body as XML. It gates the XML helper section (mapToXML and friends)
// and their supporting imports in json_convert.go so JSON-only providers carry
// no dead XML serialization code.
func AnyResourceXMLBody(resources []ir.ResourceIR) bool {
	for _, r := range resources {
		plan := planResourceWiring(r)
		if plan.wired && plan.needsXMLBody {
			return true
		}
	}
	return false
}

// planResourceWiring resolves the generation plan for a resource's wired CRUD
// bodies. Create, read, and delete mappings must all be present and resolvable
// for the resource to be wired at all; an update mapping is optional. Any
// unresolvable path placeholder (no matching schema attribute and no usable ID
// attribute, or a non-primitive value) disables wiring for the whole resource
// so the generator never emits calls it cannot satisfy.
func planResourceWiring(r ir.ResourceIR) resourceWiringPlan {
	var plan resourceWiringPlan

	create, err := planOperation(r, "create", r.CRUDMapping.Create)
	if err != nil {
		plan.unwired = err
		return plan
	}
	read, err := planOperation(r, "read", r.CRUDMapping.Read)
	if err != nil {
		plan.unwired = err
		return plan
	}
	if read.responseIsCollection && !comparableIdentifier(resourceIDFieldInfo(r)) {
		plan.unwired = fmt.Errorf("%s %s returns a list, and the resource has no identifier attribute to find its object in it", read.method, read.template)
		return plan
	}
	del, err := planOperation(r, "delete", r.CRUDMapping.Delete)
	if err != nil {
		plan.unwired = err
		return plan
	}

	plan.create = create
	plan.read = read
	plan.delete = del
	plan.wired = true
	plan.writeOnly = hasWriteOnly(r.Schema.Attributes)
	// The identifier is compared, or parsed from a Location header, as text.
	if info := resourceIDFieldInfo(r); comparableIdentifier(info) && info.primitive != ir.TypeString {
		plan.needsStrconv = true
	}

	if r.CRUDMapping.Update != nil {
		upd, err := planOperation(r, "update", *r.CRUDMapping.Update)
		if err != nil {
			plan.unwiredUpdate = err
		} else {
			plan.update = true
			plan.updateOp = upd
		}
	}

	applyConditionalPlan(r, &plan)

	for _, op := range []crudOperationPlan{plan.create, plan.read, plan.updateOp, plan.delete} {
		plan.noteOpImportNeeds(op)
	}

	// A wired create/update sends either a JSON body or a form-encoded body.
	// formData parameters make the body form-encoded (url.Values +
	// strings.NewReader, importing net/url); otherwise the body is JSON
	// (modelToJSONMap + json.Marshal + bytes.NewReader, importing bytes and
	// encoding/json). Read/Delete are bodiless and set neither. A resource with
	// a JSON create and a form update imports both sets. A delete can only send a
	// JSON body.
	plan.needsJSONBody = opHasJSONBody(plan.create) || opHasJSONBody(plan.updateOp) || opHasJSONBody(plan.delete)
	plan.needsFormBody = opHasFormBody(plan.create) || opHasFormBody(plan.updateOp)
	plan.needsMultipartBody = opHasMultipartBody(plan.create) || opHasMultipartBody(plan.updateOp)
	plan.needsXMLBody = opHasXMLBody(plan.create) || opHasXMLBody(plan.updateOp)
	// A multipart body with at least one binary formData part needs addUpload.
	for _, op := range []crudOperationPlan{plan.create, plan.updateOp} {
		if opHasMultipartBody(op) {
			for _, p := range op.formDataParams {
				if p.binary {
					plan.needsMultipartFile = true
				}
			}
		}
	}

	return plan
}

// opHasJSONBody reports whether a wired operation sends a JSON request body.
// hasBody tells it from an operation without a body, and from the zero plan of
// an absent update, whose bodyEncoding is bodyJSON too.
func opHasJSONBody(op crudOperationPlan) bool {
	return op.hasBody && op.bodyEncoding == bodyJSON
}

// opHasFormBody reports whether a wired operation sends a form-encoded request
// body: a body-bearing operation whose formData parameters resolved against
// the schema builds its body from url.Values. Read/Delete never send a body.
func opHasFormBody(op crudOperationPlan) bool {
	return methodHasBody(op.method) && op.bodyEncoding == bodyForm
}

// opHasMultipartBody reports whether a wired operation sends a multipart
// form-data body (mime/multipart.NewWriter). Read/Delete never send a body.
func opHasMultipartBody(op crudOperationPlan) bool {
	return methodHasBody(op.method) && op.bodyEncoding == bodyMultipart
}

// opHasXMLBody reports whether a wired operation sends an XML request body
// (mapToXML). Read/Delete never send a body.
func opHasXMLBody(op crudOperationPlan) bool {
	return op.hasBody && methodHasBody(op.method) && op.bodyEncoding == bodyXML
}

// methodHasBody reports whether the HTTP method carries a request body. Only
// body-bearing methods (POST/PUT/PATCH) can send a JSON or form-encoded body;
// GET/DELETE are bodiless, so formData parameters on them cannot be sent and
// the operation stays honestly scaffolded.
func methodHasBody(method string) bool {
	switch method {
	case "POST", "PUT", "PATCH":
		return true
	}
	return false
}

// noteOpImportNeeds records that the plan needs the strings and strconv imports
// to render one operation's path substitutions, query/header/cookie parameters,
// and formData parameters as request strings. Non-string primitives require
// strconv; any substitution or parameter requires strings. A form-encoded body
// also requires strings for strings.NewReader (the form body reader), recorded
// here so the strings import is gated on the form body alongside net/url.
func (plan *resourceWiringPlan) noteOpImportNeeds(op crudOperationPlan) {
	for _, sub := range op.subs {
		plan.needsStrings = true
		plan.needsURL = true
		if sub.primitive != ir.TypeString {
			plan.needsStrconv = true
		}
	}
	for _, params := range [][]paramSubstitution{op.queryParams, op.headerParams, op.cookieParams, op.formDataParams} {
		for _, p := range params {
			// Query/header/cookie/formData parameters render through url.Values /
			// http.Header / strconv — never strings.ReplaceAll — so they require
			// strconv (when non-string) but never strings. Setting
			// needsStrings here would import strings unused for a resource with
			// parameters but no path placeholders.
			if p.primitive != ir.TypeString {
				plan.needsStrconv = true
			}
		}
	}
	// A form-encoded body is read with strings.NewReader(form.Encode()).
	if opHasFormBody(op) {
		plan.needsStrings = true
	}
}

// withPathBindings returns the attributes that fill path placeholders: the
// inferred bindings, except where a path_params override replaces them.
func withPathBindings(bindings, overrides map[string]string) map[string]string {
	if len(bindings) == 0 {
		return overrides
	}
	merged := maps.Clone(bindings)
	maps.Copy(merged, overrides)
	return merged
}

// planOperation resolves one CRUD operation mapping into a generation plan.
// step is create, read, update or delete. The error says why the operation
// cannot be wired.
func planOperation(r ir.ResourceIR, step string, op ir.OperationMappingIR) (crudOperationPlan, error) {
	var planned crudOperationPlan
	planned.method = strings.ToUpper(strings.TrimSpace(op.Method))
	planned.template = strings.TrimSpace(op.PathTemplate)
	if step == "read" {
		// Every 2xx status says that the API did what a write asked for. An
		// undeclared one must not be an error: it would lose a created object.
		planned.successCodes = op.SuccessCodes
	}
	planned.bodyConstants = op.BodyConstants
	planned.errorMappings = errorMappingDescriptions(op.ErrorMappings)
	planned.responseIsCollection = op.ResponseIsCollection || strings.TrimSpace(op.NestedCollectionPath) != ""
	planned.nestedCollectionPath = strings.TrimSpace(op.NestedCollectionPath)
	planned.bodyOmit = operationBodyOmissions(r, op)
	if planned.method == "" || planned.template == "" {
		return crudOperationPlan{}, fmt.Errorf("it has no %s operation", step)
	}
	// Reads and deletes only have the state, where write-only values are null,
	// and an update's path is filled from the state too.
	attrs := r.Schema.Attributes
	if step == "read" || step == "delete" {
		attrs = slices.DeleteFunc(slices.Clone(attrs), func(a ir.AttributeIR) bool { return a.WriteOnly })
	}
	name := planned.method + " " + planned.template

	if err := planPath(&planned, r, step, op); err != nil {
		return crudOperationPlan{}, err
	}

	if step == "delete" && op.BodySchema != nil && (len(op.FormDataParams) > 0 || transformer.RequestBodyKind(op.MediaType) != "json") {
		// Few APIs need the body of a DELETE, so it is no reason to leave the
		// whole resource unwired. ResourceDiagnostics reports it.
		planned.unsentBody = op.MediaType
		op.BodySchema, op.FormDataParams = nil, nil
	}
	if err := planBody(&planned, r, op, attrs); err != nil {
		return crudOperationPlan{}, err
	}

	// Resolve query, header, and cookie parameters to the resource schema
	// attributes that supply their values. A required parameter with no matching
	// attribute cannot be sent, so the operation is not wired rather than
	// emitting a body that would fail at runtime; an optional unmapped parameter
	// is skipped.
	for _, params := range [][]ir.ParamIR{op.QueryParams, op.HeaderParams, op.CookieParams} {
		for _, p := range params {
			if _, _, _, ok := matchParamAttribute(attrs, p); !ok && p.Required {
				return crudOperationPlan{}, fmt.Errorf("no attribute can supply the required %s parameter %q of %s", strings.ToLower(p.In), p.Name, name)
			}
		}
	}
	queryParams, _ := resolveParamSubstitutions(attrs, op.QueryParams)
	headerParams, _ := resolveParamSubstitutions(attrs, op.HeaderParams)
	cookieParams, _ := resolveParamSubstitutions(attrs, op.CookieParams)
	planned.queryParams = queryParams
	planned.headerParams = headerParams
	planned.cookieParams = cookieParams
	planned.responseEnvelope = op.ResponseEnvelope
	planned.responseInnerPath = op.ResponseInnerPath

	// Per-operation security. See applySecurityRequirements.
	applySecurityRequirements(&planned, op.SecurityRequirements)

	return planned, nil
}

// planPath resolves what fills the placeholders in an operation's path.
func planPath(planned *crudOperationPlan, r ir.ResourceIR, step string, op ir.OperationMappingIR) error {
	name := planned.method + " " + planned.template
	placeholders := pathPlaceholders(planned.template)
	pathOverrides := withPathBindings(op.PathBindings, r.PathParamOverrides[step])
	// The resource-id fallback (using the single identifier attribute for a
	// placeholder whose name does not match a schema attribute) is only valid for
	// a simple-id path with one dynamic placeholder. A composite path (multiple
	// dynamic placeholders) describes distinct path parameters; falling back to
	// the same id attribute for each would substitute the same value into every
	// slot and produce a wrong URL, so each placeholder must match a same-named
	// attribute or the operation is not wired (honest scaffold). A static path
	// segment — a placeholder resolved to a literal from its parameter schema
	// (e.g. a shared {apiVersion} with enum ["v4","v4beta"]) — is NOT dynamic:
	// it does not count toward the composite decision, so a path like
	// /{apiVersion}/things/{thingId} has one dynamic placeholder and the
	// resource-id fallback remains valid for {thingId}. An enum-equivalent
	// placeholder (bound to a Required attribute by identical enum set, e.g.
	// notif_meta_config's {notifType} ↔ `type`) IS dynamic — it is filled from
	// practitioner configuration — even though a static literal could also be
	// derived from its enum, so it counts toward the composite decision and
	// keeps the WireName matching (not the id fallback) resolving its siblings.
	dynamicPlaceholders := 0
	for _, placeholder := range placeholders {
		if _, ok := staticPathValue(op.PathParams, placeholder); ok {
			if _, ok := enumEquivalentAttribute(r, op.PathParams, placeholder); ok {
				dynamicPlaceholders++
			}
			continue
		}
		dynamicPlaceholders++
	}
	multiPlaceholder := dynamicPlaceholders > 1
	for _, placeholder := range placeholders {
		sub, ok := resolvePathSubstitution(r, placeholder, multiPlaceholder, op.PathParams, pathOverrides)
		if !ok {
			return fmt.Errorf("no attribute can fill {%s} in the path of %s; path_params in generator.yaml can name one", placeholder, name)
		}
		if step != "create" && slices.ContainsFunc(r.Schema.Attributes, func(a ir.AttributeIR) bool { return a.WriteOnly && a.Name == sub.attr }) {
			return fmt.Errorf("the write-only attribute %q fills {%s} in the path of %s, but its value is not stored", sub.attr, placeholder, name)
		}
		// The override's transform describes the substituted value, not one
		// operation, so it applies wherever the placeholder appears. A static
		// literal substitution is spec-derived and needs no rewrite.
		if sub.field != "" {
			sub.transform = r.PathParamTransforms[sub.placeholder]
		}
		if i := slices.IndexFunc(op.PathParams, func(p ir.ParamIR) bool { return p.Name == placeholder }); i >= 0 {
			sub.prefix = op.PathParams[i].PathPrefix
		}
		planned.subs = append(planned.subs, sub)
	}
	return nil
}

// planBody resolves the request body of an operation. attrs are the attributes
// whose values the operation has.
func planBody(planned *crudOperationPlan, r ir.ResourceIR, op ir.OperationMappingIR, attrs []ir.AttributeIR) error {
	// formData parameters (OpenAPI 2.0 form-encoded request bodies) are wired
	// as application/x-www-form-urlencoded on body-bearing methods (POST/PUT/
	// PATCH): the create/update body builds a url.Values from the resolved
	// schema attributes and sends it instead of a JSON body. formData is only
	// resolvable when every declared formData parameter matches a primitive
	// schema attribute (a non-primitive parameter such as a file upload cannot
	// be form-encoded from a typed attribute, so the operation stays honestly
	// scaffolded and the transformer emits a fail-loud warning). On a bodiless
	// GET/DELETE, formData cannot be sent at all, so the operation stays
	// scaffolded rather than wiring a body with the wrong shape.
	name := planned.method + " " + planned.template
	if len(op.FormDataParams) > 0 {
		if !methodHasBody(planned.method) {
			return fmt.Errorf("%s declares form fields, which a %s request cannot send", name, planned.method)
		}
		formData, fok := resolveFormDataSubstitutions(attrs, op.FormDataParams)
		if !fok {
			return fmt.Errorf("%s declares a form field that no string, number or boolean attribute can supply", name)
		}
		planned.formDataParams = formData
		planned.hasBody = true
		// A formData request body's media type selects the encoding:
		// multipart/form-data (a binary param triggers this in v2) writes file
		// and text parts via mime/multipart; otherwise the body is
		// application/x-www-form-urlencoded via url.Values.
		if transformer.RequestBodyKind(op.MediaType) == "multipart" {
			planned.bodyEncoding = bodyMultipart
			// contentType stays empty: the multipart body builder sets the
			// Content-Type dynamically to writer.FormDataContentType() so it
			// carries the generated boundary.
		} else {
			planned.bodyEncoding = bodyForm
			planned.contentType = "application/x-www-form-urlencoded"
		}
	} else if (methodHasBody(planned.method) || planned.method == "DELETE") && op.BodySchema != nil {
		// A non-formData body-bearing method with a declared request body encodes
		// it per the media type: JSON (the default, including JSON dialects and
		// empty), XML, or unsupported (fail-loud — the transformer warned; keep
		// the operation an honest scaffold rather than silently emitting JSON).
		// A body-bearing method with NO BodySchema is bodiless: the create/update
		// sends no request body.
		planned.hasBody = true
		switch transformer.RequestBodyKind(op.MediaType) {
		case "xml":
			planned.bodyEncoding = bodyXML
			planned.contentType = "application/xml"
			// The XML root element is the resource name (e.g. "pet"); custom xml
			// keyword names/attributes are out of scope.
			planned.xmlRoot = r.Name
		case "json":
			planned.bodyEncoding = bodyJSON
			// contentType empty → defaults to application/json in sendRequestStmts.
		default: // "unsupported"
			return fmt.Errorf("the request body of %s has the media type %q, which is not supported", name, op.MediaType)
		}
	}
	return nil
}

// applySecurityRequirements records the per-operation security selection on a
// wired operation plan. An operation declaring exactly one security requirement
// applies only that requirement's scheme interceptors: the scheme names are
// baked into the wired body as a client.WithSchemes(...) request option (AND
// resolution). An operation declaring no security (nil) inherits the global
// default — securitySchemesSet stays false and no WithSchemes is emitted. An
// operation declaring more than one requirement lists OR'd alternatives (any
// one suffices): they are recorded as securityAlternatives and emitted as
// client.WithSecurityAlternatives(...), so the generated client applies the
// first alternative whose schemes are all configured instead of every scheme.
// A single empty requirement ({}) marks the operation unauthenticated:
// securitySchemesSet true with no names, so WithSchemes() applies no scheme
// interceptors. Names are sorted so the emitted call is deterministic for a
// spec that lists schemes in map order.
func applySecurityRequirements(planned *crudOperationPlan, reqs []map[string][]string) {
	switch len(reqs) {
	case 0:
		// Inherit the global default; no WithSchemes.
	case 1:
		planned.securitySchemesSet = true
		planned.securitySchemes = sortedSchemeNames(reqs[0])
	default:
		planned.securityAlternatives = securityAlternatives(reqs)
	}
}

// sortedSchemeNames returns the scheme names of one security requirement,
// sorted.
func sortedSchemeNames(req map[string][]string) []string {
	names := make([]string, 0, len(req))
	for name := range req {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// securityAlternatives converts OR'd security requirements into the
// generated client's alternatives form: one sorted scheme-name list per
// requirement, in spec order (which is the resolution preference order).
func securityAlternatives(reqs []map[string][]string) [][]string {
	out := make([][]string, 0, len(reqs))
	for _, req := range reqs {
		out = append(out, sortedSchemeNames(req))
	}
	return out
}

// securityAlternativesArgs renders alternatives as []string{...} literals for
// a client.WithSecurityAlternatives / client.WithDefaultSecurity call.
func securityAlternativesArgs(alternatives [][]string) []ast.Expr {
	args := make([]ast.Expr, 0, len(alternatives))
	for _, alt := range alternatives {
		names := make([]ast.Expr, len(alt))
		for i, name := range alt {
			names[i] = astgen.Lit(name)
		}
		args = append(args, astgen.CompositeLit(astgen.SliceType(astgen.Ident("string")), names...))
	}
	return args
}

// attributeSubstitution fills placeholder with the value of attr.
func attributeSubstitution(placeholder string, attr ir.AttributeIR) pathSubstitution {
	return pathSubstitution{placeholder: placeholder, attr: attr.Name, field: naming.GoFieldName(attr.Name), primitive: attr.Schema.Type}
}

// placeholderAttributeSubstitution resolves placeholder to the primitive
// attribute whose PathPlaceholder names it, if any.
func placeholderAttributeSubstitution(attrs []ir.AttributeIR, placeholder string) (pathSubstitution, bool) {
	for _, attr := range attrs {
		if attr.PathPlaceholder != placeholder || !schema.IsPrimitiveSchema(attr.Schema) {
			continue
		}
		return attributeSubstitution(placeholder, attr), true
	}
	return pathSubstitution{}, false
}

// errorMappingDescriptions flattens an ErrorMappings map into a code→description
// map suitable for the generation plan, dropping entries without a description
// so the generated per-code switch only carries meaningful diagnostics.
func errorMappingDescriptions(m map[int]ir.ErrorMappingIR) map[int]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[int]string, len(m))
	for code, em := range m {
		if strings.TrimSpace(em.Description) == "" {
			continue
		}
		out[code] = em.Description
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// resolveParamSubstitutions maps operation parameters to the schema attributes
// that supply their values. A parameter maps to a same-named primitive schema
// attribute. It returns ok=false when a required parameter has no matching
// attribute, so the caller disables wiring rather than emitting a body that
// omits a required parameter.
func resolveParamSubstitutions(attrs []ir.AttributeIR, params []ir.ParamIR) ([]paramSubstitution, bool) {
	var subs []paramSubstitution
	for _, p := range params {
		field, prim, coll, ok := matchParamAttribute(attrs, p)
		if !ok {
			if p.Required {
				return nil, false
			}
			continue
		}
		subs = append(subs, paramSubstitution{name: p.Name, in: p.In, attr: attributeOfField(attrs, field), field: field, primitive: prim, required: p.Required, collection: coll, separator: p.ArraySeparator, objectStyle: objectStyle(attrs, field, p)})
	}
	return subs, true
}

// objectStyle returns how the parameter is sent when the model field that
// supplies it is a map, or "".
func objectStyle(attrs []ir.AttributeIR, field string, p ir.ParamIR) string {
	for _, attr := range attrs {
		if naming.GoFieldName(attr.Name) == field && attr.Schema.Collection != nil && attr.Schema.Collection.Kind == ir.Map {
			return p.ObjectStyle
		}
	}
	return ""
}

// attributeOfField returns the Terraform name of the attribute that the model
// field holds.
func attributeOfField(attrs []ir.AttributeIR, field string) string {
	for _, attr := range attrs {
		if naming.GoFieldName(attr.Name) == field {
			return attr.Name
		}
	}
	return field
}

// resolveFormDataSubstitutions resolves formData parameters to the resource
// schema attributes that supply their values. Unlike query/header/cookie
// parameters, a formData parameter is part of the request body, so every
// declared formData parameter must resolve to a strict primitive (string,
// integer, number, boolean) schema attribute: an unmapped parameter, a
// non-primitive (e.g. file upload), or a Dynamic attribute cannot be
// form-encoded from a typed attribute (a Dynamic field has no ValueString
// accessor), and silently omitting it from the body would drop a declared
// input, so the whole operation stays honestly scaffolded rather than wiring a
// partial form body.
func resolveFormDataSubstitutions(attrs []ir.AttributeIR, params []ir.ParamIR) ([]paramSubstitution, bool) {
	subs := make([]paramSubstitution, 0, len(params))
	for _, p := range params {
		field, prim, coll, ok := matchParamAttribute(attrs, p)
		// formData carries single scalar values: a collection (array query
		// parameter) cannot be form-encoded as one field, and a non-primitive
		// or Dynamic attribute has no ValueString accessor, so the operation
		// stays honestly scaffolded rather than wiring a partial form body.
		if !ok || coll || !isFormEncodablePrimitive(prim) {
			return nil, false
		}
		subs = append(subs, paramSubstitution{
			name:      p.Name,
			in:        p.In,
			field:     field,
			primitive: prim,
			required:  p.Required,
			// format: binary marks a file upload: the multipart body builder
			// writes it as a file part.
			binary: strings.EqualFold(p.Schema.Format, "binary"),
		})
	}
	return subs, true
}

// isFormEncodablePrimitive reports whether a primitive type can be rendered as
// a string for a form-encoded body. Dynamic is excluded: a Dynamic model field
// has no ValueString accessor, so it cannot be form-encoded.
func isFormEncodablePrimitive(t ir.PrimitiveType) bool {
	return t == ir.TypeString || t == ir.TypeInt || t == ir.TypeFloat || t == ir.TypeBool
}

// matchParamAttribute finds a schema attribute supplying the parameter's value.
// The match is on the normalized (PascalCase) field name so a hyphenated HTTP
// header such as "X-Trace-Id" maps to a snake_case Terraform attribute such as
// "x_trace_id", which is the only valid attribute shape. It returns the Go field
// name, the primitive type, whether the attribute is a collection (an array
// query parameter modeled as a List of a scalar element), and whether a match
// was found.
//
// A query parameter declared as an array (OpenAPI `type: array, items: <scalar>`)
// is modeled as a List attribute of the element primitive by
// transformer.paramSchemaIR (data sources and list resources). Match it as a
// collection when the element is a strict scalar (Dynamic excluded: a Dynamic
// element has no ValueString accessor and cannot be serialized into repeated
// query values). Only query parameters are array-serialized — header/cookie/
// formData carry single scalar values — so the collection match is scoped to
// query. A collection attribute matched against a non-query parameter does not
// satisfy it (a header cannot carry a list), so the match fails.
func matchParamAttribute(attrs []ir.AttributeIR, p ir.ParamIR) (string, ir.PrimitiveType, bool, bool) {
	attr, ok := parameterAttribute(attrs, p.Name)
	if !ok {
		return "", "", false, false
	}
	if strings.EqualFold(p.In, "query") && attr.Schema.Collection != nil {
		elem := attr.Schema.Collection.ElementType
		// A map has the keys that only an object parameter sends.
		if isFormEncodablePrimitive(elem.Type) && (attr.Schema.Collection.Kind == ir.Map) == (p.ObjectStyle != "") {
			return naming.GoFieldName(attr.Name), elem.Type, true, true
		}
		return "", "", false, false
	}
	// Dynamic is rejected even though IsPrimitiveSchema admits it: a
	// types.Dynamic model field has no ValueString/ValueBool/ValueInt64/
	// ValueFloat64 accessor, so it cannot be serialized into a query, header,
	// cookie, or form value. Treating it as unmappable makes an optional param
	// skip wiring (rather than emitting a body that will not compile) and a
	// required param disable wiring for the whole operation.
	if !isFormEncodablePrimitive(attr.Schema.Type) {
		return "", "", false, false
	}
	return naming.GoFieldName(attr.Name), attr.Schema.Type, false, true
}

// parameterAttribute returns the attribute with the value of the parameter
// name. Only the exact names tell parameters such as "id" and "ID" apart, and
// a parameter from a body property of the same name.
func parameterAttribute(attrs []ir.AttributeIR, name string) (ir.AttributeIR, bool) {
	want := naming.GoFieldName(name)
	for _, matches := range []func(ir.AttributeIR) bool{
		func(attr ir.AttributeIR) bool { return attr.Parameter == name },
		func(attr ir.AttributeIR) bool { return attr.WireName == name && attr.Parameter == "" },
		// Match by the sanitized attribute name or its original wire name:
		// a param like SAMLRequest maps to the saml_request attribute.
		func(attr ir.AttributeIR) bool {
			return naming.GoFieldName(attr.Name) == want || (attr.WireName != "" && naming.GoFieldName(attr.WireName) == want)
		},
	} {
		if i := slices.IndexFunc(attrs, matches); i >= 0 {
			return attrs[i], true
		}
	}
	return ir.AttributeIR{}, false
}

// pathPlaceholders returns the {name} placeholders in a path template in
// left-to-right order.
func pathPlaceholders(template string) []string {
	var names []string
	rest := template
	for {
		start := strings.Index(rest, "{")
		if start < 0 {
			return names
		}
		end := strings.Index(rest[start:], "}")
		if end < 0 {
			return names
		}
		if name := rest[start+1 : start+end]; name != "" {
			names = append(names, name)
		}
		rest = rest[start+end+1:]
	}
}

// resolvePathSubstitution maps a path placeholder to the model field that
// supplies its value. A schema attribute with the placeholder's name wins;
// otherwise, for a simple-id path, the resource ID attribute is used, which is
// the common case for read/update/delete paths such as "/pets/{petId}" where the
// placeholder name does not match the Terraform attribute name. When
// noIDFallback is true (a composite path with multiple placeholders) the
// id-attribute fallback is suppressed: each placeholder must match a same-named
// attribute, since substituting the single id into every slot would build a
// wrong URL.
//
// An unmatched placeholder whose path parameter declares a string enum binds
// to the unique Required string attribute carrying the exact same enum set:
// the practitioner's chosen value fills the segment. This runs before the
// static-value fallback so a multi-valued enum parameter is not silently
// pinned to its first value (gigavuecore notif_meta_config's {notifType},
// enum [instant, batch, trap], ↔ the Required `type` body attribute).
//
// Before giving up on an unresolvable placeholder, a static value derived from
// the matching path parameter's schema is attempted (const → default → first
// enum value). This wires shared path segments that are not resource attributes
// — chiefly path-versioning parameters such as Linode's {apiVersion} (enum
// ["v4","v4beta"], no default) — instead of leaving the whole resource an
// honest scaffold. The value is spec-derived and deterministic.
//
// pathOverrides is the resource's path_params override for the operation being
// planned (nil when none): a placeholder → attribute-name mapping that wins
// over every fallback. It wires paths whose placeholder does not name-match any
// attribute and whose value is not the resource id — e.g. a read keyed by a
// create-body field (gigavuecore's activation: GET .../{entlItemId} filled from
// the `eli_id` attribute). The override is validated at transform time, so a
// mapped attribute is guaranteed present in the schema.
func resolvePathSubstitution(r ir.ResourceIR, placeholder string, noIDFallback bool, pathParams []ir.ParamIR, pathOverrides map[string]string) (pathSubstitution, bool) {
	if _, overridden := pathOverrides[placeholder]; !overridden {
		// A renamed parent path parameter (e.g. project_id for {id}) claims its
		// placeholder before any name match, which would otherwise bind the
		// child's own same-named id.
		if sub, ok := placeholderAttributeSubstitution(r.Schema.Attributes, placeholder); ok {
			return sub, true
		}
	}
	if attrName, ok := pathOverrides[placeholder]; ok {
		for _, attr := range r.Schema.Attributes {
			if attr.Name != attrName {
				continue
			}
			if !schema.IsPrimitiveSchema(attr.Schema) {
				return pathSubstitution{}, false
			}
			return attributeSubstitution(placeholder, attr), true
		}
	}
	for _, attr := range r.Schema.Attributes {
		// A schema attribute whose Terraform name matches the placeholder wins.
		// Also accept a match against the attribute's WireName (the original spec
		// field name): a placeholder is camelCase (e.g. {portId}) while the
		// attribute is snake_case (port_id), so a name-only match would miss it.
		// This matters for child resources, whose path parameters are folded into
		// the schema as Required attributes carrying the spec's wire name — a
		// simple-id path like /portFilters/{portId} must fill {portId} from the
		// port_id attribute, not fall back to the resource id (rule_id). The
		// WireName match is safe on simple-id paths too: when the placeholder is
		// the id attribute's own wire name, the match resolves to the same field
		// the id fallback would have chosen.
		if attr.Name != placeholder && attr.WireName != placeholder {
			continue
		}
		if !schema.IsPrimitiveSchema(attr.Schema) {
			return pathSubstitution{}, false
		}
		return attributeSubstitution(placeholder, attr), true
	}
	// The placeholder names a UID-shaped identifier (e.g. "folder_uid",
	// "library_element_uid") but no attribute carries that name. Prefer the
	// resource's `uid` attribute over the numeric id fallback so requests like
	// GET /folders/{folder_uid} are filled with the UID, not the numeric id.
	// The MyCloud folder instance path is the motivating case.
	if uidPlaceholder(placeholder) {
		if attr, ok := uidAttribute(r); ok {
			return attributeSubstitution(placeholder, attr), true
		}
	}
	// The placeholder did not name-match an attribute: when its path
	// parameter declares a string enum and exactly one Required string
	// attribute carries the identical enum set, bind to that attribute so the
	// practitioner's configuration supplies the URL segment. This must run
	// before staticPathValue, which would pin a multi-valued enum parameter
	// to its first value, and before the id-attribute fallback, which would
	// fill the segment with an unrelated identifier.
	if attr, ok := enumEquivalentAttribute(r, pathParams, placeholder); ok {
		return attributeSubstitution(placeholder, attr), true
	}
	// No matching attribute and no UID fallback: try a static value from the
	// path parameter's schema. This runs before the noIDFallback guard so a
	// shared versioning segment in a composite path (e.g. {apiVersion}) is
	// resolved rather than disabling wiring for the whole resource, and before
	// the id-attribute fallback so a versioning segment is never filled with the
	// resource id.
	if v, ok := staticPathValue(pathParams, placeholder); ok {
		return pathSubstitution{placeholder: placeholder, literal: v, choices: pathValueChoices(pathParams, placeholder), primitive: ir.TypeString}, true
	}
	if noIDFallback {
		return pathSubstitution{}, false
	}
	info := resourceIDFieldInfo(r)
	if !info.found {
		return pathSubstitution{}, false
	}
	switch info.primitive {
	case ir.TypeString, ir.TypeInt, ir.TypeFloat, ir.TypeBool:
		return pathSubstitution{placeholder: placeholder, attr: info.attr, field: info.field, primitive: info.primitive}, true
	}
	return pathSubstitution{}, false
}

// staticPathValue derives a deterministic static value for a path placeholder
// from its declared parameter schema, in priority order: const, then default,
// then the first enum value. It returns ok=false when the parameter is absent
// or declares none of these. The value is used to wire shared path segments
// that are not resource attributes — e.g. Linode's {apiVersion} (enum
// ["v4","v4beta"]) — choosing the stable, conventionally-first enum value.
func staticPathValue(pathParams []ir.ParamIR, placeholder string) (string, bool) {
	for _, p := range pathParams {
		if p.Name != placeholder {
			continue
		}
		s := p.Schema
		if s.Const != nil {
			if v := anyStringValue(*s.Const); v != "" {
				return v, true
			}
		}
		if s.Default != nil {
			if v := anyStringValue(*s.Default); v != "" {
				return v, true
			}
		}
		if len(s.EnumValues) > 0 {
			if v := anyStringValue(s.EnumValues[0]); v != "" {
				return v, true
			}
		}
		return "", false
	}
	return "", false
}

// pathValueChoices returns the enum values of a path parameter that has no
// const or default value, which staticPathValue prefers.
func pathValueChoices(pathParams []ir.ParamIR, placeholder string) []string {
	i := slices.IndexFunc(pathParams, func(p ir.ParamIR) bool { return p.Name == placeholder })
	if i < 0 || pathParams[i].Schema.Const != nil || pathParams[i].Schema.Default != nil {
		return nil
	}
	var choices []string
	for _, v := range pathParams[i].Schema.EnumValues {
		choices = append(choices, anyStringValue(v))
	}
	return choices
}

// enumEquivalentAttribute finds the unique Required string attribute whose
// enum values are exactly the placeholder's path-parameter enum set. The
// motivating case is gigavuecore's notif_meta_config: the instance path
// /notification/event/notifMetaConfig/{notifType}/{taskId} declares
// notifType with enum [instant, batch, trap] while the request body's
// Required `type` attribute carries the same enum — the placeholder cannot
// name-match (notifType vs type) and must not be statically pinned, so the
// practitioner's `type` configuration is the only correct source for the
// segment. Ambiguity (zero or multiple matching attributes) resolves to
// ok=false so the remaining fallbacks decide.
func enumEquivalentAttribute(r ir.ResourceIR, pathParams []ir.ParamIR, placeholder string) (ir.AttributeIR, bool) {
	var paramEnum []any
	for _, p := range pathParams {
		if p.Name == placeholder {
			paramEnum = p.Schema.EnumValues
			break
		}
	}
	if len(paramEnum) == 0 {
		return ir.AttributeIR{}, false
	}
	var match ir.AttributeIR
	matches := 0
	for _, attr := range r.Schema.Attributes {
		if !attr.Required || attr.Schema.Type != ir.TypeString || !schema.IsPrimitiveSchema(attr.Schema) {
			continue
		}
		if !sameStringEnumSet(attr.Schema.EnumValues, paramEnum) {
			continue
		}
		matches++
		if matches > 1 {
			return ir.AttributeIR{}, false
		}
		match = attr
	}
	if matches != 1 {
		return ir.AttributeIR{}, false
	}
	return match, true
}

// sameStringEnumSet reports whether two enum value slices contain exactly the
// same string members, ignoring order. Non-string members in either slice
// make the sets unequal (order-insensitive equality, not subset).
func sameStringEnumSet(a, b []any) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	set := make(map[string]struct{}, len(a))
	for _, v := range a {
		s, ok := v.(string)
		if !ok {
			return false
		}
		set[s] = struct{}{}
	}
	for _, v := range b {
		s, ok := v.(string)
		if !ok {
			return false
		}
		if _, exists := set[s]; !exists {
			return false
		}
	}
	return true
}

// anyStringValue renders a schema const/default/enum value of any primitive
// type as a string suitable for path substitution. Non-string scalars are
// formatted with %v; empty strings are ignored (return "") so a default of ""
// does not produce a degenerate path segment.
func anyStringValue(v any) string {
	switch t := v.(type) {
	case string:
		return t
	default:
		if t == nil {
			return ""
		}
		return fmt.Sprintf("%v", t)
	}
}

// uidPlaceholder reports whether a path placeholder names a UID-shaped
// identifier: "uid", "UID", "folder_uid", "library_element_uid", ...
func uidPlaceholder(placeholder string) bool {
	lower := strings.ToLower(placeholder)
	return lower == "uid" || strings.HasSuffix(lower, "_uid")
}

// uidAttribute returns the resource's `uid` attribute when it is a primitive
// string type. Used to fill UID-shaped path placeholders that no attribute
// matches by name.
func uidAttribute(r ir.ResourceIR) (ir.AttributeIR, bool) {
	for _, attr := range r.Schema.Attributes {
		if attr.Name == "uid" && attr.Schema.Type == ir.TypeString && schema.IsPrimitiveSchema(attr.Schema) {
			return attr, true
		}
	}
	return ir.AttributeIR{}, false
}

// httpMethodExpr returns the net/http method constant for a recognized HTTP
// method, falling back to a string literal for uncommon verbs.
func httpMethodExpr(method string) ast.Expr {
	switch method {
	case "GET":
		return astgen.QualExpr("http", "MethodGet")
	case "POST":
		return astgen.QualExpr("http", "MethodPost")
	case "PUT":
		return astgen.QualExpr("http", "MethodPut")
	case "PATCH":
		return astgen.QualExpr("http", "MethodPatch")
	case "DELETE":
		return astgen.QualExpr("http", "MethodDelete")
	case "HEAD":
		return astgen.QualExpr("http", "MethodHead")
	}
	return astgen.Lit(method)
}

// addErrorStmt emits resp.Diagnostics.AddError(summary, detail).
func addErrorStmt(summary string, detail ast.Expr) ast.Stmt {
	return astgen.ExprStmt(astgen.Call(
		astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "AddError"),
		astgen.Lit(summary),
		detail,
	))
}

// addWarningStmt emits resp.Diagnostics.AddWarning(summary, detail). It is
// used for honest, non-fatal signals — e.g. a declared security scheme that
// exposes provider config attributes but has no generated interceptor, so a
// practitioner who configures it is not silently left unauthenticated.
func addWarningStmt(summary string, detail ast.Expr) ast.Stmt {
	return astgen.ExprStmt(astgen.Call(
		astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "AddWarning"),
		astgen.Lit(summary),
		detail,
	))
}

// addErrorfStmt emits resp.Diagnostics.AddError(summary, fmt.Sprintf(format, err)).
func addErrorfStmt(summary, format string, arg ast.Expr) ast.Stmt {
	return addErrorStmt(summary, astgen.Call(
		astgen.QualExpr("fmt", "Sprintf"),
		astgen.Lit(format),
		arg,
	))
}

// errCheckStmt emits if err != nil { AddError(summary, fmt.Sprintf(format, err)); return }.
func errCheckStmt(summary, format string) ast.Stmt {
	return astgen.If(
		astgen.NotEqual(astgen.Ident("err"), astgen.Nil()),
		addErrorfStmt(summary, format, astgen.Ident("err")),
		astgen.Return(),
	)
}

// clientGuardStmt emits the fail-loud guard for a resource or data source used
// before the provider Configure method stored the API client on it. receiver is
// the generated method receiver identifier ("r" for resources, "d" for data
// sources), whose `client` field holds the configured API client.
func clientGuardStmt(receiver string) ast.Stmt {
	return astgen.If(
		astgen.Equal(astgen.Selector(astgen.Ident(receiver), "client"), astgen.Nil()),
		astgen.Block(
			addErrorStmt(
				"Client Not Configured",
				astgen.Lit("The API client was not set on the resource. The provider Configure method must run before resource operations; this is a bug in the generated provider."),
			),
			astgen.Return(),
		),
	)
}

// requestPathStmts emits the statements building reqPath from a path template,
// substituting each {placeholder} with the URL-path-escaped value of the planned
// model field. PathEscape ensures a value containing reserved characters
// (e.g. a name with a space or "/") is encoded as a single path segment rather
// than producing a malformed URL or spurious extra segments. A placeholder with
// a transform rewrites the attribute value before escaping — innermost, so the
// rewrite applies to the raw value ("1/1/c4" → "1_1_c4") and the escape then
// encodes the rewritten form rather than percent-encoding the characters the
// transform was about to remove.
func requestPathStmts(op crudOperationPlan, modelVar string) []ast.Stmt {
	stmts := make([]ast.Stmt, 0, 1+len(op.subs))
	stmts = append(stmts, astgen.AssignSingle(astgen.Ident("reqPath"), astgen.Lit(op.template)))
	for _, sub := range op.subs {
		var value ast.Expr = astgen.Call(astgen.QualExpr("url", "PathEscape"), pathTransformExpr(pathValueExpr(modelVar, sub), sub.transform))
		if sub.prefix != "" {
			value = astgen.Binary(astgen.Lit(sub.prefix), token.ADD, value)
		}
		stmts = append(stmts, astgen.AssignStmt(
			[]ast.Expr{astgen.Ident("reqPath")},
			[]ast.Expr{astgen.Call(
				astgen.QualExpr("strings", "ReplaceAll"),
				astgen.Ident("reqPath"),
				astgen.Lit("{"+sub.placeholder+"}"),
				value,
			)},
			token.ASSIGN,
		))
	}
	return stmts
}

// pathTransformExpr wraps a path-substitution value expression with the named
// transform, or returns it unchanged when no transform is configured.
func pathTransformExpr(value ast.Expr, transform string) ast.Expr {
	switch transform {
	case "slash_to_underscore":
		return astgen.Call(
			astgen.QualExpr("strings", "ReplaceAll"),
			value,
			astgen.Lit("/"),
			astgen.Lit("_"),
		)
	default:
		return value
	}
}

// requestQueryStmts emits the statements that encode the operation's query
// parameters onto the request URL from the model variable. It returns nil when
// the operation has no query parameters, so bodiless/path-only requests emit no
// url.Values code and the net/url import stays unused.
func requestQueryStmts(op crudOperationPlan, modelVar string) []ast.Stmt {
	if len(op.queryParams) == 0 {
		return nil
	}
	stmts := make([]ast.Stmt, 0, 2+len(op.queryParams))
	stmts = append(stmts, astgen.AssignSingle(
		astgen.Ident("query"),
		astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("httpReq"), "URL"), "Query")),
	))
	for _, p := range op.queryParams {
		stmts = append(stmts, paramSetStmts(p, modelVar, astgen.Ident("query"))...)
	}
	stmts = append(stmts, astgen.AssignStmt(
		[]ast.Expr{astgen.Selector(astgen.Selector(astgen.Ident("httpReq"), "URL"), "RawQuery")},
		[]ast.Expr{astgen.Call(astgen.Selector(astgen.Ident("query"), "Encode"))},
		token.ASSIGN,
	))
	return stmts
}

// requestHeaderStmts emits the statements that set the operation's header
// parameters on the request from the model variable. It returns nil when the
// operation has no header parameters.
func requestHeaderStmts(op crudOperationPlan, modelVar string) []ast.Stmt {
	if len(op.headerParams) == 0 {
		return nil
	}
	stmts := make([]ast.Stmt, 0, len(op.headerParams))
	for _, p := range op.headerParams {
		setCall := astgen.Call(
			astgen.Selector(astgen.Selector(astgen.Ident("httpReq"), "Header"), "Set"),
			astgen.Lit(p.name),
			paramValueExpr(modelVar, p),
		)
		stmts = append(stmts, gateParamStmts(p, modelVar, astgen.ExprStmt(setCall))...)
	}
	return stmts
}

// requestCookieStmts emits the statements that add the operation's cookie
// parameters to the request from the model variable. Each cookie is added via
// httpReq.AddCookie, which serializes it onto the Cookie header as
// "name=value". It returns nil when the operation has no cookie parameters.
func requestCookieStmts(op crudOperationPlan, modelVar string) []ast.Stmt {
	if len(op.cookieParams) == 0 {
		return nil
	}
	stmts := make([]ast.Stmt, 0, len(op.cookieParams))
	for _, p := range op.cookieParams {
		addCall := astgen.Call(
			astgen.Selector(astgen.Ident("httpReq"), "AddCookie"),
			astgen.UnaryPtr(astgen.CompositeLit(
				astgen.QualExpr("http", "Cookie"),
				astgen.KeyValue("Name", astgen.Lit(p.name)),
				astgen.KeyValue("Value", paramValueExpr(modelVar, p)),
			)),
		)
		stmts = append(stmts, gateParamStmts(p, modelVar, astgen.ExprStmt(addCall))...)
	}
	return stmts
}

// pathValueExpr returns the expression rendering a path substitution's value
// as a string. A static literal (e.g. a path-versioning segment like "v4") is
// emitted directly; otherwise the substitution's model field is rendered.
func pathValueExpr(modelVar string, sub pathSubstitution) ast.Expr {
	if sub.literal != "" {
		return astgen.Lit(sub.literal)
	}
	return modelFieldStringExpr(modelVar, sub.field, sub.primitive)
}

// paramValueExpr returns the expression rendering a query/header parameter's
// model field as a string for the request.
func paramValueExpr(modelVar string, p paramSubstitution) ast.Expr {
	return modelFieldStringExpr(modelVar, p.field, p.primitive)
}

// gateParamStmts returns stmts as-is when p is required, or wrapped in a check
// that its model field has a value when p is optional. An unset optional
// parameter is omitted from the request entirely rather than sent as the
// zero-value empty string, which the API may reject or misinterpret. Unset is
// null, or unknown: an Optional+Computed attribute that the practitioner leaves
// out is unknown when the resource is created. A configuration (config) has no
// unknown values when a request is sent.
func gateParamStmts(p paramSubstitution, modelVar string, stmts ...ast.Stmt) []ast.Stmt {
	if p.required {
		return stmts
	}
	sel := astgen.Selector(astgen.Ident(modelVar), p.field)
	var known ast.Expr = astgen.Unary(token.NOT, astgen.Call(astgen.Selector(sel, "IsNull")))
	if modelVar != "config" {
		known = astgen.Binary(known, token.LAND, astgen.Unary(token.NOT, astgen.Call(astgen.Selector(sel, "IsUnknown"))))
	}
	return []ast.Stmt{astgen.If(known, stmts...)}
}

// scalarValueExpr renders an expression denoting a typed framework scalar
// value as a string, formatting non-string primitives via strconv so the result
// can be substituted into a path or serialized into a query string or header.
// It is the shared core for model fields (modelFieldStringExpr) and collection
// elements (elementValueExpr): sel is the expression denoting the value — a
// model field selector, or a range element identifier after a type assertion.
func scalarValueExpr(sel ast.Expr, primitive ir.PrimitiveType) ast.Expr {
	switch primitive {
	case ir.TypeInt:
		return astgen.Call(astgen.QualExpr("strconv", "FormatInt"), astgen.Call(astgen.Selector(sel, "ValueInt64")), astgen.IntLit(10))
	case ir.TypeFloat:
		return astgen.Call(astgen.QualExpr("strconv", "FormatFloat"), astgen.Call(astgen.Selector(sel, "ValueFloat64")), astgen.BasicLit(token.CHAR, "'f'"), astgen.IntLit(-1), astgen.IntLit(64))
	case ir.TypeBool:
		return astgen.Call(astgen.QualExpr("strconv", "FormatBool"), astgen.Call(astgen.Selector(sel, "ValueBool")))
	default:
		return astgen.Call(astgen.Selector(sel, "ValueString"))
	}
}

// modelFieldStringExpr renders a typed model field as a string, formatting
// non-string primitives via strconv so they can be substituted into a path or
// serialized into a query string or header.
func modelFieldStringExpr(modelVar, field string, primitive ir.PrimitiveType) ast.Expr {
	return scalarValueExpr(astgen.Selector(astgen.Ident(modelVar), field), primitive)
}

// elementValueExpr renders a collection element as a string for a repeated query
// value. types.List.Elements() returns []attr.Value, whose static type has no
// ValueString/ValueInt64/... accessor, so the element is type-asserted to the
// concrete scalar framework type (matching the List's ElementType) before
// formatting via scalarValueExpr. elemVar is the range variable identifier.
func elementValueExpr(elemVar string, primitive ir.PrimitiveType) ast.Expr {
	var asserted ast.Expr
	switch primitive {
	case ir.TypeInt:
		asserted = astgen.TypeAssertExpr(astgen.Ident(elemVar), astgen.QualExpr("types", "Int64"))
	case ir.TypeFloat:
		asserted = astgen.TypeAssertExpr(astgen.Ident(elemVar), astgen.QualExpr("types", "Float64"))
	case ir.TypeBool:
		asserted = astgen.TypeAssertExpr(astgen.Ident(elemVar), astgen.QualExpr("types", "Bool"))
	default:
		asserted = astgen.TypeAssertExpr(astgen.Ident(elemVar), astgen.QualExpr("types", "String"))
	}
	return scalarValueExpr(asserted, primitive)
}

// paramSetStmts emits the statement(s) that serialize one query parameter onto a
// url.Values receiver from the model variable. A scalar parameter emits a single
// `receiver.Set(name, value)`; a collection parameter (an array query parameter
// modeled as a List attribute) emits a `for _, elem := range <modelVar>.<field>.
// Elements() { receiver.Add(name, elemValue) }` so each element is sent as a
// repeated query value (OpenAPI form style, explode: true → `?name=a&name=b`),
// unless its serialization joins the elements into one value (`?name=a,b`).
// An optional parameter is gated on its model field being non-null via
// gateParamStmts, so an unset parameter is omitted from the request rather than
// sent as a zero-value empty string.
func paramSetStmts(p paramSubstitution, modelVar string, receiver ast.Expr) []ast.Stmt {
	if p.objectStyle != "" {
		key := ast.Expr(astgen.Ident("key"))
		if p.objectStyle == "deepObject" {
			key = astgen.Binary(astgen.Binary(astgen.Lit(p.name+"["), token.ADD, key), token.ADD, astgen.Lit("]"))
		}
		return gateParamStmts(p, modelVar, astgen.RangeStmt(
			astgen.Ident("key"), astgen.Ident("value"), token.DEFINE,
			astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident(modelVar), p.field), "Elements")),
			astgen.Block(astgen.If(
				astgen.Unary(token.NOT, astgen.Call(astgen.Selector(astgen.Ident("value"), "IsNull"))),
				astgen.ExprStmt(astgen.Call(astgen.Selector(receiver, "Set"), key, elementValueExpr("value", p.primitive))),
			)),
		))
	}
	if p.collection && p.separator != "" {
		return []ast.Stmt{joinedParamSetStmt(p, modelVar, receiver)}
	}
	if p.collection {
		fieldSel := astgen.Selector(astgen.Ident(modelVar), p.field)
		addCall := astgen.Call(
			astgen.Selector(receiver, "Add"),
			astgen.Lit(p.name),
			elementValueExpr("elem", p.primitive),
		)
		loop := astgen.RangeStmt(
			astgen.Ident("_"),
			astgen.Ident("elem"),
			token.DEFINE,
			astgen.Call(astgen.Selector(fieldSel, "Elements")),
			astgen.Block(astgen.ExprStmt(addCall)),
		)
		return gateParamStmts(p, modelVar, loop)
	}
	setCall := astgen.Call(
		astgen.Selector(receiver, "Set"),
		astgen.Lit(p.name),
		paramValueExpr(modelVar, p),
	)
	return gateParamStmts(p, modelVar, astgen.ExprStmt(setCall))
}

// joinedParamSetStmt emits the statement that serializes an array query
// parameter as one value, with its elements joined by p.separator:
//
//	if elems := <modelVar>.<field>.Elements(); len(elems) > 0 {
//		joined := ""
//		for i, elem := range elems {
//			if i > 0 {
//				joined += ","
//			}
//			joined += elem.(types.String).ValueString()
//		}
//		query.Set("ids", joined)
//	}
//
// A null or empty list has no elements, so the parameter is then omitted.
func joinedParamSetStmt(p paramSubstitution, modelVar string, receiver ast.Expr) ast.Stmt {
	elems, joined := astgen.Ident("elems"), astgen.Ident("joined")
	appendTo := func(value ast.Expr) ast.Stmt {
		return astgen.AssignStmt([]ast.Expr{joined}, []ast.Expr{value}, token.ADD_ASSIGN)
	}
	define := func(name, value ast.Expr) ast.Stmt {
		return astgen.AssignStmt([]ast.Expr{name}, []ast.Expr{value}, token.DEFINE)
	}
	stmt := astgen.If(
		astgen.Binary(astgen.Call(astgen.Ident("len"), elems), token.GTR, astgen.IntLit(0)),
		define(joined, astgen.Lit("")),
		astgen.RangeStmt(astgen.Ident("i"), astgen.Ident("elem"), token.DEFINE, elems, astgen.Block(
			astgen.If(astgen.Binary(astgen.Ident("i"), token.GTR, astgen.IntLit(0)), appendTo(astgen.Lit(p.separator))),
			appendTo(elementValueExpr("elem", p.primitive)),
		)),
		astgen.ExprStmt(astgen.Call(astgen.Selector(receiver, "Set"), astgen.Lit(p.name), joined)),
	)
	stmt.Init = define(elems, astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident(modelVar), p.field), "Elements")))
	return stmt
}

// sendRequestStmts emits the NewRequest + Do + status-check sequence for a
// wired operation. receiver is the generated method receiver identifier ("r"
// for resources, "d" for data sources) whose `client` field holds the API client.
// body is the request body expression (nil for bodiless requests). modelVar is
// the name of the model variable in scope (plan, state, or config) from which
// query and header parameter values are read. notFound, when non-nil, is
// emitted as the handler for an HTTP 404 response before the non-success check.
func sendRequestStmts(op crudOperationPlan, receiver, summary, modelVar string, body ast.Expr, notFound []ast.Stmt) []ast.Stmt {
	bodyArg := body
	if bodyArg == nil {
		bodyArg = astgen.Nil()
	}
	stmts := []ast.Stmt{
		astgen.Assign(
			[]ast.Expr{astgen.Ident("httpReq"), astgen.Ident("err")},
			[]ast.Expr{newRequestCall(receiver, op, bodyArg)},
		),
		errCheckStmt(summary, "Could not build request: %s"),
	}
	stmts = append(stmts, requestQueryStmts(op, modelVar)...)
	stmts = append(stmts, requestHeaderStmts(op, modelVar)...)
	stmts = append(stmts, conditionalHeaderStmts(op)...)
	stmts = append(stmts, requestCookieStmts(op, modelVar)...)
	if body != nil {
		// The request body media type. Gated on body != nil so bodiless requests
		// (Read/Delete) set no Content-Type. A multipart body sets the
		// Content-Type dynamically to formWriter.FormDataContentType() — the
		// boundary is generated at runtime and must be carried in the header.
		// The static path covers form (application/x-www-form-urlencoded), XML
		// (application/xml), and JSON (application/json, the default when
		// contentType is empty).
		if op.bodyEncoding == bodyMultipart {
			stmts = append(stmts, astgen.ExprStmt(astgen.Call(
				astgen.Selector(astgen.Selector(astgen.Ident("httpReq"), "Header"), "Set"),
				astgen.Lit("Content-Type"),
				astgen.Call(astgen.Selector(astgen.Ident("formWriter"), "FormDataContentType")),
			)))
		} else {
			contentType := "application/json"
			if op.contentType != "" {
				contentType = op.contentType
			}
			stmts = append(stmts, astgen.ExprStmt(astgen.Call(
				astgen.Selector(astgen.Selector(astgen.Ident("httpReq"), "Header"), "Set"),
				astgen.Lit("Content-Type"),
				astgen.Lit(contentType),
			)))
		}
	}
	stmts = append(stmts,
		astgen.Assign(
			[]ast.Expr{astgen.Ident("httpResp"), astgen.Ident("err")},
			[]ast.Expr{astgen.Call(
				astgen.Selector(astgen.Selector(astgen.Ident(receiver), "client"), "Do"),
				astgen.Ident("httpReq"),
			)},
		),
		errCheckStmt(summary, "Could not send request: %s"),
		astgen.Defer(astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("httpResp"), "Body"), "Close"))),
	)
	if len(notFound) > 0 {
		stmts = append(stmts, astgen.If(
			astgen.Equal(
				astgen.Selector(astgen.Ident("httpResp"), "StatusCode"),
				astgen.QualExpr("http", "StatusNotFound"),
			),
			notFound...,
		))
	}
	stmts = append(stmts, astgen.If(
		astgen.Unary(token.NOT, successCondition(op)),
		nonSuccessBlock(op, summary)...,
	))
	return stmts
}

// newRequestCall returns the <receiver>.client.NewRequest(...) call expression
// for a wired operation, passing client.WithSchemes(...) as a variadic request
// option when the operation declares a single security requirement (per-
// operation AND resolution), or
// client.WithSecurityAlternatives(...) when it declares several OR'd
// requirements. With neither (no security) the request inherits the client's
// global default. The scheme names are baked as string literals, sorted at
// generation time so the emitted call is deterministic.
func newRequestCall(receiver string, op crudOperationPlan, bodyArg ast.Expr) *ast.CallExpr {
	args := []ast.Expr{
		astgen.Ident("ctx"),
		httpMethodExpr(op.method),
		astgen.Ident("reqPath"),
		bodyArg,
	}
	if op.securitySchemesSet {
		schemeArgs := make([]ast.Expr, len(op.securitySchemes))
		for i, name := range op.securitySchemes {
			schemeArgs[i] = astgen.Lit(name)
		}
		args = append(args, astgen.Call(astgen.QualExpr("client", "WithSchemes"), schemeArgs...))
	} else if len(op.securityAlternatives) > 0 {
		args = append(args, astgen.Call(
			astgen.QualExpr("client", "WithSecurityAlternatives"),
			securityAlternativesArgs(op.securityAlternatives)...,
		))
	}
	return astgen.Call(
		astgen.Selector(astgen.Selector(astgen.Ident(receiver), "client"), "NewRequest"),
		args...,
	)
}

// successCondition returns the expression that is true when the response status
// is one of the operation's declared success codes. When the operation declares
// no success codes it falls back to the generic 2xx range, since
// the spec does not say which codes to expect.
func successCondition(op crudOperationPlan) ast.Expr {
	sc := op.successCodes
	if len(sc) == 0 {
		return astgen.Binary(
			astgen.Binary(astgen.Selector(astgen.Ident("httpResp"), "StatusCode"), token.GEQ, astgen.IntLit(200)),
			token.LAND,
			astgen.Binary(astgen.Selector(astgen.Ident("httpResp"), "StatusCode"), token.LSS, astgen.IntLit(300)),
		)
	}
	expr := astgen.Equal(astgen.Selector(astgen.Ident("httpResp"), "StatusCode"), astgen.IntLit(sc[0]))
	for _, code := range sc[1:] {
		expr = astgen.Binary(expr, token.LOR, astgen.Equal(astgen.Selector(astgen.Ident("httpResp"), "StatusCode"), astgen.IntLit(code)))
	}
	return expr
}

// nonSuccessBlock returns the statements emitted in the non-success branch: a
// per-status-code switch surfaced from the operation's ErrorMappings, where
// each mapped arm reports the spec-authored error description followed by the
// server's actual response payload (read via client.NewAPIError, so the
// practitioner sees e.g. the API's structured error codes rather than a bare
// "Invalid request. See errors payload for details"). The default arm falls
// through to the generic client.NewAPIError path. When no error mappings are
// declared the switch is omitted and the generic path runs directly. Codes are
// emitted in ascending order so generation stays deterministic.
func nonSuccessBlock(op crudOperationPlan, summary string) []ast.Stmt {
	generic := append(apiErrorDetailStmts(summary, ""), astgen.Return())
	codes := sortedErrorCodes(op.errorMappings)
	if len(codes) == 0 {
		return generic
	}
	clauses := make([]ast.Stmt, 0, len(codes)+1)
	for _, code := range codes {
		cc := astgen.CaseClause(astgen.IntLit(code))
		cc.Body = append(
			apiErrorDetailStmts(summary, op.errorMappings[code]),
			astgen.Return(),
		)
		clauses = append(clauses, cc)
	}
	defaultClause := &ast.CaseClause{List: nil, Body: generic}
	clauses = append(clauses, defaultClause)
	return []ast.Stmt{astgen.SwitchStmt(
		astgen.Selector(astgen.Ident("httpResp"), "StatusCode"),
		astgen.Block(clauses...),
	)}
}

// apiErrorDetailStmts emits the statements reading an error response body via
// client.NewAPIError and surfacing it as an AddError diagnostic. A non-empty
// description (typically the operation's mapped error description, e.g.
// "Invalid request. See errors payload for details") is prefixed to the
// rendered body, so the practitioner sees both the spec-authored meaning and
// the server's actual error payload; an empty description renders the
// APIError alone. Emitted as a helper because every mapped status-code arm
// and the unmapped default arm share this shape.
func apiErrorDetailStmts(summary, description string) []ast.Stmt {
	detail := ast.Expr(astgen.Call(astgen.Selector(astgen.Ident("apiErr"), "Error")))
	if description != "" {
		detail = astgen.Call(
			astgen.QualExpr("fmt", "Sprintf"),
			astgen.Lit(strings.ReplaceAll(description, "%", "%%")+": %s"),
			astgen.Call(astgen.Selector(astgen.Ident("apiErr"), "Error")),
		)
	}
	return []ast.Stmt{
		astgen.Assign(
			[]ast.Expr{astgen.Ident("apiErr"), astgen.Ident("err")},
			[]ast.Expr{astgen.Call(astgen.QualExpr("client", "NewAPIError"), astgen.Ident("httpResp"))},
		),
		errCheckStmt(summary, "Could not read error response: %s"),
		addErrorStmt(summary, detail),
	}
}

// sortedErrorCodes returns the keys of an error-mappings map in ascending
// order, so generated per-code switches are deterministic.
func sortedErrorCodes(m map[int]string) []int {
	if len(m) == 0 {
		return nil
	}
	codes := make([]int, 0, len(m))
	for code := range m {
		codes = append(codes, code)
	}
	sort.Ints(codes)
	return codes
}

// stateSetStmt emits resp.Diagnostics.Append(resp.State.Set(ctx, &model)...).
func stateSetStmt(modelVar string) ast.Stmt {
	return astgen.ExprStmt(astgen.Call(
		astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "Append"),
		astgen.Ellipsis(astgen.Call(
			astgen.Selector(astgen.Selector(astgen.Ident("resp"), "State"), "Set"),
			astgen.Ident("ctx"),
			astgen.UnaryPtr(astgen.Ident(modelVar)),
		)),
	))
}

// identitySetStmts emits statements that populate resp.Identity from the model
// after a wired Create/Read/Update, so a managed resource that implements
// ResourceWithIdentity (paired with a list resource for terraform query) returns
// the identity data the framework requires. Without it the framework rejects the
// response with "Missing Resource Identity After Create/Read". Each identity
// attribute is sourced from the model field whose wire name matches the identity
// attribute's wire name (falling back to the attribute name), so the identity
// reflects the resource's actual identifier as decoded from the response. The
// identity is immutable, so Read/Update re-derive it from the same model field.
// Returns nil when the resource has no identity schema, so inferred resources
// without identity are unaffected.
func identitySetStmts(r ir.ResourceIR, summary, modelVar string) []ast.Stmt {
	if !resourceHasIdentity(r) {
		return nil
	}
	var stmts []ast.Stmt
	for _, idAttr := range r.IdentitySchema.Attributes {
		field := identityModelField(r, idAttr)
		if field == "" {
			// No model field carries this identity value. Fail loud at runtime
			// rather than silently returning a null identity the framework
			// rejects with an opaque "no resource identity data" error.
			stmts = append(stmts,
				addErrorStmt(summary, astgen.Lit(fmt.Sprintf(
					"No model attribute matches identity attribute %q, so the resource identity cannot be set.", idAttr.Name))),
				astgen.Return(),
			)
			return stmts
		}
		stmts = append(stmts, astgen.ExprStmt(astgen.Call(
			astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "Append"),
			astgen.Ellipsis(astgen.Call(
				astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Identity"), "SetAttribute"),
				astgen.Ident("ctx"),
				astgen.Call(astgen.QualExpr("path", "Root"), astgen.Lit(idAttr.Name)),
				astgen.Selector(astgen.Ident(modelVar), field),
			)),
		)))
	}
	return stmts
}

// IsFixedIdentity reports whether an identity attribute stands for a path
// parameter that has the same value in every request of the resource, such as
// an API version. It does not tell objects apart, and no attribute of the
// resource has the value.
func IsFixedIdentity(r ir.ResourceIR, idAttr ir.AttributeIR) bool {
	if idAttr.PathPlaceholder == "" || identityModelField(r, idAttr) != "" {
		return false
	}
	_, fixed := staticPathValue(r.CRUDMapping.Read.PathParams, idAttr.PathPlaceholder)
	return fixed
}

// identityModelField returns the Go model field name carrying the value for an
// identity attribute, matched by wire name (the JSON property name the identity
// was derived from) and falling back to the sanitized attribute name. Returns
// "" when no model attribute matches, which identitySetStmts surfaces as a
// runtime diagnostic.
func identityModelField(r ir.ResourceIR, idAttr ir.AttributeIR) string {
	match := func(want string) string {
		if want == "" {
			return ""
		}
		for _, attr := range r.Schema.Attributes {
			if schema.SkipAttrForModel(attr) {
				continue
			}
			if attr.WireName == want || attr.Name == want {
				return naming.GoFieldName(attr.Name)
			}
		}
		return ""
	}
	if idAttr.PathPlaceholder != "" {
		// The resource's attribute for a parent path parameter can have
		// another name, when its own ID has that one.
		if sub, ok := placeholderAttributeSubstitution(r.Schema.Attributes, idAttr.PathPlaceholder); ok {
			return sub.field
		}
	}
	if field := match(idAttr.WireName); field != "" {
		return field
	}
	if field := match(idAttr.Name); field != "" {
		return field
	}
	return identityPathParamField(r, idAttr)
}

// identityPathParamField resolves the model field that fills the instance-path
// placeholder an identity attribute names. A list resource's identity
// attributes come from the instance path's templated segments (e.g.
// {portId}), but the managed resource's schema attribute for that same value
// may carry a different name (port_filter's {portId} is the resource's `port`
// ID attribute). The request-path builders already resolve every placeholder
// to the model field that fills it, so resolving the identity attribute
// through the same substitution keeps the identity in lockstep with the
// request path — the identity value is, by construction, the value the
// provider sends in the URL. Read is consulted first (identity is re-derived
// on every wired operation, and Read is always present for an identity-bearing
// resource), then Update and Delete for resources whose Read is unwired.
// Static placeholders (sub.literal, e.g. a pinned {apiVersion}) have no model
// field and resolve to "", leaving identitySetStmts' fail-loud error in place.
func identityPathParamField(r ir.ResourceIR, idAttr ir.AttributeIR) string {
	ops := []ir.OperationMappingIR{r.CRUDMapping.Read}
	if r.CRUDMapping.Update != nil {
		ops = append(ops, *r.CRUDMapping.Update)
	}
	ops = append(ops, r.CRUDMapping.Delete)
	for _, op := range ops {
		for _, candidate := range []string{idAttr.WireName, idAttr.Name} {
			if candidate == "" {
				continue
			}
			// A parent's path parameter is never the resource's own ID.
			sub, ok := resolvePathSubstitution(r, candidate, idAttr.PathPlaceholder != "", op.PathParams, op.PathBindings)
			if ok && sub.field != "" {
				return sub.field
			}
		}
	}
	return ""
}

// requestBodyStmts returns the statements that build a wired create/update
// request body and the body reader expression passed to sendRequestStmts. The
// encoding is selected by planOperation from the request body media type: a
// formData body is application/x-www-form-urlencoded (url.Values) or
// multipart/form-data (mime/multipart, when a binary param is present);
// otherwise the body is JSON (modelToJSONMap + json.Marshal) or XML (mapToXML).
// The paths are mutually exclusive: an operation declares either a JSON/XML
// request body or formData parameters, never both.
func requestBodyStmts(op crudOperationPlan, summary, modelVar string, bodyOmitKeys []string) ([]ast.Stmt, ast.Expr) {
	switch op.bodyEncoding {
	case bodyForm:
		return formBodyStmts(op, modelVar)
	case bodyMultipart:
		return multipartBodyStmts(op, summary, modelVar)
	case bodyXML:
		return xmlBodyStmts(op, summary, modelVar, bodyOmitKeys)
	default: // bodyJSON
		return jsonBodyStmts(op, summary, modelVar, bodyOmitKeys)
	}
}

// jsonBodyStmts builds a JSON request body from the model: modelToJSONMap
// converts the typed model to a map, json.Marshal encodes it, and bytes.NewReader
// wraps the encoded payload as the request body reader. bodyOmitKeys names
// top-level keys to delete from the map before marshaling; a resource's
// operation lists what its body must not have in bodyOmit instead.
func jsonBodyStmts(op crudOperationPlan, summary, modelVar string, bodyOmitKeys []string) ([]ast.Stmt, ast.Expr) {
	stmts := make([]ast.Stmt, 0, len(bodyOmitKeys)+4)
	stmts = append(stmts,
		astgen.Assign(
			[]ast.Expr{astgen.Ident("body"), astgen.Ident("err")},
			[]ast.Expr{astgen.Call(astgen.Ident("modelToJSONMap"), astgen.UnaryPtr(astgen.Ident(modelVar)))},
		),
		errCheckStmt(summary, "Could not build request body: %s"),
	)
	for _, key := range bodyOmitKeys {
		stmts = append(stmts, astgen.ExprStmt(astgen.Call(astgen.Ident("delete"), astgen.Ident("body"), astgen.Lit(key))))
	}
	stmts = append(stmts, omitFromBodyStmt(op.bodyOmit)...)
	stmts = append(stmts, bodyConstantStmts(op)...)
	stmts = append(stmts,
		astgen.Assign(
			[]ast.Expr{astgen.Ident("payload"), astgen.Ident("err")},
			[]ast.Expr{astgen.Call(astgen.QualExpr("json", "Marshal"), astgen.Ident("body"))},
		),
		errCheckStmt(summary, "Could not encode request body: %s"),
	)
	body := astgen.Call(astgen.QualExpr("bytes", "NewReader"), astgen.Ident("payload"))
	return stmts, body
}

// bodyConstantStmts sets the properties that the body has whatever the model
// says (OperationMappingIR.BodyConstants).
func bodyConstantStmts(op crudOperationPlan) []ast.Stmt {
	stmts := make([]ast.Stmt, 0, len(op.bodyConstants))
	for _, name := range slices.Sorted(maps.Keys(op.bodyConstants)) {
		stmts = append(stmts, astgen.AssignStmt(
			[]ast.Expr{&ast.IndexExpr{X: astgen.Ident("body"), Index: astgen.Lit(name)}},
			[]ast.Expr{astgen.Lit(op.bodyConstants[name])},
			token.ASSIGN,
		))
	}
	return stmts
}

// formBodyStmts builds an application/x-www-form-urlencoded request body from
// the operation's formData parameters: a url.Values populated with form.Set for
// each resolved schema attribute and encoded, then wrapped with
// strings.NewReader as the request body reader. Unlike the JSON path, form
// encoding cannot fail, so no error check (and no summary) follows the build.
func formBodyStmts(op crudOperationPlan, modelVar string) ([]ast.Stmt, ast.Expr) {
	stmts := make([]ast.Stmt, 0, 2+len(op.formDataParams))
	stmts = append(stmts, astgen.AssignSingle(
		astgen.Ident("form"),
		astgen.CompositeLit(astgen.QualExpr("url", "Values")),
	))
	for _, p := range op.formDataParams {
		setCall := astgen.Call(
			astgen.Selector(astgen.Ident("form"), "Set"),
			astgen.Lit(p.name),
			paramValueExpr(modelVar, p),
		)
		stmts = append(stmts, gateParamStmts(p, modelVar, astgen.ExprStmt(setCall))...)
	}
	stmts = append(stmts, astgen.AssignSingle(
		astgen.Ident("payload"),
		astgen.Call(astgen.Selector(astgen.Ident("form"), "Encode")),
	))
	body := astgen.Call(astgen.QualExpr("strings", "NewReader"), astgen.Ident("payload"))
	return stmts, body
}

// multipartBodyStmts builds a multipart/form-data request body from the
// operation's formData parameters via mime/multipart.NewWriter. Each
// non-binary parameter is written as a text field (formWriter.WriteField); for
// a binary one (OpenAPI format: binary), the model field holds the path of the
// file that addUpload adds. The writer is left in scope as the `formWriter`
// variable so sendRequestStmts can set the Content-Type to
// writer.FormDataContentType() (the boundary is generated at runtime). The body
// reader is &buf (*bytes.Buffer implements io.Reader). Errors are surfaced as
// diagnostics and return the method.
func multipartBodyStmts(op crudOperationPlan, summary, modelVar string) ([]ast.Stmt, ast.Expr) {
	stmts := make([]ast.Stmt, 0, 3+5*len(op.formDataParams))
	// Declare the multipart body buffer and a writer over it. The writer stays
	// in scope as `formWriter` so sendRequestStmts can read its
	// FormDataContentType() for the request Content-Type (the boundary is
	// generated at runtime and must be carried in the header).
	stmts = append(stmts,
		astgen.DeclStmt(astgen.VarDeclGen(astgen.VarSpec(
			"buf",
			astgen.QualExpr("bytes", "Buffer"),
			nil,
		))),
		astgen.AssignSingle(
			astgen.Ident("formWriter"),
			astgen.Call(astgen.QualExpr("multipart", "NewWriter"), astgen.UnaryPtr(astgen.Ident("buf"))),
		),
	)
	for _, p := range op.formDataParams {
		var inner []ast.Stmt
		if p.binary {
			// The model field has the path of the file.
			inner = append(inner, returnOnErrStmt(
				astgen.Call(astgen.Ident("addUpload"), astgen.Ident("formWriter"), astgen.Lit(p.name), paramValueExpr(modelVar, p)),
				summary, "Could not add the file to the request: %s", false,
			))
		} else {
			// Non-binary parameter: write it as a text field.
			inner = append(inner, astgen.ExprStmt(astgen.Call(
				astgen.Selector(astgen.Ident("formWriter"), "WriteField"),
				astgen.Lit(p.name),
				paramValueExpr(modelVar, p),
			)))
		}
		// An optional formData parameter is omitted from the body entirely when
		// unset (its model field is null) rather than written as an empty field.
		stmts = append(stmts, gateParamStmts(p, modelVar, inner...)...)
	}
	// Finalize the multipart body; a failure to close the writer leaves an
	// incomplete body, so it is error-checked like the other steps.
	stmts = append(stmts, &ast.IfStmt{
		Init: astgen.AssignSingle(
			astgen.Ident("err"),
			astgen.Call(astgen.Selector(astgen.Ident("formWriter"), "Close")),
		),
		Cond: astgen.NotEqual(astgen.Ident("err"), astgen.Nil()),
		Body: astgen.Block(
			addErrorfStmt(summary, "Could not finalize request body: %s", astgen.Ident("err")),
			astgen.Return(),
		),
	})
	// The buffer address is the body reader (*bytes.Buffer implements io.Reader)
	// and carries the multipart boundary.
	body := astgen.UnaryPtr(astgen.Ident("buf"))
	return stmts, body
}

// xmlBodyStmts builds an application/xml request body from the model: the typed
// model is converted to a JSON-ready map (modelToJSONMap, reused so the same
// field-name/null-omission rules apply), then mapToXML encodes it wrapped in the
// resource's XML root element with deterministic sorted child order. The
// encoded payload is wrapped with bytes.NewReader as the request body reader.
func xmlBodyStmts(op crudOperationPlan, summary, modelVar string, bodyOmitKeys []string) ([]ast.Stmt, ast.Expr) {
	stmts := make([]ast.Stmt, 0, len(bodyOmitKeys)+4)
	stmts = append(stmts,
		astgen.Assign(
			[]ast.Expr{astgen.Ident("body"), astgen.Ident("err")},
			[]ast.Expr{astgen.Call(astgen.Ident("modelToJSONMap"), astgen.UnaryPtr(astgen.Ident(modelVar)))},
		),
		errCheckStmt(summary, "Could not build request body: %s"),
	)
	for _, key := range bodyOmitKeys {
		stmts = append(stmts, astgen.ExprStmt(astgen.Call(astgen.Ident("delete"), astgen.Ident("body"), astgen.Lit(key))))
	}
	stmts = append(stmts, omitFromBodyStmt(op.bodyOmit)...)
	stmts = append(stmts, bodyConstantStmts(op)...)
	stmts = append(stmts,
		astgen.Assign(
			[]ast.Expr{astgen.Ident("payload"), astgen.Ident("err")},
			[]ast.Expr{astgen.Call(astgen.Ident("mapToXML"), astgen.Ident("body"), astgen.Lit(op.xmlRoot))},
		),
		errCheckStmt(summary, "Could not encode request body: %s"),
	)
	body := astgen.Call(astgen.QualExpr("bytes", "NewReader"), astgen.Ident("payload"))
	return stmts, body
}

// resourceTimeoutWiringNeedsTime reports whether any wired CRUD method will
// reference the time package through a timeout default (durationExpr renders
// configured durations as "N * time.Minute" etc.). The timeouts schema block
// and model field are emitted for any resource with configured timeouts, but
// the time import is only needed when a wired body actually wires one.
func resourceTimeoutWiringNeedsTime(r ir.ResourceIR, wiring resourceWiringPlan) bool {
	if !wiring.wired || r.Timeouts == nil {
		return false
	}
	if r.Timeouts.Create != nil || r.Timeouts.Read != nil || r.Timeouts.Delete != nil {
		return true
	}
	return r.Timeouts.Update != nil && wiring.update
}

// resourceTimeoutWiringStmts emits the timeout wiring for one CRUD operation:
// it reads the configured timeout in seconds from the model's timeouts block
// (falling back to the generator.yaml default) and bounds the remaining HTTP
// exchange with context.WithTimeout. Emitted only for wired operations with a
// configured timeout. modelVar is the plan or state variable whose
// Timeouts pointer carries the block value; op is the model struct field
// (Create/Read/Update/Delete). Without a block, the default always applies.
func resourceTimeoutWiringStmts(r ir.ResourceIR, modelVar, op string, defaultTimeout time.Duration) []ast.Stmt {
	block := astgen.Selector(astgen.Ident(modelVar), "Timeouts")
	field := astgen.Selector(block, op)
	stmts := []ast.Stmt{
		astgen.AssignSingle(astgen.Ident("timeout"), durationExpr(defaultTimeout)),
	}
	if r.HasTimeoutsBlock() {
		stmts = append(stmts, astgen.If(
			astgen.Binary(
				astgen.Binary(
					astgen.NotEqual(block, astgen.Nil()),
					token.LAND,
					astgen.Unary(token.NOT, astgen.Call(astgen.Selector(field, "IsNull"))),
				),
				token.LAND,
				astgen.Unary(token.NOT, astgen.Call(astgen.Selector(field, "IsUnknown"))),
			),
			astgen.AssignStmt(
				[]ast.Expr{astgen.Ident("timeout")},
				[]ast.Expr{astgen.Binary(
					astgen.Call(astgen.QualExpr("time", "Duration"), astgen.Call(astgen.Selector(field, "ValueInt64"))),
					token.MUL,
					astgen.QualExpr("time", "Second"),
				)},
				token.ASSIGN,
			),
		))
	}
	return append(stmts,
		astgen.Assign(
			[]ast.Expr{astgen.Ident("ctx"), astgen.Ident("cancel")},
			[]ast.Expr{astgen.Call(
				astgen.QualExpr("context", "WithTimeout"),
				astgen.Ident("ctx"),
				astgen.Ident("timeout"),
			)},
		),
		astgen.Defer(astgen.Call(astgen.Ident("cancel"))),
	)
}

// resourceConfigureDecl returns the Configure method implementing
// resource.ResourceWithConfigure. It type-asserts the provider-configured data
// to the generated API client and stores it on the resource.
func resourceConfigureDecl(structName string) *ast.FuncDecl {
	return astgen.MethodDecl(
		"Configure", "r", astgen.StarExpr(astgen.Ident(structName)),
		astgen.Params(
			astgen.Field("_", astgen.QualExpr("context", "Context"), ""),
			astgen.Field("req", astgen.QualExpr("resource", "ConfigureRequest"), ""),
			astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("resource", "ConfigureResponse")), ""),
		),
		astgen.Results(),
		astgen.Block(
			astgen.If(
				astgen.Equal(astgen.Selector(astgen.Ident("req"), "ProviderData"), astgen.Nil()),
				astgen.Return(),
			),
			astgen.Assign(
				[]ast.Expr{astgen.Ident("c"), astgen.Ident("ok")},
				[]ast.Expr{astgen.TypeAssertExpr(
					astgen.Selector(astgen.Ident("req"), "ProviderData"),
					astgen.StarExpr(astgen.QualExpr("client", "Client")),
				)},
			),
			astgen.If(
				astgen.Unary(token.NOT, astgen.Ident("ok")),
				astgen.Block(
					addErrorStmt(
						"Unexpected Resource Configure Type",
						astgen.Call(
							astgen.QualExpr("fmt", "Sprintf"),
							astgen.Lit("Expected *client.Client, got: %T. Please report this issue to the provider developers."),
							astgen.Selector(astgen.Ident("req"), "ProviderData"),
						),
					),
					astgen.Return(),
				),
			),
			astgen.AssignStmt(
				[]ast.Expr{astgen.Selector(astgen.Ident("r"), "client")},
				[]ast.Expr{astgen.Ident("c")},
				token.ASSIGN,
			),
		),
	)
}
