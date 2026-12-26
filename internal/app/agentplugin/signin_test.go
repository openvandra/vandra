package agentplugin

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// signingAgent signs in by showing one code.
type signingAgent struct{ testAgent }

func (signingAgent) SignIn(_ context.Context, challenge func(app.SignInChallenge) error) (bool, string, error) {
	err := challenge(app.SignInChallenge{URL: "https://vendor.example/device", Code: "WXYZ-1234", Expires: time.UnixMilli(1_900_000_000_000)})
	return err == nil, "", err
}

func TestASignInPassesItsCodeThroughThePlugin(t *testing.T) {
	p := startAs(t, "signing")
	var got []app.SignInChallenge
	signedIn, _, err := p.SignIn(t.Context(), func(c app.SignInChallenge) error {
		got = append(got, c)
		return nil
	})
	if err != nil || !signedIn || len(got) != 1 || got[0].Code != "WXYZ-1234" || got[0].URL != "https://vendor.example/device" || got[0].Expires.UnixMilli() != 1_900_000_000_000 {
		t.Fatalf("signed in %v, %v, %+v", signedIn, err, got)
	}
	if _, ok := app.Agent(start(t)).(app.SignIner); ok && start(t).Declares(reflect.TypeFor[app.SignIner]()) {
		t.Fatal("a plugin that cannot sign in declares it can")
	}
}
