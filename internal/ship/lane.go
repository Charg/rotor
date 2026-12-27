package ship

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// ErrBusy is returned when the build lane is taken: another build or delivery runs.
var ErrBusy = errors.New("another ship build or delivery is running")

// LanePath is the build lane's lock file, <data>/state/ship/lane.
func LanePath(data string) string { return filepath.Join(Dir(data), "lane") }

// TryLane takes the project's build lane without waiting; ok is false while another process
// holds it. release frees it (as does the process ending).
func TryLane(data string) (release func(), ok bool, err error) {
	path := LanePath(data)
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

// LaneBusy reports whether another process holds the build lane.
func LaneBusy(data string) (bool, error) {
	release, ok, err := TryLane(data)
	if err != nil {
		return false, err
	}
	release()
	return !ok, nil
}

// lanePoll is how often acquireLane tries again.
const lanePoll = 100 * time.Millisecond

// acquireLane takes the lane, trying for up to wait (a LaneBusy check holds it for an instant),
// or fails with ErrBusy.
func acquireLane(ctx context.Context, data string, wait time.Duration) (func(), error) {
	deadline := time.Now().Add(wait)
	for {
		release, ok, err := TryLane(data)
		if err != nil {
			return nil, err
		}
		if ok {
			return release, nil
		}
		if !time.Now().Before(deadline) {
			return nil, ErrBusy
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(lanePoll):
		}
	}
}
