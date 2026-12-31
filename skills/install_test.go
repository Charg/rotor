package skills_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Charg/rotor/skills"
)

func put(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInstall(t *testing.T) {
	mgmt, planner, director := skills.Path(skills.MgmtName), skills.Path(skills.PlannerName), skills.Path(skills.DirectorName)
	for name, c := range map[string]struct {
		prep    func(t *testing.T, root string)
		install []skills.State
		check   []skills.State
		// keep: files Install must leave as they were.
		keep map[string]string
	}{
		"missing": {
			prep:    func(*testing.T, string) {},
			install: []skills.State{skills.Written, skills.Written, skills.Written},
			check:   []skills.State{skills.Missing, skills.Missing, skills.Missing},
		},
		"current": {
			prep: func(t *testing.T, root string) {
				put(t, root, mgmt, string(skills.Mgmt))
				put(t, root, planner, string(skills.Planner))
				put(t, root, director, string(skills.Director))
			},
			install: []skills.State{skills.Current, skills.Current, skills.Current},
			check:   []skills.State{skills.Current, skills.Current, skills.Current},
		},
		"outdated": {
			prep: func(t *testing.T, root string) {
				put(t, root, mgmt, "rotor feature ls")
				put(t, root, planner, string(skills.Planner))
				put(t, root, director, string(skills.Director))
			},
			install: []skills.State{skills.Updated, skills.Current, skills.Current},
			check:   []skills.State{skills.Outdated, skills.Current, skills.Current},
		},
		"linked skill": {
			prep: func(t *testing.T, root string) {
				put(t, root, "skills/rotor-mgmt/SKILL.md", "source")
				put(t, root, ".claude/skills/keep", "")
				if err := os.Symlink("../../skills/rotor-mgmt", filepath.Join(root, ".claude/skills/rotor-mgmt")); err != nil {
					t.Fatal(err)
				}
			},
			install: []skills.State{skills.Linked, skills.Written, skills.Written},
			check:   []skills.State{skills.Linked, skills.Missing, skills.Missing},
			keep:    map[string]string{"skills/rotor-mgmt/SKILL.md": "source"},
		},
		"linked skills directory": {
			prep: func(t *testing.T, root string) {
				put(t, root, "elsewhere/rotor-mgmt/SKILL.md", "old")
				if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("../elsewhere", filepath.Join(root, ".claude/skills")); err != nil {
					t.Fatal(err)
				}
			},
			install: []skills.State{skills.Linked, skills.Linked, skills.Linked},
			check:   []skills.State{skills.Linked, skills.Linked, skills.Linked},
			keep:    map[string]string{"elsewhere/rotor-mgmt/SKILL.md": "old"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			c.prep(t, root)
			got, err := skills.Check(root)
			if err != nil || !slices.Equal(states(got), c.check) {
				t.Fatalf("Check = %v, %v; want %v", got, err, c.check)
			}
			got, err = skills.Install(root)
			if err != nil || !slices.Equal(states(got), c.install) {
				t.Fatalf("Install = %v, %v; want %v", got, err, c.install)
			}
			for i, s := range skills.All {
				if c.install[i] == skills.Linked {
					continue
				}
				b, err := os.ReadFile(filepath.Join(root, skills.Path(s.Name)))
				if err != nil || string(b) != string(s.Body) {
					t.Errorf("%s = %q, %v; want the embedded skill", s.Name, b, err)
				}
			}
			for rel, want := range c.keep {
				if b, _ := os.ReadFile(filepath.Join(root, rel)); string(b) != want {
					t.Errorf("%s = %q, want %q", rel, b, want)
				}
			}
			// A second run writes nothing.
			old := time.Unix(1, 0)
			for _, s := range skills.All {
				_ = os.Chtimes(filepath.Join(root, skills.Path(s.Name)), old, old)
			}
			got, err = skills.Install(root)
			if err != nil {
				t.Fatal(err)
			}
			for i, ch := range got {
				if ch.State != skills.Current && ch.State != skills.Linked {
					t.Errorf("second Install: %s %s", ch.Name, ch.State)
				}
				if c.install[i] == skills.Linked {
					continue
				}
				if st, _ := os.Stat(filepath.Join(root, skills.Path(ch.Name))); !st.ModTime().Equal(old) {
					t.Errorf("second Install rewrote %s", ch.Name)
				}
			}
			ents, _ := os.ReadDir(filepath.Join(root, skills.Dir(skills.PlannerName)))
			for _, e := range ents {
				if e.Name() != "SKILL.md" {
					t.Errorf("left %s behind", e.Name())
				}
			}
		})
	}
}

func TestInstallFails(t *testing.T) {
	root := t.TempDir()
	put(t, root, ".claude/skills", "a file, not a directory")
	if _, err := skills.Install(root); err == nil {
		t.Fatal("Install over a file succeeded")
	}
}

func TestTracked(t *testing.T) {
	files := []string{".claude/skills/rotor-mgmt/SKILL.md", ".claude/skills/rotor-plannerx/SKILL.md", "README.md"}
	if !skills.Tracked(files, skills.MgmtName) {
		t.Error("mgmt not tracked")
	}
	if skills.Tracked(files, skills.PlannerName) {
		t.Error("planner tracked")
	}
	if !skills.Tracked([]string{".claude/skills/rotor-planner"}, skills.PlannerName) {
		t.Error("a tracked symlink isn't tracked")
	}
	want := "git rm -r --cached .claude/skills/rotor-mgmt .claude/skills/rotor-planner"
	if got := skills.UntrackCommand([]string{skills.MgmtName, skills.PlannerName}); got != want {
		t.Errorf("UntrackCommand = %q, want %q", got, want)
	}
}

func states(cs []skills.Change) []skills.State {
	var out []skills.State
	for _, c := range cs {
		out = append(out, c.State)
	}
	return out
}
