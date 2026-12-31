package skills

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// MgmtName is the mgmt agent's skill: how to handle escalations.
const MgmtName = "rotor-mgmt"

// Mgmt is skills/rotor-mgmt/SKILL.md.
//
//go:embed rotor-mgmt/SKILL.md
var Mgmt []byte

// PlannerName is the planner's skill: how to shape, write and ready jobs with the human.
const PlannerName = "rotor-planner"

// Planner is skills/rotor-planner/SKILL.md.
//
//go:embed rotor-planner/SKILL.md
var Planner []byte

// DirectorName is a goal director tick's skill: how to work one tick of a goal.
const DirectorName = "rotor-director"

// Director is skills/rotor-director/SKILL.md.
//
//go:embed rotor-director/SKILL.md
var Director []byte

// Skill is one skill rotor installs.
type Skill struct {
	Name string
	// About says what the skill is for, for init's output.
	About string
	Body  []byte
}

// All are the skills rotor installs, in order.
var All = []Skill{
	{MgmtName, "how mgmt handles escalations", Mgmt},
	{PlannerName, "how the planner shapes and readies jobs", Planner},
	{DirectorName, "how a goal director's tick works its goal", Director},
}

// Dir is where skill name is installed, relative to the main checkout, slash-separated: a project
// skill, which the Claude Code sessions in the mgmt and planner tabs and goal directors' ticks
// (started there) load.
func Dir(name string) string { return path.Join(".claude", "skills", name) }

// Path is the installed SKILL.md of skill name, relative to the main checkout, slash-separated.
func Path(name string) string { return path.Join(Dir(name), "SKILL.md") }

// State is what Install found or did with a skill, or what Check found.
type State string

// States.
const (
	// Written: it was missing and Install wrote it.
	Written State = "written"
	// Updated: its content differed from the embedded one and Install replaced it.
	Updated State = "updated"
	// Current: it matches the embedded one; nothing was written.
	Current State = "current"
	// Linked: .claude/skills/<name>, or a directory on the way to it, is a symlink (rotor's own
	// repo links them to skills/), so it is left alone.
	Linked State = "linked"
	// Missing: Check found no installed copy.
	Missing State = "missing"
	// Outdated: Check found a copy that differs from the embedded one.
	Outdated State = "outdated"
)

// Change is one skill's State.
type Change struct {
	Name  string
	State State
}

// Install brings every skill under root (the main checkout) up to date with the embedded one: it
// writes a missing or outdated skill and leaves a current or linked one alone, writing nothing.
// It returns each skill's State in All's order; on an error it returns the skills handled so far.
func Install(root string) ([]Change, error) {
	var cs []Change
	for _, s := range All {
		st, err := inspect(root, s)
		if err != nil {
			return cs, err
		}
		switch st {
		case Missing:
			st = Written
		case Outdated:
			st = Updated
		}
		if st == Written || st == Updated {
			if err := writeSkill(root, s); err != nil {
				return cs, err
			}
		}
		cs = append(cs, Change{s.Name, st})
	}
	return cs, nil
}

// Check reports every skill's State under root without writing anything: Current, Linked, Missing
// or Outdated.
func Check(root string) ([]Change, error) {
	var cs []Change
	for _, s := range All {
		st, err := inspect(root, s)
		if err != nil {
			return cs, err
		}
		cs = append(cs, Change{s.Name, st})
	}
	return cs, nil
}

// inspect returns s's State under root: Linked, Missing, Current or Outdated.
func inspect(root string, s Skill) (State, error) {
	for _, rel := range []string{".claude", path.Join(".claude", "skills"), Dir(s.Name), Path(s.Name)} {
		fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
		if errors.Is(err, fs.ErrNotExist) {
			return Missing, nil
		}
		if err != nil {
			return "", err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return Linked, nil
		}
	}
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(Path(s.Name))))
	if err != nil {
		return "", err
	}
	if bytes.Equal(b, s.Body) {
		return Current, nil
	}
	return Outdated, nil
}

// writeSkill writes s's SKILL.md under root through a temporary file and a rename, so a session
// starting at the same time never reads half of it.
func writeSkill(root string, s Skill) error {
	dir := filepath.Join(root, filepath.FromSlash(Dir(s.Name)))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".SKILL.md.*")
	if err != nil {
		return err
	}
	_, err = f.Write(s.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(dir, "SKILL.md"))
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return fmt.Errorf("write %s: %w", Path(s.Name), err)
	}
	return nil
}

// Tracked reports whether git tracks skill name's installed copy: files are the paths git
// tracks, slash-separated and relative to the main checkout (`git ls-files`). A tracked symlink
// counts too; callers skip Linked skills.
func Tracked(files []string, name string) bool {
	dir := Dir(name)
	for _, f := range files {
		if f == dir || strings.HasPrefix(f, dir+"/") {
			return true
		}
	}
	return false
}

// UntrackCommand is the command that stops git tracking the skills names: a project from before
// the skills were generated committed them. rotor never runs it: the human does, and commits it
// with the .gitignore lines rotor init adds.
func UntrackCommand(names []string) string {
	dirs := make([]string, len(names))
	for i, n := range names {
		dirs[i] = Dir(n)
	}
	return "git rm -r --cached " + strings.Join(dirs, " ")
}
