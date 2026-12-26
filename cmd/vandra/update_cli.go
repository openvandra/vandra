package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/node"
)

const updateHelp = "Older Nodes must first be upgraded with the Vandra client to a version supporting CLI updates."

type updateResult struct {
	node.UpdateNode
	Current string   `json:"current"`
	Target  string   `json:"target"`
	Package string   `json:"package"`
	Running []string `json:"running"`
	Action  string   `json:"action"`
	Error   string   `json:"error,omitempty"`
	// Failure is why the target was not installed, now or before.
	Failure *updateFailure `json:"failure,omitempty"`
	plan    *apppb.PlannedUpdate
	refused bool
}

type updateFailure struct {
	Version  string     `json:"version"`
	Built    int64      `json:"built"`
	Stage    string     `json:"stage"`
	Reason   string     `json:"reason"`
	Detail   string     `json:"detail"`
	FailedAt time.Time  `json:"failed_at"`
	Required bool       `json:"required"`
	Refused  bool       `json:"refused"`
	RetryAt  *time.Time `json:"retry_at,omitempty"`
}

// failureOf is the failure u tells of plan's release, nil if none.
func failureOf(u *apppb.Update, plan *apppb.PlannedUpdate) *updateFailure {
	f := u.LastFailure
	if f == nil || plan == nil || f.Version != plan.Version || f.Built != plan.Built {
		return nil
	}
	out := &updateFailure{
		Version: f.Version, Built: f.Built, Detail: f.Detail, FailedAt: time.UnixMilli(f.FailedMs).UTC(), Required: f.Required, Refused: f.Refused,
		Stage:  strings.ToLower(strings.TrimPrefix(f.Stage.String(), "UPDATE_STAGE_")),
		Reason: strings.ToLower(strings.TrimPrefix(f.Reason.String(), "UPDATE_FAILURE_REASON_")),
	}
	if f.RetryMs != 0 {
		at := time.UnixMilli(f.RetryMs).UTC()
		out.RetryAt = &at
	}
	return out
}

const retryHint = "It is not installed again unless you run vandra update --retry-refused"

func (r *updateResult) print(out io.Writer) {
	_, _ = fmt.Fprintf(out, "%s (%.12s)  %s -> %s  %s  %s", r.Name, r.Key, r.Current, r.Target, r.Package, r.Action)
	if len(r.Running) > 0 {
		_, _ = fmt.Fprintf(out, "  running sessions: %s", strings.Join(r.Running, ", "))
	}
	if r.Error != "" {
		_, _ = fmt.Fprintf(out, "  %s", r.Error)
	}
	_, _ = fmt.Fprintln(out)
}

func updateTargets(nodes []node.UpdateNode, names []string, all bool) ([]node.UpdateNode, error) {
	selected := make(map[string]bool)
	for _, name := range names {
		var key string
		for _, n := range nodes {
			if name != "" && (n.Name == name || len(name) >= 4 && strings.HasPrefix(n.Key, strings.ToLower(name))) {
				if key != "" {
					return nil, fmt.Errorf("ambiguous Node %q; use a longer signing key prefix", name)
				}
				key = n.Key
			}
		}
		if key == "" {
			return nil, fmt.Errorf("no Node matches %q (use an exact name or at least four key digits)", name)
		}
		selected[key] = true
	}
	var targets []node.UpdateNode
	var self *node.UpdateNode
	for _, n := range nodes {
		if n.Local {
			self = &n
			continue
		}
		if all || selected[n.Key] {
			targets = append(targets, n)
		}
	}
	if self == nil {
		return nil, errors.New("local Node missing from roster")
	}
	if all || len(names) == 0 || selected[self.Key] {
		targets = append(targets, *self)
	}
	return targets, nil
}

func runUpdate(args []string, out io.Writer) error {
	fl := flag.NewFlagSet("update", flag.ContinueOnError)
	dir := fl.String("dir", defaultDir(), "directory of the running local Node")
	var names stringFlags
	fl.Var(&names, "node", "exact name or signing key prefix (repeatable)")
	all := fl.Bool("all", false, "update this Network’s owner Nodes, local last (excludes borrowed Exits)")
	anyway := fl.Bool("update-anyway", false, "cancel active agent installs and allow restarts to interrupt turns, like Update anyway in the app")
	retry := fl.Bool("retry-refused", false, "try again a release that failed its trial start on a Node before")
	dry := fl.Bool("dry-run", false, "check only, without downloading or installing packages")
	asJSON := fl.Bool("json", false, "write a JSON array of results")
	wait := fl.Duration("wait", 0, "maximum time per Node to wait for active turns (e.g. 5m)")
	fl.Usage = func() {
		_, _ = fmt.Fprintln(fl.Output(), "Usage: vandra update [--dir DIR] [--node NAME_OR_PREFIX ... | --all] [--dry-run] [--wait DURATION | --update-anyway] [--retry-refused] [--json]")
		_, _ = fmt.Fprintln(fl.Output(), "Defaults to the local Node. A busy Node needing an update blocks --all unless you wait or explicitly allow interruption.", updateHelp)
		fl.PrintDefaults()
	}
	if err := fl.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *anyway && *wait != 0 {
		return errors.New("--update-anyway and --wait are mutually exclusive")
	}
	if fl.NArg() != 0 || *all && len(names) > 0 || *wait < 0 {
		return errors.New("expected a nonnegative wait and either repeated --node or --all; see vandra update --help")
	}
	answer, err := node.Ask(*dir, "update nodes")
	if err != nil {
		return fmt.Errorf("list update targets: %w. %s", err, updateHelp)
	}
	var nodes []node.UpdateNode
	if err = json.Unmarshal([]byte(answer), &nodes); err != nil {
		return err
	}
	targets, err := updateTargets(nodes, names, *all)
	if err != nil {
		return err
	}
	results := make([]updateResult, len(targets))
	// refused Nodes are passed over; they stop no other's update.
	var failed, refused bool
	var selected *apppb.PlannedUpdate
	for i, n := range targets {
		r := &results[i]
		r.UpdateNode = n
		r.Running = []string{}
		if err := r.inspect(*dir); err != nil {
			r.Action = "failed"
			r.Error = err.Error()
			failed = true
		} else if r.plan != nil && r.refused && !*retry {
			r.Action = "refused"
			r.Error = r.refusal()
			r.plan = nil
			refused = true
		} else if *all && !*dry && !*anyway && *wait == 0 && r.plan != nil && len(r.Running) > 0 {
			r.Action = "busy"
			r.Error = "cannot update all Nodes while turns are running; retry when idle, use --wait DURATION or explicitly allow interruption with --update-anyway"
			r.plan = nil
			failed = true
		} else if r.plan != nil {
			r.plan.Force, r.plan.RetryRefused = *anyway, *retry
			if selected != nil && (selected.Version != r.plan.Version || selected.Built != r.plan.Built) {
				r.Action = "failed"
				r.Error = "release changed between Nodes; check again"
				r.plan = nil
				failed = true
			} else {
				selected = r.plan
			}
		}
		if r.Error == "" && (*dry || r.plan != nil) && len(r.Running) > 0 {
			r.Action = "busy"
			if *anyway && r.plan != nil && !*dry {
				r.Action = "update anyway (may interrupt running turns)"
			}
		}
		if !*asJSON {
			r.print(out)
		}
	}
	if !*dry {
		for i := range results {
			r := &results[i]
			if r.plan == nil {
				continue
			}
			if failed {
				r.Action = "skipped"
			} else if err := r.install(*dir, *wait); err != nil {
				failed = true
				r.Error = err.Error()
				r.Action = "failed"
			}
			if !*asJSON {
				r.print(out)
			}
		}
	}
	if *asJSON {
		if err := json.NewEncoder(out).Encode(results); err != nil {
			return err
		}
	}
	if failed || refused && !*dry {
		return errors.New("update incomplete; see per-Node results")
	}
	return nil
}

// refusal says why the Node does not install its target.
func (r *updateResult) refusal() string {
	why := "failed before"
	if r.Failure != nil {
		why = r.Failure.Detail
	}
	return fmt.Sprintf("%s did not pass its trial start: %s. Still running %s. %s", r.Target, why, r.Current, retryHint)
}

func (r *updateResult) request(dir string, check bool, install *apppb.PlannedUpdate) (*apppb.UpdateInspection, error) {
	b, err := json.Marshal(node.UpdateRequest{Key: r.Key, Check: check, Install: install})
	if err != nil {
		return nil, err
	}
	s, err := node.Ask(dir, "update "+string(b))
	if err != nil {
		return nil, err
	}
	var result apppb.UpdateInspection
	if json.Unmarshal([]byte(s), &result) != nil || result.Current == nil || result.Current.Version == "" {
		return nil, errors.New("invalid Node update status")
	}
	return &result, nil
}

func (r *updateResult) inspect(dir string) error {
	s, err := r.request(dir, true, nil)
	if err != nil {
		return fmt.Errorf("%w. %s", err, updateHelp)
	}
	r.Current, r.Package = s.Current.Version, s.Platform
	r.Running = append(r.Running, s.Running...)
	r.Failure, r.refused = failureOf(s.Current, s.Target), s.Current.AvailableRefused
	switch {
	case s.Current.State == apppb.UpdateState_UPDATE_STATE_ERROR:
		return errors.New(s.Current.Error)
	case s.Current.Unsupported != "":
		return errors.New(s.Current.Unsupported)
	case s.Current.State == apppb.UpdateState_UPDATE_STATE_READY:
		r.Target = s.Current.Available
		return errors.New("already installed; restart the Node and check again")
	case s.Current.State == apppb.UpdateState_UPDATE_STATE_DOWNLOADING:
		return errors.New("another installation is in progress")
	case s.Target == nil:
		r.Target = r.Current
		r.Action = "up to date"
	default:
		r.Target = s.Target.Version
		r.plan = s.Target
		r.Action = "install and restart"
		if !s.Current.Restarts {
			r.Action = "install; manual restart required"
		}
	}
	return nil
}
