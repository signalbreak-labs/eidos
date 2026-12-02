package generator_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/signalbreak-labs/eidos/pkg/api"
	"github.com/signalbreak-labs/eidos/pkg/generator"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
)

// TestNestedUnions_RuntimeRoundTrip generates the nested-unions reference spec
// (items[].match is oneOf[string, MatchRule]; Item recurses into items) and
// runs a test inside the generated module that (1) validates the resource
// schema with the plugin framework — a Dynamic inside the list would fail
// here — (2) decodes an API response holding both alternatives at two levels
// into the model and re-encodes it to identical JSON, and (3) parses a
// Dynamic array of objects with different keys (inferTFTypes).
func TestNestedUnions_RuntimeRoundTrip(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping generated-module test in -short mode")
	}
	data, err := os.ReadFile("../../test/specs/nested-unions.yaml")
	if err != nil {
		t.Fatal(err)
	}
	resp := api.ValidateSpec(context.Background(), pipeline.Source{Data: data, Name: "nested-unions.yaml"}, nil)
	if !resp.Valid || resp.IRPreview == nil {
		t.Fatalf("nested-unions spec invalid: %+v", resp.Diagnostics)
	}
	tmp := t.TempDir()
	if _, err := generator.Run(resp.IRPreview, generator.Options{
		Mode:           generator.ModeWrite,
		OutputDir:      tmp,
		CollectOptions: generator.DefaultCollectOptions(),
	}); err != nil {
		t.Fatalf("generator.Run: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "internal", "provider", "union_roundtrip_test.go"), []byte(unionRoundTripTest), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	for _, args := range [][]string{{"mod", "tidy"}, {"test", "./internal/provider", "-run", "TestUnionRoundTrip", "-v"}} {
		cmd := exec.CommandContext(ctx, "go", args...)
		cmd.Dir = tmp
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %v failed: %v\n%s", args, err, out)
		}
	}
}

const unionRoundTripTest = `package provider

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"io"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

func TestUnionRoundTrip(t *testing.T) {
	r := &GroupResource{}
	var sr resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &sr)
	if d := sr.Schema.ValidateImplementation(context.Background()); d.HasError() {
		t.Fatalf("schema invalid: %v", d)
	}
	listType := sr.Schema.Attributes["items"].GetType().(basetypes.ListType)
	model := GroupResourceModel{Items: types.ListNull(listType.ElemType), Name: types.StringNull()}

	body := ` + "`" + `{"name":"g","items":[{"name":"a","match":"x"},{"name":"b","match":{"field":"f","value":"v"},"items":[{"match":"y"},{"match":{"field":"z"}}]}]}` + "`" + `
	var data map[string]any
	dec := json.NewDecoder(stringsReader(body))
	dec.UseNumber()
	if err := dec.Decode(&data); err != nil {
		t.Fatal(err)
	}
	if err := applyJSONToModel(&model, data); err != nil {
		t.Fatalf("applyJSONToModel: %v", err)
	}
	out, err := modelToJSONMap(&model)
	if err != nil {
		t.Fatalf("modelToJSONMap: %v", err)
	}
	gotJSON, _ := json.Marshal(out)
	var got, want any
	_ = json.Unmarshal(gotJSON, &got)
	_ = json.Unmarshal([]byte(body), &want)
	// The encoder drops null attributes inside objects only at the top level;
	// normalize by removing nils.
	if !reflect.DeepEqual(stripNil(got), stripNil(want)) {
		t.Fatalf("round trip mismatch:\n got %s\nwant %s", gotJSON, body)
	}

	// #3: a Dynamic value holding objects with different keys parses.
	if _, err := dynamicValueFromRaw(nil, []any{map[string]any{"a": json.Number("1")}, map[string]any{"b": "x"}}); err != nil {
		t.Fatalf("heterogeneous objects: %v", err)
	}
}

func stripNil(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range x {
			if val != nil {
				out[k] = stripNil(val)
			}
		}
		return out
	case []any:
		for i := range x {
			x[i] = stripNil(x[i])
		}
	}
	return v
}

type sr struct {
	s string
	i int
}

func (r *sr) Read(p []byte) (int, error) {
	if r.i >= len(r.s) {
		return 0, io.EOF
	}
	n := copy(p, r.s[r.i:])
	r.i += n
	return n, nil
}

func stringsReader(s string) *sr { return &sr{s: s} }
`
