package agentprocess

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestNpmsOwnBatchFileRunsItsScriptWithoutAShell(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "node js & co")
	cli := filepath.Join(dir, "node_modules", "npm", "bin", "npm-cli.js")
	if err := os.MkdirAll(filepath.Dir(cli), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{cli, filepath.Join(dir, "node.exe")} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	npm := filepath.Join(dir, "npm.cmd")
	if err := os.WriteFile(npm, []byte("@ECHO OFF\r\nSET \"NPM_CLI_JS=%~dp0\\node_modules\\npm\\bin\\npm-cli.js\"\r\n\"%NODE_EXE%\" \"%NPM_CLI_JS%\" %*\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	noNode := func() (string, error) { return "", errors.New("no node") }
	args := []string{"install", "--global", "agent@1 & calc", "%PATH%"}
	got, err := batchArgv(npm, args, noNode)
	if err != nil {
		t.Fatal(err)
	}
	if want := append([]string{filepath.Join(dir, "node.exe"), cli}, args...); !slices.Equal(got, want) {
		t.Fatalf("argv %q, want %q", got, want)
	}
	// Another batch file of the same name runs nothing.
	other := filepath.Join(t.TempDir(), "npm.cmd")
	if err := os.WriteFile(other, []byte("@ECHO OFF\r\ncmd /c %*\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := batchArgv(other, args, noNode); err == nil {
		t.Fatalf("ran an arbitrary batch file as %q", got)
	}
}
