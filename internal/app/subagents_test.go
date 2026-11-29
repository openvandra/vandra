package app

import (
	"context"
	"fmt"
	"strings"
	"testing"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// delegatingGate's call "toolu_1" started a subagent that said n things.
type delegatingGate struct {
	*gate
	n int
}

func (g delegatingGate) Subagent(_ context.Context, s SessionRef, call string) ([]*apppb.Item, bool, error) {
	if call != "toolu_1" || s.ID != sid {
		return nil, false, nil
	}
	var out []*apppb.Item
	for i := range g.n {
		out = append(out, &apppb.Item{Id: fmt.Sprint(i), Kind: &apppb.Item_ToolResult{ToolResult: &apppb.ToolResult{
			Output: "said", Images: []*apppb.Image{{Data: pngHead}},
		}}})
	}
	return out, true, nil
}

func readSubagent(t *testing.T, f *fixture, call string) (*apppb.Items, bool) {
	t.Helper()
	b, ok, err := subagents{f.app}.ReadBlob(context.Background(), keywire.Peer{}, subagentPrefix+sid+"/"+call, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := &apppb.Items{}
	if err := proto.Unmarshal(b, got); err != nil {
		t.Fatal(err)
	}
	return got, ok
}

func TestSubagentsShowTheirLatestItems(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return delegatingGate{g, maxSubagentItems + 5} })
	create(f)
	got, ok := readSubagent(t, f, "toolu_1")
	if !ok || !got.GetTruncated() || len(got.GetItems()) != maxSubagentItems || got.GetItems()[0].GetId() != "5" {
		t.Fatalf("%v, %d items from %s", ok, len(got.GetItems()), got.GetItems()[0].GetId())
	}
	im := got.GetItems()[0].GetToolResult().GetImages()[0]
	if len(im.GetData()) != 0 || im.GetMediaType() != "image/png" || im.GetSize() != uint64(len(pngHead)) {
		t.Fatalf("image %v", im)
	}
	if _, ok := readSubagent(t, f, "toolu_2"); ok {
		t.Fatal("a call that started none has a subagent")
	}
	for _, name := range []string{"nosuch/toolu_1", sid + "/", sid + "/" + strings.Repeat("x", maxCallID+1)} {
		if _, ok, _ := (subagents{f.app}).ReadBlob(context.Background(), keywire.Peer{}, subagentPrefix+name, nil); ok {
			t.Fatalf("%s found", name)
		}
	}
}
