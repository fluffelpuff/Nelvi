//go:build nelvi_native_lab

// Explicit developer command; never linked into the production host manager.
package main

import (
	"context"
	"fmt"
	"nelvi.host/internal/update"
	"os"
	"os/signal"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := update.RunNativeLab(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
