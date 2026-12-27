package app

import (
	"context"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestTranslationDeveloperPartial(t *testing.T) {
	f := translating(t, func(_ context.Context, req *apppb.TextRequest) (string, error) {
		return "Check the output 然后提交", nil
	})
	for _, s := range []string{"git 提交失败", "/build 发布之前先测试", "@dev再测一遍", "检查文档"} {
		if _, err := f.app.translate(f.ctx, sid, f.queueIndex(sid).Translation, "out", s, nil); err == nil {
			t.Errorf("source leaked for %q", s)
		}
	}
}
