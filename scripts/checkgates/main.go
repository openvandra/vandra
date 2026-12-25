// Command checkgates checks a committed source tree before signing or merging.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/openvandra/vandra/scripts/internal/gates"
)

func main() {
	commit := flag.String("commit", "HEAD", "tree to check")
	version := flag.String("version", "", "release version")
	generate := flag.Bool("generate", false, "read private acceptance evidence on stdin and emit the public record")
	inputs := flag.Bool("inputs", false, "print the digest for an enabled acceptance run")
	flag.Parse()
	if *generate {
		b, err := gates.Generate(*commit, os.Stdin)
		check(err)
		fmt.Println(string(b))
		return
	}
	if *inputs {
		src, on, err := gates.Inspect(*commit, "")
		check(err)
		if !on {
			check(fmt.Errorf("the Exit protection is disabled"))
		}
		fmt.Println(src.Digest)
		return
	}
	src, err := gates.Check(*commit, *version)
	check(err)
	check(json.NewEncoder(os.Stdout).Encode(src))
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
