package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/fsnotify/fsnotify"

	"github.com/Charg/rotor/internal/board"
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/pause"
	"github.com/Charg/rotor/internal/reconcile"
)

// Loop is a background task that runs alongside the board and feeds it messages through send
// until ctx is done. The file watcher and core subscription are Loops; so is the reconciler.
type Loop func(ctx context.Context, send func(tea.Msg))

// Run shows the board on the terminal until the user quits or ctx is done, with loops running
// next to it. Loops are stopped and waited for before Run returns.
func Run(ctx context.Context, m *Model, loops ...Loop) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	p := tea.NewProgram(m, tea.WithContext(ctx))
	var wg sync.WaitGroup
	for _, l := range loops {
		wg.Go(func() { l(ctx, p.Send) })
	}
	_, err := p.Run()
	cancel()
	wg.Wait()
	if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
		return nil
	}
	return err
}

// WatchCore streams the project's terminals from the core: CoreMsg for every event but heartbeats.
// The stream reconnects by itself; a disconnect arrives as EventDisconnected and the next snapshot
// replaces the board's view.
func WatchCore(api hc.API, project string) Loop {
	return func(ctx context.Context, send func(tea.Msg)) {
		s := api.Subscribe(ctx, hc.SubscribeParams{Labels: map[string]string{hc.LabelProject: project}})
		for ev := range s.Events() {
			if ev.Kind != hc.EventHeartbeat {
				send(CoreMsg{Event: ev})
			}
		}
	}
}

// FileDebounce is how long the watcher lets changes settle before reloading.
const FileDebounce = 100 * time.Millisecond

// WatchFiles sends a FilesMsg at once and again after every change to the job files under
// data/jobs, the goals under data/goals, the event log, the escalation queue, the pause flag, the verdicts, the reconciler's
// decision or the PR snapshots in data/state.
func WatchFiles(data string) Loop {
	return func(ctx context.Context, send func(tea.Msg)) {
		w, err := fsnotify.NewWatcher()
		if err != nil {
			send(NoticeMsg{Err: fmt.Errorf("watch files: %w (changes won't show until restart)", err)})
		} else {
			defer func() { _ = w.Close() }()
			// A new project has no jobs/, goals/ or state/ yet: make them, so what appears in them is seen.
			for _, d := range []string{home.Jobs, home.Goals, home.State} {
				_ = os.MkdirAll(filepath.Join(data, d), 0o755)
			}
			watchDirs(w, data)
		}
		// Goal spend is read through one cache for the board's life, as the reconciler does.
		cache := cost.NewSpendCache(cost.ConfigDir(), data)
		cache.Fresh = cost.SpendFresh
		load := func() {
			f, err := board.LoadWithSpend(data, cache)
			send(FilesMsg{Files: f, Err: err})
		}
		load()
		if w == nil {
			<-ctx.Done()
			return
		}
		timer := time.NewTimer(time.Hour)
		timer.Stop()
		for {
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case ev, ok := <-w.Events:
				if !ok {
					return
				}
				if ev.Has(fsnotify.Create) {
					watchDirs(w, data)
				}
				if relevant(data, ev.Name) {
					timer.Reset(FileDebounce)
				}
			case err, ok := <-w.Errors:
				if !ok {
					return
				}
				send(NoticeMsg{Err: fmt.Errorf("watch files: %w", err)})
				watchDirs(w, data)
				timer.Reset(FileDebounce)
			case <-timer.C:
				load()
			}
		}
	}
}

// watchDirs adds every directory the board reads to w: the data directory (to see jobs/, goals/
// and state/ appear), jobs/, each job and its issues, goals/ and each goal, state/, its verdicts, the reconciler's record and
// the PR snapshots.
// Adding is idempotent, so it runs again whenever something is created.
func watchDirs(w *fsnotify.Watcher, data string) {
	dirs := []string{
		data,
		filepath.Join(data, home.Jobs),
		filepath.Join(data, home.Goals),
		filepath.Join(data, home.State),
		filepath.Join(data, grade.VerdictDir),
		filepath.Join(data, reconcile.RecordDir),
		filepath.Join(data, merge.PRDir),
	}
	jobs, _ := filepath.Glob(filepath.Join(data, home.Jobs, "*"))
	for _, f := range jobs {
		dirs = append(dirs, f, filepath.Join(f, "issues"))
	}
	goals, _ := filepath.Glob(filepath.Join(data, home.Goals, "*"))
	dirs = append(dirs, goals...)
	// The directors' records: each goal's tick record, measure history and collected ticks.
	dirs = append(dirs, filepath.Join(data, goal.StateDir))
	directors, _ := filepath.Glob(filepath.Join(data, goal.StateDir, "*"))
	for _, d := range directors {
		dirs = append(dirs, d, filepath.Join(d, "ticks"))
	}
	for _, d := range dirs {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			_ = w.Add(d)
		}
	}
}

// relevant reports whether a change at name can change what the board shows.
func relevant(data, name string) bool {
	rel, err := filepath.Rel(data, name)
	if err != nil {
		return false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	switch parts[0] {
	case home.Jobs, home.Goals:
		return true
	case home.State:
		return len(parts) == 1 || rel == filepath.FromSlash(events.File) || rel == filepath.FromSlash(escalate.File) ||
			rel == filepath.FromSlash(pause.File) || rel == filepath.FromSlash(limit.File) || parts[1] == path.Base(grade.VerdictDir) ||
			parts[1] == path.Base(reconcile.RecordDir) || parts[1] == path.Base(merge.PRDir) || parts[1] == path.Base(goal.StateDir)
	}
	return false
}
