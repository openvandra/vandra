package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/openvandra/vandra/internal/apiclient"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/fakeagent"
	"github.com/openvandra/vandra/internal/node"
)

func TestLocalTokenLifecycle(t *testing.T) {
	dir := socketDir(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	done := make(chan error, 1)
	off := false
	cfg := node.Config{Dir: dir, Listen: "127.0.0.1:0", Relays: &[]string{}, Exit: &off,
		Web: fstest.MapFS{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Agents: []app.Offered{{ID: "fake", Name: "Fake", Agent: fakeagent.Agent{Dir: t.TempDir()}}},
	}
	go func() { defer close(done); done <- node.Run(ctx, cfg) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	var links string
	waitFor(t, ctx, done, func() (err error) { links, err = node.Ask(dir, "pair"); return err })
	inv, _, err := app.ParseInviteLink(strings.Fields(links)[0])
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VANDRA_NODE", "http://invalid.invalid")
	t.Setenv("VANDRA_TOKEN", "invalid")
	var out bytes.Buffer
	if err := runCall([]string{"--dir", dir, "session.create", "-"}, strings.NewReader("{\n\"agent\":\"fake\"\n}"), &out); err != nil {
		t.Fatal(err)
	}
	var session struct{ ID string }
	if err := json.Unmarshal(out.Bytes(), &session); err != nil || session.ID == "" {
		t.Fatalf("session: %v", err)
	}
	tokens := func(sub string, args ...string) string {
		t.Helper()
		out.Reset()
		if err := runTokens(append([]string{sub, "--dir", dir}, args...), &out); err != nil {
			t.Fatalf("%s: %v", sub, err)
		}
		return strings.TrimSpace(out.String())
	}
	for _, bad := range [][]string{{"--scope", "project=relative"}, {"--scope", "session="}, {"--level", "manage"}, {"--expires", "-1s"}, {"--level", "control", "--request-input"}} {
		out.Reset()
		if err := runTokens(append([]string{"create", "--dir", dir, "--name", "invalid"}, bad...), &out); err == nil || out.Len() != 0 {
			t.Errorf("invalid creation %v", bad)
		}
	}
	// A read token may carry requestInput; it is listed, and revoked as any.
	observer, err := apiclient.New(inv.At, tokens("create", "--name", "observer", "--scope", "session="+session.ID, "--request-input"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := observer.Call(ctx, "request.list", nil); err != nil {
		t.Fatalf("observer token: %v", err)
	}
	var observers struct {
		Rows []struct {
			ID   string
			Data struct {
				Level        string
				RequestInput bool
			}
		}
	}
	if json.Unmarshal([]byte(tokens("list")), &observers) != nil || len(observers.Rows) != 1 ||
		observers.Rows[0].Data.Level != "TOKEN_LEVEL_READ" || !observers.Rows[0].Data.RequestInput {
		t.Fatalf("observer token listed as %+v", observers)
	}
	tokens("revoke", observers.Rows[0].ID)
	var gone *apiclient.Error
	if _, err := observer.Call(ctx, "request.list", nil); !errors.As(err, &gone) || gone.Status != http.StatusUnauthorized {
		t.Fatalf("revoked observer: %v", err)
	}
	var owner string
	for _, scope := range []string{"node", "project=" + t.TempDir(), "session=" + session.ID, "network"} {
		args := []string{"--name", "synthetic"}
		if scope != "node" {
			args = append(args, "--scope", scope, "--level", "control", "--expires", "1h")
		}
		secret := tokens("create", args...)
		client, err := apiclient.New(inv.At, secret)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.Call(ctx, "session.list", nil); err != nil {
			t.Fatalf("new token: %v", err)
		}
		list := tokens("list")
		var page struct {
			Rows []struct {
				ID   string
				Data struct {
					CreatedBy, Level string
					Scope            map[string]any
				}
			}
		}
		if strings.Contains(list, secret) || strings.Contains(list, `"hash"`) || json.Unmarshal([]byte(list), &page) != nil || len(page.Rows) != 1 {
			t.Fatal("expected one token with public metadata only")
		}
		row := page.Rows[0]
		kind, _, _ := strings.Cut(scope, "=")
		if row.Data.Scope[kind] == nil || row.Data.CreatedBy == "" || (owner != "" && owner != row.Data.CreatedBy) {
			t.Fatal("incorrect scope or device")
		}
		owner = row.Data.CreatedBy
		if scope == "node" && row.Data.Level != "TOKEN_LEVEL_READ" {
			t.Fatal("default level is not read")
		}
		if scope == "network" {
			if _, err := node.Call(dir, "device.revoke", []byte(`{"key":"`+owner+`"}`)); err != nil {
				t.Fatal(err)
			}
		} else {
			tokens("revoke", row.ID)
		}
		_, err = client.Call(ctx, "session.list", nil)
		var refusal *apiclient.Error
		if !errors.As(err, &refusal) || refusal.Status != http.StatusUnauthorized {
			t.Fatalf("revocation: %v", err)
		}
	}
}
