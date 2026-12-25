package app

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/apppb"
)

type watchJob struct {
	watch  sessionWatch
	resume bool
}

type watchResult struct {
	id     string
	reason string
	text   string
	exit   *int32
	hash   [32]byte
	held   *agentprocess.Held
}

type activeWatch struct {
	mode   string
	cancel context.CancelFunc
	result *watchResult
}

func (a *App) pokeWatches() {
	select {
	case a.watchPoke <- struct{}{}:
	default:
	}
}

func (a *App) watchLoop(ctx context.Context) {
	var workers sync.WaitGroup
	defer workers.Wait()
	active := make(map[string]*activeWatch, watchChecks+watchWaits)
	defer func() {
		for _, w := range active {
			w.cancel()
			if w.result != nil && w.result.held != nil {
				w.result.held.Release()
			}
		}
	}()
	results := make(chan watchResult)
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for ctx.Err() == nil {
		next := time.Now().Add(time.Hour)
		for id, w := range active {
			if w.result == nil {
				continue
			}
			if err := a.finishWatch(ctx, *w.result); err != nil {
				next = time.Now().Add(time.Second)
				continue
			}
			if w.result.held != nil {
				w.result.held.Forget()
			}
			w.cancel()
			delete(active, id)
		}
		scanned := time.Now()
		jobs, live, at, err := a.scanWatches(ctx, active, scanned)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("scanning session watches", "error", err)
			}
			next = scanned.Add(time.Second)
		} else {
			next = earlierWatchTime(next, at)
			for id, run := range active {
				if _, found := live[id]; !found {
					run.cancel()
				}
			}
			a.sweepWatchSecrets(ctx, live, scanned)
			a.sweepWatchHolders(ctx, live, active, scanned)
			for _, j := range jobs {
				runCtx, cancel := context.WithCancel(ctx)
				active[j.watch.ID] = &activeWatch{mode: j.watch.Mode, cancel: cancel}
				workers.Go(func() {
					result := a.runWatch(ctx, runCtx, j)
					select {
					case results <- result:
					case <-ctx.Done():
						if result.held != nil {
							result.held.Release()
						}
					}
				})
			}
		}
		timer.Reset(time.Until(next))
		select {
		case <-ctx.Done():
		case <-timer.C:
		case <-a.watchPoke:
		case r := <-results:
			active[r.id].result = &r
		}
	}
}

func earlierWatchTime(old, next time.Time) time.Time {
	if !next.IsZero() && (old.IsZero() || next.Before(old)) {
		return next
	}
	return old
}

// scanWatches returns the live watch ids, with whether each still needs
// its credentials. A finished watch can still wait to deliver its result.
func (a *App) scanWatches(ctx context.Context, active map[string]*activeWatch, now time.Time) (jobs []watchJob, live map[string]bool, next time.Time, err error) {
	err = a.srv.Update(ctx, func(tx state.Tx) error {
		jobs, live, next = nil, make(map[string]bool), time.Time{}
		slots := map[string]int{"poll": watchChecks, "wait": watchWaits}
		for _, run := range active {
			slots[run.mode]--
		}
		added, err := watchIDs(tx)
		if err != nil {
			return err
		}
		for _, id := range added {
			w, found, err := readWatchRow[sessionWatch](tx, id)
			if err != nil {
				return err
			}
			if !found {
				continue
			}
			s, err := loadSession(tx, w.Session)
			if isNotFound(err) {
				if err := deleteWatch(tx, nil, id); err != nil {
					return err
				}
				continue
			}
			if err != nil {
				return err
			}
			if s.Unlisted || s.Elsewhere != nil {
				if err := a.endSessionWatches(tx, s); err != nil {
					return err
				}
				if err := saveSession(tx, s); err != nil {
					return err
				}
				continue
			}
			if active[id] != nil {
				live[id] = w.Secrets && !w.End
				continue
			}
			keep, job, err := a.scanWatch(tx, s, &w, now, slots[w.Mode] > 0)
			if err != nil {
				return err
			}
			if keep {
				// A full queue may delay delivery past expiry. A poll
				// cannot run again then, even while its wake still waits.
				// A held wait can need its secrets to redact replay.
				live[id] = w.Secrets && !w.End && (w.Mode != "poll" || now.Before(w.Expires))
			}
			if job != nil {
				jobs = append(jobs, *job)
				slots[w.Mode]--
			} else if keep && (w.Deliver || w.Mode == "timer" || w.Next.After(now)) {
				next = earlierWatchTime(next, w.Next)
			}
			if keep && (!w.Deliver || live[id]) && job == nil && w.Expires.After(now) {
				next = earlierWatchTime(next, w.Expires)
			}
		}
		return nil
	})
	return jobs, live, next, err
}

func (a *App) scanWatch(tx state.Tx, s *apppb.Session, w *sessionWatch, now time.Time, slot bool) (bool, *watchJob, error) {
	switch {
	case w.Deliver:
		if now.Before(w.Next) {
			return true, nil, nil
		}
		keep, err := a.deliverWatch(tx, s, w, now)
		return keep, nil, err
	case w.Child != nil && (!now.Before(w.Next) || !now.Before(w.Expires)):
		keep, err := a.scanScheduledChild(tx, s, w, now)
		return keep, nil, err
	case w.Mode == "timer" && !now.Before(w.Next):
		keep, err := a.recordWatchResult(tx, s, w, now, watchResult{reason: "matched", text: w.Prompt})
		return keep, nil, err
	case !now.Before(w.Expires) && (w.Mode != "wait" || w.Started.IsZero()):
		keep, err := a.recordWatchResult(tx, s, w, now, watchResult{reason: "expired"})
		return keep, nil, err
	case now.Before(w.Next), !slot:
		return true, nil, nil
	}
	resume := !w.Started.IsZero()
	if resume && w.Mode == "poll" {
		w.Next = w.Started.Add(w.Every)
		w.Started = time.Time{}
		if now.Before(w.Next) {
			return true, nil, saveWatch(tx, s, w)
		}
		resume = false
	}
	if !resume {
		w.Started = now
		if err := saveWatch(tx, s, w); err != nil {
			return true, nil, err
		}
	}
	return true, &watchJob{watch: *w, resume: resume}, nil
}

func (a *App) finishWatch(ctx context.Context, r watchResult) error {
	return a.srv.Update(ctx, func(tx state.Tx) error {
		w, found, err := readWatchRow[sessionWatch](tx, r.id)
		if err != nil || !found {
			return err
		}
		s, err := loadSession(tx, w.Session)
		if isNotFound(err) {
			return deleteWatch(tx, nil, w.ID)
		}
		if err != nil {
			return err
		}
		if s.Unlisted || s.Elsewhere != nil {
			if err := a.endSessionWatches(tx, s); err != nil {
				return err
			}
			return saveSession(tx, s)
		}
		_, err = a.recordWatchResult(tx, s, &w, time.Now(), r)
		return err
	})
}

func (a *App) recordWatchResult(tx state.Tx, s *apppb.Session, w *sessionWatch, now time.Time, r watchResult) (bool, error) {
	reason := r.reason
	if reason == "exited" && w.Mode == "poll" {
		reason = pollWatchReason(w, r)
	}
	w.Hash, w.Last, w.LastExit, w.LastResult = r.hash, now, r.exit, "checked"
	start := w.Started
	w.Started = time.Time{}
	w.Next = now.Add(w.Every)
	if reason == "" {
		return true, saveWatch(tx, s, w)
	}
	w.LastResult = reason
	w.Fires++
	w.End = w.Fires >= w.MaxFires || reason == "expired" || reason == "failed" || reason == "interrupted"
	w.Deliver = true
	delivery := watchDelivery{
		Text: watchText(w, r.text, now, start),
		Wake: &apppb.WatchWake{Id: w.ID, Name: w.Name, Reason: reason, Exit: r.exit, Output: r.text},
	}
	if err := putWatchRow(tx, "wake/"+w.ID, delivery); err != nil {
		return false, err
	}
	return a.deliverWatch(tx, s, w, now)
}

func pollWatchReason(w *sessionWatch, r watchResult) string {
	switch {
	case w.Until == "exit":
		return "exited"
	case w.Until == "success" && r.exit != nil && *r.exit == 0:
		return "matched"
	case w.Until == "change" && w.LastResult != "" && w.Hash != r.hash:
		return "changed"
	default:
		return ""
	}
}

type watchDelivery struct {
	Text string
	Wake *apppb.WatchWake
}

func (a *App) deliverWatch(tx state.Tx, s *apppb.Session, w *sessionWatch, now time.Time) (bool, error) {
	delivery, _, err := readWatchRow[watchDelivery](tx, "wake/"+w.ID)
	if err != nil {
		return false, err
	}
	next := now.Add(w.Every)
	if w.Mode == "timer" && (w.Prompt != "" || !w.TimerAt.IsZero()) {
		next = w.nextTimer(now)
		if now.After(w.Expires) {
			// A delayed delivery must not revive an expired reminder.
			slog.Info("skipping an expired timer prompt", "watch", w.ID)
			w.LastResult, delivery.Wake.Reason, delivery.Wake.Output = "expired", "expired", ""
		}
		if next.IsZero() || next.After(w.Expires) {
			w.End = true
			delivery.Text = watchText(w, delivery.Wake.Output, now, time.Time{})
		}
	}
	id, err := a.queueWatch(tx, s, w, delivery)
	var rejected *state.Rejection
	if errors.As(err, &rejected) && rejected.Code == "busy" {
		w.Next = now.Add(time.Second)
		return true, saveWatch(tx, s, w)
	}
	if errors.As(err, &rejected) {
		// An agent may stop allowing scheduled turns while a watch is live.
		w.End = true
		if err := removeQueuedWatches(tx, s.Id, w.ID); err != nil {
			return false, err
		}
		err = nil
	}
	if err != nil {
		return false, err
	}
	if w.End {
		if err := deleteWatch(tx, s, w.ID); err != nil {
			return false, err
		}
		return false, saveSession(tx, s)
	}
	w.Pending, w.Deliver, w.Next = id, false, next
	if err := tx.Delete(watchRows, "wake/"+w.ID); err != nil {
		return false, err
	}
	return true, saveWatch(tx, s, w)
}

func (a *App) queueWatch(tx state.Tx, s *apppb.Session, w *sessionWatch, delivery watchDelivery) (int64, error) {
	if err := a.mayRun(tx, s, apppb.AgentUse_AGENT_USE_SCHEDULED); err != nil {
		return 0, err
	}
	if w.Pending != 0 {
		q, err := loadQueue(tx, s.Id)
		if err != nil {
			return 0, err
		}
		pending, err := q.queued(w.Pending)
		if err != nil {
			return 0, err
		}
		if pending != nil {
			grow := int64(len(delivery.Text) - len(pending.Text))
			if q.held()+grow > a.queueRoom().bytes {
				return 0, &state.Rejection{Code: "busy", Message: "a turn is running and the queue is full"}
			}
			q.index.Bytes += grow
			pending.Text, pending.Watch = delivery.Text, delivery.Wake
			if err := q.put(pending); err != nil {
				return 0, err
			}
			return pending.Id, q.save()
		}
	}
	m := &apppb.QueuedMessage{Text: delivery.Text, Watch: delivery.Wake}
	_, err := a.submit(tx, s, m, false)
	return m.Id, err
}
