package generator

import (
	"go/ast"
	"slices"
	"sort"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/schema"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// The generated internal/provider/json_state.go (schema.JSONStateSource) holds
// the rules by which wired resources build requests and settle state. This
// file generates what it needs to know about each resource: fieldRules, and
// the properties that an operation's request body must not have.

// The values of the generated fieldRules; they match the constants in
// json_state.go.
const (
	fieldWriteOnly = "fieldWriteOnly"
	fieldAlways    = "fieldAlways"
	fieldOmitted   = "fieldOmitted"
	fieldKept      = "fieldKept"
)

// JSONStateFile returns internal/provider/json_state.go. It is emitted when a
// resource is wired.
func JSONStateFile() File {
	return GoSource("internal/provider/json_state.go", schema.JSONStateSource)
}

// UploadFile returns internal/provider/upload.go. It is emitted when
// AnyResourceUploadsFile.
func UploadFile() File {
	return GoSource("internal/provider/upload.go", schema.UploadSource)
}

// AnyResourceUploadsFile reports whether a wired resource sends a file.
func AnyResourceUploadsFile(resources []ir.ResourceIR) bool {
	return slices.ContainsFunc(resources, func(r ir.ResourceIR) bool {
		plan := planResourceWiring(r)
		return plan.wired && plan.needsMultipartFile
	})
}

// FieldRulesFile returns internal/provider/field_rules.go, which declares the
// fieldRules of every wired resource.
func FieldRulesFile(resources []ir.ResourceIR) File {
	f := astgen.NewFile("provider")
	rulesType := astgen.MapType(astgen.Ident("string"), astgen.Ident("string"))
	var models []ast.Expr
	for _, r := range sortedResources(resources) {
		if !planResourceWiring(r).wired {
			continue
		}
		rules := resourceFieldRules(r)
		if len(rules) == 0 {
			continue
		}
		paths := make([]string, 0, len(rules))
		for path := range rules {
			paths = append(paths, path)
		}
		sort.Strings(paths)
		entries := make([]ast.Expr, 0, len(paths))
		for _, path := range paths {
			entries = append(entries, astgen.KeyValueExpr(astgen.Lit(path), astgen.Ident(rules[path])))
		}
		models = append(models, astgen.KeyValueExpr(astgen.Lit(resourceModelName(r)), astgen.MultilineCompositeLit(nil, entries...)))
	}
	f.AddComment("fieldRules says, for each resource model, how the attributes at the given paths (the same paths as in wireNames) are treated when a response is turned into state. See the constants in json_state.go.")
	f.AddDecl(astgen.VarDeclGen(astgen.VarSpec("fieldRules", nil,
		astgen.MultilineCompositeLit(astgen.MapType(astgen.Ident("string"), rulesType), models...))))
	return GoCodeAST("internal/provider/field_rules.go", f.AST())
}

// sortedResources returns the resources sorted by model name.
func sortedResources(resources []ir.ResourceIR) []ir.ResourceIR {
	out := slices.Clone(resources)
	sort.SliceStable(out, func(i, j int) bool { return resourceModelName(out[i]) < resourceModelName(out[j]) })
	return out
}

// resourceFieldRules returns the fieldRules entries of a resource model.
func resourceFieldRules(r ir.ResourceIR) map[string]string {
	rules := map[string]string{}
	identity := resourceIdentityFields(r)
	for _, attr := range r.Schema.Attributes {
		collectFieldRules(attr, attr.Name, false, rules)
		// The identifying attributes are what addresses the object: they can
		// not be cleared, and a response without them is not the full object.
		if identity[naming.GoFieldName(attr.Name)] && attr.ReadPresence != "" && !attr.WriteOnly {
			rules[attr.Name] = fieldAlways
		}
	}
	return rules
}

func collectFieldRules(attr ir.AttributeIR, path string, sensitive bool, rules map[string]string) {
	sensitive = sensitive || attr.Sensitive
	switch {
	case attr.WriteOnly:
		rules[path] = fieldWriteOnly
		return
	case attr.ReadPresence == ir.ReadAlways:
		rules[path] = fieldAlways
	case attr.ReadPresence == ir.ReadOptional && (sensitive || attr.Required):
		rules[path] = fieldKept
	case attr.ReadPresence == ir.ReadOptional:
		rules[path] = fieldOmitted
	}
	collectSchemaFieldRules(attr.Schema, path, sensitive, rules)
}

func collectSchemaFieldRules(s ir.SchemaIR, path string, sensitive bool, rules map[string]string) {
	if s.Collection != nil {
		collectSchemaFieldRules(s.Collection.ElementType, path+".*", sensitive, rules)
		return
	}
	for _, attr := range s.Attributes {
		collectFieldRules(attr, path+"."+attr.Name, sensitive, rules)
	}
}

// resourceIdentityFields returns the model fields that identify the remote
// object: its identifier, and the fields that address it.
func resourceIdentityFields(r ir.ResourceIR) map[string]bool {
	fields := resourceAddressFields(r)
	if info := resourceIDFieldInfo(r); info.found {
		fields[info.field] = true
	}
	return fields
}

// resourceAddressFields returns the model fields that requests need to reach
// the remote object: what fills the paths of its read, update and delete
// operations, and what it is looked up by when the read returns a list.
func resourceAddressFields(r ir.ResourceIR) map[string]bool {
	fields := map[string]bool{}
	plan := planResourceWiring(r)
	if info := resourceIDFieldInfo(r); info.found && plan.read.responseIsCollection {
		fields[info.field] = true
	}
	for _, op := range []crudOperationPlan{plan.read, plan.updateOp, plan.delete} {
		for _, sub := range op.subs {
			if sub.field != "" {
				fields[sub.field] = true
			}
		}
	}
	return fields
}

// hasWriteOnly reports whether attrs contain a write-only attribute at any
// depth.
func hasWriteOnly(attrs []ir.AttributeIR) bool {
	return slices.ContainsFunc(attrs, func(a ir.AttributeIR) bool {
		s := a.Schema
		for s.Collection != nil {
			s = s.Collection.ElementType
		}
		return a.WriteOnly || hasWriteOnly(s.Attributes)
	})
}

// operationBodyOmissions returns the paths of wire names that must not be in
// the operation's request body: what its schema does not accept, what only
// exists in Terraform or supplies parameters, and what only the API sets.
func operationBodyOmissions(r ir.ResourceIR, op ir.OperationMappingIR) [][]string {
	omit := slices.Clone(op.BodyOmit)
	for _, attr := range r.Schema.Attributes {
		omit = append(omit, attributeBodyOmissions(attr, nil)...)
	}
	slices.SortFunc(omit, slices.Compare)
	omit = slices.CompactFunc(omit, slices.Equal)
	// A path below another one is already gone with it.
	return slices.DeleteFunc(slices.Clone(omit), func(path []string) bool {
		return slices.ContainsFunc(omit, func(other []string) bool {
			return len(other) < len(path) && slices.Equal(other, path[:len(other)])
		})
	})
}

// attributeWirePath returns the path of wire names to attr, which is in the
// object at the path parent.
func attributeWirePath(attr ir.AttributeIR, parent []string) []string {
	path := slices.Clip(parent)
	if attr.WirePath != "" {
		path = append(path, attr.WirePath)
	}
	if attr.WireName != "" {
		return append(path, attr.WireName)
	}
	return append(path, attr.Name)
}

func attributeBodyOmissions(attr ir.AttributeIR, parent []string) [][]string {
	if attr.WireDirection == ir.WireResponse {
		// It is never sent, and the property of its name that is sent belongs
		// to another attribute.
		return nil
	}
	path := attributeWirePath(attr, parent)
	if attr.PathParam || attr.Parameter != "" || attr.VersionOf != "" || attr.ComputedOnly() {
		return [][]string{path}
	}
	s := attr.Schema
	for s.Collection != nil {
		s, path = s.Collection.ElementType, append(path, "*")
	}
	if s.VariantUnion {
		// The value is sent as one of the alternatives, at the same path, so a
		// path cannot say which of them it is about.
		return nil
	}
	var omit [][]string
	for _, child := range s.Attributes {
		omit = append(omit, attributeBodyOmissions(child, path)...)
	}
	return omit
}

// omitFromBodyStmt emits omitFromBody(body, []string{...}, ...), or nothing
// when there is nothing to omit.
func omitFromBodyStmt(omit [][]string) []ast.Stmt {
	if len(omit) == 0 {
		return nil
	}
	args := []ast.Expr{astgen.Ident("body")}
	for _, path := range omit {
		names := make([]ast.Expr, len(path))
		for i, name := range path {
			names[i] = astgen.Lit(name)
		}
		args = append(args, astgen.CompositeLit(astgen.SliceType(astgen.Ident("string")), names...))
	}
	return []ast.Stmt{astgen.ExprStmt(astgen.Call(astgen.Ident("omitFromBody"), args...))}
}
