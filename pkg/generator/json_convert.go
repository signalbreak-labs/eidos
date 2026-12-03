package generator

import (
	"go/ast"
	"maps"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/schema"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// JSONConvertFiles returns the generated conversions between the Terraform
// Plugin Framework model structs and JSON-ready maps, and the wire names that
// they use. Wired bodies build requests and apply responses with them, so no
// per-attribute mapping code has to be generated. The XML encoding is only
// there when a wired resource sends XML.
func JSONConvertFiles(provider *ir.ProviderIR) []File {
	files := []File{
		GoSource("internal/provider/json_convert.go", schema.JSONConvertSource),
		wireNamesFile(provider),
	}
	if AnyResourceXMLBody(provider.Resources) {
		files = append(files, GoSource("internal/provider/xml_convert.go", schema.XMLConvertSource))
	}
	return files
}

// wireNamesFile returns internal/provider/wire_names.go, which declares the
// wireNames of every model. Models and paths are sorted, so generation stays
// deterministic.
func wireNamesFile(provider *ir.ProviderIR) File {
	names := providerWireNames(provider)
	models := make([]ast.Expr, 0, len(names))
	for _, model := range slices.Sorted(maps.Keys(names)) {
		paths := make([]ast.Expr, 0, len(names[model]))
		for _, path := range slices.Sorted(maps.Keys(names[model])) {
			paths = append(paths, astgen.KeyValueExpr(astgen.Lit(path), astgen.Lit(names[model][path])))
		}
		models = append(models, astgen.KeyValueExpr(astgen.Lit(model), astgen.MultilineCompositeLit(nil, paths...)))
	}
	str := astgen.Ident("string")
	f := astgen.NewFile("provider")
	f.AddComment(
		"wireNames maps each generated model struct's nested attribute paths to the",
		"API's original property names when they differ from the snake_case Terraform",
		"attribute names. Paths are dot-joined tfsdk attribute names; collection",
		"elements are denoted with a \"*\" segment (e.g. \"modules.*.symbol\"). Request",
		"bodies and responses use the API's names for nested objects through this map.",
	)
	f.AddDecl(astgen.VarDeclGen(astgen.VarSpec("wireNames", nil,
		astgen.MultilineCompositeLit(astgen.MapType(str, astgen.MapType(str, str)), models...))))
	return GoCodeAST("internal/provider/wire_names.go", f.AST())
}

// providerWireNames returns the wireNames entries by model struct name.
func providerWireNames(provider *ir.ProviderIR) map[string]map[string]string {
	byModel := map[string]map[string]string{}
	for _, r := range provider.Resources {
		wireNamesForModel(byModel, resourceModelName(r), r.Schema)
	}
	for _, ds := range provider.DataSources {
		wireNamesForModel(byModel, dataSourceAPIModelName(ds), ds.Schema)
	}
	for _, a := range provider.Actions {
		wireNamesForModel(byModel, actionModelName(a), a.ConfigSchema)
	}
	for _, er := range provider.EphemeralResources {
		// The ephemeral model combines config and result attributes.
		wireNamesForModel(byModel, ephemeralResourceModelName(er), er.ConfigSchema)
		wireNamesForModel(byModel, ephemeralResourceModelName(er), er.ResultSchema)
	}
	return byModel
}

// wireNamesForModel records the wire names of a model's schema into byModel.
// Models with no wire-name differences are omitted, and repeated calls for the
// same model (ephemeral config + result) merge their entries.
func wireNamesForModel(byModel map[string]map[string]string, model string, s ir.ObjectSchemaIR) {
	m := map[string]string{}
	collectObjectWireNames(s, "", m)
	if len(m) == 0 {
		return
	}
	existing := byModel[model]
	if existing == nil {
		byModel[model] = m
		return
	}
	for k, v := range m {
		existing[k] = v
	}
}

// collectObjectWireNames records wire names for attributes whose wire name
// differs from the tfsdk name. Paths are dot-joined tfsdk attribute names;
// collection elements are denoted with a "*" segment (e.g. "modules.*.symbol").
func collectObjectWireNames(s ir.ObjectSchemaIR, prefix string, out map[string]string) {
	for _, attr := range s.Attributes {
		path := prefix + attr.Name
		if attr.WireName != "" && attr.WireName != attr.Name {
			out[path] = attr.WireName
		}
		if attr.WireDirection == ir.WireRequest && prefix != "" {
			// Responses never have the property. Top-level attributes say so
			// in the tag of their model field.
			out[path+"#request"] = "true"
		}
		collectSchemaWireNames(attr.Schema, path+".", out)
	}
	for _, block := range s.Blocks {
		path := prefix + block.Name + "."
		if block.NestingMode != ir.NestingSingle {
			path += "*."
		}
		collectObjectWireNames(block.Schema, path, out)
	}
}

// collectSchemaWireNames recurses into a schema node, threading the "*" path
// segment through collection elements so nested object elements resolve their
// wire names at the same path the generated conversion helpers use.
func collectSchemaWireNames(s ir.SchemaIR, prefix string, out map[string]string) {
	if s.Collection != nil {
		collectSchemaWireNames(s.Collection.ElementType, prefix+"*.", out)
		return
	}
	if s.Union != nil {
		for _, variant := range s.Union.Variants {
			collectSchemaWireNames(variant, prefix, out)
		}
		// The variants need not declare the discriminator themselves.
		if merged := schema.MergedDiscriminatedUnion(s); merged != nil {
			collectObjectWireNames(ir.ObjectSchemaIR{Attributes: merged.Attributes[:1]}, prefix, out)
		}
		return
	}
	if s.VariantUnion {
		// A variant object is marked with the reserved "#union" suffix (an
		// attribute name cannot contain "#"); the value lists the variant
		// attributes in spec order, the order the conversion tries them when
		// decoding a response value.
		names := make([]string, 0, len(s.Attributes))
		for _, attr := range s.Attributes {
			names = append(names, attr.Name)
		}
		out[strings.TrimSuffix(prefix, ".")+"#union"] = strings.Join(names, ",")
		if s.CutAlternatives {
			// The other alternatives recurse too deeply to be in the schema.
			out[strings.TrimSuffix(prefix, ".")+"#cut"] = "true"
		}
	}
	collectObjectWireNames(ir.ObjectSchemaIR{Attributes: s.Attributes, Blocks: s.Blocks}, prefix, out)
}
