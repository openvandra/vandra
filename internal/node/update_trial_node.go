package node

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

const (
	trialPoll = 50 * time.Millisecond
	// maxTrialPage bounds what is read of a page the trial's Node serves.
	maxTrialPage = 1 << 20
)

// TrialNodeDir is the directory of the Node that Trial runs in dir.
func TrialNodeDir(dir string) string { return trialNodeDir(dir) }

// Trial runs a new Node in dir, reached by nothing outside this machine
// and reaching for nothing, until it answers, and stops it. stage says
// where it failed.
func Trial(ctx context.Context, dir string, agent app.Offered, web fs.FS, log *slog.Logger) (stage string, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	off := false
	served := false
	answered := make(chan error, 1)
	cfg := Config{
		Dir: trialNodeDir(dir), Scratch: filepath.Join(dir, "scratch"), Listen: "127.0.0.1:0",
		NetworkName: "Trial", Relays: &[]string{}, Exit: &off,
		Agents: []app.Offered{agent}, Web: web, Log: log,
		disablePeerDialer: true, isolated: true,
	}
	cfg.hooks = &nodeHooks{serving: func(addr net.Addr) {
		served = true
		go func() {
			answered <- answers(ctx, addr, cfg.Dir, agent.ID)
			cancel()
		}()
	}}
	if err := Run(ctx, cfg); err != nil {
		return "start", err
	}
	if !served {
		return "start", errors.New("the Node ended before it served")
	}
	return "answer", <-answered
}

// answers waits for the Node at addr, its files in dir, to serve its page
// and to list agent on its control socket.
func answers(ctx context.Context, addr net.Addr, dir, agent string) error {
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	for _, path := range []string{"/", "/vandra"} {
		if err := getPage(ctx, client, "http://"+addr.String()+path); err != nil {
			return err
		}
	}
	want := fmt.Appendf(nil, "%q", agent)
	for {
		rows, err := Call(dir, "agents", nil)
		if err != nil {
			return fmt.Errorf("control socket: %w", err)
		}
		if bytes.Contains(rows, want) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(trialPoll):
		}
	}
}

func getPage(ctx context.Context, client *http.Client, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxTrialPage))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK || len(b) == 0 {
		return fmt.Errorf("GET %s: %s, %d bytes", req.URL.Path, resp.Status, len(b))
	}
	return nil
}
