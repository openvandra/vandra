package pi

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

// A follower sees pi retry its model until it says the retry is over, a
// tool's output as it prints, and an extension's latest notice; a nested
// call of an extension's, in no transcript, is not shown.
func TestRetriesToolOutputAndNoticesAreLive(t *testing.T) {
	out := &recorder{}
	tr := &turn{out: out}
	for _, e := range []string{
		`{"type":"auto_retry_start","attempt":1,"maxAttempts":3,"delayMs":2000,"errorMessage":"529 overloaded"}`,
		`{"type":"tool_execution_update","toolCallId":"call_1","toolName":"bash","partialResult":{"content":[{"type":"text","text":"one\n"}]}}`,
		`{"type":"tool_execution_update","toolCallId":"call_1/1","parentToolCallId":"call_1","partialResult":{"content":[{"type":"text","text":"nested"}]}}`,
		`{"type":"tool_execution_update","toolCallId":"call_1","toolName":"bash","partialResult":{"content":[{"type":"text","text":"one\ntwo\n"}]}}`,
		`{"type":"extension_ui_request","id":"n1","method":"notify","message":"Command blocked","notifyType":"warning"}`,
		`{"type":"extension_ui_request","id":"n2","method":"notify","message":"Deploy failed","notifyType":"error"}`,
		`{"type":"auto_retry_end","success":true,"attempt":2}`,
	} {
		r := record{raw: []byte(e)}
		if err := json.Unmarshal(r.raw, &r); err != nil {
			t.Fatal(err)
		}
		tr.handle(context.Background(), r)
	}
	tr.activity.flush(out)
	var got []string
	for _, it := range out.live {
		switch k := it.GetKind().(type) {
		case *apppb.Item_Retry:
			got = append(got, fmt.Sprintf("%s=retry:%d/%d:%d:%s", it.GetId(), k.Retry.GetAttempt(), k.Retry.GetMax(), k.Retry.GetDelayMs(), k.Retry.GetError()))
		case *apppb.Item_ToolResult:
			got = append(got, fmt.Sprintf("%s=running:%v:%q", it.GetId(), k.ToolResult.GetRunning(), k.ToolResult.GetOutput()))
		case *apppb.Item_Notice:
			got = append(got, fmt.Sprintf("%s=notice:%v:%s", it.GetId(), k.Notice.GetError(), k.Notice.GetText()))
		}
	}
	want := []string{
		"retry=retry:1/3:2000:529 overloaded",
		"notice=notice:false:Command blocked",
		"notice=notice:true:Deploy failed",
		`rcall_1=running:true:"one\ntwo\n"`,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("live\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !slices.Equal(out.dropped, []string{"retry"}) {
		t.Fatalf("dropped %v", out.dropped)
	}
}
