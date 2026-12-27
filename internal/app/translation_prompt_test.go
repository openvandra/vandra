package app

import (
	"context"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
)

func protectText(s string, files []*apppb.Attachment) (string, func(string) (string, error)) {
	parts, _ := verbatimSpans(s, files)
	masked, _, restore := protectSpans(s, files, literalSpans(s, "zh", parts), false, nil)
	return masked, restore
}

func maskMarkdown(s string) (string, []string, func(string) (string, error)) {
	return markdownParts(s, "en").mask(s, new(string))
}

func protectMarkdown(s string) (string, func(string) (string, error)) {
	masked, _, restore := maskMarkdown(s)
	return masked, restore
}

func TestTranslationPromptLiterals(t *testing.T) {
	for _, input := range []string{"这个 PR 先别合，CI 挂了。", "这个 API 的 QPS 超过 HTTP 和 HTTPS 了吗？", "Check CI and API first."} {
		if masked, _ := protectText(input, nil); masked != input {
			t.Errorf("masked ordinary acronyms: %q", masked)
		}
	}
	for _, value := range []string{"HTTP2", "Q_P_S", "getURL", "ABCDEF", "PR.md", "/CI", "`API`"} {
		if masked, _ := protectText("检查 "+value, nil); masked != "检查 ⟦0⟧" {
			t.Errorf("lost identifier: %q", masked)
		}
	}
	startsProcesses(t)
	f := translating(t, func(ctx context.Context, r *apppb.TextRequest) (string, error) {
		if r.Text != "请在 ⟦0⟧ 查看 ⟦1⟧ 的 ⟦2⟧ 和 ⟦3⟧" {
			t.Errorf("unexpected mask %q", r.Text)
		}
		data, err := protojson.Marshal(r)
		if err != nil || !strings.Contains(strings.ReplaceAll(string(data), " ", ""), `"markerTypes":["path","URL","code","identifier"]`) {
			t.Error("missing ordered literal types on the plugin wire")
		}
		return "Check ⟦2⟧ and ⟦3⟧ for ⟦1⟧ on ⟦0⟧.", nil
	})
	got, err := f.app.translate(f.ctx, sid, f.queueIndex(sid).Translation, "out", "请在 /login 查看 https://example.org 的 `test` 和 user_id", nil)
	if err != nil || got != "Check `test` and user_id for https://example.org on /login." {
		t.Fatal(got, err)
	}
}

func TestTranslationExtraBrackets(t *testing.T) {
	startsProcesses(t)
	var answer, feedback string
	calls := 0
	f := translating(t, func(ctx context.Context, r *apppb.TextRequest) (string, error) {
		calls++
		feedback = r.Feedback
		return answer, nil
	})
	s := f.queueIndex(sid).Translation
	for _, tc := range [][3]string{
		{"回滚到上一个版本……", "⟦Roll back to the previous version…⟧", "Roll back to the previous version…"},
		{"先回滚再重试", "⟦Roll back⟧ and ⟦try again⟧.", "Roll back and try again."},
		{"/login 页面白屏了", "⟦The ⟦0⟧ page is blank.⟧", "The /login page is blank."},
		{"重试 2 次", "⟦Retry twice.⟧", "Retry twice."},
		{"保留 ⟦文本⟧", "Keep ⟦0⟧text⟦1⟧", "Keep ⟦text⟧"},
	} {
		calls, answer = 0, tc[1]
		got, err := f.app.translate(f.ctx, sid, s, "out", tc[0], nil)
		if err != nil || got != tc[2] || calls != 1 {
			t.Errorf("%q: got %q, %v after %d calls", tc[0], got, err, calls)
		}
	}
	for _, tc := range [][3]string{
		{"回滚", "⟦0⟧ Roll back.", "⟦ ⟧"},
		{"回滚", "⟦ 9 ⟧ Roll back.", "⟦ ⟧"},
		{"回滚", "⟦Roll back.", "⟦ ⟧"},
		{"回滚", "⟦回滚⟧", "source-language"},
		{"回滚 2 次", "⟦Roll back 3 times.⟧", "number"},
		{"回滚", "⟦<vandra-message text⟧", "<vandra-message"},
		{"回滚到 /login", "⟦Go back.⟧", "placeholder"},
		{"回滚到 /login", "⟦Go to ⟦0⟧ and ⟦0⟧.⟧", "placeholder"},
		{"保留 ⟦文本⟧", "⟦Keep ⟦0⟧text⟦1⟧⟧", "placeholder"},
	} {
		calls, answer = 0, tc[1]
		got, err := f.app.translate(f.ctx, sid, s, "out", tc[0], nil)
		if err == nil || got != "" || calls != 2 || !strings.Contains(feedback, tc[2]) || tc[2] != "placeholder" && strings.Contains(feedback, "placeholder") {
			t.Errorf("%q: got %q %v, calls=%d hint=%q", answer, got, err, calls, feedback)
		}
	}
}
