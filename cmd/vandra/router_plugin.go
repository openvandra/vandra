package main

import (
	"errors"
	"github.com/Bowl42/vandra/internal/router"
	"os"
)

func runRouterPlugin(args []string) error {
	if len(args) == 1 && args[0] == "sticky" {
		return router.ServeSticky(os.Stdin, os.Stdout)
	}
	return errors.New("usage: vandra router-plugin sticky")
}
