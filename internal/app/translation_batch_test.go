package app

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

type countingMarkdown struct {
	parser.Parser
	parses atomic.Int32
}

func (p *countingMarkdown) Parse(r text.Reader, opts ...parser.ParseOption) ast.Node {
	p.parses.Add(1)
	return p.Parser.Parse(r, opts...)
}

func TestTranslationBatchStreamBudget(t *testing.T) {
	counter := &countingMarkdown{Parser: replyMarkdown}
	replyMarkdown = counter
	defer func() { replyMarkdown = counter.Parser }()
	var calls int
	f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) { calls++; return "已检查", nil })
	r := newReplies(f.app, f.ctx, sid, turnID(1), f.queueIndex(sid).Translation)
	r.running = true // Drain each admitted snapshot immediately, with no coalescing.
	page, err := f.srv.Read(f.ctx, translationsOf(sid), 0, 1000, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	index, _, err := f.srv.Get(f.ctx, queueCollection(sid), queueIndex)
	if err != nil {
		t.Fatal(err)
	}
	var writes int
	s := ""
	emit := func(chunk string, final bool) {
		s += chunk
		r.offer(&apppb.Item{Id: "stream", Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: s}}}, final)
		if r.pending == nil {
			return
		}
		r.process(*r.pending)
		r.pending = nil
		page, err = f.srv.Read(f.ctx, translationsOf(sid), page.Head, 1000, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		writes += len(page.Rows)
	}
	emit("Intro\n\n```go\n", false)
	for range 500 {
		emit("println()\n", false)
	}
	emit("```\n\n", false)
	for range 80 {
		emit("Check this.\n\n", false)
	}
	before := writes
	emit("", true)
	if current, _, err := f.srv.Get(f.ctx, queueCollection(sid), queueIndex); err != nil || current.Version != index.Version {
		t.Fatalf("streaming changed the queue index: %v", err)
	}
	t.Logf("parses=%d writes=%d model calls=%d", counter.parses.Load(), writes, calls)
	if writes > 66 || writes != before || writes == 0 || counter.parses.Load() > 205 || calls != 63 {
		t.Error("unbounded work or missed prefix")
	}
	copies := f.translationView().Translations
	if len(copies) != 1 || !copies[0].Failed || copies[0].Item != "stream" || strings.Count(copies[0].Text, "println()") != 500 {
		t.Fatal("no separate copy with the original fence and a marked tail")
	}

}

func TestTranslationBatchFailedEditOrRemove(t *testing.T) {
	for _, edit := range []bool{true, false} {
		f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) { return "", errTranslation })
		f.must("session.send", send("继续"))
		q := awaitTranslation(t, f, func(q *translationView) bool { return q.GetStarting().GetTranslation().GetFailed() })
		id := q.Starting.Id
		if edit {
			change := &apppb.EditQueued{SessionId: sid, Id: id, Text: "改过"}
			f.reject("conflict", "queue.edit", change)
			change.Attempt = "stale"
			f.reject("conflict", "queue.edit", change)
			if f.starting(sid).GetText() != "继续" {
				t.Fatal("a stale edit removed the failed draft")
			}
			change.Attempt = q.Starting.Translation.Attempt
			f.must("queue.edit", change)
			f.reject("conflict", "queue.edit", change)
			if queueOf(f.queue(sid)) != "改过" || !f.queueIndex(sid).Paused {
				t.Fatal("edit sent without consent")
			}
		}
		f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: id})
		if f.queueIndex(sid).Starting != nil || len(f.queue(sid)) != 0 || f.session(sid).Turns != 0 {
			t.Fatal("failed entry was delivered or left behind")
		}
	}
}

func TestTranslationBatchDisabledChoice(t *testing.T) {
	f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) { return "", errTranslation })
	f.must("session.send", send("继续"))
	awaitTranslation(t, f, func(q *translationView) bool { return q.GetStarting().GetTranslation().GetFailed() })
	f.must("session.translation", &apppb.SetTranslation{SessionId: sid, Disable: true})
	e := f.queue(sid)[0]
	if e.GetTranslation().GetAttempt() == "" {
		t.Fatal("disabled entry has no explicit original decision")
	}
	f.reject("invalid", "queue.remove", &apppb.Unqueue{SessionId: sid, Id: e.Id, Run: true})
	decision := &apppb.Unqueue{SessionId: sid, Id: e.Id, Run: true, OriginalAttempt: e.Translation.Attempt}
	f.must("queue.edit", &apppb.EditQueued{SessionId: sid, Id: e.Id, Text: "已编辑"})
	f.reject("conflict", "queue.remove", decision)
	decision.OriginalAttempt = f.queue(sid)[0].Translation.Attempt
	f.must("queue.remove", decision)
	f.started("已编辑")
	f.agent.release <- nil
	f.waitIdle(sid)
	if f.session(sid).Turns != 1 {
		t.Fatal("original was sent twice")
	}
}

func TestTranslationBatchOfferedCommandsOnly(t *testing.T) {
	f := translating(t, func(context.Context, *apppb.TextRequest) (string, error) { return "Check the directory", nil })
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return putMessage(tx, commands, sid, &apppb.SessionCommands{Commands: []*apppb.Command{{Name: "diagnose"}}})
	}); err != nil {
		t.Fatal(err)
	}
	f.must("session.send", send("First"))
	f.started("First")
	f.must("session.send", send("/diagnose 查看原因"))
	f.must("session.send", send("/workspace 目录满了"))
	f.must("session.send", send("/review 目录下少了文件"))
	q := f.queue(sid)
	if q[0].Translation != nil || q[1].Translation == nil || q[2].Translation == nil {
		t.Fatal("an unadvertised path was treated as a command")
	}
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
}

func TestTranslationBatchOrdinaryProse(t *testing.T) {
	for _, tc := range [][2]string{{"三个文件", "3 files"}, {"两个文件", "2 files"}, {"提交总是失败", "git commit always fail"}, {"容器启动不了", "docker container will not start"}, {"请再检查一下", "make sure it works"}} {
		_, restore := protectText(tc[0], nil)
		if got, err := restore(tc[1]); err != nil || got != tc[1] {
			t.Errorf("rejected %q", tc[1])
		}
	}
	for _, tc := range [][2]string{{"three files", "3 个文件"}, {"- make sure it works", "- 确认可以运行"}, {"- find the cause", "- 查找原因"}, {"docker container", "容器"}, {"git commit always fail", "提交总是失败"}} {
		masked, restore := protectMarkdown(tc[0])
		if !needsTranslation(masked, "en", "zh") {
			t.Errorf("skipped %q", tc[0])
			continue
		}
		if got, err := restore(tc[1]); err != nil || got != tc[1] {
			t.Errorf("rejected %q: %q -> %q", tc[0], masked, got)
		}
	}
}

func TestTranslationBatchReordered(t *testing.T) {
	for _, md := range []bool{false, true} {
		source := "把 ./a.go 改成 ./b.go"
		masked, restore := protectText(source, nil)
		if md {
			masked, restore = protectMarkdown(source)
		}
		reply := "Replace ⟦1⟧ with ⟦0⟧"
		got, err := restore(reply)
		if err != nil || got != "Replace ./b.go with ./a.go" {
			t.Errorf("valid swap %q -> %q rejected, got %q", masked, reply, got)
		}
		for _, bad := range []string{"Change ⟦0⟧ to ⟦0⟧", "Change ⟦1⟧⟦0⟧", "Check⟦1⟧and⟦0⟧", "Change ⟦1⟧ only", "Change ⟦2⟧ to ⟦0⟧"} {
			if _, err := restore(bad); err == nil {
				t.Errorf("accepted %q", bad)
			}
		}
	}
	_, restore := protectText("第一行 ./a.go\n第二行 ./b.go", nil)
	for _, bad := range []string{"First ⟦0⟧ ⟦1⟧", "First ⟦1⟧ and ⟦0⟧\n  "} {
		if _, err := restore(bad); err == nil {
			t.Fatal("lost line or crossed line boundary")
		}
	}
}
