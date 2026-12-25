package app

import (
	"context"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// subagentPrefix starts the names of blobs of subagents' items.
	subagentPrefix = "subagent/"
	// maxSubagentItems and maxSubagentBytes bound one read of a
	// subagent's items; the latest are kept.
	maxSubagentItems = 1000
	maxSubagentBytes = 4 << 20
	maxCallID        = 128
)

// Delegating is an Agent whose tool calls can start subagents, each with a
// transcript of its own.
type Delegating interface {
	// Subagent projects the transcript of the subagent s's tool call
	// started; ok is false if it started none, or none is recorded yet.
	Subagent(ctx context.Context, s SessionRef, call string) (items []*apppb.Item, ok bool, err error)
}

// SubagentTracking reads a child's own record for terminal state. Unspecified
// means no terminal evidence; it does not imply the child has stopped.
type SubagentTracking interface {
	Delegating
	SubagentState(ctx context.Context, s SessionRef, call string) (apppb.SubagentState, error)
}

// SubagentModeling reads the model from a child's own record.
type SubagentModeling interface {
	Delegating
	SubagentModel(ctx context.Context, s SessionRef, call string) (string, error)
}

// subagents serves what subagents did, read from their transcripts.
type subagents struct{ a *App }

func (b subagents) ReadBlob(ctx context.Context, _ keywire.Peer, name string, _ []byte) ([]byte, bool, error) {
	session, call, _ := strings.Cut(strings.TrimPrefix(name, subagentPrefix), "/")
	if !validID(session) || call == "" || len(call) > maxCallID {
		return nil, false, nil
	}
	r, agent, ok, err := b.a.lookup(ctx, session)
	if err != nil || !ok {
		return nil, false, err
	}
	d, ok := as[Delegating](agent)
	if !ok {
		return nil, false, nil
	}
	items, ok, err := d.Subagent(ctx, r, call)
	if err != nil || !ok {
		return nil, false, err
	}
	data, err := proto.Marshal(latest(items))
	return data, err == nil, err
}

// latest keeps the last of items within the bounds, describing images
// without their bytes.
func latest(items []*apppb.Item) *apppb.Items {
	out := &apppb.Items{}
	size := 0
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		for _, im := range images(it) {
			im.MediaType, im.Size, im.Data = picture(im.GetData()), uint64(len(im.GetData())), nil
		}
		size += proto.Size(it)
		if len(out.Items) == maxSubagentItems || size > maxSubagentBytes {
			out.Truncated = true
			break
		}
		out.Items = append(out.Items, it)
	}
	for i, j := 0, len(out.Items)-1; i < j; i, j = i+1, j-1 {
		out.Items[i], out.Items[j] = out.Items[j], out.Items[i]
	}
	return out
}
