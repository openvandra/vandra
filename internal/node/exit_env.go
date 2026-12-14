package node

import "strings"

// The Exit inherits native Claude OAuth and OS runtime settings, never
// the supervising Node's application configuration.
func hostedExitEnv(environ, selected []string) []string {
	out := make([]string, 0, 32)
	for _, entry := range environ {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch strings.ToUpper(key) {
		case "CLAUDE_CODE_OAUTH_TOKEN",
			"HOME", "PATH", "USER", "LOGNAME", "SHELL", "TMPDIR", "TMP", "TEMP",
			"LANG", "LANGUAGE", "LC_ALL", "LC_CTYPE", "LC_MESSAGES",
			"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
			"SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS",
			"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR",
			"USERPROFILE", "HOMEDRIVE", "HOMEPATH", "APPDATA", "LOCALAPPDATA",
			"SYSTEMROOT", "WINDIR", "COMSPEC", "PATHEXT":
			out = append(out, entry)
		}
	}
	// Only take homes from the Node's startup snapshot, including on restart.
	for _, entry := range selected {
		key, _, ok := strings.Cut(entry, "=")
		if ok {
			switch key {
			case "CLAUDE_CONFIG_DIR", "CODEX_HOME", "CLAUDE_CODE_OAUTH_TOKEN":
				out = append(out, entry)
			}
		}
	}
	return out
}
