//go:build !windows

package codex

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/testwait"
)

// fakeLogin is a codex that prints what Codex's device login prints, with
// lines that must never be passed on, then waits for finish to exist.
func fakeLogin(t *testing.T, finish string) *Agent {
	t.Helper()
	return fakeLoginFor(t, finish, "15")
}

// fakeLoginFor is fakeLogin, its code working for minutes.
func fakeLoginFor(t *testing.T, finish, minutes string) *Agent {
	t.Helper()
	dir := t.TempDir()
	wait, _ := testwait.Shell(t, finish)
	script := `#!/bin/sh
[ "$1 $2" = "login --device-auth" ] || exit 2
printf '\033[1mWelcome to Codex\033[0m [secret-banner]\n'
echo 'Follow these steps to sign in with ChatGPT using device code authorization:'
echo
echo '1. Open this link in your browser and sign in to your account'
echo '   https://auth.openai.com/codex/device'
echo
echo '2. Enter this one-time code (expires in ` + minutes + ` minutes)'
echo '   ABCD-12345'
echo 'debug token=sk-not-for-anyone'
` + wait + `
echo 'Successfully logged in'
`
	cmd := filepath.Join(dir, "codex")
	if err := os.WriteFile(cmd, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Agent{Command: cmd, Home: t.TempDir()}
}

func TestSignInPassesOnThePageAndCodeAlone(t *testing.T) {
	finish := filepath.Join(t.TempDir(), "finish")
	a := fakeLogin(t, finish)
	var got []app.SignInChallenge
	signedIn, problem, err := a.SignIn(t.Context(), func(c app.SignInChallenge) error {
		got = append(got, c)
		return os.WriteFile(finish, nil, 0o600)
	})
	if err != nil || !signedIn || problem != "" {
		t.Fatalf("signed in %v, %q, %v", signedIn, problem, err)
	}
	if len(got) != 1 || got[0].URL != "https://auth.openai.com/codex/device" || got[0].Code != "ABCD-12345" {
		t.Fatalf("passed on %+v", got)
	}
	if d := time.Until(got[0].Expires); d < 14*time.Minute || d > 15*time.Minute {
		t.Fatalf("expires in %v", d)
	}
	for _, s := range []string{got[0].URL, got[0].Code} {
		if strings.Contains(s, "secret") || strings.Contains(s, "sk-") {
			t.Fatalf("passed on login output: %q", s)
		}
	}
}

func TestACanceledSignInStopsTheLogin(t *testing.T) {
	a := fakeLogin(t, filepath.Join(t.TempDir(), "never"))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan bool, 1)
	go func() {
		signedIn, _, _ := a.SignIn(ctx, func(app.SignInChallenge) error { cancel(); return nil })
		done <- signedIn
	}()
	select {
	case signedIn := <-done:
		if signedIn {
			t.Fatal("a canceled sign-in said it signed in")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the login kept running after the sign-in was canceled")
	}
}

func TestASignInEndsWhenItsCodeExpires(t *testing.T) {
	a := fakeLoginFor(t, filepath.Join(t.TempDir(), "never"), "0")
	done := make(chan string, 1)
	go func() {
		signedIn, problem, _ := a.SignIn(t.Context(), func(app.SignInChallenge) error { return nil })
		if signedIn {
			problem = "signed in"
		}
		done <- problem
	}()
	select {
	case problem := <-done:
		if problem != "the code expired before it was entered" {
			t.Fatalf("ended as %q", problem)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the login kept running after its code expired")
	}
}
