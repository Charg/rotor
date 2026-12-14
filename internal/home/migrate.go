package home

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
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

// Move is one directory migration moves: From in the main checkout to To in the data directory.
type Move struct {
	From, To string
}

// Moves are the directories migration moves from the main checkout root to the data directory
// data: .scratch/ to jobs/ and .rotor/ to state/.
func Moves(root, data string) []Move {
	return []Move{
		{filepath.Join(root, LegacyJobs), filepath.Join(data, Jobs)},
		{filepath.Join(root, LegacyState), filepath.Join(data, State)},
	}
}

// UnmigratedError is the main checkout still holding the tracker or rotor's state.
type UnmigratedError struct {
	Root string
	// Dirs are the non-empty legacy directories, relative to Root (".scratch/", ".rotor/").
	Dirs []string
}

func (e *UnmigratedError) Error() string {
	return fmt.Sprintf("%s still holds %s: run `rotor migrate` to move them to rotor's data directory",
		e.Root, strings.Join(e.Dirs, " and "))
}

// CheckMigrated returns an *UnmigratedError when the main checkout root still holds a non-empty
// .scratch/ or .rotor/.
func CheckMigrated(root string) error {
	var dirs []string
	for _, d := range []string{LegacyJobs, LegacyState} {
		has, err := hasFiles(filepath.Join(root, d))
		if err != nil {
			return err
		}
		if has {
			dirs = append(dirs, d+"/")
		}
	}
	if len(dirs) == 0 {
		return nil
	}
	return &UnmigratedError{Root: root, Dirs: dirs}
}

// Migrate moves the main checkout root's .scratch/ and .rotor/ to the data directory data's
// jobs/ and state/ (a rename, or a copy then remove across filesystems), then claims data for
// root. It refuses, moving nothing, when a target already holds a file and its legacy directory
// has files to move. It returns the moves it made: a legacy directory that is missing or holds no
// file isn't moved.
func Migrate(root, data string) ([]Move, error) {
	var todo []Move
	for _, m := range Moves(root, data) {
		if has, err := hasFiles(m.From); err != nil || !has {
			if err != nil {
				return nil, err
			}
			continue
		}
		if has, err := hasFiles(m.To); err != nil {
			return nil, err
		} else if has {
			return nil, fmt.Errorf("%s already holds files: move them away, or set $%s to another project name for this checkout", m.To, ProjectEnv)
		}
		todo = append(todo, m)
	}
	if err := Claim(data, root); err != nil {
		return nil, err
	}
	var done []Move
	for _, m := range todo {
		if err := move(m.From, m.To); err != nil {
			return done, fmt.Errorf("move %s to %s: %w", m.From, m.To, err)
		}
		done = append(done, m)
	}
	return done, nil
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
