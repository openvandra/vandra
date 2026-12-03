package main

import (
	"errors"
	"github.com/Bowl42/vandra/internal/admission"
	"os"
)

func runAdmissionPlugin(args []string) error {
	if len(args) != 1 || args[0] != "password" {
		return errors.New("usage: vandra admission-plugin password")
	}
	return admission.ServePassword(os.Stdin, os.Stdout)
}
