package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"strings"

	"nelvi/internal/distribution"
)

func main() {
	log.SetFlags(0)
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "build":
		buildCommand(os.Args[2:])
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "Nelvi distribution builder")
	fmt.Fprintln(os.Stderr, "usage:")
	fmt.Fprintln(os.Stderr, "  nelvi-distribution build -source DISTRIBUTION_DIR -output OUTPUT_DIR")
	os.Exit(2)
}

func buildCommand(args []string) {
	fs := flag.NewFlagSet("build", flag.ExitOnError)
	source := fs.String("source", "", "distribution source directory containing distribution.json")
	output := fs.String("output", "", "finished runtime distribution directory")
	fs.Parse(args)
	if strings.TrimSpace(*source) == "" || strings.TrimSpace(*output) == "" || fs.NArg() != 0 {
		usage()
	}
	result, err := distribution.Build(*source, *output)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("built distribution %s version=%s artifacts=%d brandingAssets=%d output=%s\n", result.Manifest.ID, result.Manifest.Version, len(result.Artifacts), len(result.BrandingAssets), *output)
	for _, artifact := range result.Artifacts {
		fmt.Printf("  %s id=%s version=%s format=%s\n", artifact.Path, artifact.ID, artifact.Version, artifact.Format)
	}

	for _, asset := range result.BrandingAssets {
		fmt.Printf("  branding %s\n", asset)
	}
}
