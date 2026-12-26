package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
)

func TestExitRawFloodPreservesExtensionsAndStops(t *testing.T) {
	for _, shutdown := range []string{"context", "network"} {
		t.Run(shutdown, func(t *testing.T) {
			f := exitHost(t)
			kp, share, _ := f.redeem(t)
			c, err := dialExit(f.ctx, f.offer, kp, share, nil, f.dialAddresses(t))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = c.Close() }()
			cl, err := state.NewClient(c, state.ClientOptions{RequestTimeout: time.Second})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(f.ctx, 2*time.Second)
			defer cancel()
			start := make(chan struct{})
			results := make(chan error, 5)
			var workers sync.WaitGroup
			for range 4 {
				workers.Add(1)
				go func() {
					defer workers.Done()
					<-start
					for range 32 {
						st, err := c.OpenStream(ctx)
						if err != nil {
							results <- err
							return
						}
						stop := context.AfterFunc(ctx, func() { st.Reset(keywire.CodeCancel) })
						_, err = st.Write([]byte("synthetic flood"))
						if err == nil {
							_, err = st.Read(make([]byte, 1))
						}
						stop()
						st.Reset(keywire.CodeCancel)
						var reset *keywire.ResetError
						if !errors.As(err, &reset) || !reset.Remote {
							results <- errors.New("raw flood stream lacked remote refusal")
							return
						}
					}
					results <- nil
				}()
			}
			close(start)
			for range 32 {
				if _, err := cl.Query(ctx, enginesQuery, nil); err != nil {
					t.Fatal("legitimate extension starved", err)
				}
			}
			workers.Wait()
			for range 4 {
				if err := <-results; err != nil {
					t.Fatal(err)
				}
			}
			if shutdown == "context" {
				f.rawCancel()
			} else {
				_ = f.net.Close()
			}
			select {
			case <-f.rawDone:
			case <-time.After(time.Second):
				t.Fatal("raw accept goroutine survived shutdown")
			}
		})
	}
}

func TestExitHostCannotOperateCallerMatrix(t *testing.T) {
	f := exitHost(t)
	kp, share, _ := f.redeem(t)
	// Discard the redemption connection so this assertion uses the live caller.
	for {
		select {
		case <-f.connections:
		default:
			goto drained
		}
	}
drained:
	c, err := dialExit(f.ctx, f.offer, kp, share, nil, f.dialAddresses(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	var host *keywire.Conn
	select {
	case host = <-f.connections:
	case <-time.After(time.Second):
		t.Fatal("no host connection")
	}
	cl, err := state.NewClient(host, state.ClientOptions{RequestTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	raw := func() error {
		ctx, cancel := context.WithTimeout(f.ctx, time.Second)
		defer cancel()
		st, err := host.OpenStream(ctx)
		if err != nil {
			return err
		}
		stop := context.AfterFunc(ctx, func() { st.Reset(keywire.CodeCancel) })
		defer stop()
		_, err = st.Write([]byte("synthetic host request"))
		if err == nil {
			_, err = st.Read(make([]byte, 1))
		}
		st.Reset(keywire.CodeCancel)
		return err
	}
	operations := []struct {
		name string
		run  func() error
	}{
		{"raw stream", raw},
		{"info", func() error { _, err := cl.Info(f.ctx); return err }},
		{"query", func() error { _, err := cl.Query(f.ctx, enginesQuery, nil); return err }},
		{"command", func() error { return cl.Command(f.ctx, [16]byte{1}, "session.create", nil) }},
		{"outcome", func() error { _, err := cl.Outcome(f.ctx, [16]byte{1}); return err }},
		{"state", func() error {
			sub, err := cl.Subscribe(f.ctx, "sessions", nil)
			if err == nil {
				_, err = sub.Next(f.ctx)
				_ = sub.Close()
			}
			return err
		}},
		{"log subscription", func() error {
			sub, err := cl.SubscribeLog(f.ctx, "transcript/synthetic", state.LogFrom{})
			if err == nil {
				_, err = sub.Next(f.ctx)
				_ = sub.Close()
			}
			return err
		}},
		{"log read", func() error { _, err := cl.ReadLog(f.ctx, "transcript/synthetic", [16]byte{}, 1, 1); return err }},
		{"live log read", func() error { _, err := cl.ReadLog(f.ctx, "live-log/synthetic", [16]byte{}, 1, 1); return err }},
		{"blob read", func() error {
			_, err := cl.ReadBlob(f.ctx, "images/synthetic", io.Discard, state.BlobRead{})
			return err
		}},
		{"blob write", func() error {
			_, err := cl.WriteBlob(f.ctx, "uploads/", bytes.NewReader([]byte("synthetic")), 9)
			return err
		}},
		{"channel", func() error {
			ch, err := cl.OpenChannel(f.ctx, bridgeChannel, nil)
			if err == nil {
				_, err = ch.Recv(f.ctx)
				_ = ch.Close()
			}
			return err
		}},
	}
	for _, op := range operations {
		t.Run(op.name, func(t *testing.T) {
			err := op.run()
			var reset *keywire.ResetError
			if !errors.As(err, &reset) || !reset.Remote {
				t.Fatalf("host operation not reset by caller: %v", err)
			}
		})
	}
	// Refusals must not interfere with the legitimate caller-to-host direction.
	forward, err := state.NewClient(c, state.ClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := forward.Query(f.ctx, enginesQuery, nil); err != nil {
		t.Fatal(err)
	}
}
