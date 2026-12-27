package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/api"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"
)

const (
	// maxLocalRows and maxLocalRowBytes bound a collection read in one
	// local call; a larger one says it was cut short.
	maxLocalRows     = 1000
	maxLocalRowBytes = 2 << 20
)

// localCallError is why a local call was refused or failed: the code a device
// would be told, and what it says.
type localCallError struct{ Code, Message string }

func (e *localCallError) Error() string { return e.Code + ": " + e.Message }

// CallAsDevice makes one call of the catalogue for device, a member of
// the Network, as one of its connections would: name is a query or
// command, its request JSON, answered as JSON; or a collection, answered
// as its rows. The catalogue and Authorize decide what device may call,
// as for any device.
func (a *App) CallAsDevice(ctx context.Context, device keywire.Key, name string, request []byte) ([]byte, error) {
	if op, ok := ctx.Value(opKey{}).(string); ok && !ValidOp(op) {
		return nil, &localCallError{Code: "invalid", Message: "invalid op"}
	}
	peer := keywire.Peer{Key: device, Role: keywire.RoleMember}
	if a.Devices == nil || !a.pairedForGood(peer) {
		return nil, &localCallError{Code: "forbidden", Message: "a permanent device is required"}
	}
	if m, ok := api.Node.Method(name); ok {
		out, err := a.callMethodAsDevice(ctx, peer, m, request)
		return out, localError(err)
	}
	if s, ok := api.Node.Surface(apppb.SurfaceKind_SURFACE_KIND_COLLECTION, name); ok {
		if s.Prefix && (name == s.Name || s.Name != queuePrefix && s.Name != translationsPrefix) {
			return nil, &localCallError{Code: "not_found", Message: "no such method or collection"}
		}
		body := bytes.Trim(request, " \t\r\n")
		if len(body) < 2 || body[0] != '{' || body[len(body)-1] != '}' || len(bytes.Trim(body[1:len(body)-1], " \t\r\n")) != 0 {
			return nil, &localCallError{Code: "invalid", Message: "a collection takes only an empty JSON object"}
		}
		out, err := a.readAsDevice(ctx, peer, name, s)
		return out, localError(err)
	}
	return nil, &localCallError{Code: "not_found", Message: "no such method or collection"}
}

func (a *App) callMethodAsDevice(ctx context.Context, peer keywire.Peer, m *api.Method, request []byte) ([]byte, error) {
	kind := state.KindQuery
	switch m.Kind {
	case apppb.MethodKind_METHOD_KIND_COMMAND:
		kind = state.KindCommand
	case apppb.MethodKind_METHOD_KIND_QUERY:
	default:
		return nil, &localCallError{Code: "invalid", Message: m.Name + " is a channel, which is opened from a device, not called"}
	}
	req := dynamicpb.NewMessage(m.Input)
	if err := api.Decode(request, req); err != nil {
		return nil, &localCallError{Code: "invalid", Message: "the request is not " + string(m.Input.FullName()) + " as JSON"}
	}
	payload, err := deterministic.Marshal(req)
	if err != nil {
		return nil, err
	}
	if m.Name == "session.archive" {
		ctx = context.WithValue(ctx, localArchiveKey{}, true)
	}
	answer, err := a.srv.Call(ctx, peer, kind, localCommandID(ctx), m.Name, payload)
	if err != nil {
		return nil, err
	}
	if m.Name == "session.archive" {
		return archiveAnswer(answer)
	}
	res := dynamicpb.NewMessage(m.Output)
	if err := proto.Unmarshal(answer, res); err != nil {
		return nil, err
	}
	return protojson.Marshal(res)
}

type localArchiveKey struct{}

func archiveAnswer(answer []byte) ([]byte, error) {
	var out apppb.ArchiveResult
	if err := proto.Unmarshal(answer, &out); err != nil {
		return nil, err
	}
	return marshalArchive(&out)
}

func marshalArchive(out *apppb.ArchiveResult) ([]byte, error) {
	if out.Refusal != nil {
		return nil, &state.Rejection{Code: codeHasDescendants, Message: out.GetRefusal()}
	}
	return protojson.MarshalOptions{EmitDefaultValues: true}.Marshal(out)
}

// localRow is a collection's row as a local call answers it.
type localRow struct {
	ID   string          `json:"id"`
	Data json.RawMessage `json:"data"`
}

// localRows is a collection as a local call answers it; more says there
// were rows past the bound.
type localRows struct {
	Rows []localRow `json:"rows"`
	More bool       `json:"more,omitempty"`
}

func (a *App) readAsDevice(ctx context.Context, peer keywire.Peer, name string, s *api.Surface) ([]byte, error) {
	if err := a.Authorize(ctx, state.AuthRequest{Peer: peer, Kind: state.KindSubscribe, Name: name}); err != nil {
		return nil, &localCallError{Code: "forbidden", Message: err.Error()}
	}
	mt, err := protoregistry.GlobalTypes.FindMessageByName(protoreflect.FullName(s.Row))
	if err != nil {
		return nil, err
	}
	page, err := a.srv.Read(ctx, name, 0, maxLocalRows, maxLocalRowBytes)
	if err != nil {
		return nil, err
	}
	out := localRows{Rows: []localRow{}, More: page.More}
	for _, r := range page.Rows {
		if r.Deleted {
			continue
		}
		msg := mt.New().Interface()
		switch {
		case s.Name == queuePrefix && r.ID == queueIndex:
			msg = new(apppb.QueueIndex)
		case s.Name == translationsPrefix && (r.ID == translationOrder || r.ID == pendingOrder):
			msg = new(apppb.TranslationCache)
		}
		if err := proto.Unmarshal(r.Data, msg); err != nil {
			return nil, err
		}
		data, err := protojson.Marshal(msg)
		if err != nil {
			return nil, err
		}
		out.Rows = append(out.Rows, localRow{ID: r.ID, Data: data})
	}
	return json.Marshal(out)
}

// localError is err as a localCallError, as apiFailure reads it.
func localError(err error) error {
	if err == nil {
		return nil
	}
	var ce *localCallError
	if errors.As(err, &ce) {
		return ce
	}
	_, code, msg := apiFailure(err)
	return &localCallError{Code: code, Message: refusalMessage(code, msg)}
}

type opKey struct{}

// WithOp is ctx for a local call its caller named op: a command sent
// again under the same op runs once, and is answered as it was the first
// time.
func WithOp(ctx context.Context, op string) context.Context {
	return context.WithValue(ctx, opKey{}, op)
}

// ValidOp says whether op may name a local call: 1 to 64 letters, digits,
// '.', '-' or '_'.
func ValidOp(op string) bool {
	if len(op) == 0 || len(op) > 64 {
		return false
	}
	for _, c := range op {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

// localCommandID is the command id of the local call ctx makes: one its op
// names, else one drawn for it alone.
func localCommandID(ctx context.Context) [16]byte {
	var id [16]byte
	if op, _ := ctx.Value(opKey{}).(string); op != "" {
		sum := sha256.Sum256([]byte("vandra local op\x00" + op))
		copy(id[:], sum[:])
		return id
	}
	_, _ = rand.Read(id[:])
	return id
}
