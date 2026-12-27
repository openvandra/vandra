package node

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/nodekit"
	"github.com/openvandra/vandra/internal/app"
)

type JoinConfig struct {
	Dir   string
	Name  string
	Force bool
	Out   io.Writer
}

// Join pairs fresh Node keys, pulls the roster, and writes the identity last.
func Join(ctx context.Context, cfg JoinConfig, link string) error {
	base := enrollmentOrigin(link)
	invite, err := parseJoinInvite(link)
	if err != nil && base == "" {
		return err
	}
	name := cfg.Name
	if name == "" {
		name = nodeName()
	}
	if cleanNodeName(name) != name {
		return errors.New("node: name must be valid UTF-8, at most 64 bytes, with no control characters")
	}
	if cfg.Out == nil {
		cfg.Out = io.Discard
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return err
	}
	lock, err := lockDir(cfg.Dir)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	cfg.Dir = lock.Dir()
	control, err := listenControlLocked(lock)
	if err != nil {
		return err
	}
	defer func() { _ = control.Close() }()
	if err := lock.verify(); err != nil {
		return err
	}
	if err := guardJoin(cfg); err != nil {
		return err
	}
	// A relay serves none of its Nodes' sign-in pages.
	var evidence []byte
	if invite.relay == (keywire.NodeID{}) {
		invite, evidence, err = joinWithOIDC(ctx, invite, base, name, cfg.Out)
		if err != nil {
			return err
		}
	}
	_, err = nodekit.Join(ctx, &identityStore{dir: cfg.Dir, name: &cfg.Name}, &rosterFile{path: filepath.Join(cfg.Dir, "roster.json")}, nodekit.JoinOptions{Domain: app.Domain,
		App: appName, URL: invite.url, Node: invite.relay, Remote: invite.remote, Network: invite.network, Secret: invite.secret, Data: evidence,
		Self: nodekit.Self{Name: name, Meta: osMeta(nodeOS())}, Limits: keywire.DefaultLimits(), Force: cfg.Force,
		Code: func(code string) {
			if len(evidence) > 0 {
				return
			}
			_, _ = fmt.Fprintf(cfg.Out, "Code: %s. Allow it in Vandra or with `vandra pair allow %s` on the other Node.\n", code, code)
		},
	})
	if err != nil {
		return err
	}
	// Joined through a relay, the Node reaches its Network there until it
	// learns the Network's relays.
	if invite.relay != (keywire.NodeID{}) {
		if err := saveRelays(cfg.Dir, app.SharedRelays{URLs: []string{invite.url}}); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(cfg.Out, "Joined. Start it with `vandra node`.")
	return err
}
