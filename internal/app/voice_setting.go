package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net/url"
	"slices"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const maxVoiceFile = 64 << 10

type voiceSetting struct {
	Kind      apppb.VoiceEngineKind `json:"kind,omitempty"`
	Volc      *apppb.SaveVolcVoice  `json:"volc,omitempty"`
	Ws        *apppb.SaveWsVoice    `json:"ws,omitempty"`
	ChangedMs int64                 `json:"changed_ms,omitempty"`
	Removed   bool                  `json:"removed,omitempty"`
}

func (c voiceSetting) live() bool { return c.Kind != 0 && !c.Removed }

// voiceURLs tells whether urls are distinct engine addresses, at least
// one unless optional.
func voiceURLs(urls []string, optional bool) bool {
	if len(urls) == 0 {
		return optional
	}
	seen := make(map[string]bool, len(urls))
	for _, u := range urls {
		if seen[u] || !voiceURL(u) {
			return false
		}
		seen[u] = true
	}
	return true
}

func voiceURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= 2048 && (u.Scheme == "ws" || u.Scheme == "wss") && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

func voiceSecret(s string) bool {
	if len(s) > maxSecret {
		return false
	}
	for _, r := range s {
		if r < 0x21 || r > 0x7e {
			return false
		}
	}
	return true
}

func (c voiceSetting) valid() bool {
	if c.ChangedMs < 0 {
		return false
	}
	if c.Removed {
		return c.Kind == 0 && c.Volc == nil && c.Ws == nil
	}
	switch c.Kind {
	case apppb.VoiceEngineKind_VOICE_ENGINE_KIND_VOLC:
		v := c.Volc
		if v == nil || c.Ws != nil {
			return false
		}
		return voiceSecret(v.ApiKey) && voiceSecret(v.AppKey) && voiceSecret(v.AccessKey) && len(v.ResourceId) <= 256 && voiceSecret(v.ResourceId) && voiceURLs(v.Urls, true) && ((v.ApiKey != "" && v.AppKey == "" && v.AccessKey == "") || (v.ApiKey == "" && v.AppKey != "" && v.AccessKey != ""))
	case apppb.VoiceEngineKind_VOICE_ENGINE_KIND_WS:
		return c.Ws != nil && c.Volc == nil && voiceURLs(c.Ws.Urls, false) && voiceSecret(c.Ws.Token) && !c.Ws.ClearToken
	}
	return false
}

func voiceNewer(x, y voiceSetting) bool {
	if x.ChangedMs != y.ChangedMs {
		return x.ChangedMs > y.ChangedMs
	}
	if x.Removed != y.Removed {
		return x.Removed
	}
	xb, _ := json.Marshal(x)
	yb, _ := json.Marshal(y)
	xs, ys := sha256.Sum256(xb), sha256.Sum256(yb)
	return bytes.Compare(xs[:], ys[:]) > 0
}

// urls are the engine's own addresses, none where it has a default.
func (c voiceSetting) urls() []string {
	switch {
	case c.Volc != nil:
		return c.Volc.Urls
	case c.Ws != nil:
		return c.Ws.Urls
	}
	return nil
}

// fits tells whether c is small enough for the file that keeps it, which
// is read no further than maxVoiceFile.
func (c voiceSetting) fits() bool {
	b, err := json.Marshal(c)
	return err == nil && len(b) <= maxVoiceFile
}

// hasURL tells whether url is one of the addresses c is reached at.
func (c voiceSetting) hasURL(url string) bool {
	return slices.Contains(voiceTargets(c), url)
}

func (c voiceSetting) shared() *apppb.SharedVoice {
	return &apppb.SharedVoice{Kind: c.Kind, Volc: c.Volc, Ws: c.Ws, ChangedMs: c.ChangedMs, Removed: c.Removed}
}

func (c voiceSetting) row() *apppb.Voice {
	r := &apppb.Voice{Kind: c.Kind, ChangedMs: c.ChangedMs}
	if v := c.Volc; v != nil {
		secret := v.ApiKey
		if secret == "" {
			secret = v.AccessKey
		}
		hint := ""
		if len(secret) >= hintFrom {
			hint = "…" + secret[len(secret)-4:]
		}
		r.Volc = &apppb.VolcVoice{ResourceId: v.ResourceId, Urls: v.Urls, AppKey: v.AppKey, KeyHint: hint}
	}
	if v := c.Ws; v != nil {
		r.Ws = &apppb.WsVoice{Urls: v.Urls, TokenSet: v.Token != ""}
	}
	return r
}

func mergeVoice(m *apppb.SaveVoice, held voiceSetting) (voiceSetting, error) {
	c := voiceSetting{Kind: m.Kind}
	if m.Volc != nil {
		c.Volc = proto.Clone(m.Volc).(*apppb.SaveVolcVoice)
	}
	if m.Ws != nil {
		c.Ws = proto.Clone(m.Ws).(*apppb.SaveWsVoice)
	}
	if c.Kind == held.Kind {
		if c.Volc != nil && held.Volc != nil {
			if c.Volc.ApiKey == "" {
				c.Volc.ApiKey = held.Volc.ApiKey
			}
			if c.Volc.AccessKey == "" {
				c.Volc.AccessKey = held.Volc.AccessKey
			}
		}
		if c.Ws != nil && held.Ws != nil && c.Ws.Token == "" && !c.Ws.ClearToken {
			c.Ws.Token = held.Ws.Token
		}
	}
	if c.Ws != nil {
		if c.Ws.ClearToken && c.Ws.Token != "" {
			return voiceSetting{}, invalid("token and clear_token conflict")
		}
		c.Ws.ClearToken = false
	}
	if !c.valid() {
		return voiceSetting{}, invalid("invalid voice setting")
	}
	return c, nil
}
