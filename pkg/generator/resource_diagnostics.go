package generator

import (
	"fmt"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/schema"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// ResourceDiagnostics reports what the generated code of managed resources
// cannot do, with its cause: operations that are not wired, nested attributes
// that Terraform cannot represent, and path parameters that always have the
// same one of several values.
func ResourceDiagnostics(resources []ir.ResourceIR) diagnostics.Diagnostics {
	var diags diagnostics.Diagnostics
	warnf := func(summary, format string, args ...any) {
		diags = append(diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning, Summary: summary, Detail: fmt.Sprintf(format, args...),
		})
	}
	type pin struct{ placeholder, value, choices string }
	pinned := map[pin][]string{}
	var pins []pin // in the order of their first use

	for _, r := range resources {
		name := resourceTypeName(r)
		plan := planResourceWiring(r)
		switch {
		case plan.unwired != nil:
			warnf(fmt.Sprintf("Resource %q is not wired to a remote API endpoint", name),
				"Every operation of the resource only reports an error when it is used, because %s. "+
					"Name the right operations in a resource_overrides entry, or leave the resource out with skip: true.", plan.unwired)
		case plan.unwiredUpdate != nil:
			warnf(fmt.Sprintf("Resource %q cannot be updated", name),
				"Every change replaces the remote object, because the update operation cannot be used: %s.", plan.unwiredUpdate)
		}
		if plan.delete.unsentBody != "" {
			warnf("Request body of a delete is not sent",
				"The body of %s %s, which deletes the resource %q, has the media type %q. Only JSON can be sent there.",
				plan.delete.method, plan.delete.template, name, plan.delete.unsentBody)
		}
		for _, path := range droppedAttributes(r.Schema, "") {
			warnf("Nested attribute is not generated",
				"The attribute %q of resource %q has a type that Terraform cannot represent there. It cannot be configured, and its value is never sent or read. "+
					"If the API replaces the whole object when it is updated, updates clear it.", path, name)
		}
		for _, op := range []crudOperationPlan{plan.create, plan.read, plan.updateOp, plan.delete} {
			for _, sub := range op.subs {
				if len(sub.choices) < 2 {
					continue
				}
				p := pin{sub.placeholder, sub.literal, strings.Join(sub.choices, ", ")}
				if !slices.Contains(pins, p) {
					pins = append(pins, p)
				}
				if !slices.Contains(pinned[p], name) {
					pinned[p] = append(pinned[p], name)
				}
			}
		}
	}
	for _, p := range pins {
		warnf("Path parameter always has its first value",
			"The path parameter {%s} can be one of %s. No attribute supplies it, so the requests of these resources always use %q: %s. "+
				"path_params in a resource_overrides entry can name an attribute that has the value.",
			p.placeholder, p.choices, p.value, strings.Join(pinned[p], ", "))
	}
	return diags
}

// droppedAttributes returns the paths of the nested attributes that the
// resource schema leaves out.
func droppedAttributes(s ir.ObjectSchemaIR, parent string) []string {
	var dropped []string
	for _, attr := range s.Attributes {
		path := fullAttrPath(parent, attr.Name)
		dynamic := schema.IsDynamicAttribute(attr.Schema)
		nested := attr.Schema.Collection != nil && attr.Schema.Collection.ElementType.Collection != nil
		if (dynamic || nested) && parent != "" && frameworkResourceAttributeExpr(attr, path) == nil {
			dropped = append(dropped, strings.ReplaceAll(path, collectionPathSuffix, ""))
		}
		if dynamic || nested {
			continue // nothing inside has an attribute of its own
		}
		inner := attr.Schema
		if inner.Collection != nil {
			inner, path = inner.Collection.ElementType, path+collectionPathSuffix
		}
		dropped = append(dropped, droppedAttributes(ir.ObjectSchemaIR{Attributes: inner.Attributes}, path)...)
	}
	for _, block := range s.Blocks {
		path := fullAttrPath(parent, block.Name)
		if block.NestingMode != ir.NestingSingle {
			path += collectionPathSuffix
		}
		dropped = append(dropped, droppedAttributes(block.Schema, path)...)
	}
	return dropped
}
