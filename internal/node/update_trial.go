package node

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/node/selfupdate"
)

const (
	// TrialCommand is the subcommand a release is started with, on its
	// own, before it takes the running build's place.
	TrialCommand = "update-trial"
	// TrialProtocol is the version of the updater asking, which a release
	// may find too old to install it: raised when releases are to count on
	// more than a trial start.
	TrialProtocol = 1
	// trialLimit bounds one start.
	trialLimit = time.Minute
	// trialPipes is how long what a trial started may hold its output open
	// once it ended.
	trialPipes = 5 * time.Second
	// maxTrialOutput bounds each end kept of what a trial printed.
	maxTrialOutput = 2 << 10
	maxTrialReport = 16 << 10
)

// TrialReport is what a release's trial start ends by printing, one line
// of JSON on standard output. The release reading it and the one printing
// it differ: fields may be added, never changed.
type TrialReport struct {
	Version string `json:"version"`
	Built   int64  `json:"built"`
	// Declined says the release is not to be installed here, for Reason,
	// though nothing is wrong with it.
	Declined bool `json:"declined,omitempty"`
	// Reason says why it failed, 0 when it passed; Stage and Error, for
	// the log, where and how.
	Reason apppb.UpdateFailureReason `json:"reason,omitempty"`
	Stage  string                    `json:"stage,omitempty"`
	Error  string                    `json:"error,omitempty"`
}

// Fail has the report say the trial failed at stage with err: for the
// machine's reason, if it has one, or else for reason.
func (r *TrialReport) Fail(stage string, reason apppb.UpdateFailureReason, err error) {
	r.Stage, r.Error, r.Reason = stage, err.Error(), reason
	if machine := systemReason(err); machine != 0 {
		r.Reason = machine
	}
}

// Decline has the report say the release is not to be installed here.
func (r *TrialReport) Decline(reason apppb.UpdateFailureReason) {
	r.Declined, r.Stage, r.Reason, r.Error = true, "declined", reason, failureDetail(reason)
}

// trials starts releases on their own, in a directory of the Node's and
// with nothing else of it.
type trials struct {
	dir   string
	args  []string
	log   *slog.Logger
	lease *os.File
	// limit is trialLimit, shorter in tests.
	limit time.Duration
}

func newTrials(nodeDir string, args []string, log *slog.Logger) *trials {
	// The trial runs in a directory of its own, so by its full path.
	if abs, err := filepath.Abs(nodeDir); err == nil {
		nodeDir = abs
	}
	t := &trials{dir: filepath.Join(nodeDir, "updates", "trial"), args: args, log: log, limit: trialLimit}
	t.recoverDirectories()
	return t
}

// try starts exe, release r. One at fault is started once more from
// nothing: only a release that fails twice is refused.
func (t *trials) try(ctx context.Context, exe string, r selfupdate.Release) error {
	err := t.once(ctx, exe, r)
	if failed, ok := errors.AsType[*trialError](err); ok && buildAtFault(failed.reason) {
		err = t.once(ctx, exe, r)
	}
	return err
}

func (t *trials) once(ctx context.Context, exe string, r selfupdate.Release) error {
	dir, err := t.prepare()
	if err == nil {
		err = t.start(ctx, exe, dir, r)
		t.finish(dir)
	}
	if err == nil || ctx.Err() != nil {
		return err
	}
	failed, ok := errors.AsType[*trialError](err)
	if !ok {
		// Other devices are told the reason alone: err may name files.
		failed = &trialError{reason: cmp.Or(systemReason(err), apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM), output: err.Error()}
	}
	failed.version = r.Version
	t.log.Warn("a release failed its trial start", "version", r.Version, "reason", failed.reason, "output", failed.output)
	return failed
}

// prepare makes the trial's directory, beside the Node's own files unless
// the path of its control socket would be too long there.
func (t *trials) prepare() (string, error) {
	dir := t.dir
	if len(filepath.Join(trialNodeDir(dir), controlName)) > maxSocketPath {
		var err error
		if dir, err = os.MkdirTemp("", t.prefix()); err != nil {
			return "", err
		}
		if !filepath.IsAbs(dir) || len(filepath.Join(trialNodeDir(dir), controlName)) > maxSocketPath {
			_ = os.Remove(dir)
			return "", errors.New("trial control socket path too long")
		}
	} else if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return "", err
	} else if err := os.Mkdir(dir, 0o700); err != nil {
		if !errors.Is(err, os.ErrExist) || !t.removeIdleTrial(dir) {
			return "", err
		}
		if err := os.Mkdir(dir, 0o700); err != nil {
			return "", err
		}
	}
	if err := t.record(dir); err != nil {
		t.removeIdleTrial(dir)
		return "", err
	}
	for _, sub := range []string{"home", "tmp"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			t.finish(dir)
			return "", err
		}
	}
	return dir, nil
}

// trialEnv is all a trial is told of the environment: no agent's home,
// credential, proxy or setting of the Node's reaches it.
func trialEnv(dir string) []string {
	home, tmp := filepath.Join(dir, "home"), filepath.Join(dir, "tmp")
	return append(systemEnv(),
		"HOME="+home, "USERPROFILE="+home, "APPDATA="+home, "LOCALAPPDATA="+home,
		"XDG_CONFIG_HOME="+home, "XDG_DATA_HOME="+home, "XDG_CACHE_HOME="+home, "XDG_STATE_HOME="+home, "XDG_RUNTIME_DIR="+tmp,
		"TMPDIR="+tmp, "TEMP="+tmp, "TMP="+tmp)
}

func (t *trials) start(parent context.Context, exe, dir string, r selfupdate.Release) error {
	ctx, cancel := context.WithTimeout(parent, t.limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, append([]string{TrialCommand, "--protocol", strconv.Itoa(TrialProtocol), "--dir", dir, "--"}, t.args...)...)
	cmd.Dir, cmd.Env = dir, trialEnv(dir)
	if t.lease != nil {
		cmd.ExtraFiles = []*os.File{t.lease}
	}
	cmd.WaitDelay = trialPipes
	out, printed := &bounded{max: maxTrialReport}, &bounded{max: maxTrialOutput}
	cmd.Stdout, cmd.Stderr = out, printed
	// The trial ends when this closes, as when the Node is killed.
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer func() { _ = stdin.Close() }()
	end, err := startTrial(cmd)
	if err != nil {
		return err
	}
	if t.lease != nil {
		if err := writeFile(filepath.Join(dir, "group"), []byte(strconv.Itoa(cmd.Process.Pid))); err != nil {
			end()
			_ = cmd.Wait()
			return err
		}
	}
	err = cmd.Wait()
	// Nothing it started outlives it, whether or not it minds its input.
	end()
	if parent.Err() != nil {
		return parent.Err()
	}
	if reason, said := trialResult(ctx, cmd.ProcessState, out, printed, r); reason != 0 {
		return &trialError{reason: reason, output: strings.TrimSpace(said + "\n" + printed.String())}
	}
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return &trialError{reason: apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM, output: printed.String()}
	}
	return nil
}

// trialResult is why the trial failed, 0 if it passed, and what its report
// says of it.
func trialResult(ctx context.Context, state *os.ProcessState, out, printed *bounded, r selfupdate.Release) (reason apppb.UpdateFailureReason, said string) {
	if ctx.Err() != nil {
		return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_TIMED_OUT, ""
	}
	var report TrialReport
	reported := parseTrialReport(out.tail, out.truncated, &report)
	switch {
	case reported && report.Declined:
		reason := report.Reason
		if !declined(reason) {
			reason = apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_DECLINED
		}
		return reason, report.Error
	case reported && report.Reason == 0 && report.Version == r.Version && report.Built == r.Built && state.Success():
		// What it logged on the way does not undo that it started.
		return 0, ""
	case printed.system || report.Reason == apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_START_FAILED && resourceDiagnostic([]byte(report.Error)):
		return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM, report.Error
	case reported && report.Reason != 0:
		reason := report.Reason
		if _, known := failureDetails[reason]; !known {
			reason = apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM
		}
		return reason, report.Stage + ": " + report.Error
	case reported && (report.Version != r.Version || report.Built != r.Built):
		return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_WRONG_BUILD, "it says it is " + report.Version
	case printed.crashed:
		return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_CRASHED, state.String()
	}
	if reason := exitReason(state, printed.faulted); reason == apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_CRASHED {
		return reason, state.String()
	}
	// An exit status or an unreadable report cannot establish a broken build.
	return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM, state.String()
}

// codePanic starts the line Go prints for a fault in the code. Other
// panics carry any error, a machine's shortages included.
const codePanic = "panic: runtime error:"

func resourceDiagnostic(data []byte) bool {
	return bytes.Contains(data, []byte("fatal error:")) || bytes.Contains(data, []byte("failed to create new OS thread")) ||
		bytes.Contains(data, []byte("out of memory")) || bytes.Contains(data, []byte("cannot allocate memory"))
}

func parseTrialReport(output []byte, truncated bool, report *TrialReport) bool {
	line := bytes.TrimRight(output, " \t\r\n")
	start := bytes.LastIndexByte(line, 10) + 1
	// Ignore blank lines only. A log line after a report makes it ambiguous.
	return (start > 0 || !truncated) && json.Unmarshal(line[start:], report) == nil && report.Version != "" && report.Built > 0
}

// bounded keeps the first and last max bytes written, and whether the Go
// runtime said there that the code panicked, that it touched memory it may
// not, or that the machine lacked something.
type bounded struct {
	max                      int
	head, tail               []byte
	crashed, faulted, system bool
	truncated                bool
}

func (b *bounded) Write(p []byte) (int, error) {
	n := len(p)
	seen := append(bytes.Clone(b.tail), p...)
	b.system = b.system || resourceDiagnostic(seen)
	b.crashed = b.crashed || !b.truncated && bytes.HasPrefix(seen, []byte(codePanic)) || bytes.Contains(seen, []byte("\n"+codePanic))
	b.faulted = b.faulted || bytes.Contains(seen, []byte("SIGSEGV: segmentation violation")) || bytes.Contains(seen, []byte("SIGBUS: bus error"))
	b.truncated = b.truncated || len(seen) > b.max
	if room := b.max - len(b.head); room > 0 {
		k := min(room, len(p))
		b.head = append(b.head, p[:k]...)
	}
	b.tail = seen[max(0, len(seen)-b.max):]
	return n, nil
}

func (b *bounded) String() string {
	if bytes.HasPrefix(b.head, b.tail) || len(b.head) < b.max {
		return string(b.head)
	}
	return string(b.head) + "\n…\n" + string(b.tail)
}

// trialNodeDir is where the Node a trial in dir starts keeps its files.
func trialNodeDir(dir string) string { return filepath.Join(dir, "node") }
