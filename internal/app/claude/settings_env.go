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

// settingsKeys are the only keys taken from the env of the user's Claude
// Code settings, upper-cased: how this machine reaches the model and signs
// in to it, as an Exit takes them from its environment
// (https://code.claude.com/docs/en/env-vars). Every other key is neither
// read on nor passed.
var settingsKeys = map[string]bool{
	"HTTPS_PROXY": true, "HTTP_PROXY": true, "ALL_PROXY": true, "NO_PROXY": true,
	"NODE_EXTRA_CA_CERTS": true, "SSL_CERT_FILE": true, "SSL_CERT_DIR": true,
	"CLAUDE_CODE_OAUTH_TOKEN": true, "ANTHROPIC_API_KEY": true, "ANTHROPIC_AUTH_TOKEN": true, "ANTHROPIC_BASE_URL": true,
	"ANTHROPIC_MODEL": true, "ANTHROPIC_DEFAULT_OPUS_MODEL": true, "ANTHROPIC_DEFAULT_SONNET_MODEL": true, "ANTHROPIC_DEFAULT_HAIKU_MODEL": true,
	"CLAUDE_CODE_USE_BEDROCK": true, "AWS_ACCESS_KEY_ID": true, "AWS_SECRET_ACCESS_KEY": true, "AWS_SESSION_TOKEN": true,
	"AWS_PROFILE": true, "AWS_REGION": true, "AWS_DEFAULT_REGION": true, "AWS_BEARER_TOKEN_BEDROCK": true,
	"AWS_CONFIG_FILE": true, "AWS_SHARED_CREDENTIALS_FILE": true, "AWS_WEB_IDENTITY_TOKEN_FILE": true, "AWS_ROLE_ARN": true, "AWS_ROLE_SESSION_NAME": true,
	"CLAUDE_CODE_USE_VERTEX": true, "CLOUD_ML_REGION": true, "ANTHROPIC_VERTEX_PROJECT_ID": true, "ANTHROPIC_VERTEX_BASE_URL": true,
	"GOOGLE_APPLICATION_CREDENTIALS": true, "GOOGLE_CLOUD_PROJECT": true, "GCLOUD_PROJECT": true, "CLOUDSDK_CONFIG": true,
	"CLAUDE_CODE_USE_FOUNDRY": true, "ANTHROPIC_FOUNDRY_API_KEY": true, "ANTHROPIC_FOUNDRY_AUTH_TOKEN": true,
	"ANTHROPIC_FOUNDRY_RESOURCE": true, "ANTHROPIC_FOUNDRY_BASE_URL": true, "AZURE_CLIENT_ID": true, "AZURE_CLIENT_SECRET": true, "AZURE_TENANT_ID": true,
}

type userSettings struct {
	Env               map[string]json.RawMessage `json:"env"`
	AutoCompactWindow json.RawMessage            `json:"autoCompactWindow"`
	APIKeyHelper      json.RawMessage            `json:"apiKeyHelper"`
}

func readUserSettings(env []string) userSettings {
	vars := map[string]string{}
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		vars[k] = v
	}
	dir := vars["CLAUDE_CONFIG_DIR"]
	if dir == "" {
		home := vars["HOME"]
		if runtime.GOOS == "windows" {
			home = vars["USERPROFILE"]
		}
		if home == "" {
			return userSettings{}
		}
		dir = filepath.Join(home, ".claude")
	}
	return readSettings(filepath.Join(dir, "settings.json"))
}

func readSettings(path string) userSettings {
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Size() > maxSettingsFile {
		return userSettings{}
	}
	f, err := os.Open(path)
	if err != nil {
		return userSettings{}
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxSettingsFile+1))
	if err != nil || len(b) > maxSettingsFile {
		return userSettings{}
	}
	var settings userSettings
	if json.Unmarshal(b, &settings) != nil {
		return userSettings{}
	}
	return settings
}

// settingsEnv is env with how the user had Claude Code reach the model
// and sign in, given in their settings' env, for a Claude Code started
// with the user's settings off: without its proxy or its token, a machine
// set up that way never answers, or answers signed out. The values go
// only to that Claude Code, as its own settings would give them. A key env already sets, in any
// case, is env's; a missing or malformed file changes nothing. Managed
// settings Claude Code reads whatever the sources.
func settingsEnv(env []string) []string {
	set := map[string]bool{}
	settings := readUserSettings(env)
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		set[strings.ToUpper(k)] = true
	}
	keys := make([]string, 0, len(settings.Env))
	for k := range settings.Env {
		if settingsKeys[strings.ToUpper(k)] && !set[strings.ToUpper(k)] {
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
