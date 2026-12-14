package main

import (
	"bytes"
	"encoding/json"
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
	if err != nil || errOut != "" {
		t.Fatalf("role session = %q, %q, %v; want success", out, errOut, err)
	}
	checkRoleContext(t, out, "mgmt", "rotor-mgmt")
	path := role.Path(dataDir(t, repo), "mgmt")
	if r, err := role.Load(dataDir(t, repo), "mgmt"); err != nil || r.Session != "s1" {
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
	if r, _ := role.Load(dataDir(t, repo), "mgmt"); r.Session != "s2" {
		t.Errorf("record = %+v, want s2", r)
	}
}

// checkRoleContext parses out as Claude Code's SessionStart hook output and checks its
// additionalContext gives the session role's skill.
func checkRoleContext(t *testing.T, out, r, skill string) {
	t.Helper()
	var o struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &o); err != nil {
		t.Fatalf("%s: stdout %q is not hook JSON: %v", r, out, err)
	}
	if got := o.HookSpecificOutput.HookEventName; got != "SessionStart" {
		t.Errorf("%s: hookEventName = %q, want SessionStart", r, got)
	}
	if got := o.HookSpecificOutput.AdditionalContext; !strings.Contains(got, skill) {
		t.Errorf("%s: additionalContext = %q, want it to name %s", r, got, skill)
	}
}

func TestRoleSessionPlannerContext(t *testing.T) {
	repo, _ := project(t)
	t.Setenv(role.Env, "planner")
	out, errOut, err := runStdin(t, hookInput("p1", repo), "role", "session")
	if err != nil || errOut != "" {
		t.Fatalf("role session = %q, %q, %v; want success", out, errOut, err)
	}
	checkRoleContext(t, out, "planner", "rotor-planner")
	for _, w := range []string{"ticket", "issue", "bug", "$ROTOR_JOBS", "not in GitHub issues"} {
		if !strings.Contains(out, w) {
			t.Errorf("planner context lacks %q: %s", w, out)
		}
	}
	if r, err := role.Load(dataDir(t, repo), "planner"); err != nil || r.Session != "p1" {
		t.Errorf("record = %+v, %v; want p1", r, err)
	}
}

func TestRoleSessionIgnored(t *testing.T) {
	for name, c := range map[string]struct {
		env, stdin string
		context    bool // the planner's context still goes out, and an error to stderr
	}{
		"unset":     {"", hookInput("s1", ""), false},
		"worker":    {"worker", hookInput("s1", ""), false},
		"malformed": {"planner", "{not json", true},
		"no id":     {"planner", `{"cwd":""}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			repo := testutil.GitRepo(t)
			t.Setenv(role.Env, c.env)
			out, errOut, err := runStdin(t, strings.ReplaceAll(c.stdin, `"cwd":""`, `"cwd":"`+repo+`"`), "-C", repo, "role", "session")
			if err != nil {
				t.Errorf("role session: %v; want exit 0", err)
			}
			if c.context {
				checkRoleContext(t, out, "planner", "rotor-planner")
				if errOut == "" {
					t.Errorf("no error on stderr")
				}
			} else if out != "" {
				t.Errorf("role session printed %q; want no stdout", out)
			}
			if _, err := os.Stat(filepath.Join(repo, role.Dir)); !os.IsNotExist(err) {
				t.Errorf("wrote %s: %v", role.Dir, err)
			}
		})
	}
}

func TestRoleSessionShaper(t *testing.T) {
	repo, _ := project(t)
	t.Setenv(role.Env, "shaper")
	t.Setenv(role.ShapingEnv, "00063")
	out, errOut, err := runStdin(t, hookInput("sh1", repo), "role", "session")
	if err != nil || errOut != "" {
		t.Fatalf("role session = %q, %q, %v; want success", out, errOut, err)
	}
	checkRoleContext(t, out, "shaper", "rotor-planner")
	for _, w := range []string{"draft job 00063", "rotor job show 00063"} {
		if !strings.Contains(out, w) {
			t.Errorf("shaper context lacks %q: %s", w, out)
		}
	}
	data := dataDir(t, repo)
	if r, err := role.LoadShaper(data, "00063"); err != nil || r.Session != "sh1" {
		t.Errorf("shaper record = %+v, %v; want sh1", r, err)
	}
	if _, err := os.Stat(role.ShaperPath(data, "00063")); err != nil {
		t.Errorf("no %s: %v", role.ShaperPath(data, "00063"), err)
	}
	if _, err := os.Stat(filepath.Join(data, role.Dir)); !os.IsNotExist(err) {
		t.Errorf("the shaper touched the roles' records (%s): %v", role.Dir, err)
	}
}

func TestRoleSessionShaperNoJob(t *testing.T) {
	repo, _ := project(t)
	t.Setenv(role.Env, "shaper")
	t.Setenv(role.ShapingEnv, "")
	out, errOut, err := runStdin(t, hookInput("sh1", repo), "role", "session")
	if err != nil {
		t.Errorf("role session: %v; want exit 0", err)
	}
	if out != "" || errOut == "" {
		t.Errorf("role session = %q, %q; want no stdout and an error on stderr", out, errOut)
	}
	if _, err := os.Stat(filepath.Join(dataDir(t, repo), role.ShaperDir)); !os.IsNotExist(err) {
		t.Errorf("wrote %s: %v", role.ShaperDir, err)
	}
}
