package main

import (
	"context"
	"flag"
	"fmt"
	"log"
)
import (
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	provider "github.com/mycloud/terraform-provider-mycloud/internal/provider"
)

// main is the executable entry point for the generated Terraform provider.
var (
	version string = "dev"
	commit  string = "none"
	date    string = "unknown"
)

func main() {
	var debug bool
	flag.BoolVar(&debug, "debug", false, "Set to true to run the provider with support for debuggers like delve")
	var printVersion bool
	flag.BoolVar(&printVersion, "version", false, "Print version information and exit")
	flag.Parse()
	if printVersion {
		fmt.Printf("version=%s\ncommit=%s\ndate=%s\n", version, commit, date)
		return
	}
	address := "registry.terraform.io/mycloud/mycloud"
	opts := providerserver.ServeOpts{Address: address, Debug: debug}
	err := providerserver.Serve(context.Background(), provider.New(version), opts)
	if err != nil {
		log.Fatal(err)
	}
}
