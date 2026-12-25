package app

import (
	"context"
	"strings"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

func chooseExitPrivacy(s *apppb.Session, choice *string) error {
	if choice == nil {
		return nil
	}
	switch *choice {
	case "", "private", "sealed", "private-strict", "sealed-strict":
		s.ExitPrivacy = *choice
		s.ExitSwapWarning = false
		return nil
	}
	return invalid("unknown Exit privacy setting")
}

// inheritExitPrivacy gives child its parent's Exit privacy, refusing a
// setting chosen for it that protects less: a worker a private session
// starts must not send its turns to an Exit in the clear.
func (a *App) inheritExitPrivacy(tx state.Tx, child *apppb.Session, parent string, chosen bool) error {
	p, _, err := a.sessionOn(parent)
	if err != nil {
		return err
	}
	ps, err := loadSession(tx, p.Session.String())
	if err != nil {
		return err
	}
	if !chosen {
		child.ExitPrivacy = ps.ExitPrivacy
		return nil
	}
	if !atLeast(child.ExitPrivacy, ps.ExitPrivacy) {
		return invalid("a child session cannot protect its Exit turns less than its parent")
	}
	return nil
}

// atLeast reports whether Exit privacy setting got protects as much as want:
// as high a level, and strict if want is.
func atLeast(got, want string) bool {
	level := func(s string) int {
		switch strings.TrimSuffix(s, "-strict") {
		case "private":
			return 1
		case "sealed":
			return 2
		}
		return 0
	}
	strict := func(s string) bool { return strings.HasSuffix(s, "-strict") }
	return level(got) >= level(want) && (strict(got) || !strict(want))
}

// exitPrivacyOf is session's Exit privacy setting, "" for none.
func (a *App) exitPrivacyOf(ctx context.Context, session string) (string, error) {
	var setting string
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, session)
		setting = s.GetExitPrivacy()
		return err
	})
	return setting, err
}

type exitPolicyKey struct{}
type exitPolicy struct {
	strict bool
	warn   func(bool) error
}

func (a *App) exitPrivacy(ctx context.Context, id string, open *apppb.EngineOpen) (context.Context, error) {
	if id == "" {
		return ctx, nil
	}
	var setting string
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, id)
		if err == nil {
			setting = s.ExitPrivacy
		}
		return err
	})
	if err != nil || setting == "" {
		return ctx, err
	}
	switch setting {
	case "private", "private-strict":
		open.RequireProtection = apppb.ProtectionRequirement_PROTECTION_REQUIREMENT_EPHEMERAL_OK
	case "sealed", "sealed-strict":
		open.RequireProtection = apppb.ProtectionRequirement_PROTECTION_REQUIREMENT_AT_REST_SEALED
	default:
		return ctx, invalid("unknown Exit privacy setting")
	}
	open.AttestVersion = 1
	policy := exitPolicy{strict: setting == "private-strict" || setting == "sealed-strict", warn: func(warn bool) error {
		return a.srv.Update(ctx, func(tx state.Tx) error {
			s, err := loadSession(tx, id)
			if err != nil {
				return err
			}
			if s.ExitPrivacy != setting {
				return unprotectedExit
			}
			if s.ExitSwapWarning == warn {
				return nil
			}
			s.ExitSwapWarning = warn
			return saveSession(tx, s)
		})
	}}
	return context.WithValue(ctx, exitPolicyKey{}, policy), nil
}

var unprotectedExit = &state.Failure{Code: "refused", Message: "Exit not protected"}

// A resumed stream is a new channel and needs its own live attestation.
func writeBridgeTurn(ctx context.Context, ch state.Channel, open *apppb.EngineOpen, b []byte) error {
	if open.RequireProtection != 0 {
		wait, cancel := context.WithTimeout(ctx, 2*time.Second)
		frame, err := bridge.ReadChunked(wait, ch, 4096)
		timedOut := wait.Err() != nil && ctx.Err() == nil
		cancel()
		// An Exit that never attests is unprotected; a dropped link or a
		// refused grant is told as itself, to be tried again or not.
		if err != nil && !timedOut {
			return err
		}
		a := new(apppb.ExitAttestation)
		if err != nil || proto.Unmarshal(frame, a) != nil || len(a.ProtoReflect().GetUnknown()) != 0 ||
			a.Version != 1 || open.AttestVersion < 1 || a.Agent != open.Agent || a.Provider != open.Provider ||
			len(a.PluginGen) != 16 || len(a.RootId) != 32 || len(a.VaultId) != 32 ||
			!a.CliVerified || !bridge.AllowsProtection(open.RequireProtection, a.Level) {
			return unprotectedExit
		}
		policy, _ := ctx.Value(exitPolicyKey{}).(exitPolicy)
		var warn bool
		switch a.Swap {
		case apppb.SwapStatus_SWAP_STATUS_DISABLED, apppb.SwapStatus_SWAP_STATUS_ENCRYPTED:
		case apppb.SwapStatus_SWAP_STATUS_UNSPECIFIED, apppb.SwapStatus_SWAP_STATUS_UNENCRYPTED:
			warn = true
		default:
			return unprotectedExit
		}
		if warn && policy.strict || policy.warn != nil && policy.warn(warn) != nil {
			return unprotectedExit
		}
	}
	return bridge.WriteChunked(ctx, ch, b)
}
