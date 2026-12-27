package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestTranslationEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Messages []struct{ Content string }
			Tools    []any
			Model    string
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Model != "small" || len(payload.Tools) > 0 || len(payload.Messages) != 2 || !strings.Contains(payload.Messages[0].Content, "Restore the missing number.") || payload.Messages[1].Content != "你好" || r.URL.Path != "/v1/chat/completions" {
			t.Error("unexpected request")
		}
		_, _ = fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"content":"Hello"}}]}`)
	}))
	defer server.Close()
	req := &apppb.TextRequest{Model: "small", Text: "你好", BaseUrl: server.URL + "/v1", Source: "zh", Target: "en", Feedback: "Restore the missing number."}
	if v, err := translateText(context.Background(), req); v != "Hello" || err != nil {
		t.Fatal(v, err)
	}
}

func TestTranslationCLI(t *testing.T) {
	if _, _, err := translationArgs([]string{"--model", "small", "on", "s"}); err == nil {
		t.Fatal("implicit destination")
	}
	_, m, err := translationArgs([]string{"--provider", "p", "--model", "small", "--mine", "zh", "on", "s"})
	if err != nil || m.Settings.Ai != "en" || m.SessionId != "s" {
		t.Fatal(m, err)
	}
}

func TestTranslationEndpointRejectsIncompleteOrActiveOutput(t *testing.T) {
	for _, body := range []string{
		`{"choices":[{"finish_reason":"length","message":{"content":"Partial"}}]}`,
		`{"choices":[{"finish_reason":"stop","message":{"content":"Text","tool_calls":[{}]}}]}`,
		`{"choices":[{"finish_reason":"stop","message":{}}]}`,
		"bad response",
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, body) }))
		_, err := translateText(t.Context(), &apppb.TextRequest{BaseUrl: server.URL, Text: "Hello"})
		server.Close()
		if err == nil {
			t.Fatal("unsafe reply accepted")
		}
	}
}

func TestTranslationPromptByContent(t *testing.T) {
	prompts := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload.Messages) != 2 {
			t.Error("bad request")
			http.Error(w, "bad request", 400)
			return
		}
		prompts <- payload.Messages[0].Content
		_, _ = fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"content":"OK"}}]}`)
	}))
	defer server.Close()
	request := func(input string) string {
		var req apppb.TextRequest
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(input), &req); err != nil {
			t.Fatal(err)
		}
		req.BaseUrl, req.Source, req.Target = server.URL, "zh", "en"
		if _, err := translateText(t.Context(), &req); err != nil {
			t.Fatal(err)
		}
		return <-prompts
	}
	plain := request(`{"text":"这个 PR 先别合"}`)
	if strings.ContainsAny(plain, "⟦⟧") || strings.Contains(strings.ToLower(plain), "marker") || strings.Contains(strings.ToLower(plain), "placeholder") {
		t.Errorf("plain prompt mentions placeholders: %q", plain)
	}
	retry := request(`{"text":"重试 2 次","feedback":"Keep the original number."}`)
	if !strings.Contains(retry, "Keep the original number.") || !strings.Contains(retry, "Do not add ⟦ ⟧") || strings.Contains(strings.ToLower(retry), "placeholder") {
		t.Errorf("wrong plain retry: %q", retry)
	}
	typed := request(`{"text":"⟦0⟧ 页面白屏了，检查 ⟦1⟧ ⟦2⟧ ⟦3⟧","markerTypes":["path","URL","code","identifier"]}`)
	for _, want := range []string{"⟦0⟧ path", "⟦1⟧ URL", "⟦2⟧ code", "⟦3⟧ identifier", "once"} {
		if !strings.Contains(typed, want) {
			t.Errorf("missing %q in %q", want, typed)
		}
	}
}

func TestTranslationMarkdownPrompt(t *testing.T) {
	text := "## Build\n\n- Pull\n- Run ⟦0⟧"
	for _, reasoning := range []bool{true, false} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var payload map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
				return
			}
			for k := range payload {
				if k != "messages" && k != "model" && k != "max_tokens" {
					t.Errorf("unexpected provider option %q", k)
				}
			}
			var messages []struct{ Content string }
			if err := json.Unmarshal(payload["messages"], &messages); err != nil || len(messages) != 2 || messages[1].Content != text {
				t.Error("Markdown input changed")
				return
			}
			prompt := strings.ToLower(messages[0].Content)
			for _, term := range []string{"line break", "heading", "list", "table"} {
				if !strings.Contains(prompt, term) {
					t.Errorf("missing layout instruction for %s", term)
				}
			}
			extra := ""
			if reasoning {
				extra = `"reasoning_content":"private analysis",`
			}
			_, _ = fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{%s"content":"## 构建\n\n- 拉取\n- 运行 ⟦0⟧"}}]}`, extra)
		}))
		got, err := translateText(t.Context(), &apppb.TextRequest{BaseUrl: server.URL, Source: "en", Target: "zh", Text: text, Direction: "in", MarkerTypes: []string{"code"}})
		server.Close()
		if err != nil || got != "## 构建\n\n- 拉取\n- 运行 ⟦0⟧" {
			t.Errorf("reasoning=%v: %q, %v", reasoning, got, err)
		}
	}
}
