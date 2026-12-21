// Command pulumi-resource-seaweedfs is the seaweedfs Pulumi provider plugin.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/moutansos/pulumi-seaweedfs/provider/internal/provider"
)

// Version is set at build time with -ldflags "-X main.Version=<semver>".
var Version = "0.0.1-alpha.0"

func main() {
	prov, err := provider.New()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	if err := prov.Run(context.Background(), provider.Name, Version); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}
