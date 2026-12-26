package node

import (
	"bytes"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/openvandra/keywire/go/discovery"
)

// passwordInfo is the listing's Info while the Node takes a password, so
// that a relay's page asks for it before knocking.
var passwordInfo = []byte(`{"password":true}`)

// relayListing is what the Node lists at its relays' discovery: found
// nearby, under its Network's proven name, saying whether it takes a
// password, and with a reach code while an invite is open. It is listed
// again whenever the name or the password changes, keeping the code.
type relayListing struct {
	publisher *discovery.Publisher
	id        identity
	password  *entry
	changed   chan struct{}

	mu     sync.Mutex
	listed discovery.Listing
}

func newRelayListing(publisher *discovery.Publisher, id identity, password *entry) *relayListing {
	return &relayListing{publisher: publisher, id: id, password: password, changed: make(chan struct{}, 1)}
}

// current is the listing as the Node now is, without a reach code.
func (l *relayListing) current() discovery.Listing {
	next := discovery.Listing{Nearby: true, NameRecords: l.id.Roster.NameProof(l.id.Keypair.Public, discovery.MaxNameRecords)}
	if l.password.enabled() {
		next.Info = passwordInfo
	}
	return next
}

// reach lists the Node with a new reach code for ttl and returns the code.
func (l *relayListing) reach(ttl time.Duration) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	next := l.current()
	next.ReachTTL = ttl
	code, err := l.publisher.Publish(next)
	if err != nil {
		return "", err
	}
	next.ReachTTL = 0
	l.listed = next
	return code, nil
}

// publish lists the Node as it now is, keeping a live reach code, unless
// that is what it listed.
func (l *relayListing) publish() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	next := l.current()
	if sameListing(next, l.listed) {
		return nil
	}
	if err := l.publisher.Refresh(next); err != nil {
		return err
	}
	l.listed = next
	return nil
}

func sameListing(a, b discovery.Listing) bool {
	return a.Nearby == b.Nearby && bytes.Equal(a.Info, b.Info) && slices.EqualFunc(a.NameRecords, b.NameRecords, bytes.Equal)
}

// poke asks run to list the Node again; it never blocks.
func (l *relayListing) poke() {
	select {
	case l.changed <- struct{}{}:
	default:
	}
}

// run lists the Node again after each poke, until ctx ends.
func (l *relayListing) run(ctx context.Context, failed func(error)) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-l.changed:
		}
		if err := l.publish(); err != nil {
			failed(err)
		}
	}
}
