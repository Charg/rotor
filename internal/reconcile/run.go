package reconcile

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// Run runs passes until ctx is done and reports each one. A pass runs at once, then after any
// change: a core event for the project's terminals, or a change to the ticket files or rotor's
// state (.scratch, .rotor), let settle for Debounce, and at least every Resync.
func (r *Reconciler) Run(ctx context.Context, report func(Pass)) {
	kick := make(chan struct{}, 1)
	trigger := func() {
		select {
		case kick <- struct{}{}:
		default:
		}
	}
	go r.watchCore(ctx, trigger)
	go watchFiles(ctx, r.Config.Root, trigger)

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
		report(r.Pass(ctx))
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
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
	}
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

// watchFiles triggers on changes under root's .scratch (tickets) and .rotor (event log, results,
// verdicts). Without a watcher the periodic resync still runs.
func watchFiles(ctx context.Context, root string, trigger func()) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return
	}
	defer func() { _ = w.Close() }()
	add := func() {
		dirs := []string{root, filepath.Join(root, ticket.ScratchDir), filepath.Join(root, ticket.RotorDir)}
		features, _ := filepath.Glob(filepath.Join(root, ticket.ScratchDir, "*"))
		for _, f := range features {
			dirs = append(dirs, f, filepath.Join(f, "issues"))
		}
		sub, _ := filepath.Glob(filepath.Join(root, ticket.RotorDir, "*"))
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
			if relevant(root, ev.Name) {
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

// relevant reports whether a change at name can change a pass: anything under .scratch or .rotor
// except rotor's lock files, which every ticket write touches, and the pass's own record.
func relevant(root, name string) bool {
	rel, err := filepath.Rel(root, name)
	if err != nil {
		return false
	}
	switch rel {
	case ticket.LockFile, filepath.Join(ticket.RotorDir, "lock"):
		return false
	}
	slash := filepath.ToSlash(rel)
	if slash == RecordDir || strings.HasPrefix(slash, RecordDir+"/") {
		return false
	}
	first, _, _ := strings.Cut(slash, "/")
	return first == ticket.ScratchDir || first == ticket.RotorDir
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
