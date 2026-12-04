package app

import (
	"context"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func terminalShell(context.Context) (string, error) {
	if name := os.Getenv("ComSpec"); filepath.IsAbs(name) {
		return name, nil
	}
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "cmd.exe"), nil
}
