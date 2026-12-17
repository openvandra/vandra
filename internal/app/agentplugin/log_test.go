package agentplugin

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestRelayRebuildsOnlyRegisteredEvents(t *testing.T) {
	var b bytes.Buffer
	p := Plugin{log: slog.New(slog.NewTextHandler(&b, nil)), init: Init{Exit: true}}
	p.relayLog(strings.NewReader("PRIVATE\n" + strings.Repeat("x", maxLogLine) + `{"msg":"bridge turn answered","pending":999}
{"msg":"PRIVATE","cause":"auth"}
{"msg":"bridge turn answered","cause":"PRIVATE","pending":2,"run":"PRIVATE","detail":"PRIVATE"}
panic: PRIVATE
{"msg":"bridge turn answered","pending":999}
`))
	got := b.String()
	if strings.Contains(got, "PRIVATE") || strings.Contains(got, "pending=999") || !strings.Contains(got, "pending=2") || !strings.Contains(got, "agent plugin panicked") || !strings.Contains(got, "lines=3") {
		t.Fatal(got)
	}
}

func TestNodePluginLogPassesThrough(t *testing.T) {
	var b bytes.Buffer
	p := Plugin{log: slog.New(slog.NewTextHandler(&b, nil))}
	p.relayLog(strings.NewReader("pi warning: model slow\n"))
	if !strings.Contains(b.String(), "pi warning: model slow") {
		t.Fatal(b.String())
	}
}
