//go:build linux || darwin

package agyacp

import (
	"context"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/uri"
)

func TestAccountSignInDiagnostics(t *testing.T) {
	const link = "https://accounts.google.com/v3/signin/continue?state=synthetic&next=a%2Fb"
	const auth = "https://accounts.google.com/auth?response_type=code&code_challenge=test&state=test&client_id=synthetic"
	const prompt = "Account verification is required for your personal Antigravity plan. Open this link "
	for _, tc := range []struct {
		name                     string
		cfg                      fakeCLIConfig
		problem, verificationURL string
	}{
		{"before URL", fakeCLIConfig{FailBeforeURL: "RAW-STDERR-SECRET-DETAIL"}, errSignInStart, ""},
		{"unsafe challenge", fakeCLIConfig{AuthURL: auth + "&access_token=synthetic"}, errSignInInvalidURL, ""},
		{"after code", fakeCLIConfig{FailAfterCode: "exchange failed " + link}, errSignInExchange, ""},
		{"expired code", fakeCLIConfig{FailAfterCode: "invalid_grant: code has expired"}, errSignInRejectedCode, ""},
		{"verification", fakeCLIConfig{AuthURL: auth, FailAfterCode: prompt + "(" + link + ")"}, errSignInVerification, link},
		{"help before verification", fakeCLIConfig{FailAfterCode: prompt + "https://support.google.com/help (" + link + ") https://accounts.google.com/other"}, errSignInVerification, link},
		{"callback credentials", fakeCLIConfig{FailAfterCode: prompt + "https://accounts.google.com/callback?code=other&access_token=synthetic"}, errSignInVerification, ""},
		{"echoed code", fakeCLIConfig{FailAfterCode: prompt + link + "&next=synthetic%2Dauthorization-code"}, errSignInVerification, ""},
		{"verification before challenge", fakeCLIConfig{FailBeforeURL: "https://accounts.google.com/other?ignored\n" + prompt + "\n\x1b[36m(" + link + ").\x1b[0m"}, errSignInVerification, link},
		{"spoofed host", fakeCLIConfig{FailAfterCode: prompt + "(https://accounts.google.com.example.org/)"}, errSignInVerification, ""},
		{"oversized diagnostic", fakeCLIConfig{FailAfterCode: prompt + "(" + link + ")" + strings.Repeat("x", maxSignInOutput)}, errSignInExchange, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, id := t.TempDir(), uri.NewID().String()
			a, _ := newTestAgent(t, dir, t.TempDir(), fakeOptions(t, googleTier), tc.cfg)
			res, err := a.AccountSignIn(ctx(t), id, "", func(context.Context, app.SignInChallenge) (string, error) {
				if tc.cfg.FailBeforeURL != "" || tc.problem == errSignInInvalidURL {
					t.Error("unexpected challenge")
				}
				return "synthetic-authorization-code", nil
			})
			if err != nil || res.GetSignedIn() || res.GetProblem() != tc.problem || res.GetVerificationUrl() != tc.verificationURL {
				t.Fatal("sign-in did not return exactly the expected safe failure and verification URL")
			}
			checkNoLoginStaging(t, dir, id)
		})
	}
}
