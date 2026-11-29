package app

import (
	"bytes"
	"context"
	"sync"
	"testing"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestTheNewestBuildLeadsAndTheLowestNodeBreaksATie(t *testing.T) {
	low, high := keywire.NodeID{1}, keywire.NodeID{2}
	for _, tc := range []struct {
		name      string
		cs        []candidate
		leaderIdx int
	}{
		{"newest", []candidate{{low, 100}, {high, 200}}, 1},
		{"tie", []candidate{{high, 200}, {low, 200}}, 1},
		{"unstamped", []candidate{{low, 0}, {high, 1}}, 1},
	} {
		if got := elected(tc.cs); got != tc.cs[tc.leaderIdx] {
			t.Errorf("%s: elected %v", tc.name, got)
		}
	}
}

// testChore is a chore whose readiness each test App is given.
const testChore = "test-chore"

var testReadiness sync.Map // by *App

func init() {
	chores[testChore] = func(a *App) string {
		v, _ := testReadiness.Load(a)
		s, _ := v.(string)
		return s
	}
}

func TestNodesThatReachEachOtherAgreeOnTheLeader(t *testing.T) {
	for _, tc := range []struct {
		name               string
		one, two           int64
		oneReady, twoReady string
		oneLeads           func(oneID, twoID keywire.NodeID) bool
		oneIsolate         bool
	}{
		{"one newer", 300, 200, "v", "v", func(_, _ keywire.NodeID) bool { return true }, false},
		{"two newer", 200, 300, "v", "v", func(_, _ keywire.NodeID) bool { return false }, false},
		{"tie", 200, 200, "v", "v", func(o, w keywire.NodeID) bool { return bytes.Compare(o[:], w[:]) < 0 }, false},
		{"two unreachable", 100, 300, "v", "v", func(_, _ keywire.NodeID) bool { return true }, true},
		{"two newer but unable", 100, 300, "v", "", func(_, _ keywire.NodeID) bool { return true }, false},
		{"one newer but unable", 300, 100, "", "v", func(_, _ keywire.NodeID) bool { return false }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			builds := []int64{tc.one, tc.two}
			ready := []string{tc.oneReady, tc.twoReady}
			made := 0
			one, two, oneNodes, twoNodes := newNodeFixtures(t, func(a *App) {
				a.Build = builds[made]
				testReadiness.Store(a, ready[made])
				made++
			})
			t.Cleanup(func() { testReadiness.Delete(one.app); testReadiness.Delete(two.app) })
			if tc.oneIsolate {
				oneNodes.setDown(true)
			}
			want := tc.oneLeads(oneNodes.self, twoNodes.self)
			if got := one.app.leads(one.ctx, testChore); got != want {
				t.Fatalf("one leads %v, want %v", got, want)
			}
			if tc.oneIsolate {
				return
			}
			if got := two.app.leads(two.ctx, testChore); got == want {
				t.Fatalf("both lead or neither: two %v", got)
			}
		})
	}
}

// outsiders are peers other than the Network's other Nodes.
func outsiders() map[string]keywire.Peer {
	stranger, _ := keywire.GenerateKeypair()
	return map[string]keywire.Peer{
		"a device of the Network":  {Role: keywire.RoleMember, Key: stranger.Public},
		"a guest":                  {Role: keywire.RoleGuest, Key: stranger.Public, Guest: &keywire.GuestPeer{}},
		"a stranger":               {Key: stranger.Public},
		"a Node not on the roster": {Role: keywire.RoleOwner, Key: stranger.Public, Node: keywire.NodeID{9}},
	}
}

func TestOnlyTheNetworksNodesLearnABuild(t *testing.T) {
	a := &App{Nodes: &testNodes{other: NodeInfo{ID: keywire.NodeID{2}}}, Build: 100}
	for name, peer := range outsiders() {
		if _, err := (buildTeller{a}).Query(context.Background(), peer, nil); err == nil {
			t.Errorf("%s learnt the build", name)
		} else {
			refusedAs(t, "forbidden", err)
		}
	}
	testReadiness.Store(a, "v")
	defer testReadiness.Delete(a)
	b, err := buildTeller{a}.Query(context.Background(), keywire.Peer{Role: keywire.RoleOwner, Node: keywire.NodeID{2}}, mustMarshal(&apppb.GetNodeBuild{Chore: testChore}))
	m := &apppb.NodeBuild{}
	if err != nil || proto.Unmarshal(b, m) != nil || m.GetBuilt() != 100 || m.GetReady() != "v" {
		t.Fatalf("the Network's Node got %v, %v", m, err)
	}
}
