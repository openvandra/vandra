package bridge

import (
	"context"
	"encoding/hex"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// QuietEnv strips inherited CLI tracing, including exporters configured by
// the host, and Node.js options that could write a heap or trace to disk.
func QuietEnv(env []string) []string {
	env = slices.DeleteFunc(env, func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return tracing(key)
	})
	return append(env, "RUST_LOG=warn")
}

func tracing(key string) bool {
	key = strings.ToUpper(key)
	return strings.HasPrefix(key, "DEBUG") || strings.HasPrefix(key, "OTEL_") || strings.HasPrefix(key, "CLAUDE_CODE_DEBUG") ||
		key == "ANTHROPIC_LOG" || key == "RUST_LOG" || key == "NODE_OPTIONS" || key == "NODE_DEBUG" ||
		key == "NODE_V8_COVERAGE" || key == "NODE_REDIRECT_WARNINGS" || key == "NODE_REPL_HISTORY"
}

// QuietProcess applies QuietEnv to this process, for an Exit's plugin: the
// agents it starts inherit it.
func QuietProcess() {
	for _, entry := range os.Environ() {
		if key, _, _ := strings.Cut(entry, "="); tracing(key) {
			_ = os.Unsetenv(key)
		}
	}
	_ = os.Setenv("RUST_LOG", "warn")
}

const failureFields = " cause status waited took"

var events = map[string]string{
	"legacy epoch corrupt":                            "",
	"legacy epoch unavailable":                        "",
	"legacy kept unavailable":                         "count",
	"legacy kept deleted":                             "deleted bytes",
	"legacy claim refused":                            "",
	"seal":                                            "outcome reason",
	"seal key ignored":                                "reason",
	"Exit swap protection unverified":                 "",
	"Exit storage unavailable, plaintext may persist": "",
	"Exit session storage cleanup failed":             "",
	"Exit session record not removed":                 "",
	"bridge turn answered":                            "run outcome pending" + failureFields,
	"bridge turn refused":                             "group" + failureFields,
	"bridge turn not started":                         "group" + failureFields,
	"bridge run started":                              "group run reason previous siblings origin gone rebuilds",
	"bridge turn not continued":                       "group reason rebuilds",
	"bridge run kept":                                 "group run" + failureFields,
	"bridge run ended":                                "group run" + failureFields,
	"bridge run taken back":                           "run group points_back",
	"bridge opening failed":                           "reason",
	"bridge checkpoint needed":                        "group",
	"bridge checkpoint accepted":                      "group reason",
	"bridge checkpoint rejected":                      "group reason",
	"bridge checkpoint refused":                       "group",
	"bridge checkpoint not launched":                  "group resumed",
	"agent account read failed":                       "agent cause",
	"agent plugin stopped":                            "agent",
	"agent plugin panicked":                           "",
	"agent plugin log dropped":                        "lines bytes",
	"agent plugin transcript":                         "cause",
	"agent plugin installed":                          "cause",
	"agent plugin awake":                              "cause",
	"agent plugin woken":                              "cause",
	"agent plugin prune":                              "cause",
	"agent plugin meter":                              "cause",
	"Exit is serving":                                 "",
	"Exit agent unavailable":                          "agent",
	"Exit agent lists no models":                      "agent",
	"Standalone Codex unavailable":                    "",
	"Exit plan limits not read":                       "",
	"Exit model windows not kept":                     "count",
	"reading Exit cache use failed":                   "",
	"recording Exit grant usage failed":               "",
	"Exit usage not recorded":                         "",
	"exit turn failed":                                failureFields,
	"exit request received":                           "request read_ms resume seal_key",
	"exit answer followed again":                      "from resume",
	"exit first event sent":                           "request from",
	"exit answer sent":                                "request events",
	"exit answer kept":                                "reason events",
	"exit answer stopped":                             "events",
	"exit offer refused":                              "reason",
}

// reasons are why a seal or answer went as it did, and why no kept run
// took a turn: FollowReason's, and a new run's own.
var reasons = []string{"link_lost", "not_confirmed", "length", "engine", "open_failed", "write_failed",
	"probe_start", "probe_exit", "probe_invalid", "probe_private", "probe_timeout",
	"calls_changed", "history_changed", "no_input", "results_changed", "unexpected_input",
	"answering", "settings_changed", "no_run", "no_key", "uncertain",
	// why a checkpoint reference was or was not taken (openNative)
	"ok", "mac", "binding", "version", "stop", "grant", "group", "account", "settings", "model", "ttl", "key",
	"digest", "work", "live", "size", "signed_out", "legacy", "follows"}

// offerRefusals are why an offer was not made (Host.OfferUntil).
var offerRefusals = []string{"invalid", "no_engine", "not_available", "provider", "no_endpoint", "not_ready", "capacity", "label_taken", "internal"}

// goneReasons are why the run a turn's thread had last is gone.
var goneReasons = []string{"new_conversation", "unknown", "request_failed", "process_exited", "capacity_eviction",
	"expired", "kept_trimmed", "branched", "settings_changed"}

func diagnosticField(k, v string) (any, bool) {
	switch k {
	case "request", "run", "group", "previous":
		if len(v) >= 8 && len(v) <= 24 {
			_, err := hex.DecodeString(v)
			return v, err == nil
		}
	case "waited", "took":
		d, err := time.ParseDuration(v)
		return d.String(), err == nil && d >= 0
	case "resume", "resumed", "seal_key":
		return v == "true", v == "true" || v == "false"
	case "agent":
		return v, v == "claude" || v == "codex"
	case "origin":
		return v, slices.Contains([]string{"history", "taken_back", "sealed", "legacy", "fresh"}, v)
	case "reason":
		return v, slices.Contains(reasons, v) || slices.Contains(offerRefusals, v)
	case "gone":
		return v, slices.Contains(goneReasons, v)
	case "outcome":
		return v, slices.Contains([]string{"failed", "failed_kept", "tool", "end", "length", "stop", "hit", "miss"}, v)
	case "cause":
		return v, slices.Contains([]string{CauseAPI, CauseInvalidRequest, CauseTooLong, CauseOverloaded, CauseUsageLimit, CauseAuth, CauseStreamCut, CauseConnection, CauseUpstreamTimeout, CauseModelStart, CauseAnswerClose, CauseEngineExited, CauseEngineEnded, CauseEngineIO, CauseCancelled, CauseRequesterGone, CauseUnwritable, CauseDeadline, CauseRefused, CauseBusy, CauseLinkLost, CauseExitUnreachable, CauseNoStop, CauseUnknown}, v)
	default:
		n, err := strconv.ParseUint(v, 10, 64)
		return n, err == nil
	}
	return nil, false
}

// Diagnostic rebuilds a registered event without forwarding arbitrary attributes.
func Diagnostic(msg string, fields map[string]string) ([]any, bool) {
	keys, ok := events[msg]
	if !ok {
		return nil, false
	}
	var attrs []any
	for key := range strings.FieldsSeq(keys) {
		if v, ok := diagnosticField(key, fields[key]); ok {
			attrs = append(attrs, key, v)
		}
	}
	return attrs, true
}

type diagnostics struct{ slog.Handler }

func FilterDiagnostics(h slog.Handler) slog.Handler      { return diagnostics{h} }
func (h diagnostics) WithGroup(string) slog.Handler      { return h }
func (h diagnostics) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h diagnostics) Handle(ctx context.Context, r slog.Record) error {
	fields := map[string]string{}
	r.Attrs(func(a slog.Attr) bool {
		switch a.Value.Kind() {
		case slog.KindString, slog.KindInt64, slog.KindUint64, slog.KindBool, slog.KindDuration:
			fields[a.Key] = a.Value.String()
		}
		return true
	})
	attrs, ok := Diagnostic(r.Message, fields)
	if !ok {
		return nil
	}
	out := slog.NewRecord(r.Time, r.Level, r.Message, 0)
	out.Add(attrs...)
	return h.Handler.Handle(ctx, out)
}
