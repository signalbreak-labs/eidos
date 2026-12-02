package pipeline

import (
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/parser"
)

func TestProviderName_RepositoryPrefix(t *testing.T) {
	for title, want := range map[string]string{
		"terraform-provider-foo":  "foo",
		"Terraform Provider Foo":  "foo",
		"terraform-provider":      "generated",
		"My Terraform Provider X": "my-terraform-provider-x",
	} {
		if got := ProviderName(&parser.Spec{Info: &parser.Info{Title: title}}, nil); got != want {
			t.Errorf("ProviderName(%q) = %q, want %q", title, got, want)
		}
	}
	if _, err := config.LoadBytes([]byte("provider: {name: terraform-provider-foo, version: 0.1.0}\n")); err == nil {
		t.Error("a provider.name with the repository prefix was accepted")
	}
}
