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
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/node/selfupdate"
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

// waits says it is too soon for the Node to try sha256 again on its own.
// Its checks are updateEvery apart: the one nearest the time tries.
func (s updateState) waits(sha256 string, now time.Time) bool {
	f := s.Failure
	return f != nil && f.SHA256 == sha256 && now.Add(updateEvery/2).UnixMilli() < f.Retry
}

// failed is s once installing r failed at now; automatic says the Node
// tried on its own.
func (s updateState) failed(r selfupdate.Release, stage apppb.UpdateStage, reason apppb.UpdateFailureReason, automatic bool, now time.Time) updateState {
	what := refusedRelease{SHA256: r.File.SHA256, Version: r.Version, Built: r.Built, Reason: reason, At: now.UnixMilli()}
	next := &failedRelease{refusedRelease: what, Stage: stage, Required: r.Required}
	if was := s.Failure; was != nil && was.SHA256 == what.SHA256 {
		next.Attempts, next.Retry = was.Attempts, was.Retry
	}
	refused := stage == apppb.UpdateStage_UPDATE_STAGE_TRIAL && buildAtFault(reason)
	if refused {
		s.Refused = append(slices.DeleteFunc(slices.Clone(s.Refused), func(r refusedRelease) bool { return r.SHA256 == what.SHA256 }), what)
		s.Refused = s.Refused[max(0, len(s.Refused)-maxRefused):]
	}
	switch {
	case s.refuses(what.SHA256):
		next.Attempts, next.Retry = 0, 0
	case automatic && declined(reason):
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
	s.Failure = nil
	return s
}

// lastFailure is what clients are told of the last failure.
func (s updateState) lastFailure() *apppb.UpdateFailure {
	f := s.Failure
	if f == nil {
		return nil
	}
	return &apppb.UpdateFailure{
		Version: f.Version, Built: f.Built, Stage: f.Stage, Reason: f.Reason, Detail: failureDetail(f.Reason),
		FailedMs: f.At, Required: f.Required, Refused: s.refuses(f.SHA256), RetryMs: f.Retry,
	}
}
