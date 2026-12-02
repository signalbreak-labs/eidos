package generator

import (
	"fmt"
	"go/ast"
	"go/token"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/schema"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// hasStateUpgrades reports whether the resource has configured state upgrades.
func hasStateUpgrades(r ir.ResourceIR) bool {
	return len(r.StateUpgrades) > 0
}

// usesPackage reports whether node refers to the package with the given name.
func usesPackage(node ast.Node, name string) bool {
	found := false
	ast.Inspect(node, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if ident, ok := sel.X.(*ast.Ident); ok && ident.Name == name {
				found = true
			}
		}
		return !found
	})
	return found
}

// resourceSchemaVersion returns the schema version to emit for the resource.
// It prefers the explicit SchemaVersion value and falls back to the maximum
// from-version plus one when state upgrades are configured without an explicit
// version.
//
// The inferred-version path is only meaningful because validateStateUpgrades
// has already enforced that the configured upgrades form a contiguous prefix
// starting at version 0. Without that guarantee, max(from)+1 would not
// necessarily describe the resource's actual current schema version.
func resourceSchemaVersion(r ir.ResourceIR) int64 {
	if r.SchemaVersion > 0 {
		return int64(r.SchemaVersion)
	}
	var maxFrom int64
	for _, u := range r.StateUpgrades {
		if v := int64(u.FromVersion); v > maxFrom {
			maxFrom = v
		}
	}
	if maxFrom > 0 || len(r.StateUpgrades) > 0 {
		return maxFrom + 1
	}
	return 0
}

// validateStateUpgrades checks that a resource's configured state upgrades can be
// safely emitted. It verifies:
//   - from versions are non-negative, unique, and form a contiguous prefix
//     starting at 0
//   - when SchemaVersion is explicit, it equals len(state_upgrades)
//   - each step fits the schema of the version it leads to (priorVersions)
func validateStateUpgrades(r ir.ResourceIR) error {
	if len(r.StateUpgrades) == 0 {
		return nil
	}
	seenFrom := make(map[int]struct{}, len(r.StateUpgrades))
	fromVersions := make([]int, 0, len(r.StateUpgrades))
	var maxFrom int64
	for i, upgrade := range r.StateUpgrades {
		if err := validateStateUpgradeMeta(i, upgrade, seenFrom, &maxFrom); err != nil {
			return err
		}
		seenFrom[upgrade.FromVersion] = struct{}{}
		fromVersions = append(fromVersions, upgrade.FromVersion)
	}
	if err := validateStateUpgradeVersionChain(r, fromVersions, maxFrom); err != nil {
		return err
	}
	_, err := priorVersions(r)
	return err
}

func validateStateUpgradeMeta(i int, upgrade ir.StateUpgradeIR, seenFrom map[int]struct{}, maxFrom *int64) error {
	if upgrade.FromVersion < 0 {
		return fmt.Errorf("state upgrade %d: from_version must be non-negative", i)
	}
	if _, dup := seenFrom[upgrade.FromVersion]; dup {
		return fmt.Errorf("state upgrade %d: from_version %d is duplicated", i, upgrade.FromVersion)
	}
	if v := int64(upgrade.FromVersion); v > *maxFrom {
		*maxFrom = v
	}
	return nil
}

// versionFields maps the names that attributes or blocks have in one schema
// version to their current names. Those that were removed since then have
// none: "".
type versionFields map[string]string

// priorVersion is the schema of a version that states can have.
type priorVersion struct {
	version int
	schema  ir.ObjectSchemaIR
	// attrs and blocks map current names to the ones in schema.
	attrs, blocks map[string]string
}

// priorVersions returns the prior versions of r's schema in ascending order.
//
// The framework runs a single upgrader, which turns a state of its version
// into a current one, so each prior schema has to undo all the steps since
// then and not only its own. A field that was removed since then is left out:
// the framework skips what a stored state has and the schema does not, and
// nothing is known about its type.
func priorVersions(r ir.ResourceIR) ([]priorVersion, error) {
	attrs, blocks := versionFields{}, versionFields{}
	for _, attr := range r.Schema.Attributes {
		// Write-only values are never in a state.
		if !attr.WriteOnly {
			attrs[attr.Name] = attr.Name
		}
	}
	for _, block := range r.Schema.Blocks {
		blocks[block.Name] = block.Name
	}
	upgrades := sortedUniqueUpgrades(r.StateUpgrades)
	versions := make([]priorVersion, len(upgrades))
	for i := len(upgrades) - 1; i >= 0; i-- {
		u := upgrades[i]
		in := "the current schema"
		if i < len(upgrades)-1 {
			in = fmt.Sprintf("schema version %d", u.FromVersion+1)
		}
		var err error
		if attrs, err = attrs.before(u.Renames, u.AddedAttributes, u.RemovedAttributes, "attribute", "attributes", in); err == nil {
			blocks, err = blocks.before(u.BlockRenames, u.AddedBlocks, u.RemovedBlocks, "block", "blocks", in)
		}
		if err != nil {
			return nil, fmt.Errorf("state upgrade from version %d: %w", u.FromVersion, err)
		}
		for _, name := range slices.Sorted(maps.Keys(blocks)) {
			if _, ok := attrs[name]; ok {
				return nil, fmt.Errorf("state upgrade from version %d: %q would be both an attribute and a block", u.FromVersion, name)
			}
		}
		versions[i] = newPriorVersion(r, u.FromVersion, attrs, blocks)
	}
	return versions, nil
}

// before returns the fields of the version before this one by undoing a step.
// The names in the step are the ones that the fields have on its two sides. in
// is where the step leads to.
func (f versionFields) before(renames map[string]string, added, removed []string, kind, kinds, in string) (versionFields, error) {
	out := maps.Clone(f)
	oldNames := make(map[string]string, len(renames))
	for _, oldName := range slices.Sorted(maps.Keys(renames)) {
		newName := renames[oldName]
		if strings.TrimSpace(oldName) == "" || strings.TrimSpace(newName) == "" {
			return nil, fmt.Errorf("the %s rename %q to %q has an empty name", kind, oldName, newName)
		}
		if _, ok := f[newName]; !ok {
			return nil, fmt.Errorf("%s rename target %q is not in %s", kind, newName, in)
		}
		if other, dup := oldNames[newName]; dup {
			return nil, fmt.Errorf("the %s renames of %q and %q have the same target %q", kind, other, oldName, newName)
		}
		oldNames[newName] = oldName
		delete(out, newName)
	}
	for _, name := range added {
		if _, ok := f[name]; !ok {
			return nil, fmt.Errorf("added_%s %q is not in %s", kinds, name, in)
		}
		if _, ok := oldNames[name]; ok {
			return nil, fmt.Errorf("added_%s %q is also a rename target", kinds, name)
		}
		if _, ok := out[name]; !ok {
			return nil, fmt.Errorf("added_%s contains %q twice", kinds, name)
		}
		delete(out, name)
	}
	for _, newName := range slices.Sorted(maps.Keys(oldNames)) {
		oldName := oldNames[newName]
		if _, dup := out[oldName]; dup {
			return nil, fmt.Errorf("the %s rename of %q to %q needs a name that another %s already has before the step", kind, oldName, newName, kind)
		}
		out[oldName] = f[newName]
	}
	for _, name := range removed {
		if strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("removed_%s contains an empty name", kinds)
		}
		if _, ok := renames[name]; ok {
			return nil, fmt.Errorf("removed_%s %q is also renamed", kinds, name)
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("removed_%s %q is still in %s, or listed twice", kinds, name, in)
		}
		out[name] = ""
	}
	return out, nil
}

// newPriorVersion returns the prior version with the given fields. A field has
// its current schema: only names are known to change.
func newPriorVersion(r ir.ResourceIR, version int, attrs, blocks versionFields) priorVersion {
	p := priorVersion{version: version, attrs: attrs.byCurrentName(), blocks: blocks.byCurrentName()}
	for _, attr := range r.Schema.Attributes {
		if name, ok := p.attrs[attr.Name]; ok {
			attr.Name = name
			p.schema.Attributes = append(p.schema.Attributes, attr)
		}
	}
	for _, block := range r.Schema.Blocks {
		if name, ok := p.blocks[block.Name]; ok {
			block.Name = name
			p.schema.Blocks = append(p.schema.Blocks, block)
		}
	}
	return p
}

func (f versionFields) byCurrentName() map[string]string {
	out := make(map[string]string, len(f))
	for name, current := range f {
		if current != "" {
			out[current] = name
		}
	}
	return out
}

func validateStateUpgradeVersionChain(r ir.ResourceIR, fromVersions []int, maxFrom int64) error {
	sort.Ints(fromVersions)
	for i, v := range fromVersions {
		if v != i {
			return fmt.Errorf("state upgrades have gap or unexpected from_version %d at position %d (expected %d); upgrades must cover contiguous versions 0..N", v, i, i)
		}
	}

	if r.SchemaVersion > 0 && int64(r.SchemaVersion) != maxFrom+1 {
		return fmt.Errorf("schema_version %d does not match the inferred current version %d from state upgrades", r.SchemaVersion, maxFrom+1)
	}

	return nil
}

// upgradeStateMethod returns the UpgradeState method for a resource, or nil when
// no state upgrades are configured. The generated method satisfies
// resource.ResourceWithUpgradeState.
func upgradeStateMethod(r ir.ResourceIR) ast.Decl {
	if !hasStateUpgrades(r) {
		return nil
	}

	return astgen.MethodDecl(
		"UpgradeState", "r", astgen.StarExpr(astgen.Ident(resourceStructName(r))),
		astgen.Params(
			astgen.Field("ctx", astgen.QualExpr("context", "Context"), ""),
		),
		astgen.Results(astgen.Field("", astgen.MapType(astgen.Ident("int64"), astgen.QualExpr("resource", "StateUpgrader")), "")),
		astgen.Block(astgen.Return(stateUpgraderMap(r))),
	)
}

// stateUpgraderMap builds map[int64]resource.StateUpgrader{...}, with the prior
// versions in ascending order. validateStateUpgrades has accepted the steps, so
// an error here is a bug, which rendering reports.
func stateUpgraderMap(r ir.ResourceIR) ast.Expr {
	versions := mustPriorVersions(r)
	elems := make([]ast.Expr, 0, len(versions))
	for _, prior := range versions {
		elems = append(elems, astgen.KeyValueExpr(
			astgen.Call(astgen.Ident("int64"), astgen.IntLit(prior.version)),
			stateUpgraderEntry(r, prior),
		))
	}
	return astgen.CompositeLit(
		astgen.MapType(astgen.Ident("int64"), astgen.QualExpr("resource", "StateUpgrader")),
		elems...,
	)
}

func mustPriorVersions(r ir.ResourceIR) []priorVersion {
	versions, err := priorVersions(r)
	if err != nil {
		panic(fmt.Errorf("resource %q: %w", r.Name, err))
	}
	return versions
}

// sortedUniqueUpgrades returns the state upgrades sorted by FromVersion with
// duplicates removed. The config validator already rejects duplicates, but
// deduplication here keeps generated output well-formed regardless of IR source.
func sortedUniqueUpgrades(upgrades []ir.StateUpgradeIR) []ir.StateUpgradeIR {
	if len(upgrades) == 0 {
		return nil
	}
	seen := make(map[int]struct{}, len(upgrades))
	out := make([]ir.StateUpgradeIR, 0, len(upgrades))
	for _, u := range upgrades {
		if _, ok := seen[u.FromVersion]; ok {
			continue
		}
		seen[u.FromVersion] = struct{}{}
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FromVersion < out[j].FromVersion })
	return out
}

// stateUpgraderEntry builds a single resource.StateUpgrader value.
func stateUpgraderEntry(r ir.ResourceIR, prior priorVersion) ast.Expr {
	priorSchema := prior.schema
	if r.HasTimeoutsBlock() {
		// The practitioner's timeouts are part of the state.
		priorSchema.Blocks = append(slices.Clip(priorSchema.Blocks), resourceTimeoutsBlock(r))
	}
	attrElems := make([]ast.Expr, 0, len(priorSchema.Attributes))
	for _, attr := range priorSchema.Attributes {
		attrElems = append(attrElems, astgen.KeyValueExpr(
			astgen.Lit(attr.Name),
			resourceAttributeExpr(attr),
		))
	}
	priorSchemaElems := []ast.Expr{
		astgen.KeyValue("Attributes", astgen.CompositeLit(
			astgen.MapType(astgen.Ident("string"), astgen.QualExpr("schema", "Attribute")),
			attrElems...,
		)),
	}
	if len(priorSchema.Blocks) > 0 {
		blockElems := make([]ast.Expr, 0, len(priorSchema.Blocks))
		for _, block := range priorSchema.Blocks {
			blockElems = append(blockElems, astgen.KeyValueExpr(
				astgen.Lit(block.Name),
				resourceBlockExpr(block, ""),
			))
		}
		priorSchemaElems = append(priorSchemaElems, astgen.KeyValue("Blocks", astgen.CompositeLit(
			astgen.MapType(astgen.Ident("string"), astgen.QualExpr("schema", "Block")),
			blockElems...,
		)))
	}
	return astgen.CompositeLit(
		astgen.QualExpr("resource", "StateUpgrader"),
		astgen.KeyValue("PriorSchema", astgen.UnaryPtr(astgen.CompositeLit(
			astgen.QualExpr("schema", "Schema"),
			priorSchemaElems...,
		))),
		astgen.KeyValue("StateUpgrader", stateUpgraderFunc(r, prior)),
	)
}

// stateUpgraderFunc builds the StateUpgrader closure that decodes a state of
// the prior version and copies its values to their current names. What the
// prior version does not have becomes null.
func stateUpgraderFunc(r ir.ResourceIR, prior priorVersion) ast.Expr {
	priorModel := priorModelName(r, prior.version)
	model := resourceModelName(r)

	stmts := []ast.Stmt{
		astgen.VarDecl("prior", priorModel, nil),
		astgen.ExprStmt(astgen.Call(
			astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "Append"),
			astgen.Ellipsis(astgen.Call(
				astgen.Selector(astgen.Selector(astgen.Ident("req"), "State"), "Get"),
				astgen.Ident("ctx"),
				astgen.UnaryPtr(astgen.Ident("prior")),
			)),
		)),
		astgen.If(
			astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "HasError")),
			astgen.Return(),
		),
		astgen.VarDecl("upgraded", model, nil),
	}

	// A renamed block is decoded with its current schema, which is only right
	// if nothing inside it changed. Tell the practitioner about that.
	renamed := func(b ir.BlockIR) bool { return prior.blocks[b.Name] != "" && prior.blocks[b.Name] != b.Name }
	if slices.ContainsFunc(r.Schema.Blocks, renamed) {
		stmts = append(stmts, astgen.ExprStmt(astgen.Call(
			astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "AddWarning"),
			astgen.Lit("Block rename assumes shape invariance"),
			astgen.Lit("A block is renamed by this state upgrade. The prior block is decoded against the current block schema, which assumes the block's internal attributes did not change. Nested (intra-block) schema changes are not modeled; if a block's shape changed, provide a custom StateUpgrader."),
		)))
	}

	assign := func(field string, value ast.Expr) {
		stmts = append(stmts, astgen.AssignStmt([]ast.Expr{astgen.Selector(astgen.Ident("upgraded"), field)}, []ast.Expr{value}, token.ASSIGN))
	}
	for _, attr := range r.Schema.Attributes {
		if schema.SkipAttrForModel(attr) {
			continue
		}
		if name, ok := prior.attrs[attr.Name]; ok {
			assign(naming.GoFieldName(attr.Name), astgen.Selector(astgen.Ident("prior"), naming.GoFieldName(name)))
		} else {
			assign(naming.GoFieldName(attr.Name), nullValueForType(attr.Schema))
		}
	}
	for _, block := range r.Schema.Blocks {
		if name, ok := prior.blocks[block.Name]; ok {
			assign(naming.GoFieldName(block.Name), astgen.Selector(astgen.Ident("prior"), naming.GoFieldName(name)))
		} else {
			assign(naming.GoFieldName(block.Name), nullValueForBlock(block))
		}
	}
	if r.HasTimeoutsBlock() {
		assign("Timeouts", astgen.Selector(astgen.Ident("prior"), "Timeouts"))
	}

	stmts = append(stmts, astgen.ExprStmt(astgen.Call(
		astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "Append"),
		astgen.Ellipsis(astgen.Call(
			astgen.Selector(astgen.Selector(astgen.Ident("resp"), "State"), "Set"),
			astgen.Ident("ctx"),
			astgen.UnaryPtr(astgen.Ident("upgraded")),
		)),
	)))

	return astgen.FuncLit(
		astgen.FuncType(
			astgen.Params(
				astgen.Field("ctx", astgen.QualExpr("context", "Context"), ""),
				astgen.Field("req", astgen.QualExpr("resource", "UpgradeStateRequest"), ""),
				astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("resource", "UpgradeStateResponse")), ""),
			),
			astgen.Results(),
		),
		astgen.Block(stmts...),
	)
}

// priorModelName returns the generated prior model struct name for a version.
func priorModelName(r ir.ResourceIR, version int) string {
	return fmt.Sprintf("%sV%d", resourceModelName(r), version)
}

// generatePriorModelStructs emits the model struct of each prior version.
func generatePriorModelStructs(f *astgen.File, r ir.ResourceIR) {
	for _, prior := range mustPriorVersions(r) {
		name := priorModelName(r, prior.version)
		f.AddCommentf("%s describes the prior Terraform state shape for %s schema version %d.", name, resourceStructName(r), prior.version)
		fields := make([]*ast.Field, 0, len(prior.schema.Attributes)+len(prior.schema.Blocks)+1)
		for _, attr := range prior.schema.Attributes {
			if schema.SkipAttrForModel(attr) {
				continue
			}
			fields = append(fields, astgen.Field(
				naming.GoFieldName(attr.Name),
				modelFieldType(attr),
				modelFieldTags(attr),
			))
		}
		for _, block := range prior.schema.Blocks {
			fields = append(fields, astgen.Field(
				naming.GoFieldName(block.Name),
				blockModelFieldType(block),
				fmt.Sprintf("tfsdk:%q", block.Name),
			))
		}
		if r.HasTimeoutsBlock() {
			fields = append(fields, astgen.Field("Timeouts", astgen.StarExpr(astgen.Ident(resourceTimeoutsModelName(r))), `tfsdk:"timeouts"`))
		}
		f.AddDecl(astgen.TypeDecl(name, astgen.StructType(fields...)))
	}
}

// nullValueForType returns the appropriate types.XNull(...) expression for an
// IR schema. It is used to initialize new attributes that did not exist in the
// prior schema.
func nullValueForType(s ir.SchemaIR) ast.Expr {
	switch {
	case schema.IsDynamicAttribute(s):
		return astgen.Call(astgen.QualExpr("types", "DynamicNull"))
	case s.Collection != nil:
		elemType := schemaTypeExpr(s.Collection.ElementType)
		switch s.Collection.Kind {
		case ir.List:
			return astgen.Call(astgen.QualExpr("types", "ListNull"), elemType)
		case ir.Set:
			return astgen.Call(astgen.QualExpr("types", "SetNull"), elemType)
		case ir.Map:
			return astgen.Call(astgen.QualExpr("types", "MapNull"), elemType)
		}
	case schema.IsObjectLike(s):
		return astgen.Call(astgen.QualExpr("types", "ObjectNull"), objectAttrTypesMap(ir.ObjectSchemaIR{Attributes: s.Attributes, Blocks: s.Blocks}))
	case s.Type == ir.TypeString:
		return astgen.Call(astgen.QualExpr("types", "StringNull"))
	case s.Type == ir.TypeInt:
		return astgen.Call(astgen.QualExpr("types", "Int64Null"))
	case s.Type == ir.TypeFloat:
		return astgen.Call(astgen.QualExpr("types", "Float64Null"))
	case s.Type == ir.TypeBool:
		return astgen.Call(astgen.QualExpr("types", "BoolNull"))
	}
	// Fallback for unrecognized schemas. This default preserves backwards
	// compatibility but may produce a type mismatch if a new IR schema variant is
	// added without a matching null constructor. Consider making this case a
	// build-time error once all schema shapes are explicitly handled.
	return astgen.Call(astgen.QualExpr("types", "StringNull"))
}

// nullValueForBlock returns the appropriate types.XNull(...) expression for a
// nested block based on its nesting mode. It is used to initialize block fields
// that are present in the current schema but missing from the prior schema.
func nullValueForBlock(block ir.BlockIR) ast.Expr {
	elemType := astgen.CompositeLit(astgen.QualExpr("types", "ObjectType"), astgen.KeyValue("AttrTypes", objectAttrTypesMap(block.Schema)))
	switch block.NestingMode {
	case ir.NestingList:
		return astgen.Call(astgen.QualExpr("types", "ListNull"), elemType)
	case ir.NestingSet:
		return astgen.Call(astgen.QualExpr("types", "SetNull"), elemType)
	default:
		return astgen.Call(astgen.QualExpr("types", "ObjectNull"), objectAttrTypesMap(block.Schema))
	}
}

// schemaTypeExpr returns the Terraform Plugin Framework attr.Type expression for
// an IR schema. It is used when constructing collection/object null values and
// for the element types of collections.
func schemaTypeExpr(s ir.SchemaIR) ast.Expr {
	if merged := schema.MergedDiscriminatedUnion(s); merged != nil {
		s = *merged
	}
	if s.Collection != nil {
		elem := schemaTypeExpr(s.Collection.ElementType)
		switch s.Collection.Kind {
		case ir.List:
			return astgen.CompositeLit(astgen.QualExpr("types", "ListType"), astgen.KeyValue("ElemType", elem))
		case ir.Set:
			return astgen.CompositeLit(astgen.QualExpr("types", "SetType"), astgen.KeyValue("ElemType", elem))
		case ir.Map:
			return astgen.CompositeLit(astgen.QualExpr("types", "MapType"), astgen.KeyValue("ElemType", elem))
		}
	}
	if schema.IsObjectLike(s) {
		return astgen.CompositeLit(astgen.QualExpr("types", "ObjectType"), astgen.KeyValue("AttrTypes", objectAttrTypesMap(ir.ObjectSchemaIR{Attributes: s.Attributes, Blocks: s.Blocks})))
	}
	return primitiveAttrType(s.Type)
}

// objectAttrTypesMap returns map[string]attr.Type{...} for an object-like IR
// schema. It is used to construct types.ObjectNull values.
func objectAttrTypesMap(s ir.ObjectSchemaIR) ast.Expr {
	elems := make([]ast.Expr, 0, len(s.Attributes)+len(s.Blocks))
	for _, attr := range s.Attributes {
		elems = append(elems, astgen.KeyValueExpr(
			astgen.Lit(attr.Name),
			schemaTypeExpr(attr.Schema),
		))
	}
	for _, block := range s.Blocks {
		elems = append(elems, astgen.KeyValueExpr(
			astgen.Lit(block.Name),
			blockAttrTypeExpr(block),
		))
	}
	return astgen.CompositeLit(
		astgen.MapType(astgen.Ident("string"), astgen.QualExpr("attr", "Type")),
		elems...,
	)
}

// blockAttrTypeExpr returns the attr.Type expression for a nested block as it
// appears inside an Object attr.Type map.
func blockAttrTypeExpr(block ir.BlockIR) ast.Expr {
	attrTypes := objectAttrTypesMap(block.Schema)
	elemType := astgen.CompositeLit(astgen.QualExpr("types", "ObjectType"), astgen.KeyValue("AttrTypes", attrTypes))
	switch block.NestingMode {
	case ir.NestingList:
		return astgen.CompositeLit(astgen.QualExpr("types", "ListType"), astgen.KeyValue("ElemType", elemType))
	case ir.NestingSet:
		return astgen.CompositeLit(astgen.QualExpr("types", "SetType"), astgen.KeyValue("ElemType", elemType))
	default:
		return elemType
	}
}
