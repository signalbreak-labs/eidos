// Package schema holds the pure schema-to-Go mapping cores of the generator:
// model struct emission, value-mapper emission, custom-validator emission,
// JSON/XML conversion templates, and discriminated-union handling. The
// generator package wraps these cores into File-producing entry points; the
// package docstrings and identifier names here must stay consistent with what
// the generator emits, since generated field names and nested type names are
// derived in this package.
package schema

import (
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// SkipAttrForModel reports whether the attribute should be skipped in the model.
// It is a no-op hook today; attribute-level filtering is not wired, and
// all IR attributes are included in generated models.
func SkipAttrForModel(_ ir.AttributeIR) bool {
	return false
}

// IsPrimitiveSchema reports whether the schema describes a primitive value.
func IsPrimitiveSchema(s ir.SchemaIR) bool {
	return s.Type == ir.TypeString || s.Type == ir.TypeInt || s.Type == ir.TypeFloat || s.Type == ir.TypeBool || s.Type == ir.TypeDynamic
}

// HasElementType reports whether a collection with elements of schema s is an
// attribute with an element type, rather than one with nested attributes. The
// framework has no nested attributes for collections of collections. Elements
// that hold dynamic values are ruled out before (see ContainsNestedDynamic).
func HasElementType(s ir.SchemaIR) bool {
	return IsPrimitiveSchema(s) || s.Collection != nil
}

// IsObjectLike reports whether the schema describes an object with attributes
// or blocks.
func IsObjectLike(s ir.SchemaIR) bool {
	return len(s.Attributes) > 0 || len(s.Blocks) > 0
}
