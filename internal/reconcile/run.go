package reconcile

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/ticket"
)

// Run runs passes until ctx is done and reports each one. A pass runs at once, then after any
// change: a core event for the project's terminals, or a change to the ticket files or rotor's
// state (the data directory's jobs and state), let settle for Debounce, and at least every Resync.
func (r *Reconciler) Run(ctx context.Context, report func(Pass)) {
	kick := make(chan struct{}, 1)
	trigger := func() {
		select {
		case kick <- struct{}{}:
		default:
		}
	}
	go r.watchCore(ctx, trigger)
	go watchFiles(ctx, r.Config.Data, trigger)

	debounce := r.Debounce
	if debounce <= 0 {
		debounce = DefaultDebounce
	}
	resync := r.Resync
	if resync <= 0 {
		resync = DefaultResync
	}
	tick := time.NewTicker(resync)
	defer tick.Stop()
	for {
		p := r.Pass(ctx)
		report(p)
		// A goal's settling tick may start, or a failed job's PR come due a check, before the next
		// resync: wake for it.
		var wake <-chan time.Time
		var timer *time.Timer
		if at, ok := nextWake(p, r.now()); ok {
			timer = time.NewTimer(at.Sub(r.now()))
			wake = timer.C
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-wake:
		case <-kick:
			if !sleep(ctx, debounce) {
				return
			}
			// Drop triggers that arrived while settling: this pass sees them.
			select {
			case <-kick:
			default:
			}
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

// nextWake is when Run wakes a pass after p with nothing to prompt it, at now: the earlier of its
// goals' next wait to end (nextGoalWake) and its next failed-PR check (Pass.Wake).
func nextWake(p Pass, now time.Time) (time.Time, bool) {
	at, ok := nextGoalWake(p.Goals, now)
	if !p.Wake.IsZero() && (!ok || p.Wake.Before(at)) {
		return p.Wake, true
	}
	return at, ok
}

// watchCore triggers on every core event for the project's terminals but heartbeats. The stream
// reconnects by itself; the snapshot after a reconnect triggers too.
func (r *Reconciler) watchCore(ctx context.Context, trigger func()) {
	s := r.Core.Subscribe(ctx, hc.SubscribeParams{Labels: map[string]string{hc.LabelProject: r.Config.Project}})
	for ev := range s.Events() {
		if ev.Kind != hc.EventHeartbeat {
			trigger()
		}
	}
}

// watchFiles triggers on changes under the data directory's jobs (home.Jobs), goals (home.Goals)
// and state (home.State: event log, results, verdicts). Without a watcher the periodic resync still runs.
func watchFiles(ctx context.Context, data string, trigger func()) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return
	}
	defer func() { _ = w.Close() }()
	// A new project has no jobs/, goals/ or state/ yet: make them, so what appears in them is seen.
	for _, d := range []string{home.Jobs, home.Goals, home.State} {
		_ = os.MkdirAll(filepath.Join(data, d), 0o755)
	}
	add := func() {
		dirs := []string{data, filepath.Join(data, home.Jobs), filepath.Join(data, home.Goals), filepath.Join(data, home.State)}
		jobs, _ := filepath.Glob(filepath.Join(data, home.Jobs, "*"))
		for _, f := range jobs {
			dirs = append(dirs, f, filepath.Join(f, "issues"))
		}
		goals, _ := filepath.Glob(filepath.Join(data, home.Goals, "*"))
		dirs = append(dirs, goals...)
		sub, _ := filepath.Glob(filepath.Join(data, home.State, "*"))
		dirs = append(dirs, sub...)
		for _, d := range dirs {
			if fi, err := os.Stat(d); err == nil && fi.IsDir() {
				_ = w.Add(d)
			}
		}
	}
	add()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-w.Events:
			if !ok {
				return
			}
			if ev.Has(fsnotify.Create) {
				add()
			}
			if relevant(data, ev.Name) {
				trigger()
			}
		case _, ok := <-w.Errors:
			if !ok {
				return
			}
			add()
			trigger()
		}
	}
}

// relevant reports whether a change at name can change a pass: anything under jobs/, goals/ or
// state/ except rotor's lock files, which every ticket write touches, and the pass's own record.
func relevant(data, name string) bool {
	rel, err := filepath.Rel(data, name)
	if err != nil {
		return false
	}
	switch rel {
	case ticket.LockFile, filepath.Join(home.State, "lock"):
		return false
	}
	slash := filepath.ToSlash(rel)
	if slash == RecordDir || strings.HasPrefix(slash, RecordDir+"/") {
		return false
	}
	first, _, _ := strings.Cut(slash, "/")
	return first == home.Jobs || first == home.Goals || first == home.State
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
