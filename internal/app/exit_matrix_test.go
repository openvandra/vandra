package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Exercise the registered application surface with a real redeemed identity.
func TestExitOperationRefusalMatrix(t *testing.T) {
	f := exitHost(t)
	kp, share, peer := f.redeem(t)
	cl := f.client(t, kp, share)
	queries := []string{sharedRouterQuery, routerChangedQuery,
		listSessionsQuery,
		readSessionQuery,
		transcriptFromQuery,
		transcriptBackQuery, transcriptFindQuery,
		partyQuery,
		actQuery,
		searchQuery,
		filesQuery,
		"relay.list",
		browserListQuery,
		browserOutlineQuery,
		browserScreenshotQuery,
		browserClipboardQuery,
		browserFrameableQuery,
		dirsQuery,
		fileReadQuery,
		worktreesQuery,
		branchQuery,
		changesQuery,
		providerModelsQuery,
		providerCatalogQuery,
		providerResolveQuery,
		"provider.cleanup",
		stampsQuery,
		pullQuery,
		changedQuery,
		sharedRelaysQuery,
		relaysChangedQuery,
		sharedVoiceQuery,
		voiceChangedQuery,
		sharedDefaultsQuery,
		defaultsChangedQuery,
		voiceReachQuery,
		sharedCloudflareQuery,
		cloudflareChangedQuery,
		buildQuery, releaseNotesQuery,
		"exit.status",
		"exit.hostEngines",
		"exit.shared",
	}
	for _, name := range queries {
		t.Run("query/"+name, func(t *testing.T) { _, err := cl.Query(f.ctx, name, nil); mustDenyExitOperation(t, err) })
	}
	commands := []string{
		deliverCommand, sendCommand, waitCommand, fileShowCommand,
		inviteQuery, handoffQuery, httpsQuery, "relay.set", connectCloudflareQuery, disconnectCloudflareQuery, cancelCloudflareQuery,
		"network.rename", "node.rename", lanQuery, lanAPIQuery, updateCheckQuery, updateInstallQuery, updateSetQuery,
		browserOpenQuery, browserActQuery, browserEvaluateCommand, browserConsoleCommand, browserMediaCommand, browserDownloadQuery, browserSelectedQuery, browserCheckQuery,
		passwordQuery, "admission.configure", addWorktreeQuery, openQuery, releaseQuery,
		"command.stop", "agent.discoverModels", "agent.refreshLimits", "file.prepare",
		"exit.offer", "exit.revoke", "exit.setExpiry", "exit.add", "exit.remove", "exit.setParticipation", "exit.setErrors",
		"share.invite", "share.revoke", "share.join", "share.leave",
	}
	for name := range f.app.commands() {
		commands = append(commands, name)
	}
	for i, name := range commands {
		t.Run("command/"+name, func(t *testing.T) {
			err := cl.Command(f.ctx, [16]byte{byte(i + 1)}, name, nil)
			mustDenyExitOperation(t, err)
		})
	}
	for _, name := range []string{browserViewChannel, "terminal.view", commandOutputChannel, voiceDictateChannel, "agent.signIn", "provider.signIn"} {
		t.Run("channel/"+name, func(t *testing.T) {
			ch, err := cl.OpenChannel(f.ctx, name, nil)
			if err == nil {
				_, err = ch.Recv(f.ctx)
				_ = ch.Close()
			}
			mustDenyExitOperation(t, err)
		})
	}
	for _, collection := range f.app.Collections() {
		name := collection.Name
		if collection.Prefix {
			name += "synthetic"
		}
		if name == "" {
			name = "sessions"
		}
		t.Run("state/"+name, func(t *testing.T) {
			sub, err := cl.Subscribe(f.ctx, name, nil)
			if err == nil {
				_, err = sub.Next(f.ctx)
				_ = sub.Close()
			}
			mustDenyExitOperation(t, err)
		})
	}
	for _, prefix := range []string{transcriptPrefix, liveLogPrefix, operationLogPrefix, "share/" + hexShare(peer.Guest.Share) + "/"} {
		t.Run("logs/"+prefix, func(t *testing.T) {
			sub, err := cl.SubscribeLog(f.ctx, prefix+"synthetic", state.LogFrom{})
			if err == nil {
				_, err = sub.Next(f.ctx)
				_ = sub.Close()
			}
			mustDenyExitOperation(t, err)
			_, err = cl.ReadLog(f.ctx, prefix+"synthetic", [16]byte{}, 0, 1)
			mustDenyExitOperation(t, err)
		})
	}
	for _, prefix := range []string{imagePrefix, subagentPrefix, faviconPrefix, filePrefix, "share/" + hexShare(peer.Guest.Share) + "/"} {
		t.Run("blob/"+prefix, func(t *testing.T) {
			_, err := cl.ReadBlob(f.ctx, prefix+"synthetic", io.Discard, state.BlobRead{})
			mustDenyExitOperation(t, err)
		})
	}
	for _, prefix := range []string{uploadPrefix, "share/" + hexShare(peer.Guest.Share) + "/"} {
		t.Run("write/"+prefix, func(t *testing.T) {
			_, err := cl.WriteBlob(f.ctx, prefix, bytes.NewReader([]byte("synthetic")), 9)
			mustDenyExitOperation(t, err)
		})
	}
	// keywire's generic replies are the documented exceptions, not authority.
	if _, err := cl.Info(f.ctx); err != nil {
		t.Fatal(err)
	}
	_, err := cl.Outcome(f.ctx, [16]byte{255})
	mustDenyExitOperation(t, err)
	conn, err := dialExit(f.ctx, f.offer, kp, share, nil, f.dialAddresses(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	rawCtx, cancel := context.WithTimeout(f.ctx, time.Second)
	defer cancel()
	st, err := conn.OpenStream(rawCtx)
	if err == nil {
		stop := context.AfterFunc(rawCtx, func() { st.Reset(keywire.CodeCancel) })
		_, err = st.Write([]byte("synthetic"))
		if err == nil {
			_, err = st.Read(make([]byte, 1))
		}
		stop()
		st.Reset(keywire.CodeCancel)
	}
	mustRefuseExit(t, err)
	var reset *keywire.ResetError
	if rawCtx.Err() != nil || !errors.As(err, &reset) || !reset.Remote {
		t.Fatalf("raw service was not refused by host: %v", err)
	}
	for _, service := range []byte{keywire.FirstExtensionService + 1, 255} {
		st, err := conn.OpenExtensionStream(rawCtx, service)
		if err == nil {
			stop := context.AfterFunc(rawCtx, func() { st.Reset(keywire.CodeCancel) })
			_, err = st.Write([]byte("synthetic"))
			if err == nil {
				_, err = st.Read(make([]byte, 1))
			}
			stop()
			st.Reset(keywire.CodeCancel)
		}
		mustRefuseExit(t, err)
		if rawCtx.Err() != nil {
			t.Fatal("extension service was not refused")
		}
	}
}

func TestExitUnlistedModelRefused(t *testing.T) {
	f := exitHost(t)
	kp, share, _ := f.redeem(t)
	cl := f.client(t, kp, share)
	for _, model := range []string{"synthetic-model", "unlisted-model"} {
		text := ""
		var refused *apppb.BridgeError
		err := exchangeBridge(f.ctx, cl, nil, &apppb.EngineOpen{Agent: "gate"}, &apppb.BridgeTurn{Model: model, Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "hello"}}}}, func(e *apppb.BridgeEvent) error {
			text += e.GetText()
			if e.GetError() != nil {
				refused = e.GetError()
			}
			return nil
		}, func(err error) error { return err })
		if model == "synthetic-model" {
			if err != nil || text == "" {
				t.Fatalf("listed model refused: %v", err)
			}
		} else {
			// Refused as a model not offered, for the agent to pick another.
			if err != nil || refused.GetKind() != apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED || refused.GetReason() != apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_MODEL_NOT_OFFERED {
				t.Fatalf("unlisted model: %v, %v", err, refused)
			}
			if text != "" {
				t.Fatal("unlisted model ran")
			}
		}
	}
}

func mustDenyExitOperation(t *testing.T, err error) {
	t.Helper()
	var failure *state.Failure
	var rejection *state.Rejection
	if errors.As(err, &failure) && (failure.Code == "forbidden" || failure.Code == "not_found") {
		return
	}
	if errors.As(err, &rejection) && rejection.Code == "forbidden" {
		return
	}
	t.Fatalf("wanted permission refusal, got %v", err)
}

func TestExitHiddenAndUnknownOwnModelsRefused(t *testing.T) {
	for _, hidden := range []bool{false, true} {
		name := "unknown catalog"
		if hidden {
			name = "all own providers hidden"
		}
		t.Run(name, func(t *testing.T) {
			f := exitHost(t)
			f.app.mu.Lock()
			if hidden {
				f.app.ownProviders["gate"] = []*apppb.AgentOwnProvider{{Id: "synthetic", Models: []string{"synthetic-model", "claude-x"}}}
			} else {
				delete(f.app.models, "gate")
			}
			f.app.mu.Unlock()
			if hidden {
				data, _ := proto.Marshal(&apppb.ModelIds{Ids: []string{"synthetic"}})
				if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error { return tx.Put(ownHidden, "gate", data) }); err != nil {
					t.Fatal(err)
				}
			}
			kp, share, _ := f.redeem(t)
			cl := f.client(t, kp, share)
			text := ""
			err := exchangeBridge(f.ctx, cl, nil, &apppb.EngineOpen{Agent: "gate"}, &apppb.BridgeTurn{Model: "synthetic-model", Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "hello"}}}}, func(e *apppb.BridgeEvent) error { text += e.GetText(); return nil }, func(err error) error { return err })
			mustRefuseExit(t, err)
			if text != "" {
				t.Fatal("hidden or unknown model ran")
			}
		})
	}
}
