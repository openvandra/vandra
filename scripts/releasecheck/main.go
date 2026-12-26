// Command releasecheck verifies a build without accessing the signing key.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/openvandra/vandra/scripts/internal/release"
)

func main() {
	version := flag.String("version", "", "release version")
	repo := flag.String("repo", "", "release repository")
	prepare := flag.Bool("prepare", false, "check binary provenance before signing")
	receipt := flag.String("receipt", "", "write the checked source and checksums for the handshake gate")
	dir := flag.String("dir", "", "release asset directory")
	flag.Parse()
	stage := "publish"
	if *prepare {
		stage = "prepare"
	}
	if *dir == "" {
		*dir = filepath.Join("bin", "release", "v"+*version)
	}
	names, statement, err := release.Check(*dir, *version, *repo, stage)
	if err == nil && *receipt != "" {
		err = os.WriteFile(*receipt, statement, 0600)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if !*prepare {
		for _, name := range names {
			fmt.Println(filepath.Join(*dir, name))
		}
	}
}
