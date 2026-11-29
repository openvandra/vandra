package agentprocess

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// batchArgv is how to run the batch file at path with args without
// cmd.exe, so that no argument or path becomes shell syntax: an npm shim
// runs as the script or program it starts, and npm's own npm.cmd and
// npx.cmd as npm's script beside them, each script by the node.exe
// beside the file or else by lookNode. Any other batch file is refused.
func batchArgv(path string, args []string, lookNode func() (string, error)) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(f, 64<<10))
	_ = f.Close()
	if err != nil {
		return nil, err
	}
	base := filepath.Dir(path)
	var script string
	if target, native, ok := npmTarget(string(b)); ok {
		if native {
			return append([]string{filepath.Join(base, filepath.FromSlash(target))}, args...), nil
		}
		script = filepath.Join(base, filepath.FromSlash(target))
	} else if cli, ok := npmCLI(path, string(b)); ok {
		script = cli
	} else {
		return nil, fmt.Errorf("agent: unsupported command shim %s; install an npm shim or use an executable", path)
	}
	node := filepath.Join(base, "node.exe")
	if _, err := os.Stat(node); err != nil {
		if node, err = lookNode(); err != nil {
			return nil, err
		}
	}
	return append([]string{node, script}, args...), nil
}

// npmCLI is the script npm's own batch file at path runs, as Node.js
// installs npm.cmd and npx.cmd beside node.exe with npm under
// node_modules; false if path is not one of them.
func npmCLI(path, content string) (string, bool) {
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(path)), ".cmd")
	if name != "npm" && name != "npx" || !strings.HasSuffix(strings.ToLower(path), ".cmd") {
		return "", false
	}
	if !strings.Contains(content, `node_modules\npm\bin\`+name+`-cli.js`) {
		return "", false
	}
	cli := filepath.Join(filepath.Dir(path), "node_modules", "npm", "bin", name+"-cli.js")
	if info, err := os.Stat(cli); err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return cli, true
}
