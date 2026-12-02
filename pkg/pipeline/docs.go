package pipeline

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
)

// describeDocs fills in what the specification says about the documentation of
// the provider and its constructs: the external documentation, and the first tag
// of their operations, which groups the pages.
func (inf *inference) describeDocs(preview *ir.ProviderIR) {
	seen := map[string]bool{}
	preview.Docs.SeeAlso = inf.externalDocs(inf.spec.ExternalDocs, seen)
	of := func(mappings ...ir.OperationMappingIR) ir.DocsIR {
		var docs ir.DocsIR
		for _, m := range mappings {
			op := parserOp(inf.spec, m.PathTemplate, m.Method)
			if op == nil {
				continue
			}
			if docs.Subcategory == "" && len(op.Tags) > 0 {
				docs.Subcategory = strings.TrimSpace(op.Tags[0])
			}
			if docs.SeeAlso == nil {
				docs.SeeAlso = inf.externalDocs(op.ExternalDocs, seen)
			}
		}
		return docs
	}
	for i := range preview.Resources {
		r := &preview.Resources[i]
		r.Docs = of(r.CRUDMapping.Create, r.CRUDMapping.Read)
	}
	for i := range preview.DataSources {
		preview.DataSources[i].Docs = of(preview.DataSources[i].ReadMapping)
	}
	for i := range preview.Actions {
		preview.Actions[i].Docs = of(preview.Actions[i].InvokeMapping)
	}
	for i := range preview.EphemeralResources {
		preview.EphemeralResources[i].Docs = of(preview.EphemeralResources[i].OpenMapping)
	}
	for i := range preview.ListResources {
		preview.ListResources[i].Docs = of(preview.ListResources[i].ListMapping)
	}
	for i := range preview.Functions {
		// Functions have no mapping: they do not call the API.
		for _, key := range inf.index.find(preview.Functions[i].SourceOperation) {
			preview.Functions[i].Docs = of(ir.OperationMappingIR{Method: key.method, PathTemplate: key.path})
			break
		}
	}
}

// externalDocs returns the link to external documentation, or nil. It reports a
// link that is not an http or https URL once: nobody could follow it, or it runs
// code instead.
func (inf *inference) externalDocs(docs *parser.ExternalDocs, seen map[string]bool) *ir.LinkIR {
	if docs == nil || strings.TrimSpace(docs.URL) == "" {
		return nil
	}
	link := strings.TrimSpace(docs.URL)
	u, err := url.Parse(link)
	if err != nil || u.Host == "" || !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		if !seen[link] {
			seen[link] = true
			*inf.diags = append(*inf.diags, diagnostics.Diagnostic{
				Severity: diagnostics.Info,
				Summary:  "External documentation is not linked",
				Detail:   fmt.Sprintf("The URL %q of externalDocs is not an http or https URL.", link),
			})
		}
		return nil
	}
	return &ir.LinkIR{URL: u.String(), Description: strings.TrimSpace(docs.Description)}
}
