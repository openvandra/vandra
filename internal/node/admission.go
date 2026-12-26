package node

import (
	"context"
	"sync"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/admission"
)

const entryTries = 5
const maxAdmissionPlugins = 16

// AdmissionPlugin declares an external knock verifier command on this Node.
// The reserved password plugin is managed through the existing password control.
type AdmissionPlugin struct {
	ID   string
	Argv []string
}

type admissionVerifier struct {
	plugin  *admission.Plugin
	enabled func() bool
	tries   int
}

type admissions struct {
	mu      sync.Mutex
	plugins []*admissionVerifier
	tries   int
	since   time.Time
	now     func() time.Time
}

func (a *admissions) verify(ctx context.Context, p keywire.Pairing) (string, string, bool) {
	data := decodePairData(p.Request.Data)
	nodeName := ""
	origin, _ := ctx.Value(pairingOrigin{}).(string)
	if p.Request.Kind == keywire.PairNode {
		origin, _ = ctx.Value(nodeEnrollmentOrigin{}).(string)
		if origin == "" || data.Admission != "oidc" || data.Password != "" || p.Request.Name == "" || cleanNodeName(p.Request.Name) != p.Request.Name {
			return "", "", false
		}
		nodeName = p.Request.Name
	} else if p.Request.Kind != keywire.PairDevice {
		return "", "", false
	}
	id, evidence := data.Admission, data.Evidence
	if data.Password != "" {
		id, evidence = "password", []byte(data.Password)
	}
	if id == "" || len(evidence) > admission.MaxEvidence {
		return "", "", false
	}
	var chosen *admissionVerifier
	for _, v := range a.plugins {
		if v.plugin.ID() == id {
			chosen = v
			break
		}
	}
	if chosen == nil || !chosen.enabled() {
		return "", "", false
	}
	a.mu.Lock()
	now := a.now()
	if now.Sub(a.since) >= time.Minute {
		a.tries, a.since = 0, now
		for _, v := range a.plugins {
			v.tries = 0
		}
	}
	if a.tries >= entryTries || chosen.tries >= entryTries {
		a.mu.Unlock()
		return "", "", false
	}
	window := a.since
	a.tries++
	chosen.tries++
	a.mu.Unlock()
	version := chosen.plugin.ConfigurationVersion()
	decision, err := chosen.plugin.Verify(ctx, admission.Verification{Evidence: evidence, DevicePublicKey: p.Key.String(), Origin: origin, NodeName: nodeName})
	if err != nil || !decision.Allow || !chosen.enabled() || !chosen.plugin.ConfigurationCurrent(version) {
		return "", "", false
	}

	a.mu.Lock()
	if a.since.Equal(window) {
		a.tries--
		chosen.tries--
	}
	a.mu.Unlock()
	return id, decision.Subject, true
}
