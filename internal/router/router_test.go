package router

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func fixtureRequest() RouteRequest {
	yes, no := true, false
	return RouteRequest{Pick: strings.Repeat("a", 64), Previous: strings.Repeat("b", 64), Content: json.RawMessage(`{"items":["synthetic prompt"]}`), Candidates: []Candidate{
		{ID: strings.Repeat("a", 64), Reachable: &yes},
		{ID: strings.Repeat("b", 64), Reachable: &no},
		{ID: strings.Repeat("c", 64), Reachable: &yes},
	}}
}
func TestStickyFailoverAndLimits(t *testing.T) {
	r := fixtureRequest()
	if d := Sticky(r); d.Candidate != r.Pick || len(d.Fallbacks) != 1 {
		t.Fatalf("failover: %+v", d)
	}
	yes := true
	r.Candidates[1].Reachable = &yes
	r.Candidates[1].Limits = json.RawMessage(`{"used_fraction":1,"status":"reached"}`)
	if d := Sticky(r); d.Candidate != r.Previous {
		t.Fatalf("rotated exhausted sign-in: %+v", d)
	}
	r.Candidates[1].Reachable = nil
	if d := Sticky(r); d.Candidate != r.Previous {
		t.Fatalf("rotated on unknown health: %+v", d)
	}
}
func TestPluginFallsBackAndGatesContent(t *testing.T) {
	for _, mode := range []string{"outside", "fallback-outside", "many", "duplicate", "garbage", "crash", "timeout", "withheld", "content"} {
		t.Run(mode, func(t *testing.T) {
			p, err := Start(t.Context(), "fixture", []string{os.Args[0], "-test.run=TestRouterProcess", "--", mode})
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
			defer cancel()
			r := fixtureRequest()
			d := p.Route(ctx, r)
			want := r.Pick
			if mode == "withheld" || mode == "content" {
				want = r.Previous
			}
			if d.Candidate != want {
				t.Fatalf("decision %+v, want %s", d, want)
			}
			if mode != "withheld" && mode != "content" {
				if again := p.Route(t.Context(), r); again.Candidate != r.Pick {
					t.Fatalf("backoff decision: %+v", again)
				}
			}
		})
	}
}
func TestRouterProcess(t *testing.T) {
	mode := ""
	for i, arg := range os.Args {
		if arg == "--" && i+1 < len(os.Args) {
			mode = os.Args[i+1]
		}
	}
	if mode == "" {
		return
	}
	if mode == "recover" {
		marker := os.Args[len(os.Args)-1]
		if _, err := os.Stat(marker); os.IsNotExist(err) {
			_ = os.WriteFile(marker, nil, 0600)
			os.Exit(7)
		}
		mode = "recovery-ready"
	}
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		var req message
		if json.Unmarshal(scan.Bytes(), &req) != nil {
			os.Exit(2)
		}
		var result any
		if req.Method == "initialize" {
			caps := []string{}
			if mode == "content" || mode == "recovery-ready" {
				caps = []string{"content"}
			}
			result = RouterInfo{ID: "fixture", Name: "Fixture", Capabilities: caps}
		} else {
			var r RouteRequest
			if json.Unmarshal(req.Params, &r) != nil {
				os.Exit(3)
			}
			d := RouteDecision{Candidate: r.Previous}
			switch mode {
			case "outside":
				d.Candidate = strings.Repeat("d", 64)
			case "fallback-outside":
				d.Fallbacks = []string{strings.Repeat("d", 64)}
			case "many":
				for range MaxFallbacks + 1 {
					d.Fallbacks = append(d.Fallbacks, r.Pick)
				}
			case "duplicate":
				d.Fallbacks = []string{d.Candidate}
			case "garbage":
				fmt.Println("garbage")
				continue
			case "crash":
				os.Exit(4)
			case "timeout":
				time.Sleep(time.Minute)
			case "withheld", "recovery-ready":
				if len(r.Content) > 0 {
					os.Exit(5)
				}
				if mode == "recovery-ready" {
					mode = "content"
				}
			case "content":
				if len(r.Content) == 0 {
					os.Exit(6)
				}
			}
			result = d
		}
		raw, _ := json.Marshal(result)
		b, _ := json.Marshal(message{JSONRPC: "2.0", ID: req.ID, Result: raw})
		fmt.Println(string(b))
	}
	os.Exit(0)
}
func TestRequestBounds(t *testing.T) {
	r := fixtureRequest()
	r.Candidates = append(r.Candidates, r.Candidates[0])
	if ValidateRequest(r) == nil {
		t.Fatal("accepted duplicate ids")
	}
	r = fixtureRequest()
	r.Candidates[0].ID = "bad"
	if ValidateRequest(r) == nil {
		t.Fatal("accepted malformed ids")
	}
	r = fixtureRequest()
	r.Pick = "malformed"
	if ValidateRequest(r) == nil {
		t.Fatal("accepted malformed pick")
	}
	r = fixtureRequest()
	r.Candidates = make([]Candidate, MaxCandidates+1)
	if ValidateRequest(r) == nil {
		t.Fatal("accepted too many candidates")
	}
}

func TestPluginRetriesFailedInitialStart(t *testing.T) {
	marker := t.TempDir() + "/started"
	p, err := Start(t.Context(), "fixture", []string{os.Args[0], "-test.run=TestRouterProcess", "--", "recover", marker})
	if err == nil || p == nil {
		t.Fatalf("initial failure lost supervisor: %v", err)
	}
	defer p.Close()
	r := fixtureRequest()
	if len(p.Info().Capabilities) != 0 || p.Route(t.Context(), r).Candidate != r.Pick {
		t.Fatal("uninitialized router did not fall back")
	}
	p.mu.Lock()
	p.retry = time.Now()
	p.mu.Unlock()
	if got := p.Route(t.Context(), r); got.Candidate != r.Previous {
		t.Fatalf("router did not recover with content withheld: %+v", got)
	}
	if p.Info().Name != "Fixture" || len(p.Info().Capabilities) != 1 {
		t.Fatal("recovered identity not published")
	}
	if got := p.Route(t.Context(), r); got.Candidate != r.Previous {
		t.Fatal("declared content capability unavailable after recovery")
	}
}
