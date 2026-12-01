// Command hologramctl manages Hologram SIMs from the command line, and serves
// the same API surface to MCP clients.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/maxdubrinsky/hologramctl/internal/cli"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := cli.Execute(ctx, version); err != nil {
		cli.Fail(err)
	}
}
