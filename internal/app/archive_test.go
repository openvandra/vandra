package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestArchiveReviewedBindsBothPhasesToListedIDs(t *testing.T) {
	f := newFixture(t)
	create(f)
	dir := f.session(sid).Cwd
	child := f.childAtRest(sid, dir)
	grandchild := f.childAtRest(child, dir)
	f.must("session.send", send("work"))
	f.started("work")
	const command = "session.archiveReviewed"
	m := &apppb.ArchiveReviewed{SessionId: sid, CancelOnly: true, Descendants: []string{child, child}}
	f.reject(codeHasDescendants, command, m)
	if f.session(sid).State != apppb.SessionState_SESSION_STATE_RUNNING {
		t.Fatal("stale preview cancelled work")
	}
	m.Descendants = []string{grandchild, child}
	f.must(command, m)
	f.waitIdle(sid)
	busy := f.childRequest(sid, dir)
	f.must("session.create", busy)
	f.started("work")
	m.CancelOnly = false
	f.reject(codeHasDescendants, command, m)
	if f.session(sid).Unlisted || f.session(child).Unlisted {
		t.Fatal("stale preview archived sessions")
	}
	m.Descendants = append(m.Descendants, busy.Id)
	f.must(command, m)
	if !f.session(sid).Unlisted || !f.session(child).Unlisted || !f.session(grandchild).Unlisted || f.session(busy.Id).Unlisted {
		t.Fatal("expected only the reviewed idle sessions to be archived")
	}
	f.agent.release <- nil
	f.waitIdle(busy.Id)
}

func TestArchiveLeafChecksBeforeCancelAndAgainBeforeArchive(t *testing.T) {
	f := newFixture(t)
	create(f)
	dir := f.session(sid).Cwd
	child := f.childAtRest(sid, dir)
	f.must("session.send", send("work"))
	f.started("work")
	stop := &apppb.ArchiveLeaf{SessionId: sid, CancelOnly: true}
	f.reject(codeHasDescendants, "session.archiveLeaf", stop)
	if f.session(sid).State != apppb.SessionState_SESSION_STATE_RUNNING || f.session(child).Unlisted {
		t.Fatal("refused archive stopped the parent or hid a child")
	}
	f.must("session.archive", &apppb.ArchiveSession{SessionId: child})
	f.must("session.archiveLeaf", stop)
	f.waitIdle(sid)
	if f.session(sid).Unlisted {
		t.Fatal("cancel alone archived the parent")
	}
	f.must("session.unarchive", &apppb.UnarchiveSession{SessionId: child})
	archive := &apppb.ArchiveLeaf{SessionId: sid}
	f.reject(codeHasDescendants, "session.archiveLeaf", archive)
	f.must("session.archive", &apppb.ArchiveSession{SessionId: child})
	f.must("session.archiveLeaf", archive)
	if !f.session(sid).Unlisted {
		t.Fatal("idle leaf was not archived")
	}
}

func TestArchiveLeafDoesNotCancelBeforeBackgroundRefusal(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("work"))
	f.started("work")
	f.edit(sid, func(s *apppb.Session) {
		s.Background = []*apppb.BackgroundTask{{Task: "monitor", Call: "monitor"}}
	})
	f.reject(codeNotIdle, "session.archiveLeaf", &apppb.ArchiveLeaf{SessionId: sid, CancelOnly: true})
	if f.session(sid).State != apppb.SessionState_SESSION_STATE_RUNNING {
		t.Fatal("background refusal cancelled the current turn")
	}
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestArchiveDeviceRefusalFitsWire(t *testing.T) {
	f := newFixture(t)
	create(f)
	child := f.childAtRest(sid, f.session(sid).Cwd)
	title := strings.Repeat("€", 66)
	f.must("session.update", &apppb.UpdateSession{SessionId: child, Title: &title})
	err := f.do("session.archive", &apppb.ArchiveSession{SessionId: sid})
	_, code, msg := apiFailure(err)
	if code != codeHasDescendants || len(msg) > 256 || !utf8.ValidString(msg) || !strings.Contains(msg, child) {
		t.Fatalf("invalid device refusal: %v", err)
	}
}

// startedChild starts a child of sidA on prompt and returns its id.
func (f *fixture) startedChild(prompt string, wait int) string {
	f.t.Helper()
	got := f.call(sidA, "session_create", map[string]any{"prompt": prompt, "wait_seconds": wait})
	p, err := uri.Parse(got["session"].(string))
	if err != nil {
		f.t.Fatal(err)
	}
	return p.Session.String()
}

// recorded gives sessions the agent's record that archiving needs.
func (f *fixture) recorded(ids ...string) {
	f.t.Helper()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		for _, id := range ids {
			s, err := loadSession(tx, id)
			if err != nil {
				return err
			}
			s.Native = "n-" + id
			if err := saveSession(tx, s); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		f.t.Fatal(err)
	}
}

// A session archives those it started at once, and others only as the
// user lets it.
func TestArchiveOnlyWhatYouStarted(t *testing.T) {
	f, _ := newMessagingFixture(t)
	child := f.startedChild("review", 4)
	f.waitIdle(child)
	f.recorded(child)
	ref := f.app.sessionURI(child)
	if _, said := f.consent(sidB, `call session_archive {"session":"`+ref+`"}`, consentDeny); !strings.Contains(said, "refused (declined)") {
		t.Fatalf("B said %q", said)
	}
	if f.session(child).GetUnlisted() {
		t.Fatal("a declined archive archived it")
	}
	if got := f.call(sidA, "session_archive", map[string]any{"session": ref}); got["status"] != "archived" || len(got["cascaded"].([]any)) != 0 {
		t.Fatalf("archive: %v", got)
	}
	if !f.session(child).GetUnlisted() {
		t.Fatal("not archived")
	}
}

// Archiving a session archives those it started that are at rest; one at
// work stays listed.
func TestArchivingTakesWhatASessionStarted(t *testing.T) {
	f, _ := newMessagingFixture(t)
	done := f.startedChild("review", 4)
	f.waitIdle(done)
	working := f.startedChild("hold", 0)
	for f.session(working).GetState() == apppb.SessionState_SESSION_STATE_IDLE {
	}
	f.waitIdle(sidA)
	f.recorded(sidA, done, working)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	args := map[string]any{"session": sidA}
	if failed, got := f.mcpCall(token, "session_archive", args); !failed || !strings.Contains(got, "has_descendants") ||
		!strings.Contains(got, done) || !strings.Contains(got, working) || !strings.Contains(got, f.session(done).Title) {
		t.Fatalf("missing descendants: %s", got)
	}
	if f.session(sidA).Unlisted || f.session(done).Unlisted {
		t.Fatal("a refused archive changed the tree")
	}
	args["cascade"] = true
	failed, got := f.mcpCall(token, "session_archive", args)
	var out apppb.ArchiveResult
	if failed || json.Unmarshal([]byte(got), &out) != nil || out.Status != "archived" || len(out.Cascaded) != 1 ||
		out.Cascaded[0].Id != done || out.Cascaded[0].Title != f.session(done).Title {
		t.Fatalf("unexpected archive result: %s", got)
	}
	if !f.session(sidA).GetUnlisted() || !f.session(done).GetUnlisted() {
		t.Fatal("not archived with what it started")
	}
	if f.session(working).GetUnlisted() {
		t.Fatal("a working child was archived")
	}
	if f.session(sidB).GetUnlisted() {
		t.Fatal("another session was archived")
	}
}

func TestArchiveRemoteTree(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	child := two.startedChild("review", 4)
	two.waitIdle(child)
	two.waitIdle(sidA)
	two.must("session.update", &apppb.UpdateSession{SessionId: child, Title: proto.String("Reviewer")})
	leaf := two.startedChild("report", 4)
	two.waitIdle(leaf)
	two.waitIdle(sidA)
	two.must("session.update", &apppb.UpdateSession{SessionId: leaf, Parent: proto.String(two.app.sessionURI(child)), Title: proto.String("Report")})
	target := two.app.sessionURI(sidA)
	_, said := one.consent(sidB, `call session_archive {"session":"`+target+`"}`, consentAllow)
	for _, want := range []string{"has_descendants", child, "Reviewer", leaf, "Report"} {
		if !strings.Contains(said, want) {
			t.Fatalf("missing %q in %s", want, said)
		}
	}
	_, said = one.consent(sidB, `call session_archive {"session":"`+target+`","cascade":true}`, consentAllow)
	for _, want := range []string{"cascaded", child, "Reviewer", leaf, "Report"} {
		if !strings.Contains(said, want) {
			t.Fatalf("missing %q in %s", want, said)
		}
	}
	if !two.session(sidA).Unlisted || !two.session(child).Unlisted || !two.session(leaf).Unlisted || one.session(sidA).Unlisted {
		t.Fatal("archived the wrong tree")
	}
}

func TestArchiveDoesNotFollowRemoteStarts(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	got := one.call(sidA, "session_create", map[string]any{
		"prompt": "review", "node": "two", "cwd": realDir(t.TempDir()), "wait_seconds": 4,
	})
	remote, err := uri.Parse(got["session"].(string))
	if err != nil {
		t.Fatal(err)
	}
	id := remote.Session.String()
	one.waitIdle(sidA)
	two.waitIdle(id)
	one.must("session.archive", &apppb.ArchiveSession{SessionId: sidA, Cascade: true})
	if !one.session(sidA).Unlisted || two.session(id).Unlisted {
		t.Fatal("the remote session must remain independent")
	}
}

// tried has session id's agent make one call, and says what it said.
func (f *fixture) tried(id, tool string, args any) string {
	f.t.Helper()
	b, _ := json.Marshal(args)
	f.send(id, "call "+tool+" "+string(b))
	f.waitIdle(id)
	return f.said(id)
}

// mcpCall calls tool through /mcp with token, and says whether the tool
// answered an error, and what it answered.
func (f *fixture) mcpCall(token, tool string, args any) (bool, string) {
	f.t.Helper()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	w := f.mcp(loopback, token, string(b))
	var out struct {
		Result struct {
			Content []struct{ Text string }
			IsError bool
		}
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Result.Content) != 1 {
		f.t.Fatalf("%s: %d %s", tool, w.Code, w.Body)
	}
	return out.Result.IsError, out.Result.Content[0].Text
}

// A session at work, or with a message about to start one, is not
// archived: every way in says not_idle, none answers an empty success.
// At rest, an archive by a bare id over MCP holds; one of no session
// says not_found.
func TestArchivingAWorkingSessionIsRefusedOnEveryPath(t *testing.T) {
	f, c := newMessagingFixture(t)
	child := f.startedChild("hold", 0)
	for f.session(child).GetState() == apppb.SessionState_SESSION_STATE_IDLE {
	}
	f.waitIdle(sidA)
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	if said := f.tried(sidA, "session_archive", map[string]any{"session": f.app.sessionURI(child)}); !strings.Contains(said, codeNotIdle) {
		t.Fatalf("built-in tool: %q", said)
	}
	if code, got := f.api(loopback, token, "session.archive", `{"session":"`+child+`"}`); code == http.StatusOK || got["code"] != codeNotIdle {
		t.Fatalf("API: %d %v", code, got)
	}
	if isErr, got := f.mcpCall(token, "session_archive", map[string]any{"session": child}); !isErr || !strings.Contains(got, codeNotIdle) {
		t.Fatalf("MCP: %v %s", isErr, got)
	}
	f.reject(codeNotIdle, "session.archive", &apppb.ArchiveSession{SessionId: child})
	if f.session(child).GetUnlisted() {
		t.Fatal("a working session was archived")
	}
	c.hold <- struct{}{}
	f.waitIdle(child)

	// At rest, but with a message queued to start: archived, it would
	// start and list the session again.
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, child)
		if err != nil {
			return err
		}
		if err := q.add(&apppb.QueuedMessage{Text: "next"}, false, false, f.app.queueRoom()); err != nil {
			return err
		}
		return q.save()
	}); err != nil {
		t.Fatal(err)
	}
	if isErr, got := f.mcpCall(token, "session_archive", map[string]any{"session": child}); !isErr || !strings.Contains(got, codeNotIdle) {
		t.Fatalf("MCP with a message queued: %v %s", isErr, got)
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, child)
		if err != nil {
			return err
		}
		q.index.Paused = true
		return q.save()
	}); err != nil {
		t.Fatal(err)
	}

	if isErr, got := f.mcpCall(token, "session_archive", map[string]any{"session": child}); isErr {
		t.Fatalf("MCP at rest: %s", got)
	}
	if !f.session(child).GetUnlisted() {
		t.Fatal("MCP answered success and the session stayed listed")
	}
	if isErr, got := f.mcpCall(token, "session_archive", map[string]any{"session": "zzzzzzzzzzzzzzzzzzzzzzzzzz"}); !isErr || !strings.Contains(got, "not_found") {
		t.Fatalf("MCP of no session: %v %s", isErr, got)
	}
}

// A message for an archived session is refused, as archived, by every
// way an agent or a token sends one; the session stays archived. The
// person writing in it on a device lists it again
// (TestClosedSessionsAreListedAgainWhenSentTo).
func TestAnArchivedSessionRefusesMessages(t *testing.T) {
	f, _ := newMessagingFixture(t)
	child := f.startedChild("review", 4)
	f.waitIdle(child)
	f.waitIdle(sidA)
	f.must("session.archive", &apppb.ArchiveSession{SessionId: child})
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	if said := f.tried(sidA, "message_send", map[string]any{"reply": true, "to": f.app.sessionURI(child), "text": "again", "wait_seconds": 4}); !strings.Contains(said, codeArchived) {
		t.Fatalf("built-in tool: %q", said)
	}
	if code, got := f.api(loopback, token, "session.send", `{"session":"`+child+`","text":"again"}`); code == http.StatusOK || got["code"] != codeArchived {
		t.Fatalf("API: %d %v", code, got)
	}
	if isErr, got := f.mcpCall(token, "session_send", map[string]any{"session": child, "text": "again"}); !isErr || !strings.Contains(got, codeArchived) {
		t.Fatalf("MCP: %v %s", isErr, got)
	}
	if s := f.session(child); !s.GetUnlisted() || s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
		t.Fatalf("a refused message revived it: unlisted %v, %v", s.GetUnlisted(), s.GetState())
	}
}

// A session unarchives what it started at once and others only as the
// user lets it; a token only within its scope; each way answers the same
// codes, and an unarchived session takes messages again.
func TestUnarchiveIsHeldAsArchiveIs(t *testing.T) {
	f, _ := newMessagingFixture(t)
	child := f.startedChild("review", 4)
	f.waitIdle(child)
	f.waitIdle(sidA)
	ref := f.app.sessionURI(child)
	archive := func() {
		t.Helper()
		f.must("session.archive", &apppb.ArchiveSession{SessionId: child})
		if !f.session(child).GetUnlisted() {
			t.Fatal("not archived")
		}
	}
	archive()
	discovered := f.call(sidB, "session_list", map[string]any{"scope": "node", "include_archived": true})
	found := false
	for _, value := range discovered["sessions"].([]any) {
		row := value.(map[string]any)
		if row["uri"] == ref && row["archived"] == true {
			ref = row["uri"].(string)
			found = true
		}
	}
	if !found {
		t.Fatalf("archived child not discoverable: %v", discovered)
	}
	if said := f.tried(sidA, "message_send", map[string]any{"to": ref, "text": "again"}); !strings.Contains(said, codeArchived) || !strings.Contains(said, "session_unarchive") {
		t.Fatalf("message to an archived child: %q", said)
	}
	if _, said := f.consent(sidB, `call session_unarchive {"session":"`+ref+`"}`, consentDeny); !strings.Contains(said, "refused (declined)") {
		t.Fatalf("B said %q", said)
	}
	if !f.session(child).GetUnlisted() {
		t.Fatal("a declined unarchive listed it")
	}
	if got := f.call(sidA, "session_unarchive", map[string]any{"session": ref}); got["status"] != "listed" || f.session(child).GetUnlisted() {
		t.Fatalf("built-in tool: %v", got)
	}
	if said := f.tried(sidA, "message_send", map[string]any{"to": ref, "text": "again"}); strings.Contains(said, "refused") {
		t.Fatalf("message after unarchive: %q", said)
	}
	f.waitIdle(child)
	f.waitIdle(sidA)

	archive()
	narrow, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{Kind: &apppb.TokenScope_Session{Session: sidA}}, time.Hour)
	if code, got := f.api(loopback, narrow, "session.unarchive", `{"session":"`+child+`"}`); code != http.StatusForbidden {
		t.Fatalf("API out of scope: %d %v", code, got)
	}
	if isErr, got := f.mcpCall(narrow, "session_unarchive", map[string]any{"session": child}); !isErr || !strings.Contains(got, "forbidden") {
		t.Fatalf("MCP out of scope: %v %s", isErr, got)
	}
	if !f.session(child).GetUnlisted() {
		t.Fatal("a refused unarchive listed it")
	}
	wide, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	if isErr, got := f.mcpCall(wide, "session_unarchive", map[string]any{"session": child}); isErr || f.session(child).GetUnlisted() {
		t.Fatalf("MCP by a bare id: %v %s", isErr, got)
	}
	archive()
	if code, got := f.api(loopback, wide, "session.unarchive", `{"session":"`+ref+`"}`); code != http.StatusOK || f.session(child).GetUnlisted() {
		t.Fatalf("API by uri: %d %v", code, got)
	}
	if isErr, got := f.mcpCall(wide, "session_unarchive", map[string]any{"session": "zzzzzzzzzzzzzzzzzzzzzzzzzz"}); !isErr || !strings.Contains(got, "not_found") {
		t.Fatalf("MCP of no session: %v %s", isErr, got)
	}
}

// A token archives a session only if its scope reaches every session the
// archive takes with it: one scoped to the parent may not archive the
// child the parent started.
func TestATokenArchivesOnlyWhatItsScopeReaches(t *testing.T) {
	f, _ := newMessagingFixture(t)
	child := f.startedChild("review", 4)
	f.waitIdle(child)
	f.waitIdle(sidA)
	f.recorded(sidA, child)
	narrow, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, &apppb.TokenScope{Kind: &apppb.TokenScope_Session{Session: sidA}}, time.Hour)
	title := "Private descendant"
	f.must("session.update", &apppb.UpdateSession{SessionId: child, Title: &title})
	for _, cascade := range []bool{false, true} {
		code, got := f.api(loopback, narrow, "session.archive", fmt.Sprintf(`{"session":%q,"cascade":%t}`, sidA, cascade))
		if code != http.StatusForbidden || strings.Contains(fmt.Sprint(got), child) || strings.Contains(fmt.Sprint(got), title) {
			t.Fatalf("archiving with its child out of scope: %d %v", code, got)
		}
	}
	if f.session(sidA).GetUnlisted() || f.session(child).GetUnlisted() {
		t.Fatal("a refused archive archived a session")
	}
	wide, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	if code, got := f.api(loopback, wide, "session.archive", `{"session":"`+sidA+`","cascade":true}`); code != http.StatusOK || got["cascaded"].([]any)[0].(map[string]any)["id"] != child {
		t.Fatalf("archiving within scope: %d %v", code, got)
	}
	if !f.session(sidA).GetUnlisted() || !f.session(child).GetUnlisted() {
		t.Fatal("an allowed archive left a session listed")
	}
}

// queued puts a message in session id's queue, paused or not, and says
// its id.
func (f *fixture) queued(id string, paused bool, waitingForSlot bool) int64 {
	f.t.Helper()
	m := &apppb.QueuedMessage{Text: "next"}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, id)
		if err != nil {
			return err
		}
		if err := q.add(m, false, false, f.app.queueRoom()); err != nil {
			return err
		}
		q.index.Paused, q.index.WaitingForSlot = paused, waitingForSlot
		return q.save()
	}); err != nil {
		f.t.Fatal(err)
	}
	return m.GetId()
}

// A token running what an archived session queued is refused as
// archived: running the queue would list the session again, which only
// the person, or an unarchive, does.
func TestATokenCannotRunAnArchivedSessionsQueue(t *testing.T) {
	f, _ := newMessagingFixture(t)
	id := f.queued(sidB, true, false)
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sidB})
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_MESSAGE, networkScope(), time.Hour)
	body, _ := json.Marshal(map[string]any{"session": sidB, "id": id, "run": true})
	if code, got := f.api(loopback, token, "queue.remove", string(body)); code == http.StatusOK || got["code"] != codeArchived {
		t.Fatalf("API: %d %v", code, got)
	}
	if s := f.session(sidB); !s.GetUnlisted() || s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
		t.Fatalf("a refused run woke it: unlisted %v, %v", s.GetUnlisted(), s.GetState())
	}
}

// Archiving a session leaves listed a session it started that waits for
// a slot: archived, the Node would start it once one freed.
func TestArchivingLeavesAChildWithWorkWaiting(t *testing.T) {
	f, _ := newMessagingFixture(t)
	child := f.startedChild("review", 4)
	f.waitIdle(child)
	f.waitIdle(sidA)
	f.queued(child, false, true)
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sidA, Cascade: true})
	if !f.session(sidA).GetUnlisted() {
		t.Fatal("the parent was not archived")
	}
	if f.session(child).GetUnlisted() {
		t.Fatal("a child waiting for a slot was archived with its parent")
	}
}

// The built-in tools take a session by its bare id as by its URI; an
// unknown id is not found.
func TestArchiveToolsTakeABareID(t *testing.T) {
	f, _ := newMessagingFixture(t)
	child := f.startedChild("review", 4)
	f.waitIdle(child)
	f.waitIdle(sidA)
	if got := f.call(sidA, "session_archive", map[string]any{"session": child}); got["status"] != "archived" || !f.session(child).GetUnlisted() {
		t.Fatalf("archive by id: %v", got)
	}
	if got := f.call(sidA, "session_unarchive", map[string]any{"session": child}); got["status"] != "listed" || f.session(child).GetUnlisted() {
		t.Fatalf("unarchive by id: %v", got)
	}
	unknown := uri.NewID().String()
	for _, tool := range []string{"session_archive", "session_unarchive"} {
		if said := f.tried(sidA, tool, map[string]any{"session": unknown}); !strings.Contains(said, "not_found") {
			t.Fatalf("%s of no session: %q", tool, said)
		}
	}
}

// A turn an archived session's agent begins on its own is not followed:
// following it would list the session again.
func TestAnArchivedSessionsWokenTurnIsNotFollowed(t *testing.T) {
	w := &archiveWaker{wakes: &wakes{}}
	f := newFixtureWith(t, func(g *gate) Agent { w.gate = g; return w })
	create(f)
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sid})
	w.mu.Lock()
	w.awake = true
	w.mu.Unlock()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		var procs *processAsk
		got, err := f.app.woken(tx, s, f.app.agent(s.GetAgent()), &procs, nil)
		if err == nil && got != nil {
			t.Error("followed a woken turn of an archived session")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if s := f.session(sid); !s.GetUnlisted() || s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
		t.Fatalf("woken: unlisted %v, %v", s.GetUnlisted(), s.GetState())
	}
}

// A session whose agent began a turn on its own, before the Node has
// followed it, is at work: it is not archived, alone or with its parent.
func TestAnAwakeSessionIsNotArchived(t *testing.T) {
	w := &archiveWaker{wakes: &wakes{}}
	f := newFixtureWith(t, func(g *gate) Agent { w.gate = g; return w })
	create(f)
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: otherSid, Title: "child", Cwd: f.t.TempDir()})
	f.must("session.update", &apppb.UpdateSession{SessionId: otherSid, Parent: proto.String(f.app.sessionURI(sid))})
	w.mu.Lock()
	w.awake, w.only = true, otherSid
	w.mu.Unlock()
	f.reject(codeNotIdle, "session.archive", &apppb.ArchiveSession{SessionId: otherSid})
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sid, Cascade: true})
	if !f.session(sid).GetUnlisted() || f.session(otherSid).GetUnlisted() {
		t.Fatal("an awake child was archived with its parent")
	}
}

// An archived session is refused as archived before anything else is
// said of it: not that its agent is gone, nor that it cannot compact.
func TestArchivedIsSaidFirst(t *testing.T) {
	f, _ := newMessagingFixture(t)
	f.edit(sidB, func(s *apppb.Session) {
		s.Unlisted = true
		s.Agent = "gone"
	})
	if said := f.tried(sidA, "message_send", map[string]any{"to": f.app.sessionURI(sidB), "text": "again"}); !strings.Contains(said, codeArchived) {
		t.Fatalf("message: %q", said)
	}
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
	for _, c := range []struct{ method, body string }{
		{"session.send", `{"session":"` + sidB + `","text":"again"}`},
		{"session.compact", `{"session":"` + sidB + `"}`},
	} {
		if code, got := f.api(loopback, token, c.method, c.body); got["code"] != codeArchived {
			t.Fatalf("%s: %d %v", c.method, code, got)
		}
	}
}
