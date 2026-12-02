package transformer

import (
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/parser"
)

func TestMatchName(t *testing.T) {
	cases := []struct {
		pattern string
		name    string
		want    bool
	}{
		{"pet", "pet", true},
		{"pet", "pets", false},
		{"pet*", "pets", true},
		{"pet*", "pet", true},
		{"*pet", "mypet", true},
		{"*pet", "pets", false},
		{"*pet*", "mypets", true},
		{"p?t", "pet", true},
		{"p?t", "pt", false},
		{"p?t", "pest", false},
		{"*", "anything", true},
		{"*", "", true},
		{"", "", true},
		{"", "x", false},
		{"admin_*", "admin_user", true},
		{"admin_*", "admin", false},
		{"admin_*", "user_admin", false},
	}

	for _, tc := range cases {
		t.Run(tc.pattern+"_"+tc.name, func(t *testing.T) {
			if got := MatchName(tc.pattern, tc.name); got != tc.want {
				t.Errorf("MatchName(%q, %q) = %v, want %v", tc.pattern, tc.name, got, tc.want)
			}
		})
	}
}

// TestMatchNameNoExponentialBacktracking checks that a pathological
// pattern with many '*' separated by literals must complete in polynomial time
// against a long non-matching name. The recursive matcher was exponential
// here; the iterative star-backtracking matcher is O(len(pattern)*len(name)).
func TestMatchNameNoExponentialBacktracking(t *testing.T) {
	pattern := "*a*a*a*a*a*b"
	name := strings.Repeat("a", 2000) // long, non-matching (no 'b')
	if MatchName(pattern, name) {
		t.Errorf("MatchName(%q, %q...) = true, want false", pattern, name[:8])
	}
}

func TestFilterSpecOperations(t *testing.T) {
	spec := &parser.Spec{Paths: map[string]*parser.PathItem{
		"/pets": {
			Post: &parser.Operation{OperationID: "createPet"},
			Get:  &parser.Operation{OperationID: "listPets"},
		},
		"/pets/{id}": {
			Get:    &parser.Operation{OperationID: "getPet"},
			Delete: &parser.Operation{OperationID: "deletePet"},
		},
		"/admin/status": {
			Get: &parser.Operation{OperationID: "getAdminStatus"},
		},
	}}
	dropped := FilterSpecOperations(spec, []string{"getPet", "deletePet", "list*"}, nil)
	if dropped != 3 {
		t.Fatalf("expected 3 dropped, got %d", dropped)
	}
	if spec.Paths["/pets"].Post == nil || spec.Paths["/pets"].Get != nil {
		t.Fatalf("expected listPets dropped but create retained, got %+v", spec.Paths["/pets"])
	}
	if _, ok := spec.Paths["/pets/{id}"]; ok {
		t.Fatalf("expected /pets/{id} path removed (all ops dropped), got %+v", spec.Paths["/pets/{id}"])
	}
	if spec.Paths["/admin/status"] == nil {
		t.Fatalf("expected /admin/status retained")
	}
}
