package node

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/node/selfupdate"
)

const (
	updateFirstCheck   = time.Minute
	updateEvery        = time.Hour
	updateCheckTimeout = 30 * time.Second
	updateInstallLimit = 30 * time.Minute
	// updateRestartDelay lets the answer to the install, and the row
	// saying it is ready, reach clients before the Node goes.
	updateRestartDelay = 2 * time.Second
	// updateDrainLimit bounds how long the Node waits, before restarting
	// for an update, for the runs it answers for others to finish.
	updateDrainLimit = 3 * time.Minute
	// updateRelaunchLimit is how long a drained Node waits for its app to
	// relaunch it before it takes runs again.
	updateRelaunchLimit = 2 * time.Minute
)

// UpdateConfig has the Node look for signed releases of itself, and
// install required releases automatically, or ordinary ones on request.
type UpdateConfig struct {
	// Version names the running build.
	Version string
	// Manifest is the signed manifest's URL; empty is the stable
	// channel's.
	Manifest string
	// Restart, when set, ends the Node for the service running it to start
	// the installed build.
	Restart func()
	// Relaunched says the app the Node runs in starts the installed build
	// itself.
	Relaunched bool
	// Relaunching delivers when the app is about to relaunch the Node for a
	// build put in its place: the Node lets the runs it answers for others
	// finish, as before installing a release, and then calls Detach.
	Relaunching <-chan struct{}
	Detach      func()
	// Args are the options the Node runs with, which a release must accept
	// before it is installed.
	Args []string
}

type updateManager struct {
	ctx       context.Context
	updater   *selfupdate.Updater
	dir       string
	log       *slog.Logger
	publish   func(app.UpdateInfo)
	restart   func()
	now       func() time.Time
	first     time.Duration
	every     time.Duration
	publishMu sync.Mutex
	wg        sync.WaitGroup
	audit     func(string) error
	// reserve reserves the Node's update against agents' installs and
	// updates, which its restart would cut off: none may be under way, and
	// none starts until release. Nil reserves nothing.
	reserve func(context.Context) (release func(), err error)
	// drain, when set, refuses new runs for others and waits, until ctx
	// ends, for those running to finish; resume takes them again.
	drain      func(ctx context.Context) (resume func(), err error)
	pauseTurns func(bool) (func(), error)
	// relaunching and detach are UpdateConfig's.
	relaunching <-chan struct{}
	detach      func()
	// try starts a release on its own before it is installed.
	try func(ctx context.Context, exe string, r selfupdate.Release) error

	mu      sync.Mutex
	state   updateState
	offered selfupdate.Release
	info    app.UpdateInfo
	working bool // a check or install is under way
}

var _ app.Updates = (*updateManager)(nil)

func newUpdateManager(ctx context.Context, dir string, built int64, cfg UpdateConfig, log *slog.Logger, publish func(app.UpdateInfo)) *updateManager {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		log.Warn("finding the running executable failed; it cannot be updated", "err", err)
	} else {
		selfupdate.Tidy(exe)
	}
	u := &selfupdate.Updater{
		Manifest: cmp.Or(cfg.Manifest, selfupdate.ManifestURL),
		Key:      selfupdate.PublicKey(),
		Client:   &http.Client{},
		Version:  cfg.Version,
		Built:    built,
		Platform: runtime.GOOS + "-" + runtime.GOARCH,
		Exe:      exe,
	}
	autoCheck, err := loadUpdateAutoCheck(dir)
	if err != nil {
		log.Error("reading update settings failed; checking for releases", "err", err)
	}
	state, err := loadUpdateState(dir, built)
	if err != nil {
		log.Error("reading what releases failed here before failed; none is refused", "err", err)
	}
	hostname, _ := os.Hostname()
	m := &updateManager{
		ctx: ctx, updater: u, dir: dir, log: log, publish: publish, restart: cfg.Restart,
		relaunching: cfg.Relaunching, detach: cfg.Detach,
		now: time.Now, first: updateFirstCheck, every: updateEvery,
		state: state,
		info: app.UpdateInfo{
			Version: cfg.Version, Built: built, AutoCheck: autoCheck,
			Unsupported: u.Unsupported(), Restarts: cfg.Restart != nil || cfg.Relaunched,
			OSVersion: osVersion(), Hostname: strings.ToValidUTF8(hostname, ""), Arch: runtime.GOARCH,
			LastFailure: state.lastFailure(),
		},
	}
	// Enable Windows trials only after native startup and timeout cleanup tests.
	if runtime.GOOS != "windows" {
		m.try = newTrials(dir, cfg.Args, log).try
	}
	return m
}

// ready lets runs others have here finish, a while at most, before the
// release takes the running build's place and the Node restarts.
func (m *updateManager) ready(ctx context.Context) (resume func()) {
	if m.drain == nil {
		return func() {}
	}
	ctx, cancel := context.WithTimeout(ctx, updateDrainLimit)
	defer cancel()
	resume, _ = m.drain(ctx)
	return resume
}

// awaitRelaunch drains, when the app says it relaunches the Node, and
// then has the Node go.
func (m *updateManager) awaitRelaunch() {
	select {
	case <-m.ctx.Done():
		return
	case <-m.relaunching:
	}
	m.log.Info("the app relaunches the Node; runs for others finish first")
	m.ready(m.ctx)
	m.detach()
}

// run checks after a while and then once a day, while checks are on.
func (m *updateManager) run() {
	if m.relaunching != nil {
		m.wg.Go(m.awaitRelaunch)
	}
	m.changed()
	next := m.first
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-time.After(next):
		}
		next = m.every
		m.mu.Lock()
		on := m.info.AutoCheck
		m.mu.Unlock()
		if on {
			m.CheckUpdate()
		}
	}
}

func (m *updateManager) isWorking() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.working
}

func (m *updateManager) CheckUpdate() app.UpdateInfo {
	m.mu.Lock()
	if m.working || m.info.State == app.UpdateReady {
		info := m.info
		m.mu.Unlock()
		return info
	}
	m.working = true
	m.info.State, m.info.Error = app.UpdateChecking, ""
	info := m.info
	m.mu.Unlock()
	m.changed()
	m.wg.Go(m.check)
	return info
}

// checkRelease fetches the release published now, within
// updateCheckTimeout of parent: an install's own recheck too, as the
// reservation it holds must not wait out the install's limit on a
// manifest that never comes.
func (m *updateManager) checkRelease(parent context.Context) (selfupdate.Release, bool, error) {
	ctx, cancel := context.WithTimeout(parent, updateCheckTimeout)
	defer cancel()
	return m.updater.Check(ctx)
}

func (m *updateManager) check() {
	r, ok, err := m.checkRelease(m.ctx)
	m.mu.Lock()
	wanted := err == nil && ok && r.Required && m.info.AutoCheck && m.info.Unsupported == "" &&
		!m.state.refuses(r.File.SHA256) && !m.state.waits(r.File.SHA256, m.now())
	m.mu.Unlock()
	// A required release waits while an agent installs: a later check
	// installs it.
	release, waits := m.reserved(wanted)
	m.mu.Lock()
	m.working = false
	automatic := wanted && !waits
	if automatic {
		m.working = true
	}
	if err != nil {
		m.info.State, m.info.Error = app.UpdateError, err.Error()
		m.log.Warn("checking for a release failed", "err", err)
	} else {
		m.info.State, m.info.Checked = app.UpdateIdle, m.now()
		if !ok {
			r = selfupdate.Release{}
		}
		m.offer(r)
	}
	if automatic {
		m.info.State = app.UpdateDownloading
	}
	m.mu.Unlock()
	m.changed()
	if automatic {
		m.log.Info("Node started required release update", "version", r.Version)
		if m.audit != nil {
			if err := m.audit(r.Version); err != nil {
				m.log.Error("auditing required release update failed", "err", err)
			}
		}
		m.installRelease(true, release, nil, "")
	}
}

// offer has clients see r as the release available, none if zero. m.mu is
// held.
func (m *updateManager) offer(r selfupdate.Release) {
	m.offered = r
	m.describeOffer(&m.info, r)
}

func (m *updateManager) describeOffer(info *app.UpdateInfo, r selfupdate.Release) {
	info.Available, info.Notes, info.AvailableSHA256 = r.Version, r.Notes, r.File.SHA256
	info.AvailableRefused = m.state.refuses(r.File.SHA256)
	info.LastFailure = m.state.describe(m.state.failureFor(r.File.SHA256))
	if failure := info.LastFailure; failure != nil {
		failure.Version, failure.Built, failure.Required = r.Version, r.Built, r.Required
		if failure.RetryMs > m.now().Add(maxRetryWait).UnixMilli() {
			failure.RetryMs = 0
		}
	}
}

// remember keeps s, through restarts too. m.mu is held.
func (m *updateManager) remember(s updateState) {
	m.state = s
	m.describeOffer(&m.info, m.offered)
	if err := s.save(m.dir); err != nil {
		m.log.Error("keeping what releases failed here failed", "err", err)
	}
}

// reserved takes the update's reservation, where wanted; waits says it
// was refused.
func (m *updateManager) reserved(wanted bool) (release func(), waits bool) {
	if !wanted || m.reserve == nil {
		return func() {}, false
	}
	release, err := m.reserve(m.ctx)
	if err != nil {
		m.log.Info("a release waits for the Node's agents", "err", err)
		return nil, true
	}
	return release, false
}

func (m *updateManager) InstallUpdate(ctx context.Context, retrySHA256 string) (app.UpdateInfo, error) {
	return m.startInstall(ctx, nil, retrySHA256)
}

func (m *updateManager) startInstall(ctx context.Context, target *apppb.PlannedUpdate, retry string) (app.UpdateInfo, error) {
	m.mu.Lock()
	switch {
	case target == nil && retry != "" && retry != m.offered.File.SHA256:
		m.mu.Unlock()
		return app.UpdateInfo{}, errTargetChanged
	case m.info.State == app.UpdateDownloading && target == nil:
		info := m.info
		m.mu.Unlock()
		return info, nil
	case m.info.Unsupported != "":
		m.mu.Unlock()
		return app.UpdateInfo{}, fmt.Errorf("%w: %s", app.ErrNoUpdate, m.info.Unsupported)
	case m.info.State == app.UpdateReady:
		m.mu.Unlock()
		return app.UpdateInfo{}, fmt.Errorf("%w: the release is installed and runs once the Node restarts", app.ErrNoUpdate)
	case m.working || m.info.State == app.UpdateDownloading:
		m.mu.Unlock()
		return app.UpdateInfo{}, fmt.Errorf("%w: a release check or install is under way", app.ErrNoUpdate)
	case target != nil && retry == "" && m.state.refuses(target.Sha256):
		m.mu.Unlock()
		return app.UpdateInfo{}, app.ErrUpdateRefused
	}
	// With no newer release known, the install looks for one first: one
	// checked long ago may have missed it.
	m.working = true
	m.mu.Unlock()
	release := func() {}
	if m.reserve != nil {
		var err error
		if release, err = m.reserve(ctx); err != nil {
			m.mu.Lock()
			m.working = false
			m.mu.Unlock()
			return app.UpdateInfo{}, err
		}
	}
	m.mu.Lock()
	m.info.State, m.info.Error = app.UpdateDownloading, ""
	info := m.info
	m.mu.Unlock()
	m.changed()
	m.wg.Go(func() { m.installRelease(false, release, target, retry) })
	return info, nil
}

// installRelease installs the release published now: the one a check found may
// since have been withdrawn or replaced.
// The reservation is released unless the Node restarts into the release.
// retry is the refused package the caller asked to try again, if any.
func (m *updateManager) installRelease(required bool, release func(), target *apppb.PlannedUpdate, retry string) {
	ctx, cancel := context.WithTimeout(m.ctx, updateInstallLimit)
	defer cancel()
	r, ok, err := m.checkRelease(ctx)
	if err == nil && (target != nil && (!ok || !matchesTarget(r, target)) || retry != "" && (!ok || retry != r.File.SHA256)) {
		ok = false
		err = errTargetChanged
	}
	if err == nil && !ok && !required {
		// Nothing newer: the Node is up to date, as a check would say.
		m.mu.Lock()
		m.working = false
		m.info.State, m.info.Checked = app.UpdateIdle, m.now()
		m.offer(selfupdate.Release{})
		m.mu.Unlock()
		m.changed()
		release()
		return
	}
	withdrawn := err == nil && (!ok || required && !r.Required)
	if withdrawn {
		ok = false
		err = errors.New("no newer release is published")
	}
	found := ok
	if ok {
		m.mu.Lock()
		if required && m.state.waits(r.File.SHA256, m.now()) {
			m.offer(r)
			m.working, m.info.State = false, app.UpdateIdle
			m.mu.Unlock()
			m.changed()
			release()
			return
		}
		if m.state.refuses(r.File.SHA256) && r.File.SHA256 != retry {
			ok, err = false, app.ErrUpdateRefused
		}
		m.mu.Unlock()
	}
	// Keep the admission lease local to this install. The app can signal
	// relaunch as soon as the bundle moves, before Install returns.
	var resume func()
	if ok {
		u := *m.updater
		if m.try != nil {
			u.Trial = func(ctx context.Context, exe string) error { return m.try(ctx, exe, r) }
		}
		u.Ready = func(ctx context.Context) (func(), error) {
			if target != nil {
				var err error
				resume, err = m.preparePlanned(ctx, target)
				return resume, err
			}
			if m.info.Restarts {
				resume = m.ready(ctx)
				return resume, nil
			}
			return func() {}, nil
		}
		err = u.Install(ctx, r)
	}
	m.mu.Lock()
	m.working = false
	switch {
	case found:
		m.offer(r)
	case withdrawn:
		m.offer(selfupdate.Release{})
	}
	if ok && err == nil {
		m.remember(m.state.installed(r.File.SHA256))
	} else if stage, reason, failed := installFailure(err); ok && failed && m.ctx.Err() == nil {
		m.remember(m.state.failed(r, stage, reason, required, m.now()))
	}
	if err != nil {
		m.info.State, m.info.Error = app.UpdateError, installError(r.Version, err)
		m.log.Error("installing a release failed", "version", r.Version, "err", err)
	} else {
		m.info.State = app.UpdateReady
		m.log.Info("release installed", "version", r.Version)
	}
	restarts := m.info.Restarts
	m.mu.Unlock()
	m.changed()
	if err != nil || !restarts {
		release()
	}
	if err == nil && m.restart != nil {
		select {
		case <-m.ctx.Done():
		case <-time.After(updateRestartDelay):
			m.restart()
		}
	}
	if err == nil && !restarts && resume != nil {
		resume()
		return
	}
	if err == nil && m.restart == nil && resume != nil {
		// The app relaunches the Node; should it not, runs are taken again.
		select {
		case <-m.ctx.Done():
		case <-time.After(updateRelaunchLimit):
			resume()
			if target != nil {
				release()
			}
		}
	}
}

func (m *updateManager) SetUpdateAutoCheck(on bool) (app.UpdateInfo, error) {
	if err := saveUpdateAutoCheck(m.dir, on); err != nil {
		return app.UpdateInfo{}, fmt.Errorf("persist update setting: %w", err)
	}
	m.mu.Lock()
	m.info.AutoCheck = on
	info := m.info
	m.mu.Unlock()
	m.changed()
	return info, nil
}

func (m *updateManager) changed() {
	// Snapshot inside the publication lock so an older state cannot arrive last.
	m.publishMu.Lock()
	defer m.publishMu.Unlock()
	m.mu.Lock()
	info := m.info
	m.mu.Unlock()
	m.publish(info)
}

// Close waits for a check or install under way, which ends with the
// Node's context.
func (m *updateManager) Close() { m.wg.Wait() }
