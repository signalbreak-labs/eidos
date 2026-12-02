package pipeline

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// partialGroups returns a spec with n incomplete CRUD groups, each with two
// paths. Every write in them has to be classified on its own.
func partialGroups(n int) []byte {
	var b strings.Builder
	b.WriteString("openapi: 3.0.3\ninfo: {title: acme, version: '1'}\npaths:\n")
	write := `requestBody: {content: {application/json: {schema: {type: object, properties: {name: {type: string}}}}}}, responses: {"200": {description: ok}}`
	for i := range n {
		fmt.Fprintf(&b, "  /r%[1]d: {post: {operationId: create%[1]d, %[2]s}}\n", i, write)
		fmt.Fprintf(&b, "  /r%[1]d/{id}:\n    parameters: [{name: id, in: path, required: true, schema: {type: string}}]\n", i)
		fmt.Fprintf(&b, "    put: {operationId: put%[1]d, %[2]s}\n    patch: {operationId: patch%[1]d, %[2]s}\n", i, write)
	}
	return []byte(b.String())
}

// TestBuildProviderIR_Scales guards against work that grows with the square of
// the number of operations. With such work, this spec takes over a minute.
func TestBuildProviderIR_Scales(t *testing.T) {
	spec := partialGroups(500)
	start := time.Now()
	provider, _, _, err := BuildProviderIR(spec, nil)
	if err != nil || len(provider.Actions) != 1500 {
		t.Fatalf("got %v, %v", provider, err)
	}
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("1000 paths took %s", took)
	}
}

func BenchmarkBuildProviderIR(b *testing.B) {
	for _, groups := range []int{125, 500, 2000} {
		spec := partialGroups(groups)
		b.Run(fmt.Sprintf("paths=%d", 2*groups), func(b *testing.B) {
			for b.Loop() {
				if _, _, _, err := BuildProviderIR(spec, nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
