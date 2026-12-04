// Package admission connects the Node to admission plugins over line-delimited
// JSON-RPC 2.0 on stdio. Plugins receive public evidence only, never authority
// to change the Network. Each process handles one call at a time.
package admission

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
)

const (
	MaxEvidence = 512
	MaxSubject  = 128
	maxLine     = 8192
)

// Identity is the response to initialize. HTTP is optional alongside knock.
type Identity struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Capabilities []string        `json:"capabilities"`
	Config       json.RawMessage `json:"config"`
}

// Verification contains the knock's evidence, authenticated public key and
// HTTP Origin (empty for a transport without one). Evidence is base64 in JSON.
type Verification struct {
	NodeName        string `json:"node_name,omitempty"`
	Evidence        []byte `json:"evidence"`
	DevicePublicKey string `json:"device_public_key"`
	Origin          string `json:"origin"`
}

type Decision struct {
	Allow   bool   `json:"allow"`
	Subject string `json:"subject"`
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
			return errors.New("admission: malformed request")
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
			return errors.New("admission: reply too large")
		}
		if _, err := out.Write(append(b, '\n')); err != nil {
			return err
		}
	}
	return scan.Err()
}
