package transformer

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// CRUDVariant is the part of a CRUD group for one variant of its polymorphic
// object. It uses the same operations, with the variant's schema.
type CRUDVariant struct {
	ResourceCRUD
	// Discriminator is the property that says which variant an object is, and
	// Value its value for this one. The schemas do not have the property:
	// requests always send the value. Both are empty without a discriminator.
	Discriminator, Value string
}

// SplitCRUD returns one group for each variant if the group's object is a
// union that the configuration, or the default, splits into resources of their
// own. Otherwise it returns none. By default, a union is only split if the
// request that creates the object is a union of as many variants: otherwise
// the variants would not differ in what can be configured. The error says why
// a union that should be split cannot be.
func SplitCRUD(c ResourceCRUD, cfg PolymorphismConfig) ([]CRUDVariant, error) {
	state := resourceStateSpec(c, false)
	if state != nil && strings.EqualFold(state.Type, "array") && state.Items != nil {
		state = state.Items
	}
	union := topLevelUnionSpec(state)
	if union == nil {
		return nil, nil
	}
	schema := unionSchemaIRFromSpec(*union)
	schema.Name = union.RefName
	strategy, err := SelectStrategy(&schema, ContextTopLevelResource, cfg)
	if err != nil || strategy != StrategySplitResources {
		return nil, err
	}

	members := unionMembers(union)
	if !cfg.configures(union.RefName) {
		var request *SchemaSpec
		if c.Create != nil {
			request = topLevelUnionSpec(c.Create.RequestSchema)
		}
		if request == nil || len(unionMembers(request)) != len(members) {
			return nil, nil
		}
	}
	variants := make([]CRUDVariant, 0, len(members))
	for i, member := range members {
		if member.RefName == "" {
			return nil, fmt.Errorf("variant %d of the schema %q is not a reference to a named schema", i+1, union.RefName)
		}
		variant := CRUDVariant{ResourceCRUD: c}
		variant.Name = ToSnakeCase(member.RefName)
		if o := findVariantOverride(cfg.OneOf, union.RefName, member.RefName); o != nil {
			if name := ToSnakeCase(o.ResourceName); name != "" {
				variant.Name = name
			}
		}
		if d := union.Discriminator; d != nil {
			variant.Discriminator = d.PropertyName
			variant.Value = discriminatorValue(d, member.RefName)
		}
		for _, op := range []**Operation{&variant.Create, &variant.Read, &variant.Update, &variant.Delete, &variant.FullUpdate, &variant.PartialUpdate} {
			if *op == nil {
				continue
			}
			*op = cloneOperation(*op)
			(*op).RequestSchema = variantSchema((*op).RequestSchema, i, len(members), member.RefName, variant.Discriminator)
			(*op).ResponseSchema = variantSchema((*op).ResponseSchema, i, len(members), member.RefName, variant.Discriminator)
		}
		variants = append(variants, variant)
	}
	return variants, nil
}

// configures reports whether the configuration sets the strategy of a schema.
func (cfg PolymorphismConfig) configures(schema string) bool {
	return cfg.Strategy != "" || slices.ContainsFunc(cfg.OneOf, func(o PolymorphismOneOfConfig) bool {
		return strings.EqualFold(o.Schema, schema) && o.Strategy != ""
	})
}

func unionMembers(union *SchemaSpec) []SchemaSpec {
	if len(union.OneOf) > 0 {
		return union.OneOf
	}
	return union.AnyOf
}

// discriminatorValue returns the value that selects the schema name: the one
// that the mapping has for it, or else the name itself.
func discriminatorValue(d *DiscriminatorSpec, name string) string {
	for _, value := range slices.Sorted(maps.Keys(d.Mapping)) {
		ref := d.Mapping[value]
		if ref[strings.LastIndexByte(ref, '/')+1:] == name {
			return value
		}
	}
	return name
}

// variantSchema returns the schema of a request or response for variant i, and
// without the discriminator. In a union, that is the member of this name, or
// the one at the same place of a union that has as many (the variants of a
// request often have names of their own).
func variantSchema(spec *SchemaSpec, i, count int, name, discriminator string) *SchemaSpec {
	if spec == nil {
		return nil
	}
	out := *spec
	if strings.EqualFold(spec.Type, "array") && spec.Items != nil {
		out.Items = variantSchema(spec.Items, i, count, name, discriminator)
		return &out
	}
	if union := topLevelUnionSpec(spec); union != nil {
		members := unionMembers(union)
		at := slices.IndexFunc(members, func(m SchemaSpec) bool { return m.RefName == name })
		if at < 0 && len(members) == count {
			at = i
		}
		if at >= 0 {
			out = members[at]
		}
	}
	if _, ok := out.Properties[discriminator]; ok && discriminator != "" {
		out.Properties = maps.Clone(out.Properties)
		delete(out.Properties, discriminator)
		out.Required = slices.DeleteFunc(slices.Clone(out.Required), func(n string) bool { return n == discriminator })
	}
	return &out
}

// SetDiscriminators sets the discriminators that the configuration has for the
// unions in the operations' schemas, and returns the names of all unions.
func SetDiscriminators(pathOps map[string]map[HTTPMethod]Operation, cfg PolymorphismConfig) []string {
	found := make(map[string]bool)
	var visit func(spec *SchemaSpec)
	visit = func(spec *SchemaSpec) {
		if spec == nil {
			return
		}
		if union := topLevelUnionSpec(spec); union != nil && spec.RefName != "" {
			found[spec.RefName] = true
			spec.Discriminator = configuredDiscriminator(spec, cfg)
		}
		visit(spec.Items)
		visit(spec.AdditionalProperties)
		for _, members := range [][]SchemaSpec{spec.OneOf, spec.AnyOf} {
			for i := range members {
				visit(&members[i])
			}
		}
		for name, prop := range spec.Properties {
			visit(&prop)
			spec.Properties[name] = prop
		}
	}
	for _, ops := range pathOps {
		for _, op := range ops {
			visit(op.RequestSchema)
			visit(op.ResponseSchema)
		}
	}
	return slices.Sorted(maps.Keys(found))
}

// configuredDiscriminator returns the discriminator of a union with what the
// configuration sets for it.
func configuredDiscriminator(union *SchemaSpec, cfg PolymorphismConfig) *DiscriminatorSpec {
	out := union.Discriminator
	for _, entry := range cfg.OneOf {
		if !strings.EqualFold(entry.Schema, union.RefName) || entry.Discriminator == nil {
			continue
		}
		merged := DiscriminatorSpec{}
		if out != nil {
			merged = *out
		}
		if entry.Discriminator.PropertyName != "" {
			merged.PropertyName = entry.Discriminator.PropertyName
		}
		if len(entry.Discriminator.Mapping) > 0 {
			merged.Mapping = entry.Discriminator.Mapping
		}
		if merged.PropertyName != "" {
			out = &merged
		}
	}
	return out
}
