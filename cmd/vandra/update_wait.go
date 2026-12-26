package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

const (
	updatePoll       = time.Second
	updateTimeout    = 30 * time.Minute
	reconnectTimeout = 3 * time.Minute
)

func (r *updateResult) install(dir string, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	running := r.Running
	// Another Node may have taken minutes to update since inspection.
	// Refresh even an idle snapshot when the user asked to wait.
	for wait > 0 {
		s, err := r.request(dir, false, nil)
		if err != nil {
			return err
		}
		running = s.Running
		if len(running) == 0 {
			break
		}
		left := time.Until(deadline)
		if left <= 0 {
			return fmt.Errorf("wait expired with running sessions: %s", strings.Join(running, ", "))
		}
		time.Sleep(min(left, updatePoll))
	}
	if len(running) > 0 && !r.plan.Force {
		return fmt.Errorf("running sessions: %s; retry when idle, use --wait DURATION or explicitly allow interruption with --update-anyway", strings.Join(running, ", "))
	}
	s, err := r.request(dir, false, r.plan)
	if err != nil {
		return fmt.Errorf("could not confirm update start: %w; check status before retrying", err)
	}
	if s.Current.State != apppb.UpdateState_UPDATE_STATE_DOWNLOADING {
		return errors.New("unexpected update response")
	}
	err = r.verify(dir)
	if errors.Is(err, errUntouched) {
		// It never took the running build's place: nothing to recover.
		return err
	}
	if err != nil {
		return fmt.Errorf("%w. Check the running build first. If recovery is needed, restore the official %s package for %s (whole app or service executable) and restart it", err, r.Current, r.Package)
	}
	r.Action = "updated"
	return nil
}

// errUntouched is a release that failed before anything of the running
// build was replaced.
var errUntouched = errors.New("the running build is untouched")

type untouched struct{ text string }

func (e untouched) Error() string        { return e.text }
func (e untouched) Is(target error) bool { return target == errUntouched }

// failed is the error of a Node that says its install failed.
func (r *updateResult) failed(u *apppb.Update) error {
	r.Failure = failureOf(u, r.plan)
	if r.Failure == nil || u.LastFailure.Stage == apppb.UpdateStage_UPDATE_STAGE_REPLACE {
		return errors.New(u.Error)
	}
	if r.Failure.Refused {
		return untouched{r.refusal()}
	}
	return untouched{fmt.Sprintf("%s. Still running %s", u.Error, r.Current)}
}

// A lost connection, command result or ready state proves no restart.
// Only the selected owner's running build can confirm success.
func (r *updateResult) verify(dir string) error {
	deadline := time.Now().Add(updateTimeout + reconnectTimeout)
	var reconnect time.Time
	var last error
	for time.Now().Before(deadline) {
		time.Sleep(updatePoll)
		s, err := r.request(dir, false, nil)
		last = err
		if err == nil {
			u := s.Current
			if u.Version == r.Target && u.Built == r.plan.Built {
				return nil
			}
			if u.Version != r.Current {
				return fmt.Errorf("unexpected running build %s (%d)", u.Version, u.Built)
			}
			switch u.State {
			case apppb.UpdateState_UPDATE_STATE_ERROR:
				return r.failed(u)
			case apppb.UpdateState_UPDATE_STATE_READY:
				if !u.Restarts {
					return errors.New("installed; restart the Node manually and verify its version")
				}
				if u.Available != r.Target {
					return errors.New("unexpected installed version")
				}
			case apppb.UpdateState_UPDATE_STATE_DOWNLOADING:
				reconnect = time.Time{}
				continue
			default:
				return errors.New("the Node is not running the selected release")
			}
		}
		if reconnect.IsZero() {
			reconnect = time.Now().Add(reconnectTimeout)
		}
		if time.Now().After(reconnect) {
			break
		}
	}
	if last != nil {
		return fmt.Errorf("the Node did not reconnect: %w", last)
	}
	return errors.New("timed out waiting for the selected build")
}
