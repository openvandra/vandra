package app

import (
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/api"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// eventsFeed is the Node's event log: a keywire feed its members follow,
// each event appended in the transaction of the change it reports.
const eventsFeed = "events"

// eventRetention bounds the log: events older than age go, and past
// entries the oldest go first (keywire's state.Feed bounds by age and
// entry count rather than bytes).
var eventRetention = struct {
	age     time.Duration
	entries int
}{age: 24 * time.Hour, entries: 100_000}

// Feeds declares the Node's feeds.
func (a *App) Feeds() []state.Feed {
	s, _ := api.Node.Surface(apppb.SurfaceKind_SURFACE_KIND_FEED, eventsFeed)
	c, _ := api.Node.Surface(apppb.SurfaceKind_SURFACE_KIND_FEED, tokenCallsFeed)
	return []state.Feed{
		{Name: eventsFeed, Access: peers(s.Callers), Filter: eventVisible,
			MaxAge: eventRetention.age, MaxEntries: eventRetention.entries},
		{Name: tokenCallsFeed, Access: peers(c.Callers), Filter: eventVisible,
			MaxAge: tokenCallRetention.age, MaxEntries: tokenCallRetention.entries},
	}
}

// eventVisible says whether peer may see e: the one place events are
// filtered for their reader. A member device reads every event, as it
// reads every session, and every token call; a session of the Node reads
// them all locally, a token through the HTTP API, which filters them, at
// this Node or at another of the Network, which reads them so.
func eventVisible(peer keywire.Peer, _ string, _ state.FeedEntry) bool {
	return peer.Role == keywire.RoleMember || peer.Role == keywire.RoleOwner
}

// emit appends e to the log, in tx, the transaction of the change it
// reports, and returns its seq. Its type is set here, and its actor,
// unless given, is whoever tx acts for; its seq and time are the feed
// entry's.
func emit(tx state.Tx, e *apppb.Event) (uint64, error) {
	e.Type = eventType(e)
	if e.Actor == nil {
		e.Actor = actorOf(tx)
	}
	b, err := proto.Marshal(e)
	if err != nil {
		return 0, err
	}
	entry, err := tx.Append(eventsFeed, b)
	if err != nil {
		return 0, err
	}
	return entry.Seq, nil
}

// eventOf is the event entry holds.
func eventOf(entry state.FeedEntry) (*apppb.Event, error) {
	e := &apppb.Event{}
	if err := proto.Unmarshal(entry.Data, e); err != nil {
		return nil, err
	}
	e.Seq, e.AtMs = entry.Seq, int64(entry.TimeMs)
	return e, nil
}

// eventType names e's payload.
func eventType(e *apppb.Event) string {
	switch e.GetPayload().(type) {
	case *apppb.Event_QueueDecision:
		return "queue.decision"
	case *apppb.Event_SessionCreated:
		return "session.created"
	case *apppb.Event_SessionArchived:
		return "session.archived"
	case *apppb.Event_SessionUnarchived:
		return "session.unarchived"
	case *apppb.Event_SessionUpdated:
		return "session.updated"
	case *apppb.Event_SessionStatus:
		return "session.status"
	case *apppb.Event_WatchAttention:
		return "watch.attention"
	case *apppb.Event_SessionRewound:
		return "session.rewound"
	case *apppb.Event_SessionCompacted:
		return "session.compacted"
	case *apppb.Event_TurnStarted:
		return "turn.started"
	case *apppb.Event_TurnEnded:
		return "turn.ended"
	case *apppb.Event_RequestOpened:
		return "request.opened"
	case *apppb.Event_RequestClosed:
		return "request.closed"
	case *apppb.Event_PromptOpened:
		return "prompt.opened"
	case *apppb.Event_PromptClosed:
		return "prompt.closed"
	case *apppb.Event_MessageReceived:
		return "message.received"
	case *apppb.Event_MessageSettled:
		return "message.settled"
	case *apppb.Event_PairingRequested:
		return "pairing.requested"
	case *apppb.Event_PairingAnswered:
		return "pairing.answered"
	case *apppb.Event_DeviceRevoked:
		return "device.revoked"
	case *apppb.Event_DeviceRenamed:
		return "device.renamed"
	case *apppb.Event_AgentUpdated:
		return "agent.updated"
	case *apppb.Event_NodeUpdated:
		return "node.updated"
	}
	panic("app: an event with no payload")
}

// sessionEvent is an event of session s.
func sessionEvent(s *apppb.Session) *apppb.Event {
	e := &apppb.Event{Session: s.GetId(), Project: sessionProject(s)}
	if !s.GetScratch() {
		e.Cwd = s.GetCwd()
	}
	return e
}

// sessionProject is the directory of s's project, as clients group it.
func sessionProject(s *apppb.Session) string {
	if s.GetCheckout() != "" {
		return s.GetCheckout()
	}
	return s.GetCwd()
}
