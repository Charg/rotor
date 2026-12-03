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
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/fsnotify/fsnotify"

	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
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

// WatchFiles sends a FilesMsg at once and again after every change to the ticket files under
// root/.scratch, the event log, the escalation queue or the verdicts in root/.rotor.
func WatchFiles(root string) Loop {
	return func(ctx context.Context, send func(tea.Msg)) {
		w, err := fsnotify.NewWatcher()
		if err != nil {
			send(NoticeMsg{Err: fmt.Errorf("watch files: %w (changes won't show until restart)", err)})
		} else {
			defer func() { _ = w.Close() }()
			watchDirs(w, root)
		}
		load := func() {
			f, err := LoadFiles(root)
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
					watchDirs(w, root)
				}
				if relevant(root, ev.Name) {
					timer.Reset(FileDebounce)
				}
			case err, ok := <-w.Errors:
				if !ok {
					return
				}
				send(NoticeMsg{Err: fmt.Errorf("watch files: %w", err)})
				watchDirs(w, root)
				timer.Reset(FileDebounce)
			case <-timer.C:
				load()
			}
		}
	}
}

// watchDirs adds every directory the board reads to w: the root (to see .scratch and .rotor
// appear), .scratch, each feature and its issues, .rotor and its verdicts. Adding is idempotent,
// so it runs again whenever something is created.
func watchDirs(w *fsnotify.Watcher, root string) {
	dirs := []string{
		root,
		filepath.Join(root, ticket.ScratchDir),
		filepath.Join(root, ticket.RotorDir),
		filepath.Join(root, VerdictDir),
	}
	features, _ := filepath.Glob(filepath.Join(root, ticket.ScratchDir, "*"))
	for _, f := range features {
		dirs = append(dirs, f, filepath.Join(f, "issues"))
	}
	for _, d := range dirs {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			_ = w.Add(d)
		}
	}
}

// relevant reports whether a change at name can change what the board shows.
func relevant(root, name string) bool {
	rel, err := filepath.Rel(root, name)
	if err != nil {
		return false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	switch parts[0] {
	case ticket.ScratchDir:
		return true
	case ticket.RotorDir:
		return len(parts) == 1 || rel == filepath.FromSlash(events.File) || rel == filepath.FromSlash(escalate.File) ||
			parts[1] == path.Base(VerdictDir)
	}
	return false
}

// BoardLock is the board's single-instance lock file, relative to the main checkout.
const BoardLock = ticket.RotorDir + "/lock"

// TryLock takes the board lock for root without waiting. held is false when another board has it;
// this one should then run read-only. release frees the lock (the kernel also frees it if the
// process dies).
func TryLock(root string) (release func(), held bool, err error) {
	path := filepath.Join(root, BoardLock)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, false, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	switch {
	case errors.Is(err, syscall.EWOULDBLOCK):
		_ = f.Close()
		return func() {}, false, nil
	case err != nil:
		_ = f.Close()
		return nil, false, fmt.Errorf("lock %s: %w", path, err)
	}
	return func() { _ = f.Close() }, true, nil
}
