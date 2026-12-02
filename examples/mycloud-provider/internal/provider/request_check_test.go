package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// wantRequest is the request that a test expects.
type wantRequest struct {
	method, path string
	// query, headers and form have the values that it must have.
	query, headers, form map[string]string
	// body is a JSON object with the properties that the body must have.
	body string
	// repeats allows more than one request, for more pages.
	repeats bool
}

// respondTo returns a handler for the expected request. It fails the test for
// other requests, or if there is none or more than one.
func respondTo(t *testing.T, want wantRequest, status int, response string) http.HandlerFunc {
	t.Helper()
	var requests atomic.Int32
	t.Cleanup(func() {
		if n := requests.Load(); n == 0 || n > 1 && !want.repeats {
			t.Errorf("sent %d requests, want 1", n)
		}
	})
	return func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != want.method || r.URL.Path != want.path {
			t.Errorf("sent %s %s, want %s %s", r.Method, r.URL.Path, want.method, want.path)
		}
		for name, value := range want.query {
			if got := r.URL.Query().Get(name); got != value {
				t.Errorf("query parameter %s = %q, want %q", name, got, value)
			}
		}
		for name, value := range want.headers {
			if got := r.Header.Get(name); got != value {
				t.Errorf("header %s = %q, want %q", name, got, value)
			}
		}
		for name, value := range want.form {
			if got := r.PostFormValue(name); got != value {
				t.Errorf("form field %s = %q, want %q", name, got, value)
			}
		}
		if want.body != "" {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			if !containsJSON(parseJSON(t, string(body)), parseJSON(t, want.body)) {
				t.Errorf("sent %s, want %s", body, want.body)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status != http.StatusNoContent && status != http.StatusNotModified {
			_, _ = io.WriteString(w, response)
		}
	}
}

func parseJSON(t *testing.T, text string) any {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Errorf("%q is not JSON: %v", text, err)
	}
	return value
}

// containsJSON reports whether got has all properties of want, at all levels.
func containsJSON(got, want any) bool {
	wanted, ok := want.(map[string]any)
	if !ok {
		return reflect.DeepEqual(got, want)
	}
	object, ok := got.(map[string]any)
	for name, value := range wanted {
		ok = ok && containsJSON(object[name], value)
	}
	return ok
}

// setNulls sets all fields of a model to null values of the type of its schema.
func setNulls(t *testing.T, schemaType attr.Type, model any) {
	t.Helper()
	ctx := context.Background()
	objectType, ok := schemaType.TerraformType(ctx).(tftypes.Object)
	if !ok {
		t.Fatalf("the schema has the type %s", schemaType)
	}
	nulls := map[string]tftypes.Value{}
	for name, attributeType := range objectType.AttributeTypes {
		nulls[name] = tftypes.NewValue(attributeType, nil)
	}
	value, err := schemaType.ValueFromTerraform(ctx, tftypes.NewValue(objectType, nulls))
	if err != nil {
		t.Fatal(err)
	}
	object, ok := value.(basetypes.ObjectValue)
	if !ok {
		t.Fatalf("the model is %s", value)
	}
	requireNoErrors(t, object.As(ctx, model, basetypes.ObjectAsOptions{}))
}

// requireValue fails the test if an attribute does not have the wanted value.
func requireValue(t *testing.T, name string, got, want attr.Value) {
	t.Helper()
	if !want.Equal(got) {
		t.Errorf("%s = %s, want %s", name, got, want)
	}
}
