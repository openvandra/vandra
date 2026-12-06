package claude

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// maxSettingsFile bounds reading the user's Claude Code settings.
const maxSettingsFile = 1 << 20

// networkKeys are the only keys taken from the env of the user's Claude
// Code settings, upper-cased: how this machine reaches the model. Every
// other key, a token among them, is neither read on nor passed.
var networkKeys = map[string]bool{
	"HTTPS_PROXY": true, "HTTP_PROXY": true, "ALL_PROXY": true, "NO_PROXY": true,
	"NODE_EXTRA_CA_CERTS": true, "SSL_CERT_FILE": true, "SSL_CERT_DIR": true,
}

// settingsNetworkEnv is env with the network settings the user gave
// Claude Code in their settings' env, for a Claude Code started with the
// user's settings off: without its proxy, a machine that reaches the
// model only through one never answers. A key env already sets, in any
// case, is env's; a missing or malformed file changes nothing. Managed
// settings Claude Code reads whatever the sources.
func settingsNetworkEnv(env []string) []string {
	set := map[string]bool{}
	vars := map[string]string{}
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		set[strings.ToUpper(k)] = true
		vars[k] = v
	}
	dir := vars["CLAUDE_CONFIG_DIR"]
	if dir == "" {
		home := vars["HOME"]
		if runtime.GOOS == "windows" {
			home = vars["USERPROFILE"]
		}
		if home == "" {
			return env
		}
		dir = filepath.Join(home, ".claude")
	}
	f, err := os.Open(filepath.Join(dir, "settings.json"))
	if err != nil {
		return env
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxSettingsFile+1))
	if err != nil || len(b) > maxSettingsFile {
		return env
	}
	var settings struct {
		Env map[string]json.RawMessage `json:"env"`
	}
	if json.Unmarshal(b, &settings) != nil {
		return env
	}
	keys := make([]string, 0, len(settings.Env))
	for k := range settings.Env {
		if networkKeys[strings.ToUpper(k)] && !set[strings.ToUpper(k)] {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	out := slices.Clip(env)
	for _, k := range keys {
		var v string
		if json.Unmarshal(settings.Env[k], &v) != nil || strings.ContainsRune(v, 0) {
			continue
		}
		out = append(out, k+"="+v)
	}
	return out
}
