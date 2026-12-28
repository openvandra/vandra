package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
)

// Who may make which request, as the App decides before any handler runs:
// each refusal and each allowance the authorize step makes, by kind of
// caller.
func TestAuthorizeAdmitsEachCallerToWhatIsDeclaredForIt(t *testing.T) {
	devices := newFakeDevices()
	a := &App{Nodes: &testNodes{other: NodeInfo{ID: keywire.NodeID{2}}}, Devices: devices}
	peers := map[string]keywire.Peer{
		"device":    peerOf(1, keywire.RoleMember),
		"temporary": peerOf(2, keywire.RoleMember),
		// A device the Network no longer keeps, whose connection the
		// roster has yet to drop.
		"unkept":   peerOf(3, keywire.RoleMember),
		"node":     {Role: keywire.RoleOwner, Key: keywire.Key{4}, Node: keywire.NodeID{2}},
		"foreign":  {Role: keywire.RoleOwner, Key: keywire.Key{5}, Node: keywire.NodeID{9}},
		"guest":    {Role: keywire.RoleGuest, Key: keywire.Key{6}, Guest: &keywire.GuestPeer{}},
		"stranger": {Key: keywire.Key{7}},
	}
	devices.stand(peers["device"].Key.String(), "member")
	devices.stand(peers["temporary"].Key.String(), "temporary")
	const anyDevice = "device temporary unkept"
	for _, c := range []struct {
		kind    state.Kind
		names   string
		allowed string
	}{
		{state.KindCommand, "node.checkUpdate node.installUpdate node.updateAll session.create agent.update relay.connectCloudflare request.secret agent.refreshLimits message.send browser.open command.stop", anyDevice},
		{state.KindQuery, "browser.list transcript.from skill.list skill.searchRegistry skillSettings.get project.listSkillOverrides", anyDevice},
		{state.KindOpenChannel, "agent.signIn browser.view", anyDevice},
		{state.KindCommand, "session.send turn.cancel request.answer", anyDevice + " guest"},
		{state.KindQuery, "file.find git.changes", anyDevice + " guest"},
		{state.KindQuery, "plugin.op plugin.list plugin.info plugin.stats", "device"},
		{state.KindCommand, "plugin.enable plugin.disable plugin.grant plugin.revoke plugin.restart plugin.retry plugin.configure", "device"},
		{state.KindReadOutcome, "plugin.disable plugin.revoke plugin.restart plugin.retry plugin.configure", "device"},
		// Prompts are a kept device's to read and answer; never a guest's.
		{state.KindCommand, "prompt.answer", "device"},
		{state.KindQuery, "prompt.list", "device"},
		{state.KindSubscribe, "prompts", "device"},
		// Only a device the Network keeps changes how it is joined, lends
		// its engines or pairs devices.
		{state.KindCommand, "admission.configure admission.setPassword exit.offer exit.revoke exit.setExpiry exit.setParticipation exit.setErrors device.invite device.handoff pairing.answer router.save token.create token.revoke session.watch skill.save skill.delete skill.adopt skill.importGit skill.syncGit skillSettings.save project.setSkillOverrides", "device"},
		{state.KindQuery, "exit.hostEngines file.read skill.discover", "device"},
		{state.KindReadBlob, "file/00", "device"},
		{state.KindOpenChannel, "terminal.view provider.signIn", "device"},
		{state.KindQuery, "session.list session.read session.follow bridge.engines", anyDevice + " node"},
		{state.KindCommand, "session.follow", anyDevice + " node"},
		{state.KindQuery, "node.inspectUpdate provider.pull provider.stamps provider.changed provider.cleanup skill.stamps skill.pull skill.changed skillSettings.shared skillSettings.changed cloudflare.shared node.build antigravity.shared childDefaults.shared exit.shared session.act message.party voice.route", "node"},
		{state.KindQuery, "token.stamps token.pull token.changed token.query token.follow plugin.forwardOp", "node"},
		{state.KindCommand, "node.applyUpdate message.deliver bridge.release token.call", "node"},
		{state.KindOpenChannel, "bridge.turn bridge.resume", "node"},
		{state.KindOpenChannel, "voice.dictate", anyDevice + " node"},
		{state.KindQuery, "no.such session.create token.self", ""},
		{state.KindSubscribe, "sessions turns/abc requests tokens skills skill-settings project-skill-overrides", anyDevice},
		{state.KindSubscribe, "token-hashes", ""},
		{state.KindSubscribe, "messages share-state inbox", ""},
		{state.KindSubscribe, "share/0011", "guest"},
		{state.KindSubscribeLog, "transcript/abc", anyDevice + " node"},
		{state.KindSubscribeLog, "live-log/abc", anyDevice + " node"},
		{state.KindSubscribeLog, "agent-operations/x", anyDevice},
		{state.KindReadLog, "share/0011/transcript", "guest"},
		{state.KindReadBlob, "image/abc favicon/x", anyDevice},
		{state.KindWriteBlob, "upload/abc", anyDevice},
		{state.KindWriteBlob, "share/0011/upload", "guest"},
		{state.KindSubscribeFeed, "events", anyDevice + " node"},
		{state.KindSubscribeFeed, "token-calls", anyDevice},
	} {
		for _, name := range strings.Fields(c.names) {
			for who, peer := range peers {
				err := a.Authorize(context.Background(), state.AuthRequest{Peer: peer, Kind: c.kind, Name: name})
				if want := slices.Contains(strings.Fields(c.allowed), who); want != (err == nil) {
					t.Errorf("%s %s by %s: %v, want allowed %v", c.kind, name, who, err, want)
				}
			}
		}
	}
}

// asKeywire runs fn as keywire runs a request of name from peer: only once
// the App authorizes it, and refused as forbidden otherwise.
func asKeywire(a *App, peer keywire.Peer, kind state.Kind, name string, fn func() error) error {
	if err := a.Authorize(context.Background(), state.AuthRequest{Peer: peer, Kind: kind, Name: name}); err != nil {
		return &state.Rejection{Code: "forbidden", Message: err.Error()}
	}
	return fn()
}
