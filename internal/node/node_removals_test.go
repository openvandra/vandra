package node

import (
	"errors"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

func TestRemoveOwnerRevokesLinkedDesktopAppKeepsPairedDevice(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	aSigner := keywire.NewSigner([32]byte{11})
	bSigner := keywire.NewSigner([32]byte{12})
	aKey, bKey := keywire.Key{11}, keywire.Key{12}
	appKey, phoneKey := keywire.Key{21}, keywire.Key{22}
	netID := keywire.GenesisNetwork(aSigner.Public(), app.Domain)

	store := &failingRosterStore{RosterStore: keywire.MemoryRosterStore()}
	r, err := keywire.OpenRoster(netID, store, func() time.Time { return now }, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		signer keywire.Signer
		grant  keywire.Grant
	}{
		{aSigner, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: aSigner.Public(), Noise: aKey, Name: "Alpha"}},
		{aSigner, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: bSigner.Public(), Noise: bKey, Name: "Beta"}},
		// Beta advertises its desktop app key in its node meta and grants both its
		// desktop app and an unrelated paired phone.
		{bSigner, keywire.Grant{Kind: keywire.GrantNode, Name: "Beta", Meta: nodeMeta(appKey)}},
		{bSigner, keywire.Grant{Kind: keywire.GrantMember, Noise: appKey, Name: appDeviceName, Expires: now.Add(24 * time.Hour)}},
		{bSigner, keywire.Grant{Kind: keywire.GrantMember, Noise: phoneKey, Name: "Phone", Expires: now.Add(24 * time.Hour)}},
	} {
		if err := r.Grant(step.signer, step.grant); err != nil {
			t.Fatal(err)
		}
	}

	var beta keywire.Owner
	for _, owner := range r.Owners() {
		if owner.SigningKey == bSigner.Public() {
			beta = owner
			break
		}
	}
	store.saveCalls = 0
	if err := removeOwnerWithApp(r, netID, aSigner, beta, func() time.Time { return now }); err != nil {
		t.Fatalf("remove Beta: %v", err)
	}
	if store.saveCalls != 1 {
		t.Fatalf("want exactly 1 live Save on removal, got %d", store.saveCalls)
	}
	if _, _, ok := r.Admit(bKey); ok {
		t.Fatal("removed owner still admitted")
	}
	if _, _, ok := r.Admit(appKey); ok {
		t.Fatal("removed machine's desktop app key remained admitted")
	}
	if _, _, ok := r.Admit(phoneKey); !ok {
		t.Fatal("unrelated paired device lost access when removing machine")
	}
	if selfStillOwner(r, bSigner.Public()) {
		t.Fatal("removed owner still reported as owner")
	}
	if !selfStillOwner(r, aSigner.Public()) {
		t.Fatal("remaining owner lost")
	}
	if _, ok := ownerPresent(r)[beta.Node]; ok {
		t.Fatal("removed owner still in ownerPresent")
	}
}

func TestRemoveOwnerRefusedPreservesLinkedDesktopApp(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	gSigner := keywire.NewSigner([32]byte{31})
	aSigner := keywire.NewSigner([32]byte{32})
	bSigner := keywire.NewSigner([32]byte{33})
	gKey, aKey, bKey := keywire.Key{31}, keywire.Key{32}, keywire.Key{33}
	gApp, aApp, bApp := keywire.Key{41}, keywire.Key{42}, keywire.Key{43}
	netID := keywire.GenesisNetwork(gSigner.Public(), app.Domain)

	store := &failingRosterStore{RosterStore: keywire.MemoryRosterStore()}
	r, err := keywire.OpenRoster(netID, store, func() time.Time { return now }, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		signer keywire.Signer
		grant  keywire.Grant
	}{
		{gSigner, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: gSigner.Public(), Noise: gKey, Name: "Genesis"}},
		{gSigner, keywire.Grant{Kind: keywire.GrantNode, Name: "Genesis", Meta: nodeMeta(gApp)}},
		{gSigner, keywire.Grant{Kind: keywire.GrantMember, Noise: gApp, Name: appDeviceName, Expires: now.Add(24 * time.Hour)}},
		{gSigner, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: aSigner.Public(), Noise: aKey, Name: "Alpha"}},
		{aSigner, keywire.Grant{Kind: keywire.GrantNode, Name: "Alpha", Meta: nodeMeta(aApp)}},
		{aSigner, keywire.Grant{Kind: keywire.GrantMember, Noise: aApp, Name: appDeviceName, Expires: now.Add(24 * time.Hour)}},
		{aSigner, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: bSigner.Public(), Noise: bKey, Name: "Beta"}},
		{bSigner, keywire.Grant{Kind: keywire.GrantNode, Name: "Beta", Meta: nodeMeta(bApp)}},
		{bSigner, keywire.Grant{Kind: keywire.GrantMember, Noise: bApp, Name: appDeviceName, Expires: now.Add(24 * time.Hour)}},
	} {
		if err := r.Grant(step.signer, step.grant); err != nil {
			t.Fatal(err)
		}
	}

	ownerOf := func(sig [32]byte) keywire.Owner {
		t.Helper()
		for _, o := range r.Owners() {
			if o.SigningKey == sig {
				return o
			}
		}
		t.Fatalf("owner not found")
		return keywire.Owner{}
	}

	cases := []struct {
		name      string
		signer    keywire.Signer
		target    keywire.Owner
		targetApp keywire.Key
	}{
		{"self", bSigner, ownerOf(bSigner.Public()), bApp},
		{"genesis self", gSigner, ownerOf(gSigner.Public()), gApp},
		{"chain", bSigner, ownerOf(aSigner.Public()), aApp},
	}
	for _, tc := range cases {
		if err := removeOwnerWithApp(r, netID, tc.signer, tc.target, func() time.Time { return now }); err == nil {
			t.Fatalf("%s: expected removal refusal", tc.name)
		}
		if _, _, ok := r.Admit(tc.target.NoiseKey); !ok {
			t.Fatalf("%s: owner lost admission after refused removal", tc.name)
		}
		if _, _, ok := r.Admit(tc.targetApp); !ok {
			t.Fatalf("%s: linked desktop app lost admission after refused removal", tc.name)
		}
	}
}

type failingRosterStore struct {
	keywire.RosterStore
	saveCalls int
	failErr   error
}

func (s *failingRosterStore) Save(records [][]byte) error {
	s.saveCalls++
	if s.failErr != nil {
		return s.failErr
	}
	return s.RosterStore.Save(records)
}

func TestRemoveOwnerStoreFailurePreservesOwnerAndApp(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	aSigner := keywire.NewSigner([32]byte{51})
	bSigner := keywire.NewSigner([32]byte{52})
	aKey, bKey, appKey := keywire.Key{51}, keywire.Key{52}, keywire.Key{53}
	netID := keywire.GenesisNetwork(aSigner.Public(), app.Domain)

	store := &failingRosterStore{RosterStore: keywire.MemoryRosterStore()}
	clock := func() time.Time { return now }
	r, err := keywire.OpenRoster(netID, store, clock, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		signer keywire.Signer
		grant  keywire.Grant
	}{
		{aSigner, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: aSigner.Public(), Noise: aKey, Name: "Alpha"}},
		{aSigner, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: bSigner.Public(), Noise: bKey, Name: "Beta"}},
		{bSigner, keywire.Grant{Kind: keywire.GrantNode, Name: "Beta", Meta: nodeMeta(appKey)}},
		{bSigner, keywire.Grant{Kind: keywire.GrantMember, Noise: appKey, Name: appDeviceName, Expires: now.Add(24 * time.Hour)}},
	} {
		if err := r.Grant(step.signer, step.grant); err != nil {
			t.Fatal(err)
		}
	}

	var beta keywire.Owner
	for _, o := range r.Owners() {
		if o.SigningKey == bSigner.Public() {
			beta = o
			break
		}
	}
	errInjected := errors.New("simulated store save failure")
	store.saveCalls = 0
	store.failErr = errInjected
	if err := removeOwnerWithApp(r, netID, aSigner, beta, clock); !errors.Is(err, errInjected) {
		t.Fatalf("want injected store error, got %v", err)
	}
	if store.saveCalls != 1 {
		t.Fatalf("want Save reached once, got %d", store.saveCalls)
	}
	// In-memory state must leave both Beta and its desktop app admitted.
	if _, _, ok := r.Admit(bKey); !ok {
		t.Fatal("owner lost admission in memory after store failure")
	}
	if _, _, ok := r.Admit(appKey); !ok {
		t.Fatal("linked desktop app lost admission in memory after store failure")
	}
	// Reopening the store must also leave both admitted.
	store.failErr = nil
	reopened, err := keywire.OpenRoster(netID, store, clock, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := reopened.Admit(bKey); !ok {
		t.Fatal("owner lost admission after reopening store")
	}
	if _, _, ok := reopened.Admit(appKey); !ok {
		t.Fatal("linked desktop app lost admission after reopening store")
	}
}

func TestRemoveOwnerWithOver512RetainedRecords(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	aSigner := keywire.NewSigner([32]byte{61})
	bSigner := keywire.NewSigner([32]byte{62})
	aKey, bKey := keywire.Key{61}, keywire.Key{62}
	appKey, phoneKey := keywire.Key{63}, keywire.Key{64}
	netID := keywire.GenesisNetwork(aSigner.Public(), app.Domain)

	store := &failingRosterStore{RosterStore: keywire.MemoryRosterStore()}
	clock := func() time.Time { return now }
	r, err := keywire.OpenRoster(netID, store, clock, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		signer keywire.Signer
		grant  keywire.Grant
	}{
		{aSigner, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: aSigner.Public(), Noise: aKey, Name: "Alpha"}},
		{aSigner, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: bSigner.Public(), Noise: bKey, Name: "Beta"}},
		{bSigner, keywire.Grant{Kind: keywire.GrantNode, Name: "Beta", Meta: nodeMeta(appKey)}},
		{bSigner, keywire.Grant{Kind: keywire.GrantMember, Noise: appKey, Name: appDeviceName, Expires: now.Add(24 * time.Hour)}},
		{bSigner, keywire.Grant{Kind: keywire.GrantMember, Noise: phoneKey, Name: "Phone", Expires: now.Add(24 * time.Hour)}},
	} {
		if err := r.Grant(step.signer, step.grant); err != nil {
			t.Fatal(err)
		}
	}
	// Fill the roster past Apply's 512-record batch limit (400 revokes + 150
	// admitted members signed by Alpha, well within per-kind limits).
	for i := range 400 {
		var k keywire.Key
		k[0] = 0x80
		k[1] = byte(i >> 8)
		k[2] = byte(i)
		if err := r.Grant(aSigner, keywire.Grant{Kind: keywire.GrantRevoke, Noise: k}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 150 {
		var k keywire.Key
		k[0] = 0x90
		k[1] = byte(i >> 8)
		k[2] = byte(i)
		if err := r.Grant(aSigner, keywire.Grant{Kind: keywire.GrantMember, Noise: k, Name: "Device", Expires: now.Add(24 * time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}

	var beta keywire.Owner
	for _, o := range r.Owners() {
		if o.SigningKey == bSigner.Public() {
			beta = o
			break
		}
	}
	store.saveCalls = 0
	if err := removeOwnerWithApp(r, netID, aSigner, beta, clock); err != nil {
		t.Fatalf("remove Beta on >512-record roster: %v", err)
	}
	if store.saveCalls != 1 {
		t.Fatalf("want 1 Save, got %d", store.saveCalls)
	}
	if got := len(r.Records()); got <= 512 {
		t.Fatalf("expected >512 retained records after removal, got %d", got)
	}
	if _, _, ok := r.Admit(bKey); ok {
		t.Fatal("removed owner still admitted")
	}
	if _, _, ok := r.Admit(appKey); ok {
		t.Fatal("removed machine's desktop app key remained admitted")
	}
	if _, _, ok := r.Admit(phoneKey); !ok {
		t.Fatal("unrelated paired device lost access on large-roster removal")
	}
}

func TestRemoveGenesisOwnerRetiresRevokesAppKeepsPairedDeviceAndName(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	clock := func() time.Time { return now }
	gSigner := keywire.NewSigner([32]byte{71})
	aSigner := keywire.NewSigner([32]byte{72})
	bSigner := keywire.NewSigner([32]byte{73})
	dSigner := keywire.NewSigner([32]byte{74})
	gKey, aKey, bKey, dKey := keywire.Key{71}, keywire.Key{72}, keywire.Key{73}, keywire.Key{74}
	gApp, phoneKey := keywire.Key{81}, keywire.Key{82}
	netID := keywire.GenesisNetwork(gSigner.Public(), app.Domain)

	store := &failingRosterStore{RosterStore: keywire.MemoryRosterStore()}
	r, err := keywire.OpenRoster(netID, store, clock, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		signer keywire.Signer
		grant  keywire.Grant
	}{
		{gSigner, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: gSigner.Public(), Noise: gKey, Name: "Genesis"}},
		{gSigner, keywire.Grant{Kind: keywire.GrantNode, Name: "Genesis", Meta: nodeMeta(gApp)}},
		{gSigner, keywire.Grant{Kind: keywire.GrantNetwork, Name: "Home"}},
		{gSigner, keywire.Grant{Kind: keywire.GrantMember, Noise: gApp, Name: appDeviceName, Expires: now.Add(24 * time.Hour)}},
		{gSigner, keywire.Grant{Kind: keywire.GrantMember, Noise: phoneKey, Name: "Phone", Expires: now.Add(24 * time.Hour)}},
		{gSigner, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: aSigner.Public(), Noise: aKey, Name: "Alpha"}},
		{aSigner, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: bSigner.Public(), Noise: bKey, Name: "Beta"}},
		{gSigner, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: dSigner.Public(), Noise: dKey, Name: "Delta"}},
	} {
		if err := r.Grant(step.signer, step.grant); err != nil {
			t.Fatal(err)
		}
	}

	var genesis keywire.Owner
	for _, owner := range r.Owners() {
		if owner.SigningKey == gSigner.Public() {
			genesis = owner
			break
		}
	}

	// Even a grandchild owner (Beta, added by Alpha) can remove Genesis.
	store.saveCalls = 0
	if err := removeOwnerWithApp(r, netID, bSigner, genesis, clock); err != nil {
		t.Fatalf("remove Genesis: %v", err)
	}
	if store.saveCalls != 1 {
		t.Fatalf("want exactly 1 live Save on genesis removal, got %d", store.saveCalls)
	}
	if !r.Retired() || r.Orphaned() {
		t.Fatalf("retired=%v orphaned=%v", r.Retired(), r.Orphaned())
	}
	if _, _, ok := r.Admit(gKey); ok {
		t.Fatal("removed genesis owner still admitted")
	}
	if _, _, ok := r.Admit(gApp); ok {
		t.Fatal("removed genesis machine's desktop app key remained admitted")
	}
	if _, _, ok := r.Admit(phoneKey); !ok {
		t.Fatal("unrelated paired device lost access when removing genesis")
	}
	if selfStillOwner(r, gSigner.Public()) {
		t.Fatal("removed genesis owner still reported as owner")
	}
	if _, ok := ownerPresent(r)[genesis.Node]; ok {
		t.Fatal("removed genesis owner still in ownerPresent")
	}
	for _, sig := range [][32]byte{aSigner.Public(), bSigner.Public(), dSigner.Public()} {
		if !selfStillOwner(r, sig) {
			t.Fatal("surviving owner lost after genesis removal")
		}
	}
	if name, ok := r.NetworkName(); !ok || name != "Home" {
		t.Fatalf("network name lost after genesis removal: %q %v", name, ok)
	}
	// Remaining owners can still rename the Network and manage owners.
	if err := r.Grant(bSigner, keywire.Grant{Kind: keywire.GrantNetwork, Name: "Renamed"}); err != nil {
		t.Fatalf("rename after genesis removal: %v", err)
	}
	if name, ok := r.NetworkName(); !ok || name != "Renamed" {
		t.Fatalf("rename did not apply: %q %v", name, ok)
	}
	// Removing genesis a second time is refused.
	if err := removeOwnerWithApp(r, netID, aSigner, genesis, clock); err == nil {
		t.Fatal("expected second genesis removal to be refused")
	}
	// Retired genesis key cannot add a new owner.
	rogue := keywire.NewSigner([32]byte{75})
	_ = r.Grant(gSigner, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: rogue.Public(), Noise: keywire.Key{75}, Name: "Rogue"})
	if _, _, ok := r.Admit(keywire.Key{75}); ok {
		t.Fatal("owner added by retired genesis key was admitted")
	}
	// Chain constraint still applies after retirement (Beta depends on Alpha),
	// while a sibling root (Delta) can remove Alpha without losing Beta.
	var alpha keywire.Owner
	for _, owner := range r.Owners() {
		if owner.SigningKey == aSigner.Public() {
			alpha = owner
			break
		}
	}
	if err := removeOwnerWithApp(r, netID, bSigner, alpha, clock); err == nil {
		t.Fatal("expected chain refusal for Beta removing Alpha")
	}
	if err := removeOwnerWithApp(r, netID, dSigner, alpha, clock); err != nil {
		t.Fatalf("sibling root removing Alpha failed: %v", err)
	}
	if selfStillOwner(r, aSigner.Public()) {
		t.Fatal("Alpha remained an owner")
	}
	if !selfStillOwner(r, bSigner.Public()) || !selfStillOwner(r, dSigner.Public()) {
		t.Fatal("Beta or Delta lost after Alpha removal")
	}
}

func TestRemoveGenesisOwnerStoreFailurePreservesGenesisAndApp(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	clock := func() time.Time { return now }
	gSigner := keywire.NewSigner([32]byte{85})
	aSigner := keywire.NewSigner([32]byte{86})
	gKey, aKey, gApp := keywire.Key{85}, keywire.Key{86}, keywire.Key{87}
	netID := keywire.GenesisNetwork(gSigner.Public(), app.Domain)

	store := &failingRosterStore{RosterStore: keywire.MemoryRosterStore()}
	r, err := keywire.OpenRoster(netID, store, clock, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		signer keywire.Signer
		grant  keywire.Grant
	}{
		{gSigner, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: gSigner.Public(), Noise: gKey, Name: "Genesis"}},
		{gSigner, keywire.Grant{Kind: keywire.GrantNode, Name: "Genesis", Meta: nodeMeta(gApp)}},
		{gSigner, keywire.Grant{Kind: keywire.GrantMember, Noise: gApp, Name: appDeviceName, Expires: now.Add(24 * time.Hour)}},
		{gSigner, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: aSigner.Public(), Noise: aKey, Name: "Alpha"}},
	} {
		if err := r.Grant(step.signer, step.grant); err != nil {
			t.Fatal(err)
		}
	}

	var genesis keywire.Owner
	for _, o := range r.Owners() {
		if o.SigningKey == gSigner.Public() {
			genesis = o
			break
		}
	}
	errInjected := errors.New("simulated store save failure")
	store.saveCalls = 0
	store.failErr = errInjected
	if err := removeOwnerWithApp(r, netID, aSigner, genesis, clock); !errors.Is(err, errInjected) {
		t.Fatalf("want injected store error, got %v", err)
	}
	if store.saveCalls != 1 {
		t.Fatalf("want Save reached once, got %d", store.saveCalls)
	}
	if r.Retired() {
		t.Fatal("roster marked retired in memory after store failure")
	}
	if _, _, ok := r.Admit(gKey); !ok {
		t.Fatal("genesis owner lost admission in memory after store failure")
	}
	if _, _, ok := r.Admit(gApp); !ok {
		t.Fatal("genesis desktop app lost admission in memory after store failure")
	}
	store.failErr = nil
	reopened, err := keywire.OpenRoster(netID, store, clock, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Retired() {
		t.Fatal("roster marked retired after reopening store")
	}
	if _, _, ok := reopened.Admit(gKey); !ok {
		t.Fatal("genesis owner lost admission after reopening store")
	}
	if _, _, ok := reopened.Admit(gApp); !ok {
		t.Fatal("genesis desktop app lost admission after reopening store")
	}
}
