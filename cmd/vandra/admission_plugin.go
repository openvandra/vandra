package main

import (
	"errors"
	"github.com/openvandra/vandra/internal/admission"
	"github.com/openvandra/vandra/internal/admission/oidc"
	"os"
)

func runAdmissionPlugin(args []string) error {
	if len(args) == 1 {
		switch args[0] {
		case "password":
			return admission.ServePassword(os.Stdin, os.Stdout)
		case "oidc":
			return oidc.Serve(os.Stdin, os.Stdout)
		}
	}
	return errors.New("usage: vandra admission-plugin password|oidc")
}
