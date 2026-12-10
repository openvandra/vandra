package agentfind

import (
	"os"
	"sync"
	"time"
)

// maxVersions bounds the versions remembered by fingerprint; past it, the
// memory starts over.
const maxVersions = 256

// Finder finds agents' programs, remembering what is costly to ask again:
// the login shell's search path, npm's global prefix and the versions
// programs said.
type Finder struct {
	system
	home   string
	getenv func(string) string
	// shell is the login shell asked for its search path; empty for none.
	shell string
	// registry reads the Path values Windows keeps.
	registry func() []regPath
	// system are the directories outside home known installers use,
	// beyond those the environment names.
	systemDirs []string

	loginTimeout, probeTimeout time.Duration

	probes chan struct{}

	loginMu    sync.Mutex
	loginAsked bool
	login      []string
	loginEnv   map[string]string

	mu        sync.Mutex
	npm       npmPrefix
	versions  map[string]string
	volta     map[string]string
	probeRuns int // how many probes ran, for tests
}

type npmPrefix struct{ fingerprint, prefix string }

// New is a Finder for the Node's user and environment.
func New() *Finder {
	home, _ := os.UserHomeDir()
	f := newFinder(hostSystem(), home, os.Getenv)
	f.shell, f.registry = os.Getenv("SHELL"), hostRegistry
	if !f.windows {
		f.systemDirs = []string{"/opt/homebrew/bin", "/usr/local/bin", "/home/linuxbrew/.linuxbrew/bin"}
	}
	return f
}

func newFinder(sys system, home string, getenv func(string) string) *Finder {
	return &Finder{
		system: sys, home: home, getenv: getenv,
		loginTimeout: LoginTimeout, probeTimeout: ProbeTimeout,
		probes:   make(chan struct{}, MaxProbes),
		versions: map[string]string{},
		volta:    map[string]string{},
	}
}

// wsl says the Node runs in a WSL distro.
func (f *Finder) wsl() bool { return !f.windows && f.getenv("WSL_DISTRO_NAME") != "" }
