package claude

import (
	"encoding/json"
	"strings"

	"github.com/openvandra/vandra/internal/app"
)

// Only the primary API failure speaks for this request. Execution errors
// can quote previous failures, including their entire JSON bodies.
func oauthDenial(f frame) error {
	message := f.Result
	if message == "" {
		var failures []string
		if json.Unmarshal(f.Errors, &failures) != nil || len(failures) != 1 {
			return nil
		}
		message = failures[0]
	}
	message = strings.TrimPrefix(message, "Please run /login · ")
	body, ok := strings.CutPrefix(message, "API Error: 401 ")
	if !ok {
		return nil
	}
	body = strings.TrimSpace(body)
	if strings.HasPrefix(body, "{") {
		var response struct {
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(body), &response) != nil || response.Error.Type != "authentication_error" {
			return nil
		}
		body = response.Error.Message
	}
	reason, _, _ := strings.Cut(body, ".")
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "oauth token has been revoked", "oauth token revoked", "oauth token was revoked":
		return app.ErrOAuthRevoked
	case "oauth token has expired", "oauth token expired", "oauth token is expired":
		return app.ErrOAuthExpired
	}
	return nil
}
