package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type testRelays struct {
	mu        sync.Mutex
	info      RelaysInfo
	changedMs int64
	err       error
	calls     int
}

func (r *testRelays) RelaysInfo() RelaysInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	info := r.info
	info.URLs = slices.Clone(r.info.URLs)
	info.Cloudflare = maps.Clone(r.info.Cloudflare)
	return info
}

func (r *testRelays) SharedRelays() (SharedRelays, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.info.Fixed {
		return SharedRelays{}, ErrRelaysFixed
	}
	return SharedRelays{URLs: slices.Clone(r.info.URLs), Cloudflare: maps.Clone(r.info.Cloudflare), ChangedMs: r.changedMs}, nil
}

func (r *testRelays) SetRelays(s SharedRelays) (RelaysInfo, error) {
	r.mu.Lock()
	r.calls++
	err := r.err
	if r.info.Fixed {
		err = ErrRelaysFixed
	}
	if err == nil {
		r.info.URLs, r.info.Cloudflare, r.changedMs = slices.Clone(s.URLs), maps.Clone(s.Cloudflare), s.ChangedMs
	}
	r.mu.Unlock()
	return r.RelaysInfo(), err
}

func (r *testRelays) urls() []string { return r.RelaysInfo().URLs }

func TestRelaysQueries(t *testing.T) {
	r := &testRelays{info: RelaysInfo{URLs: []string{"ws://relay.example/"}, States: []keywire.RelayState{{URL: "ws://relay.example/", Connected: true, Since: time.UnixMilli(1234), LastError: "synthetic error", RTT: 48 * time.Millisecond}}}}
	a := &App{Relays: r, relaysChanged: make(chan struct{}, 1)}
	b, err := (relayQuery{a: a}).Query(context.Background(), keywire.Peer{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got apppb.Relays
	if err := proto.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Urls) != 1 || len(got.States) != 1 || got.States[0].SinceMs != 1234 || !got.States[0].Connected || got.States[0].RttMs != 48 {
		t.Fatalf("bad status %+v", &got)
	}
	args, err := proto.Marshal(&apppb.SetRelays{Urls: []string{"ws://changed.example/"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (relayQuery{a: a, set: true}).Query(context.Background(), keywire.Peer{}, args); err != nil {
		t.Fatal(err)
	}
	if r.calls != 1 || r.urls()[0] != "ws://changed.example/" {
		t.Fatal("setting not applied")
	}
	for _, tc := range []struct {
		fixed bool
		err   error
		code  string
	}{{true, nil, "unavailable"}, {false, errors.New("invalid URL"), "invalid"}} {
		r.info.Fixed, r.err = tc.fixed, tc.err
		_, err := (relayQuery{a: a, set: true}).Query(context.Background(), keywire.Peer{}, args)
		var rejection *state.Rejection
		if !errors.As(err, &rejection) || rejection.Code != tc.code {
			t.Fatalf("wrong rejection %v", err)
		}
	}
}

func TestRelaysQueriesRejectMalformedAndUnavailable(t *testing.T) {
	r := &testRelays{}
	a := &App{Relays: r}
	many, _ := proto.Marshal(&apppb.SetRelays{Urls: func() []string {
		urls := make([]string, MaxRelays+1)
		for i := range urls {
			urls[i] = fmt.Sprintf("wss://relay-%d.example/", i)
		}
		return urls
	}()})
	for _, args := range [][]byte{{0xff}, many} {
		if _, err := (relayQuery{a: a, set: true}).Query(context.Background(), keywire.Peer{}, args); err == nil {
			t.Fatal("invalid query accepted")
		}
	}
	if r.calls != 0 {
		t.Fatal("invalid query reached manager")
	}
	if _, err := (relayQuery{a: a}).Query(context.Background(), keywire.Peer{}, []byte{0xff}); err == nil {
		t.Fatal("invalid get accepted")
	}
	if _, err := (relayQuery{a: &App{}}).Query(context.Background(), keywire.Peer{}, nil); err == nil {
		t.Fatal("unavailable query succeeded")
	}
}
