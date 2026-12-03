package admission

import (
	"os"
	"strings"
)

func rawOIDCSecret(key string) bool {
	key = strings.ToUpper(key)
	return strings.HasPrefix(key, "VANDRA_OIDC_PROVIDERS_") && strings.HasSuffix(key, "_CLIENT_SECRET")
}

func pluginEnvironment(id string) []string {
	env := make([]string, 0)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if id != "oidc" && rawOIDCSecret(key) {
			continue
		}
		env = append(env, entry)
	}
	return env
}

// ClearOIDCSecrets prevents unrelated children inheriting raw provider secrets.
// The OIDC supervisor retains its private launch environment for restarts.
func ClearOIDCSecrets() {
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if rawOIDCSecret(key) {
			_ = os.Unsetenv(key)
		}
	}
}
