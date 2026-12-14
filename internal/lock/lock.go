// Package lock is the board lock: the single-instance flock on state/lock that a board takes to
// host the reconciler, and that the CLI commands acting on tickets (dispatch, grade, reap) take so
// they can't race it.
package lock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/Charg/rotor/internal/home"
)

// Board is the board lock file, relative to the project's data directory.
const Board = home.State + "/lock"

// ErrHeld is returned by Acquire when another process holds the board lock.
var ErrHeld = errors.New("a rotor board is running and owns dispatch; use the board, or stop it")

// Try takes the board lock for root without waiting. held is false when another process has it.
// release frees the lock (the kernel also frees it if the process dies).
func Try(data string) (release func(), held bool, err error) {
	path := filepath.Join(data, Board)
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

// Acquire takes the board lock for root or fails with ErrHeld if another process has it.
func Acquire(data string) (release func(), err error) {
	release, held, err := Try(data)
	if err != nil {
		return nil, err
	}
	if !held {
		return nil, ErrHeld
	}
	return release, nil
}
