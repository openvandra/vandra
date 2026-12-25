package node

import (
	"os"
	"os/user"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

type networkSettings struct{ id identity }

func (n networkSettings) RenameNetwork(name string) error {
	if !identityOwner(n.id) {
		return app.ErrNetworkUnavailable
	}
	return n.id.Roster.Grant(n.id.Signer, keywire.Grant{Kind: keywire.GrantNetwork, Name: name})
}

func seedNetworkName(id identity, name string, defaultName func() string) error {
	if _, named := id.Roster.NetworkName(); named || id.Network != keywire.GenesisNetwork(id.Signer.Public(), app.Domain) {
		return nil
	}
	if name == "" {
		name = defaultName()
	}
	return (networkSettings{id}).RenameNetwork(name)
}

func accountNetworkName() string {
	account, _ := user.Current()
	host, _ := os.Hostname()
	return defaultNetworkName(account, host)
}

func defaultNetworkName(account *user.User, host string) string {
	candidates := []string{host}
	if account != nil {
		full, _, _ := strings.Cut(account.Name, "\n")
		candidates = append([]string{full, account.Username}, candidates...)
	}
	for _, candidate := range candidates {
		name := strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, strings.ToValidUTF8(candidate, "")))
		for len(name) > 64 {
			_, size := utf8.DecodeLastRuneInString(name)
			name = name[:len(name)-size]
		}
		if name != "" {
			return name
		}
	}
	return "Network"
}
