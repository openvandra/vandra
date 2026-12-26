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

	"github.com/openvandra/keywire/go/state"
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
	go func() { _, _ = io.Copy(io.Discard, client) }()
	for _, bad := range []string{"{\n}", "{\r}"} {
		if err := stream.Send(t.Context(), []byte(bad)); err == nil {
			t.Fatal("sent multiline frame")
		}
	}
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

func TestStreamRejectsStalledInput(t *testing.T) {
	for _, name := range []string{"command.output", "agent.signIn", "terminal.view"} {
		t.Run(name, func(t *testing.T) {
			client, server := net.Pipe()
			defer func() { _ = client.Close(); _ = server.Close() }()
			stopped := make(chan struct{})
			go serveStream(t.Context(), server, server, name+" {}", func(ctx context.Context, _ string, _ []byte, ch state.Channel) error {
				defer close(stopped)
				if err := ch.Send(ctx, []byte("{}")); err != nil {
					return err
				}
				<-ctx.Done()
				return ctx.Err()
			})
			_ = client.SetDeadline(time.Now().Add(time.Second))
			if _, err := io.ReadFull(client, make([]byte, 3)); err != nil {
				t.Fatal(err)
			}
			input := "{}\n"
			if name == "terminal.view" {
				input += "{}\n"
			}
			if _, err := io.WriteString(client, input); err != nil {
				t.Fatal(err)
			}
			select {
			case <-stopped:
			case <-time.After(time.Second):
				t.Fatal("unconsumed input stranded the handler")
			}
		})
	}
}
