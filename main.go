package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/devttyx/terraform-provider-akash/internal/provider"
)

// version is set by goreleaser at build time (Task 13).
var version = "dev"

func main() {
	var debug bool
	flag.BoolVar(&debug, "debug", false, "run the provider with support for debuggers")
	flag.Parse()

	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/devttyx/akash",
		Debug:   debug,
	})
	if err != nil {
		log.Fatal(err)
	}
}
