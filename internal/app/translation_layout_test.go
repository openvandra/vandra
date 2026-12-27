package app

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestTranslationVisibleLayout(t *testing.T) {
	for _, tc := range []struct {
		source, masked, answer, want string
		types                        []string
	}{
		{"## Next steps\n\n- Pull the latest changes.\n- Run `make test`.",
			"## Next steps\n\n- Pull the latest changes.\n- Run ⟦0⟧.",
			"## 后续步骤\n\n- 拉取最新更改。\n- 运行 ⟦0⟧。",
			"## 后续步骤\n\n- 拉取最新更改。\n- 运行 `make test`。", []string{"code"}},
		{"1. Check /login\n   - Run `check()`\n2. Restart", "1. Check ⟦0⟧\n   - Run ⟦1⟧\n2. Restart",
			"1. 检查 ⟦0⟧\n   - 运行 ⟦1⟧\n2. 重启", "1. 检查 /login\n   - 运行 `check()`\n2. 重启", []string{"path", "code"}},
		{"| Step | Command |\n| :--- | ---: |\n| Pull | `git pull` |\n| Open | /login |",
			"| Step | Command |\n| :--- | ---: |\n| Pull | ⟦0⟧ |\n| Open | ⟦1⟧ |",
			"| 步骤 | 命令 |\n| :--- | ---: |\n| 拉取 | ⟦0⟧ |\n| 打开 | ⟦1⟧ |",
			"| 步骤 | 命令 |\n| :--- | ---: |\n| 拉取 | `git pull` |\n| 打开 | /login |", []string{"code", "path"}},
		{"| Before | After |\n| --- | --- |\n| `a()` | `b()` |", "| Before | After |\n| --- | --- |\n| ⟦0⟧ | ⟦1⟧ |",
			"| 之前 | 之后 |\n| --- | --- |\n| ⟦0⟧ | ⟦1⟧ |", "| 之前 | 之后 |\n| --- | --- |\n| `a()` | `b()` |", []string{"code", "code"}},
		{"- [x] Build\n- [ ] Test", "- [x] Build\n- [ ] Test", "- [x] 构建\n- [ ] 测试", "- [x] 构建\n- [ ] 测试", nil},
		{"# Overview\r\n\r\n> **Warning**\r\n> Retry now.", "# Overview\r\n\r\n> **Warning**\r\n> Retry now.",
			"# 概览\r\n\r\n> **警告**\r\n> 立即重试。", "# 概览\r\n\r\n> **警告**\r\n> 立即重试。", nil},
		{"- `run()`\n- See [guide](https://example.org/docs).", "- ⟦0⟧\n- See [guide](⟦1⟧).", "- ⟦0⟧\n- 参见[指南](⟦1⟧)。", "- `run()`\n- 参见[指南](https://example.org/docs)。", []string{"code", "URL"}},
	} {
		masked, types, restore := maskMarkdown(tc.source)
		if masked != tc.masked || !slices.Equal(types, tc.types) {
			t.Errorf("masked %q as %q (%v), want %q", tc.source, masked, types, tc.masked)
		}
		if got, err := restore(tc.answer); got != tc.want || err != nil {
			t.Errorf("restore %q: got %q, %v", tc.source, got, err)
		}
	}
}

func TestTranslationLayoutDamage(t *testing.T) {
	for _, tc := range [][2]string{
		{"# Update", "## 更新"}, {"- Pull\n- Run `go test`.", "- 拉取。运行 ⟦0⟧。"},
		{"- Pull\n- Run `go test`.", "⟦0⟧ 拉取最新更改。⟦1⟧ 运行 ⟦2⟧。"},
		{"1. Pull\n2. Test", "1. 拉取\n3. 测试"},
		{"| Key | Value |\n| --- | --- |\n| Task | Pending |", "| 名称 | 值 |\n| --- | --- |\n| 任务 | 等待 | 新增 |"},
		{"| Key | Value |\n| --- | --- |\n| Task | Pending |", "| 名称 | 值 |\n| --- | ---: |\n| 任务 | 等待 |"},
		{"- Read [guide](https://example.org).", "- 阅读[指南](https://other.example)。"},
	} {
		_, _, restore := maskMarkdown(tc[0])
		if _, err := restore(tc[1]); err == nil {
			t.Errorf("accepted a structural edit: %q", tc[1])
		}
	}
}

func TestTranslationTableSlash(t *testing.T) {
	source := "| Setting | Rate |\n| --- | --- |\n| Enabled or disabled | 3 per day |\n| Path in /var/log/app | 5 per day |"
	reply := "| 设置 | 频率 |\n| --- | --- |\n| 启用/禁用 | 3 次/天 |\n| ⟦0⟧ 中的路径 | 5 次/天 |"
	want := "| 设置 | 频率 |\n| --- | --- |\n| 启用/禁用 | 3 次/天 |\n| /var/log/app 中的路径 | 5 次/天 |"
	_, _, restore := maskMarkdown(source)
	if got, err := restore(reply); err != nil || got != want {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
	swapped := "| 设置 | 频率 |\n| --- | --- |\n| 启用/禁用 | 3 次/天 |\n| 中的路径 | ⟦0⟧ 5 次/天 |"
	if got, err := restore(swapped); err == nil {
		t.Fatalf("accepted cross-cell placeholder move: %q", got)
	}
}

func TestTranslationOutgoingCrossLinePath(t *testing.T) {
	source := "请检查下面的\n/src/app.go 文件"
	masked, restore := protectText(source, nil)
	if masked != "请检查下面的\n⟦0⟧ 文件" {
		t.Fatalf("unexpected mask %q", masked)
	}
	got, err := restore("Please check ⟦0⟧\nfile below")
	if err != nil || got != "Please check /src/app.go\nfile below" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestTranslationTableDelimiterDashes(t *testing.T) {
	source := "| Setting | Mode | Limit |\n| -------- | :------: | ---: |\n| Auto | On | 3 |"
	reply := "| 设置 | 模式 | 上限 |\n| --- | :---: | --: |\n| 自动 | 开 | 3 |"
	want := "| 设置 | 模式 | 上限 |\n| -------- | :------: | ---: |\n| 自动 | 开 | 3 |"
	_, _, restore := maskMarkdown(source)
	if got, err := restore(reply); err != nil || got != want {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
	badAlign := "| 设置 | 模式 | 上限 |\n| --- | --- | --: |\n| 自动 | 开 | 3 |"
	if got, err := restore(badAlign); err == nil {
		t.Fatalf("accepted changed alignment: %q", got)
	}
}

func TestTranslationTableOuterPipes(t *testing.T) {
	for _, left := range []string{"", "|"} {
		for _, right := range []string{"", "|"} {
			grid := func(header, delimiter, content string) string {
				return left + header + right + "\n" + left + delimiter + right + "\n" + left + content + right
			}
			_, restore := protectMarkdown(grid("Key|Value", ":---|---:", "Mode|Ready"))
			got, err := restore(grid("键|值", ":-----|-----:", "模式|就绪"))
			if err != nil || got != grid("键|值", ":---|---:", "模式|就绪") {
				t.Errorf("pipes %q %q: %q, %v", left, right, got, err)
			}
			if _, err := restore(grid("键|值", "-----|-----:", "模式|就绪")); err == nil {
				t.Fatal("lost column alignment")
			}
		}
	}
	for _, line := range []string{"| ---", "--- |"} {
		if normalizeTableGap(line) != normalizeTableGap(strings.ReplaceAll(line, "---", "-----")) {
			t.Errorf("one-column delimiter rejected: %q", line)
		}
	}
}

func TestTranslationEarlierWorkRestoresOriginal(t *testing.T) {
	for _, disable := range []bool{false, true} {
		name := "enabled"
		if disable {
			name = "disabled"
		}
		t.Run(name, func(t *testing.T) {
			calls := new(atomic.Int32)
			dir := t.TempDir()
			f := newFixtureWith(t, func(g *gate) Agent { return recoveringGate{g, calls, ErrEarlierWork, 10000} }, func(a *App) {
				a.Secrets = dir
				a.workWait = 40 * time.Millisecond
				a.workPoll = time.Millisecond
				a.ProcessText = func(context.Context, *apppb.TextRequest) (string, error) {
					return "Please check the logs", nil
				}
			})
			create(f)
			p := keyless()
			p.Dialects = []string{"openai.chat_completions"}
			f.must("provider.save", p)
			f.must("session.translation", &apppb.SetTranslation{SessionId: sid, Settings: &apppb.TranslationSettings{Mine: "zh", Provider: pid, Model: "small"}})
			f.must("session.send", send("请检查日志"))
			f.eventually("earlier work retry", func() bool { return calls.Load() > 0 })
			if disable {
				f.must("session.translation", &apppb.SetTranslation{SessionId: sid, Disable: true})
			}
			f.waitIdle(sid)
			entries := f.queue(sid)
			if len(entries) != 1 || entries[0].Text != "请检查日志" {
				t.Fatalf("restored wrong entry: %+v", entries)
			}
			if disable && !entries[0].GetTranslation().GetHeld() {
				t.Fatalf("disabled translation left restored draft unheld: %+v", entries[0].GetTranslation())
			}
			if !disable && entries[0].GetTranslation().GetResult() != "Please check the logs" {
				t.Fatalf("restored draft lost translation result: %+v", entries[0].GetTranslation())
			}
		})
	}
}

func TestTranslationAttemptBudget(t *testing.T) {
	for _, mode := range []string{"retry", "invalid", "boundary", "stop", "both time out", "short parent"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			var start time.Time
			var stop context.CancelFunc
			f := translating(t, func(ctx context.Context, req *apppb.TextRequest) (string, error) {
				calls++
				end, ok := ctx.Deadline()
				want := 10 * time.Second
				if calls == 2 {
					want = 20 * time.Second
				}
				if mode == "short parent" {
					want = 3 * time.Second
				}
				if !ok || end.Sub(start) != want {
					t.Errorf("attempt %d has budget %v from start, want %v", calls, end.Sub(start), want)
				}
				if calls == 1 {
					if mode == "stop" {
						stop()
					}
					if mode == "invalid" {
						time.Sleep(6 * time.Second)
						return "⟦7⟧", nil
					}
					<-ctx.Done()
					if mode == "boundary" {
						return "拉取最新更改。", nil
					}
					return "", ctx.Err()
				}
				if mode == "both time out" {
					<-ctx.Done()
					return "", ctx.Err()
				}
				if mode == "invalid" && !strings.Contains(req.Feedback, "⟦") {
					t.Error("missing validation correction")
				}
				return "拉取最新更改。", nil
			})
			settings := f.queueIndex(sid).Translation
			synctest.Test(t, func(t *testing.T) {
				start = time.Now()
				ctx, cancel := context.WithCancel(t.Context())
				stop = cancel
				defer cancel()
				if mode == "short parent" {
					var short context.CancelFunc
					ctx, short = context.WithTimeout(ctx, 3*time.Second)
					defer short()
				}
				got, err := f.app.translate(ctx, sid, settings, "in", "Pull the latest changes.", nil)
				switch mode {
				case "boundary":
					if err != nil || calls != 1 || got != "拉取最新更改。" || time.Since(start) != 10*time.Second {
						t.Errorf("discarded successful first response %q, %v, %d calls", got, err, calls)
					}
				case "retry", "invalid":
					if err != nil || calls != 2 || got != "拉取最新更改。" {
						t.Errorf("got %q %v after %d attempts", got, err, calls)
					}
				case "both time out":
					if err == nil || calls != 2 || time.Since(start) != 20*time.Second {
						t.Errorf("total budget lost: %v after %d attempts (%v)", err, calls, time.Since(start))
					}
				default:
					if err == nil || calls != 1 {
						t.Errorf("caller cancellation retried: %v after %d calls", err, calls)
					}
				}
			})
		})
	}
}
