package transformer

import (
	"fmt"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/parser"
)

// schemaReport collects what the conversion of schemas has to report. Component
// schemas are converted again for every operation that uses them, so it reports
// each problem only once.
type schemaReport struct {
	reported map[string]bool
	// unenforced holds the places of each keyword that the generated provider
	// does not enforce. These are reported together at the end, because specs
	// that use such a keyword often use it hundreds of times.
	unenforced map[string][]parser.SourceLocation
}

func newSchemaReport() *schemaReport {
	return &schemaReport{reported: make(map[string]bool), unenforced: make(map[string][]parser.SourceLocation)}
}

// add appends a diagnostic to diags, unless the same one was reported before.
func (r *schemaReport) add(diags *diagnostics.Diagnostics, severity diagnostics.Severity, loc parser.SourceLocation, summary, detail string) {
	if diags == nil || !r.first(summary+"\n"+detail+"\n"+locationKey(loc)) {
		return
	}
	*diags = diags.Append(diagnostics.Diagnostic{
		Severity:       severity,
		Summary:        summary,
		Detail:         detail,
		SourceLocation: locPtrOrNil(loc),
	})
}

// first reports whether key is new. A nil report remembers nothing.
func (r *schemaReport) first(key string) bool {
	if r == nil {
		return true
	}
	if r.reported[key] {
		return false
	}
	r.reported[key] = true
	return true
}

func locationKey(loc parser.SourceLocation) string {
	return fmt.Sprintf("%s:%d:%d:%s", loc.File, loc.Line, loc.Column, loc.Path)
}

// noteUnenforced records that the provider does not enforce keyword at loc.
func (r *schemaReport) noteUnenforced(keyword string, loc parser.SourceLocation) {
	if r != nil && r.first("unenforced\n"+keyword+"\n"+locationKey(loc)) {
		r.unenforced[keyword] = append(r.unenforced[keyword], loc)
	}
}

// flush reports the keywords that the provider does not enforce, each one with
// its first place.
func (r *schemaReport) flush(diags *diagnostics.Diagnostics) {
	for _, keyword := range sortedKeys(r.unenforced) {
		places := r.unenforced[keyword]
		slices.SortFunc(places, func(a, b parser.SourceLocation) int {
			if c := strings.Compare(a.File, b.File); c != 0 {
				return c
			}
			if a.Line != b.Line {
				return a.Line - b.Line
			}
			if a.Column != b.Column {
				return a.Column - b.Column
			}
			return strings.Compare(a.Path, b.Path)
		})
		where := "in one place"
		if len(places) > 1 {
			where = fmt.Sprintf("in %d places, first in this one", len(places))
		}
		*diags = diags.Append(diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  "Schema keyword is not enforced",
			Detail: fmt.Sprintf("The specification uses %s %s. The generated provider does not check it, "+
				"so invalid values are only rejected by the API during apply.", keyword, where),
			SourceLocation: locPtrOrNil(places[0]),
		})
	}
}
