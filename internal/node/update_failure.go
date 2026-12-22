package node

import (
	"context"
	"errors"
	"io/fs"
	"syscall"

	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/node/selfupdate"
	"modernc.org/sqlite"
)

// failureDetails words each reason a release was not installed: all that
// other devices are told, since what a release prints may name files.
var failureDetails = map[apppb.UpdateFailureReason]string{
	apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_OPTIONS:         "it does not accept the options this Node runs with",
	apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_START_FAILED:    "it stopped with an error while starting",
	apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_CRASHED:         "it crashed while starting",
	apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_WRONG_BUILD:     "it is not the build it was published as",
	apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NOT_RUNNABLE:    "this system cannot run it",
	apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_TIMED_OUT:       "it did not finish in time",
	apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_KILLED:          "the system ended it",
	apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NO_SPACE:        "the disk is full",
	apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NO_MEMORY:       "the machine ran out of memory",
	apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM:          "the system did not allow it",
	apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_DOWNLOAD_FAILED: "it could not be downloaded",
	apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_BAD_PACKAGE:     "its package or signature could not be checked",
	apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_REPLACE_FAILED:  "it could not take the running build's place",
	apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NEEDS_UPDATER:   "an earlier release has to be installed first",
	apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NEEDS_BACKUP:    "it would rewrite this Node's data, which needs a backup first",
	apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_DECLINED:        "it is not made to be installed on this Node",
}

func failureDetail(reason apppb.UpdateFailureReason) string {
	if s, ok := failureDetails[reason]; ok {
		return s
	}
	return "it could not be installed"
}

// buildAtFault says a release that failed its trial for reason would fail
// here again; for any other, the machine may do better later.
func buildAtFault(reason apppb.UpdateFailureReason) bool {
	switch reason {
	case apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_OPTIONS,
		apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_START_FAILED,
		apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_CRASHED,
		apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_WRONG_BUILD,
		apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NOT_RUNNABLE:
		return true
	}
	return false
}

// declined says the release passed judgement on the Node, not the Node on
// it: nothing is wrong with either.
func declined(reason apppb.UpdateFailureReason) bool {
	switch reason {
	case apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NEEDS_UPDATER,
		apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NEEDS_BACKUP,
		apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_DECLINED:
		return true
	}
	return false
}

// trialError is a release's failed trial. output is what it printed, for
// this machine's log only.
type trialError struct {
	version string
	reason  apppb.UpdateFailureReason
	output  string
}

func (e *trialError) Error() string {
	if declined(e.reason) {
		return e.version + " cannot be installed here: " + failureDetail(e.reason)
	}
	return e.version + " did not pass its trial start: " + failureDetail(e.reason)
}

var stages = map[selfupdate.Stage]struct {
	stage  apppb.UpdateStage
	reason apppb.UpdateFailureReason
}{
	selfupdate.StageDownload: {apppb.UpdateStage_UPDATE_STAGE_DOWNLOAD, apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_DOWNLOAD_FAILED},
	selfupdate.StageVerify:   {apppb.UpdateStage_UPDATE_STAGE_VERIFY, apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_BAD_PACKAGE},
	selfupdate.StageTrial:    {apppb.UpdateStage_UPDATE_STAGE_TRIAL, apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM},
	selfupdate.StageReplace:  {apppb.UpdateStage_UPDATE_STAGE_REPLACE, apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_REPLACE_FAILED},
}

// installFailure says at which stage and why an install failed; !ok for
// one put off rather than failed, as for a turn that began meanwhile.
func installFailure(err error) (stage apppb.UpdateStage, reason apppb.UpdateFailureReason, ok bool) {
	failed, ok := errors.AsType[*selfupdate.StageError](err)
	if !ok {
		return 0, 0, false
	}
	s := stages[failed.Stage]
	if t, ok := errors.AsType[*trialError](err); ok {
		return s.stage, t.reason, true
	}
	if reason := systemReason(err); reason != 0 {
		return s.stage, reason, true
	}
	return s.stage, s.reason, true
}

// installError words err for other devices, without the paths and addresses
// it may name.
func installError(version string, err error) string {
	if _, ok := errors.AsType[*trialError](err); ok {
		return err.Error()
	}
	if _, reason, ok := installFailure(err); ok {
		return version + " was not installed: " + failureDetail(reason)
	}
	return err.Error()
}

// systemReason is why the machine, rather than the program, made err; 0
// when it did not.
func systemReason(err error) apppb.UpdateFailureReason {
	if errors.Is(err, context.DeadlineExceeded) {
		return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_TIMED_OUT
	}
	if e, ok := errors.AsType[*sqlite.Error](err); ok {
		// The primary code: SQLITE_NOMEM, SQLITE_FULL, and those of files
		// it may not open, read or write.
		switch e.Code() & 0xff {
		case 7:
			return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NO_MEMORY
		case 13:
			return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NO_SPACE
		case 3, 8, 10, 14:
			return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM
		}
	}
	if e, ok := errors.AsType[syscall.Errno](err); ok {
		if reason := errnoReason(e); reason != 0 {
			return reason
		}
	}
	if errors.Is(err, fs.ErrPermission) {
		return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM
	}
	return 0
}
