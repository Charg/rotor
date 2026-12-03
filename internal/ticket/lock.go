package ticket

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// RotorDir is the directory under the main checkout that holds rotor's runtime state.
const RotorDir = ".rotor"

// LockFile is the ticket write lock's path relative to the main checkout.
const LockFile = RotorDir + "/lock.tickets"

// Lock takes the exclusive ticket write lock for the main checkout root, blocking until it's free.
// It's an flock, so it excludes other processes and other Lock calls in this one; the kernel drops
// it if the holder dies. Call unlock to release it.
func Lock(root string) (unlock func(), err error) {
	path := filepath.Join(root, LockFile)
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

// ResultPath returns where the worker writes its result for id: <root>/.rotor/results/<NNNNN>-<NN>.md.
func ResultPath(root string, id ID) string {
	return filepath.Join(root, RotorDir, "results", fmt.Sprintf("%05d-%02d.md", id.Feature, id.Number))
}

// Find reads the single ticket with id under root, straight from disk.
func Find(root string, id ID) (*Ticket, error) {
	pattern := filepath.Join(root, ScratchDir, fmt.Sprintf("*-%05d", id.Feature), "issues",
		fmt.Sprintf("%02d-*.md", id.Number))
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return nil, err
	}
	var found []string
	var featureSlug, slug string
	for _, m := range matches {
		fm := featureDirRe.FindStringSubmatch(filepath.Base(filepath.Dir(filepath.Dir(m))))
		tm := ticketFileRe.FindStringSubmatch(filepath.Base(m))
		if fm == nil || tm == nil {
			continue
		}
		found = append(found, m)
		featureSlug, slug = fm[1], tm[2]
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("no ticket %s", id)
	case 1:
	default:
		return nil, fmt.Errorf("duplicate ticket id %s: %v", id, found)
	}
	data, err := os.ReadFile(found[0])
	if err != nil {
		return nil, err
	}
	t, err := Parse(id, featureSlug, slug, found[0], data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", found[0], err)
	}
	return t, nil
}
