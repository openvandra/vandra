package node

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/openvandra/keywire/go"
)

// removeOwnerWithApp plans revoking target's verified linked desktop app key
// (if it is currently an admitted desktop app member) together with removing
// target on a throwaway in-memory copy of roster, then applies only the newly
// produced envelopes to roster in one atomic Apply/Save. That way policy
// refusals (self, genesis, chain) and store Save failures leave both the owner
// and its desktop app admitted, large rosters (>512 retained records) stay
// within Apply's batch bound, and a succeeding removal does not re-issue a
// member grant for the removed machine's desktop app while preserving
// unrelated paired devices.
func removeOwnerWithApp(roster *keywire.Roster, network keywire.NetworkID, self keywire.Signer, target keywire.Owner, now func() time.Time) error {
	if now == nil {
		now = time.Now
	}
	// keywire retires the genesis owner where another owner asks to remove
	// it, once in a Network's life and for good; Vandra offers no way to do
	// that, so it refuses as it always has. keywire refuses removing self.
	if target.SigningKey != self.Public() && network == keywire.GenesisNetwork(target.SigningKey, roster.Domain()) {
		return errors.New("the genesis owner cannot be removed")
	}
	before := roster.Records()
	have := make(map[[32]byte]struct{}, len(before))
	for _, env := range before {
		have[sha256.Sum256(env)] = struct{}{}
	}
	store := keywire.MemoryRosterStore()
	if err := store.Save(before); err != nil {
		return err
	}
	dry, err := keywire.OpenRoster(network, store, now, roster.Domain())
	if err != nil {
		return err
	}
	if appHex := decodeDeviceMeta(target.Meta).App; appHex != "" {
		if raw, err := hex.DecodeString(appHex); err == nil && len(raw) == 32 {
			appKey := keywire.Key(raw)
			for _, m := range dry.Members() {
				if m.Key == appKey && m.Name == appDeviceName {
					if err := dry.Grant(self, keywire.Grant{Kind: keywire.GrantRevoke, Noise: appKey}); err != nil {
						return err
					}
					break
				}
			}
		}
	}
	if err := dry.RemoveOwner(self, target.SigningKey); err != nil {
		return err
	}
	var added [][]byte
	for _, env := range dry.Records() {
		if _, ok := have[sha256.Sum256(env)]; !ok {
			added = append(added, env)
		}
	}
	res, err := roster.Apply(added)
	if err != nil {
		return err
	}
	for _, input := range res.Results {
		if !input.Accepted {
			return fmt.Errorf("owner removal rejected: %s", input.Code)
		}
	}
	return nil
}

// ownerPresent returns the NodeID of every owner currently in the roster,
// including conflicted owners, so cleanup never deletes state of a conflicted
// owner.
func ownerPresent(roster *keywire.Roster) map[keywire.NodeID]struct{} {
	owners := roster.Owners()
	present := make(map[keywire.NodeID]struct{}, len(owners))
	for _, owner := range owners {
		present[owner.Node] = struct{}{}
	}
	return present
}

func selfStillOwner(roster *keywire.Roster, self [32]byte) bool {
	for _, owner := range roster.Owners() {
		if owner.SigningKey == self {
			return true
		}
	}
	return false
}
