// Package relaunch keeps the Windows app and its scheduled Node on the
// same environment policy across updates.
package relaunch

// Environment includes the OS runtime and Node settings. A parent shell's
// session identifiers, credentials and injected endpoints stay behind.
func Environment(getenv func(string) string) []string {
	keys := []string{
		"SystemRoot", "WINDIR", "SystemDrive", "COMSPEC", "PATHEXT", "PATH", "TEMP", "TMP",
		"USERPROFILE", "USERNAME", "USERDOMAIN", "APPDATA", "LOCALAPPDATA", "PROGRAMDATA",
		"HOMEDRIVE", "HOMEPATH", "HOME", "ProgramFiles", "ProgramFiles(x86)", "ProgramW6432",
		"PROCESSOR_ARCHITECTURE", "NUMBER_OF_PROCESSORS", "COMPUTERNAME",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "SSL_CERT_FILE", "SSL_CERT_DIR",
		"CLAUDE_CONFIG_DIR", "CODEX_HOME",
		"VANDRA_DIR", "VANDRA_LISTEN", "VANDRA_LOGS", "VANDRA_AGENTS", "VANDRA_SCRATCH",
		"VANDRA_WEBVIEW", "VANDRA_UPDATE_MANIFEST", "VANDRA_PAIRING_TRUSTED_HOSTS",
	}
	env := make([]string, 0, len(keys))
	for _, k := range keys {
		if v := getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}
