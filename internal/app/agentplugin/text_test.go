package agentplugin

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestTextPlugin(t *testing.T) {
	if os.Getenv("TEXT_HELPER") == "yes" {
		_ = ServeText(os.Stdin, os.Stdout, func(ctx context.Context, r *apppb.TextRequest) (string, error) {
			if r.Text == "wait" {
				<-ctx.Done()
				return "", ctx.Err()
			}
			if r.Text == "private" {
				return "", errors.New("private")
			}
			return r.Direction + " " + r.Target, nil
		})
		os.Exit(0)
	}
	p := NewTextPlugin([]string{os.Args[0], "-test.run=^TestTextPlugin$"})
	p.plugin.init.ExtraEnv = []string{"TEXT_HELPER=yes"}
	defer p.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ask := func(ctx context.Context, text string) (string, error) {
		return p.Process(ctx, &apppb.TextRequest{Text: text, Direction: "in", Target: "es", Source: "en"})
	}
	if v, err := ask(ctx, "hello"); err != nil || v != "in es" {
		t.Fatal(v, err)
	}
	short, stop := context.WithTimeout(ctx, 50*time.Millisecond)
	defer stop()
	if _, err := ask(short, "wait"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := ask(ctx, "private"); err == nil || err.Error() == "private" {
		t.Fatal("unsafe error")
	}
	if _, err := ask(ctx, "again"); err != nil {
		t.Fatal(err)
	}
}
