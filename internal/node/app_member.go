package node

import (
	"bytes"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/nodekit"
)

func (d *devices) grantMember(key keywire.Key, name string, meta []byte) (bool, error) {
	now := d.now()
	for _, member := range d.roster.Members() {
		if member.Key == key && bytes.Equal(member.Meta, meta) && member.Name == name && member.ExpiresMs >= uint64(now.Add(nodekit.DefaultRenewBefore).UnixMilli()) {
			return false, nil
		}
	}
	err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantMember, Noise: key, Name: name, Meta: meta, Expires: now.Add(nodekit.DefaultMemberLifetime)})
	return err == nil, err
}
