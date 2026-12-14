package home

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

// The directories rotor kept in the main checkout before the data directory: the tracker and
// rotor's state. Only migration (and the check that refuses a checkout still holding them) names
// them.
const (
	LegacyJobs  = ".scratch"
	LegacyState = ".rotor"
)

// legacyJobRe is a job directory's name, <slug>-<NNNNN> (ticket.ParseJobDir's pattern: this
// package imports no rotor package).
var legacyJobRe = regexp.MustCompile(`^.+-\d{5}$`)

// Move is one directory migration moved: From in the main checkout to To in the data directory.
type Move struct {
	From, To string
}

// legacyJobs returns the names of the job directories (<slug>-<NNNNN>/ holding a file) in the
// main checkout root's .scratch/. Anything else there (plans, notes) isn't rotor's and stays.
func legacyJobs(root string) ([]string, error) {
	dir := filepath.Join(root, LegacyJobs)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var jobs []string
	for _, e := range entries {
		if !e.IsDir() || !legacyJobRe.MatchString(e.Name()) {
			continue
		}
		has, err := hasFiles(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		if has {
			jobs = append(jobs, e.Name())
		}
	}
	return jobs, nil
}

// UnmigratedError is the main checkout still holding rotor's jobs or state.
type UnmigratedError struct {
	Root string
	// Jobs are the job directories in Root's .scratch/; State is whether .rotor/ holds a file.
	Jobs  []string
	State bool
}

func (e *UnmigratedError) Error() string {
	var what []string
	if len(e.Jobs) > 0 {
		what = append(what, fmt.Sprintf("jobs in %s/ (%s)", LegacyJobs, names(e.Jobs)))
	}
	if e.State {
		what = append(what, "rotor's state in "+LegacyState+"/")
	}
	return fmt.Sprintf("%s still holds %s: run `rotor migrate` to move them to rotor's data directory",
		e.Root, strings.Join(what, " and "))
}

// names lists up to three names, then how many more.
func names(ns []string) string {
	if len(ns) <= 3 {
		return strings.Join(ns, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(ns[:3], ", "), len(ns)-3)
}

// CheckMigrated returns an *UnmigratedError when the main checkout root still holds a job
// directory in .scratch/ or any file in .rotor/. Other files in .scratch/ don't count.
func CheckMigrated(root string) error {
	jobs, err := legacyJobs(root)
	if err != nil {
		return err
	}
	state, err := hasFiles(filepath.Join(root, LegacyState))
	if err != nil {
		return err
	}
	if len(jobs) == 0 && !state {
		return nil
	}
	return &UnmigratedError{Root: root, Jobs: jobs, State: state}
}

// Migrate moves the job directories in the main checkout root's .scratch/ into the data
// directory data's jobs/, and root's .rotor/ to its state/ (a rename, or a copy then remove
// across filesystems), then claims data for root. Anything else in .scratch/ stays, and
// .scratch/ goes only when the moves leave it empty. It refuses, moving nothing, when jobs/ or
// state/ already holds a file while there is something to move into it, naming what is left in
// the checkout. It returns the moves it made.
func Migrate(root, data string) ([]Move, error) {
	jobs, err := legacyJobs(root)
	if err != nil {
		return nil, err
	}
	scratch, rotor := filepath.Join(root, LegacyJobs), filepath.Join(root, LegacyState)
	state, err := hasFiles(rotor)
	if err != nil {
		return nil, err
	}
	if len(jobs) > 0 {
		if err := emptyTarget(filepath.Join(data, Jobs), fmt.Sprintf("the jobs %s in %s", names(jobs), scratch)); err != nil {
			return nil, err
		}
	}
	if state {
		if err := emptyTarget(filepath.Join(data, State), rotor); err != nil {
			return nil, err
		}
	}
	if err := Claim(data, root); err != nil {
		return nil, err
	}
	var todo []Move
	for _, j := range jobs {
		todo = append(todo, Move{filepath.Join(scratch, j), filepath.Join(data, Jobs, j)})
	}
	if state {
		todo = append(todo, Move{rotor, filepath.Join(data, State)})
	}
	var done []Move
	for _, m := range todo {
		if err := move(m.From, m.To); err != nil {
			return done, fmt.Errorf("move %s to %s: %w", m.From, m.To, err)
		}
		done = append(done, m)
	}
	if len(jobs) > 0 {
		_ = os.Remove(scratch) // only when empty: the rest isn't rotor's
	}
	return done, nil
}

// emptyTarget refuses when target already holds a file while left, in the main checkout, would
// move into it.
func emptyTarget(target, left string) error {
	has, err := hasFiles(target)
	if err != nil || !has {
		return err
	}
	return fmt.Errorf("%s already holds files, so %s can't move there: if they were migrated already "+
		"and are left over, remove them from the checkout; otherwise set $%s to another project name for this checkout",
		target, left, ProjectEnv)
}

// move renames from to to, which holds no file (empty directories at most), copying then
// removing when they are on different filesystems.
func move(from, to string) error {
	if err := os.RemoveAll(to); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	err := os.Rename(from, to)
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	if err := copyTree(from, to); err != nil {
		_ = os.RemoveAll(to)
		return err
	}
	return os.RemoveAll(from)
}

// copyTree copies the directory from to to: directories, regular files (with their modes) and
// symlinks.
func copyTree(from, to string) error {
	return filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		dst := filepath.Join(to, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(dst, info.Mode().Perm())
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(target, dst)
		case info.Mode().IsRegular():
			return copyFile(path, dst, info.Mode().Perm())
		}
		return nil // sockets, fifos: nothing rotor writes
	})
}

func copyFile(from, to string, mode fs.FileMode) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// hasFiles reports whether dir holds anything but directories: a missing dir, or one holding only
// empty directories, holds none.
func hasFiles(dir string) (bool, error) {
	found := false
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return found, err
}
