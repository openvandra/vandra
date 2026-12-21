package node

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
)

func TestControlStreamFrames(t *testing.T) {
	dir := shortDir(t)
	listener, err := listenControl(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	api := &localAPI{stream: func(ctx context.Context, name string, request []byte, ch state.Channel) error {
		if name != "test.stream" || string(request) != "{}" {
			return errors.New("bad opening")
		}
		for {
			data, err := ch.Recv(ctx)
			if errors.Is(err, io.EOF) {
				return ch.Send(ctx, []byte(`{"done":true}`))
			}
			if err != nil {
				return err
			}
			if err := ch.Send(ctx, data); err != nil {
				return err
			}
		}
	}}
	go serveControl(t.Context(), listener, nil, nil, nil, nil, nil, nil, nil, nil, api)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var output bytes.Buffer
	input := "{}\n{\"id\":1}\n"
	if err := Stream(ctx, dir, "test.stream", nil, strings.NewReader(input), &output); err != nil {
		t.Fatal(err)
	}
	if output.String() != input+"{\"done\":true}\n" {
		t.Fatal(output.String())
	}
	if err := Stream(ctx, dir, "test.stream", nil, strings.NewReader(strings.Repeat("x", maxCallBody+1)), io.Discard); err == nil {
		t.Fatal("accepted oversized frame")
	}
}

func TestStreamDisconnectCancelsHandler(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()
	stopped := make(chan error, 1)
	go serveStream(t.Context(), server, server, "test.stream {}", func(ctx context.Context, _ string, _ []byte, ch state.Channel) error {
		_, err := ch.Recv(ctx)
		stopped <- err
		return err
	})
	_ = client.Close()
	select {
	case err := <-stopped:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("handler left running")
	}
}

func TestStreamRejectsOversizedOutput(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = client.Close(); _ = server.Close() }()
	stream := socketStream{conn: server}
	if err := stream.Send(t.Context(), bytes.Repeat([]byte("1"), maxCallAnswer)); err == nil {
		t.Fatal("sent oversized frame")
	}
}

func TestControlStreamRejectsNodeChannel(t *testing.T) {
	dir := shortDir(t)
	start(t, dir)
	if err := Stream(t.Context(), dir, "bridge.turn", nil, strings.NewReader(""), io.Discard); err == nil {
		t.Fatal("opened Node-only channel")
	}
}
