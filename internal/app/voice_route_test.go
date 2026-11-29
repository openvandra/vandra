package app

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bowl42/hark"
	"github.com/Bowl42/hark/engine/mock"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/coder/websocket"
)

func wsURL(s *httptest.Server) string { return "ws" + strings.TrimPrefix(s.URL, "http") }

func TestVoiceProbeReachesAnEngineThatAnswersWithoutSendingAnything(t *testing.T) {
	got := make(chan int, 4)
	accepting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		_, b, _ := c.Read(r.Context())
		got <- len(b)
	}))
	defer accepting.Close()
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("probe sent a credential")
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer refusing.Close()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "ws://" + l.Addr().String()
	_ = l.Close()
	ctx := context.Background()
	for url, want := range map[string]bool{wsURL(accepting): true, wsURL(refusing): true, closed: false} {
		if _, ok := probeVoiceURL(ctx, url); ok != want {
			t.Errorf("%s reached = %v", url, ok)
		}
	}
	select {
	case n := <-got:
		if n != 0 {
			t.Fatal("probe sent audio")
		}
	case <-time.After(time.Second):
	}
}

func TestVoiceDialsTheFastestAddressAndFallsBackWhenItFails(t *testing.T) {
	a := dictationApp(t)
	a.voice.reprobe = make(chan struct{}, 1)
	c := a.heldVoice()
	c.Ws.Urls = []string{"ws://lan.example/a", "wss://far.example/a", "ws://down.example/a"}
	if err := saveVoiceSetting(a.VoiceFile, c); err != nil {
		t.Fatal(err)
	}
	latency := map[string]time.Duration{"ws://lan.example/a": 5 * time.Millisecond, "wss://far.example/a": 2 * time.Millisecond}
	a.voice.probe = func(_ context.Context, u string) (time.Duration, bool) {
		d, ok := latency[u]
		return d, ok
	}
	a.srv = newFixture(t).srv
	a.probeVoice(context.Background())
	var mu sync.Mutex
	var dialed []string
	a.voice.engine = func(_ voiceSetting, u string) (hark.Engine, error) {
		mu.Lock()
		dialed = append(dialed, u)
		mu.Unlock()
		if u == "wss://far.example/a" {
			return failingVoiceEngine{}, nil
		}
		return mock.New(mock.Config{StepMS: 1})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ch := newPipeChannel()
	ch.toServer <- make([]byte, 32)
	ch.toServer <- nil
	if err := a.dictateVoice(ctx, member, nil, ch); err != nil {
		t.Fatal(err)
	}
	if strings.Join(dialed, " ") != "wss://far.example/a ws://lan.example/a" {
		t.Fatalf("dialed %v", dialed)
	}
	select {
	case <-a.voice.reprobe:
	default:
		t.Fatal("a failed dial did not ask for a probe")
	}
}

// A Node choosing where to forward takes a reach only for an address of
// its own setting: the engine's default, given or not, is one.
func TestVoiceReachNamesTheDefaultAddressAsItIsSet(t *testing.T) {
	for name, urls := range map[string][]string{"implicit": nil, "explicit": {volcDefaultURL}} {
		a := dictationApp(t)
		c := voiceSetting{Kind: apppb.VoiceEngineKind_VOICE_ENGINE_KIND_VOLC, Volc: &apppb.SaveVolcVoice{ApiKey: voiceTestSecret, Urls: urls}, ChangedMs: 1}
		if err := saveVoiceSetting(a.VoiceFile, c); err != nil {
			t.Fatal(err)
		}
		a.voice.probe = func(context.Context, string) (time.Duration, bool) { return time.Millisecond, true }
		a.srv = newFixture(t).srv
		a.probeVoice(context.Background())
		if row := a.voice.reach.row(); !row.Reachable || !a.heldVoice().hasURL(row.Url) {
			t.Errorf("%s default: reach at %q is not of the setting", name, row.Url)
		}
	}
}

// Two Nodes may save different addresses in the same millisecond; the
// probe of the losing ones must not steer the winning ones.
func TestVoiceProbeHoldsOnlyForTheAddressesItProbed(t *testing.T) {
	a := dictationApp(t)
	c := a.heldVoice()
	c.Ws.Urls = []string{"ws://one.example/a", "ws://two.example/a"}
	if err := saveVoiceSetting(a.VoiceFile, c); err != nil {
		t.Fatal(err)
	}
	a.voice.probe = func(_ context.Context, u string) (time.Duration, bool) {
		return time.Millisecond, u == "ws://two.example/a"
	}
	a.srv = newFixture(t).srv
	a.probeVoice(context.Background())
	c.Ws.Urls = []string{"ws://three.example/a"}
	if err := saveVoiceSetting(a.VoiceFile, c); err != nil {
		t.Fatal(err)
	}
	var dialed []string
	a.voice.engine = func(_ voiceSetting, u string) (hark.Engine, error) {
		dialed = append(dialed, u)
		return mock.New(mock.Config{StepMS: 1})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ch := newPipeChannel()
	ch.toServer <- make([]byte, 32)
	ch.toServer <- nil
	if err := a.dictateVoice(ctx, member, nil, ch); err != nil {
		t.Fatal(err)
	}
	if strings.Join(dialed, " ") != "ws://three.example/a" {
		t.Fatalf("dialed %v", dialed)
	}
}
