package provideregress

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/provider"
)

func TestModelBounds(t *testing.T) {
	good := `{"models":[{"id":"test","aliases":["alias"],"efforts":["high"],"window_tokens":100000000,"max_output":10000000}],"fresh_ms":60000}`
	if _, err := DecodeModels([]byte(good)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.Replace(good, "test", strings.Repeat("a", 129), 1), strings.Replace(good, "alias", strings.Repeat("a", 65), 1), strings.Replace(good, "high", strings.Repeat("a", 33), 1),
		strings.Replace(good, "60000", "59999", 1), strings.Replace(good, "60000", "86400001", 1), strings.Replace(good, "100000000", "0", 1), strings.Replace(good, `"max_output":10000000`, `"max_output":10000001`, 1),
		strings.Replace(good, `"test"`, `"test","ID":"two"`, 1), strings.Replace(good, `"alias"`, `"a","b","c","d","e"`, 1), strings.Repeat(" ", 256<<10) + good,
		`{"models":[` + strings.Repeat(`{"id":"one"},`, 256) + `{"id":"two"}],"fresh_ms":60000}`,
	} {
		if _, err := DecodeModels([]byte(bad)); err == nil {
			t.Fatal("invalid model list accepted", len(bad))
		}
	}
}

func TestStatusBounds(t *testing.T) {
	now := time.UnixMilli(1000)
	good := `{"health":"ok","balance":{"amount":"1.50","unit":"USD"},"windows":[{"id":"any","models":["one"],"used_fraction":1,"status":"ok","resets_at_ms":1000}],"observed_at_ms":1000,"code":"ok"}`
	status, err := DecodeStatus([]byte(good), now)
	if err != nil || status.Windows[0].Models.Covers("other") {
		t.Fatal(err)
	}
	for _, coverage := range []string{`"models":"all",`, `"models":[` + strings.Repeat(`"one",`, 16) + `"two"],`} {
		status, err := DecodeStatus([]byte(strings.Replace(good, `"models":["one"],`, coverage, 1)), now)
		if err != nil || !status.Windows[0].Models.Covers("other") {
			t.Fatal("window coverage", err)
		}
	}
	empty, err := DecodeStatus([]byte(strings.Replace(good, `["one"]`, "[]", 1)), now)
	if err != nil || empty.Windows[0].Models.Covers("one") {
		t.Fatal("empty coverage", err)
	}
	for _, bad := range []string{`"windows":[{"id":"a","status":"ok"}]`, `"health":"maybe"`, `"code":"details"`, `"detail":"text"`, `"balance":{"amount":"1e3","unit":"USD"}`, `"balance":{"amount":"1","unit":"ZZZ"}`, `"retry_at_ms":86401001`, `"windows":[{"id":"a","status":"ok","models":"all","used_fraction":1.01}]`, `"windows":[{"id":"a","status":"ok","models":"all","resets_at_ms":34560001001}]`, `"observed_at_ms":1001`} {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(good), &fields); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte("{"+bad+"}"), &fields); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(fields)
		if _, err := DecodeStatus(raw, now); err == nil {
			t.Fatal(bad)
		}
	}
	if _, err := DecodeStatus([]byte(strings.Repeat(" ", 8<<10)+good), now); err == nil {
		t.Fatal("oversized")
	}
}

func TestPreparePin(t *testing.T) {
	dest, _ := Parse("https://example.org/v1", false, false)
	pin, _ := Parse("https://example.org/v1/pinned", false, false)
	for _, raw := range []string{`{"destination":"https://example.org/v1/other","credential":true}`, `{"destination":"https://example.org/v1/pinned"}`, `{"destination":"https://example.org/v1/pinned","credential":true,"window_tokens":0}`, `{"destination":"https://example.org/v1/pinned","credential":false,"headers":{}}`} {
		if _, _, err := decodePrepare([]byte(raw), []Destination{dest}, &pin); err != ErrPrepare {
			t.Fatal(raw)
		}
	}
	if _, _, err := decodePrepare([]byte(`{"destination":"https://example.org/v1/pinned","credential":false}`), []Destination{dest}, &pin); err != nil {
		t.Fatal(err)
	}
}

func TestMaskedRing(t *testing.T) {
	var log Stderr
	log.SetSecrets([]string{fixtureKey})
	for _, text := range []string{fixtureKey, hex.EncodeToString([]byte(fixtureKey)), base64.StdEncoding.EncodeToString([]byte(fixtureKey)), "sample%3Fkey%2b9"} {
		_, _ = io.WriteString(&log, text[:3])
		_, _ = io.WriteString(&log, text[3:]+"\n")
	}
	if log.String() != strings.Repeat("[masked]\n", 4) {
		t.Fatal("split credential leaked")
	}
	_, _ = io.WriteString(&log, strings.Repeat("a", logLimit-1)+"\nlast\n")
	if text := log.String(); len(text) != logLimit || !strings.HasSuffix(text, "\nlast\n") {
		t.Fatal("ring bound")
	}
}

func TestCacheLimits(t *testing.T) {
	cache := new(Cache)
	process := &Process{host: &Host{cache: cache}}
	now := time.Now()
	demand := Demand{Pinned: true, Dialect: "openai.chat"}
	for index := range 129 {
		id := fmt.Sprintf("%c%c", 'a'+index/26, 'a'+index%26) + strings.Repeat("a", 24)
		entry := Entry{ID: id, Revision: 1}
		if index == 128 {
			if err := process.Schedule(entry, demand, now); err != ErrLimited {
				t.Fatal("queue overflow")
			}
			break
		}
		for range 2 {
			if err := process.Schedule(entry, demand, now); err != nil {
				t.Fatal(err)
			}
		}
		cache.store(cache.entries[id].models[demand.Dialect], make([]byte, 256<<10), now.Add(time.Duration(index)))
	}
	if len(cache.queue) != 128 || cache.size != maxCache || cache.entries[cache.queue[0]].models[demand.Dialect].raw != nil {
		t.Fatal("eviction or coalescing")
	}
}

func TestDemand(t *testing.T) {
	host, entry, _, _ := fixture(t, nil)
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()
	process := host.Connect(client)
	defer process.Close()
	now := time.Now().Truncate(time.Millisecond)
	demand := Demand{LastUsed: now.Add(-time.Hour), Dialect: "openai.chat"}
	if err := process.Schedule(entry, demand, now); err != nil || len(host.cache.queue) != 0 {
		t.Fatal("inactive")
	}
	demand.Pinned = true
	if err := process.Schedule(entry, demand, now); err != nil {
		t.Fatal(err)
	}
	go func() {
		decoder := json.NewDecoder(server)
		for _, result := range []string{fmt.Sprintf(`{"health":"ok","windows":[],"observed_at_ms":%d}`, now.UnixMilli()), `{"models":[{"id":"test"}],"fresh_ms":60000}`} {
			var request struct{ ID int }
			if decoder.Decode(&request) != nil {
				return
			}
			_, _ = fmt.Fprintf(server, "{\"jsonrpc\":\"2.0\",\"id\":%d,\"result\":%s}\n", request.ID, result)
		}
	}()
	for range 2 {
		if ok, err := host.cache.Refresh(t.Context(), time.Second); !ok || err != nil {
			t.Fatal(err)
		}
	}
	if host.cache.Status(entry.ID, now).Health != "ok" || host.cache.Status(entry.ID, now.Add(10*time.Minute)).Health != "unknown" {
		t.Fatal("stale status")
	}
	if list, fresh := host.cache.Models(entry.ID, demand.Dialect, now.Add(2*time.Minute)); fresh || len(list.Models) != 1 {
		t.Fatal("stale models")
	}
	process.changed([]byte(fmt.Sprintf(`{"entry":%q,"what":"models"}`, entry.ID)))
	process.changed([]byte(fmt.Sprintf(`{"entry":%q,"what":"status"}`, entry.ID)))
	if len(host.cache.queue) != 0 {
		t.Fatal("hourly or notification limit")
	}
	host.Restrict(entry.ID)
	if list, _ := host.cache.Models(entry.ID, demand.Dialect, now); list.Models != nil || host.cache.Status(entry.ID, now).Health != "unknown" {
		t.Fatal("revoked candidate")
	}
	entry.Revision++
	entry.Templates = make([]provider.Template, 9)
	if err := process.Schedule(entry, demand, now); err != ErrDenied {
		t.Fatal("template limit")
	}
}

func TestCachedStatusAtReset(t *testing.T) {
	validated := time.UnixMilli(1000)
	raw := json.RawMessage(`{"health":"ok","windows":[{"id":"a","models":"all","status":"ok","resets_at_ms":1000}],"observed_at_ms":1000}`)
	work := new(schedule)
	work.recordStatus(candidate{raw: raw, updated: validated}, validated.Add(time.Millisecond))
	cache := Cache{entries: map[string]*schedule{"entry": work}}
	if got := cache.Status("entry", validated.Add(time.Second)); got.Health != "ok" {
		t.Fatal(got.Health)
	}
}
