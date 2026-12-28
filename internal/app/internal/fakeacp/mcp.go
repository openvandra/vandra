package fakeacp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"time"
)

func mcpName(raw json.RawMessage) string {
	var server struct {
		Name string
	}
	if json.Unmarshal(raw, &server) == nil && server.Name != "" {
		return server.Name
	}
	return "vandra"
}

func runMCP(raw json.RawMessage, name string) (string, error) {
	var server struct {
		Command string
		Args    []string
		Env     []struct{ Name, Value string }
	}
	if err := json.Unmarshal(raw, &server); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, server.Command, server.Args...)
	cmd.Env = os.Environ()
	for _, e := range server.Env {
		cmd.Env = append(cmd.Env, e.Name+"="+e.Value)
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err = cmd.Start(); err != nil {
		return "", err
	}
	defer func() { _ = in.Close(); _ = cmd.Wait() }()
	scan := bufio.NewScanner(out)
	scan.Buffer(make([]byte, 4096), 1<<20)
	request := func(method string, params any) (json.RawMessage, error) {
		if err := json.NewEncoder(in).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params}); err != nil {
			return nil, err
		}
		if !scan.Scan() {
			return nil, fmt.Errorf("MCP bridge ended: %v", scan.Err())
		}
		var reply struct {
			Result json.RawMessage
			Error  json.RawMessage
		}
		if err := json.Unmarshal(scan.Bytes(), &reply); err != nil {
			return nil, err
		}
		if len(reply.Error) > 0 {
			return nil, fmt.Errorf("MCP error: %s", reply.Error)
		}
		return reply.Result, nil
	}
	if _, err = request("initialize", map[string]string{"protocolVersion": "2024-11-05"}); err != nil {
		return "", err
	}
	list, err := request("tools/list", nil)
	if err != nil {
		return "", err
	}
	if name == "list" {
		return string(list), nil
	}
	result, err := request("tools/call", map[string]any{"name": name, "arguments": map[string]string{"value": "synthetic"}})
	return string(result), err
}
