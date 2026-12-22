package main

import (
	_ "embed"
	"errors"
	"io"
)

//go:embed LICENSES.txt
var licenseText string

func runLicenses(args []string, out io.Writer) error {
	if len(args) != 0 {
		return errors.New("usage: vandra licenses")
	}
	_, err := io.WriteString(out, licenseText)
	return err
}
