package generator

import (
	"fmt"
	"path"
	"slices"

	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/schema"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// TerraformTestFile returns the generated tests/<name>.tftest.hcl file for a
// single managed resource. Its run block plans the supporting module and checks
// a planned value. It does not apply it: that would send a request with
// placeholder values to the real API.
func TerraformTestFile(_ ir.ProviderIR, r ir.ResourceIR, _ BuildConfig) File {
	relPath := fmt.Sprintf("tests/%s.tftest.hcl", naming.SnakeCase(r.Name))
	return safeFile(relPath, func() File { return staticFile(relPath, generateTerraformTestHCL(r)) })
}

// TerraformTestModuleFile returns the generated tests/modules/<name>/main.tf
// module for a single managed resource. The module declares required_providers,
// configures the generated provider with dummy values, exposes variables for
// the resource's required primitive attributes, and emits the resource under
// test along with an output for the value that the test checks.
func TerraformTestModuleFile(pir ir.ProviderIR, r ir.ResourceIR, cfg BuildConfig) File {
	relPath := path.Join("tests", "modules", naming.SnakeCase(r.Name), "main.tf")
	return safeFile(relPath, func() File { return staticFile(relPath, generateTerraformTestModuleHCL(pir, r, cfg)) })
}

// TerraformTestFiles returns the complete set of generated Terraform native
// test files for a provider. For each resource it emits both the
// .tftest.hcl orchestration file and the supporting module file.
func TerraformTestFiles(pir ir.ProviderIR, cfg BuildConfig) []File {
	files := make([]File, 0, len(pir.Resources)*2)
	for _, r := range pir.Resources {
		files = append(files, TerraformTestFile(pir, r, cfg), TerraformTestModuleFile(pir, r, cfg))
	}
	return files
}

// generateTerraformTestHCL builds the .tftest.hcl body for a resource.
func generateTerraformTestHCL(r ir.ResourceIR) string {
	var h hclBuilder
	variables := terraformTestVariables(r.Schema)

	h.writeLinef("# This test only plans the resource, so it checks the configuration against the")
	h.writeLinef("# schema of the provider without calling the API. To create the resource, use")
	h.writeLinef("# \"command = apply\", and configure the provider in the module for an API that")
	h.writeLinef("# you can test with.")
	h.writeLinef("run %s {", hclString("plan_"+naming.SnakeCase(r.Name)))
	h.indent++
	h.writeLinef("command = plan")

	if len(variables) > 0 {
		h.writeLinef("")
		h.writeLinef("variables {")
		h.indent++
		rows := &hclRows{h: &h}
		for _, attr := range variables {
			rows.add(terraformVariableName(attr.Name), terraformTestVariableValue(attr.Schema))
		}
		rows.flush()
		h.indent--
		h.writeLinef("}")
	}

	h.writeLinef("")
	h.writeLinef("module {")
	h.indent++
	h.writeLinef("source = %s", hclString("./tests/modules/"+naming.SnakeCase(r.Name)))
	h.indent--
	h.writeLinef("}")

	if checked := terraformTestChecked(variables); checked != nil {
		h.writeLinef("")
		h.writeLinef("assert {")
		h.indent++
		h.writeLinef("condition     = output.%s == var.%s", checked.Name, terraformVariableName(checked.Name))
		h.writeLinef("error_message = %s", hclString("unexpected "+checked.Name))
		h.indent--
		h.writeLinef("}")
	}

	h.indent--
	h.writeLinef("}")
	return h.b.String()
}

// generateTerraformTestModuleHCL builds the supporting module main.tf body.
func generateTerraformTestModuleHCL(pir ir.ProviderIR, r ir.ResourceIR, cfg BuildConfig) string {
	var h hclBuilder
	localName := providerTypeName(pir)

	h.writeLinef("terraform {")
	h.indent++
	h.writeLinef("required_providers {")
	h.indent++
	h.writeLinef("%s = {", localName)
	h.indent++
	h.writeLinef("source = %s", hclString(cfg.namespace()+"/"+cfg.providerName()))
	h.indent--
	h.writeLinef("}")
	h.indent--
	h.writeLinef("}")
	h.indent--
	h.writeLinef("}")

	h.writeLinef("")
	h.writeLinef("provider %s {", hclString(localName))
	h.indent++
	writeTerraformTestProviderConfig(&h, pir)
	h.indent--
	h.writeLinef("}")

	variables := terraformTestVariables(r.Schema)
	for _, attr := range variables {
		h.writeLinef("")
		h.writeLinef("variable %s {", hclString(terraformVariableName(attr.Name)))
		h.indent++
		h.writeLinef("type = %s", terraformTestVariableType(attr.Schema))
		h.indent--
		h.writeLinef("}")
	}

	h.writeLinef("")
	h.writeLinef("resource %s \"example\" {", hclString(resourceTypeName(r)))
	h.indent++
	writeTerraformTestResourceBody(&h, r.Schema, variables)
	h.indent--
	h.writeLinef("}")

	if checked := terraformTestChecked(variables); checked != nil {
		h.writeLinef("")
		h.writeLinef("output %s {", hclString(checked.Name))
		h.indent++
		h.writeLinef("value = %s.example.%s", resourceTypeName(r), checked.Name)
		h.indent--
		h.writeLinef("}")
	}
	return h.b.String()
}

// writeTerraformTestProviderConfig writes dummy values for all required
// provider configuration attributes. Planning a new resource does not use them.
func writeTerraformTestProviderConfig(h *hclBuilder, pir ir.ProviderIR) {
	config := ir.ObjectSchemaIR{Blocks: pir.ConfigSchema.Blocks}
	for _, attr := range pir.ConfigSchema.Attributes {
		switch {
		case !attr.Required:
			continue
		case attr.Name == EndpointAttribute:
			// Configure rejects the usual placeholder: it is not a URL.
			var endpoint any = exampleEndpoint
			attr.Schema.Const = &endpoint
		}
		config.Attributes = append(config.Attributes, attr)
	}
	writeHCLBody(h, config)
}

// writeTerraformTestResourceBody writes the required attributes of the resource
// and the ones that they cannot be without. The variables supply the values of
// their attributes.
func writeTerraformTestResourceBody(h *hclBuilder, obj ir.ObjectSchemaIR, variables []ir.AttributeIR) {
	needed := map[string]bool{}
	var need func(attr ir.AttributeIR)
	need = func(attr ir.AttributeIR) {
		if needed[attr.Name] || !includeInExample(attr) {
			return
		}
		needed[attr.Name] = true
		for _, other := range obj.Attributes {
			if slices.Contains(attr.AlsoRequires, other.Name) {
				need(other)
			}
		}
	}
	for _, attr := range obj.Attributes {
		if attr.Required {
			need(attr)
		}
	}

	rows := &hclRows{h: h}
	for _, attr := range variables {
		rows.add(attr.Name, "var."+terraformVariableName(attr.Name))
		delete(needed, attr.Name)
	}
	rows.flush()
	rest := ir.ObjectSchemaIR{Blocks: obj.Blocks}
	for _, attr := range obj.Attributes {
		if needed[attr.Name] {
			rest.Attributes = append(rest.Attributes, attr)
		}
	}
	writeHCLBody(h, rest)
}

// terraformTestVariables returns the required attributes that a Terraform
// variable supplies: primitive values and collections of them.
func terraformTestVariables(obj ir.ObjectSchemaIR) []ir.AttributeIR {
	var attrs []ir.AttributeIR
	for _, attr := range obj.Attributes {
		value := attr.Schema
		if value.Collection != nil {
			value = value.Collection.ElementType
		}
		if attr.Required && schema.IsPrimitiveSchema(value) && !schema.IsDynamicAttribute(attr.Schema) {
			attrs = append(attrs, attr)
		}
	}
	return attrs
}

// terraformVariableName returns the name of the variable for an attribute.
// Terraform reserves the names of the arguments of module blocks.
func terraformVariableName(attr string) string {
	switch attr {
	case "source", "version", "providers", "count", "for_each", "lifecycle", "depends_on", "locals":
		return "example_" + attr
	}
	return attr
}

// terraformTestChecked returns the variable that the test compares with the
// planned value, or nil. Terraform does not allow sensitive values in outputs
// that are not sensitive themselves, and write-only ones are not in the plan.
func terraformTestChecked(variables []ir.AttributeIR) *ir.AttributeIR {
	for i, attr := range variables {
		if attr.Schema.Collection == nil && !attr.Sensitive && !attr.Schema.Sensitive && !attr.WriteOnly && !attr.Schema.WriteOnly {
			return &variables[i]
		}
	}
	return nil
}

// terraformTestVariableType returns the HCL type expression for a variable
// declaration that matches the schema of its attribute.
func terraformTestVariableType(s ir.SchemaIR) string {
	if s.Collection != nil {
		element := terraformTestPrimitiveTypeName(s.Collection.ElementType.Type)
		switch s.Collection.Kind {
		case ir.Set:
			return "set(" + element + ")"
		case ir.Map:
			return "map(" + element + ")"
		}
		return "list(" + element + ")"
	}
	return terraformTestPrimitiveTypeName(s.Type)
}

func terraformTestPrimitiveTypeName(t ir.PrimitiveType) string {
	switch t {
	case ir.TypeInt, ir.TypeFloat:
		return "number"
	case ir.TypeBool:
		return "bool"
	case ir.TypeDynamic:
		return "any"
	default:
		return "string"
	}
}

// terraformTestVariableValue returns the HCL literal of a variable in the
// .tftest.hcl file. It satisfies the validators of the attribute.
func terraformTestVariableValue(s ir.SchemaIR) string {
	switch {
	case s.Collection == nil:
		return schemaExampleLiteral(s)
	case s.Collection.Kind == ir.Map:
		return exampleMap(s, schemaExampleLiteral(s.Collection.ElementType))
	}
	return exampleList(s, schemaExampleLiteral)
}
