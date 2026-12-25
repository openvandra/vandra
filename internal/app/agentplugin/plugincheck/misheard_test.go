package plugincheck

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// misheard stands between the Node and a plugin that is served soundly, and
// has it seem to have the fault in what it reads and writes.
func misheard(fault string, in io.Reader, out io.Writer) (io.Reader, io.Writer) {
	r, w := io.Pipe()
	m := &mishearing{fault: fault, to: w, out: out, calls: map[int64]string{}}
	go m.listen(in)
	return r, m
}

type mishearing struct {
	fault string
	to    io.Writer // the plugin
	turns int

	mu    sync.Mutex
	out   io.Writer // the Node
	calls map[int64]string
}

type frame struct {
	JSONRPC string         `json:"jsonrpc"`
	ID      *int64         `json:"id,omitempty"`
	Method  string         `json:"method,omitempty"`
	Params  map[string]any `json:"params,omitempty"`
}

func (m *mishearing) listen(in io.Reader) {
	lines := bufio.NewReader(in)
	for {
		line, err := lines.ReadBytes('\n')
		if err != nil {
			_ = m.to.(*io.PipeWriter).CloseWithError(err)
			return
		}
		var f frame
		if json.Unmarshal(line, &f) == nil && f.Method != "" {
			line = m.hear(f, line)
		}
		_, _ = m.to.Write(line)
	}
}

// hear is what the plugin is given for f, which came as line.
func (m *mishearing) hear(f frame, line []byte) []byte {
	if f.ID != nil {
		m.mu.Lock()
		m.calls[*f.ID] = f.Method
		m.mu.Unlock()
	}
	if field, ok := strings.CutPrefix(m.fault, f.Method+" ignores "); ok && field != "its window" {
		if r, ok := f.Params["range"].(map[string]any); ok {
			switch field {
			case "from":
				delete(r, "from")
			case "to":
				st, err := os.Stat(r["path"].(string))
				if err != nil {
					panic(err)
				}
				r["to"] = fmt.Sprint(st.Size())
			case "maxLines":
				r["maxLines"] = 2048
			}
		}
		line, _ = json.Marshal(f)
		return append(line, '\n')
	}
	switch {
	case m.fault == f.Method+" never answers":
		return nil
	case m.fault == "next turn never answers" && f.Method == "turn":
		if m.turns++; m.turns > 1 {
			return nil
		}
	case m.fault == "stream never ends" && f.Method == "stream":
		// A chunk of no lines for each there is room for.
		for range 4 {
			m.say(`{"jsonrpc":"2.0","method":"stream/chunk","params":{"stream":"%d"}}`, *f.ID)
		}
		return nil
	case m.fault == "stream never ends" && f.Method == "stream/credit":
		m.say(`{"jsonrpc":"2.0","method":"stream/chunk","params":{"stream":"%v"}}`, f.Params["stream"])
		return nil
	case m.fault == "stream ignores its window" && f.Method == "stream":
		// Room the Node never gave.
		id := *f.ID
		go func() {
			for range 20 {
				time.Sleep(5 * time.Millisecond)
				_, _ = fmt.Fprintf(m.to, `{"jsonrpc":"2.0","method":"stream/credit","params":{"stream":"%d","chunks":4}}`+"\n", id)
			}
		}()
	}
	return line
}

func (m *mishearing) say(format string, args ...any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, _ = fmt.Fprintf(m.out, format+"\n", args...)
}

// Write passes on what the plugin writes, a message each.
func (m *mishearing) Write(b []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, err := m.out.Write(b)
	method, then, _ := strings.Cut(m.fault, " then ")
	var f frame
	if then == "" || json.Unmarshal(b, &f) != nil || f.Method != "" || f.ID == nil || m.calls[*f.ID] != method {
		return n, err
	}
	if then == "quits" {
		// os.Exit would wait a second under the race detector.
		if self, err := os.FindProcess(os.Getpid()); err == nil {
			_ = self.Kill()
		}
		select {}
	}
	_, _ = io.WriteString(m.out, "the "+method+" is over\n")
	return n, err
}
