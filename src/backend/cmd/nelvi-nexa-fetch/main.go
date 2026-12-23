// Command nelvi-nexa-fetch installs the Nexa compiler pinned in src/nexa-release.json.
//
//	nelvi-nexa-fetch -release /src/nexa-release.json -out /usr/local/bin
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"runtime"

	"nelvi/internal/nexarelease"
)

func main() {
	releaseFile := flag.String("release", "nexa-release.json", "release file")
	out := flag.String("out", "", "directory for nexac")
	arch := flag.String("arch", runtime.GOARCH, "amd64 or arm64")
	flag.Parse()
	if *out == "" {
		fmt.Fprintln(os.Stderr, "nelvi-nexa-fetch: -out is required")
		os.Exit(2)
	}
	release, err := nexarelease.Load(*releaseFile)
	if err == nil {
		var path string
		if path, err = release.Install(context.Background(), *arch, *out, ""); err == nil {
			fmt.Println(path)
			return
		}
	}
	fmt.Fprintln(os.Stderr, "nelvi-nexa-fetch:", err)
	os.Exit(1)
}
