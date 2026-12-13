package exit

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/Bowl42/vandra/internal/apppb"
)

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
		suffix, ok := strings.CutPrefix(id, "window-")
		if !ok || len(suffix) != 24 || strings.Trim(suffix, "0123456789abcdef") != "" {
			sum := sha256.Sum256([]byte(id))
			id = "window-" + hex.EncodeToString(sum[:12])
		}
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
	return &apppb.LimitWindow{Id: id, Label: label, Kind: w.Kind, UsedFraction: w.UsedFraction, ResetsAtMs: w.ResetsAtMs, Status: w.Status, ObservedAtMs: w.ObservedAtMs, Agent: w.Agent}
}
