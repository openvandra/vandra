package agentfind

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// Stamp is a program file as it is now.
type Stamp struct {
	// Availability is AVAILABLE, MISSING or INACCESSIBLE.
	Availability apppb.AgentAvailability
	// Target is the file the path resolves to, past links.
	Target string
	// Fingerprint is the target with its size and time, set only for an
	// available one; an upgrade, which often moves a link to a new
	// version's file, changes it.
	Fingerprint string
	// Problem says why it is not available.
	Problem string
}

// StampPath stamps the program at path on this machine.
func StampPath(path string) Stamp { return hostSystem().stamp(path) }

func (s system) stamp(path string) Stamp {
	if s.appAlias(path) {
		return stampAlias(path)
	}
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return failed(path, err)
	}
	info, err := os.Stat(target)
	if err != nil {
		return failed(target, err)
	}
	st := Stamp{Target: target}
	inaccessible := func(problem string) Stamp {
		st.Availability, st.Problem = apppb.AgentAvailability_AGENT_AVAILABILITY_INACCESSIBLE, problem
		return st
	}
	if info.IsDir() {
		return inaccessible("it is a directory")
	}
	if !info.Mode().IsRegular() {
		return inaccessible("it is not a regular file")
	}
	if s.windows {
		// Windows runs a file by the extension of the name it is run by.
		if !s.runsExt(path) {
			return inaccessible("it is not a program Windows runs")
		}
	} else if !executable(target) {
		return inaccessible("it is not executable")
	}
	// A script is read by its interpreter, so one that cannot be read
	// cannot be run either.
	f, _, err := openRegular(target)
	if err != nil {
		return inaccessible("it cannot be read")
	}
	_ = f.Close()
	st.Availability = apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE
	st.Fingerprint = fmt.Sprintf("%s %d %d", target, info.Size(), info.ModTime().UnixNano())
	return st
}

func failed(path string, err error) Stamp {
	if errors.Is(err, fs.ErrNotExist) {
		return Stamp{Availability: apppb.AgentAvailability_AGENT_AVAILABILITY_MISSING, Target: path, Problem: "it is not there"}
	}
	return Stamp{Availability: apppb.AgentAvailability_AGENT_AVAILABILITY_INACCESSIBLE, Target: path, Problem: "it cannot be looked at"}
}
