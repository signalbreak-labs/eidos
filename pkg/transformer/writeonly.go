package transformer

import (
	"fmt"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// ApplyWriteOnlyAttributes processes the attributes of an object schema, marking
// write-only request properties as WriteOnly + Sensitive and ensuring each has
// a companion _wo_version Int64 attribute.
//
// Per PROJECT_DESIGN.md Section 8.10, a write-only argument follows a versioned
// pattern:
//   - The attribute is renamed with a "_wo" suffix (e.g. "password" -> "password_wo").
//   - The attribute has WriteOnly and Sensitive set to true.
//   - A companion "<name>_wo_version" Int64 attribute tracks the version of the
//     write-only value and is used to signal Terraform to send a new value.
//
// The transformation is applied recursively to nested object schemas and blocks.
// An attribute that Terraform does not allow to be write-only stays a Sensitive
// one, which is stored in the state. Diagnostics about that and about naming
// conflicts are discarded; use ApplyWriteOnlyAttributesWithDiagnostics to
// collect them.
func ApplyWriteOnlyAttributes(obj *ir.ObjectSchemaIR) {
	ApplyWriteOnlyAttributesWithDiagnostics(obj, nil)
}

// ApplyWriteOnlyAttributesWithDiagnostics is like ApplyWriteOnlyAttributes but
// appends warnings to diags when an attribute cannot be write-only, or when the
// documented naming convention cannot be satisfied, e.g. when a
// write-only "password" cannot be renamed to "password_wo" because that name is
// already in use.
func ApplyWriteOnlyAttributesWithDiagnostics(obj *ir.ObjectSchemaIR, diags *diagnostics.Diagnostics) {
	applyWriteOnly(obj, "", "", diags)
}

// applyWriteOnly is ApplyWriteOnlyAttributesWithDiagnostics for the object at
// path. obstacle says why none of its attributes can be write-only, if that is
// so.
func applyWriteOnly(obj *ir.ObjectSchemaIR, path, obstacle string, diags *diagnostics.Diagnostics) {
	if obj == nil {
		return
	}

	seen := make(map[string]struct{}, len(obj.Attributes))
	for _, attr := range obj.Attributes {
		seen[attr.Name] = struct{}{}
	}

	var result []ir.AttributeIR
	for i := range obj.Attributes {
		attr := &obj.Attributes[i]
		if isWriteOnly(attr) {
			applyWriteOnlyAttribute(attr, path, obstacle, seen, diags)
		}
		result = append(result, *attr)

		if !attr.WriteOnly {
			continue
		}

		companionName := attr.Name + "_version"
		if _, exists := seen[companionName]; exists {
			if attr.ForceNew {
				warn(diags, "Write-only attribute cannot force replacement", fmt.Sprintf(
					"%q is write-only and forces replacement, but the name of its version attribute %q is in use. "+
						"Terraform plans no value for a write-only attribute, so a change of it does not replace the object.",
					path+attr.Name, path+companionName))
			}
			continue
		}
		seen[companionName] = struct{}{}

		// Terraform plans no value for a write-only attribute, so a change
		// can only force replacement through the version.
		result[len(result)-1].ForceNew = false
		result = append(result, ir.AttributeIR{
			Name:        companionName,
			Description: fmt.Sprintf("Increment this value when %s changes.", attr.Name),
			Optional:    true,
			Schema:      ir.SchemaIR{Type: ir.TypeInt},
			VersionOf:   attr.Name,
			ForceNew:    attr.ForceNew,
		})
	}

	obj.Attributes = result

	// Recurse into nested object schemas and blocks. The children of a
	// write-only attribute are all write-only already, and are sent with it.
	for i := range obj.Attributes {
		attr := &obj.Attributes[i]
		if attr.WriteOnly {
			continue
		}
		inner := obstacle
		if attr.Computed {
			inner = fmt.Sprintf("the API also sets the object %q that contains it", path+attr.Name)
		}
		applyWriteOnlyRecursive(&attr.Schema, path+attr.Name+".", inner, diags)
	}
	for i := range obj.Blocks {
		inner := obstacle
		if obj.Blocks[i].NestingMode == ir.NestingSet {
			inner = setObstacle
		}
		applyWriteOnly(&obj.Blocks[i].Schema, path+obj.Blocks[i].Name+".", inner, diags)
	}
}

// applyWriteOnlyAttribute makes attr, which is in the object at path, a
// write-only argument, or a sensitive one when there is an obstacle. seen has
// the names that the object's attributes use.
func applyWriteOnlyAttribute(attr *ir.AttributeIR, path, obstacle string, seen map[string]struct{}, diags *diagnostics.Diagnostics) {
	// AttributeIR is the single source of truth for attribute flags; the
	// embedded SchemaIR no longer duplicates them.
	attr.Sensitive = true
	if obstacle == "" {
		obstacle = writeOnlyObstacle(attr.Schema)
	}
	if obstacle != "" {
		attr.WriteOnly = false
		warn(diags, "Write-only property is stored in the state", fmt.Sprintf(
			"%q is a write-only property, but Terraform does not allow a write-only argument here, because %s. "+
				"It is generated as a sensitive argument instead: Terraform hides its value, but stores it in the plan and the state.",
			path+attr.Name, obstacle))
		return
	}
	markWriteOnlyTree(attr)

	// Rename to the _wo suffix unless already present.
	if strings.HasSuffix(attr.Name, "_wo") {
		return
	}
	woName := attr.Name + "_wo"
	if _, conflict := seen[woName]; conflict {
		// The _wo name is already taken, so the attribute keeps its
		// original name (still WriteOnly) and its companion becomes
		// "<name>_version" instead of "<name>_wo_version". Surface a warning so
		// the naming-convention violation is not silent.
		warn(diags, "Write-only attribute cannot be renamed to _wo suffix", fmt.Sprintf(
			"write-only attribute %q could not be renamed to %q because the name is already in use; "+
				"the companion version attribute will be %q instead of %q",
			attr.Name, woName, attr.Name+"_version", woName+"_version"))
		return
	}
	if attr.WireName == "" {
		attr.WireName = attr.Name
	}
	attr.Name = woName
	seen[woName] = struct{}{}
}

// setObstacle is the reason why nothing in a set can be write-only.
const setObstacle = "it is part of a set"

// writeOnlyObstacle returns why an attribute with schema s cannot be
// write-only, or "". The framework has no write-only sets, and everything in a
// write-only attribute must be write-only too.
func writeOnlyObstacle(s ir.SchemaIR) string {
	if s.Union != nil {
		return "it can have several types"
	}
	if s.Collection != nil {
		if s.Collection.Kind == ir.Set {
			return "it is a set or contains one"
		}
		s = s.Collection.ElementType
	}
	for _, attr := range s.Attributes {
		if reason := writeOnlyObstacle(attr.Schema); reason != "" {
			return reason
		}
	}
	return ""
}

// markWriteOnlyTree makes an attribute and everything in it write-only. The
// framework forbids WriteOnly together with Computed (a write-only argument is
// user-supplied, never provider-computed), so Computed is dropped.
func markWriteOnlyTree(attr *ir.AttributeIR) {
	attr.WriteOnly = true
	attr.Computed = false
	attr.Optional = !attr.Required
	s := &attr.Schema
	for s.Collection != nil {
		s = &s.Collection.ElementType
	}
	for i := range s.Attributes {
		markWriteOnlyTree(&s.Attributes[i])
	}
}

// warn appends a warning to diags, which can be nil.
func warn(diags *diagnostics.Diagnostics, summary, detail string) {
	if diags != nil {
		*diags = diags.Append(diagnostics.Diagnostic{Severity: diagnostics.Warning, Summary: summary, Detail: detail})
	}
}

// isWriteOnly reports whether an attribute represents a write-only request
// property. The AttributeIR flag is the single source of truth; the embedded
// SchemaIR no longer carries a duplicate copy.
func isWriteOnly(attr *ir.AttributeIR) bool {
	if attr == nil {
		return false
	}
	return attr.WriteOnly
}

// applyWriteOnlyRecursive applies write-only processing to nested schema nodes
// reachable from schema: object schemas, collection element types, and union
// variants.
func applyWriteOnlyRecursive(schema *ir.SchemaIR, path, obstacle string, diags *diagnostics.Diagnostics) {
	if schema == nil {
		return
	}

	if len(schema.Attributes) > 0 || len(schema.Blocks) > 0 {
		obj := ir.ObjectSchemaIR{
			Attributes:        schema.Attributes,
			Blocks:            schema.Blocks,
			DependentRequired: schema.DependentRequired,
		}
		applyWriteOnly(&obj, path, obstacle, diags)
		schema.Attributes = obj.Attributes
		schema.Blocks = obj.Blocks
	}

	if schema.Collection != nil {
		if schema.Collection.Kind == ir.Set {
			obstacle = setObstacle
		}
		applyWriteOnlyRecursive(&schema.Collection.ElementType, path, obstacle, diags)
	}

	if schema.Union != nil {
		for i := range schema.Union.Variants {
			applyWriteOnlyRecursive(&schema.Union.Variants[i], path, obstacle, diags)
		}
	}

	if schema.Not != nil {
		applyWriteOnlyRecursive(schema.Not, path, obstacle, diags)
	}
	if schema.IfSchema != nil {
		applyWriteOnlyRecursive(schema.IfSchema, path, obstacle, diags)
	}
	if schema.ThenSchema != nil {
		applyWriteOnlyRecursive(schema.ThenSchema, path, obstacle, diags)
	}
	if schema.ElseSchema != nil {
		applyWriteOnlyRecursive(schema.ElseSchema, path, obstacle, diags)
	}
	for _, dep := range schema.DependentSchemas {
		applyWriteOnlyRecursive(dep, path, obstacle, diags)
	}
	for _, pp := range schema.PatternProperties {
		applyWriteOnlyRecursive(pp, path, obstacle, diags)
	}
	if schema.PropertyNames != nil {
		applyWriteOnlyRecursive(schema.PropertyNames, path, obstacle, diags)
	}
	if schema.UnevaluatedProperties != nil {
		applyWriteOnlyRecursive(schema.UnevaluatedProperties, path, obstacle, diags)
	}
}
