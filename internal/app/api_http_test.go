package app

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/api"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const loopback = "127.0.0.1:50000"

// call makes a request of the API as a caller at addr, with token.
func (f *fixture) api(addr, token, method, body string, header ...string) (int, map[string]any) {
	f.t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/api/"+method, strings.NewReader(body))
	r.RemoteAddr = addr
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	f.app.APIHandler().ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func (f *fixture) tempProject() (string, string) {
	f.t.Helper()
	dir := realDir(f.t.TempDir())
	id := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: id, Cwd: dir, Agent: "gate"})
	return dir, id
}

func TestAnswerHidesRequestsOutsideTokenScope(t *testing.T) {
	f := newFixture(t)
	dir, in := f.tempProject()
	_, out := f.tempProject()
	project, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: dir}}}, time.Hour)
	session, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{Kind: &apppb.TokenScope_Session{Session: in}}, time.Hour)
	for id, token := range map[string]string{"project": project, "session": session} {
		body := `{"request_id":"` + id + `"}`
		status, response := f.api(loopback, token, "request.answer", body)
		if status != 404 || response["code"] != "not_found" {
			t.Fatalf("missing: %d %v", status, response)
		}
		for _, node := range []bool{false, true} {
			if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
				return putMessage(tx, requests, id, &apppb.Request{Id: id, SessionId: out,
					Kind: &apppb.Request_Permission{Permission: &apppb.Permission{Tool: "test", Node: node}}})
			}); err != nil {
				t.Fatal(err)
			}
			code, got := f.api(loopback, token, "request.answer", body)
			if code != status || !reflect.DeepEqual(got, response) {
				t.Errorf("outside scope (node %v): %d %v, want %d %v", node, code, got, status, response)
			}
		}
	}
}

// A bearer token is never taken over plain HTTP from another machine, as
// the local network's listener serves: only over TLS, or from this one.
func TestTheAPIRefusesPlainHTTPFromAnotherMachine(t *testing.T) {
	f := newFixture(t)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	for _, addr := range []string{"192.168.1.20:5000", "[fd00::5]:5000", "10.0.0.2:1"} {
		if code, out := f.api(addr, token, "session.list", "{}"); code != http.StatusForbidden || out["code"] != "insecure" {
			t.Errorf("plain HTTP from %s: %d %v", addr, code, out)
		}
	}
	if n := len(f.tokenCalls()); n != 0 {
		t.Fatalf("a refused transport's call was made: %d recorded", n)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/session.list", strings.NewReader("{}"))
	r.RemoteAddr, r.TLS = "192.168.1.20:5000", &tls.ConnectionState{}
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	f.app.APIHandler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("over TLS: %d %s", w.Code, w.Body)
	}
	if code, _ := f.api(loopback, token, "session.list", "{}"); code != http.StatusOK {
		t.Fatalf("from this machine: %d", code)
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("the API sent CORS headers")
	}
}

func TestTheAPIRefusesWhatATokenMayNotDo(t *testing.T) {
	f := newFixture(t)
	proj, in := f.tempProject()
	_, out := f.tempProject()
	read, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: proj}}}, time.Hour)
	message, msgTok := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MESSAGE, &apppb.TokenScope{Kind: &apppb.TokenScope_Session{Session: in}}, time.Hour)
	control, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	forged := message[:len(tokenPrefix)] + strings.Repeat("A", tokenBodyLen)
	forged += toBase62(crc(forged), tokenCheckLen)
	send := func(s string) string { return `{"session_id":"` + s + `","text":"hi"}` }
	for _, c := range []struct {
		label, token, method, body string
		status                     int
		code                       string
	}{
		{"no token", "", "session.list", "{}", 401, "unauthenticated"},
		{"malformed token", "vandra_nope", "session.list", "{}", 401, "unauthenticated"},
		{"forged token", forged, "session.list", "{}", 401, "unauthenticated"},
		{"method not for tokens", message, "message.send", `{"to":"x","text":"y"}`, 404, "not_found"},
		{"method of devices only", message, "device.revoke", "{}", 404, "not_found"},
		// Its places are of a log a token cannot read: nothing to read them with.
		{"transcript log", read, "transcript.from", `{"session":"` + in + `","bytes":1}`, 404, "not_found"},
		{"level too low", read, "session.send", send(in), 403, "forbidden"},
		// What a token's schema leaves out it may not send over HTTP either.
		{"field not a token's", message, "session.send", `{"session":"` + in + `","text":"hi","sentId":"bbbbbbbbbbbbbbbbbbbbbbbbba"}`, 400, "invalid"},
		{"missing request", control, "request.answer", `{"request_id":"r"}`, 404, "not_found"},
		{"level too low to approve", message, "request.answer", `{"request_id":"r"}`, 403, "forbidden"},
		{"session out of scope", message, "session.send", send(out), 403, "forbidden"},
		{"project out of scope", read, "session.read", `{"session":"` + out + `"}`, 403, "forbidden"},
		{"bad JSON", read, "session.read", `{"session":`, 400, "invalid"},
		{"unknown field", read, "session.read", `{"nope":1}`, 400, "invalid"},
		{"too large", message, "session.send", `{"text":"` + strings.Repeat("x", maxAPIBody) + `"}`, 413, "too_large"},
	} {
		code, got := f.api(loopback, c.token, c.method, c.body)
		if code != c.status || got["code"] != c.code {
			t.Errorf("%s: %d %v, want %d %s", c.label, code, got, c.status, c.code)
		}
	}
	// Allowed, it is the token's: recorded as such, refusals and all.
	if code, got := f.api(loopback, message, "session.send", send(in)); code != http.StatusOK {
		t.Fatalf("send in scope: %d %v", code, got)
	}
	var sent, refused int
	for _, c := range f.tokenCalls() {
		if c.GetToken() == msgTok.GetId() && c.GetMethod() == "session.send" {
			if c.GetOutcome() == "ok" {
				sent++
			} else {
				refused++
			}
		}
	}
	if sent != 1 || refused < 2 {
		t.Fatalf("recorded %d sent, %d refused", sent, refused)
	}
	f.must("token.revoke", &apppb.RevokeToken{Id: msgTok.GetId()})
	if code, _ := f.api(loopback, message, "session.send", send(in)); code != http.StatusUnauthorized {
		t.Fatalf("a revoked token: %d", code)
	}
}

func TestTheAPISlowsAnAddressThatGuessesTokens(t *testing.T) {
	f := newFixture(t)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	for range maxBadTokens {
		f.api(loopback, "vandra_guess", "session.list", "{}")
	}
	if code, _ := f.api(loopback, "vandra_guess", "session.list", "{}"); code != http.StatusTooManyRequests {
		t.Fatalf("a bad token after %d bad tokens: %d", maxBadTokens, code)
	}
	// Another's guesses from the same address do not lock a valid token
	// out.
	if code, _ := f.api(loopback, token, "session.list", "{}"); code != http.StatusOK {
		t.Fatalf("a valid token from a slowed address: %d", code)
	}
	b := newBadTokens()
	now := time.Now()
	for i := range maxBadAddrs + 10 {
		b.failed(netipAddr(i), now)
	}
	if len(b.addrs) > maxBadAddrs {
		t.Fatalf("remembers %d addresses", len(b.addrs))
	}
}

func TestATokenCommandRunsOncePerIdempotencyKey(t *testing.T) {
	f := newFixture(t)
	dir := realDir(t.TempDir())
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: dir}}}, time.Hour)
	body := `{"cwd":"` + dir + `","agent":"gate","title":"once"}`
	var ids []any
	for range 2 {
		code, got := f.api(loopback, token, "session.create", body, "Idempotency-Key", "session:create:1")
		if code != http.StatusOK {
			t.Fatalf("create: %d %v", code, got)
		}
		ids = append(ids, got["id"])
	}
	if ids[0] != ids[1] || ids[0] == nil {
		t.Fatalf("a retried create made %v", ids)
	}
	if code, _ := f.api(loopback, token, "session.create", `{"cwd":"`+dir+`","agent":"gate","title":"other"}`, "Idempotency-Key", "session:create:1"); code != http.StatusConflict {
		t.Fatalf("another command under the same key: %d", code)
	}
	created := 0
	for _, row := range f.rows(sessions) {
		if strings.Contains(string(row), "once") {
			created++
		}
	}
	if created != 1 {
		t.Fatalf("%d sessions made", created)
	}
}

func TestTheEventsATokenReadsKeepToItsScope(t *testing.T) {
	f := newFixture(t)
	_, in := f.tempProject()
	f.tempProject()
	token, kept := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{Kind: &apppb.TokenScope_Session{Session: in}}, time.Hour)
	r := httptest.NewRequest(http.MethodGet, "/api/events?limit=500", nil)
	r.RemoteAddr = loopback
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	f.app.APIHandler().ServeHTTP(w, r)
	var batch struct {
		Events []map[string]any
		Cursor string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &batch); err != nil || w.Code != 200 {
		t.Fatalf("events: %d %s", w.Code, w.Body)
	}
	seen := false
	for _, e := range batch.Events {
		switch e["session"] {
		case in:
			seen = true
		default:
			t.Errorf("an event out of scope: %v", e)
		}
	}
	if !seen || batch.Cursor == "" {
		t.Fatalf("the session's own events were not read: %v", batch)
	}
	// A stream ends when its token is revoked.
	srv := httptest.NewServer(f.app.APIHandler())
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/events?cursor="+batch.Cursor, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("stream: %v %v", res, err)
	}
	defer func() { _ = res.Body.Close() }()
	ended := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, bufio.NewReader(res.Body))
		close(ended)
	}()
	f.must("token.revoke", &apppb.RevokeToken{Id: kept.GetId()})
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("a revoked token's stream went on")
	}
}

func TestTheOpenAPIDocumentKeepsToTheTokensLevel(t *testing.T) {
	f := newFixture(t)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MESSAGE, networkScope(), time.Hour)
	r := httptest.NewRequest(http.MethodGet, "/api/openapi.json", nil)
	r.RemoteAddr = loopback
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	f.app.APIHandler().ServeHTTP(w, r)
	var doc struct{ Paths map[string]any }
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Paths["/api/session.send"] == nil || doc.Paths["/api/session.read"] == nil {
		t.Fatal("the document leaves out what the token may call")
	}
	if doc.Paths["/api/session.create"] != nil || doc.Paths["/api/request.answer"] != nil {
		t.Fatal("the document lists what the token may not call")
	}
}

func (f *fixture) tokenCalls() []*apppb.TokenCall {
	f.t.Helper()
	b, err := f.srv.ReadFeed(f.ctx, tokenCallsFeed, nil, 1000)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []*apppb.TokenCall
	for _, e := range b.Entries {
		c := &apppb.TokenCall{}
		if err := proto.Unmarshal(e.Data, c); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

func netipAddr(i int) netip.Addr {
	return netip.AddrFrom4([4]byte{10, byte(i >> 16), byte(i >> 8), byte(i)})
}

// A stream whose reader stops reading does not hold its handler, and the
// token's slot: a blocked write is cut off when the token is revoked, and
// when it has waited its time.
func TestAStalledStreamEnds(t *testing.T) {
	for _, revoke := range []bool{true, false} {
		t.Run(map[bool]string{true: "revoked", false: "timed out"}[revoke], func(t *testing.T) {
			stalledStream(t, revoke)
		})
	}
}

func stalledStream(t *testing.T, revoke bool) {
	was := eventWriteTimeout
	eventWriteTimeout = time.Hour
	if !revoke {
		eventWriteTimeout = time.Second
	}
	t.Cleanup(func() { eventWriteTimeout = was })
	f := newFixture(t)
	f.manyEvents(4000, 4000)
	stalledRequest(t, f, revoke, "GET /api/events", "Accept: text/event-stream\r\n", "")
	// It is recorded as how it ended: revoked, or a write cut off.
	want := map[bool]string{true: "unauthenticated", false: "cut_off"}[revoke]
	f.waitRecorded(want)
}

// waitRecorded waits for the one call recorded, as outcome.
func (f *fixture) waitRecorded(outcome string) {
	f.t.Helper()
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		calls := f.tokenCalls()
		if len(calls) == 1 && calls[0].GetOutcome() == outcome {
			return
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("recorded %v, want one call, %s", calls, outcome)
		}
	}
}

// A JSON answer whose reader stops reading does not hold its handler and
// the token's slot either: not the answer of a method, nor a batch of
// events.
func TestAStalledAnswerEnds(t *testing.T) {
	for _, c := range []struct {
		name, request, body string
		events              int
	}{
		{"method", "POST /api/api.catalogue", "{}", 0},
		{"events", "GET /api/events?limit=500", "", 100},
	} {
		for _, revoke := range []bool{true, false} {
			t.Run(c.name+map[bool]string{true: " revoked", false: " timed out"}[revoke], func(t *testing.T) {
				was := apiWriteTimeout
				apiWriteTimeout = time.Hour
				if !revoke {
					apiWriteTimeout = time.Second
				}
				t.Cleanup(func() { apiWriteTimeout = was })
				f := newFixture(t)
				f.manyEvents(c.events, 30_000)
				stalledRequest(t, f, revoke, c.request, "", c.body)
			})
		}
	}
}

// manyEvents appends n events of about size bytes each, each six times
// as large as JSON: a batch, bounded in bytes, still makes a large answer.
func (f *fixture) manyEvents(n, size int) {
	f.t.Helper()
	big := strings.Repeat("\x01", size)
	for n > 0 {
		batch := min(n, 1000)
		n -= batch
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			for range batch {
				if _, err := tx.Append(eventsFeed, mustMarshal(&apppb.Event{Subject: big})); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			f.t.Fatal(err)
		}
	}
}

// stalledRequest makes request, a method and target, with headers and
// body, with a READ token from a reader that reads its answer's start and
// no more, and waits for the handler to let the token's slot go: once
// the token is revoked, or else by the write timeout the test set.
func stalledRequest(t *testing.T, f *fixture, revoke bool, request, headers, body string) {
	token, kept := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	srv := httptest.NewUnstartedServer(f.app.APIHandler())
	// A small send buffer, so an answer of some hundred kilobytes blocks
	// its writer once the reader stops.
	srv.Config.ConnState = func(c net.Conn, s http.ConnState) {
		if tc, ok := c.(*net.TCPConn); ok && s == http.StateNew {
			_ = tc.SetWriteBuffer(4096)
		}
	}
	srv.Start()
	defer srv.Close()
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.(*net.TCPConn).SetReadBuffer(4096)
	_, _ = fmt.Fprintf(conn, "%s HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\n%sContent-Length: %d\r\n\r\n%s",
		request, token, headers, len(body), body)
	got := make([]byte, 512)
	if _, err := conn.Read(got); err != nil || !strings.HasPrefix(string(got), "HTTP/1.1 ") {
		t.Fatalf("the answer did not start: %q %v", got, err)
	}
	open := func() bool {
		f.app.tokenCalls.mu.Lock()
		defer f.app.tokenCalls.mu.Unlock()
		return f.app.tokenCalls.open[kept.GetId()] != nil
	}
	// Reading no more, let the server fill the buffers and block.
	time.Sleep(500 * time.Millisecond)
	if !open() {
		t.Fatal("the answer was written whole before the reader stalled: make it larger")
	}
	if revoke {
		f.must("token.revoke", &apppb.RevokeToken{Id: kept.GetId()})
	}
	for deadline := time.Now().Add(4 * time.Second); open(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a stalled reader held its handler")
		}
	}
}

// A project's token copies a session of its project, which takes the
// original's directory, and no session of another.
func TestAProjectTokenCopiesOnlyItsProjectsSessions(t *testing.T) {
	f := newFixture(t)
	proj, in := f.tempProject()
	_, out := f.tempProject()
	f.recorded(in, out)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: proj}}}, time.Hour)
	code, got := f.api(loopback, token, "session.create", `{"copy":"`+in+`"}`)
	if code != http.StatusOK {
		t.Fatalf("copying a session of the project: %d %v", code, got)
	}
	if id, _ := got["id"].(string); f.session(id).GetCwd() != proj {
		t.Fatalf("the copy is in %q", f.session(id).GetCwd())
	}
	if code, _ := f.api(loopback, token, "session.create", `{"copy":"`+out+`"}`); code != http.StatusForbidden {
		t.Fatalf("copying a session of another project: %d", code)
	}
}

// What a token's call is recorded as is bounded, whatever it sent: a
// method the catalogue does not declare is recorded as unknown.
func TestATokenCallIsRecordedWithinBounds(t *testing.T) {
	f := newFixture(t)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	long := strings.Repeat("x", 100_000)
	f.api(loopback, token, long, "{}")
	f.api(loopback, token, "session.read", `{"session":"`+long+`"}`)
	calls := f.tokenCalls()
	if len(calls) != 2 {
		t.Fatalf("%d calls recorded", len(calls))
	}
	if calls[0].GetMethod() != "unknown" {
		t.Errorf("an undeclared method was recorded as %d bytes", len(calls[0].GetMethod()))
	}
	for _, c := range calls {
		if n := proto.Size(c); n > 1024 {
			t.Errorf("a call of %s was recorded in %d bytes", c.GetMethod(), n)
		}
	}
}

// A token reads the events of every session it may read: a project's
// token gets those of a session in it whose checkout lies above it.
func TestATokenReadsTheEventsOfWhatItMayRead(t *testing.T) {
	f := newFixture(t)
	repo := realDir(t.TempDir())
	sub := filepath.Join(repo, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	id := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: id, Cwd: sub, Agent: "gate"})
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		s.Checkout = repo
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	f.must("session.update", &apppb.UpdateSession{SessionId: id, Title: proto.String("renamed")})
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: sub}}}, time.Hour)
	if code, _ := f.api(loopback, token, "session.read", `{"session":"`+id+`"}`); code != http.StatusOK {
		t.Fatalf("the token may not read the session: %d", code)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/events?limit=500", nil)
	r.RemoteAddr = loopback
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	f.app.APIHandler().ServeHTTP(w, r)
	var batch struct{ Events []map[string]any }
	if err := json.Unmarshal(w.Body.Bytes(), &batch); err != nil {
		t.Fatal(err)
	}
	for _, e := range batch.Events {
		if e["type"] == "session.updated" && e["session"] == id {
			return
		}
	}
	t.Fatalf("the session's update was not among the token's %d events", len(batch.Events))
}

// A token's message carries no file: the uploads on the Node are
// devices', which a token may not send.
func TestATokenSendsNoOnesUploads(t *testing.T) {
	f := newUploadFixture(t)
	create(f)
	blob := f.upload([]byte("a device's notes"))
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MESSAGE, networkScope(), time.Hour)
	body := `{"session_id":"` + sid + `","text":"see","attachments":[{"blob":"` + blob + `","name":"notes.txt","at":0}]}`
	if code, got := f.api(loopback, token, "session.send", body); code != http.StatusBadRequest {
		t.Fatalf("sending a device's upload: %d %v", code, got)
	}
}

// A refusal names no more of what its caller sent than a bound: a request
// with a field the method has not, named in a megabyte, is refused in a
// short answer.
func TestARefusalIsBounded(t *testing.T) {
	f := newFixture(t)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	r := httptest.NewRequest(http.MethodPost, "/api/session.read", strings.NewReader(`{"`+strings.Repeat("y", 900_000)+`":1}`))
	r.RemoteAddr = loopback
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	f.app.APIHandler().ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest || w.Body.Len() > 2*maxErrorMessage {
		t.Fatalf("refused with %d in %d bytes", w.Code, w.Body.Len())
	}
}

// A refusal is written as any answer is: a reader that stops reading it
// is cut off when the call ends, and its status is kept. Refusals are
// bounded (TestARefusalIsBounded); this one is made large, as no caller
// can, so its writer blocks.
func TestAStalledRefusalEnds(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			defer close(done)
			writeRefusal(ctx, w, http.StatusForbidden, "forbidden", strings.Repeat("z", 4<<20))
		}),
		ConnState: func(c net.Conn, s http.ConnState) {
			if tc, ok := c.(*net.TCPConn); ok && s == http.StateNew {
				_ = tc.SetWriteBuffer(4096)
			}
		},
	}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.(*net.TCPConn).SetReadBuffer(4096)
	_, _ = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: x\r\n\r\n")
	got := make([]byte, 64)
	if _, err := conn.Read(got); err != nil || !strings.HasPrefix(string(got), "HTTP/1.1 403") {
		t.Fatalf("the refusal began %q, %v", got, err)
	}
	select {
	case <-done:
		t.Fatal("the refusal was written whole before the reader stalled")
	case <-time.After(300 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("a stalled reader held a refusal's writer past the call's end")
	}
}

// A call is recorded as what its caller got. One that ended before its
// answer was written is answered for why it ended, and recorded so: a
// revoked token's 401, a timeout's 504, and for a caller that went away
// nothing, recorded as such. A refusal is recorded as the refusal it was
// or, if the call ended first, as what was written instead.
func TestACallIsRecordedAsWhatItsCallerGot(t *testing.T) {
	ended := func(cause error) context.Context {
		ctx, cancel := context.WithCancelCause(t.Context())
		cancel(cause)
		return ctx
	}
	late, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	t.Cleanup(cancel)
	for _, c := range []struct {
		name    string
		ctx     context.Context
		refuse  bool
		status  int
		outcome string
	}{
		{"answered", t.Context(), false, http.StatusOK, "ok"},
		{"refused", t.Context(), true, http.StatusBadRequest, "invalid"},
		{"revoked", ended(errTokenRevoked), false, http.StatusUnauthorized, "unauthenticated"},
		{"refused after revoked", ended(errTokenRevoked), true, http.StatusUnauthorized, "unauthenticated"},
		{"timed out", late, false, http.StatusGatewayTimeout, "timeout"},
		{"caller gone", ended(context.Canceled), false, http.StatusOK, "disconnected"},
	} {
		w := httptest.NewRecorder()
		var outcome string
		if c.refuse {
			outcome = apiError(c.ctx, w, http.StatusBadRequest, "invalid", "no")
		} else {
			outcome = writeJSON(c.ctx, w, []byte(`{"secret":"answer"}`))
		}
		var got map[string]string
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		if w.Code != c.status || outcome != c.outcome || c.status != http.StatusOK && got["code"] != c.outcome {
			t.Errorf("%s: %d %q, recorded %q; want %d %s", c.name, w.Code, w.Body, outcome, c.status, c.outcome)
		}
		if c.outcome == "disconnected" && w.Body.Len() != 0 {
			t.Errorf("%s: wrote %q to a caller that went away", c.name, w.Body)
		}
	}
}

// A token writes records of its calls no faster than it may make them:
// with all its slots held, a call past them is refused unrecorded,
// whatever method it names.
func TestACallPastItsTokensSlotsIsNotRecorded(t *testing.T) {
	f := newFixture(t)
	token, kept := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	for range maxTokenCalls {
		done, ok := f.app.tokenCalls.begin(kept.GetId(), false, func() {})
		if !ok {
			t.Fatal("a slot within the bound was refused")
		}
		defer done()
	}
	for range 20 {
		if code, _ := f.api(loopback, token, "no.such", "{}"); code != http.StatusTooManyRequests {
			t.Fatalf("a call past the token's slots: %d", code)
		}
	}
	if n := len(f.tokenCalls()); n != 0 {
		t.Fatalf("%d calls past the token's slots were recorded", n)
	}
}

// A stream ends when its token expires, not at a later heartbeat.
func TestAStreamEndsWhenItsTokenExpires(t *testing.T) {
	f := newFixture(t)
	token, kept := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	f.expireAt(kept, time.Now().Add(700*time.Millisecond))
	srv := httptest.NewServer(f.app.APIHandler())
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("stream: %v %v", res, err)
	}
	defer func() { _ = res.Body.Close() }()
	ended := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, res.Body)
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(eventHeartbeat / 3):
		t.Fatal("the stream went on past its token's expiry")
	}
}

// A stream is recorded as how it ended: its token revoked, its caller
// gone, its token expired, its time up, or its token found no longer
// good at a heartbeat (its device gone). These are not the same.
func TestAStreamIsRecordedAsHowItEnded(t *testing.T) {
	was, wasBeat := maxEventStream, eventHeartbeat
	t.Cleanup(func() { maxEventStream, eventHeartbeat = was, wasBeat })
	for _, c := range []struct {
		name, outcome string
		setup         func(f *fixture, kept *apppb.Token)
		end           func(f *fixture, kept *apppb.Token, cancel func())
	}{
		{"revoked", "unauthenticated", nil, func(f *fixture, kept *apppb.Token, _ func()) {
			f.must("token.revoke", &apppb.RevokeToken{Id: kept.GetId()})
		}},
		{"caller gone", "disconnected", nil, func(_ *fixture, _ *apppb.Token, cancel func()) { cancel() }},
		{"token expired", "expired", func(f *fixture, kept *apppb.Token) {
			f.expireAt(kept, time.Now().Add(300*time.Millisecond))
		}, nil},
		{"time up", "timeout", func(*fixture, *apppb.Token) { maxEventStream = 300 * time.Millisecond }, nil},
		{"device gone", "unauthenticated", func(f *fixture, _ *apppb.Token) {
			eventHeartbeat = 100 * time.Millisecond
		}, func(f *fixture, _ *apppb.Token, _ func()) { f.app.Devices.(*fakeDevices).leaveAll() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			maxEventStream, eventHeartbeat = was, wasBeat
			f := newFixture(t)
			devices := newFakeDevices()
			devices.stand(keywire.Peer{}.Key.String(), "member")
			f.app.Devices = devices
			token, kept := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
			if c.setup != nil {
				c.setup(f, kept)
			}
			srv := httptest.NewServer(f.app.APIHandler())
			defer srv.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/events", nil)
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Accept", "text/event-stream")
			res, err := http.DefaultClient.Do(req)
			if err != nil || res.StatusCode != http.StatusOK {
				t.Fatalf("stream: %v %v", res, err)
			}
			defer func() { _ = res.Body.Close() }()
			// The stream's first batch, its first id line, is read before
			// the stream is ended: a caller gone while that write is under
			// way would be recorded as a cut-off write.
			lines := bufio.NewReader(res.Body)
			for {
				line, err := lines.ReadString('\n')
				if err != nil {
					t.Fatalf("the stream ended before its first batch: %v", err)
				}
				if strings.HasPrefix(line, "id:") {
					break
				}
			}
			go func() { _, _ = io.Copy(io.Discard, lines) }()
			if c.end != nil {
				c.end(f, kept, cancel)
			}
			f.waitRecorded(c.outcome)
		})
	}
}

// expireAt has token kept expire at when.
func (f *fixture) expireAt(kept *apppb.Token, when time.Time) {
	f.t.Helper()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		kept.ExpiresMs = when.UnixMilli()
		return putMessage(tx, tokens, kept.GetId(), kept)
	}); err != nil {
		f.t.Fatal(err)
	}
}

// A refusal is recorded as what its caller got: a call refused for a
// body that could not be read, after its token was revoked, was answered
// for the revocation, and is recorded so, not as the refusal it meant.
func TestARefusedCallIsRecordedAsWhatItsCallerGot(t *testing.T) {
	f := newFixture(t)
	token, kept := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	body, sending := io.Pipe()
	r := httptest.NewRequest(http.MethodPost, "/api/session.list", body)
	r.RemoteAddr = loopback
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	open := func() bool {
		f.app.tokenCalls.mu.Lock()
		defer f.app.tokenCalls.mu.Unlock()
		return f.app.tokenCalls.open[kept.GetId()] != nil
	}
	go func() {
		for !open() {
			time.Sleep(5 * time.Millisecond)
		}
		f.must("token.revoke", &apppb.RevokeToken{Id: kept.GetId()})
		_ = sending.CloseWithError(errors.New("the caller stopped sending"))
	}()
	f.app.APIHandler().ServeHTTP(w, r)
	calls := f.tokenCalls()
	if w.Code != http.StatusUnauthorized || len(calls) != 1 || calls[0].GetOutcome() != "unauthenticated" {
		t.Fatalf("answered %d, recorded %v; want 401, unauthenticated", w.Code, calls)
	}
}

// A stream whose subscription fails is recorded as the refusal it got.
func TestAStreamThatCannotStartIsRecordedSo(t *testing.T) {
	f := newFixture(t)
	_, kept := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(errTokenRevoked)
	w := httptest.NewRecorder()
	if got := f.app.eventStream(ctx, w, kept, f.app.scopeNodes(kept.GetScope()), eventCursor{}); got != "unauthenticated" || w.Code != http.StatusUnauthorized {
		t.Fatalf("answered %d, outcome %q; want 401, unauthenticated", w.Code, got)
	}
}

// A token changes a session's permission with the revision session.list
// answers it at, as a device does; one taken before another change is
// refused as stale, not let overwrite it.
func TestATokenChangesAPermissionAtTheRevisionItRead(t *testing.T) {
	f := newFixture(t)
	_, id := f.tempProject()
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	listed := func() map[string]any {
		t.Helper()
		code, got := f.api(loopback, token, "session.list", "{}")
		if code != http.StatusOK {
			t.Fatalf("session.list: %d %v", code, got)
		}
		for _, s := range got["sessions"].([]any) {
			if row := s.(map[string]any); row["id"] == id {
				return row
			}
		}
		t.Fatalf("session %s not listed: %v", id, got)
		return nil
	}
	update := func(level string, revision any) (int, map[string]any) {
		b, _ := json.Marshal(map[string]any{"session": id, "permission": level, "permissionRevision": revision})
		return f.api(loopback, token, "session.update", string(b))
	}
	read := listed()["permissionRevision"]
	if code, got := update("full", read); code != http.StatusOK {
		t.Fatalf("at the revision read: %d %v", code, got)
	}
	if row := listed(); row["permission"] != "full" || row["permissionRevision"] == read {
		t.Fatalf("after the change: %v", row)
	}
	if code, got := update("ask", read); code != http.StatusUnprocessableEntity || got["code"] != "stale" {
		t.Fatalf("at a revision since changed: %d %v", code, got)
	}
	if listed()["permission"] != "full" {
		t.Fatal("a stale change overwrote the permission")
	}
}

func TestCompactShortcutRequiresControl(t *testing.T) {
	f, g := newCompactFixture(t)
	message, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MESSAGE, networkScope(), time.Hour)
	for _, text := range []string{"/compact", "  /compact  ", "/compact retain decisions"} {
		if code, out := f.api(loopback, message, "session.send", `{"session":"`+sid+`","text":"`+text+`"}`); code != 403 || out["code"] != "forbidden" {
			t.Fatalf("%q: %d %v", text, code, out)
		}
	}
	control, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	if code, out := f.api(loopback, control, "session.send", `{"session":"`+sid+`","text":"/compact"}`); code != 200 {
		t.Fatalf("control: %d %v", code, out)
	}
	f.started("compact")
	g.release <- nil
	f.waitIdle(sid)
	if g.calls.Load() != 1 {
		t.Fatalf("compactions: %d", g.calls.Load())
	}
}

func TestOwnerCallsStayOffTheTokenAPI(t *testing.T) {
	// Each MCP request rebuilds the tool catalogue, slow under the race detector.
	was := fixtureLife
	fixtureLife = time.Minute
	t.Cleanup(func() { fixtureLife = was })
	f := newFixture(t)
	token, msg := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MANAGE, networkScope(), time.Hour)
	if code, _ := f.api(loopback, token, "session.list", "{}"); code != http.StatusOK {
		t.Fatalf("token control request: %d", code)
	}
	denied := func(method, tool string) {
		t.Helper()
		code, out := f.api(loopback, token, method, "{}")
		if code != http.StatusNotFound || out["code"] != "not_found" || out["message"] != "no such method for tokens" {
			t.Errorf("%s: %d %v", method, code, out)
		}
		w := f.mcp(loopback, token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+tool+`","arguments":{}}}`)
		var resp struct {
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &resp) != nil || !resp.Result.IsError || len(resp.Result.Content) != 1 || resp.Result.Content[0].Text != "no tool "+tool+" for this token" {
			t.Errorf("%s: unexpected MCP response %d", tool, w.Code)
		}
	}
	// Keep owner operations pinned even if their catalogue entries change.
	for _, name := range []string{"token.create", "token.revoke", "tokens", "network.rename", "device.invite", "exit.offer", "node.setLanApi", "call", "TOKEN.CREATE"} {
		denied(name, api.ToolName(name))
	}
	for _, m := range api.Node.Methods() {
		if !m.Callers.Has(api.ByToken) {
			denied(m.Name, m.Tool())
		}
		if !m.Callers.Has(api.ByDevice) || methodPeers(m)&state.Local == 0 {
			continue
		}
		kind := state.KindQuery
		if m.Kind == apppb.MethodKind_METHOD_KIND_COMMAND {
			kind = state.KindCommand
		}
		req := state.AuthRequest{Name: m.Name, Kind: kind, Peer: peerOf(1, keywire.RoleMember)}
		if err := f.app.Authorize(f.ctx, req); err != nil {
			t.Errorf("device denied %s: %v", m.Name, err)
		}
		if !m.Callers.Has(api.ByToken) {
			req.Peer = keywire.Peer{Key: tokenPeerKey(msg.GetId())}
			if err := f.app.Authorize(withToken(f.ctx, msg), req); err == nil {
				t.Errorf("token allowed %s", m.Name)
			}
		}
		if !m.Callers.Has(api.ByGuest) {
			req.Peer = peerOf(2, keywire.RoleGuest)
			if err := f.app.Authorize(f.ctx, req); err == nil {
				t.Errorf("guest allowed %s", m.Name)
			}
		}
	}
}

func TestAPITokenSelf(t *testing.T) {
	f := newFixture(t)
	token, msg := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), 2*time.Hour)

	code, out := f.api(loopback, token, "token.self", "{}")
	if code != http.StatusOK {
		t.Fatalf("token.self: %d %v", code, out)
	}
	if out["id"] != msg.GetId() || out["name"] != msg.GetName() || out["level"] != "TOKEN_LEVEL_READ" {
		t.Fatalf("unexpected token.self identity/level: %v", out)
	}
	if _, leaked := out["createdBy"]; leaked {
		t.Fatalf("token.self must not expose createdBy: %v", out)
	}
	if out["expiresMs"] == nil || out["createdMs"] == nil || out["scope"] == nil {
		t.Fatalf("token.self missing lifetime or scope: %v", out)
	}
	if _, used := out["lastUsedMs"]; used {
		t.Fatalf("unused token should not report lastUsedMs: %v", out)
	}

	// Self-introspection is audited, but does not refresh lastUsedMs.
	calls := f.tokenCalls()
	if len(calls) != 1 || calls[0].GetMethod() != "token.self" || calls[0].GetOutcome() != "ok" {
		t.Fatalf("token-calls after token.self = %v", calls)
	}
	code, second := f.api(loopback, token, "token.self", "{}")
	if code != http.StatusOK {
		t.Fatalf("second token.self: %d %v", code, second)
	}
	if _, used := second["lastUsedMs"]; used {
		t.Fatalf("token.self should not have updated lastUsedMs: %v", second)
	}

	// A real API call updates lastUsedMs, which a subsequent token.self reflects.
	if code, _ := f.api(loopback, token, "session.list", "{}"); code != http.StatusOK {
		t.Fatalf("session.list: %d", code)
	}
	code, after := f.api(loopback, token, "token.self", "{}")
	if code != http.StatusOK || after["lastUsedMs"] == nil {
		t.Fatalf("token.self after business call: %d %v", code, after)
	}

	// Revoking the token immediately rejects token.self.
	f.must("token.revoke", &apppb.RevokeToken{Id: msg.GetId()})
	if code, _ := f.api(loopback, token, "token.self", "{}"); code != http.StatusUnauthorized {
		t.Fatalf("token.self after revoke = %d, want 401", code)
	}
}
