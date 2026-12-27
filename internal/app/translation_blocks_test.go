package app

import (
	"context"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestTranslationOpaqueBlocks(t *testing.T) {
	var request, reply string
	calls := 0
	f := translating(t, func(_ context.Context, r *apppb.TextRequest) (string, error) {
		calls++
		if r.Text != request {
			t.Errorf("got %q, want %q", r.Text, request)
		}
		return reply, nil
	})
	settings := f.queueIndex(sid).Translation
	tr := strings.NewReplacer("Check", "检查", "Apply", "应用")
	for _, tc := range []struct{ name, source, masked string }{
		{"underscores", "- Check\n  ```py\n  _validate()\n  __all__ = ['a']\n  return foo_\n  ```", "- Check\n  ⟦0⟧"},
		{"quote", "> Check\n> ~~~py\n> __all__ = ['a']\n> return foo_\n> ~~~", "> Check\n> ⟦0⟧"},
		{"long fence", "Check\n\n```py\n" + strings.Repeat("_validate()\n", 30) + "```", "Check\n\n⟦0⟧"},
		{"steps", "1. Check\n   ```python\n   __all__ = ['a']\n   return foo_\n   ```\n2. Apply\n   ```diff\n   - old value\n   + new value\n   ```", "1. Check\n   ⟦0⟧\n2. Apply\n   ⟦1⟧"},
		{"indented", "Check\n\n    _validate()\n    return foo_\n\nApply", "Check\n\n    ⟦0⟧\n\nApply"},
		{"html", "Check\n\n<pre>\n- [x] Run tests\n</pre>\n\nApply", "Check\n\n⟦0⟧\n\nApply"},
		{"empty", "Check\n\n```\n```\n\nApply", "Check\n\n⟦0⟧\n\nApply"},
		{"quoted CRLF", "> Check\r\n> ```js\r\n> // Run tests\r\n> ```\r\n", "> Check\r\n> ⟦0⟧\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request, reply, calls = tc.masked, tr.Replace(tc.masked), 0
			got, err := f.app.translate(f.ctx, sid, settings, "in", tc.source, nil)
			if err != nil || got != tr.Replace(tc.source) || calls != 1 {
				t.Errorf("got %q (%v), %d calls", got, err, calls)
			}
		})
	}
}

func TestTranslationNoProse(t *testing.T) {
	f := translating(t, func(_ context.Context, r *apppb.TextRequest) (string, error) {
		t.Errorf("unexpected provider request %q", r.Text)
		return r.Text, nil
	})
	for _, s := range []string{"OK", "LGTM", "## API", "PR CI", "- [x] `run()`\n- [ ] `lint()`", "```md\n- [x] Run tests\n```", "> ```md\n> - [x] Run tests\n> ```", "    - [x] Run tests", "<pre>\n- [x] Run tests\n</pre>"} {
		got, err := f.app.translate(f.ctx, sid, f.queueIndex(sid).Translation, "in", s, nil)
		if err != nil || got != s {
			t.Errorf("%q became %q (%v)", s, got, err)
		}
	}
}

func TestTranslationTablePadding(t *testing.T) {
	source := "| Path | Status |\n| :--- | ---: |\n| /login | Ready |"
	reply := "|路径| 状态  |\n|:---|---:|\n|⟦0⟧|就绪|"
	calls := 0
	f := translating(t, func(_ context.Context, r *apppb.TextRequest) (string, error) { calls++; return reply, nil })
	got, err := f.app.translate(f.ctx, sid, f.queueIndex(sid).Translation, "in", source, nil)
	if err != nil || got != "| 路径 | 状态 |\n| :--- | ---: |\n| /login | 就绪 |" || calls != 1 {
		t.Errorf("got %q (%v), %d calls", got, err, calls)
	}
	_, _, restore := maskMarkdown(source)
	for _, v := range []string{strings.Replace(reply, "就绪", "", 1), strings.Replace(reply, "---:", "---", 1), strings.Replace(reply, "就绪", "就绪|完成", 1), strings.Replace(reply, "⟦0⟧|就绪", "路径|⟦0⟧", 1)} {
		if _, err := restore(v); err == nil {
			t.Errorf("accepted %q", v)
		}
	}
}
