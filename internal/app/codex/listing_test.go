package codex

import (
	"encoding/json"
	"errors"
	"testing"
)

// A list of a thread's turns answered after a notification newer than it
// neither replaces the turn that one named nor brings back one it ended.
func TestAListOlderThanANotificationDoesNotReplaceIt(t *testing.T) {
	const thread = `"threadId":"t"`
	for name, tc := range map[string]struct {
		// before came before the list was asked for, during while it was.
		before, during string
		status, want   string
		err            error
	}{
		"started": {during: `{"method":"turn/started","params":{` + thread + `,"turn":{"id":"new"}}}`,
			status: "active", want: "new", err: errUnnamed},
		"started before": {before: `{"method":"turn/started","params":{` + thread + `,"turn":{"id":"new"}}}`,
			status: "active", want: "new", err: errUnnamed},
		"completed": {during: `{"method":"turn/completed","params":{` + thread + `,"turn":{"id":"old"}}}`,
			status: "idle"},
		"completed, at systemError": {during: `{"method":"turn/completed","params":{` + thread + `,"turn":{"id":"old"}}}`,
			status: "systemError"},
		"completed, known": {before: `{"method":"turn/started","params":{` + thread + `,"turn":{"id":"old"}}}`,
			during: `{"method":"turn/completed","params":{` + thread + `,"turn":{"id":"old"}}}`, status: "idle"},
		"idle": {during: `{"method":"thread/status/changed","params":{` + thread + `,"status":{"type":"idle"}}}`,
			status: "idle"},
	} {
		t.Run(name, func(t *testing.T) {
			w := &pipe{in: make(chan []byte), out: make(chan []byte, 8), done: make(chan struct{})}
			r := newRPC(w)
			defer r.close()
			if tc.before != "" {
				_, changed := r.activeTurn("t")
				w.in <- []byte(tc.before)
				<-changed
			}
			found := make(chan error, 1)
			go func() {
				_, err := findActive(ctx(t), r, "t")
				found <- err
			}()
			for {
				var asked []byte
				select {
				case err := <-found:
					if turn, _ := r.activeTurn("t"); turn != tc.want || !errors.Is(err, tc.err) {
						t.Fatalf("running %q, %v", turn, err)
					}
					return
				case asked = <-w.out:
				}
				var m message
				if err := json.Unmarshal(asked, &m); err != nil {
					t.Fatal(err)
				}
				result := `{"thread":{"id":"t","status":{"type":"` + tc.status + `"}}}`
				if m.Method == "thread/turns/list" {
					if tc.during != "" {
						w.in <- []byte(tc.during)
					}
					result = `{"data":[{"id":"old","status":"inProgress"}]}`
				}
				w.in <- []byte(`{"id":` + string(m.ID) + `,"result":` + result + `}`)
			}
		})
	}
}

// A turn told to have ended says nothing of another the thread runs.
func TestATurnEndingDoesNotHideAnotherRunning(t *testing.T) {
	const (
		completedA = `{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"A"}}}`
		startedB   = `{"method":"turn/started","params":{"threadId":"t","turn":{"id":"B"}}}`
		active     = `{"method":"thread/status/changed","params":{"threadId":"t","status":{"type":"active","activeFlags":[]}}}`
	)
	type list struct {
		during []string
		last   string
	}
	for name, lists := range map[string][]list{
		"listed": {{[]string{completedA}, `{"id":"B","status":"inProgress"}`}, {nil, `{"id":"B","status":"inProgress"}`}},
		"not started yet": {{[]string{completedA, active}, `{"id":"A","status":"completed"}`},
			{[]string{startedB}, `{"id":"B","status":"inProgress"}`}},
	} {
		t.Run(name, func(t *testing.T) {
			w := &pipe{in: make(chan []byte), out: make(chan []byte, 8), done: make(chan struct{})}
			r := newRPC(w)
			defer r.close()
			found := make(chan error, 1)
			go func() {
				_, err := findActive(ctx(t), r, "t")
				found <- err
			}()
			for {
				var asked []byte
				select {
				case err := <-found:
					if turn, _ := r.activeTurn("t"); turn != "B" || err != nil {
						t.Fatalf("running %q, %v", turn, err)
					}
					return
				case asked = <-w.out:
				}
				var m message
				if err := json.Unmarshal(asked, &m); err != nil {
					t.Fatal(err)
				}
				result := `{"thread":{"id":"t","status":{"type":"active","activeFlags":[]}}}`
				if m.Method == "thread/turns/list" {
					if len(lists) == 0 {
						t.Fatal("asked again after B was listed")
					}
					for _, told := range lists[0].during {
						w.in <- []byte(told)
					}
					result, lists = `{"data":[`+lists[0].last+`]}`, lists[1:]
				}
				w.in <- []byte(`{"id":` + string(m.ID) + `,"result":` + result + `}`)
			}
		})
	}
}

// A turn listed takes the place only of the one named as replaced, and only
// where nothing was told of the thread since the list was asked for.
func TestATurnListedReplacesOnlyTheOneNamed(t *testing.T) {
	const thread = `"threadId":"t"`
	for name, tc := range map[string]struct {
		replaced, told string
		full           bool
		want           string
	}{
		"named":   {replaced: "known", want: "listed"},
		"another": {replaced: "else", want: "known"},
		"none":    {want: "known"},
		"started since": {replaced: "known", want: "new",
			told: `{"method":"turn/started","params":{` + thread + `,"turn":{"id":"new"}}}`},
		"known ended since": {replaced: "known",
			told: `{"method":"turn/completed","params":{` + thread + `,"turn":{"id":"known"}}}`},
		"overflowed": {replaced: "known", full: true, want: "known"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRPC(&pipe{in: make(chan []byte), out: make(chan []byte), done: make(chan struct{})})
			defer r.close()
			r.setActive("t", "known")
			w := r.watch("t")
			defer r.unwatch(w)
			r.current(w)
			if tc.told != "" {
				var m message
				if err := json.Unmarshal([]byte(tc.told), &m); err != nil {
					t.Fatal(err)
				}
				r.route(m)
			}
			if tc.full {
				r.mu.Lock()
				r.activeOverflow = true
				r.mu.Unlock()
			}
			recorded := r.setListed(w, "listed", tc.replaced)
			if turn, _ := r.activeTurn("t"); turn != tc.want || recorded != (tc.want == "listed") {
				t.Fatalf("running %q, recorded %v", turn, recorded)
			}
		})
	}
}

func TestOnlyAThreadSaidToRestRunsNoTurn(t *testing.T) {
	for status, want := range map[string]string{
		`{"type":"idle"}`:                    "",
		`{"type":"notLoaded"}`:               "",
		`{"type":"active","activeFlags":[]}`: "turn",
		`{"type":"systemError"}`:             "turn",
		`{"type":"synthetic"}`:               "turn",
		`{}`:                                 "turn",
		`null`:                               "turn",
	} {
		w := &pipe{in: make(chan []byte), out: make(chan []byte), done: make(chan struct{})}
		r := newRPC(w)
		r.route(message{Method: "turn/started", Params: []byte(`{"threadId":"t","turn":{"id":"turn"}}`)})
		r.route(message{Method: "thread/status/changed", Params: []byte(`{"threadId":"t","status":` + status + `}`)})
		if turn, _ := r.activeTurn("t"); turn != want {
			t.Errorf("after %s: running %q", status, turn)
		}
		r.close()
	}
}
