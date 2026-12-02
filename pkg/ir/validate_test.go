package ir

import (
	"strings"
	"testing"
)

// TestValidateProviderIR_ValidSchema verifies that a well-formed provider IR
// (the shape the transformer produces) validates clean — the wiring added for
// Validation must not false-positive on legitimate IR.
func TestValidateProviderIR_ValidSchema(t *testing.T) {
	provider := &ProviderIR{
		Name: "mycloud",
		ConfigSchema: ObjectSchemaIR{
			Attributes: []AttributeIR{
				{
					Name:     "api_key",
					Optional: true,
					Schema:   SchemaIR{Type: TypeString},
				},
			},
		},
		Resources: []ResourceIR{
			{
				Name:     "pet",
				TypeName: "mycloud_pet",
				Schema: ObjectSchemaIR{
					Attributes: []AttributeIR{
						{Name: "id", Computed: true, Schema: SchemaIR{Type: TypeString}},
						{
							Name:     "tags",
							Optional: true,
							Schema: SchemaIR{
								Collection: &CollectionType{Kind: Set, ElementType: SchemaIR{Type: TypeString}},
							},
						},
						{
							Name:     "config",
							Optional: true,
							Schema: SchemaIR{
								Attributes: []AttributeIR{
									{Name: "mode", Optional: true, Schema: SchemaIR{Type: TypeString}},
								},
							},
						},
					},
				},
			},
		},
	}

	if errs := ValidateProviderIR(provider); len(errs) != 0 {
		t.Fatalf("expected no validation errors for well-formed IR, got: %v", errs)
	}
}

// TestValidateProviderIR_ReportsTypeAndCollection verifies that the invariant
// "Type and Collection are mutually exclusive" is enforced on nested nodes.
func TestValidateProviderIR_ReportsTypeAndCollection(t *testing.T) {
	provider := &ProviderIR{
		Name: "mycloud",
		DataSources: []DataSourceIR{
			{
				Name:     "pets",
				TypeName: "mycloud_pets",
				Schema: ObjectSchemaIR{
					Attributes: []AttributeIR{
						{
							Name: "bad",
							Schema: SchemaIR{
								Type:       TypeString,
								Collection: &CollectionType{Kind: List, ElementType: SchemaIR{Type: TypeString}},
							},
						},
					},
				},
			},
		},
	}

	errs := ValidateProviderIR(provider)
	if len(errs) == 0 {
		t.Fatal("expected a validation error for Type+Collection on one node")
	}
	if !strings.Contains(errs[0].Error(), "data_sources[0].schema.attributes[0].schema") {
		t.Errorf("error path %q does not identify the offending node", errs[0])
	}
	if !strings.Contains(errs[0].Error(), "both Type") {
		t.Errorf("error %q does not describe the Type+Collection conflict", errs[0])
	}
}

// TestValidateProviderIR_RequiredAndOptional verifies the Required && Optional
// invariant is enforced on a standalone schema node (e.g. a function argument).
func TestValidateProviderIR_RequiredAndOptional(t *testing.T) {
	provider := &ProviderIR{
		Name: "mycloud",
		Functions: []FunctionIR{
			{
				Name: "echo",
				Arguments: []FunctionParamIR{
					{
						Name:   "input",
						Schema: SchemaIR{Type: TypeString, Required: true, Optional: true},
					},
				},
			},
		},
	}

	errs := ValidateProviderIR(provider)
	if len(errs) == 0 {
		t.Fatal("expected a validation error for Required && Optional")
	}
	if !strings.Contains(errs[0].Error(), "functions[0].arguments[0].schema") {
		t.Errorf("error path %q does not identify the offending node", errs[0])
	}
}

// TestValidateProviderIR_NilProvider verifies the nil-provider guard returns
// no errors instead of panicking.
func TestValidateProviderIR_NilProvider(t *testing.T) {
	if errs := ValidateProviderIR(nil); len(errs) != 0 {
		t.Fatalf("expected no errors for nil provider, got: %v", errs)
	}
}

// TestValidateProviderIR_RecursesAllNodeKinds exercises every recursion branch
// of ValidateProviderIR/validateObjectSchema/validateSchemaNode with well-formed
// IR: resource identity schemas, list-resource resource schemas, blocks,
// collection element types, union variants, JSON Schema conditional/negation
// subschemas, dependent schemas, pattern properties, property names, and
// unevaluated properties. All are valid, so the assertion is zero errors — the
// point is that each branch is reached without panicking and without
// false-positives.
func TestValidateProviderIR_RecursesAllNodeKinds(t *testing.T) {
	provider := &ProviderIR{
		Name: "mycloud",
		Resources: []ResourceIR{
			{
				Name:     "pet",
				TypeName: "mycloud_pet",
				Schema: ObjectSchemaIR{
					Attributes: []AttributeIR{
						// Collection element type recursion.
						{
							Name:     "tags",
							Optional: true,
							Schema: SchemaIR{
								Collection: &CollectionType{Kind: Set, ElementType: SchemaIR{Type: TypeString}},
							},
						},
						// Union variant recursion.
						{
							Name:     "shape",
							Optional: true,
							Schema: SchemaIR{
								Union: &UnionType{
									Kind: OneOf,
									Variants: []SchemaIR{
										{Type: TypeString},
										{Type: TypeFloat},
									},
								},
							},
						},
						// Not / If / Then / Else subschema recursion.
						{
							Name:     "conditional",
							Optional: true,
							Schema: SchemaIR{
								Not:        &SchemaIR{Type: TypeString},
								IfSchema:   &SchemaIR{Type: TypeString},
								ThenSchema: &SchemaIR{Type: TypeString},
								ElseSchema: &SchemaIR{Type: TypeString},
							},
						},
						// DependentSchemas (sorted-key iteration) and
						// PatternProperties recursion.
						{
							Name:     "dependent",
							Optional: true,
							Schema: SchemaIR{
								DependentSchemas: map[string]*SchemaIR{
									"b": {Type: TypeString},
									"a": {Type: TypeString},
								},
								PatternProperties: map[string]*SchemaIR{
									"^x-": {Type: TypeString},
								},
							},
						},
						// PropertyNames and UnevaluatedProperties recursion.
						{
							Name:     "props",
							Optional: true,
							Schema: SchemaIR{
								PropertyNames:         &SchemaIR{Type: TypeString},
								UnevaluatedProperties: &SchemaIR{Type: TypeString},
							},
						},
						// Blocks directly on a schema node (validateSchemaNode
						// → Blocks, distinct from validateObjectSchema → Blocks).
						{
							Name:     "nested",
							Optional: true,
							Schema: SchemaIR{
								Blocks: []BlockIR{
									{
										Name:        "inner",
										NestingMode: NestingSingle,
										Schema: ObjectSchemaIR{
											Attributes: []AttributeIR{
												{Name: "mode", Optional: true, Schema: SchemaIR{Type: TypeString}},
											},
										},
									},
								},
							},
						},
					},
					// Block recursion (validateObjectSchema → Blocks).
					Blocks: []BlockIR{
						{
							Name:        "settings",
							NestingMode: NestingSingle,
							Schema: ObjectSchemaIR{
								Attributes: []AttributeIR{
									{Name: "mode", Optional: true, Schema: SchemaIR{Type: TypeString}},
								},
							},
						},
					},
				},
				// Resource identity schema recursion.
				IdentitySchema: &ObjectSchemaIR{
					Attributes: []AttributeIR{
						{Name: "id", Computed: true, Schema: SchemaIR{Type: TypeString}},
					},
				},
			},
		},
		// Action config-schema recursion.
		Actions: []ActionIR{
			{
				Name:     "reboot",
				TypeName: "mycloud_reboot",
				ConfigSchema: ObjectSchemaIR{
					Attributes: []AttributeIR{
						{Name: "force", Optional: true, Schema: SchemaIR{Type: TypeBool}},
					},
				},
			},
		},
		// Ephemeral config + result schema recursion.
		EphemeralResources: []EphemeralResourceIR{
			{
				Name:         "session",
				TypeName:     "mycloud_session",
				ConfigSchema: ObjectSchemaIR{},
				ResultSchema: ObjectSchemaIR{
					Attributes: []AttributeIR{
						{Name: "token", Computed: true, Schema: SchemaIR{Type: TypeString}},
					},
				},
			},
		},
		ListResources: []ListResourceIR{
			{
				Name:     "pets",
				TypeName: "mycloud_pets",
				ConfigSchema: ObjectSchemaIR{
					Attributes: []AttributeIR{
						{Name: "limit", Optional: true, Schema: SchemaIR{Type: TypeFloat}},
					},
				},
				IdentitySchema: ObjectSchemaIR{
					Attributes: []AttributeIR{
						{Name: "id", Computed: true, Schema: SchemaIR{Type: TypeString}},
					},
				},
				// List-resource resource schema recursion.
				ResourceSchema: &ObjectSchemaIR{
					Attributes: []AttributeIR{
						{Name: "name", Optional: true, Schema: SchemaIR{Type: TypeString}},
					},
				},
			},
		},
	}

	if errs := ValidateProviderIR(provider); len(errs) != 0 {
		t.Fatalf("expected no validation errors for well-formed IR, got: %v", errs)
	}
}

// TestValidateProviderIR_ErrorPropagatesFromDeepNode verifies that an invariant
// violation buried inside a nested block is surfaced with a path that identifies
// the offending node — proving the recursion actually descends into blocks.
func TestValidateProviderIR_ErrorPropagatesFromDeepNode(t *testing.T) {
	provider := &ProviderIR{
		Name: "mycloud",
		Resources: []ResourceIR{
			{
				Name:     "pet",
				TypeName: "mycloud_pet",
				Schema: ObjectSchemaIR{
					Blocks: []BlockIR{
						{
							Name:        "settings",
							NestingMode: NestingSingle,
							Schema: ObjectSchemaIR{
								Attributes: []AttributeIR{
									{
										Name: "bad",
										Schema: SchemaIR{
											Type:       TypeString,
											Collection: &CollectionType{Kind: List, ElementType: SchemaIR{Type: TypeString}},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	errs := ValidateProviderIR(provider)
	if len(errs) == 0 {
		t.Fatal("expected a validation error for Type+Collection on a nested block attribute")
	}
	if !strings.Contains(errs[0].Error(), "resources[0].schema.blocks[0].schema.attributes[0].schema") {
		t.Errorf("error path %q does not identify the deep offending node", errs[0])
	}
}

// Each of these would otherwise surface as generated code that does not compile
// or that Terraform rejects.
func TestValidateProviderIR_ReportsBrokenInvariants(t *testing.T) {
	str := SchemaIR{Type: TypeString}
	attributes := func(attrs ...AttributeIR) ObjectSchemaIR { return ObjectSchemaIR{Attributes: attrs} }
	resource := func(schema ObjectSchemaIR) *ProviderIR {
		return &ProviderIR{Resources: []ResourceIR{{Name: "pet", TypeName: "x_pet", Schema: schema}}}
	}
	nested := func(attrs ...AttributeIR) SchemaIR {
		return SchemaIR{Collection: &CollectionType{Kind: List, ElementType: SchemaIR{Attributes: attrs}}}
	}
	mapping := &OperationMappingIR{Method: "POST", PathTemplate: "/x"}
	for name, tc := range map[string]struct {
		provider *ProviderIR
		want     string
	}{
		"resource without name":       {&ProviderIR{Resources: []ResourceIR{{TypeName: "x_pet"}}}, "resources[0] has no name"},
		"action without type name":    {&ProviderIR{Actions: []ActionIR{{Name: "run"}}}, "actions[0] has no type name"},
		"function without name":       {&ProviderIR{Functions: []FunctionIR{{ReturnType: str}}}, "functions[0] has no name"},
		"attribute without name":      {resource(attributes(AttributeIR{Schema: str})), "resources[0].schema.attributes[0] has no name"},
		"duplicate attribute":         {resource(attributes(AttributeIR{Name: "a", Schema: str}, AttributeIR{Name: "a", Schema: str})), `the name "a" is already used`},
		"duplicate nested attribute":  {resource(attributes(AttributeIR{Name: "l", Schema: nested(AttributeIR{Name: "a", Schema: str}, AttributeIR{Name: "a", Schema: str})})), "element_type.attributes[1]"},
		"required and computed":       {resource(attributes(AttributeIR{Name: "a", Required: true, Computed: true, Schema: str})), `attribute "a" is required`},
		"nested required or optional": {resource(attributes(AttributeIR{Name: "l", Schema: nested(AttributeIR{Name: "a", Required: true, Optional: true, Schema: str})})), `attribute "a" is required`},
		"block named like attribute": {
			resource(ObjectSchemaIR{Attributes: []AttributeIR{{Name: "a", Schema: str}}, Blocks: []BlockIR{{Name: "a", NestingMode: NestingList}}}),
			`the name "a" is already used`,
		},
		"unknown nesting mode":       {resource(ObjectSchemaIR{Blocks: []BlockIR{{Name: "b", NestingMode: "bogus"}}}), `unknown nesting mode "bogus"`},
		"primitive with attributes":  {resource(attributes(AttributeIR{Name: "a", Schema: SchemaIR{Type: TypeString, Attributes: []AttributeIR{{Name: "b", Schema: str}}}})), "attributes or blocks"},
		"renew flag without mapping": {&ProviderIR{EphemeralResources: []EphemeralResourceIR{{Name: "e", TypeName: "x_e", HasRenew: true}}}, "has_renew"},
		"close mapping without flag": {&ProviderIR{EphemeralResources: []EphemeralResourceIR{{Name: "e", TypeName: "x_e", CloseMapping: mapping}}}, "has_close"},
	} {
		errs := ValidateProviderIR(tc.provider)
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), tc.want) {
			t.Errorf("%s: errors = %v, want one containing %q", name, errs, tc.want)
		}
	}

	// The index alone does not tell a user which construct is affected.
	errs := ValidateProviderIR(resource(attributes(AttributeIR{Schema: str})))
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "x_pet") {
		t.Errorf("errors = %v, want the construct's type name", errs)
	}
}
