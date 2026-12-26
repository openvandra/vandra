package exit

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/openvandra/vandra/internal/apppb"
)

// PlanGroupID uses agy's native bucket families, independent of the
// display name. Only opaque group keys cross the lending boundary.
func PlanGroupID(w *apppb.LimitWindow) string {
	if w.Group == "" {
		return ""
	}
	switch w.Id {
	case "gemini-weekly", "gemini-5h":
		return "gemini"
	case "3p-weekly", "3p-5h":
		return "3p"
	}
	if w.Group == "gemini" || w.Group == "3p" {
		return w.Group
	}
	return opaqueKey("group-", w.Group)
}

func opaqueKey(prefix, key string) string {
	if suffix, ok := strings.CutPrefix(key, prefix); ok && len(suffix) == 24 && strings.Trim(suffix, "0123456789abcdef") == "" {
		return key
	}
	sum := sha256.Sum256([]byte(key))
	return prefix + hex.EncodeToString(sum[:12])
}

// PlanWindow keeps only known plan keys and local display text. Native
// labels, group names, arbitrary identifiers and unknown wire fields can
// contain private account metadata.
func PlanWindow(w *apppb.LimitWindow) *apppb.LimitWindow {
	id, label := w.Id, ""
	switch id {
	case "five_hour":
		label = "5 hours"
	case "seven_day":
		label = "Weekly"
	case "seven_day_opus":
		label = "Weekly · Opus"
	case "seven_day_sonnet":
		label = "Weekly · Sonnet"
	case "seven_day_overage_included":
		label = "Weekly · included overage"
	case "codex:primary", "codex:secondary":
	default:
		// An MCP reader also sanitizes listings from older hosts. Preserve
		// a previously sanitized key across both boundaries.
		id = opaqueKey("window-", id)
	}
	if label == "" {
		switch w.Kind {
		case apppb.LimitKind_LIMIT_KIND_FIVE_HOUR:
			label = "5 hours"
		case apppb.LimitKind_LIMIT_KIND_WEEK:
			label = "Weekly"
		case apppb.LimitKind_LIMIT_KIND_MODEL_WEEK:
			label = "Weekly · model"
		default:
			label = "Other"
		}
	}
	return &apppb.LimitWindow{Id: id, Group: PlanGroupID(w), Label: label, Kind: w.Kind, UsedFraction: w.UsedFraction, ResetsAtMs: w.ResetsAtMs, Status: w.Status, ObservedAtMs: w.ObservedAtMs, Agent: w.Agent}
}
