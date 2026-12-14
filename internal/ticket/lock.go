package ticket

import (
	"github.com/Charg/rotor/internal/home"

	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// LockFile is the ticket write lock's path relative to the main checkout.
const LockFile = home.State + "/lock.tickets"

// Lock takes the exclusive ticket write lock for the main checkout root, blocking until it's free.
// It's an flock, so it excludes other processes and other Lock calls in this one; the kernel drops
// it if the holder dies. Call unlock to release it.
func Lock(data string) (unlock func(), err error) {
	path := filepath.Join(data, LockFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	// Closing the file releases the flock.
	return func() { _ = f.Close() }, nil
}

// Find reads the single ticket with id under root, straight from disk.
func Find(data string, id ID) (*Ticket, error) {
	pattern := filepath.Join(data, home.Jobs, fmt.Sprintf("*-%05d", id.Job), "issues",
		fmt.Sprintf("%02d-*.md", id.Number))
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return nil, err
	}
	var found []string
	var jobSlug, slug string
	for _, m := range matches {
		fm := jobDirRe.FindStringSubmatch(filepath.Base(filepath.Dir(filepath.Dir(m))))
		tm := ticketFileRe.FindStringSubmatch(filepath.Base(m))
		if fm == nil || tm == nil {
			continue
		}
		found = append(found, m)
		jobSlug, slug = fm[1], tm[2]
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("no ticket %s", id)
	case 1:
	default:
		return nil, fmt.Errorf("duplicate ticket id %s: %v", id, found)
	}
	b, err := os.ReadFile(found[0])
	if err != nil {
		return nil, err
	}
	t, err := Parse(id, jobSlug, slug, found[0], b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", found[0], err)
	}
	return t, nil
}
