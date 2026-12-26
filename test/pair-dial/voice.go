package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"

	"github.com/openvandra/keywire/go/state"
	"google.golang.org/protobuf/encoding/protowire"
)

// The voice messages are encoded by hand: a device outside the app reads
// only their wire format.
const wsEngine = 2

// saveVoice sets a WebSocket engine at urls for the Network.
func saveVoice(ctx context.Context, cl *state.Client, urls []string) error {
	var ws []byte
	for _, u := range urls {
		ws = protowire.AppendTag(ws, 1, protowire.BytesType)
		ws = protowire.AppendString(ws, u)
	}
	b := protowire.AppendTag(nil, 1, protowire.VarintType)
	b = protowire.AppendVarint(b, wsEngine)
	b = protowire.AppendTag(b, 3, protowire.BytesType)
	b = protowire.AppendBytes(b, ws)
	var id [16]byte
	_, _ = rand.Read(id[:])
	return cl.Command(ctx, id, "voice.save", b)
}

// dictate sends a second of silence as a take and returns the words.
func dictate(ctx context.Context, cl *state.Client) (string, error) {
	ch, err := cl.OpenChannel(ctx, "voice.dictate", nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = ch.Close() }()
	for range 4 {
		if err := ch.Send(ctx, make([]byte, 8000)); err != nil {
			return "", err
		}
	}
	if err := ch.Send(ctx, nil); err != nil {
		return "", err
	}
	text := ""
	for {
		b, err := ch.Recv(ctx)
		if errors.Is(err, io.EOF) {
			return text, nil
		}
		if err != nil {
			return "", err
		}
		text = ""
		for len(b) > 0 {
			num, typ, n := protowire.ConsumeTag(b)
			if n < 0 {
				return "", errors.New("malformed dictation")
			}
			b = b[n:]
			if typ != protowire.BytesType {
				return "", fmt.Errorf("unexpected field %d", num)
			}
			v, m := protowire.ConsumeString(b)
			if m < 0 {
				return "", errors.New("malformed dictation")
			}
			b = b[m:]
			if num == 1 {
				text = v
			}
		}
	}
}
