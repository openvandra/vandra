// Command openapigen writes the OpenAPI document of the Node's HTTP API,
// made from the catalogue, to the file its one argument names.
package main

import (
	"fmt"
	"os"

	"github.com/openvandra/vandra/internal/app/internal/api"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: openapigen <file>")
		os.Exit(2)
	}
	doc, err := api.OpenAPI()
	if err == nil {
		err = os.WriteFile(os.Args[1], doc, 0o644)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
