package acpagent

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/Bowl42/vandra/internal/app/acp"
)

// BridgeMCP forwards the stdio transport to the session endpoint. It is
// independent of the transport the ACP agent advertises to its client.
func BridgeMCP(ctx context.Context, in io.Reader, out io.Writer) error {
	address, token := os.Getenv("VANDRA_ACP_MCP_ADDRESS"), os.Getenv("VANDRA_ACP_MCP_TOKEN")
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || token == "" {
		return errors.New("invalid ACP MCP endpoint")
	}
	client := &http.Client{Timeout: 5 * time.Minute, Transport: &http.Transport{Proxy: nil, MaxConnsPerHost: 2}, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("unexpected redirect") }}
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithCancel(ctx)
	var writes sync.Mutex
	var notifications sync.WaitGroup
	notifications.Add(1)
	go func() { defer notifications.Done(); _ = mcpChanges(ctx, client, address, token, out, &writes) }()
	defer func() { cancel(); notifications.Wait() }()
	scan := bufio.NewScanner(in)
	scan.Buffer(make([]byte, 4096), acp.MaxMessage)
	for scan.Scan() {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(scan.Bytes()))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, acp.MaxMessage+1))
		_ = resp.Body.Close()
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusNoContent {
			continue
		}
		if resp.StatusCode != http.StatusOK || len(b) > acp.MaxMessage {
			return errors.New("ACP MCP request refused")
		}
		writes.Lock()
		_, err = out.Write(append(b, '\n'))
		writes.Unlock()
		if err != nil {
			return err
		}
	}
	return scan.Err()
}
