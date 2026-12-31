package doctor_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/skills"
)

func TestCheckSkills(t *testing.T) {
	none := func(context.Context, string) ([]string, error) { return nil, nil }
	type want struct {
		level       doctor.Level
		detail, fix string
	}
	for name, c := range map[string]struct {
		prep  func(t *testing.T, root string)
		files doctor.FileLister
		want  [3]want
	}{
		"current": {
			prep: func(t *testing.T, root string) {
				testutil.WriteFile(t, root, skills.Path(skills.MgmtName), string(skills.Mgmt))
				testutil.WriteFile(t, root, skills.Path(skills.PlannerName), string(skills.Planner))
				testutil.WriteFile(t, root, skills.Path(skills.DirectorName), string(skills.Director))
			},
			files: none,
			want:  [3]want{{doctor.Pass, "current", ""}, {doctor.Pass, "current", ""}, {doctor.Pass, "current", ""}},
		},
		"missing and outdated": {
			prep: func(t *testing.T, root string) {
				testutil.WriteFile(t, root, skills.Path(skills.PlannerName), "rotor feature ls")
			},
			files: none,
			want: [3]want{
				{doctor.Warn, "missing", "rotor init"},
				{doctor.Warn, "differs from this rotor's version", "rotor init"},
				{doctor.Warn, "missing", "rotor init"},
			},
		},
		"linked": {
			prep: func(t *testing.T, root string) {
				testutil.WriteFile(t, root, "skills/rotor-mgmt/SKILL.md", "source")
				testutil.WriteFile(t, root, skills.Path(skills.PlannerName), string(skills.Planner))
				testutil.WriteFile(t, root, skills.Path(skills.DirectorName), string(skills.Director))
				if err := os.Symlink("../../skills/rotor-mgmt", filepath.Join(root, skills.Dir(skills.MgmtName))); err != nil {
					t.Fatal(err)
				}
			},
			// A tracked symlink is rotor's own repo: fine.
			files: func(context.Context, string) ([]string, error) { return []string{".claude/skills/rotor-mgmt"}, nil },
			want:  [3]want{{doctor.Pass, "symlink", ""}, {doctor.Pass, "current", ""}, {doctor.Pass, "current", ""}},
		},
		"tracked": {
			prep: func(t *testing.T, root string) {
				testutil.WriteFile(t, root, skills.Path(skills.MgmtName), string(skills.Mgmt))
				testutil.WriteFile(t, root, skills.Path(skills.PlannerName), "old")
				testutil.WriteFile(t, root, skills.Path(skills.DirectorName), string(skills.Director))
			},
			files: func(context.Context, string) ([]string, error) {
				return []string{".claude/skills/rotor-mgmt/SKILL.md", ".claude/skills/rotor-planner/SKILL.md"}, nil
			},
			want: [3]want{
				{doctor.Warn, "git tracks it", "git rm -r --cached .claude/skills/rotor-mgmt"},
				{doctor.Warn, "differs from this rotor's version; git tracks it", "session start); untrack it with `git rm -r --cached .claude/skills/rotor-planner`"},
				{doctor.Pass, "current", ""},
			},
		},
		"listing fails": {
			prep: func(t *testing.T, root string) {
				testutil.WriteFile(t, root, skills.Path(skills.MgmtName), string(skills.Mgmt))
				testutil.WriteFile(t, root, skills.Path(skills.PlannerName), string(skills.Planner))
				testutil.WriteFile(t, root, skills.Path(skills.DirectorName), string(skills.Director))
			},
			files: func(context.Context, string) ([]string, error) { return nil, errors.New("not a repo") },
			want:  [3]want{{doctor.Warn, "not a repo", ""}, {doctor.Warn, "not a repo", ""}, {doctor.Warn, "not a repo", ""}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			c.prep(t, root)
			before := tree(t, root)
			rs := doctor.CheckSkills(t.Context(), root, c.files)
			if len(rs) != len(skills.All) {
				t.Fatalf("CheckSkills = %+v, want one result per skill", rs)
			}
			for i, r := range rs {
				w := c.want[i]
				if r.Name != "skill "+skills.All[i].Name || r.Level != w.level || !strings.Contains(r.Detail, w.detail) || !strings.Contains(r.Fix, w.fix) {
					t.Errorf("result %d = %+v, want %s with %q, fix %q", i, r, w.level, w.detail, w.fix)
				}
			}
			if after := tree(t, root); after != before {
				t.Errorf("doctor changed the checkout:\n%s\nwas\n%s", after, before)
			}
		})
	}
}

// Tracked-ness against a real repository.
func TestCheckSkillsGit(t *testing.T) {
	repo := testutil.GitRepo(t)
	testutil.WriteFile(t, repo, skills.Path(skills.MgmtName), string(skills.Mgmt))
	testutil.WriteFile(t, repo, skills.Path(skills.PlannerName), string(skills.Planner))
	testutil.Git(t, repo, "add", skills.Dir(skills.MgmtName))
	rs := doctor.CheckSkills(t.Context(), repo, doctor.GitFiles(gitx.Git{}))
	if rs[0].Level != doctor.Warn || !strings.Contains(rs[0].Fix, "git rm -r --cached .claude/skills/rotor-mgmt") {
		t.Errorf("tracked mgmt skill = %+v", rs[0])
	}
	if rs[1].Level != doctor.Pass {
		t.Errorf("untracked planner skill = %+v", rs[1])
	}
}

// tree lists every path under root with its content or link target.
func tree(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		b.WriteString(p)
		switch {
		case d.Type()&os.ModeSymlink != 0:
			l, _ := os.Readlink(p)
			b.WriteString(" -> " + l)
		case !d.IsDir():
			c, _ := os.ReadFile(p)
			b.WriteString(": " + string(c))
		}
		b.WriteString("\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}
