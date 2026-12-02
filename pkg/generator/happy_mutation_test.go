package generator_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// happyMutations are defects in the provider of acceptance.yaml. Each makes the
// named happy cases fail, and no others. nth is the occurrence of old to
// replace, starting at 1.
var happyMutations = []struct {
	file, old, new string
	nth            int
	tests          []string
}{
	// Method, path, parameters and body of requests.
	{"resource_label.go", "http.MethodPost", "http.MethodPut", 1, []string{"TestLabelResource_Create_Happy"}},
	{"resource_label.go", "json.Marshal(body)", "json.Marshal(map[string]any{})", 2, []string{"TestLabelResource_Update_Happy"}},
	{"resource_label.go", `reqPath := "/groups/{group}/labels/{labelName}"`, `reqPath := "/groups/{group}/tags/{labelName}"`, 3, []string{"TestLabelResource_Delete_Happy"}},
	{"resource_limit.go", `[]string{"id"}`, `[]string{"step"}`, 1, []string{"TestLimitResource_Create_Happy"}},
	{"resource_ship.go", `query.Set("region"`, `query.Set("zone"`, 1, []string{"TestShipResource_Read_Happy"}},
	{"action_reset_counter.go", `requestBody(config, "reset_reason")`, "requestBody(config)", 1, []string{"TestResetCounterAction_Invoke_Happy"}},
	{"data_source_get_status.go", `Set("X-Region"`, `Set("X-Zone"`, 1, []string{"TestGetStatusDataSource_Read_Happy"}},
	{"list_counter.go", `"/counters"`, `"/counter"`, 1, []string{"TestCounterListResource_List_Happy"}},
	// Values from responses.
	{"resource_label.go", "readModel(state, data)", `readModel(state, map[string]any{"labelName": data["labelName"], "color": data["label_name"], "weight": data["weight"]})`, 1,
		[]string{"TestLabelResource_Read_Happy"}},
	{"data_source_list_counters.go", `"items": items}`, `"items": items[:0]}`, 1, []string{"TestListCountersDataSource_Read_Happy"}},
	{"ephemeral_create_session.go", "applyJSONToModel(&config, data)", `applyJSONToModel(&config, map[string]any{"access_token": data["userName"]})`, 1,
		[]string{"TestCreateSessionEphemeralResource_Open_Happy"}},
}

var failedTest = regexp.MustCompile(`(?m)^--- FAIL: (\w+)`)

// checkHappyCases checks that the generated happy cases find the defects of
// happyMutations in the provider in dir, and only those. It changes the
// provider.
func checkHappyCases(t *testing.T, dir string) {
	t.Helper()
	var want []string
	for _, m := range happyMutations {
		path := filepath.Join(dir, "internal", "provider", m.file)
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		parts := strings.SplitAfterN(string(source), m.old, m.nth+1)
		if len(parts) <= m.nth {
			t.Fatalf("%s: %q occurs fewer than %d times", m.file, m.old, m.nth)
		}
		parts[m.nth-1] = strings.TrimSuffix(parts[m.nth-1], m.old) + m.new
		//nolint:gosec // The path is inside the test's own temporary directory.
		if err := os.WriteFile(path, []byte(strings.Join(parts, "")), 0o600); err != nil {
			t.Fatal(err)
		}
		want = append(want, m.tests...)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "test", "-vet=off", "-skip", "^TestAcc", "-run", "_Happy$", "./internal/provider")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("the happy cases pass for a broken provider:\n%s", out)
	}
	failed := failedTest.FindAllSubmatch(out, -1)
	got := make([]string, 0, len(failed))
	for _, match := range failed {
		got = append(got, string(match[1]))
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("failed tests: %q\nwant: %q\n%s", got, want, out)
	}
}
