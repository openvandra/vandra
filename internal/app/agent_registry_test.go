package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/agentcatalog"
	"github.com/openvandra/vandra/internal/app/internal/agentops"
	"github.com/openvandra/vandra/internal/apppb"
)

const mirror = "https://registry.npmmirror.example/"

// fakeRegistries publish releases by registry; one not in it does not
// answer.
type fakeRegistries map[string][]string

func (f fakeRegistries) HasRelease(_ context.Context, base, _, version string) error {
	have, ok := f[base]
	switch {
	case !ok:
		return errors.New("dial tcp: i/o timeout")
	case !slices.Contains(have, version):
		return agentcatalog.ErrNoRelease
	}
	return nil
}

func (f fakeRegistries) RegistryTag(_ context.Context, base, _, _ string) (string, error) {
	have, ok := f[base]
	if !ok || len(have) == 0 {
		return "", errors.New("dial tcp: i/o timeout")
	}
	return have[len(have)-1], nil
}

func opFailureCode(err error) string {
	var f *agentops.Failure
	if errors.As(err, &f) {
		return f.Code
	}
	return ""
}

// A mirror such as npmmirror lags npm's own registry: the release
// offered is fetched from npm's own where the mirror lacks it, the
// mirror's newest where npm's own does not answer, and never one that is
// not newer than what is installed.
func TestAnInstallFromALaggingMirror(t *testing.T) {
	ctx := context.Background()
	both := fakeRegistries{mirror: {"1.0.0", "1.1.0"}, agentcatalog.OfficialRegistry: {"1.0.0", "1.1.0", "1.2.0"}}

	c, err := chooseRegistry(ctx, both, mirror, "@scope/alpha", "latest", "1.1.0", "1.0.0", true)
	if err != nil || c.Version != "1.1.0" || c.Env != nil {
		t.Fatalf("the mirror has it: %+v, %v", c, err)
	}
	c, err = chooseRegistry(ctx, both, mirror, "@scope/alpha", "latest", "1.2.0", "1.0.0", true)
	if err != nil || c.Version != "1.2.0" || !slices.Equal(c.Env, []string{"npm_config_registry=" + agentcatalog.OfficialRegistry}) || !strings.Contains(c.Note, "registry.npmmirror.example") {
		t.Fatalf("from npm's own: %+v, %v", c, err)
	}

	mirrorOnly := fakeRegistries{mirror: {"1.0.0", "1.1.0"}}
	c, err = chooseRegistry(ctx, mirrorOnly, mirror, "@scope/alpha", "latest", "1.2.0", "1.0.0", true)
	if err != nil || c.Version != "1.1.0" || c.Env != nil || !strings.Contains(c.Note, "installing 1.1.0") {
		t.Fatalf("the mirror's newest: %+v, %v", c, err)
	}
	if _, err = chooseRegistry(ctx, mirrorOnly, mirror, "@scope/alpha", "latest", "1.2.0", "1.1.0", true); opFailureCode(err) != "unavailable" || !strings.Contains(err.Error(), "does not have @scope/alpha 1.2.0 yet") {
		t.Fatalf("nothing newer: %v", err)
	}
	// An installer that chooses the release itself cannot be given the
	// mirror's.
	if _, err = chooseRegistry(ctx, mirrorOnly, mirror, "@scope/alpha", "latest", "1.2.0", "1.0.0", false); opFailureCode(err) != "unavailable" {
		t.Fatalf("not pinnable: %v", err)
	}
	// With npm's own in use, or none known, nothing is asked.
	for _, inUse := range []string{"", agentcatalog.OfficialRegistry} {
		if c, err := chooseRegistry(ctx, fakeRegistries{}, inUse, "@scope/alpha", "latest", "1.2.0", "1.0.0", true); err != nil || c.Version != "1.2.0" || c.Env != nil {
			t.Fatalf("%q: %+v, %v", inUse, c, err)
		}
	}
}

// taggedMirror is a mirror publishing releases by tag; npm's own
// registry does not answer.
type taggedMirror map[string]string

func (m taggedMirror) HasRelease(_ context.Context, base, _, version string) error {
	if base != mirror {
		return errors.New("dial tcp: i/o timeout")
	}
	for _, v := range m {
		if v == version {
			return nil
		}
	}
	return agentcatalog.ErrNoRelease
}

func (m taggedMirror) RegistryTag(_ context.Context, _, _, tag string) (string, error) {
	if v, ok := m[tag]; ok {
		return v, nil
	}
	return "", errors.New("no such tag")
}

// A release asked by its channel stays on it through the mirror: one
// installed on stable is not moved to latest.
func TestAMirrorFallbackKeepsTheChannel(t *testing.T) {
	ctx := context.Background()
	m := taggedMirror{"stable": "1.0.0", "latest": "2.0.0"}
	// The newest of the channel was not learned: the tag stands for it.
	if c, err := chooseRegistry(ctx, m, mirror, "@scope/alpha", "stable", "stable", "0.9.0", true); err != nil || c.Version != "1.0.0" {
		t.Fatalf("unlearned: %+v, %v", c, err)
	}
	// It was, and the mirror lags it.
	if c, err := chooseRegistry(ctx, m, mirror, "@scope/alpha", "stable", "1.1.0", "0.9.0", true); err != nil || c.Version != "1.0.0" || !strings.Contains(c.Note, "stable") {
		t.Fatalf("lagging: %+v, %v", c, err)
	}
}

// Where npm's own registry does not answer, the mirror's newest is
// offered, saying it may lag.
func TestTheNewestReleaseFallsBackToTheMirror(t *testing.T) {
	src := agentcatalog.Source{Kind: agentcatalog.SourceNPM, URL: "https://registry.npmjs.org/-/package/@scope/alpha/dist-tags", Channel: "latest"}
	failing := func(context.Context, agentcatalog.Source, string) *apppb.AgentLatest {
		return &apppb.AgentLatest{CheckedMs: 1, Problem: "asking registry.npmjs.org for the newest release directly: i/o timeout"}
	}
	check := mirroredChecker(failing, fakeRegistries{mirror: {"1.1.0"}}, func(context.Context) string { return mirror })
	l := check(context.Background(), src, "1.0.0")
	if l.GetVersion() != "1.1.0" || !l.GetNewer() || !strings.Contains(l.GetProblem(), "i/o timeout") || !strings.Contains(l.GetProblem(), "can lag") {
		t.Fatalf("latest %v", l)
	}
	official := mirroredChecker(failing, fakeRegistries{mirror: {"1.1.0"}}, func(context.Context) string { return agentcatalog.OfficialRegistry })
	if l := official(context.Background(), src, "1.0.0"); l.GetVersion() != "" {
		t.Fatalf("npm's own in use: %v", l)
	}
}

// An npm that will not stop talking is cut off and taken to say nothing,
// rather than kept in memory until it times out.
func TestAnNPMThatFloodsSaysNoRegistry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for npm")
	}
	dir := t.TempDir()
	npm := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	env := []string{"PATH=/usr/bin:/bin"}
	if got := registryInUse(context.Background(), npm("npm", "echo "+mirror), env, dir); got != mirror {
		t.Fatalf("registry %q", got)
	}
	start := time.Now()
	if got := registryInUse(context.Background(), npm("flood", "echo "+mirror+"; yes x"), env, dir); got != "" || time.Since(start) > 5*time.Second {
		t.Fatalf("registry %q after %v", got, time.Since(start))
	}
}
