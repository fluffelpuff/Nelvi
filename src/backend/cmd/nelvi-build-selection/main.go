// Resolve the same source-owned contract for Docker and the source compiler.
package main

import (
	"fmt"
	"nelvi/internal/releasebuild"
	"os"
)

func run() error {
	if len(os.Args) != 3 {
		return fmt.Errorf("usage: nelvi-build-selection SOURCE_DIR DEV|MAIN")
	}
	selection, err := releasebuild.Read(os.Args[1])
	if err != nil {
		return err
	}
	tags, err := selection.Tags(os.Args[2])
	if err != nil {
		return err
	}
	fmt.Println(tags)
	return nil
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
