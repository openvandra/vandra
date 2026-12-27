package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app/browser"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestBrowserClipboardOnlyPublishesForTheRequestingViewerGesture(t *testing.T) {
	dir := t.TempDir()
	if from := os.Getenv("VANDRA_TEST_BROWSER_DIR"); from != "" {
		if err := os.Symlink(filepath.Join(from, "chrome"), filepath.Join(dir, "chrome")); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := browser.Find(dir); !ok {
		t.Skip("no Chromium-based browser")
	}
	copyStarted := make(chan chan struct{}, 1)
	stopped := make(chan struct{})
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hold-copy" {
			resume := make(chan struct{})
			select {
			case copyStarted <- resume:
			case <-r.Context().Done():
				return
			case <-stopped:
				return
			}
			select {
			case <-resume:
			case <-r.Context().Done():
			case <-stopped:
			}
			return
		}
		_, _ = w.Write([]byte(`<body><input id=i value="viewer selection"><script>
 window.slow=false;document.addEventListener('copy',e=>{if(window.pause){const request=new XMLHttpRequest();request.open('GET','/hold-copy',false);request.send()}if(slow){const end=performance.now()+1200;while(performance.now()<end){}}e.preventDefault();e.clipboardData.setData('text/plain','gesture copy')});
 window.forge=async()=>{
  document.dispatchEvent(new CustomEvent('vandraClipboard',{detail:JSON.stringify({t:'clipboard',text:'forged event'})}));
  document.getElementById('i').dispatchEvent(new ClipboardEvent('copy',{bubbles:true,cancelable:true,clipboardData:new DataTransfer()}));
  await new Promise(resolve=>setTimeout(resolve,0));
  window.__vandraClipboard.begin?.();
  await navigator.clipboard.writeText('private script');
  return navigator.clipboard.readText();
 };
 </script>`))
	}))
	defer site.Close()
	defer close(stopped)
	f := newBrowserPageFixture(t, dir)
	row, err := f.app.browse.open(f.ctx, site.URL)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(f.ctx, 20*time.Second)
	defer cancel()
	tab, err := f.app.browse.tab(row.GetId())
	if err != nil {
		t.Fatal(err)
	}
	tab.page.Settle(ctx, time.Second)
	requester, other := newViewer(), newViewer()
	requester.setViewing(true)
	other.setViewing(true)
	tab.mu.Lock()
	tab.viewers[requester] = struct{}{}
	tab.viewers[other] = struct{}{}
	tab.mu.Unlock()
	selection, _ := proto.Marshal(&apppb.BrowserSelection{Tab: row.GetId()})
	query := browserSelection{f.app.browse}
	// An active viewer belonging to another device does not authorize this one.
	requester.device = keywire.Key{99}
	_, err = query.Query(ctx, member, selection)
	refusedAs(t, "forbidden", err)
	requester.device = member.Key
	requester.setViewing(false)
	_, err = query.Query(ctx, member, selection)
	refusedAs(t, "forbidden", err)
	requester.setViewing(true)
	if _, err := query.Query(ctx, member, selection); err != nil {
		t.Fatal(err)
	}
	clipboard := func(v *viewer) []string {
		var texts []string
		for _, s := range v.take() {
			if value, ok := s.Kind.(*apppb.BrowserScreen_Clipboard); ok {
				texts = append(texts, value.Clipboard.GetText())
			}
		}
		return texts
	}
	forge := func() {
		t.Helper()
		var text string
		if err := tab.page.Evaluate(ctx, `forge()`, &text); err != nil || text != "private script" {
			t.Fatalf("page's virtual clipboard %q: %v", text, err)
		}
		time.Sleep(80 * time.Millisecond)
		if got := clipboard(requester); len(got) != 0 {
			t.Fatalf("script published without a viewer gesture: %v", got)
		}
		if got := clipboard(other); len(got) != 0 {
			t.Fatalf("script published to another viewer: %v", got)
		}
	}
	forge()
	for _, letter := range []string{"c", "x"} {
		if err := tab.page.Evaluate(ctx, `document.getElementById('i').focus();document.getElementById('i').select()`, nil); err != nil {
			t.Fatal(err)
		}
		if err := tab.input(ctx, requester, &apppb.BrowserInput{Kind: &apppb.BrowserInput_Key{Key: &apppb.BrowserKey{Type: "down", Key: letter, Modifiers: browser.Ctrl}}}); err != nil {
			t.Fatal(err)
		}
		want := "gesture copy"
		if letter == "x" {
			want = "viewer selection"
		}
		if got := clipboard(requester); len(got) != 1 || got[0] != want {
			t.Fatalf("gesture %s published %v, want one %q", letter, got, want)
		}
		if got := clipboard(other); len(got) != 0 {
			t.Fatalf("gesture published to a viewer that did not request it: %v", got)
		}
		forge()
	}
	if err := tab.page.Evaluate(ctx, `slow=true;document.getElementById('i').value='late selection';document.getElementById('i').select()`, nil); err != nil {
		t.Fatal(err)
	}
	if err := tab.input(ctx, requester, &apppb.BrowserInput{Kind: &apppb.BrowserInput_Key{Key: &apppb.BrowserKey{Type: "down", Key: "c", Modifiers: browser.Ctrl}}}); err != nil {
		t.Fatal(err)
	}
	if got := clipboard(requester); len(got) != 0 {
		t.Fatalf("expired gesture published %v", got)
	}

	if err := tab.page.Evaluate(ctx, `slow=false;window.pause=true`, nil); err != nil {
		t.Fatal(err)
	}
	for _, disconnect := range []bool{false, true} {
		done := make(chan []byte, 1)
		go func() {
			data, err := query.Query(ctx, member, selection)
			if err != nil {
				done <- nil
				return
			}
			done <- data
		}()
		var resumeCopy chan struct{}
		select {
		case resumeCopy = <-copyStarted:
		case <-ctx.Done():
			t.Fatalf("waiting for menu copy to start: %v", ctx.Err())
		}
		if disconnect {
			tab.mu.Lock()
			delete(tab.viewers, requester)
			tab.mu.Unlock()
		} else {
			requester.setViewing(false)
			requester.setViewing(true)
		}
		close(resumeCopy)
		select {
		case data := <-done:
			if data == nil {
				t.Fatal("menu copy failed")
			}
			var selected apppb.BrowserSelected
			if err := proto.Unmarshal(data, &selected); err != nil {
				t.Fatal(err)
			}
			if selected.GetClipboard().GetText() != "" {
				t.Fatalf("departed viewer received %q", selected.GetClipboard().GetText())
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		tab.mu.Lock()
		tab.viewers[requester] = struct{}{}
		tab.mu.Unlock()
	}

	// A cut from the menu answers with the selection and takes it out.
	if err := tab.page.Evaluate(ctx, `window.pause=false;const i=document.getElementById('i');i.value='cut text';i.focus();i.select()`, nil); err != nil {
		t.Fatal(err)
	}
	cut, _ := proto.Marshal(&apppb.BrowserSelection{Tab: row.GetId(), Cut: true})
	data, err := query.Query(ctx, member, cut)
	if err != nil {
		t.Fatal(err)
	}
	var selected apppb.BrowserSelected
	if err := proto.Unmarshal(data, &selected); err != nil {
		t.Fatal(err)
	}
	var left string
	if err := tab.page.Evaluate(ctx, `document.getElementById('i').value`, &left); err != nil || selected.GetClipboard().GetText() != "cut text" || left != "" {
		t.Fatalf("cut gave %q and left %q: %v", selected.GetClipboard().GetText(), left, err)
	}
}
