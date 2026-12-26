package node

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/nodekit"
	"github.com/openvandra/vandra/internal/app"
)

// identity holds the Node's signing and transport keys.
type identity struct {
	Kit     *nodekit.Node
	Keypair keywire.Keypair
	Signer  keywire.Signer
	Network keywire.NetworkID
	Roster  *keywire.Roster
	// Name is the name chosen on joining or later; without one it
	// goes by its machine's.
	Name string
}

// name is what the Node calls itself in the roster and on the network.
func (id identity) name() string {
	if id.Name != "" {
		return id.Name
	}
	return nodeName()
}

// publishedName follows renames after discovery started.
func (id identity) publishedName() string {
	for _, owner := range id.Roster.Owners() {
		if owner.NoiseKey == id.Keypair.Public && owner.Name != "" {
			return owner.Name
		}
	}
	return id.name()
}

func loadIdentity(dir string) (identity, error) {
	return loadIdentityFor(dir, nodekit.Self{Name: nodeName(), Meta: osMeta(nodeOS())})
}

func loadIdentityFor(dir string, self nodekit.Self) (identity, error) {
	ids := &identityStore{dir: dir}
	rosters := &rosterFile{path: filepath.Join(dir, "roster.json")}
	// An interrupted first start can leave a roster without its identity.
	if _, err := os.Stat(filepath.Join(dir, "identity.json")); errors.Is(err, fs.ErrNotExist) {
		records, err := rosters.Load()
		if err != nil {
			return identity{}, err
		}
		if len(records) > 0 {
			if err := os.Remove(rosters.path); err != nil {
				return identity{}, err
			}
		}
	}
	n, err := nodekit.Open(ids, rosters, self, nil, app.Domain)
	if err != nil {
		return identity{}, fmt.Errorf("node: identity is not an owner of its roster's network: %w", err)
	}
	name := ids.extra.Name
	if name == "" {
		name = self.Name
	}
	return identity{Kit: n, Keypair: n.Identity.Keypair, Signer: n.Identity.Signer(), Network: n.Identity.Network, Roster: n.Roster, Name: name}, nil
}

func nodeName() string {
	return cleanNodeName(machineName())
}

func cleanNodeName(host string) string {
	name := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(host, ""))
	// A Mac's host name ends in its mDNS domain, which names nothing.
	if len(name) > len(".local") && strings.EqualFold(name[len(name)-len(".local"):], ".local") {
		name = name[:len(name)-len(".local")]
	}
	for len(name) > 64 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	if name == "" {
		return "Node"
	}
	return name
}

// writeFile replaces path atomically with data readable only by its owner.
func writeFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func identityOwner(id identity) bool {
	role, _, ok := id.Roster.Admit(id.Keypair.Public)
	if !ok || role != keywire.RoleOwner {
		return false
	}
	for _, owner := range id.Roster.Owners() {
		if owner.NoiseKey == id.Keypair.Public && owner.SigningKey == id.Signer.Public() {
			return true
		}
	}
	return false
}
