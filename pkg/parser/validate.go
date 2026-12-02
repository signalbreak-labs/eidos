package parser

import (
	"fmt"
	"strings"
)

// ptrNodeLoc returns a pointer to the source location of n.
func ptrNodeLoc(n Node) *SourceLocation {
	loc := nodeLoc(n)
	return &loc
}

// schemaTypeString extracts a type name from a schema "type" scalar. It treats
// the YAML/JSON null scalar as the string "null" because OpenAPI 3.1 allows
// "null" in a type array, while ordinary string coercion would discard it. A
// number or boolean cannot name a type, so it is not coerced.
func schemaTypeString(n Node) (string, bool) {
	s, ok := n.(*ScalarNode)
	if !ok {
		return "", false
	}
	if s.Value == nil && strings.EqualFold(s.Raw, "null") {
		return "null", true
	}
	name, ok := s.Value.(string)
	return name, ok
}

// canonicalSchemaType returns the canonical JSON Schema primitive for a raw
// schema `type` value. Recognized-but-noncanonical spellings are normalized
// rather than warned on: capitalization variants ("String",
// "BOOLEAN") map to their lowercase primitives, and "long" — a widespread
// informal alias for a 64-bit integer in vendor specs — maps to "integer".
// ok=false when raw is not a recognized primitive spelling at all.
func canonicalSchemaType(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "array", "boolean", "integer", "number", "object", "string", "null", "file", "long":
		if s == "long" {
			return "integer", true
		}
		return s, true
	}
	return "", false
}

// Validate performs structural validation and semantic checks against an
// already-converted Spec and its original raw AST. It returns diagnostics for
// missing required fields, invalid local $ref values, unsupported keywords
// (Info — the parser ignores them, so they only restate vendor extensions), and
// type mismatches. Every diagnostic carries a source location when possible.
func Validate(root Node, spec *Spec, version Version) []Diagnostic {
	if spec == nil {
		return nil
	}
	diags := validateRequired(spec, version)
	if root != nil {
		resolver := spec.refs
		if resolver == nil {
			resolver = newRefResolver(root, version)
		}
		diags = append(diags, resolver.diags...)
		diags = append(diags, validateObjects(resolver, version)...)
		diags = append(diags, validateTypes(root, version)...)
		diags = append(diags, validateDuplicateKeys(root)...)
	}
	return locateDiagnostics(root, diags)
}

// validateDuplicateKeys walks the raw AST and emits a warning for every mapping
// that contains a duplicate key. Duplicate keys are invalid in both JSON and
// YAML; the converters resolve them last-wins (matching encoding/json and
// yaml.v3), while $ref resolution previously saw the first occurrence — two
// inconsistent views of one document. The warning makes the collapse loud, and
// findMapEntry/findEntryValue now agree with the converters on last-wins.
func validateDuplicateKeys(root Node) []Diagnostic {
	var diags []Diagnostic
	var walk func(n Node)
	walk = func(n Node) {
		if n == nil {
			return
		}
		switch v := n.(type) {
		case *MapNode:
			seen := make(map[string]bool, len(v.Entries))
			for _, e := range v.Entries {
				key, ok := entryKey(e)
				if !ok {
					continue
				}
				if seen[key] {
					diags = append(diags, Diagnostic{
						Severity:       SeverityWarning,
						Summary:        "Duplicate mapping key",
						Detail:         fmt.Sprintf("Mapping key %q appears more than once; the last occurrence wins.", key),
						SourceLocation: &e.Key.SourceLocation,
					})
				}
				seen[key] = true
				walk(e.Value)
			}
		case *SequenceNode:
			for _, item := range v.Items {
				walk(item)
			}
		}
	}
	walk(root)
	return diags
}

// validateRequired checks that the spec satisfies OpenAPI/Swagger required
// top-level and nested requirements.
func validateRequired(spec *Spec, version Version) []Diagnostic {
	var diags []Diagnostic

	switch version {
	case Version2_0:
		if spec.Swagger == "" {
			diags = append(diags, Diagnostic{
				Severity:       SeverityError,
				Summary:        "Missing required field",
				Detail:         "swagger version string is required.",
				SourceLocation: &spec.SourceLocation,
			})
		}
	case Version3_0, Version3_1:
		if spec.OpenAPI == "" {
			diags = append(diags, Diagnostic{
				Severity:       SeverityError,
				Summary:        "Missing required field",
				Detail:         "openapi version string is required.",
				SourceLocation: &spec.SourceLocation,
			})
		}
	}

	if version == Version2_0 || version == Version3_0 {
		// A missing 'paths' key produces a nil map; an empty 'paths:' value in YAML
		// produces a non-nil empty map, which is valid and therefore not reported.
		if spec.Paths == nil {
			diags = append(diags, Diagnostic{
				Severity:       SeverityError,
				Summary:        "Missing required field",
				Detail:         "paths is required.",
				SourceLocation: &spec.SourceLocation,
			})
		}
	}

	if spec.Info == nil {
		diags = append(diags, Diagnostic{
			Severity:       SeverityError,
			Summary:        "Missing required field",
			Detail:         "OpenAPI document is missing the required 'info' object.",
			SourceLocation: &spec.SourceLocation,
		})
	} else {
		if spec.Info.Title == "" {
			diags = append(diags, Diagnostic{
				Severity:       SeverityError,
				Summary:        "Missing required field",
				Detail:         "info.title is required.",
				SourceLocation: &spec.Info.SourceLocation,
			})
		}
		if spec.Info.Version == "" {
			diags = append(diags, Diagnostic{
				Severity:       SeverityError,
				Summary:        "Missing required field",
				Detail:         "info.version is required.",
				SourceLocation: &spec.Info.SourceLocation,
			})
		}
	}

	return diags
}

// keySet describes the allowed keys for an OpenAPI object and the human-readable
// object name used in diagnostics.
type keySet struct {
	name    string
	allowed map[string]bool
}

// validateTypes checks that major OpenAPI objects have the expected structural
// type. Emits an error when a required object is a scalar, a sequence is
// expected, etc.
func validateTypes(root Node, version Version) []Diagnostic {
	var diags []Diagnostic
	if root == nil {
		return diags
	}

	m, ok := root.(*MapNode)
	if !ok {
		return diags
	}

	diags = append(diags, validateTopLevelTypes(m, version)...)
	diags = append(diags, validateInfoStringTypes(m)...)
	diags = append(diags, validateNamedMapObjectTypes(m, "paths", "paths.%s")...)
	diags = append(diags, validateSequenceObjectTypes(m, "servers", "servers[%d]")...)
	diags = append(diags, validateSequenceObjectTypes(m, "tags", "tags[%d]")...)
	if version != Version2_0 {
		diags = append(diags, validateNamedMapObjectTypes(m, "components", "components.%s")...)
	}

	return diags
}

func validateTopLevelTypes(m *MapNode, version Version) []Diagnostic {
	var diags []Diagnostic
	expectObject := func(key, objName string) {
		node := findMapEntry(m, key)
		if node == nil {
			return
		}
		if _, ok := node.Value.(*MapNode); !ok {
			diags = append(diags, Diagnostic{
				Severity:       SeverityError,
				Summary:        "Invalid OpenAPI structure",
				Detail:         fmt.Sprintf("%s must be an object, got %s", objName, describeNode(node.Value)),
				SourceLocation: ptrNodeLoc(node.Value),
			})
		}
	}
	expectArray := func(key, objName string) {
		node := findMapEntry(m, key)
		if node == nil {
			return
		}
		if _, ok := node.Value.(*SequenceNode); !ok {
			diags = append(diags, Diagnostic{
				Severity:       SeverityError,
				Summary:        "Invalid OpenAPI structure",
				Detail:         fmt.Sprintf("%s must be an array, got %s", objName, describeNode(node.Value)),
				SourceLocation: ptrNodeLoc(node.Value),
			})
		}
	}

	expectObject("info", "info")
	expectObject("paths", "paths")
	expectArray("servers", "servers")
	expectArray("tags", "tags")
	if version != Version2_0 {
		expectObject("components", "components")
		expectObject("webhooks", "webhooks")
	}
	return diags
}

func validateInfoStringTypes(m *MapNode) []Diagnostic {
	var diags []Diagnostic
	infoNode := findMapEntry(m, "info")
	if infoNode == nil {
		return diags
	}
	infoMap, ok := infoNode.Value.(*MapNode)
	if !ok {
		return diags
	}
	for _, pair := range []struct{ key, objName string }{
		{"title", "info.title"},
		{"version", "info.version"},
	} {
		e := findMapEntry(infoMap, pair.key)
		if e == nil || e.Value == nil {
			continue
		}
		diags = append(diags, typeMismatchStringDiag(e.Value, pair.objName)...)
	}
	return diags
}

func typeMismatchStringDiag(val Node, objName string) []Diagnostic {
	switch v := val.(type) {
	case *ScalarNode:
		if _, ok := asString(v); ok {
			return nil
		}
		return []Diagnostic{{
			Severity:       SeverityError,
			Summary:        "Type mismatch",
			Detail:         fmt.Sprintf("%s must be a string, got non-string scalar", objName),
			SourceLocation: ptrNodeLoc(v),
		}}
	case *MapNode:
		return []Diagnostic{{
			Severity:       SeverityError,
			Summary:        "Type mismatch",
			Detail:         fmt.Sprintf("%s must be a string, got an object", objName),
			SourceLocation: ptrNodeLoc(v),
		}}
	case *SequenceNode:
		return []Diagnostic{{
			Severity:       SeverityError,
			Summary:        "Type mismatch",
			Detail:         fmt.Sprintf("%s must be a string, got an array", objName),
			SourceLocation: ptrNodeLoc(v),
		}}
	}
	return nil
}

func validateNamedMapObjectTypes(m *MapNode, field, detailFormat string) []Diagnostic {
	var diags []Diagnostic
	node := findMapEntry(m, field)
	if node == nil {
		return diags
	}
	childMap, ok := node.Value.(*MapNode)
	if !ok {
		return diags
	}
	for _, e := range childMap.Entries {
		key := keyString(e.Key)
		if e.Key == nil || isExtensionKey(key) || key == "$ref" {
			continue
		}
		if _, ok := e.Value.(*MapNode); !ok {
			severity := SeverityError
			if describeNode(e.Value) == "null" {
				// An empty entry declares nothing, so nothing is lost.
				severity = SeverityWarning
			}
			diags = append(diags, Diagnostic{
				Severity:       severity,
				Summary:        "Invalid OpenAPI structure",
				Detail:         fmt.Sprintf(detailFormat+" must be an object, got %s", key, describeNode(e.Value)),
				SourceLocation: ptrNodeLoc(e.Value),
			})
		}
	}
	return diags
}

func validateSequenceObjectTypes(m *MapNode, field, detailFormat string) []Diagnostic {
	var diags []Diagnostic
	node := findMapEntry(m, field)
	if node == nil {
		return diags
	}
	seq, ok := node.Value.(*SequenceNode)
	if !ok {
		return diags
	}
	for i, item := range seq.Items {
		if _, ok := item.(*MapNode); !ok {
			diags = append(diags, Diagnostic{
				Severity:       SeverityError,
				Summary:        "Invalid OpenAPI structure",
				Detail:         fmt.Sprintf(detailFormat+" must be an object, got %s", i, describeNode(item)),
				SourceLocation: ptrNodeLoc(item),
			})
		}
	}
	return diags
}

// checkSchemaTypeEntry reports an invalid "type" keyword on a schema-like
// object: one that is neither a primitive type name nor, in 3.1, a list of them.
func checkSchemaTypeEntry(m *MapNode, version Version, diags *[]Diagnostic) {
	e := mapEntry(m, "type")
	if e == nil {
		return
	}
	stv := &schemaTypeValidator{version: version, diags: diags}
	stv.checkTypeValue(e.Value)
}

type schemaTypeValidator struct {
	version Version
	diags   *[]Diagnostic
}

func (stv *schemaTypeValidator) valid(typ string) bool {
	switch typ {
	case "array", "boolean", "integer", "number", "object", "string":
		return true
	case "file":
		return stv.version == Version2_0
	case "null":
		// `null` is a first-class JSON Schema primitive only in OpenAPI 3.1
		// (JSON Schema Core 2020-12). In 3.0 the mechanism is `nullable: true`,
		// and a standalone `type: null` is not valid, so the validator flags it
		// rather than silently accepting it.
		return stv.version == Version3_1
	}
	return false
}

func (stv *schemaTypeValidator) checkTypeValue(val Node) {
	switch v := val.(type) {
	case *ScalarNode:
		stv.checkScalarType(v)
	case *SequenceNode:
		stv.checkSequenceType(v)
	default:
		*stv.diags = append(*stv.diags, Diagnostic{
			Severity:       SeverityError,
			Summary:        "Type mismatch",
			Detail:         "schema type must be a string or an array of strings.",
			SourceLocation: ptrNodeLoc(v),
		})
	}
}

func (stv *schemaTypeValidator) checkScalarType(val *ScalarNode) {
	if s, ok := schemaTypeString(val); ok {
		if stv.valid(s) {
			return
		}
		if canonical, ok := canonicalSchemaType(s); ok && stv.valid(canonical) {
			// Recognized noncanonical spelling (e.g. "String", "long"). The
			// converters normalize it into the canonical primitive, so the
			// generated attribute keeps a real type instead of degrading to
			// Dynamic; surface the rewrite as Info, not Warning.
			*stv.diags = append(*stv.diags, Diagnostic{
				Severity:       SeverityInfo,
				Summary:        "Normalized schema type",
				Detail:         fmt.Sprintf("schema type %q is not a canonical JSON Schema primitive type; treating it as %q.", s, canonical),
				SourceLocation: ptrNodeLoc(val),
			})
			return
		}
		*stv.diags = append(*stv.diags, Diagnostic{
			Severity:       SeverityWarning,
			Summary:        "Unsupported schema type",
			Detail:         fmt.Sprintf("schema type %q is not a recognized JSON Schema primitive type.", s),
			SourceLocation: ptrNodeLoc(val),
		})
		return
	}
	*stv.diags = append(*stv.diags, Diagnostic{
		Severity:       SeverityError,
		Summary:        "Type mismatch",
		Detail:         "schema type must be a string or an array of strings.",
		SourceLocation: ptrNodeLoc(val),
	})
}

func (stv *schemaTypeValidator) checkSequenceType(val *SequenceNode) {
	if stv.version != Version3_1 {
		*stv.diags = append(*stv.diags, Diagnostic{
			// The list has only one possible reading, so it does not block
			// generation.
			Severity:       SeverityWarning,
			Summary:        "Type mismatch",
			Detail:         "schema type as an array is only supported in OpenAPI 3.1; it is read the way 3.1 defines it.",
			SourceLocation: ptrNodeLoc(val),
		})
	}
	for i, item := range val.Items {
		if s, ok := schemaTypeString(item); ok {
			if stv.valid(s) || s == "null" {
				continue
			}
			if canonical, ok := canonicalSchemaType(s); ok && stv.valid(canonical) {
				*stv.diags = append(*stv.diags, Diagnostic{
					Severity:       SeverityInfo,
					Summary:        "Normalized schema type",
					Detail:         fmt.Sprintf("schema type array entry %d (%q) is not a canonical JSON Schema primitive type; treating it as %q.", i, s, canonical),
					SourceLocation: ptrNodeLoc(item),
				})
				continue
			}
			*stv.diags = append(*stv.diags, Diagnostic{
				Severity:       SeverityWarning,
				Summary:        "Unsupported schema type",
				Detail:         fmt.Sprintf("schema type array entry %d (%q) is not a recognized JSON Schema primitive type.", i, s),
				SourceLocation: ptrNodeLoc(item),
			})
		} else {
			*stv.diags = append(*stv.diags, Diagnostic{
				Severity:       SeverityError,
				Summary:        "Type mismatch",
				Detail:         fmt.Sprintf("schema type array entry %d must be a string", i),
				SourceLocation: ptrNodeLoc(item),
			})
		}
	}
}

func isHTTPMethod(s string) bool {
	switch strings.ToLower(s) {
	case "get", "put", "post", "delete", "options", "head", "patch", "trace":
		return true
	}
	return false
}

// knownKeys defines allowed object keys per OpenAPI version. The sets include
// both common OpenAPI fields and version-specific extensions recognized by this
// parser.
var knownKeys = map[Version]map[string]keySet{
	Version2_0: {
		"root": {
			name: "Swagger 2.0 root object",
			allowed: map[string]bool{
				"swagger": true, "info": true, "host": true, "basePath": true,
				"schemes": true, "consumes": true, "produces": true, "paths": true,
				"definitions": true, "parameters": true, "responses": true,
				"securityDefinitions": true, "security": true, "tags": true,
				"externalDocs": true,
			},
		},
		"info": {
			name: "info object",
			allowed: map[string]bool{
				"title": true, "description": true, "termsOfService": true,
				"contact": true, "license": true, "version": true,
			},
		},
		"contact": {
			name:    "contact object",
			allowed: map[string]bool{"name": true, "url": true, "email": true},
		},
		"license": {
			name:    "license object",
			allowed: map[string]bool{"name": true, "url": true},
		},
		"server": {
			name:    "server object",
			allowed: map[string]bool{"url": true, "description": true, "variables": true},
		},
		"serverVariable": {
			name:    "server variable object",
			allowed: map[string]bool{"enum": true, "default": true, "description": true},
		},
		"pathItem": {
			name: "path item object",
			allowed: map[string]bool{
				"$ref": true, "get": true, "put": true, "post": true, "delete": true,
				"options": true, "head": true, "patch": true, "parameters": true,
			},
		},
		"operation": {
			name: "operation object",
			allowed: map[string]bool{
				"tags": true, "summary": true, "description": true,
				"externalDocs": true, "operationId": true, "consumes": true,
				"produces": true, "parameters": true, "responses": true,
				"schemes": true, "deprecated": true, "security": true,
			},
		},
		"parameter": {
			name: "parameter object",
			allowed: map[string]bool{
				"name": true, "in": true, "description": true, "required": true,
				"schema": true, "type": true, "format": true, "items": true,
				"collectionFormat": true, "default": true, "maximum": true,
				"exclusiveMaximum": true, "minimum": true, "exclusiveMinimum": true,
				"maxLength": true, "minLength": true, "pattern": true, "maxItems": true,
				"minItems": true, "uniqueItems": true, "enum": true, "multipleOf": true,
				"allowEmptyValue": true, "$ref": true,
			},
		},
		"requestBody": {
			name:    "request body object",
			allowed: map[string]bool{"description": true, "required": true, "content": true, "$ref": true},
		},
		"mediaType": {
			name:    "media type object",
			allowed: map[string]bool{"schema": true, "example": true, "examples": true, "encoding": true},
		},
		"encoding": {
			name: "encoding object",
			allowed: map[string]bool{
				"contentType": true, "headers": true, "style": true, "explode": true,
				"allowReserved": true,
			},
		},
		"response": {
			name: "response object",
			allowed: map[string]bool{
				"description": true, "schema": true, "headers": true, "examples": true,
				"$ref": true,
			},
		},
		"header": {
			name: "header object",
			allowed: map[string]bool{
				"description": true, "type": true, "format": true, "items": true,
				"collectionFormat": true, "default": true, "maximum": true,
				"exclusiveMaximum": true, "minimum": true, "exclusiveMinimum": true,
				"maxLength": true, "minLength": true, "pattern": true, "maxItems": true,
				"minItems": true, "uniqueItems": true, "enum": true, "multipleOf": true,
			},
		},
		"items": {
			name: "items object",
			allowed: map[string]bool{
				"type": true, "format": true, "items": true,
				"collectionFormat": true, "default": true, "maximum": true,
				"exclusiveMaximum": true, "minimum": true, "exclusiveMinimum": true,
				"maxLength": true, "minLength": true, "pattern": true, "maxItems": true,
				"minItems": true, "uniqueItems": true, "enum": true, "multipleOf": true,
			},
		},
		"schema": {
			name: "schema object",
			allowed: map[string]bool{
				"$ref": true, "type": true, "format": true, "title": true,
				"description": true, "default": true, "multipleOf": true,
				"maximum": true, "exclusiveMaximum": true, "minimum": true,
				"exclusiveMinimum": true, "maxLength": true, "minLength": true,
				"pattern": true, "maxItems": true, "minItems": true, "uniqueItems": true,
				"maxProperties": true, "minProperties": true, "required": true,
				"enum": true, "allOf": true, "oneOf": true, "anyOf": true, "not": true,
				"items": true, "properties": true, "additionalProperties": true,
				"discriminator": true, "xml": true, "externalDocs": true, "example": true,
				"x-nullable": true, "readOnly": true, "writeOnly": true, "deprecated": true,
				"const": true, "contentMediaType": true, "contentEncoding": true,
			},
		},
		"example": {
			name:    "example object",
			allowed: map[string]bool{"summary": true, "description": true, "value": true, "externalValue": true, "$ref": true},
		},
		"link": {
			name: "link object",
			allowed: map[string]bool{
				"operationId": true, "operationRef": true, "parameters": true,
				"requestBody": true, "description": true, "server": true, "$ref": true,
			},
		},
		"securityScheme": {
			name: "security scheme object",
			allowed: map[string]bool{
				"type": true, "description": true, "name": true, "in": true,
				"flow": true, "authorizationUrl": true, "tokenUrl": true,
				"refreshUrl": true, "scopes": true,
			},
		},
		"tag": {
			name:    "tag object",
			allowed: map[string]bool{"name": true, "description": true, "externalDocs": true},
		},
		"externalDocs": {
			name:    "external documentation object",
			allowed: map[string]bool{"description": true, "url": true},
		},
		"xml": {
			name:    "XML object",
			allowed: map[string]bool{"name": true, "namespace": true, "prefix": true, "attribute": true, "wrapped": true},
		},
		"discriminator": {
			name:    "discriminator object",
			allowed: map[string]bool{"propertyName": true, "mapping": true},
		},
		"securityRequirement": {
			name:    "security requirement object",
			allowed: map[string]bool{}, // keys are security scheme names
		},
	},
	Version3_0: {
		"root": {
			name: "OpenAPI 3.0 root object",
			allowed: map[string]bool{
				"openapi": true, "info": true, "servers": true, "paths": true,
				"components": true, "security": true, "tags": true,
				"externalDocs": true,
				// webhooks is deliberately omitted: ConvertV30 warns that the
				// field is not defined in OpenAPI 3.0.x (see v30.go), so the
				// keyword validator emits a matching "Unsupported keyword"
				// Info diagnostic here rather than silently accepting it. The
				// two validators now agree that webhooks is non-standard in 3.0
				// (previously Validate accepted it while ConvertV30
				// warned).
			},
		},
		"info": {
			name: "info object",
			allowed: map[string]bool{
				"title": true, "description": true, "termsOfService": true,
				"contact": true, "license": true, "version": true,
			},
		},
		"contact": {
			name:    "contact object",
			allowed: map[string]bool{"name": true, "url": true, "email": true},
		},
		"license": {
			name:    "license object",
			allowed: map[string]bool{"name": true, "url": true, "identifier": true},
		},
		"server": {
			name:    "server object",
			allowed: map[string]bool{"url": true, "description": true, "variables": true},
		},
		"serverVariable": {
			name:    "server variable object",
			allowed: map[string]bool{"enum": true, "default": true, "description": true},
		},
		"pathItem": {
			name: "path item object",
			allowed: map[string]bool{
				"$ref": true, "summary": true, "description": true, "get": true,
				"put": true, "post": true, "delete": true, "options": true,
				"head": true, "patch": true, "trace": true, "servers": true,
				"parameters": true,
			},
		},
		"operation": {
			name: "operation object",
			allowed: map[string]bool{
				"tags": true, "summary": true, "description": true, "externalDocs": true,
				"operationId": true, "parameters": true, "requestBody": true,
				"responses": true, "callbacks": true, "deprecated": true,
				"security": true, "servers": true,
			},
		},
		"parameter": {
			name: "parameter object",
			allowed: map[string]bool{
				"$ref": true, "name": true, "in": true, "description": true,
				"required": true, "deprecated": true, "allowEmptyValue": true,
				"style": true, "explode": true, "allowReserved": true, "schema": true,
				"content": true, "example": true, "examples": true,
			},
		},
		"header": {
			name: "header object",
			allowed: map[string]bool{
				"$ref": true, "description": true, "required": true, "deprecated": true,
				"allowEmptyValue": true, "style": true, "explode": true,
				"allowReserved": true, "schema": true, "content": true, "example": true,
				"examples": true,
			},
		},
		"requestBody": {
			name:    "request body object",
			allowed: map[string]bool{"$ref": true, "description": true, "content": true, "required": true},
		},
		"mediaType": {
			name:    "media type object",
			allowed: map[string]bool{"schema": true, "example": true, "examples": true, "encoding": true},
		},
		"encoding": {
			name: "encoding object",
			allowed: map[string]bool{
				"contentType": true, "headers": true, "style": true, "explode": true,
				"allowReserved": true,
			},
		},
		"response": {
			name: "response object",
			allowed: map[string]bool{
				"$ref": true, "description": true, "headers": true, "content": true,
				"links": true,
			},
		},
		"schema": {
			name: "schema object",
			allowed: map[string]bool{
				"$ref": true, "type": true, "format": true, "title": true,
				"description": true, "default": true, "multipleOf": true,
				"maximum": true, "exclusiveMaximum": true, "minimum": true,
				"exclusiveMinimum": true, "maxLength": true, "minLength": true,
				"pattern": true, "maxItems": true, "minItems": true, "uniqueItems": true,
				"maxProperties": true, "minProperties": true, "required": true,
				"enum": true, "allOf": true, "oneOf": true, "anyOf": true, "not": true,
				"items": true, "properties": true, "additionalProperties": true,
				"discriminator": true, "xml": true, "externalDocs": true, "example": true,
				"nullable": true, "readOnly": true, "writeOnly": true, "deprecated": true,
			},
		},
		"components": {
			name: "components object",
			allowed: map[string]bool{
				"schemas": true, "responses": true, "parameters": true, "examples": true,
				"requestBodies": true, "headers": true, "securitySchemes": true,
				"links": true, "callbacks": true,
			},
		},
		"example": {
			name:    "example object",
			allowed: map[string]bool{"$ref": true, "summary": true, "description": true, "value": true, "externalValue": true},
		},
		"link": {
			name: "link object",
			allowed: map[string]bool{
				"$ref": true, "operationId": true, "operationRef": true, "parameters": true,
				"requestBody": true, "description": true, "server": true,
			},
		},
		"securityScheme": {
			name: "security scheme object",
			allowed: map[string]bool{
				"$ref": true, "type": true, "description": true, "name": true, "in": true,
				"scheme": true, "bearerFormat": true, "flows": true, "openIdConnectUrl": true,
			},
		},
		"oauthFlows": {
			name:    "OAuth flows object",
			allowed: map[string]bool{"implicit": true, "password": true, "clientCredentials": true, "authorizationCode": true},
		},
		"oauthFlow": {
			name:    "OAuth flow object",
			allowed: map[string]bool{"authorizationUrl": true, "tokenUrl": true, "refreshUrl": true, "scopes": true},
		},
		"tag": {
			name:    "tag object",
			allowed: map[string]bool{"name": true, "description": true, "externalDocs": true},
		},
		"externalDocs": {
			name:    "external documentation object",
			allowed: map[string]bool{"description": true, "url": true},
		},
		"xml": {
			name:    "XML object",
			allowed: map[string]bool{"name": true, "namespace": true, "prefix": true, "attribute": true, "wrapped": true},
		},
		"discriminator": {
			name:    "discriminator object",
			allowed: map[string]bool{"propertyName": true, "mapping": true},
		},
		"securityRequirement": {
			name:    "security requirement object",
			allowed: map[string]bool{}, // keys are security scheme names
		},
	},
	Version3_1: {
		"root": {
			name: "OpenAPI 3.1 root object",
			allowed: map[string]bool{
				"openapi": true, "info": true, "servers": true, "paths": true,
				"webhooks": true, "components": true, "security": true, "tags": true,
				"externalDocs": true, "jsonSchemaDialect": true,
			},
		},
		"info": {
			name: "info object",
			allowed: map[string]bool{
				"title": true, "description": true, "termsOfService": true,
				"contact": true, "license": true, "summary": true, "version": true,
			},
		},
		"contact": {
			name:    "contact object",
			allowed: map[string]bool{"name": true, "url": true, "email": true},
		},
		"license": {
			name:    "license object",
			allowed: map[string]bool{"name": true, "identifier": true, "url": true},
		},
		"server": {
			name:    "server object",
			allowed: map[string]bool{"url": true, "description": true, "variables": true},
		},
		"serverVariable": {
			name:    "server variable object",
			allowed: map[string]bool{"enum": true, "default": true, "description": true},
		},
		"pathItem": {
			name: "path item object",
			allowed: map[string]bool{
				"$ref": true, "summary": true, "description": true, "get": true,
				"put": true, "post": true, "delete": true, "options": true,
				"head": true, "patch": true, "trace": true, "servers": true,
				"parameters": true,
			},
		},
		"operation": {
			name: "operation object",
			allowed: map[string]bool{
				"tags": true, "summary": true, "description": true, "externalDocs": true,
				"operationId": true, "parameters": true, "requestBody": true,
				"responses": true, "callbacks": true, "deprecated": true,
				"security": true, "servers": true,
			},
		},
		"parameter": {
			name: "parameter object",
			allowed: map[string]bool{
				"$ref": true, "name": true, "in": true, "description": true,
				"required": true, "deprecated": true, "allowEmptyValue": true,
				"style": true, "explode": true, "allowReserved": true, "schema": true,
				"content": true, "example": true, "examples": true,
			},
		},
		"header": {
			name: "header object",
			allowed: map[string]bool{
				"$ref": true, "description": true, "required": true, "deprecated": true,
				"allowEmptyValue": true, "style": true, "explode": true,
				"allowReserved": true, "schema": true, "content": true, "example": true,
				"examples": true,
			},
		},
		"requestBody": {
			name:    "request body object",
			allowed: map[string]bool{"$ref": true, "description": true, "content": true, "required": true},
		},
		"mediaType": {
			name:    "media type object",
			allowed: map[string]bool{"schema": true, "example": true, "examples": true, "encoding": true},
		},
		"encoding": {
			name: "encoding object",
			allowed: map[string]bool{
				"contentType": true, "headers": true, "style": true, "explode": true,
				"allowReserved": true,
			},
		},
		"response": {
			name: "response object",
			allowed: map[string]bool{
				"$ref": true, "description": true, "headers": true, "content": true,
				"links": true,
			},
		},
		"schema": {
			name: "schema object",
			allowed: map[string]bool{
				"$ref": true, "type": true, "format": true, "title": true,
				"description": true, "default": true, "multipleOf": true,
				"maximum": true, "exclusiveMaximum": true, "minimum": true,
				"exclusiveMinimum": true, "maxLength": true, "minLength": true,
				"pattern": true, "maxItems": true, "minItems": true, "uniqueItems": true,
				"maxProperties": true, "minProperties": true, "required": true,
				"enum": true, "allOf": true, "oneOf": true, "anyOf": true, "not": true,
				"items": true, "properties": true, "patternProperties": true,
				"additionalProperties": true, "propertyNames": true, "contains": true,
				"minContains": true, "maxContains": true, "discriminator": true,
				"xml": true, "externalDocs": true, "example": true, "examples": true,
				"nullable": true, "readOnly": true, "writeOnly": true, "deprecated": true,
				"const": true, "contentMediaType": true, "contentEncoding": true,
				"unevaluatedProperties": true, "prefixItems": true,
				// JSON Schema 2020-12 (OpenAPI 3.1) conditional and dependency
				// keywords previously omitted: if/then/else,
				// dependentSchemas, dependentRequired, unevaluatedItems, and the
				// contentSchema guard for contentMediaType/contentEncoding.
				"if": true, "then": true, "else": true,
				"dependentSchemas": true, "dependentRequired": true,
				"unevaluatedItems": true, "contentSchema": true,
				"$defs": true, "$comment": true, "$schema": true,
			},
		},
		"components": {
			name: "components object",
			allowed: map[string]bool{
				"schemas": true, "responses": true, "parameters": true, "examples": true,
				"requestBodies": true, "headers": true, "securitySchemes": true,
				"links": true, "callbacks": true, "pathItems": true,
			},
		},
		"example": {
			name:    "example object",
			allowed: map[string]bool{"$ref": true, "summary": true, "description": true, "value": true, "externalValue": true},
		},
		"link": {
			name: "link object",
			allowed: map[string]bool{
				"$ref": true, "operationId": true, "operationRef": true, "parameters": true,
				"requestBody": true, "description": true, "server": true,
			},
		},
		"securityScheme": {
			name: "security scheme object",
			allowed: map[string]bool{
				"$ref": true, "type": true, "description": true, "name": true, "in": true,
				"scheme": true, "bearerFormat": true, "flows": true, "openIdConnectUrl": true,
			},
		},
		"oauthFlows": {
			name:    "OAuth flows object",
			allowed: map[string]bool{"implicit": true, "password": true, "clientCredentials": true, "authorizationCode": true},
		},
		"oauthFlow": {
			name:    "OAuth flow object",
			allowed: map[string]bool{"authorizationUrl": true, "tokenUrl": true, "refreshUrl": true, "scopes": true},
		},
		"tag": {
			name:    "tag object",
			allowed: map[string]bool{"name": true, "description": true, "externalDocs": true},
		},
		"externalDocs": {
			name:    "external documentation object",
			allowed: map[string]bool{"description": true, "url": true},
		},
		"xml": {
			name:    "XML object",
			allowed: map[string]bool{"name": true, "namespace": true, "prefix": true, "attribute": true, "wrapped": true},
		},
		"discriminator": {
			name:    "discriminator object",
			allowed: map[string]bool{"propertyName": true, "mapping": true},
		},
		"securityRequirement": {
			name:    "security requirement object",
			allowed: map[string]bool{}, // keys are security scheme names
		},
	},
}
