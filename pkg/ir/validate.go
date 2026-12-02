package ir

import (
	"fmt"
	"sort"
)

// ValidateProviderIR checks the invariants the generator relies on, across
// every construct and schema node of a provider. It returns one error per
// violation, with a dotted path that identifies where it is:
//   - every construct has a name, and every one but a function has a type name;
//   - attributes and blocks have names that are unique among their siblings;
//   - an attribute is not Required as well as Optional or Computed;
//   - a block has a known nesting mode;
//   - an ephemeral resource's HasRenew and HasClose agree with its mappings;
//   - every schema node has one shape (see SchemaIR.Validate).
//
// It runs on the fully assembled provider, after overrides, so a bug in the
// transformer or an override is reported here instead of as generated code that
// does not compile or that Terraform rejects.
func ValidateProviderIR(provider *ProviderIR) []error {
	if provider == nil {
		return nil
	}
	var errs []error
	names := func(path, name, typeName string) {
		if name == "" {
			errs = append(errs, fmt.Errorf("%s has no name", path))
		}
		if typeName == "" {
			errs = append(errs, fmt.Errorf("%s has no type name", path))
		}
	}
	object := func(typeName, path string, schema *ObjectSchemaIR) {
		if schema == nil {
			return
		}
		for _, err := range validateObjectSchema(*schema, path) {
			errs = append(errs, fmt.Errorf("%w (in %s)", err, typeName))
		}
	}

	object("the provider configuration", "config_schema", &provider.ConfigSchema)
	for i := range provider.Resources {
		r, path := &provider.Resources[i], fmt.Sprintf("resources[%d]", i)
		names(path, r.Name, r.TypeName)
		object(r.TypeName, path+".schema", &r.Schema)
		object(r.TypeName, path+".identity_schema", r.IdentitySchema)
	}
	for i := range provider.DataSources {
		ds, path := &provider.DataSources[i], fmt.Sprintf("data_sources[%d]", i)
		names(path, ds.Name, ds.TypeName)
		object(ds.TypeName, path+".schema", &ds.Schema)
	}
	for i := range provider.Actions {
		a, path := &provider.Actions[i], fmt.Sprintf("actions[%d]", i)
		names(path, a.Name, a.TypeName)
		object(a.TypeName, path+".config_schema", &a.ConfigSchema)
	}
	for i := range provider.EphemeralResources {
		e, path := &provider.EphemeralResources[i], fmt.Sprintf("ephemeral_resources[%d]", i)
		names(path, e.Name, e.TypeName)
		if e.HasRenew != (e.RenewMapping != nil) {
			errs = append(errs, fmt.Errorf("%s: has_renew is %v, but whether it has a renew mapping is %v", path, e.HasRenew, e.RenewMapping != nil))
		}
		if e.HasClose != (e.CloseMapping != nil) {
			errs = append(errs, fmt.Errorf("%s: has_close is %v, but whether it has a close mapping is %v", path, e.HasClose, e.CloseMapping != nil))
		}
		object(e.TypeName, path+".config_schema", &e.ConfigSchema)
		object(e.TypeName, path+".result_schema", &e.ResultSchema)
	}
	for i := range provider.ListResources {
		l, path := &provider.ListResources[i], fmt.Sprintf("list_resources[%d]", i)
		names(path, l.Name, l.TypeName)
		object(l.TypeName, path+".config_schema", &l.ConfigSchema)
		object(l.TypeName, path+".identity_schema", &l.IdentitySchema)
		object(l.TypeName, path+".resource_schema", l.ResourceSchema)
	}
	for i := range provider.Functions {
		fn, path := &provider.Functions[i], fmt.Sprintf("functions[%d]", i)
		if fn.Name == "" {
			errs = append(errs, fmt.Errorf("%s has no name", path))
		}
		for j := range fn.Arguments {
			errs = append(errs, validateSchemaNode(fn.Arguments[j].Schema, fmt.Sprintf("%s.arguments[%d].schema", path, j))...)
		}
		errs = append(errs, validateSchemaNode(fn.ReturnType, path+".return_type")...)
	}
	return errs
}

// validateObjectSchema validates an object-level schema and everything in it.
func validateObjectSchema(obj ObjectSchemaIR, path string) []error {
	return validateMembers(obj.Attributes, obj.Blocks, path)
}

// validateMembers validates the attributes and blocks of one object, which
// share a namespace.
func validateMembers(attributes []AttributeIR, blocks []BlockIR, path string) []error {
	errs := make([]error, 0, len(attributes)+len(blocks))
	seen := make(map[string]bool, len(attributes)+len(blocks))
	checkName := func(name, memberPath string) {
		switch {
		case name == "":
			errs = append(errs, fmt.Errorf("%s has no name", memberPath))
		case seen[name]:
			errs = append(errs, fmt.Errorf("%s: the name %q is already used in the same object", memberPath, name))
		}
		seen[name] = true
	}
	for i := range attributes {
		a, memberPath := &attributes[i], fmt.Sprintf("%s.attributes[%d]", path, i)
		checkName(a.Name, memberPath)
		if a.Required && (a.Optional || a.Computed) {
			errs = append(errs, fmt.Errorf("%s: attribute %q is required, so it cannot also be optional or computed", memberPath, a.Name))
		}
		errs = append(errs, validateSchemaNode(a.Schema, memberPath+".schema")...)
	}
	for i := range blocks {
		b, memberPath := &blocks[i], fmt.Sprintf("%s.blocks[%d]", path, i)
		checkName(b.Name, memberPath)
		switch b.NestingMode {
		case NestingSingle, NestingList, NestingSet:
		default:
			errs = append(errs, fmt.Errorf("%s: block %q has the unknown nesting mode %q", memberPath, b.Name, b.NestingMode))
		}
		errs = append(errs, validateObjectSchema(b.Schema, memberPath+".schema")...)
	}
	return errs
}

// validateSchemaNode validates one schema node and recurses into every
// reachable child (nested attributes/blocks, collection element types, union
// variants, and the JSON Schema conditional/pattern siblings).
func validateSchemaNode(s SchemaIR, path string) []error {
	var errs []error
	if err := s.Validate(); err != nil {
		errs = append(errs, fmt.Errorf("%s: %w", path, err))
	}
	errs = append(errs, validateMembers(s.Attributes, s.Blocks, path)...)
	if s.Collection != nil {
		errs = append(errs, validateSchemaNode(s.Collection.ElementType, path+".collection.element_type")...)
	}
	if s.Union != nil {
		for i := range s.Union.Variants {
			errs = append(errs, validateSchemaNode(s.Union.Variants[i], fmt.Sprintf("%s.union.variants[%d]", path, i))...)
		}
	}
	for _, sub := range []*SchemaIR{s.Not, s.IfSchema, s.ThenSchema, s.ElseSchema} {
		if sub != nil {
			errs = append(errs, validateSchemaNode(*sub, path+".subschema")...)
		}
	}
	// Maps are iterated in sorted key order so the emitted errors (when several
	// children are invalid) are deterministic across runs.
	for _, name := range sortedSchemaKeys(s.DependentSchemas) {
		errs = append(errs, validateSchemaNode(*s.DependentSchemas[name], fmt.Sprintf("%s.dependent_schemas[%q]", path, name))...)
	}
	for _, name := range sortedSchemaKeys(s.PatternProperties) {
		errs = append(errs, validateSchemaNode(*s.PatternProperties[name], fmt.Sprintf("%s.pattern_properties[%q]", path, name))...)
	}
	if s.PropertyNames != nil {
		errs = append(errs, validateSchemaNode(*s.PropertyNames, path+".property_names")...)
	}
	if s.UnevaluatedProperties != nil {
		errs = append(errs, validateSchemaNode(*s.UnevaluatedProperties, path+".unevaluated_properties")...)
	}
	return errs
}

// sortedSchemaKeys returns the keys of a schema map in sorted order so
// validation errors are deterministic.
func sortedSchemaKeys(m map[string]*SchemaIR) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
