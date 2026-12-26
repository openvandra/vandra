package app

import (
	"context"
	"encoding/json"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/api"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"
)

// OutputOnlyStream reports whether the channel accepts only its opening request.
func OutputOnlyStream(name string) bool {
	method, ok := api.Node.Method(name)
	return ok && method.Kind == apppb.MethodKind_METHOD_KIND_CHANNEL && method.Frames == nil && name != voiceDictateChannel
}

type localStream struct {
	state.Channel
	app    *App
	method *api.Method
	peer   keywire.Peer
}

func (a *App) StreamAsDevice(ctx context.Context, device keywire.Key, name string, request []byte, ch state.Channel) error {
	method, ok := api.Node.Method(name)
	if !ok || method.Kind != apppb.MethodKind_METHOD_KIND_CHANNEL {
		return invalid("expected a channel method")
	}
	stream := &localStream{Channel: ch, app: a, method: method, peer: keywire.Peer{Key: device, Role: keywire.RoleMember}}
	if err := stream.authorize(ctx); err != nil {
		return localError(err)
	}
	handle := a.localChannels[name]
	if handle == nil {
		return forbidden()
	}
	input := dynamicpb.NewMessage(method.Input)
	if err := api.Decode(request, input); err != nil {
		return invalid("invalid channel request")
	}
	payload, err := deterministic.Marshal(input)
	if err != nil {
		return err
	}
	return localError(handle(ctx, stream.peer, payload, stream))
}

func (stream *localStream) authorize(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if stream.app.Devices == nil || !stream.app.pairedForGood(stream.peer) {
		return forbidden()
	}
	return stream.app.Authorize(ctx, state.AuthRequest{Peer: stream.peer, Kind: state.KindOpenChannel, Name: stream.method.Name})
}

func (stream *localStream) Send(ctx context.Context, body []byte) error {
	if err := stream.authorize(ctx); err != nil {
		return err
	}
	message := dynamicpb.NewMessage(stream.method.Output)
	if err := proto.Unmarshal(body, message); err != nil {
		return err
	}
	data, err := protojson.Marshal(message)
	if err != nil {
		return err
	}
	return stream.Channel.Send(ctx, data)
}

func (stream *localStream) Recv(ctx context.Context) ([]byte, error) {
	data, err := stream.Channel.Recv(ctx)
	if err != nil {
		return nil, err
	}
	if err := stream.authorize(ctx); err != nil {
		return nil, err
	}
	if stream.method.Frames == nil {
		var pcm []byte
		if stream.method.Name != voiceDictateChannel || len(data) < 2 || data[0] != '"' || json.Unmarshal(data, &pcm) != nil {
			return nil, invalid("expected a base64 audio frame")
		}
		return pcm, nil
	}
	message := dynamicpb.NewMessage(stream.method.Frames)
	if err := api.Decode(data, message); err != nil {
		return nil, invalid("invalid channel input frame")
	}
	return deterministic.Marshal(message)
}
