// Package transformer maps normalized OpenAPI schemas to Terraform Plugin Framework
// representations used by the Eidos provider generator.
package transformer

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
)

// HTTPMethod is a normalized HTTP verb used by CRUD inference.
type HTTPMethod string

// HTTP method constants.
const (
	// MethodGet is the HTTP GET method.
	MethodGet HTTPMethod = "GET"
	// MethodPost is the HTTP POST method.
	MethodPost HTTPMethod = "POST"
	// MethodPut is the HTTP PUT method.
	MethodPut HTTPMethod = "PUT"
	// MethodPatch is the HTTP PATCH method.
	MethodPatch HTTPMethod = "PATCH"
	// MethodDelete is the HTTP DELETE method.
	MethodDelete HTTPMethod = "DELETE"
)

// Operation is a normalized OpenAPI path operation. Only the fields needed for
// CRUD and ID inference are retained; richer request/response metadata is left
// to later transformation stages.
type Operation struct {
	Method      HTTPMethod
	Path        string
	OperationID string
	// Summary and Description are the operation's OpenAPI summary and
	// description, carried so constructs derived from the operation after
	// grouping (e.g. a generate_datasource data source built from a resource's
	// read) can document themselves from it.
	Summary       string
	Description   string
	Parameters    []Parameter
	RequestBody   bool
	ResponseBody  bool
	RequestSchema *SchemaSpec
	// RequestMediaType is the request body's selected media type
	// ("application/json", "application/x-www-form-urlencoded",
	// "multipart/form-data", "application/xml", ...), chosen deterministically
	// (application/json preferred, else the first schema-bearing media type
	// lexicographically) from the request body's content map. Empty for bodiless
	// operations. Carried onto OperationMappingIR.MediaType so the generator emits
	// the matching body encoding.
	RequestMediaType string
	ResponseSchema   *SchemaSpec
	// ResponseEnvelope is the property name of a {data: ...} response envelope
	// that OperationsFromSpecWithDiagnostics unwrapped from ResponseSchema (e.g.
	// "data" for a response shaped {"data": <payload>}). It is empty when the
	// response is not enveloped. The generator reads it to unwrap the decoded
	// response body before applying it to the model, so the schema and the
	// response stay consistent after the envelope is flattened.
	ResponseEnvelope string
	// EnvelopedResponseSchema is the response schema before ResponseEnvelope was
	// unwrapped, or nil when there was no envelope. Pagination detection looks
	// in it for the metadata next to the payload.
	EnvelopedResponseSchema *SchemaSpec
	// ResponseHeaders holds response header names used for pagination/style detection.
	// It is populated from the successful response's headers by OperationsFromSpec.
	ResponseHeaders []string
	// Extensions holds OpenAPI extensions such as x-pagination.
	// It is populated from the parsed operation's extensions by OperationsFromSpec.
	Extensions map[string]any
}

// Parameter is a normalized OpenAPI operation parameter.
type Parameter struct {
	Name string
	In   string // path, query, header, cookie
	// Description is the OpenAPI `description` of the parameter, carried through
	// so the attributes derived from it (data source and list-resource config
	// inputs, action/ephemeral config params) can set
	// ir.AttributeIR.Description.
	Description string
	Required    bool
	// Deprecated records the OpenAPI `deprecated: true` flag so the attributes
	// derived from the parameter (data source and list-resource config inputs)
	// can carry a deprecation message.
	Deprecated bool
	// Schema is the schema of the parameter, with all references resolved. It
	// is nil if there is none, and for parameters that were not converted from
	// a specification.
	Schema *SchemaSpec
	// Type is the type of Schema.
	Type string
	// ItemsType is the scalar element type when Type is "array" (the `items`
	// type of an array parameter); empty for non-array parameters. Used to model
	// an array query parameter as a List of the element primitive so the
	// generator serializes one repeated query value per element.
	ItemsType string
	// Default is the default value the parameter's schema declares, or nil.
	Default any
	// Fixed is set when the schema has a const, a default or an enum. A path
	// parameter that no attribute supplies then has a value all the same.
	Fixed bool
	// Style is the OpenAPI 3.x serialization style of the parameter (e.g.
	// "form", "spaceDelimited", "pipeDelimited"); the v2 parser converts
	// collectionFormat to style. Empty means the default ("form" for query).
	// Together with explode it decides how an array query parameter is sent
	// (parser.QueryArraySeparator); a style that does not say how is surfaced
	// with a fail-loud warning. For an object query parameter it is the result
	// of parser.QueryObjectStyle.
	Style string
}

// IDKind classifies how a resource instance is identified.
type IDKind string

const (
	// IDSimple means the resource is identified by a single path parameter.
	IDSimple IDKind = "simple"
	// IDComposite means the resource is identified by multiple path parameters,
	// typically nested under a parent collection.
	IDComposite IDKind = "composite"
)

// IDInfo describes the identifier inferred from an instance path template.
type IDInfo struct {
	Kind           IDKind
	ParameterNames []string
	// OwnParameters are the parameters at the end of the path, which identify
	// the instance itself. The others identify what contains it. It is empty
	// for an object that exists once per parent (/buckets/{bucket}/policy).
	OwnParameters []string
	// AttributeName is the Terraform-style snake_case name of the attribute for
	// the one parameter that identifies the instance (e.g. "pet_id"). It is
	// empty when several do.
	AttributeName string
	// ImportFormat is a printf-style format used to parse composite import IDs.
	// For a simple ID it is "%s"; for two parameters it is "%s:%s", etc.
	ImportFormat string
}

// ResourceCRUD records the operations inferred for a single Terraform managed
// resource. At most one Update operation is preferred: PUT wins over PATCH
// when both are present, matching PROJECT_DESIGN.md Section 8.2.
type ResourceCRUD struct {
	Name           string
	CollectionPath string
	InstancePath   string
	Create         *Operation
	Read           *Operation
	Update         *Operation // preferred update operation
	FullUpdate     *Operation // PUT, if present
	PartialUpdate  *Operation // PATCH, if present
	Delete         *Operation
	List           *Operation
	ID             IDInfo
}

// Complete reports whether the group has the operations a managed resource
// cannot do without.
func (r ResourceCRUD) Complete() bool {
	return r.Create != nil && r.Read != nil && r.Delete != nil
}

// pathSegment is a single path component, either a static literal or a
// templated path parameter.
type pathSegment struct {
	Value   string
	IsParam bool
}

// pathKey is an internal grouping key that preserves the distinction between
// static and parameter segments.
type pathKey string

var (
	pathParamRe   = regexp.MustCompile(`^\{([^}:]+)(?::[^}]*)?\}$`)
	placeholderRe = regexp.MustCompile(`\{([^{}:]+)(?::[^{}]*)?\}`)
	// formatSuffixRe matches a response format at the end of a path
	// ("/calls/{sid}.json", "/calls.{format}"). It says nothing about which
	// object the path addresses.
	formatSuffixRe = regexp.MustCompile(`(?i)\.(?:json|xml|ya?ml|csv|html?|txt|\{[^{}]+\})$`)
)

// InferResourceCRUDWithDiagnostics groups the operations by the collection
// their paths belong to and finds the CRUD operations of each group. Whether a
// group is a managed resource (ResourceCRUD.Complete) depends only on which
// operations exist, never on the words in their paths or operationIds.
//
// When usePutAsCreate is true (the default for auto-generated providers), a
// group whose collection path has no POST, but whose instance path has a PUT,
// uses that PUT as its Create: an upsert. The same PUT remains the Update. A
// path that has GET, PUT and DELETE without being part of a collection
// (/buckets/{bucket}/policy) is such a group on its own.
//
// Two groups never have the same name: dedupCRUDByName renames one, and
// reports it when both are managed resources. The groups are sorted by name.
func InferResourceCRUDWithDiagnostics(pathOps map[string]map[HTTPMethod]Operation, usePutAsCreate bool, diags *diagnostics.Diagnostics) []ResourceCRUD {
	// Paths are visited in sorted order, so each group's paths are sorted too.
	groups := make(map[string][]string)
	for _, path := range sortedKeys(pathOps) {
		key := string(keyForSegments(prefixSegments(parsePath(path))))
		groups[key] = append(groups[key], path)
	}
	var complete, partial []ResourceCRUD
	for _, key := range sortedKeys(groups) {
		group := buildResourceCRUD(pathKey(key), groups[key], pathOps, usePutAsCreate, diags)
		if group.Complete() {
			complete = append(complete, group)
		} else {
			partial = append(partial, group)
		}
	}

	// Only complete groups become resources, so they choose their names first
	// and only their renames are worth reporting.
	byName := func(groups []ResourceCRUD) {
		sort.SliceStable(groups, func(i, j int) bool { return groups[i].Name < groups[j].Name })
	}
	byName(complete)
	byName(partial)
	taken := make(map[string]bool, len(groups))
	out := dedupCRUDByName(complete, taken, diags)
	out = append(out, dedupCRUDByName(partial, taken, nil)...)
	byName(out)
	return out
}

// PathShape returns path without the names of its parameters and without a
// response format, because neither decides which object a path addresses:
// "/users/{id}/keys.json" becomes "/users/{}/keys".
func PathShape(path string) string {
	return string(keyForSegments(parsePath(path)))
}

// crudCompleteness returns a count of the CRUD operations a group actually
// wires, used to prefer a fully-managed group over a same-named degenerate one
// during dedup.
func crudCompleteness(r ResourceCRUD) int {
	n := 0
	for _, op := range []*Operation{r.Create, r.Read, r.Update, r.Delete, r.List} {
		if op != nil {
			n++
		}
	}
	return n
}

// dedupCRUDByName resolves name collisions between CRUD groups, which are
// sorted by name. The group with the most operations keeps the colliding name
// (the first one on ties), unless it is taken already. Every other group is
// renamed with parent-segment qualification derived from its collection path
// (e.g. /apps/icap/profiles → "icap_profile") instead of being dropped: a drop
// removes an entire API area's managed-resource lifecycle from the generated
// provider, which no diagnostic can repair. Renames escalate to more path
// segments, then to the full snake-cased path, until the name is unique; each
// rename surfaces an Info diagnostic so the chosen type name is never a
// surprise. The names in use are added to taken.
func dedupCRUDByName(items []ResourceCRUD, taken map[string]bool, diags *diagnostics.Diagnostics) []ResourceCRUD {
	keepers := make(map[string]int, len(items))
	for i, it := range items {
		if taken[it.Name] {
			continue
		}
		if k, ok := keepers[it.Name]; !ok || crudCompleteness(it) > crudCompleteness(items[k]) {
			keepers[it.Name] = i
		}
	}
	for name := range keepers {
		taken[name] = true
	}
	for i := range items {
		if keeper, ok := keepers[items[i].Name]; !ok {
			renameCRUDGroup(&items[i], taken, nil, "")
		} else if keeper != i {
			renameCRUDGroup(&items[i], taken, diags, items[keeper].CollectionPath)
		}
	}
	return items
}

// renameCRUDGroup renames a CRUD group that lost a name collision to the first
// collision-free qualified name for its collection path and records an Info
// diagnostic. keptCollectionPath names the collection path of the group that
// kept the collided name, for the diagnostic text.
func renameCRUDGroup(g *ResourceCRUD, taken map[string]bool, diags *diagnostics.Diagnostics, keptCollectionPath string) {
	old := g.Name
	g.Name = qualifiedCRUDName(g.CollectionPath, g.Name, taken)
	taken[g.Name] = true
	if diags == nil {
		return
	}
	*diags = append(*diags, diagnostics.Diagnostic{
		Severity: diagnostics.Info,
		Summary:  fmt.Sprintf("resource name collision %q: CRUD group at %s renamed to %q", old, g.CollectionPath, g.Name),
		Detail: fmt.Sprintf(
			"Two OpenAPI path groups both infer the resource name %q; the group at %q keeps it (the more "+
				"complete CRUD, or the first on ties) and the group at %q is renamed with parent-segment "+
				"qualification so both generate managed resources instead of one being dropped. Use a "+
				"generator.yaml resource_override name to rename %q explicitly.",
			old, keptCollectionPath, g.CollectionPath, g.Name),
	})
}

// qualifiedCRUDName builds a collision-free name for a CRUD group whose base
// name (the singularized last static path segment) collides with another
// group's. Qualification escalates deterministically: first the parent static
// segment is prefixed, then earlier segments one at a time, and finally the
// full path (parameters included) is snake-cased into the name — unique because
// collection paths are. taken is mutated to include the returned name.
func qualifiedCRUDName(path, base string, taken map[string]bool) string {
	segs := parsePath(path)
	var static []string
	for _, s := range segs {
		if !s.IsParam {
			static = append(static, ToSnakeCase(s.Value))
		}
	}
	for k := 2; k <= len(static); k++ {
		parts := append([]string{}, static[len(static)-k:len(static)-1]...)
		candidate := strings.Join(append(parts, base), "_")
		if !taken[candidate] {
			return candidate
		}
	}
	// Identical static segments with different parameters (e.g.
	// /tenants/{a}/files vs /tenants/{b}/files): the full path is the only
	// remaining discriminator.
	all := make([]string, 0, len(segs))
	for _, s := range segs {
		all = append(all, ToSnakeCase(s.Value))
	}
	candidate := strings.Join(all, "_")
	if candidate == "" {
		candidate = base
	}
	for n, full := 2, candidate; taken[candidate]; n++ {
		candidate = fmt.Sprintf("%s_%d", full, n)
	}
	return candidate
}

// buildResourceCRUD finds the CRUD operations among the paths of one group:
// those of the collection itself (key) and those that extend it with nothing
// but parameters. paths is sorted.
func buildResourceCRUD(key pathKey, paths []string, pathOps map[string]map[HTTPMethod]Operation, usePutAsCreate bool, diags *diagnostics.Diagnostics) ResourceCRUD {
	var collection []string
	instances := make(map[string][]string)
	for _, p := range paths {
		if shape := keyForSegments(parsePath(p)); shape == key {
			collection = append(collection, p)
		} else {
			instances[string(shape)] = append(instances[string(shape)], p)
		}
	}

	// Several paths have one shape when they name a parameter differently or
	// only differ in their response format.
	find := func(paths []string, method HTTPMethod) *Operation {
		for _, p := range paths {
			if op := cloneOp(pathOps[p], method); op != nil {
				return op
			}
		}
		return nil
	}

	instance := chooseInstancePaths(key, instances, find, diags)
	resource := ResourceCRUD{
		CollectionPath: string(key),
		Create:         find(collection, MethodPost),
		List:           find(collection, MethodGet),
		Read:           find(instance, MethodGet),
		Delete:         find(instance, MethodDelete),
	}
	switch {
	case resource.Create != nil:
		resource.CollectionPath = resource.Create.Path
	case len(collection) > 0:
		resource.CollectionPath = collection[0]
	case len(instance) > 0:
		// No operation uses the collection path. Keep the parameter names.
		resource.CollectionPath = collectionPathOf(instance[0])
	}
	resource.Name = resourceNameFromPath(resource.CollectionPath)

	if len(instance) > 0 {
		resource.InstancePath = instance[0]
		if resource.Read != nil {
			resource.InstancePath = resource.Read.Path
		}
		resource.ID = DetectIDFromPath(resource.InstancePath)
		resource.FullUpdate = find(instance, MethodPut)
		resource.PartialUpdate = find(instance, MethodPatch)
		// PUT-as-create (upsert): the practitioner chooses the identifier in
		// the URL, and the same PUT creates and updates the instance.
		if resource.Create == nil && usePutAsCreate && resource.FullUpdate != nil {
			resource.Create = cloneOperation(resource.FullUpdate)
		}
		resource.Update = resource.FullUpdate
		if resource.Update == nil {
			resource.Update = resource.PartialUpdate
		}
		if post := find(instance, MethodPost); resource.Update == nil && updatesInstance(post, resource) {
			resource.Update = post
		}
	}
	if !resource.Complete() && usePutAsCreate {
		for _, p := range collection {
			if single, ok := singleObjectCRUD(p, pathOps[p]); ok {
				return single
			}
		}
	}
	return resource
}

// chooseInstancePaths returns the paths that address one instance of the
// collection key. When paths with different numbers of parameters extend it
// (/files/{id} and /files/{id}/{version}), the shortest ones that can be read
// and deleted win, or else the shortest ones.
func chooseInstancePaths(key pathKey, instances map[string][]string, find func([]string, HTTPMethod) *Operation, diags *diagnostics.Diagnostics) []string {
	// A shape that is a prefix of another one sorts first.
	shapes := sortedKeys(instances)
	for i, shape := range shapes {
		paths := instances[shape]
		if find(paths, MethodGet) == nil || find(paths, MethodDelete) == nil {
			continue
		}
		if i > 0 && diags != nil {
			*diags = append(*diags, diagnostics.Diagnostic{
				Severity: diagnostics.Info,
				Summary:  fmt.Sprintf("%s identifies the instances of %s", paths[0], key),
				Detail: fmt.Sprintf(
					"The shorter path %s cannot be both read and deleted, so it is not used for the resource. "+
						"To choose other operations, set read_operation and delete_operation in a resource_overrides entry.",
					instances[shapes[0]][0]),
			})
		}
		return paths
	}
	if len(shapes) == 0 {
		return nil
	}
	return instances[shapes[0]]
}

// updatesInstance reports whether a POST on the instance path is its update,
// as in APIs that modify objects with POST /things/{id}: it has to accept a
// property that the instance is created with or that reading it returns.
// Anything else is an action on the instance.
func updatesInstance(post *Operation, resource ResourceCRUD) bool {
	if post == nil || post.RequestSchema == nil || resource.Read == nil {
		return false
	}
	known := []*SchemaSpec{resource.Read.ResponseSchema}
	if resource.Create != nil {
		known = append(known, resource.Create.RequestSchema)
	}
	for _, schema := range known {
		if schema == nil {
			continue
		}
		for name := range post.RequestSchema.Properties {
			if _, ok := schema.Properties[name]; ok {
				return true
			}
		}
	}
	return false
}

// singleObjectCRUD returns the group for a path that addresses one object
// without a parameter of its own (a bucket's policy, the account settings): its
// PUT creates and replaces the object that its GET returns and its DELETE
// removes. A path that returns a list is a collection, not an object.
func singleObjectCRUD(path string, ops map[HTTPMethod]Operation) (ResourceCRUD, bool) {
	put, get, del := cloneOp(ops, MethodPut), cloneOp(ops, MethodGet), cloneOp(ops, MethodDelete)
	if put == nil || get == nil || del == nil || get.ResponseSchema == nil || strings.EqualFold(get.ResponseSchema.Type, "array") {
		return ResourceCRUD{}, false
	}
	return ResourceCRUD{
		Name:           resourceNameFromPath(path),
		CollectionPath: path,
		InstancePath:   path,
		Create:         cloneOperation(put),
		Read:           get,
		Update:         put,
		FullUpdate:     put,
		PartialUpdate:  cloneOp(ops, MethodPatch),
		Delete:         del,
		ID:             DetectIDFromPath(path),
	}, true
}

// PathPlaceholders returns the names of the parameters in a path template, in
// order. A segment may have several, or other text around them
// ("/files/{name}.{format}").
func PathPlaceholders(path string) []string {
	matches := placeholderRe.FindAllStringSubmatch(path, -1)
	names := make([]string, 0, len(matches))
	for _, m := range matches {
		names = append(names, m[1])
	}
	return names
}

// collectionPathOf returns path without the parameters at its end.
func collectionPathOf(path string) string {
	segments := strings.Split(strings.TrimSuffix(path, "/"), "/")
	n := len(segments)
	for n > 0 && pathParamRe.MatchString(formatSuffixRe.ReplaceAllString(segments[n-1], "")) {
		n--
	}
	if joined := strings.Join(segments[:n], "/"); joined != "" {
		return joined
	}
	return "/"
}

// parsePath splits a path template into its segments, without the response
// format of the last one.
func parsePath(path string) []pathSegment {
	parts := strings.Split(strings.TrimRight(path, "/"), "/")
	segs := make([]pathSegment, 0, len(parts))
	for i, p := range parts {
		if p == "" {
			continue
		}
		if i == len(parts)-1 {
			if trimmed := formatSuffixRe.ReplaceAllString(p, ""); trimmed != "" {
				p = trimmed
			}
		}
		if m := pathParamRe.FindStringSubmatch(p); m != nil {
			segs = append(segs, pathSegment{Value: m[1], IsParam: true})
		} else {
			segs = append(segs, pathSegment{Value: p, IsParam: false})
		}
	}
	return segs
}

// keyForSegments leaves out the parameter names: they do not matter when paths
// are matched, and specs do not always use the same one at the same place.
func keyForSegments(segs []pathSegment) pathKey {
	parts := make([]string, len(segs))
	for i, s := range segs {
		parts[i] = s.Value
		if s.IsParam {
			parts[i] = "{}"
		}
	}
	return pathKey("/" + strings.Join(parts, "/"))
}

func prefixSegments(segs []pathSegment) []pathSegment {
	n := len(segs)
	for n > 0 && segs[n-1].IsParam {
		n--
	}
	return segs[:n]
}

func resourceNameFromPath(path string) string {
	segs := parsePath(path)
	for i := len(segs) - 1; i >= 0; i-- {
		if !segs[i].IsParam {
			if name := SingularName(segs[i].Value); name != "" {
				return name
			}
		}
	}
	return "resource"
}

// DetectIDFromPath infers the identifier of a resource from its instance path
// template (e.g. "/pets/{petId}" → IDSimple with AttributeName "pet_id").
func DetectIDFromPath(path string) IDInfo {
	segs := parsePath(path)
	var params []string
	for _, s := range segs {
		if s.IsParam {
			params = append(params, s.Value)
		}
	}
	info := IDInfo{
		Kind:           IDSimple,
		ParameterNames: params,
		ImportFormat:   "%s",
	}
	if len(params) == 0 {
		return info
	}
	if own := len(segs) - len(prefixSegments(segs)); own > 0 {
		info.OwnParameters = params[len(params)-own:]
	}
	if len(params) > 1 {
		info.Kind = IDComposite
		info.ImportFormat = strings.TrimSuffix(strings.Repeat("%s:", len(params)), ":")
	}
	if len(info.OwnParameters) <= 1 {
		// SanitizeAttributeName, not bare ToSnakeCase, so a path parameter whose
		// name is a reserved Terraform root (e.g. GitLab's {provider}) yields the
		// same "provider_" name the schema attribute carries. A raw ToSnakeCase
		// "provider" would not match the schema's "provider_" attribute, making
		// the synthetic-id check add a duplicate and forcePutAsCreateIdentifiers
		// fail to force the identifier Required.
		info.AttributeName = SanitizeAttributeName(params[len(params)-1])
	}
	return info
}

// cloneOp returns an isolated copy of the operation for method so that CRUD
// inference can mutate Parameters/ResponseHeaders/Extensions without corrupting
// the caller's pathOps. It reuses cloneOperation (the deep clone datasource.go
// relies on) rather than aliasing the map value's slices.
func cloneOp(ops map[HTTPMethod]Operation, method HTTPMethod) *Operation {
	if op, ok := ops[method]; ok {
		return cloneOperation(&op)
	}
	return nil
}
