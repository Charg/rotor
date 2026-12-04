package job

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/Charg/rotor/internal/ticket"
)

// Store is the set of jobs under one main checkout, with their tickets.
type Store struct {
	Root string
	Jobs []*Job // sorted by serial
	// Tickets is the ticket store the jobs' tickets come from.
	Tickets  *ticket.Store
	Problems []ticket.Problem
}

// Load reads every job directory under root/.scratch/ and its tickets. A missing spec.md loads
// as an empty derived spec. Specs that fail to parse are reported in Problems rather than failing
// the load; ticket problems are reported there too.
func Load(root string) (*Store, error) {
	tickets, err := ticket.Load(root)
	if err != nil {
		return nil, err
	}
	s := &Store{Root: root, Tickets: tickets, Problems: slices.Clone(tickets.Problems)}
	byJob := map[int][]*ticket.Ticket{}
	for _, t := range tickets.Tickets {
		byJob[t.ID.Job] = append(byJob[t.ID.Job], t)
	}
	dirs, err := os.ReadDir(filepath.Join(root, ticket.ScratchDir))
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	for _, d := range dirs {
		slug, serial, ok := ticket.ParseJobDir(d.Name())
		if !d.IsDir() || !ok {
			continue
		}
		f, err := read(filepath.Join(root, ticket.ScratchDir, d.Name()), slug, serial, byJob[serial])
		if err != nil {
			s.Problems = append(s.Problems, ticket.Problem{Path: filepath.Join(root, ticket.ScratchDir, d.Name(), SpecFile), Err: err})
			continue
		}
		s.Jobs = append(s.Jobs, f)
	}
	slices.SortStableFunc(s.Jobs, func(a, b *Job) int { return a.Serial - b.Serial })
	for i := 1; i < len(s.Jobs); i++ {
		if s.Jobs[i].Serial == s.Jobs[i-1].Serial {
			s.Problems = append(s.Problems, ticket.Problem{Path: s.Jobs[i].Dir,
				Err: fmt.Errorf("duplicate feature serial %s (also %s)", s.Jobs[i].ID(), s.Jobs[i-1].Dir)})
		}
	}
	return s, nil
}

// Get returns the job with serial, or nil.
func (s *Store) Get(serial int) *Job {
	for _, f := range s.Jobs {
		if f.Serial == serial {
			return f
		}
	}
	return nil
}

// read parses the spec in job directory dir.
func read(dir, slug string, serial int, tickets []*ticket.Ticket) (*Job, error) {
	path := filepath.Join(dir, SpecFile)
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return Parse(serial, slug, dir, path, data, tickets)
}

// Find reads the single job with serial under root, and its tickets, straight from disk.
func Find(root string, serial int) (*Job, error) {
	matches, err := filepath.Glob(filepath.Join(root, ticket.ScratchDir, "*-"+FormatSerial(serial)))
	if err != nil {
		return nil, err
	}
	var found []string
	var slug string
	for _, m := range matches {
		if sl, _, ok := ticket.ParseJobDir(filepath.Base(m)); ok {
			if info, err := os.Stat(m); err == nil && info.IsDir() {
				found = append(found, m)
				slug = sl
			}
		}
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("no feature %s", FormatSerial(serial))
	case 1:
	default:
		return nil, fmt.Errorf("duplicate feature serial %s: %v", FormatSerial(serial), found)
	}
	tickets, err := ticket.Load(root)
	if err != nil {
		return nil, err
	}
	var mine []*ticket.Ticket
	for _, t := range tickets.Tickets {
		if t.ID.Job == serial {
			mine = append(mine, t)
		}
	}
	f, err := read(found[0], slug, serial, mine)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(found[0], SpecFile), err)
	}
	return f, nil
}

// WriteFile atomically writes the job's spec back to its path.
func WriteFile(f *Job) error {
	data, err := f.Marshal()
	if err != nil {
		return err
	}
	if err := ticket.WriteAtomic(f.Path, data); err != nil {
		return err
	}
	f.raw, f.dirty, f.Derived = data, false, false
	return nil
}
