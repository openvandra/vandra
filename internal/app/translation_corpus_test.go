package app

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// The table contains full natural translations, not substitutions in the
// source sentence. The fake endpoint can copy only the markers it received.
// An overlong mask therefore cannot silently pass a fluent translation.
func corpusAnswer(source, want, direction string) string {
	if direction == "bad" {
		return want
	}
	var spans []textSpan
	if direction == "in" {
		spans = markdownParts(source, "en").fixed
	} else {
		parts, _ := verbatimSpans(source, nil)
		spans = literalSpans(source, "zh", parts)
	}
	for i, span := range spans {
		literal := source[span.start:span.end]
		want = strings.Replace(want, literal, fmt.Sprintf("⟦%d⟧", i), 1)
	}
	return want
}

func TestTranslationCorpus(t *testing.T) {
	startsProcesses(t)
	data, err := os.ReadFile("testdata/translation_corpus.tsv")
	if err != nil {
		t.Fatal(err)
	}
	var reply string
	calls := 0
	f := translating(t, func(ctx context.Context, req *apppb.TextRequest) (string, error) {
		calls++
		return reply, nil
	})
	s := f.queueIndex(sid).Translation
	rows, attempts, failures := map[string]int{}, map[string]int{}, map[string]int{}
	unescape := strings.NewReplacer(`\n`, "\n", `\u200d`, "\u200d")
	for i, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		fields := strings.Split(unescape.Replace(line), "\t")
		if len(fields) < 3 || len(fields) > 4 {
			t.Fatalf("invalid row %d", i+1)
		}
		kind, source := fields[0], fields[1]
		direction := kind
		// "allow" documents an intentional gap in numerical validation.
		// These are expected to pass, but are not reference translations.
		if kind == "bad" || kind == "allow" {
			direction = "out"
		}
		rows[kind]++
		for _, want := range fields[2:] {
			attempts[kind]++
			reply = corpusAnswer(source, want, kind)
			calls = 0
			got, err := f.app.translate(f.ctx, sid, s, direction, source, nil)
			if kind == "bad" && err == nil || kind != "bad" && (err != nil || got != want || calls != 1) {
				failures[kind]++
				t.Errorf("row %d (%s) %q -> %q, got %q, err %v, calls %d", i+1, kind, source, want, got, err, calls)
			}
		}
	}
	for _, k := range []string{"out", "in", "bad", "allow"} {
		t.Logf("corpus %s rows=%d candidates=%d failures=%d", k, rows[k], attempts[k], failures[k])
	}
	if rows["out"] < 186 || rows["in"] < 49 || rows["bad"] < 64 || rows["allow"] < 17 {
		t.Fatal("insufficient coverage")
	}
}

func TestTranslationValidationRetry(t *testing.T) {
	startsProcesses(t)
	var bad, good, feedback string
	var deadline time.Time
	calls := 0
	f := translating(t, func(ctx context.Context, r *apppb.TextRequest) (string, error) {
		calls++
		d, ok := ctx.Deadline()
		if !ok || time.Until(d) > 20*time.Second {
			t.Fatal("unbounded request")
		}
		if calls == 1 {
			deadline = d
			return bad, nil
		}
		if !d.After(deadline) || d.After(deadline.Add(10*time.Second)) {
			t.Fatal("retry restarted the clock")
		}
		feedback = r.Feedback
		return good, nil
	})
	s := f.queueIndex(sid).Translation
	seen := map[string]bool{}
	for _, tc := range [][4]string{
		{"打开 /login", "Open it.", "Open ⟦0⟧.", "Open /login."},
		{"打开 /login", "Open⟦0⟧.", "Open ⟦0⟧.", "Open /login."},
		{"先检查\n再提交", "Check first.\n", "Check first.\nThen commit.", "Check first.\nThen commit."},
		{"检查日志", "Check 日志", "Check the logs.", "Check the logs."},
		{"打开 3 个文件", "Open 4 files.", "Open three files.", "Open three files."},
	} {
		bad, good, feedback, calls = tc[1], tc[2], "", 0
		got, err := f.app.translate(f.ctx, sid, s, "out", tc[0], nil)
		if err != nil || got != tc[3] || calls != 2 || feedback == "" || seen[feedback] {
			t.Errorf("no specific correction for %q: %q %v attempts=%d reason=%q", tc[0], got, err, calls, feedback)
		}
		seen[feedback] = true
		calls, good = 0, bad
		if _, err := f.app.translate(f.ctx, sid, s, "out", tc[0], nil); err == nil || calls != 2 {
			t.Errorf("expected exactly two failed attempts for %q, got %d", tc[0], calls)
		}
	}
}

func TestTranslationAppendRows(t *testing.T) {
	startsProcesses(t)
	f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) { return "已处理。", nil })
	r := newReplies(f.app, f.ctx, sid, turnID(1), f.queueIndex(sid).Translation)
	r.process(replyText{item: "response", text: "First paragraph.\n\n"})
	page, err := f.srv.Read(f.ctx, translationsOf(sid), 0, 1000, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	r.process(replyText{item: "response", text: "First paragraph.\n\nSecond paragraph.", final: true})
	delta, err := f.srv.Read(f.ctx, translationsOf(sid), page.Head, 1000, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range delta.Rows {
		if row.ID == queueIndex || row.ID == "translations" || strings.Contains(string(row.Data), "First paragraph.") {
			t.Errorf("resent previous rows or prefix in %s", row.ID)
		}
	}
	if len(delta.Rows) != 1 {
		t.Errorf("expected one new block, got %d rows", len(delta.Rows))
	}
	copies := f.translationView().Translations
	if len(copies) != 1 || copies[0].Text != "已处理。\n\n已处理。" {
		t.Fatal("could not reassemble the stream")
	}
}

func TestTranslationSourceEchoAndQuantities(t *testing.T) {
	startsProcesses(t)
	var answer string
	calls := 0
	f := translating(t, func(_ context.Context, _ *apppb.TextRequest) (string, error) { calls++; return answer, nil })
	settings := f.queueIndex(sid).Translation
	for _, tc := range [][3]string{
		{"in", "Saved.", "Saved."},
		{"in", "The docker container is running now. You can test it.", "容器运行正常。You can test it."},
		{"in", "I ran 3 tests.", "我运行了两个测试。"},
		{"out", "检查 3 个文件", "Check two files."},
		{"out", "检查 2 个接口", "Check 2 endpoints, then inspect the response 源码."},
	} {
		answer, calls = tc[2], 0
		if got, err := f.app.translate(f.ctx, sid, settings, tc[0], tc[1], nil); err == nil || calls != 2 {
			t.Errorf("unexpected acceptance or retry count for %q: %q %v calls=%d", tc[1], got, err, calls)
		}
	}
	answer, calls = "我运行了两个测试。", 0
	if _, err := f.app.translate(f.ctx, sid, settings, "in", "I ran three tests.", nil); err != nil || calls != 1 {
		t.Error("word-only input should not impose a numerical constraint")
	}
	for _, tc := range [][2]string{
		{"重试 12 次", "Retry twelve times."},
		{"下载 100 个文件", "Download 100 files."},
		{"先验证，再部署", "Validate first, then deploy."},
	} {
		answer, calls = tc[1], 0
		if got, err := f.app.translate(f.ctx, sid, settings, "out", tc[0], nil); err != nil || got != tc[1] || calls != 1 {
			t.Errorf("failed natural number form for %q: %q %v", tc[0], got, err)
		}
	}
}

func TestTranslationOnlyReportedCommands(t *testing.T) {
	startsProcesses(t)
	f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) { return "", errTranslation })
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		session, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		q, err := loadQueue(tx, sid)
		if err != nil {
			return err
		}
		if err := putMessage(tx, agents, session.Agent, &apppb.Agent{Compact: true, Commands: []*apppb.Command{{Name: "login"}}}); err != nil {
			return err
		}
		for _, tc := range []struct {
			s       string
			command bool
		}{
			{"/login 保留重点", true}, {"/compact 保留重点", false}, {" /login 页面白屏", false}, {"有两个问题：\n/login 页面白屏\n/users 接口很慢", false}, {"/login 页面白屏\n提供日志", true}, {"/login2 参数错误", false},
		} {
			d, err := q.newDraft(session, tc.s)
			if err != nil || (d == nil) != tc.command {
				t.Errorf("wrong command classification: %q", tc.s)
			}
		}
		if err := putMessage(tx, commands, sid, &apppb.SessionCommands{Commands: []*apppb.Command{{Name: "compact"}}}); err != nil {
			return err
		}
		if d, err := q.newDraft(session, "/compact 保留重点"); err != nil || d != nil {
			t.Error("missed a reported command")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestTranslationBlockEviction(t *testing.T) {
	startsProcesses(t)
	f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) { return "完成", nil })
	r := newReplies(f.app, f.ctx, sid, turnID(1), f.queueIndex(sid).Translation)
	r.process(replyText{item: "early", text: "Hi.\n\nNext.", final: true})
	prefix := copyKey(r.prefix)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, sid)
		if err != nil {
			return err
		}
		for i := range 100 {
			if err := q.keepTranslation(&apppb.TranslationCopy{Outgoing: true, Entry: int64(i + 1), Text: strings.Repeat("x", 4096)}); err != nil {
				return err
			}
		}
		for _, id := range []string{prefix, prefix + ":part:5"} {
			if _, ok, err := tx.Get(translationsOf(sid), id); err != nil || ok {
				t.Errorf("stale display block %s", id)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
