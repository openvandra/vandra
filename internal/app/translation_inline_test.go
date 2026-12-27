package app

import (
	"context"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

const changedSource = "## What changed\n\n- Added a **null check** in `src/login.ts`\n- Updated 3 tests\n- No database changes"
const changedReply = "## 变更内容\n\n- 在 ⟦0⟧ 中添加了**空值检查**\n- 更新了 3 个测试\n- 无数据库变更"
const changedResult = "## 变更内容\n\n- 在 `src/login.ts` 中添加了**空值检查**\n- 更新了 3 个测试\n- 无数据库变更"

func TestTranslationInlineOrdering(t *testing.T) {
	for _, tc := range []struct{ name, source, reply, want string }{
		{"release notes", changedSource, changedReply, changedResult},
		{"two code spans and strong", "Move **the check** from `old()` to `new()`.", "在 ⟦1⟧ 中加入**检查**，从 ⟦0⟧ 中删除。", "在 `new()` 中加入**检查**，从 `old()` 中删除。"},
		{"link and strong", "Read **the instructions** in [the guide](https://example.org/guide).", "参见[指南](⟦0⟧)中的**操作说明**。", "参见[指南](https://example.org/guide)中的**操作说明**。"},
		{"heading", "# Fix **errors** in `init()`", "# 在 ⟦0⟧ 中修复**错误**", "# 在 `init()` 中修复**错误**"},
		{"table cell", "| Change | Status |\n| --- | --- |\n| Add **checks** to `run()` | Done |", "| 修改 | 状态 |\n| --- | --- |\n| 在 ⟦0⟧ 中加入**检查** | 完成 |", "| 修改 | 状态 |\n| --- | --- |\n| 在 `run()` 中加入**检查** | 完成 |"},
		{"nested link", "See *this* in [**the guide**](https://example.org).", "在[**指南**](⟦0⟧)中查看*此项*。", "在[**指南**](https://example.org)中查看*此项*。"},
		{"strike and italic", "Replace ~~old~~ with *new*.", "用*新值*替换~~旧值~~。", "用*新值*替换~~旧值~~。"},
		{"quote", "> Read **this** before `deploy`.", "> 在 ⟦0⟧ 前阅读**说明**。", "> 在 `deploy` 前阅读**说明**。"},
		{"two intact links", "[A](https://example.org/a) after [B](https://example.org/b)", "先 [B](⟦1⟧)，再 [A](⟦0⟧)", "先 [B](https://example.org/b)，再 [A](https://example.org/a)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			masked, _, restore := maskMarkdown(tc.source)
			if got, err := restore(tc.reply); err != nil || got != tc.want {
				t.Errorf("mask %q, got %q, %v", masked, got, err)
			}
		})
	}
}

func TestTranslationInlineScope(t *testing.T) {
	for _, tc := range []struct{ name, source, reply string }{
		{"move to another item", "- Call `run()`\n- Report", "- 调用\n- 报告 ⟦0⟧"},
		{"exchange across items", "- Call `a()`\n- Call `b()`", "- 调用 ⟦1⟧\n- 调用 ⟦0⟧"},
		{"paths across items", "- Open /login\n- Open /logout", "- 打开 ⟦1⟧\n- 打开 ⟦0⟧"},
		{"paths across paragraphs", "Go to /start\n\nOpen /end", "转到 ⟦1⟧\n\n打开 ⟦0⟧"},
		{"exchange across cells", "| Left | Right |\n| --- | --- |\n| `a` | `b` |", "| 左 | 右 |\n| --- | --- |\n| ⟦1⟧ | ⟦0⟧ |"},
		{"move into heading", "## Changes\n\nRead **more**", "## **更新**\n\n详情"},
		{"swap destinations", "Read [A](https://example.org/a) then [B](https://example.org/b).", "参见 [A](⟦1⟧) 和 [B](⟦0⟧)。"},
		{"swap pending references", "Read [A][one] then [B][two].", "参见 [A]⟦1⟧ 和 [B]⟦0⟧。"},
		{"swap translated destinations", "Read [guide](https://example.org/a) then [notes](https://example.org/b).", "参见[指南](⟦1⟧)和[说明](⟦0⟧)。"},
		{"detach nested strong", "See [**guide**](https://example.org) for details.", "**参见**[指南](⟦0⟧)。"},
		{"change emphasis level", "A **fix** in `run()`", "在 ⟦0⟧ 中*修复*"},
		{"duplicate emphasis", "A **fix** in `run()`", "在 ⟦0⟧ 中**修复****问题**和**错误**"},
		{"extra link", "See **changes** in `run()`", "在 ⟦0⟧ 中查看**变更**和[链接](https://example.org)"},
		{"extra image", "See **changes** in `run()`", "在 ⟦0⟧ 中查看**变更**和![图片](https://example.org)"},
		{"extra code", "See **changes** in `run()`", "在 ⟦0⟧ 中查看**变更**和 `other()`"},
		{"extra HTML", "See **changes** in `run()`", "在 ⟦0⟧ 中查看**变更**<b>附加</b>"},
		{"hard break", "First **change**\nSecond `run()`", "第一项 ⟦0⟧  \n第二项**变更**"},
		{"changed list marker", "1. Read **first** in `a`\n2. Test", "1) 在 ⟦0⟧ 中**先读**\n2) 测试"},
		{"changed quote depth", "> Read **first** in `a`", "> > 在 ⟦0⟧ 中**先读**"},
		{"extra reference", "Review **changes** in `a`", "在 ⟦0⟧ 中查看**变更**和[手册][目标]"},
		{"extra command", "Review **changes** in `a`", "/compact 在 ⟦0⟧ 中查看**变更**"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			masked, _, restore := maskMarkdown(tc.source)
			if got, err := restore(tc.reply); err == nil {
				t.Errorf("accepted %q from %q", got, masked)
			}
		})
	}
}

func TestTranslationInlineStream(t *testing.T) {
	calls := 0
	f := translating(t, func(ctx context.Context, r *apppb.TextRequest) (string, error) {
		calls++
		if r.Text == "## What changed" {
			return "## 变更内容", nil
		}
		return strings.TrimPrefix(changedReply, "## 变更内容\n\n"), nil
	})
	r := newReplies(f.app, f.ctx, sid, turnID(1), f.queueIndex(sid).Translation)
	r.process(replyText{item: "notes", text: "## What changed\n\n"})
	r.process(replyText{item: "notes", text: changedSource, final: true})
	got := f.translationView().Translations[0]
	if got.Failed || got.Text != changedResult || calls != 2 {
		t.Fatalf("result %q, failed=%v, calls=%d", got.Text, got.Failed, calls)
	}
}
