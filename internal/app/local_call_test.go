package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestLocalArchiveListsDeepDescendants(t *testing.T) {
	d := newFakeDevices()
	d.stand((keywire.Key{}).String(), "member") // The fixture creates tokens as this device.
	key := peerOf(1, keywire.RoleMember).Key
	d.stand(key.String(), "member")
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Devices = d })
	create(f)
	parent := sid
	dir := f.session(sid).Cwd
	for i := range 6 {
		parent = f.childAtRest(parent, dir)
		title := strings.Repeat("x", 180) + fmt.Sprint(i)
		f.must("session.update", &apppb.UpdateSession{SessionId: parent, Title: &title})
	}
	call := func(cascade bool) ([]byte, error) {
		return f.app.CallAsDevice(f.ctx, key, "session.archive", fmt.Appendf(nil, `{"session":%q,"cascade":%t}`, sid, cascade))
	}
	if _, err := call(false); err == nil || !strings.Contains(err.Error(), parent) || !strings.Contains(err.Error(), f.session(parent).Title) {
		t.Fatalf("missing last descendant: %v", err)
	}
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	if failed, msg := f.mcpCall(token, "session_archive", map[string]any{"session": sid}); !failed ||
		!strings.Contains(msg, parent) || !strings.Contains(msg, f.session(parent).Title) {
		t.Fatalf("incomplete MCP refusal: %s", msg)
	}
	data, err := call(true)
	var out apppb.ArchiveResult
	if err != nil || json.Unmarshal(data, &out) != nil || len(out.Cascaded) != 6 ||
		out.Cascaded[5].Id != parent || out.Cascaded[5].Title != f.session(parent).Title {
		t.Fatalf("archive: %s (%v)", data, err)
	}
}

func TestLocalCollection(t *testing.T) {
	for _, tc := range []struct {
		name        string
		count, size int
	}{
		{"rows", 1001, 1}, {"bytes", 300, 8192},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newFakeDevices()
			key := peerOf(1, keywire.RoleMember).Key
			d.stand(key.String(), "member")
			f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Devices = d })
			if _, err := f.app.CallAsDevice(f.ctx, key, tokens, []byte(`{"limit":1}`)); err == nil || !strings.HasPrefix(err.Error(), "invalid:") {
				t.Fatalf("collection filter: %v", err)
			}
			row := mustMarshal(&apppb.Token{Name: strings.Repeat("x", tc.size)})
			if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
				for i := range tc.count {
					if err := tx.Put(tokens, fmt.Sprintf("%016x", i), row); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			data, err := f.app.CallAsDevice(f.ctx, key, tokens, []byte("{ \n }"))
			if err != nil {
				t.Fatal(err)
			}
			var page localRows
			if err := json.Unmarshal(data, &page); err != nil {
				t.Fatal(err)
			}
			n := len(page.Rows)
			if !page.More || n == 0 || n >= tc.count || n > 1000 || n*len(row) > 2<<20 {
				t.Fatalf("rows=%d more=%v", n, page.More)
			}
		})
	}
}
