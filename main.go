// Command relix builds, signs and releases mobile apps to the App Store
// and Google Play. See README.md, or run `relix --help`.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"ella.to/relix/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := cli.Command().Run(ctx, os.Args); err != nil {
		fmt.Fprintln(os.Stderr, "relix:", err)
		os.Exit(1)
	}
}
