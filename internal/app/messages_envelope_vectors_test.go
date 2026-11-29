package app

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

var updateEnvelopes = flag.Bool("update", false, "regenerate the shared message envelope vectors")

const envelopeVectors = "../../testdata/vectors/messages/envelopes.json"

type envelopeVector struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// The web reads these vectors back, so that it recognises every envelope
// the Node writes, guidance included.
func TestEnvelopeVectorsAreWhatTheNodeWrites(t *testing.T) {
	session := "vandra://networks/" + strings.Repeat("a", 52) + "/nodes/" + strings.Repeat("a", 26) + "/sessions/" + strings.Repeat("a", 26)
	message := session + "/messages/" + strings.Repeat("a", 26)
	from := &apppb.MessageParty{Uri: session, Title: `Review "A & B"`, Project: "vandra", Agent: "codex", Node: "studio"}
	var got []envelopeVector
	for _, kind := range []apppb.MessageKind{
		apppb.MessageKind_MESSAGE_KIND_ASK, apppb.MessageKind_MESSAGE_KIND_MESSAGE,
		apppb.MessageKind_MESSAGE_KIND_REPLY, apppb.MessageKind_MESSAGE_KIND_NOTICE,
	} {
		for _, lead := range []bool{false, true} {
			in := &apppb.Inbound{Uri: message, Kind: kind, Text: "What is this project?", From: from}
			if kind == apppb.MessageKind_MESSAGE_KIND_REPLY {
				in.ReplyTo = message
			}
			name := kindWord(kind)
			if lead {
				name += "-from-lead"
			}
			got = append(got, envelopeVector{name, envelope(in, lead)})
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(got); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	if *updateEnvelopes {
		if err := os.WriteFile(envelopeVectors, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(envelopeVectors)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != string(b) {
		t.Fatalf("%s is stale; run go test ./internal/app -run TestEnvelopeVectors -update", envelopeVectors)
	}
}
