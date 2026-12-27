package app

import (
	"context"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestTranslationSizeLimitIsVisible(t *testing.T) {
	startsProcesses(t)
	f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) { return "介绍", nil })
	r := newReplies(f.app, f.ctx, sid, turnID(1), f.queueIndex(sid).Translation)
	r.running = true
	body := "Intro\n\n```go\n" + strings.Repeat("x", maxPrompt) + "\n```\n"
	r.offer(&apppb.Item{Id: "large", Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: body}}}, true)
	r.process(*r.pending)
	if r.prefix == nil || !r.prefix.Failed || !strings.HasPrefix(body, r.prefix.Source) || !strings.HasPrefix(r.prefix.Text, "介绍") {
		t.Fatal("cutoff lost translated prefix or silently abandoned the tail")
	}
}

func TestTranslationLineAndAttachmentBoundaries(t *testing.T) {
	files := []*apppb.Attachment{{Name: "x.png", At: uint32(len("把 "))}}
	masked, restore := protectText("把 ./old.txt 移到 ./new.txt", files)
	if masked != "把 ⟦0⟧ 移到 ⟦1⟧" {
		t.Fatalf("unexpected placeholders: %q", masked)
	}
	got, err := restore("Replace ⟦1⟧ with ⟦0⟧")
	if err != nil || got != "Replace ./new.txt with ./old.txt" || int(files[0].At) != strings.Index(got, "./old.txt") {
		t.Fatal("attachment did not follow its literal")
	}
	_, restore = protectText("检查 ./one.go\n修复 ./two.go", nil)
	if _, err := restore("Check ⟦1⟧ and ⟦0⟧"); err == nil {
		t.Fatal("lost a line")
	}
	_, restore = protectText("先查 ./old.txt 再确认 ./new.txt", nil)
	if _, err := restore("Check both: ⟦0⟧ ⟦1⟧"); err != nil {
		t.Fatal("reordered words rejected")
	}
}

func TestTranslationCommandAndNumberIntegrity(t *testing.T) {
	for _, tc := range [][2]string{{"保留 12 个文件", "Keep 123 files"}, {"先看 ./one.go 和 ./two.go", "See ⟦0⟧.⟦1⟧"}, {"打开 3 个文件", "Open 5 files"}} {
		_, restore := protectText(tc[0], nil)
		if got, err := restore(tc[1]); err == nil {
			t.Errorf("damaged number or separator: %q", got)
		}
	}
	for _, s := range []string{"git提交失败了", "docker容器启动失败", "/logs下面有多少文件", "https://example.org/資料を確認", "@sam로그를 확인해 주세요", "git commit -m \"ok\"然后看结果"} {
		masked, _ := protectText(s, nil)
		if !strings.ContainsFunc(masked, nonLatinLetter) {
			t.Errorf("lost native prose in %q", s)
		}
	}
}

func TestTranslationSourceScriptResidual(t *testing.T) {
	startsProcesses(t)
	f := translating(t, func(_ context.Context, req *apppb.TextRequest) (string, error) {
		if req.Target == "ja" {
			return "確認してください", nil
		}
		return "Bitte prüfen 然后提交", nil
	})
	for _, language := range []string{"de", "ko", "ja"} {
		f.must("session.translation", &apppb.SetTranslation{SessionId: sid, Settings: &apppb.TranslationSettings{Mine: "zh", Ai: language, Provider: pid, Model: "small"}})
		_, err := f.app.translate(f.ctx, sid, f.queueIndex(sid).Translation, "out", "检查然后提交", nil)
		if (err == nil) != (language == "ja") {
			t.Errorf("incorrect handling of source script for %s", language)
		}
	}
}

func TestTranslationProtectedBoundaries(t *testing.T) {
	for _, bad := range []string{"Check ⟦0⟧\u200dand ⟦1⟧", "Check\u200c⟦0⟧ and ⟦1⟧", "Check ⟦0⟧.⟦1⟧"} {
		_, restore := protectText("检查 ./old.txt ./new.txt", nil)
		if _, err := restore(bad); err == nil {
			t.Errorf("damaged boundary accepted: %q", bad)
		}
	}
	_, restore := protectText("请修复\n./a.go文件里的错误", nil)
	if got, err := restore("Please fix\nthe error in ⟦0⟧"); err != nil || got != "Please fix\nthe error in ./a.go" {
		t.Fatalf("natural reordering failed: %q, %v", got, err)
	}
}
