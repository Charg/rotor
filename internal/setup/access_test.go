package setup_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/setup"
	"github.com/Charg/rotor/internal/testutil"
)

// additionalDirectories lists the settings' permissions.additionalDirectories.
func additionalDirectories(m map[string]any) []string {
	perms, _ := m["permissions"].(map[string]any)
	list, _ := perms["additionalDirectories"].([]any)
	var out []string
	for _, d := range list {
		s, _ := d.(string)
		out = append(out, s)
	}
	return out
}

// init lists the project's data directory in the settings' additionalDirectories, keeping what
// the file holds, whatever it starts as.
func TestInitAddsDataDirAccess(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content *string
		check   func(t *testing.T, m map[string]any, data string)
	}{
		{"absent", nil, nil},
		{"empty", new(""), nil},
		{"populated", new(`{
  "model": "opus",
  "permissions": {"allow": ["Bash(ls)"], "additionalDirectories": ["/srv/shared"]},
  "hooks": {"Stop": [{"hooks": [{"type": "command", "command": "notify"}]}]}
}`), func(t *testing.T, m map[string]any, data string) {
			if m["model"] != "opus" {
				t.Errorf("model lost: %v", m)
			}
			perms := m["permissions"].(map[string]any)
			if allow, _ := perms["allow"].([]any); len(allow) != 1 || allow[0] != "Bash(ls)" {
				t.Errorf("allow lost: %v", perms)
			}
			if got := additionalDirectories(m); !slices.Equal(got, []string{"/srv/shared", data}) {
				t.Errorf("additionalDirectories = %q, want the existing one and the data directory", got)
			}
			if stop, _ := m["hooks"].(map[string]any)["Stop"].([]any); len(stop) != 1 {
				t.Errorf("Stop hook lost: %v", m["hooks"])
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.app.SetUnavailable(true)
			if tc.content != nil {
				testutil.WriteFile(t, e.root, setup.SettingsPath, *tc.content)
			}
			e.init(t)
			m := readSettings(t, e.root)
			if got := additionalDirectories(m); !slices.Contains(got, e.data) {
				t.Errorf("additionalDirectories = %q, want %s", got, e.data)
			}
			if got := sessionStartCommands(t, m); !slices.Contains(got, board+" role session") {
				t.Errorf("SessionStart hook lost: %q", got)
			}
			if tc.check != nil {
				tc.check(t, m, e.data)
			}
			if !strings.Contains(e.out.String(), "added "+e.data+" to permissions.additionalDirectories") {
				t.Errorf("output doesn't say it added the directory:\n%s", e.out.String())
			}
		})
	}
}

// A file already listing the data directory (and holding the hook) is left as it is.
func TestInitKeepsListedDataDir(t *testing.T) {
	e := newEnv(t)
	e.app.SetUnavailable(true)
	content := `{"permissions": {"additionalDirectories": ["` + e.data + `"]},
 "hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "` + board + ` role session"}]}]}}
`
	testutil.WriteFile(t, e.root, setup.SettingsPath, content)
	e.init(t)
	b, err := os.ReadFile(filepath.Join(e.root, setup.SettingsPath))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != content {
		t.Errorf("settings rewritten:\n%s", b)
	}
	if !strings.Contains(e.out.String(), "access to "+e.data+" present") {
		t.Errorf("output doesn't say access is present:\n%s", e.out.String())
	}
}

// envOf returns the env each terminal.run gave a rotor terminal, by role.
func (e *env) envOf() map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, c := range e.core.CallsTo("terminal.run") {
		p := c.(hc.RunParams)
		if r := p.Labels[hc.LabelRole]; r != "" {
			out[r] = p.Env
		}
	}
	return out
}

// mgmt and the planner get $ROTOR_JOBS; the board doesn't. $ROTOR_PROJECT, when set, goes to
// every one of them.
func TestInitSetsJobsEnv(t *testing.T) {
	e := newEnv(t)
	e.init(t)
	envs := e.envOf()
	jobs := filepath.Join(e.data, home.Jobs)
	for _, r := range []string{hc.RoleMgmt, hc.RolePlanner} {
		if got := envs[r][home.JobsEnv]; got != jobs {
			t.Errorf("%s: %s = %q, want %s", r, home.JobsEnv, got, jobs)
		}
		if _, ok := envs[r][home.ProjectEnv]; ok {
			t.Errorf("%s: %s set though rotor's isn't", r, home.ProjectEnv)
		}
	}
	if _, ok := envs[hc.RoleBoard][home.JobsEnv]; ok {
		t.Errorf("board got %s: %v", home.JobsEnv, envs[hc.RoleBoard])
	}

	t.Setenv(home.ProjectEnv, "home-2")
	e = newEnv(t)
	e.init(t)
	envs = e.envOf()
	for _, r := range []string{hc.RoleMgmt, hc.RolePlanner, hc.RoleBoard} {
		if got := envs[r][home.ProjectEnv]; got != "home-2" {
			t.Errorf("%s: %s = %q, want home-2", r, home.ProjectEnv, got)
		}
	}
	if got, want := envs[hc.RoleMgmt][home.JobsEnv], filepath.Join(os.Getenv("XDG_DATA_HOME"), "rotor", "projects", "home-2", home.Jobs); got != want {
		t.Errorf("mgmt %s = %q, want %s", home.JobsEnv, got, want)
	}
}
