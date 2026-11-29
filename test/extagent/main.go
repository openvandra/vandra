// Command extagent is a minimal agent plugin that stands in for a
// third-party agent: it speaks the agent plugin protocol (see
// proto/vandra/app/v1/agent_plugin.proto) on its standard input and
// output and imports nothing of Vandra's, as any program in any language
// could. Vandra does not ship it; a Node runs it with --plugin. On a turn
// it binds the session to a native id made from the prompt, waiting for
// the Node to take the bind before it answers the turn, so a test sees a
// request reach it and an answer come back across the boundary.
package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
)

func main() {
	in := bufio.NewReaderSize(os.Stdin, 1<<20)
	out := bufio.NewWriter(os.Stdout)
	send := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			return
		}
		_, _ = out.Write(b)
		_ = out.WriteByte('\n')
		_ = out.Flush()
	}
	// A turn answers only once the Node has taken its bind, so the two
	// never race; pending maps a bind call's id to the turn waiting on it.
	var nextID int64 = 1
	pending := map[int64]int64{}

	for {
		line, err := in.ReadBytes('\n')
		if len(line) > 0 {
			var m struct {
				ID     *int64          `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(line, &m) == nil {
				switch {
				case m.Method == "" && m.ID != nil:
					// A reply to our bind: answer the turn it was for.
					if turnID, ok := pending[*m.ID]; ok {
						delete(pending, *m.ID)
						send(map[string]any{"jsonrpc": "2.0", "id": turnID, "result": map[string]any{}})
					}
				case m.Method == "initialize":
					send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{
						"protocol":    3,
						"permissions": []any{map[string]any{"id": "default"}},
					}})
				case m.Method == "turn" && m.ID != nil:
					var p struct {
						Out    string `json:"out"`
						Prompt struct {
							Text string `json:"text"`
						} `json:"prompt"`
					}
					_ = json.Unmarshal(m.Params, &p)
					bindID := nextID
					nextID++
					pending[bindID] = *m.ID
					send(map[string]any{"jsonrpc": "2.0", "id": bindID, "method": "output/bind", "params": map[string]any{
						"out": p.Out, "native": "ext-" + p.Prompt.Text,
					}})
				case m.Method == "$/cancel":
					// Nothing to give up in so simple an agent.
				default:
					if m.ID != nil {
						send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{
							"code": -32601, "message": "extagent: no such method",
						}})
					}
				}
			}
		}
		if err != nil {
			if err != io.EOF {
				os.Exit(1)
			}
			return
		}
	}
}
