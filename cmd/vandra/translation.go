package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/openvandra/vandra/internal/app/agentplugin"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
)

func bundledTranslator(exe string) *agentplugin.TextPlugin {
	return agentplugin.NewTextPlugin([]string{exe, "text-plugin"})
}
func serveTranslator() error { return agentplugin.ServeText(os.Stdin, os.Stdout, translateText) }

func translationArgs(args []string) (string, *apppb.SetTranslation, error) {
	f := flag.NewFlagSet("translate", flag.ContinueOnError)
	dir := f.String("dir", defaultDir(), "Node directory")
	mine := strings.Split(strings.Split(os.Getenv("LANG"), ".")[0], "_")[0]
	if mine == "" || mine == "C" || mine == "POSIX" {
		mine = "en"
	}
	s := &apppb.TranslationSettings{}
	f.StringVar(&s.Provider, "provider", "", "Chat Completions endpoint id")
	f.StringVar(&s.Model, "model", "", "translation model")
	f.StringVar(&s.Mine, "mine", mine, "my language")
	f.StringVar(&s.Ai, "ai", "en", "agent language")
	if err := f.Parse(args); err != nil {
		return "", nil, err
	}
	if f.NArg() != 2 {
		return "", nil, errors.New("expected on, off or show and a session id")
	}
	m := &apppb.SetTranslation{SessionId: f.Arg(1)}
	switch f.Arg(0) {
	case "show":
	case "off":
		m.Disable = true
	case "on":
		if s.Provider == "" || s.Model == "" {
			return "", nil, errors.New("choose --provider and --model to receive message text")
		}
		m.Settings = s
	default:
		return "", nil, errors.New("expected on, off or show")
	}
	return *dir, m, nil
}

func runTranslation(args []string, out io.Writer) error {
	dir, m, err := translationArgs(args)
	if err != nil {
		return err
	}
	data, err := protojson.Marshal(m)
	if err != nil {
		return err
	}
	if m.Settings != nil {
		if _, err := fmt.Fprintf(out, "Sending text for translation to provider %q, model %q.\n", m.Settings.Provider, m.Settings.Model); err != nil {
			return err
		}
	}
	return runCall([]string{"--dir", dir, "session.translation", string(data)}, nil, out)
}
