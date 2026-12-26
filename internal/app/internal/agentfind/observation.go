// Package agentfind finds the programs of agents on this machine.
package agentfind

import (
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// The bounds of finding, which keep it from scanning the home directory.
const (
	// MaxDirs is how many directories one look searches.
	MaxDirs = 64
	// MaxCandidates is how many programs it reports for one agent.
	MaxCandidates = 32
	// MaxProbes is how many programs it asks for their version at once.
	MaxProbes = 2
	// LoginTimeout and LoginOutput bound the login shell asked for its
	// search path: run in a neutral directory, its output only parsed for
	// the path, never evaluated.
	LoginTimeout = 5 * time.Second
	LoginOutput  = 64 << 10
	// ProbeTimeout and ProbeOutput bound asking a program its version.
	ProbeTimeout = 10 * time.Second
	ProbeOutput  = 4 << 10
)

// Query is what to look for, for one agent, in the order a candidate is
// preferred.
type Query struct {
	// LocateOnly skips executable version probes.
	LocateOnly bool
	Agent      string
	// Chosen is the path the person chose, which nothing replaces: if it
	// is missing, so is the agent.
	Chosen string
	// Previous is the path the agent last ran from.
	Previous string
	// Names are the names its programs go by, as looked up on a search
	// path, such as "claude".
	Names []string
	// Dirs are directories known installers put it in beyond the search
	// paths, such as npm's global prefix or Homebrew's, at most MaxDirs.
	Dirs []string
	// Native are the files the vendor's own installer puts its program
	// at, as filepath.Match patterns with "~" for the home directory, such
	// as "~/.local/share/claude/versions/*". A program found at one, or
	// resolving to one, was installed natively; no other is.
	Native []string
	// Selects are files that choose what a native program runs, relative
	// to its directory with "/" between names, such as the release a
	// launcher reads it should run: a change to one is a change to the
	// program, as a change to the program's own file is.
	Selects []string
}

// Observation is one program found for an agent.
type Observation struct {
	// Installation is it as published, its version filled in from the
	// last probe while Fingerprint is unchanged.
	Installation *apppb.AgentInstallation
	// Fingerprint changes when the program does: its target, size and
	// time, as ProgramStamp says. An unchanged one says nothing of its
	// account.
	Fingerprint string
}
