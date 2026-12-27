package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestTranslationUnclosedFence(t *testing.T) {
	startsProcesses(t)
	f := translating(t, func(_ context.Context, r *apppb.TextRequest) (string, error) { return "Here is the log:\n⟦0⟧", nil })
	s := f.queueIndex(sid).Translation
	for _, body := range []string{"日志如下：\n```sh\nexit 1\n怎么解决", "日志如下：\n~~~\n错误信息", "日志如下：\n```\n`中文`"} {
		if got, err := f.app.translate(f.ctx, sid, s, "out", body, nil); err == nil {
			t.Errorf("unclosed fence sent: %q", got)
		}
	}
	for _, body := range []string{"```txt\n只是代码\n```", "```go\nreturn nil", "~~~js\nrun()\nreturn true", "```go\nn := 42\nreturn nil"} {
		if got, err := f.app.translate(f.ctx, sid, s, "out", body, nil); err != nil || got != body {
			t.Errorf("valid literal rejected: %q", body)
		}
	}
}

func TestTranslationOrdinaryNumbers(t *testing.T) {
	for _, tc := range [][2]string{
		{"这可能是一个 bug", "This may be a bug."}, {"再等一下", "Wait a second."},
		{"You may first need to restart.", "你可能先要重启。"},
		{"3 千万", "3 thousand"}, {"4G", "8 GB"}, {"12 月 26 日", "Dec 27"}, {"10w", "100k"},
		{"1,024.50", "1024.5"}, {"1000", "1,000 and 2 more"}, {"000.500", "0.5"},
		{"3 次", "three times"}, {"12 files", "十二个文件"}, {"2 APIs", "两个接口"},
		{"3/5 个通过", "3 of 5 passed."}, {"9007199254740993", "9,007,199,254,740,993"},
		{"I tried twice.", "试了 20 次。"}, {"重启服务", "Restart 3 services."},
	} {
		if !sameNumbers(tc[0], tc[1]) {
			t.Errorf("unexpected rejection %q -> %q", tc[0], tc[1])
		}
	}
	for _, tc := range [][2]string{
		{"Check 3 workers", "检查工作进程。"}, {"Check 2 tasks", "请检查任务。"}, {"5 retries", "It may retry."}, {"3 services", "March"}, {"2 min", "a second"}, {"1 job", "first"},
		{"3.5 万，分成每批 500 条", "35,000 in batches of 50"}, {"第 2 步检查 3 个文件", "In step 2, check the files."},
		{"2 and 2", "two"}, {"3", "13"}, {"9007199254740993", "9007199254740992"},
		{"1000", "1k"}, {"1.5", "15"}, {"2 files", "十二个文件"}, {"3 files", "两个文件"},
	} {
		if sameNumbers(tc[0], tc[1]) {
			t.Errorf("missing ordinary digit accepted: %q -> %q", tc[0], tc[1])
		}
	}
	for _, unit := range strings.Fields("百 千 万 亿 w k K M G T B 多 几 来 余 月 日 号 年 点 %") {
		for _, space := range []string{"", " "} {
			if !sameNumbers("容量 25"+space+unit, "a different value") {
				t.Errorf("checked exempt suffix %q", unit)
			}
		}
	}
	for _, s := range []string{"第1个", "第 1 个", "几百 2 万", "余 5 件", "10 万，第 12 步，12月1日"} {
		if !sameNumbers(s, "other") {
			t.Errorf("checked exempt context %q", s)
		}
	}
}

func TestTranslationAmbiguousOpenFence(t *testing.T) {
	startsProcesses(t)
	calls := 0
	f := translating(t, func(_ context.Context, r *apppb.TextRequest) (string, error) {
		calls++
		return "Here is the log:\n⟦0⟧", nil
	})
	for _, tc := range [][3]string{
		{"fr", "en", "```\nTypeError: x is undefined\nComment corriger cette erreur ?"},
		{"fr", "en", "Voici mon erreur :\n```\nTypeError: x is undefined\nComment corriger cette erreur ?"},
		{"es", "en", "~~~js\nrun()\nComo lo arreglo?"},
		{"de", "en", "```go\nreturn nil\nWas mache ich jetzt?"},
		{"en", "fr", "```\nCan you fix this?"},
		{"zh", "en", "```txt\nwhat happened here"},
		{"zh", "en", "```go\nreturn nil // 怎么修"},
		{"zh", "en", "```go\nreturn nil\nplease explain"},
		{"ja", "en", "```python\nprint(1)\n助けて"},
		{"zh", "en", "```help me fix this\nreturn nil"},
		{"zh", "en", "```"},
	} {
		f.must("session.translation", &apppb.SetTranslation{SessionId: sid, Settings: &apppb.TranslationSettings{Mine: tc[0], Ai: tc[1], Provider: pid, Model: "small"}})
		calls = 0
		if got, err := f.app.translate(f.ctx, sid, f.queueIndex(sid).Translation, "out", tc[2], nil); err == nil || calls != 0 {
			t.Errorf("ambiguous fence %s to %s: %q, got %q, calls=%d", tc[0], tc[1], tc[2], got, calls)
		}
	}
}

func TestTranslationQuotedWording(t *testing.T) {
	startsProcesses(t)
	var answer string
	f := translating(t, func(_ context.Context, _ *apppb.TextRequest) (string, error) { return answer, nil })
	s := f.queueIndex(sid).Translation
	for _, tc := range [][2]string{
		{"请把按钮改成“立即登录”", "Change the button to \"立即登录\"."},
		{"保留“请求失败 500”这个提示", "Keep the message ‘请求失败 500’."},
		{"用户说「没响应」，帮我确认", "The user said \"no response\". Can you confirm?"},
		{"提示改为『网络错误』", "Please show '网络错误'."},
		{"别改动“保存”按钮", "Don't change the '保存' button."},
	} {
		answer = tc[1]
		if got, err := f.app.translate(f.ctx, sid, s, "out", tc[0], nil); err != nil || got != answer {
			t.Errorf("incorrect quote handling for %q: %q, %v", tc[0], got, err)
		}
	}
	for _, bad := range []string{"Use '立即登录 '", "Use '立即'", "Use “立即登录”再保存", "Use '立即登录' twice: '立即登录'", "Use 立即登录", "Use '立即登录”"} {
		answer = bad
		if _, err := f.app.translate(f.ctx, sid, s, "out", "改成“立即登录”", nil); err == nil {
			t.Errorf("accepted unmatched or edited quote: %q", bad)
		}
	}
}

func TestTranslationSlashCorrection(t *testing.T) {
	startsProcesses(t)
	var first, second string
	var calls int
	var deadline time.Time
	f := translating(t, func(ctx context.Context, r *apppb.TextRequest) (string, error) {
		calls++
		end, _ := ctx.Deadline()
		if calls == 1 {
			deadline = end
			return first, nil
		}
		if !end.After(deadline) || end.After(deadline.Add(10*time.Second)) || !strings.Contains(strings.ToLower(r.Feedback), "command") {
			t.Errorf("retry lacks command feedback or exceeded original deadline: %q", r.Feedback)
		}
		return second, nil
	})
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return putMessage(tx, commands, sid, &apppb.SessionCommands{Commands: []*apppb.Command{{Name: "compact"}, {Name: "review"}, {Name: "clear"}}})
	}); err != nil {
		t.Fatal(err)
	}
	s := f.queueIndex(sid).Translation
	for _, bad := range []string{" /compact", "\n/compact", "\t/clear ", "　/review all", "/compact"} {
		first, second, calls = bad, "Summarize the context.", 0
		if got, err := f.app.translate(f.ctx, sid, s, "out", "帮我整理下上下文", nil); err != nil || got != second || calls != 2 {
			t.Errorf("did not correct %q: %q %v, attempts=%d", bad, got, err, calls)
		}
		second, calls = bad, 0
		if got, err := f.app.translate(f.ctx, sid, s, "out", "帮我整理下上下文", nil); err == nil || calls != 2 {
			t.Errorf("did not reject %q after retry: %q %v, attempts=%d", bad, got, err, calls)
		}
	}
	first, second, calls = " ⟦0⟧ changes the context.", "Explain ⟦0⟧.", 0
	if got, err := f.app.translate(f.ctx, sid, s, "out", "介绍 /compact", nil); err != nil || got != "Explain /compact." || calls != 2 {
		t.Errorf("command exposed by restoration: %q %v, attempts=%d", got, err, calls)
	}
	first, calls = " ⟦0⟧ is blank.", 0
	if got, err := f.app.translate(f.ctx, sid, s, "out", "/login 页面白屏", nil); err != nil || got != " /login is blank." || calls != 1 {
		t.Errorf("unreported route rejected: %q %v", got, err)
	}
}

func TestTranslationAdjacentUnits(t *testing.T) {
	for _, text := range []string{"主频 2GHz", "限速 20Mbps", "频率 44.1kHz", "上传 4MB"} {
		if !sameNumbers(text, "a different value") {
			t.Errorf("checked digit touching a unit marker in %q", text)
		}
	}
	for _, text := range []string{"Check 3 workers", "Run 2 Go tests", "Keep 5 keys"} {
		if sameNumbers(text, "没有数量") {
			t.Errorf("treated an ordinary word as a unit in %q", text)
		}
	}
}
