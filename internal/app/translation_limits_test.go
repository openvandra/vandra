package app

import (
	"context"
	"strings"
	"sync/atomic"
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

func TestTranslationRejectsMarkerOnlyInstruction(t *testing.T) {
	for _, instruction := range []string{"不要删除 `config.json`", "- 请不要删除 ./src/app.go"} {
		f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) { return "⟦0⟧!", nil })
		f.must("session.send", send(instruction))
		view := awaitTranslation(t, f, func(view *translationView) bool {
			return view.Starting.GetTranslation().GetFailed() || len(view.Translations) != 0
		})
		if view.Starting.GetText() != instruction || f.session(sid).Turns != 0 {
			t.Errorf("instruction did not stay available for an explicit choice: %q", instruction)
		}
	}
}

func TestTranslationWholePathAndNumberedID(t *testing.T) {
	f := translating(t, func(_ context.Context, request *apppb.TextRequest) (string, error) {
		if request.Text != "检查 ⟦0⟧" {
			t.Fatalf("incomplete literal: %q", request.Text)
		}
		return "Check ⟦0⟧", nil
	})
	settings := f.queueIndex(sid).Translation
	for _, value := range []string{
		"`/项目/配置.json`", "`./资料/app.go`", "`备份-2025/data.csv`", "`/café`",
		"/src/app.go", "src/app.go", "TCP/IP", "A/B", "https://example.org/src/app.go",
		"#0012", "#12", "0012", "A0012", "0012A", "A12B34", "#A0012", "0012B", "0012ms", "0B",
		"12Q", "12MB3", "12ST", "0012th", "#A1/config.json", "#A1/dir/B2.txt",
	} {
		got, err := f.app.translate(f.ctx, sid, settings, "out", "检查 "+value, nil)
		if err != nil || got != "Check "+value {
			t.Errorf("lost literal %q: %q, %v", value, got, err)
		}
	}
	files := []*apppb.Attachment{{Name: "中文说明.txt", At: uint32(len("检查 docs/"))}}
	got, err := f.app.translate(f.ctx, sid, settings, "out", "检查 docs/中文说明.txt", files)
	if err != nil || got != "Check docs/中文说明.txt" || int(files[0].At) != len("Check docs/") {
		t.Errorf("split attachment path: %q at %d, %v", got, files[0].At, err)
	}
	for _, tc := range [][2]string{
		{"检查 000.500 和 1,000 个文件", "Check 0.5 and 1000 files"},
		{"检查 12B 和 12ms", "Check 12 B and 12 ms"},
		{"检查 1.05GB 和 1,000MB", "Check 1.05 GB and 1000 MB"},
	} {
		masked, restore := protectText(tc[0], nil)
		if got, err := restore(tc[1]); err != nil || masked != tc[0] || got != tc[1] {
			t.Errorf("quantity changed: %q -> %q, %v", masked, got, err)
		}
	}
	masked, restore := protectText("检查 #A1#B2", nil)
	if got, err := restore("Check ⟦1⟧ and ⟦0⟧"); err != nil || masked != "检查 ⟦0⟧⟦1⟧" || got != "Check #B2 and #A1" {
		t.Errorf("adjacent identifiers lost their identities: %q -> %q, %v", masked, got, err)
	}
}

func TestTranslationPathBoundary(t *testing.T) {
	var calls atomic.Int32
	f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) {
		calls.Add(1)
		return "", errTranslation
	})
	chinese := []string{
		"docs/report(1)-中文.pdf", "docs/report(1)中文.pdf", "./資料/app.go",
		"https://example.org/search?tags=go,web&q=中文", "https://example.org/search?tags=go,中文",
		"请检查 https://example.org/wiki/Category:物理学", "https://example.org/docs#usage说明",
		"https://example.org/wiki/Category:Go语言", "www.example.org/docs#usage说明", "example.org/search?q=Go语言",
		"请检查 www.example.org?q=中文", "https://example.org/api?q=one返回的是空数组", "example.org?q=中文", "请检查 example.org?城市=上海", "请打开 www.example.org#安装", "example.org:8080?q=Go语言",
		"请对比src/a.go和src/b.go", "src/app.go里的foo_bar", "src/app.go里的foo-bar", "src/app.go里的foo.bar",
		"./data/2025-备份.csv", "./src/app_测试.go", "docs/api-说明.md", `C:\work\report-中文.txt`,
		"./src/a.中文", "./src/v2配置.ts", "/tmp/test中文.txt", "docs/README中文版.md", "备份2025/data.csv",
		"https://example.org/docs/guide-中文", "https://example.org/docs/page#中文",
		"https://example.org/search?q=中文", "https://sub-中文.example.org", "https://example.org/wiki/Go语言.html",
		"https://example.org/search?q=one&中文", "https://example.org/docs/guide%中文",
		"请不要删除/src/app.go，然后运行测试", "- 请不要删除/src/app.go，然后运行测试",
		"先检查日志\n请不要删除/src/app.go，然后运行测试", "先看日志 请不要删除/src/app.go 后再运行测试",
		"检查 资料/报告.md", "检查 资料/src/app.go", "`run()`\n- 检查/src/app.go",
		"/项目/配置.json", "./资料/app.go", "./项目/src下面有哪些文件？", "./src/配置.ts",
		`C:\项目\报告.txt`, `检查\src`, `启用\禁用`, "./资料/报告.md", "./资料/src/app.go",
		"备份-2025/data.csv", "检查 备份-2025/data.csv", "备份_2025/data.csv", `备份.2025\data.csv`, "./备份-2025/data.csv",
		`备份-C:\data.csv`, "café/src", "src/é", "A启用/禁用", "启用/禁用B", "启用/禁用/自动",
	}
	for _, group := range []struct {
		language string
		sources  []string
	}{
		{"ja", []string{"./資料/app.go", "./プロジェクト/app.go", "docs/api-テスト.md", "docs/サーバー.md", "サーバーA/config.json を確認", "https://example.org/wiki/Category:Pythonプログラミング"}},
		{"ko", []string{"./문서/app.go", "docs/api-설명.md", "서버A/config.json 확인", "https://example.org/search?q=Python설치", "www.example.org/search?q=Python설치"}},
		{"zh", chinese},
	} {
		f.must("session.translation", &apppb.SetTranslation{SessionId: sid, Settings: &apppb.TranslationSettings{Mine: group.language, Provider: pid, Model: "small"}})
		for _, source := range group.sources {
			f.must("session.send", send(source))
			q := awaitTranslation(t, f, func(q *translationView) bool {
				return q.Starting.GetTranslation().GetFailed() || len(f.agent.started) != 0
			})
			if calls.Load() != 0 || q.Starting.GetText() != source || f.session(sid).Turns != 0 || len(f.agent.started) != 0 {
				t.Fatalf("expected an unsent draft for %q, calls=%d, draft=%v", source, calls.Load(), q.Starting)
			}
			f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: q.Starting.Id})
		}
	}
	settings := f.queueIndex(sid).Translation
	for _, tc := range [][3]string{
		{"zh", "ja", "检查/src/app.go"},
		{"ru", "de", "проверьте/src/app.go"},
	} {
		languages := &apppb.TranslationSettings{Mine: tc[0], Ai: tc[1]}
		if got, err := f.app.translate(f.ctx, sid, languages, "out", tc[2], nil); err != errTranslation || got != "" {
			t.Errorf("sent masked source for %s to %s: %q", tc[0], tc[1], got)
		}
	}
	for _, source := range []string{
		"`run()`", "`请不要删除/src/app.go`", "```txt\n检查/src/app.go\n```",
		"https://example.org/lib", "./src/app.go", "- ./src/app.go\n- ./src/test.go",
	} {
		if got, err := f.app.translate(f.ctx, sid, settings, "out", source, nil); err != nil || got != source {
			t.Errorf("literal-only input changed: %q -> %q, %v", source, got, err)
		}
	}
	files := []*apppb.Attachment{{Name: "中文说明.txt"}}
	path := "./" + files[0].Name
	if got, err := f.app.translate(f.ctx, sid, settings, "out", path, files); err != nil || got != path {
		t.Errorf("attachment name changed: %q, %v", got, err)
	}
}

func TestTranslationPathProse(t *testing.T) {
	var reply string
	f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) { return reply, nil })
	settings := f.queueIndex(sid).Translation
	for _, tc := range []struct{ language, source, answer, want string }{
		{"zh", "检查(src/app.go)的问题", "Check the issue in (⟦0⟧).", "Check the issue in (src/app.go)."},
		{"zh", "检查src/app.go,然后运行测试", "Check ⟦0⟧, then run the tests.", "Check src/app.go, then run the tests."},
		{"zh", "src/app.go:42的报错", "The error at ⟦0⟧", "The error at src/app.go:42"},
		{"zh", "src/app.go#L12的逻辑", "The logic at ⟦0⟧", "The logic at src/app.go#L12"},
		{"zh", "可以吗?谢谢", "Is that OK? Thanks", "Is that OK? Thanks"},
		{"zh", "看www.example.org的内容", "See the content of ⟦0⟧", "See the content of www.example.org"},
		{"zh", "src/app.go在哪里?", "Where is ⟦0⟧?", "Where is src/app.go?"},
		{"ja", "日本語/英語", "Japanese/English", "Japanese/English"},
		{"ja", "src/app.goを確認して", "Check ⟦0⟧.", "Check src/app.go."},
		{"ja", "src/app.goのバグを修正して", "Fix the bug in ⟦0⟧.", "Fix the bug in src/app.go."},
		{"ja", "./src/app.goを修正", "Fix ⟦0⟧.", "Fix ./src/app.go."},
		{"ja", "https://example.org/docsを見て", "See ⟦0⟧.", "See https://example.org/docs."},
		{"ja", "A/Bテスト", "⟦0⟧ testing", "A/B testing"},
		{"ja", "TCP/IPプロトコル", "The ⟦0⟧ protocol", "The TCP/IP protocol"},
		{"ja", "src/app.goのサーバーを確認", "Check the server in ⟦0⟧.", "Check the server in src/app.go."},
		{"ko", "src/app.go를 확인해줘", "Check ⟦0⟧.", "Check src/app.go."},
		{"ko", "./src/app.go에서 오류가 발생합니다", "An error occurs in ⟦0⟧.", "An error occurs in ./src/app.go."},
		{"ko", "https://example.org/docs를 참고해줘", "Refer to ⟦0⟧.", "Refer to https://example.org/docs."},
		{"ko", "www.example.org/docs를 참고해줘", "Refer to ⟦0⟧.", "Refer to www.example.org/docs."},
		{"ko", "https://example.org:8080/docs를 참고해줘", "Refer to ⟦0⟧.", "Refer to https://example.org:8080/docs."},
		{"ko", "A/B테스트", "⟦0⟧ testing", "A/B testing"},
	} {
		if settings.Mine != tc.language {
			f.must("session.translation", &apppb.SetTranslation{SessionId: sid, Settings: &apppb.TranslationSettings{Mine: tc.language, Provider: pid, Model: "small"}})
			settings = f.queueIndex(sid).Translation
		}
		reply = tc.answer
		if got, err := f.app.translate(f.ctx, sid, settings, "out", tc.source, nil); err != nil || got != tc.want {
			t.Errorf("%s %q: got %q, %v, want %q", tc.language, tc.source, got, err, tc.want)
		}
	}
}

func TestTranslationPaddedIntegerBoundaries(t *testing.T) {
	for _, source := range []string{"第0012条", "0012个", "é0012", "0012β", "检查工单0012"} {
		masked, restore := protectText(source, nil)
		if masked != strings.Replace(source, "0012", "⟦0⟧", 1) {
			t.Errorf("unprotected padded integer: %q", masked)
		}
		if got, err := restore("Check ticket ⟦0⟧"); err != nil || got != "Check ticket 0012" {
			t.Errorf("lost padding: %q, %v", got, err)
		}
	}
}

func TestTranslationFenceStaysOnItsOwnLine(t *testing.T) {
	_, restore := protectText("请看\n```go\nrun()\n```\n示例", nil)
	for _, answer := range []string{"See ⟦0⟧\nbelow\nexample", "See\nbelow ⟦0⟧\nexample", "See\n⟦0⟧ below\nexample"} {
		if _, err := restore(answer); err == nil {
			t.Fatalf("attached a fence to prose: %q", answer)
		}
	}
	if _, err := restore("See\n⟦0⟧\nexample"); err != nil {
		t.Fatal(err)
	}
}
