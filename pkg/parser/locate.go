package parser

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
)

// locateDiagnostics adds the JSON Pointer of the offending value to every
// diagnostic that has a source position but no path yet. The converters report
// the position of the node they are looking at; finding its pointer here spares
// them from threading a path through every function. Where several values start
// at the same position (an object and its first member), the outermost one is
// named.
func locateDiagnostics(root Node, diags []Diagnostic) []Diagnostic {
	wanted := make(map[sourcePosition]bool)
	for _, d := range diags {
		if d.SourceLocation != nil && d.SourceLocation.Path == "" && d.SourceLocation.Line > 0 {
			wanted[positionOf(*d.SourceLocation)] = true
		}
	}
	if len(wanted) == 0 {
		return diags
	}

	found := make(map[sourcePosition]*objectPos, len(wanted))
	seen := make(map[Node]bool)
	record := func(loc SourceLocation, pos *objectPos) {
		p := positionOf(loc)
		if _, ok := found[p]; !ok && wanted[p] {
			found[p] = pos
		}
	}
	var walk func(n Node, pos *objectPos)
	walk = func(n Node, pos *objectPos) {
		if n == nil || seen[n] {
			return
		}
		seen[n] = true
		record(nodeLoc(n), pos)
		switch v := n.(type) {
		case *MapNode:
			for _, e := range v.Entries {
				child := pos.child(keyString(e.Key))
				if e.Key != nil {
					record(e.Key.SourceLocation, child)
				}
				walk(e.Value, child)
			}
		case *SequenceNode:
			for i, item := range v.Items {
				walk(item, pos.child(strconv.Itoa(i)))
			}
		}
	}
	walk(root, nil)

	out := make([]Diagnostic, len(diags))
	for i, d := range diags {
		if d.SourceLocation != nil && d.SourceLocation.Path == "" {
			// The document root has no pointer worth adding.
			if pos := found[positionOf(*d.SourceLocation)]; pos != nil {
				loc := *d.SourceLocation
				loc.Path = pos.pointer()
				d.SourceLocation = &loc
				d.Detail = fmt.Sprintf("%s (at %s)", d.Detail, loc.Path)
			}
		}
		out[i] = d
	}
	return out
}

// LocateDiagnostics adds the JSON Pointer of the offending value to each
// diagnostic about a position in one of the spec's documents, like the
// diagnostics of the parser itself have it.
func (s *Spec) LocateDiagnostics(diags []Diagnostic) []Diagnostic {
	if s.refs == nil {
		return diags
	}
	for _, file := range slices.Sorted(maps.Keys(s.refs.byFile)) {
		diags = locateDiagnostics(s.refs.byFile[file].root, diags)
	}
	return diags
}

// newDiagnostics returns the diagnostics in all that reported does not contain.
func newDiagnostics(all, reported []Diagnostic) []Diagnostic {
	type identity struct {
		summary, detail string
		loc             SourceLocation
	}
	identify := func(d Diagnostic) identity {
		id := identity{summary: d.Summary, detail: d.Detail}
		if d.SourceLocation != nil {
			id.loc = *d.SourceLocation
		}
		return id
	}
	known := make(map[identity]bool, len(reported))
	for _, d := range reported {
		known[identify(d)] = true
	}
	var out []Diagnostic
	for _, d := range all {
		if !known[identify(d)] {
			out = append(out, d)
		}
	}
	return out
}
