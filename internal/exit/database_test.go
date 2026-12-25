package exit

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

const privateTurnText = "synthetic-private-prompt-output-tool-7fc290"

type recordEngine struct {
	err     error
	refusal bool
}

func (e recordEngine) Engine(string) bridge.Engine                    { return e }
func (e recordEngine) Offered() []Offered                             { return nil }
func (e recordEngine) Available(context.Context, string) (bool, bool) { return true, true }
func (e recordEngine) Release(context.Context, string, bool) error    { return nil }
func (e recordEngine) BridgeLimits(string, *bridge.Provider) func(context.Context, []*apppb.LimitWindow) error {
	return nil
}
func (e recordEngine) Plans(context.Context, []string) []*apppb.ProviderLimits { return nil }
func (e recordEngine) Serve(_ context.Context, _ bridge.BridgeCaller, _ *bridge.Provider, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	if turn.System != privateTurnText {
		return errors.New("missing synthetic prompt")
	}
	if e.err != nil {
		return e.err
	}
	if e.refusal {
		return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED, Reason: apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_MODEL_NOT_OFFERED, Message: privateTurnText}}})
	}
	for _, ev := range []*apppb.BridgeEvent{
		{Kind: &apppb.BridgeEvent_Text{Text: privateTurnText}},
		{Kind: &apppb.BridgeEvent_Usage{Usage: &apppb.BridgeUsage{Input: 12, Output: 7, CacheRead: 3, CacheWrite: 2, ContextWindow: 200000}}},
		{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: apppb.BridgeStopReason_BRIDGE_STOP_REASON_END}}},
	} {
		if err := send(ev); err != nil {
			return err
		}
	}
	return nil
}

type recordChannel struct{ request []byte }

func (c *recordChannel) Recv(context.Context) ([]byte, error) {
	if c.request == nil {
		return nil, io.EOF
	}
	b := c.request
	c.request = nil
	return b, nil
}
func (*recordChannel) Send(context.Context, []byte) error { return nil }
func (*recordChannel) Close() error                       { return nil }

func TestRecordedTurnsSurviveWithoutBodies(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "exit.db")
	db, err := OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := OpenHost(dir)
	if err != nil {
		t.Fatal(err)
	}
	caller := [32]byte{9}
	g := &apppb.ExitGrant{Id: make([]byte, 16), Label: "synthetic", Entries: []*apppb.ExitEntry{{Agent: "gate"}}, ExpiresMs: NoExpiry, Caller: caller[:]}
	g.Id[0] = 1
	h.records[hex.EncodeToString(g.Id)] = &hostGrant{Grant: g, Spent: true}
	peer := keywire.Peer{Role: keywire.RoleGuest, Key: keywire.Key(caller), Guest: &keywire.GuestPeer{Anonymous: true, Share: [16]byte(g.Id), Grant: []byte(GrantMarker)}}
	rejected := peer
	rejected.Key = keywire.Key{8}
	if label := h.GrantLabel(rejected); label != "" {
		t.Fatalf("grant label disclosed to another caller: %q", label)
	}

	for i, e := range []recordEngine{{}, {refusal: true}, {err: context.Canceled}, {err: errors.New(privateTurnText)}} {
		h.Server = Server{Grants: h, Engines: e, Limits: e, Database: db}
		payload, _ := proto.Marshal(&apppb.EngineOpen{Agent: "gate"})
		turn, _ := proto.Marshal(&apppb.BridgeTurn{System: privateTurnText, Tools: []*apppb.BridgeTool{{Description: privateTurnText}}})
		_ = h.Server.ServeRemote(t.Context(), peer, payload, &recordChannel{request: append(binary.AppendUvarint(nil, uint64(len(turn))), turn...)})
		// A turn whose requester's side ended goes on, and is recorded
		// when it ends: wait for it, to keep the records in order.
		for deadline := time.Now().Add(5 * time.Second); ; {
			var n int
			if err := db.db.QueryRow(`SELECT coalesce(sum(requests),0) FROM hourly`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n > i || time.Now().After(deadline) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	var sums [7]int
	if err = db.db.QueryRow(`SELECT sum(completed),sum(refused),sum(cancelled),sum(failed),sum(model_rejected),sum(input),sum(output) FROM hourly WHERE grant_id=?`, hex.EncodeToString(g.Id)).Scan(&sums[0], &sums[1], &sums[2], &sums[3], &sums[4], &sums[5], &sums[6]); err != nil || sums != [7]int{1, 1, 1, 1, 1, 12, 7} {
		t.Fatalf("totals %v: %v", sums, err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(path + "*")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte(privateTurnText)) {
			t.Fatal("bridge body reached database")
		}
	}
	if g.Turns != 4 || g.InputTokens != 12 || g.OutputTokens != 7 {
		t.Fatalf("grant totals = %v", g)
	}
}

func TestHistoryPrunesAgeAndCount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exit.db")
	db, err := OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	now := time.Now()
	r := &turnRecord{outcome: "completed"}
	for i := 26; i >= 0; i-- {
		end := now.Add(-time.Duration(i) * time.Hour)
		if err = db.insertTurn(r, end); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	var oldest int64
	if err = db.db.QueryRow(`SELECT count(*),min(utc_hour) FROM hourly`).Scan(&n, &oldest); err != nil {
		t.Fatal(err)
	}
	if n != 25 || oldest != now.Unix()/3600-24 {
		t.Fatalf("retention = %d %d", n, oldest)
	}
	if _, err = db.db.Exec(`PRAGMA user_version=3`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if reopened, err := OpenDatabase(path); err == nil {
		_ = reopened.Close()
		t.Fatal("newer schema was accepted")
	}
}

func TestCheckpointNegotiationIsNotRecordedAsAnAnswer(t *testing.T) {
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "exit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	r := &turnRecord{outcome: "failed"}
	r.event(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_NativeNeeded{NativeNeeded: &apppb.BridgeNativeNeeded{}}})
	db.finish(r, nil)
	var count int
	if err := db.db.QueryRow("SELECT coalesce(sum(requests),0) FROM hourly").Scan(&count); err != nil || count != 0 {
		t.Fatalf("checkpoint-only answers: %d %v", count, err)
	}
}

func TestHourlyUpgradeAndInterruptedCleanup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exit.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	hour := time.Now().Unix() / 3600
	_, err = old.Exec(`CREATE TABLE turns(grant_id,ended_ms,input,output,cache_read,cache_write,reasoning,outcome,error_reason,model);
 PRAGMA user_version=1;`)
	if err != nil {
		t.Fatal(err)
	}
	for _, age := range []int64{1, 1, 26} {
		if _, err = old.Exec(`INSERT INTO turns VALUES('g',?,1,2,3,4,NULL,'refused',?,?)`, (hour-age)*3600000, modelRejected, privateTurnText); err != nil {
			t.Fatal(err)
		}
	}
	if err = old.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	var count, rejected, cache int
	if err = db.db.QueryRow("SELECT sum(requests),sum(model_rejected),sum(cache_write) FROM hourly").Scan(&count, &rejected, &cache); err != nil || count != 2 || rejected != 2 || cache != 8 {
		t.Fatalf("upgrade %d %d %d %v", count, rejected, cache, err)
	}
	if _, err = db.db.Exec("PRAGMA busy_timeout=1; INSERT INTO cleanup_pending VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	reader, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := reader.Query("SELECT * FROM cleanup_pending")
	if err != nil || !rows.Next() {
		t.Fatal("reader did not pin WAL")
	}
	if _, err = db.db.Exec("UPDATE hourly SET input=3"); err != nil {
		t.Fatal(err)
	}
	if finishCleanup(db.db) == nil {
		t.Fatal("busy checkpoint accepted")
	}
	_ = rows.Close()
	_ = reader.Close()
	if err = db.db.QueryRow("SELECT count(*) FROM cleanup_pending").Scan(&count); err != nil || count != 1 {
		t.Fatal("cleanup not pending")
	}
	_ = db.Close()
	db, err = OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.db.QueryRow("SELECT count(*) FROM cleanup_pending").Scan(&count); err != nil || count != 0 {
		t.Fatal("cleanup not retried")
	}
	_ = db.Close()
	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte(privateTurnText)) {
		t.Fatal("retained old turn")
	}
}

func TestDatabaseFilesTightenedOnOpen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("modes are POSIX")
	}
	path := filepath.Join(t.TempDir(), "exit.db")
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.WriteFile(name, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(name, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	db, err := OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		if st, err := os.Stat(name); err == nil && st.Mode().Perm() != 0o600 {
			t.Fatalf("%s left %v", filepath.Base(name), st.Mode().Perm())
		}
	}
}
