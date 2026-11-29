package agentfind

import (
	"os"
	"strings"
)

// withPath is the Node's environment with dirs first on its search path.
func withPath(dirs ...string) []string {
	env := os.Environ()
	path := strings.Join(append(dirs, os.Getenv("PATH")), string(os.PathListSeparator))
	for i, kv := range env {
		if k, _, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "PATH") {
			env[i] = k + "=" + path
			return env
		}
	}
	return append(env, "PATH="+path)
}

func neutralDir() string { return os.TempDir() }
