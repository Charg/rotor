package goal

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/ticket"
)

// StateDir is where the directors' records live, one <slug>/ per goal, relative to the project's
// data directory.
const StateDir = home.State + "/director"

// Dir is goal slug's directory under the project's data directory data.
func Dir(data, slug string) string { return filepath.Join(data, home.Goals, slug) }

// Path is goal slug's goal.md.
func Path(data, slug string) string { return filepath.Join(Dir(data, slug), File) }

// Load reads goal slug straight from disk.
func Load(data, slug string) (*Goal, error) {
	if err := CheckSlug(slug); err != nil {
		return nil, err
	}
	path := Path(data, slug)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("no goal %s (no %s)", slug, path)
	}
	if err != nil {
		return nil, err
	}
	g, err := Parse(slug, Dir(data, slug), path, b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return g, nil
}

// Exists reports whether goal slug has a goal.md.
func Exists(data, slug string) bool {
	if CheckSlug(slug) != nil {
		return false
	}
	_, err := os.Stat(Path(data, slug))
	return err == nil
}

// List reads every goal under data/goals/, sorted by slug. A directory named like a goal whose
// goal.md is missing or doesn't parse is reported in the problems rather than failing the list;
// anything else there is ignored.
func List(data string) ([]*Goal, []ticket.Problem, error) {
	dirs, err := os.ReadDir(filepath.Join(data, home.Goals))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var goals []*Goal
	var problems []ticket.Problem
	for _, d := range dirs {
		if !d.IsDir() || CheckSlug(d.Name()) != nil {
			continue
		}
		g, err := Load(data, d.Name())
		if err != nil {
			problems = append(problems, ticket.Problem{Path: Path(data, d.Name()), Err: err})
			continue
		}
		goals = append(goals, g)
	}
	slices.SortFunc(goals, func(a, b *Goal) int { return strings.Compare(a.Slug, b.Slug) })
	return goals, problems, nil
}

// WriteFile atomically writes goal.md back to its path.
func WriteFile(g *Goal) error {
	b, err := g.Marshal()
	if err != nil {
		return err
	}
	if err := ticket.WriteAtomic(g.Path, b); err != nil {
		return err
	}
	g.raw, g.dirty = b, false
	return nil
}

// Skeleton is a new draft goal.md for slug: the fields to fill in, commented, and the body's
// sections.
func Skeleton(slug, title string) []byte {
	if title == "" {
		title = "<title>"
	}
	return []byte(`---
status: draft
# repo: ""                 # the repo the measure runs in; "" is the primary
# measure:                 # optional: a command printing {"passing":N,"total":M} or a number
#   command: just measure
#   timeout: 15m
done_when: ""              # with a measure, e.g. passing == total; without, prose
budget:
  total: 0                 # dollars; only a person changes it (rotor goal budget)
  warn: 0.8
# weight: 1                # share of max_workers against other goals
# max_jobs: 50
# stop: {stall_jobs: 5, stall_dollars: 0, failures: 3}
# checkpoints: []          # gates the director stops at for a person
# model: ""
done: confirm              # confirm (a person accepts) or director
---

# ` + slug + " - " + title + `

## Objective

## Done when

## Constraints
`)
}

// Create writes goal slug's draft goal.md (Skeleton) under the ticket lock, refusing a slug that
// already has a goal directory.
func Create(data, slug, title string) (*Goal, error) {
	if err := CheckSlug(slug); err != nil {
		return nil, err
	}
	unlock, err := ticket.Lock(data)
	if err != nil {
		return nil, err
	}
	defer unlock()
	dir := Dir(data, slug)
	if _, err := os.Stat(dir); err == nil {
		return nil, fmt.Errorf("goal %s already exists (%s)", slug, dir)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if err := ticket.WriteAtomic(Path(data, slug), Skeleton(slug, title)); err != nil {
		return nil, err
	}
	return Load(data, slug)
}
