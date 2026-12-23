package main

import (
	"fmt"
	"nelvi/ndk/internal/cli"
	"os"
)

func main() {
	if err := cli.Run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "ndk:", err)
		os.Exit(1)
	}
}
