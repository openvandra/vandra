package router

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
)

const (
	MaxCandidates = 4096
	MaxFallbacks  = 16
	maxLine       = 8 << 20
)

// RouterInfo declares whether this process receives turn content.
type RouterInfo struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities"`
}

// Candidate is an allowed upstream. Unknown observations are omitted.
type Candidate struct {
	ID        string          `json:"id"`
	Node      string          `json:"node"`
	Agent     string          `json:"agent"`
	Provider  string          `json:"provider,omitempty"`
	Model     string          `json:"model,omitempty"`
	Reachable *bool           `json:"reachable,omitempty"`
	Limits    json.RawMessage `json:"limits,omitempty"`
	Price     json.RawMessage `json:"price,omitempty"`
}

type RouteRequest struct {
	Candidates []Candidate     `json:"candidates"`
	Previous   string          `json:"previous,omitempty"`
	Pick       string          `json:"pick"`
	Content    json.RawMessage `json:"content,omitempty"`
}

type RouteDecision struct {
	Candidate string   `json:"candidate"`
	Fallbacks []string `json:"fallbacks"`
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      uint64          `json:"id"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Handler answers a request. A returned error becomes a JSON-RPC error.
type Handler func(method string, params json.RawMessage) (any, error)

// Serve reads bounded requests sequentially until EOF. stdout is protocol only.
func Serve(in io.Reader, out io.Writer, handle Handler) error {
	scan := bufio.NewScanner(in)
	scan.Buffer(make([]byte, 1024), maxLine)
	for scan.Scan() {
		var req message
		if err := json.Unmarshal(scan.Bytes(), &req); err != nil || req.JSONRPC != "2.0" || req.ID == 0 || req.Method == "" {
			return errors.New("router: malformed request")
		}
		value, err := handle(req.Method, req.Params)
		reply := message{JSONRPC: "2.0", ID: req.ID}
		if err != nil {
			reply.Error = &rpcError{Code: -32602, Message: err.Error()}
		} else {
			reply.Result, err = json.Marshal(value)
			if err != nil {
				return err
			}
		}
		b, err := json.Marshal(reply)
		if err != nil {
			return err
		}
		if len(b) >= maxLine {
			return errors.New("router: reply too large")
		}
		if _, err := out.Write(append(b, '\n')); err != nil {
			return err
		}
	}
	return scan.Err()
}
