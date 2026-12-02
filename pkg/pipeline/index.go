package pipeline

import (
	"fmt"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/parser"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// operationMethods are the methods that constructs are generated from, in the
// order in which the operations of one path are visited: that of a resource's
// lifecycle.
var operationMethods = []string{"GET", "POST", "PUT", "PATCH", "DELETE"}

// operationKey identifies an operation of the spec.
type operationKey struct{ path, method string }

func (k operationKey) String() string { return k.method + " " + k.path }

// keyOf returns the key of an operation that CRUD inference found.
func keyOf(op *transformer.Operation) operationKey {
	return operationKey{op.Path, string(op.Method)}
}

// operationIndex finds the operations that generator.yaml refers to.
type operationIndex struct {
	pathOps map[string]map[transformer.HTTPMethod]transformer.Operation
	// keys is sorted by path, then in the order of operationMethods.
	keys []operationKey
}

func newOperationIndex(pathOps map[string]map[transformer.HTTPMethod]transformer.Operation) *operationIndex {
	index := &operationIndex{pathOps: pathOps}
	for _, path := range SortedKeys(pathOps) {
		for _, method := range operationMethods {
			if _, ok := pathOps[path][transformer.HTTPMethod(method)]; ok {
				index.keys = append(index.keys, operationKey{path, method})
			}
		}
	}
	return index
}

// find returns the operations ref refers to: the one it names as "METHOD
// /path", or those with this operationId. Only when no operationId is exactly
// ref does it match without regard to case and underscores, as everywhere in
// generator.yaml.
func (x *operationIndex) find(ref string) []operationKey {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil
	}
	if method, path, ok := splitOperationRef(ref); ok {
		key := operationKey{path, method}
		if slices.Contains(x.keys, key) {
			return []operationKey{key}
		}
		return nil
	}
	var exact, loose []operationKey
	for _, key := range x.keys {
		id := strings.TrimSpace(x.operation(key).OperationID)
		switch {
		case id == ref:
			exact = append(exact, key)
		case id != "" && looseName(id) == looseName(ref):
			loose = append(loose, key)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return loose
}

// operation returns a copy of the operation with this key, or nil.
func (x *operationIndex) operation(key operationKey) *transformer.Operation {
	return lookupTransformerOp(x.pathOps, key.path, key.method)
}

// resolve returns the one operation ref refers to. Otherwise the reason says
// why there is none: no operation matches, or several share the operationId, in
// which case only "METHOD /path" says which one is meant.
func (x *operationIndex) resolve(ref string) (op *transformer.Operation, reason string) {
	switch found := x.find(ref); len(found) {
	case 0:
		return nil, "is not an operation of the spec." + x.suggest(ref)
	case 1:
		return x.operation(found[0]), ""
	default:
		names := make([]string, len(found))
		for i, key := range found {
			names[i] = fmt.Sprintf("%q", key.String())
		}
		return nil, fmt.Sprintf("is the operationId of several operations. Name the one you mean by its method and path: %s.", strings.Join(names, " or "))
	}
}

// suggest returns a hint at the operation that ref probably means.
func (x *operationIndex) suggest(ref string) string {
	_, _, isPath := splitOperationRef(ref)
	names := make([]string, 0, len(x.keys))
	for _, key := range x.keys {
		if isPath {
			names = append(names, key.String())
		} else {
			names = append(names, x.operation(key).OperationID)
		}
	}
	return transformer.DidYouMean(ref, names)
}

// splitOperationRef splits a reference of the form "METHOD /path".
func splitOperationRef(ref string) (method, path string, ok bool) {
	fields := strings.Fields(ref)
	if len(fields) != 2 || !strings.HasPrefix(fields[1], "/") {
		return "", "", false
	}
	return strings.ToUpper(fields[0]), fields[1], true
}

// looseName is the form in which names in generator.yaml are compared: without
// regard to case, underscores and surrounding spaces.
func looseName(s string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), "_", ""))
}

// claim says which managed resource uses an operation.
type claim struct {
	resource string
	// explicit is set when generator.yaml assigned the operation.
	explicit bool
}

// inference is what the steps that sort the spec's operations into constructs
// share.
type inference struct {
	spec     *parser.Spec
	provider string
	index    *operationIndex
	groups   []transformer.ResourceCRUD
	// lists holds the groups whose instances can be read, by the operation
	// that lists them, and readable the shapes (transformer.PathShape) of
	// their collection paths.
	lists     map[operationKey]*transformer.ResourceCRUD
	readable  map[string]bool
	overrides []config.ResourceOverride
	poly      transformer.PolymorphismConfig
	// claims holds the operations that managed resources use. The
	// per-operation pass does not generate other constructs from them.
	claims map[operationKey]claim
	// requested holds the kinds of construct that generator.yaml asks for, by
	// naming the operation in the overrides of that kind.
	requested map[operationKey][]operationKind
	// names holds the names of the operations without an operationId whose
	// usual name (transformer.DeriveOperationID) is that of another operation.
	names map[operationKey]string
	// resourceNames holds the names that resources have.
	resourceNames map[string]bool
	// reported holds the resource overrides that a diagnostic already says are
	// not applied, by their index.
	reported map[int]bool
	diags    *diagnostics.Diagnostics
}

func newInference(spec *parser.Spec, provider string, pathOps map[string]map[transformer.HTTPMethod]transformer.Operation, cfg *config.Config, diags *diagnostics.Diagnostics) *inference {
	if cfg != nil && cfg.Polymorphism != nil {
		applyDiscriminators(pathOps, transformer.NewPolymorphismConfig(cfg.Polymorphism), diags)
	}
	inf := &inference{
		spec:     spec,
		provider: provider,
		index:    newOperationIndex(pathOps),
		groups:   transformer.InferResourceCRUDWithDiagnostics(pathOps, putAsCreateEnabled(cfg), diags),
		lists:    make(map[operationKey]*transformer.ResourceCRUD),
		readable: make(map[string]bool),
		claims:   make(map[operationKey]claim),
		reported: make(map[int]bool),

		resourceNames: make(map[string]bool),
		diags:         diags,
	}
	for i := range inf.groups {
		g := &inf.groups[i]
		if g.Complete() {
			inf.resourceNames[g.Name] = true
		}
		if g.Read == nil {
			continue
		}
		inf.readable[transformer.PathShape(g.CollectionPath)] = true
		if g.List != nil {
			inf.lists[keyOf(g.List)] = g
		}
	}
	if cfg != nil {
		inf.overrides = cfg.ResourceOverrides
		inf.poly = transformer.NewPolymorphismConfig(cfg.Polymorphism)
	}
	inf.requested = requestedKinds(inf.index, cfg)
	inf.names = distinctNames(inf.index)
	return inf
}

// applyDiscriminators sets the configured discriminators, and reports the
// polymorphism.oneOf entries that name no union.
func applyDiscriminators(pathOps map[string]map[transformer.HTTPMethod]transformer.Operation, cfg transformer.PolymorphismConfig, diags *diagnostics.Diagnostics) {
	if len(cfg.OneOf) == 0 {
		return
	}
	unions := transformer.SetDiscriminators(pathOps, cfg)
	for i, entry := range cfg.OneOf {
		if slices.ContainsFunc(unions, func(name string) bool { return strings.EqualFold(name, entry.Schema) }) {
			continue
		}
		*diags = append(*diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  fmt.Sprintf("polymorphism.oneOf[%d] (%s) matches no schema and is ignored", i, entry.Schema),
			Detail: "It has to name a schema with oneOf or anyOf that a generated construct uses." +
				transformer.DidYouMean(entry.Schema, unions),
		})
	}
}

// distinctNames returns the names of the operations without an operationId that
// would otherwise have the name of another operation. They contain the names of
// all path parameters, and a number if that is not enough.
func distinctNames(index *operationIndex) map[operationKey]string {
	count := make(map[string]int)
	usual := make(map[operationKey]string)
	for _, key := range index.keys {
		name := transformer.NormalizeOperationID(index.operation(key).OperationID, key.method, key.path)
		usual[key] = name
		count[name]++
	}
	// An operationId keeps its name, and so does a path without parameters.
	taken := make(map[string]bool)
	var renamed []operationKey
	for _, key := range index.keys {
		name := usual[key]
		switch {
		case count[name] < 2, strings.TrimSpace(index.operation(key).OperationID) != "":
			taken[name] = true
		case !taken[name] && !strings.Contains(key.path, "{"):
			taken[name] = true
		default:
			renamed = append(renamed, key)
		}
	}
	names := make(map[operationKey]string)
	for _, key := range renamed {
		full := transformer.ToSnakeCase(key.method + " " + key.path)
		name := full
		for n := 2; taken[name]; n++ {
			name = fmt.Sprintf("%s_%d", full, n)
		}
		taken[name] = true
		names[key] = name
	}
	return names
}

// putAsCreateEnabled reports whether a PUT may be the Create of a resource. It
// is unless use_put_as_create is false.
func putAsCreateEnabled(cfg *config.Config) bool {
	return cfg == nil || cfg.UsePutAsCreate == nil || *cfg.UsePutAsCreate
}

// requestedKinds returns the kinds of construct each operation is named for in
// generator.yaml, in a fixed order.
func requestedKinds(index *operationIndex, cfg *config.Config) map[operationKey][]operationKind {
	requested := make(map[operationKey][]operationKind)
	if cfg == nil {
		return requested
	}
	add := func(kind operationKind, ref string) {
		for _, key := range index.find(ref) {
			readsOnly := kind == kindDataSource || kind == kindListResource || kind == kindFunction
			if readsOnly && key.method != "GET" || slices.Contains(requested[key], kind) {
				continue
			}
			requested[key] = append(requested[key], kind)
		}
	}
	for _, o := range cfg.DatasourceOverrides {
		add(kindDataSource, o.Operation)
	}
	for _, o := range cfg.ActionOverrides {
		add(kindAction, o.Operation)
	}
	for _, o := range cfg.EphemeralOverrides {
		add(kindEphemeral, o.Operation)
	}
	for _, o := range cfg.ListResourceOverrides {
		add(kindListResource, o.Operation)
	}
	for _, o := range cfg.FunctionOverrides {
		add(kindFunction, o.Operation)
	}
	return requested
}

// claim records that resource uses op.
func (inf *inference) claim(op *transformer.Operation, resource string, explicit bool) {
	if op == nil {
		return
	}
	key := keyOf(op)
	if !inf.claims[key].explicit {
		inf.claims[key] = claim{resource: resource, explicit: explicit}
	}
}

// report appends a diagnostic about the operation with this key.
func (inf *inference) report(severity diagnostics.Severity, key operationKey, summary, detail string) {
	d := diagnostics.Diagnostic{Severity: severity, Summary: summary, Detail: detail}
	if op := parserOp(inf.spec, key.path, key.method); op != nil && !op.SourceLocation.IsEmpty() {
		d.SourceLocation = &op.SourceLocation
	}
	*inf.diags = append(*inf.diags, d)
}
