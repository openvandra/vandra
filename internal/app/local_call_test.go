package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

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
