package app

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type fakeLAN struct {
	set func(bool) (LANInfo, error)
}

func (h fakeLAN) SetLAN(enabled bool) (LANInfo, error) {
	return h.set(enabled)
}

func (fakeLAN) SetLANAPI(bool) (LANInfo, error) { return LANInfo{}, nil }
func (fakeLAN) LANAPI() bool                    { return false }

func lanInfo() LANInfo {
	return LANInfo{Enabled: true, Fixed: true, URLs: []string{"http://node.example.invalid:8080", "http://other.example.invalid:8080"}, Error: "address unavailable"}
}

func assertLANRow(t *testing.T, f *fixture, want *apppb.Lan) {
	t.Helper()
	rows := f.rows(lanName)
	var got apppb.Lan
	if err := proto.Unmarshal(rows["lan"], &got); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || !proto.Equal(&got, want) {
		t.Fatalf("LAN rows = %v, row = %v, want %v", rows, &got, want)
	}
}

func TestSetLANInfoReplacesRow(t *testing.T) {
	f := newFixture(t)
	info := lanInfo()
	if err := f.app.SetLANInfo(f.ctx, info); err != nil {
		t.Fatal(err)
	}
	assertLANRow(t, f, &apppb.Lan{Enabled: info.Enabled, Fixed: true, Urls: info.URLs, Error: info.Error})
	if err := f.app.SetLANInfo(f.ctx, LANInfo{}); err != nil {
		t.Fatal(err)
	}
	assertLANRow(t, f, &apppb.Lan{})
}

func TestSetLANInfoBounds(t *testing.T) {
	f := newFixture(t)
	info := LANInfo{URLs: make([]string, 64)}
	for i := range info.URLs {
		info.URLs[i] = strings.Repeat("u", 256)
	}
	if err := f.app.SetLANInfo(f.ctx, info); err != nil {
		t.Fatal(err)
	}
	before := f.rows(lanName)
	for _, tc := range []struct {
		name string
		urls []string
	}{
		{"too many URLs", append(append([]string(nil), info.URLs...), "http://node.example.invalid")},
		{"too long URL", []string{strings.Repeat("u", 257)}},
		{"too long multibyte URL", []string{strings.Repeat("u", 254) + "界"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := f.app.SetLANInfo(f.ctx, LANInfo{URLs: tc.urls}); err == nil || !reflect.DeepEqual(before, f.rows(lanName)) {
				t.Fatalf("%s: %v", tc.name, err)
			}
		})
	}
	for _, text := range []string{strings.Repeat("x", 4097), strings.Repeat("x", 4095) + "界"} {
		if err := f.app.SetLANInfo(f.ctx, LANInfo{Error: text}); err != nil {
			t.Fatal(err)
		}
		var got apppb.Lan
		if err := proto.Unmarshal(f.rows(lanName)["lan"], &got); err != nil {
			t.Fatal(err)
		}
		want := strings.Repeat("x", 4096)
		if strings.HasSuffix(text, "界") {
			want = want[:4095]
		}
		if got.Error != want || !utf8.ValidString(got.Error) {
			t.Fatalf("truncated error has %d bytes, valid = %v", len(got.Error), utf8.ValidString(got.Error))
		}
	}
}

func queryLAN(t *testing.T, a *App, q *apppb.SetLan) ([]byte, error) {
	t.Helper()
	args, err := proto.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	return (lanSetter{a}).Query(t.Context(), keywire.Peer{}, args)
}

func TestLANQuerySuccess(t *testing.T) {
	f := newFixture(t)
	for _, enabled := range []bool{false, true} {
		calls := 0
		info := lanInfo()
		f.app.LAN = fakeLAN{set: func(got bool) (LANInfo, error) {
			calls++
			if got != enabled {
				t.Fatalf("enabled = %v, want %v", got, enabled)
			}
			return info, nil
		}}
		b, err := queryLAN(t, f.app, &apppb.SetLan{Enabled: enabled})
		if err != nil {
			t.Fatal(err)
		}
		var got apppb.Lan
		if err := proto.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		want := &apppb.Lan{Enabled: info.Enabled, Fixed: true, Urls: info.URLs, Error: info.Error}
		if calls != 1 || !proto.Equal(&got, want) {
			t.Fatalf("calls = %d, answer = %v", calls, &got)
		}
	}
}

func TestLANQueryRejections(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct {
		name          string
		impl          LAN
		args          []byte
		code, message string
	}{
		{name: "unavailable", code: "unavailable"},
		{name: "malformed", args: []byte{0xff}, code: "invalid", message: "malformed lan.set query"},
		{name: "fixed", impl: fakeLAN{func(bool) (LANInfo, error) { return LANInfo{}, ErrLANFixed }}, code: "unavailable", message: ErrLANFixed.Error()},
		{name: "wrapped fixed", impl: fakeLAN{func(bool) (LANInfo, error) {
			return LANInfo{}, fmt.Errorf("settings: %w", ErrLANFixed)
		}}, code: "unavailable", message: "settings: " + ErrLANFixed.Error()},
		{name: "implementation error", impl: fakeLAN{func(bool) (LANInfo, error) { return LANInfo{}, errors.New("address failed") }}, code: "invalid", message: "address failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.app.LAN = tc.impl
			_, err := (lanSetter{f.app}).Query(f.ctx, keywire.Peer{}, tc.args)
			var rej *state.Rejection
			if !errors.As(err, &rej) || rej.Code != tc.code || rej.Message == "" || (tc.message != "" && rej.Message != tc.message) {
				t.Fatalf("query error = %v", err)
			}
		})
	}
}

func TestLANQueryTruncatesError(t *testing.T) {
	f := newFixture(t)
	for _, text := range []string{strings.Repeat("x", 4097), strings.Repeat("x", 4095) + "界"} {
		f.app.LAN = fakeLAN{set: func(bool) (LANInfo, error) {
			return LANInfo{}, errors.New(text)
		}}
		_, err := queryLAN(t, f.app, &apppb.SetLan{})
		var rej *state.Rejection
		want := strings.Repeat("x", 4096)
		if strings.HasSuffix(text, "界") {
			want = want[:4095]
		}
		if !errors.As(err, &rej) || rej.Code != "invalid" || rej.Message != want || !utf8.ValidString(rej.Message) {
			t.Fatalf("query error = %v", err)
		}
	}
}

// The Node republishes from inside SetLAN, so the query must hold no lock
// or transaction that SetLANInfo needs.
func TestLANQueryCanRepublishSynchronously(t *testing.T) {
	f := newFixture(t)
	info := lanInfo()
	f.app.LAN = fakeLAN{set: func(bool) (LANInfo, error) {
		return info, f.app.SetLANInfo(f.ctx, info)
	}}
	done := make(chan error, 1)
	go func() {
		_, err := queryLAN(t, f.app, &apppb.SetLan{Enabled: true})
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("lan.set deadlocked republishing from inside SetLAN")
	}
	assertLANRow(t, f, lanRow(info))
}
