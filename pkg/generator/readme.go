package generator

import (
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// Readme returns the generated README.md file for the provider. includeBuild
// says whether the build and release files that it describes are generated too.
func Readme(cfg BuildConfig, provider ir.ProviderIR, includeBuild bool) File {
	return safeFile("README.md", func() File {
		title := strings.TrimSpace(cfg.Metadata.DisplayName)
		// Starter configs fill in the repository name, which is not a title.
		if title == "" || title == "terraform-provider-"+cfg.providerName() {
			title = cfg.providerName()
		}
		author, email := strings.TrimSpace(cfg.Metadata.Author), strings.TrimSpace(cfg.Metadata.ContactEmail)
		maintainer := author
		switch {
		case author == "":
			maintainer = email
		case email != "":
			maintainer += " (" + email + ")"
		}
		localName := providerDocsTypeName(provider)
		if localName == "" {
			localName = cfg.providerName()
		}
		arguments, _, _, _ := renderDocsSections(provider.ConfigSchema.Attributes, nil, nil)
		return Template("README.md", readmeTemplate, map[string]any{
			"Title":            title,
			"Maintainer":       maintainer,
			"License":          strings.TrimSpace(cfg.Metadata.License),
			"LocalName":        localName,
			"Source":           cfg.namespace() + "/" + cfg.providerName(),
			"Summary":          escapeDescription(plainTextSummary(provider.Description)),
			"ExampleArgs":      providerExampleArguments(provider),
			"Arguments":        arguments,
			"IncludeBuild":     includeBuild,
			"SourceAddress":    cfg.sourceAddress(),
			"GoVersion":        cfg.goVersion(),
			"TerraformVersion": cfg.terraformVersion(),
			"Tick":             "`",
		})
	})
}

const readmeTemplate = `# {{.Title}} Terraform Provider

A Terraform provider that [eidos](https://github.com/signalbreak-labs/eidos) generated from an API description.
{{- if .Summary}}

{{.Summary}}
{{- end}}

## Requirements

- [Terraform](https://www.terraform.io/downloads.html) >= {{.TerraformVersion}}
- [Go](https://golang.org/doc/install) >= {{.GoVersion}}

## Using the provider

Its source address is {{.Tick}}{{.SourceAddress}}{{.Tick}}.

{{.Tick}}{{.Tick}}{{.Tick}}terraform
terraform {
  required_providers {
    {{.LocalName}} = {
      source = "{{.Source}}"
    }
  }
}

provider "{{.LocalName}}" {
{{.ExampleArgs}}}
{{.Tick}}{{.Tick}}{{.Tick}}
{{- if .Arguments}}

### Configuration

These arguments configure the API and the credentials for it:

{{.Arguments}}
{{- end}}

## Development

Build and install the provider locally:

{{.Tick}}{{.Tick}}{{.Tick}}shell
{{if .IncludeBuild}}make install{{else}}go install .{{end}}
{{.Tick}}{{.Tick}}{{.Tick}}

To test the provider without publishing it, add a {{.Tick}}dev_overrides{{.Tick}} block to {{.Tick}}~/.terraformrc{{.Tick}}:

{{.Tick}}{{.Tick}}{{.Tick}}hcl
provider_installation {
  dev_overrides {
    "{{.SourceAddress}}" = "<path to go bin directory>"
  }
  direct {}
}
{{.Tick}}{{.Tick}}{{.Tick}}
{{- if .IncludeBuild}}

## Registry

This provider is prepared for publication to the Terraform Registry. The source
address {{.Tick}}{{.SourceAddress}}{{.Tick}} can be used once the provider is
published by the operator. The generated release workflow and
{{.Tick}}.goreleaser.yml{{.Tick}} produce Terraform Registry-compatible artifacts,
but the repository itself does **not** automatically submit or list the provider
on registry.terraform.io. Registry publishing is left to the operator.
{{- end}}
{{- if .Maintainer}}

## Maintainer

{{.Maintainer}}
{{- end}}
{{- if .License}}

## License

{{.License}}
{{- end}}
`

// RegistryManifest returns the generated terraform-registry-manifest.json
// file for the provider.
func RegistryManifest(cfg BuildConfig) File {
	return Template("terraform-registry-manifest.json", registryManifestTemplate, map[string]any{
		"ProtocolVersions": cfg.protocolVersions(),
	})
}

const registryManifestTemplate = `{
  "version": 1,
  "metadata": {
    "protocol_versions": [{{range $i, $v := .ProtocolVersions}}{{if $i}}, {{end}}"{{$v}}"{{end}}]
  }
}
`

// ProviderGitignore returns the generated .gitignore file for the provider.
// It marks the provider files that eidos regenerates from the spec so that a
// repository using the regenerate-and-release workflow keeps only the
// source-of-truth files (generator.yaml, .github/workflows, .goreleaser.yml,
// terraform-registry-manifest.json, GNUmakefile) on the default branch; the
// regenerated provider code is force-added to the release tag commits instead
// (see .github/workflows/regenerate-and-release.yml).
func ProviderGitignore() File {
	return staticFile(".gitignore", providerGitignoreContent)
}

const providerGitignoreContent = `# macOS
.DS_Store

# eidos-generated provider files (regenerated in CI from generator.yaml)
.eidos-generated.json
README.md
docs/
examples/
go.mod
go.sum
internal/
main.go
`
