package app

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestTranslationMarkdownPreservesStructure(t *testing.T) {
	tr := strings.NewReplacer("Review", "检查", "Read", "阅读", "guide", "指南", "Stage", "阶段", "Result", "结果", "Ready", "就绪", "Nested", "嵌套")
	f := translating(t, func(_ context.Context, r *apppb.TextRequest) (string, error) {
		if strings.Contains(r.Text, "`") || strings.Contains(r.Text, "opaque") || strings.Contains(r.Text, "example.org") {
			t.Error("code or link destination reached provider")
		}
		return tr.Replace(r.Text), nil
	})
	for _, source := range []string{
		"# Review", "> **Read** [guide](https://example.org/guide)", "1. Read `opaque()`\n   - **Nested**", "| Stage | Result |\n| :--- | ---: |\n| Review | **Ready** |",
		"Read\n\n```go\nopaque()\n\n```\n\nReady", "    opaque()\n    opaque()", "Read\n\n> ~~~\n> opaque\n> ~~~",
	} {
		want := strings.ReplaceAll(tr.Replace(source), "example.org/指南", "example.org/guide")
		got, err := f.app.translate(f.ctx, sid, f.queueIndex(sid).Translation, "in", source, nil)
		if err != nil || got != want {
			t.Errorf("got %q (%v), want %q", got, err, want)
		}
	}
}

func TestTranslationMarkdownRejectsChangedStructure(t *testing.T) {
	for _, bad := range []string{"new | column", "**new**", "[new][id]", "![extra]", "www.example.org", "<img src=x>", "new\n- item", ""} {
		f := translating(t, func(_ context.Context, r *apppb.TextRequest) (string, error) {
			return strings.ReplaceAll(r.Text, "Ready", bad), nil
		})
		for _, source := range []string{"| Check | Status |\n| --- | --- |\n| Review | Ready |", "- Ready\n- More"} {
			if _, err := f.app.translate(f.ctx, sid, f.queueIndex(sid).Translation, "in", source, nil); err == nil {
				t.Errorf("accepted replacement %q", bad)
			}
		}
	}
}

func TestTranslationMarkdownStableStreamBoundaries(t *testing.T) {
	heading := "# Review\n"
	list := "- First\n\n- Second\n\n"
	table := "| Title |\n| --- |\n| Content |\n\n"
	code := "```txt\na\n\nb\n```\n\n"
	if ends := paragraphEnds(heading+list+"- Writing", false); !slices.Equal(ends, []int{len(heading)}) {
		t.Fatalf("split an open list: %v", ends)
	}
	prefix := heading + list + table + code
	want := []int{len(heading), len(heading + list), len(heading + list + table), len(prefix)}
	if ends := paragraphEnds(prefix+"More", false); !slices.Equal(ends, want) {
		t.Fatalf("unstable blocks: %v", ends)
	}
}

func TestTranslationMarkdownStreamFailureKeepsOriginal(t *testing.T) {
	var calls atomic.Int32
	f := translating(t, func(_ context.Context, r *apppb.TextRequest) (string, error) {
		calls.Add(1)
		return strings.NewReplacer("Overview", "概览", "Ready", "more | cells", "Final", "结束").Replace(r.Text), nil
	})
	r := newReplies(f.app, f.ctx, sid, turnID(1), f.queueIndex(sid).Translation)
	emit := func(text string, final bool) {
		r.offer(&apppb.Item{Id: "reply", Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: text}}}, final)
	}
	first := "Overview\n\n"
	table := "| State |\n| --- |\n| Ready |\n\n"
	code := "```sh\nls\n\npwd\n```\n\n"
	emit(first+"| Sta", false)
	awaitTranslation(t, f, func(q *translationView) bool { return len(q.Translations) == 1 })
	emit(first+table+code+"Fin", false)
	emit(first+table+code+"Final", true)
	q := awaitTranslation(t, f, func(q *translationView) bool { return q.Translations[0].Source == first+table+code+"Final" })
	got := q.Translations[0]
	if !got.Failed || got.Text != "概览\n\n"+table+code+"结束" || calls.Load() != 4 {
		t.Fatalf("lost fallback or repeated paragraph: %q, calls %d", got.Text, calls.Load())
	}
}

func TestTranslationMarkdownHeadingDoesNotRepeatAcrossBlankLines(t *testing.T) {
	var calls atomic.Int32
	f := translating(t, func(_ context.Context, r *apppb.TextRequest) (string, error) {
		calls.Add(1)
		return strings.NewReplacer("Heading", "标题", "Body", "正文").Replace(r.Text), nil
	})
	r := newReplies(f.app, f.ctx, sid, turnID(1), f.queueIndex(sid).Translation)
	for i, v := range []string{"# Heading\n", "# Heading\n\n", "# Heading\n\nBody"} {
		r.process(replyText{item: "x", text: v, final: i == 2})
	}
	if got := f.translationView().Translations[0]; calls.Load() != 2 || got.Text != "# 标题\n\n正文" {
		t.Fatal("unstable heading", got, calls.Load())
	}
}

func TestTranslationMarkdownUnpositionedBlocksKeepPrefix(t *testing.T) {
	for _, sep := range []string{"---\n\n", "```\n```\n\n", "[id]: https://example.org\n\n"} {
		var calls atomic.Int32
		f := translating(t, func(_ context.Context, r *apppb.TextRequest) (string, error) {
			if strings.Contains(r.Text, "Intro") {
				calls.Add(1)
			}
			return strings.NewReplacer("Intro", "导言", "Next", "下文").Replace(r.Text), nil
		})
		r := newReplies(f.app, f.ctx, sid, turnID(1), f.queueIndex(sid).Translation)
		r.process(replyText{item: "x", text: "Intro\n\n"})
		r.process(replyText{item: "x", text: "Intro\n\n" + sep + "Next", final: true})
		if got := f.translationView().Translations[0]; calls.Load() != 1 || got.Text != "导言\n\n"+sep+"下文" {
			t.Errorf("repeated prefix at %q: %q, calls %d", sep, got.Text, calls.Load())
		}
	}
}

func TestTranslationMarkdownReferencesKeepDestinations(t *testing.T) {
	f := translating(t, func(_ context.Context, r *apppb.TextRequest) (string, error) {
		return strings.NewReplacer("See", "参见", "manual", "手册", "docs", "文档").Replace(r.Text), nil
	})
	for _, link := range []string{"[manual][docs]", "[docs][]", "[docs]", "![manual][docs]"} {
		original := "See " + link + "\n\n[docs]: https://example.org/path\n"
		r := newReplies(f.app, f.ctx, sid, turnID(1), f.queueIndex(sid).Translation)
		r.process(replyText{item: "x", text: "See " + link + "\n\n"})
		r.process(replyText{item: "x", text: original, final: true})
		if got := f.translationView().Translations[0]; !strings.HasPrefix(got.Text, "参见 ") || !strings.Contains(got.Text, "[docs]") || !strings.HasSuffix(got.Text, "\n\n[docs]: https://example.org/path\n") {
			t.Errorf("reference changed: %q", got.Text)
		}
	}
}
