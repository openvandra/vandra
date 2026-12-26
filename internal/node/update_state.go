package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/node/selfupdate"
)

const (
	maxUpdateState = 32 << 10
	maxRefused     = 8
	// maxRetryWait bounds how long the Node leaves a required release that
	// failed before it tries again on its own.
	maxRetryWait = 24 * time.Hour
)

// updateState is what the Node remembers, in updates/state.json, of the
// releases it could not install.
type updateState struct {
	// Refused are packages that failed their trial start twice, oldest
	// first: the Node installs none unless asked to try again.
	Refused []refusedRelease `json:"refused,omitempty"`
	Failure *failedRelease   `json:"last_failure,omitempty"`
	Earlier []failedRelease  `json:"earlier,omitempty"`
}

type refusedRelease struct {
	SHA256  string                    `json:"sha256"`
	Version string                    `json:"version"`
	Built   int64                     `json:"built"`
	Reason  apppb.UpdateFailureReason `json:"reason"`
	At      int64                     `json:"at_ms"`
}

type failedRelease struct {
	refusedRelease
	Stage    apppb.UpdateStage `json:"stage"`
	Required bool              `json:"required,omitempty"`
	// Attempts are the Node's own at this package; it makes the next at
	// Retry.
	Attempts int   `json:"attempts,omitempty"`
	Retry    int64 `json:"retry_ms,omitempty"`
}

func updateStateFile(dir string) string { return filepath.Join(dir, "updates", "state.json") }

// loadUpdateState reads the state in dir, dropping what is no newer than
// the running build.
func loadUpdateState(dir string, built int64) (updateState, error) {
	f, err := os.Open(updateStateFile(dir))
	if errors.Is(err, fs.ErrNotExist) {
		return updateState{}, nil
	}
	if err != nil {
		return updateState{}, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxUpdateState+1))
	if err != nil {
		return updateState{}, err
	}
	var s updateState
	if len(b) > maxUpdateState {
		return updateState{}, errors.New("node: update state file is too large")
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return updateState{}, fmt.Errorf("node: malformed update state: %w", err)
	}
	s.Refused = slices.DeleteFunc(s.Refused, func(r refusedRelease) bool { return r.Built <= built })
	for index := range s.Refused {
		s.Refused[index].SHA256 = strings.ToLower(s.Refused[index].SHA256)
	}
	s.Earlier = slices.DeleteFunc(s.Earlier, func(r failedRelease) bool { return r.Built <= built })
	for index := range s.Earlier {
		s.Earlier[index].SHA256 = strings.ToLower(s.Earlier[index].SHA256)
	}
	if s.Failure != nil {
		s.Failure.SHA256 = strings.ToLower(s.Failure.SHA256)
	}
	if s.Failure != nil && s.Failure.Built <= built {
		s.Failure = nil
	}
	return s, nil
}

func (s updateState) save(dir string) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	path := updateStateFile(dir)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeFile(path, b)
}

func (s updateState) refuses(sha256 string) bool {
	return slices.ContainsFunc(s.Refused, func(r refusedRelease) bool { return r.SHA256 == sha256 })
}

func (s updateState) failureFor(sha256 string) *failedRelease {
	if s.Failure != nil && s.Failure.SHA256 == sha256 {
		return s.Failure
	}
	for index := range s.Earlier {
		if s.Earlier[index].SHA256 == sha256 {
			return &s.Earlier[index]
		}
	}
	for _, refused := range s.Refused {
		if refused.SHA256 == sha256 {
			return &failedRelease{refusedRelease: refused, Stage: apppb.UpdateStage_UPDATE_STAGE_TRIAL}
		}
	}
	return nil
}

func (s updateState) waits(sha256 string, now time.Time) bool {
	f := s.failureFor(sha256)
	if f == nil || f.Retry > now.Add(maxRetryWait).UnixMilli() {
		return false
	}
	if !declined(f.Reason) && f.Attempts > 0 {
		now = now.Add(updateEvery / 2)
	}
	return now.UnixMilli() < f.Retry
}

// Preserve the wait for a different package even when this one installs.
func (s updateState) archiveFailure(sha256 string) updateState {
	s.Earlier = slices.DeleteFunc(slices.Clone(s.Earlier), func(old failedRelease) bool { return old.SHA256 == sha256 })
	if previous := s.Failure; previous != nil && previous.SHA256 != sha256 {
		s.Earlier = append(s.Earlier, *previous)
		s.Earlier = s.Earlier[max(0, len(s.Earlier)-maxRefused):]
	}
	s.Failure = nil
	return s
}

// failed is s once installing r failed at now; automatic says the Node
// tried on its own.
func (s updateState) failed(r selfupdate.Release, stage apppb.UpdateStage, reason apppb.UpdateFailureReason, automatic bool, now time.Time) updateState {
	what := refusedRelease{SHA256: r.File.SHA256, Version: r.Version, Built: r.Built, Reason: reason, At: now.UnixMilli()}
	next := &failedRelease{refusedRelease: what, Stage: stage, Required: r.Required}
	if was := s.failureFor(what.SHA256); was != nil {
		next.Attempts, next.Retry = was.Attempts, was.Retry
	}
	s = s.archiveFailure(what.SHA256)
	refused := stage == apppb.UpdateStage_UPDATE_STAGE_TRIAL && buildAtFault(reason)
	if refused {
		s.Refused = append(slices.DeleteFunc(slices.Clone(s.Refused), func(r refusedRelease) bool { return r.SHA256 == what.SHA256 }), what)
		s.Refused = s.Refused[max(0, len(s.Refused)-maxRefused):]
	}
	switch {
	case s.refuses(what.SHA256):
		next.Attempts, next.Retry = 0, 0
	case declined(reason):
		// It will say the same until something else here changes.
		next.Attempts, next.Retry = 0, now.Add(maxRetryWait).UnixMilli()
	case automatic:
		next.Attempts++
		wait := maxRetryWait
		if next.Attempts <= 5 {
			wait = min(wait, time.Hour<<(next.Attempts-1))
		}
		next.Retry = now.Add(wait).UnixMilli()
	}
	s.Failure = next
	return s
}

// installed is s once sha256 took the running build's place.
func (s updateState) installed(sha256 string) updateState {
	s.Refused = slices.DeleteFunc(slices.Clone(s.Refused), func(r refusedRelease) bool { return r.SHA256 == sha256 })
	return s.archiveFailure(sha256)
}

// lastFailure is what clients are told of the last failure.
func (s updateState) lastFailure() *apppb.UpdateFailure {
	return s.describe(s.Failure)
}

func (s updateState) describe(f *failedRelease) *apppb.UpdateFailure {
	if f == nil {
		return nil
	}
	return &apppb.UpdateFailure{
		Version: f.Version, Built: f.Built, Stage: f.Stage, Reason: f.Reason, Detail: failureDetail(f.Reason),
		FailedMs: f.At, Required: f.Required, Refused: s.refuses(f.SHA256), RetryMs: f.Retry,
	}
}
