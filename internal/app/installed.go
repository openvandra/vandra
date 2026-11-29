package app

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/Bowl42/vandra/internal/app/internal/agentfind"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// Installed is an Agent run from a program on disk, which an upgrade
// replaces while the Node runs.
type Installed interface {
	// Installed names the program as it is installed now, another name
	// once it is replaced; empty if there is none.
	Installed() string
}

// stampInaccessible begins the stamp of a program that is there but
// cannot be run, which no available program's stamp does.
const stampInaccessible = "inaccessible "

// ProgramStamp names command as installed, looked up on the Node's search
// path as running it would: the file it resolves to, past any links (an
// upgrade often moves one to a new version's file), with its size and
// time, which change when it is replaced. One there that the Node's user
// cannot run stamps as "inaccessible " and its path. Empty if there is
// none.
func ProgramStamp(command string) string {
	path := command
	if !strings.ContainsAny(command, `/\`) {
		path = lookPath(command)
		if path == "" {
			return ""
		}
	}
	s := agentfind.StampPath(path)
	switch s.Availability {
	case apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE:
		return s.Fingerprint
	case apppb.AgentAvailability_AGENT_AVAILABILITY_INACCESSIBLE:
		return stampInaccessible + path
	default:
		return ""
	}
}

// lookPath finds name on the search path: the first one available, or
// else the first one there, which exec.LookPath passes over.
func lookPath(name string) string {
	var dirs []string
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		// As exec.LookPath, never a program in the current directory.
		if filepath.IsAbs(d) {
			dirs = append(dirs, d)
		}
	}
	return agentfind.LookIn(dirs, name)
}
