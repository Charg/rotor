package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/testutil"
)

// runStdin runs the CLI with stdin.
func runStdin(t *testing.T, stdin string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errb bytes.Buffer
	cmd := newRootCmd(&out, &errb)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(args)
	err = cmd.ExecuteContext(t.Context())
	return out.String(), errb.String(), err
}

func hookInput(id, cwd string) string {
	return `{"session_id":"` + id + `","transcript_path":"/x/` + id + `.jsonl","cwd":"` + cwd +
		`","hook_event_name":"SessionStart","source":"startup"}`
}

func TestRoleSessionRecords(t *testing.T) {
	repo, wt := project(t)
	t.Setenv(role.Env, "mgmt")
	// The hook's cwd may be a linked worktree: the record goes in the main checkout.
	out, errOut, err := runStdin(t, hookInput("s1", wt), "role", "session")
	if err != nil || out != "" || errOut != "" {
		t.Fatalf("role session = %q, %q, %v; want silent success", out, errOut, err)
	}
	path := role.Path(repo, "mgmt")
	if r, err := role.Load(repo, "mgmt"); err != nil || r.Session != "s1" {
		t.Fatalf("record = %+v, %v; want s1", r, err)
	}
	old := time.Unix(1, 0)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runStdin(t, hookInput("s1", repo), "role", "session"); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); !st.ModTime().Equal(old) {
		t.Errorf("same session rewrote the record")
	}
	if _, _, err := runStdin(t, hookInput("s2", repo), "role", "session"); err != nil {
		t.Fatal(err)
	}
	if r, _ := role.Load(repo, "mgmt"); r.Session != "s2" {
		t.Errorf("record = %+v, want s2", r)
	}
}

func TestRoleSessionIgnored(t *testing.T) {
	for name, c := range map[string]struct{ env, stdin string }{
		"unset":     {"", hookInput("s1", "")},
		"worker":    {"worker", hookInput("s1", "")},
		"malformed": {"planner", "{not json"},
		"no id":     {"planner", `{"cwd":""}`},
	} {
		t.Run(name, func(t *testing.T) {
			repo := testutil.GitRepo(t)
			t.Setenv(role.Env, c.env)
			out, _, err := runStdin(t, strings.ReplaceAll(c.stdin, `"cwd":""`, `"cwd":"`+repo+`"`), "-C", repo, "role", "session")
			if err != nil || out != "" {
				t.Errorf("role session = %q, %v; want exit 0 and no stdout", out, err)
			}
			if _, err := os.Stat(filepath.Join(repo, role.Dir)); !os.IsNotExist(err) {
				t.Errorf("wrote %s: %v", role.Dir, err)
			}
		})
	}
}
