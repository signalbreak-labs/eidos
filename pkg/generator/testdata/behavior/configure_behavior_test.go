// Package provider: this file is copied into the provider generated from
// configure.yaml by the tests in pkg/generator. It configures the provider and
// sends requests through its data sources.
package provider

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	tfprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-log/tflogtest"

	"example.com/configured/internal/client"
)

// configure calls Configure with the given string arguments. "?" stands for an
// unknown value.
func configure(t *testing.T, config map[string]string) (*client.Client, tfprovider.ConfigureResponse) {
	t.Helper()
	ctx := context.Background()
	p := New("1.2.3")()
	var schema tfprovider.SchemaResponse
	p.Schema(ctx, tfprovider.SchemaRequest{}, &schema)
	objectType, ok := schema.Schema.Type().TerraformType(ctx).(tftypes.Object)
	if !ok {
		t.Fatal("the schema is not an object")
	}
	values := make(map[string]tftypes.Value)
	for name, typ := range objectType.AttributeTypes {
		value, set := config[name]
		switch {
		case !set:
			values[name] = tftypes.NewValue(typ, nil)
		case value == "?":
			values[name] = tftypes.NewValue(typ, tftypes.UnknownValue)
		case typ.Is(tftypes.Bool):
			values[name] = tftypes.NewValue(typ, value == "true")
		default:
			values[name] = tftypes.NewValue(typ, value)
		}
		delete(config, name)
	}
	if len(config) > 0 {
		t.Fatalf("the provider has no arguments %v", config)
	}
	var resp tfprovider.ConfigureResponse
	p.Configure(ctx, tfprovider.ConfigureRequest{Config: tfsdk.Config{
		Schema: schema.Schema,
		Raw:    tftypes.NewValue(objectType, values),
	}}, &resp)
	c, _ := resp.DataSourceData.(*client.Client)
	return c, resp
}

// summaries returns the severities and summaries of the response's diagnostics.
func summaries(resp tfprovider.ConfigureResponse) string {
	var out []string
	for _, d := range resp.Diagnostics {
		out = append(out, strings.ToLower(d.Severity().String()[:1])+":"+d.Summary())
	}
	return strings.Join(out, ", ")
}

func TestBehavior_Version(t *testing.T) {
	var resp tfprovider.MetadataResponse
	New("1.2.3")().Metadata(context.Background(), tfprovider.MetadataRequest{}, &resp)
	if resp.Version != "1.2.3" || resp.TypeName != "configured" {
		t.Errorf("metadata = %+v", resp)
	}
}

func TestBehavior_ConfigureDiagnostics(t *testing.T) {
	const missing = "w:Missing API credentials"
	tests := []struct {
		config map[string]string
		want   string
	}{
		{map[string]string{"bearer_token": "t"}, ""},
		{map[string]string{"header": "k"}, ""},
		{map[string]string{}, missing},
		{map[string]string{"query": "k"}, missing},
		{map[string]string{"bearer_token": "t", "endpoint": "?"}, "e:Unknown provider configuration value"},
		{map[string]string{"bearer_token": "?"}, "e:Unknown provider configuration value"},
		{map[string]string{"bearer_token": "t", "client_secret": "?"}, "e:Unknown provider configuration value"},
		{map[string]string{"bearer_token": "t", "tls_skip_verify": "?"}, "e:Unknown provider configuration value"},
		{map[string]string{"bearer_token": "t", "endpoint": "api.example.com"}, "e:Invalid endpoint"},
		{map[string]string{"bearer_token": "t", "endpoint": ""}, "e:Invalid endpoint"},
		{map[string]string{"bearer_token": "t", "client_id": "id"}, "e:Incomplete API credentials"},
		{map[string]string{"bearer_token": "t", "client_secret": "s"}, "e:Incomplete API credentials"},
		{map[string]string{"bearer_token": "t", "client_id": "id", "client_secret": "s"}, ""},
	}
	for _, tc := range tests {
		c, resp := configure(t, tc.config)
		if got := summaries(resp); got != tc.want {
			t.Errorf("diagnostics = %q, want %q", got, tc.want)
		}
		if (c == nil) != resp.Diagnostics.HasError() {
			t.Errorf("%q: client = %v", tc.want, c)
		}
	}
}

func TestBehavior_RequestsCarryOnlyTheirCredentials(t *testing.T) {
	var got string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"machine-secret"}`))
			return
		}
		if ua := r.UserAgent(); ua != "terraform-provider-configured/1.2.3" {
			t.Errorf("User-Agent = %q", ua)
		}
		got = strings.Trim(strings.Join([]string{r.Header.Get("Authorization"), r.Header.Get("X-Unusual"), r.URL.Query().Get("q")}, "|"), "|")
		_, _ = w.Write([]byte(`{"state":"on"}`))
	}))
	t.Cleanup(srv.Close)

	logFile := filepath.Join(t.TempDir(), "trace.log")
	c, resp := configure(t, map[string]string{
		"endpoint":                     srv.URL,
		"tls_skip_verify":              "true",
		"bearer_token":                 "bearer-secret",
		"username":                     "user-secret",
		"header":                       "header-secret",
		"query":                        "query-secret",
		"client_id":                    "id-secret",
		"client_secret":                "client-secret",
		"token_url":                    srv.URL + "/token",
		"log_file":                     logFile,
		"log_capture_request_headers":  "true",
		"log_capture_response_headers": "true",
		"log_capture_request_body":     "true",
	})
	if len(resp.Diagnostics) > 0 {
		t.Fatal(resp.Diagnostics)
	}

	var output bytes.Buffer
	ctx := tflogtest.RootLogger(context.Background(), &output)
	read := func(name, want string, readRemote func(*datasource.ReadResponse)) {
		t.Helper()
		var resp datasource.ReadResponse
		got = "no request"
		readRemote(&resp)
		if resp.Diagnostics.HasError() {
			t.Errorf("%s: %v", name, resp.Diagnostics)
		}
		if got != want {
			t.Errorf("%s: credentials = %q, want %q", name, got, want)
		}
	}
	read("default", "Bearer bearer-secret", func(resp *datasource.ReadResponse) {
		(&GetDefaultDataSource{client: c}).readRemote(ctx, &GetDefaultDataSourceModel{}, resp)
	})
	read("public", "", func(resp *datasource.ReadResponse) {
		(&GetPublicDataSource{client: c}).readRemote(ctx, &GetPublicDataSourceModel{}, resp)
	})
	read("both", "header-secret|query-secret", func(resp *datasource.ReadResponse) {
		(&GetBothDataSource{client: c}).readRemote(ctx, &GetBothDataSourceModel{}, resp)
	})
	read("basic", "Basic dXNlci1zZWNyZXQ6", func(resp *datasource.ReadResponse) { // "user-secret:"
		(&GetBasicDataSource{client: c}).readRemote(ctx, &GetBasicDataSourceModel{}, resp)
	})
	read("machine", "Bearer machine-secret", func(resp *datasource.ReadResponse) {
		(&GetMachineDataSource{client: c}).readRemote(ctx, &GetMachineDataSourceModel{}, resp)
	})

	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	trace, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"trace log": string(trace), "tflog": output.String()} {
		if strings.Contains(text, "secret") || strings.Contains(text, "dXNlc") {
			t.Errorf("the %s contains a credential:\n%s", name, text)
		}
		if !strings.Contains(text, srv.URL+"/both?q=") {
			t.Errorf("the %s misses a request:\n%s", name, text)
		}
	}
}
