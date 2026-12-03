package ticket

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
)

// ScratchDir is the directory under the main checkout that holds features.
const ScratchDir = ".scratch"

var (
	featureDirRe = regexp.MustCompile(`^(.+)-(\d{5})$`)
	ticketFileRe = regexp.MustCompile(`^(\d{2})-(.+)\.md$`)
)

// Problem is a ticket file that couldn't be loaded.
type Problem struct {
	Path string
	Err  error
}

func (p Problem) Error() string { return fmt.Sprintf("%s: %v", p.Path, p.Err) }

// Store is the set of tickets under one main checkout.
type Store struct {
	Root     string
	Tickets  []*Ticket // sorted by ID
	Problems []Problem
}

// Load reads every ticket under root/.scratch/<slug>-<NNNNN>/issues/. Files that fail to parse are
// reported in Problems rather than failing the load.
func Load(root string) (*Store, error) {
	s := &Store{Root: root}
	features, err := os.ReadDir(filepath.Join(root, ScratchDir))
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	for _, fd := range features {
		fm := featureDirRe.FindStringSubmatch(fd.Name())
		if !fd.IsDir() || fm == nil {
			continue
		}
		serial, _ := strconv.Atoi(fm[2])
		issues := filepath.Join(root, ScratchDir, fd.Name(), "issues")
		files, err := os.ReadDir(issues)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			tm := ticketFileRe.FindStringSubmatch(f.Name())
			if f.IsDir() || tm == nil {
				continue
			}
			num, _ := strconv.Atoi(tm[1])
			path := filepath.Join(issues, f.Name())
			data, err := os.ReadFile(path)
			if err != nil {
				s.Problems = append(s.Problems, Problem{path, err})
				continue
			}
			t, err := Parse(ID{Feature: serial, Number: num}, fm[1], tm[2], path, data)
			if err != nil {
				s.Problems = append(s.Problems, Problem{path, err})
				continue
			}
			s.Tickets = append(s.Tickets, t)
		}
	}
	slices.SortFunc(s.Tickets, func(a, b *Ticket) int {
		switch {
		case a.ID.Less(b.ID):
			return -1
		case b.ID.Less(a.ID):
			return 1
		}
		return 0
	})
	for i := 1; i < len(s.Tickets); i++ {
		if s.Tickets[i].ID == s.Tickets[i-1].ID {
			s.Problems = append(s.Problems, Problem{s.Tickets[i].Path,
				fmt.Errorf("duplicate ticket id %s (also %s)", s.Tickets[i].ID, s.Tickets[i-1].Path)})
		}
	}
	return s, nil
}

// Get returns the ticket with id, or nil.
func (s *Store) Get(id ID) *Ticket {
	for _, t := range s.Tickets {
		if t.ID == id {
			return t
		}
	}
	return nil
}

// WriteFile atomically writes the ticket back to its path.
func WriteFile(t *Ticket) error {
	data, err := t.Marshal()
	if err != nil {
		return err
	}
	if err := WriteAtomic(t.Path, data); err != nil {
		return err
	}
	t.raw, t.dirty = data, false
	return nil
}

// WriteAtomic writes data to path through a temporary file and a rename, keeping path's mode.
func WriteAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".ticket-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if info, err := os.Stat(path); err == nil {
		if err := os.Chmod(tmp.Name(), info.Mode().Perm()); err != nil {
			return err
		}
	} else if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ParseFeatureDir splits a feature directory name, <slug>-<NNNNN>, into its slug and serial.
func ParseFeatureDir(name string) (slug string, serial int, ok bool) {
	m := featureDirRe.FindStringSubmatch(name)
	if m == nil {
		return "", 0, false
	}
	serial, _ = strconv.Atoi(m[2])
	return m[1], serial, true
}
