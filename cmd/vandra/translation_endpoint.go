package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/openvandra/vandra/internal/apppb"
)

var translationClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type chatRequest struct {
	Model     string        `json:"model"`
	Messages  []chatMessage `json:"messages"`
	MaxTokens int           `json:"max_tokens"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func translateText(ctx context.Context, in *apppb.TextRequest) (string, error) {
	data, err := json.Marshal(chatRequest{
		Model:     in.Model,
		Messages:  []chatMessage{{Role: "system", Content: translationPrompt(in)}, {Role: "user", Content: in.Text}},
		MaxTokens: 4096,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(in.BaseUrl, "/")+"/chat/completions", bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if in.SecretFile != "" {
		key, err := os.ReadFile(in.SecretFile)
		if err != nil {
			return "", err
		}
		defer clear(key)
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(key)))
	}
	res, err := translationClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	var out struct {
		Choices []struct {
			Finish  string `json:"finish_reason"`
			Message struct {
				Content *string
				Calls   []json.RawMessage `json:"tool_calls"`
			}
		}
	}
	bad := errors.New("translation unavailable")
	if res.StatusCode != http.StatusOK {
		return "", bad
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil || json.Unmarshal(b, &out) != nil || len(out.Choices) != 1 {
		return "", bad
	}
	v := out.Choices[0]
	if v.Finish != "stop" || len(v.Message.Calls) != 0 || v.Message.Content == nil {
		return "", bad
	}
	// A completed but blank translation is a validation failure. Let the
	// caller request a correction within the same deadline.
	return *v.Message.Content, nil
}
