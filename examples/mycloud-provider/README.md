# mycloud Terraform Provider

A Terraform provider that [eidos](https://github.com/signalbreak-labs/eidos) generated from an API description.

Trimmed MyCloud API reference spec for golden file regression tests. The compute schemas keep path parameters (name, workspace) at the top level as a stable baseline; focused transformer and...

## Requirements

- [Terraform](https://www.terraform.io/downloads.html) >= 1.14
- [Go](https://golang.org/doc/install) >= 1.26.0

## Using the provider

Its source address is `registry.terraform.io/mycloud/mycloud`.

```terraform
terraform {
  required_providers {
    mycloud = {
      source = "mycloud/mycloud"
    }
  }
}

provider "mycloud" {
  bearer_token = "example"
}
```

### Configuration

These arguments configure the API and the credentials for it:

* `endpoint` (String, optional) - Overrides the default API base URL derived from the OpenAPI servers. Useful for directing the provider at a test or mock server.
* `bearer_token` (String, optional, sensitive) - Bearer token used for HTTP bearer authentication.


## Development

Build and install the provider locally:

```shell
make install
```

To test the provider without publishing it, add a `dev_overrides` block to `~/.terraformrc`:

```hcl
provider_installation {
  dev_overrides {
    "registry.terraform.io/mycloud/mycloud" = "<path to go bin directory>"
  }
  direct {}
}
```

## Registry

This provider is prepared for publication to the Terraform Registry. The source
address `registry.terraform.io/mycloud/mycloud` can be used once the provider is
published by the operator. The generated release workflow and
`.goreleaser.yml` produce Terraform Registry-compatible artifacts,
but the repository itself does **not** automatically submit or list the provider
on registry.terraform.io. Registry publishing is left to the operator.
