package config_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/testutil"
)

func TestLoadMissingUsesDefaults(t *testing.T) {
	root := filepath.Join(t.TempDir(), "My.Project")
	testutil.Mkdir(t, root)

	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Project != "my-project" || cfg.MaxWorkers != 3 || cfg.AdhocWeight != 1 || cfg.MaxAttempts != 3 || cfg.MaxPRRounds != 3 || cfg.StallAfter != 6*time.Hour ||
		cfg.MergePolicy != config.MergePR || !slices.Equal(cfg.Worker.Command, []string{"claude"}) || !slices.Equal(cfg.Grader.Command, []string{"claude"}) ||
		!slices.Equal(cfg.Mgmt.Command, []string{"claude"}) || !slices.Equal(cfg.Planner.Command, []string{"claude"}) {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if cfg.Path != "" {
		t.Fatalf("Path = %q, want empty for defaults", cfg.Path)
	}
	if cfg.LocalSquash || cfg.LocalPush {
		t.Fatalf("local_squash, local_push = %v, %v; want both off by default", cfg.LocalSquash, cfg.LocalPush)
	}
	if cfg.LocalAccept != config.AcceptHuman {
		t.Fatalf("local_accept = %q, want %q by default", cfg.LocalAccept, config.AcceptHuman)
	}
	if got := cfg.WorktreeDir(); got != filepath.Join(filepath.Dir(root), "my-project-wt") {
		t.Fatalf("WorktreeDir = %s", got)
	}
}

func TestLoadOverlaysFile(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, config.FileName, `
project = "home"
max_workers = 5
merge_policy = "local"
local_squash = true
local_push = true
local_accept = "auto"
stall_after = "90m"
usage_limit_backoff = "2h"
throttle_backoff = "1m"
verify = ["just lint", "just test"]

[worker]
command = ["claude", "--model", "sonnet"]
`)
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Project != "home" || cfg.MaxWorkers != 5 || cfg.MaxAttempts != 3 || cfg.MergePolicy != "local" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if !cfg.LocalSquash || !cfg.LocalPush || cfg.LocalAccept != config.AcceptAuto {
		t.Fatalf("local_squash, local_push, local_accept = %v, %v, %q", cfg.LocalSquash, cfg.LocalPush, cfg.LocalAccept)
	}
	if cfg.StallAfter != 90*time.Minute {
		t.Fatalf("stall_after = %s", cfg.StallAfter)
	}
	if cfg.UsageLimitBackoff != 2*time.Hour || cfg.ThrottleBackoff != time.Minute {
		t.Fatalf("usage_limit_backoff, throttle_backoff = %s, %s", cfg.UsageLimitBackoff, cfg.ThrottleBackoff)
	}
	if strings.Join(cfg.Worker.Command, " ") != "claude --model sonnet" || !slices.Equal(cfg.Grader.Command, []string{"claude"}) {
		t.Fatalf("unexpected agents: %+v %+v", cfg.Worker, cfg.Grader)
	}
	if cfg.Path != filepath.Join(root, config.FileName) {
		t.Fatalf("Path = %q", cfg.Path)
	}
}

func TestLoadSetupTeardown(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, config.FileName, `
setup = ["a", "b"]
teardown = ["c"]
`)
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.Setup, []string{"a", "b"}) || !slices.Equal(cfg.Teardown, []string{"c"}) {
		t.Fatalf("setup = %q, teardown = %q", cfg.Setup, cfg.Teardown)
	}

	testutil.WriteFile(t, root, config.FileName, `verify = ["just test"]`)
	if cfg, err = config.Load(root); err != nil {
		t.Fatal(err)
	}
	if cfg.Setup != nil || cfg.Teardown != nil {
		t.Fatalf("without them, setup = %q, teardown = %q; want nil", cfg.Setup, cfg.Teardown)
	}
}

func TestLoadSharedTouches(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, config.FileName, "shared_touches = [\"internal/config/config.go\", \"docs/*.md\"]\n")
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"internal/config/config.go", "docs/*.md"}; !slices.Equal(cfg.SharedTouches, want) {
		t.Fatalf("shared_touches = %q, want %q", cfg.SharedTouches, want)
	}
	testutil.WriteFile(t, root, config.FileName, "verify = [\"just test\"]\n")
	if cfg, err = config.Load(root); err != nil {
		t.Fatal(err)
	}
	if len(cfg.SharedTouches) != 0 {
		t.Fatalf("default shared_touches = %q, want none", cfg.SharedTouches)
	}
}

func TestLoadDiffHolds(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, config.FileName, "verify = [\"just test\"]\n")
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DiffHolds {
		t.Fatal("default diff_holds = true, want false")
	}
	testutil.WriteFile(t, root, config.FileName, "diff_holds = true\n")
	if cfg, err = config.Load(root); err != nil {
		t.Fatal(err)
	}
	if !cfg.DiffHolds {
		t.Fatal("diff_holds = false, want true")
	}
}

func TestLoadPlanner(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want []string
	}{
		"no [planner]: claude":                 {body: "project = \"home\"\n", want: []string{"claude"}},
		"no [planner]: follows mgmt's command": {body: "[mgmt]\ncommand = [\"claude\", \"--model\", \"opus\"]\n", want: []string{"claude", "--model", "opus"}},
		"[planner] overrides":                  {body: "[mgmt]\ncommand = [\"x\"]\n[planner]\ncommand = [\"claude\", \"--model\", \"fable\"]\n", want: []string{"claude", "--model", "fable"}},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			testutil.WriteFile(t, root, config.FileName, tc.body)
			cfg, err := config.Load(root)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(cfg.Planner.Command, tc.want) {
				t.Errorf("planner command = %q, want %q", cfg.Planner.Command, tc.want)
			}
		})
	}
}

func TestLoadErrors(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"syntax error has file:line": {
			body: "project = \"home\"\nmax_workers = = 3\n",
			want: "rotor.toml:2:",
		},
		"unknown key": {
			body: "project = \"home\"\nmax_wrokers = 3\n",
			want: "unknown keys: max_wrokers",
		},
		"bad merge policy": {
			body: "merge_policy = \"yolo\"\n",
			want: `merge_policy "yolo"`,
		},
		"bad local_accept": {
			body: "local_accept = \"yes\"\n",
			want: `local_accept "yes": must be human or auto`,
		},
		"local_accept auto without local_push": {
			body: "merge_policy = \"local\"\nlocal_accept = \"auto\"\n",
			want: "local_accept auto: needs local_push = true",
		},
		"reviewer named landing": {
			body: "[[reviewer]]\nname = \"landing\"\nchecks = [\"x\"]\n",
			want: `reviewer "landing": the name is reserved for the landing worktree`,
		},
		"local_accept auto under pr": {
			body: "merge_policy = \"pr\"\nlocal_push = true\nlocal_accept = \"auto\"\n",
			want: `local_accept auto: needs merge_policy = "local", not "pr"`,
		},
		"local_accept auto under auto": {
			body: "merge_policy = \"auto\"\nlocal_push = true\nlocal_accept = \"auto\"\n",
			want: `local_accept auto: needs merge_policy = "local", not "auto"`,
		},
		"project too long for terminal names": {
			body: "project = \"abcdefghijklmnopqrstuvwxyz\"\n",
			want: "project",
		},
		"old agent keys": {
			body: "[worker]\nkind = \"claude\"\nargs = [\"-v\"]\n[mgmt]\nagent = \"x\"\n",
			want: "unknown keys: worker.kind, worker.args, mgmt.agent (agents now take command",
		},
		"empty command": {
			body: "[grader]\ncommand = []\n[mgmt]\ncommand = [\"\"]\n",
			want: "grader.command: must name a program\nmgmt.command: must name a program",
		},
		"empty planner command": {
			body: "[planner]\ncommand = []\n",
			want: "planner.command: must name a program",
		},
		"zero PR rounds": {
			body: "max_pr_rounds = 0\n",
			want: "max_pr_rounds 0",
		},
		"bad stall_after": {
			body: "stall_after = \"0s\"\n",
			want: "stall_after 0s: must be positive",
		},
		"bad usage_limit_backoff": {
			body: "usage_limit_backoff = \"0s\"\n",
			want: "usage_limit_backoff 0s: must be positive",
		},
		"bad throttle_backoff": {
			body: "throttle_backoff = \"-1m\"\n",
			want: "throttle_backoff -1m0s: must be positive",
		},
		"resume without {session}": {
			body: "[mgmt]\nresume = [\"claude\", \"--continue\"]\n",
			want: "mgmt.resume: must contain {session}",
		},
		"resume without a program": {
			body: "[planner]\nresume = [\"\", \"{session}\"]\n",
			want: "planner.resume: must name a program",
		},
		"worker resume": {
			body: "[worker]\nresume = [\"claude\", \"--resume\", \"{session}\"]\n",
			want: "worker.resume: only mgmt and the planner",
		},
		"bad shared_touches glob": {
			body: "shared_touches = [\"docs/[x.md\"]\n",
			want: `shared_touches "docs/[x.md"`,
		},
		"zero workers": {
			body: "max_workers = 0\n",
			want: "max_workers 0",
		},
		"negative adhoc_weight": {
			body: "adhoc_weight = -1\n",
			want: "adhoc_weight -1",
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			testutil.WriteFile(t, root, config.FileName, tc.body)
			_, err := config.Load(root)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestLoadResume(t *testing.T) {
	def := config.DefaultResume
	codex := []string{"codex", "resume", "{session}"}
	for name, tc := range map[string]struct {
		body          string
		mgmt, planner []string
	}{
		"no file":                       {body: "", mgmt: def, planner: def},
		"default commands":              {body: "project = \"home\"\n", mgmt: def, planner: def},
		"mgmt's own command, no resume": {body: "[mgmt]\ncommand = [\"codex\"]\n"},
		"mgmt's own command and resume": {body: "[mgmt]\ncommand = [\"codex\"]\nresume = [\"codex\", \"resume\", \"{session}\"]\n", mgmt: codex, planner: codex},
		"planner's own command":         {body: "[planner]\ncommand = [\"claude\", \"--model\", \"opus\"]\n", mgmt: def},
		"planner's own command, resume": {body: "[planner]\ncommand = [\"codex\"]\nresume = [\"codex\", \"resume\", \"{session}\"]\n", mgmt: def, planner: codex},
		"planner's own resume":          {body: "[mgmt]\ncommand = [\"codex\"]\n[planner]\nresume = [\"codex\", \"resume\", \"{session}\"]\n", planner: codex},
		"empty resume starts fresh":     {body: "[mgmt]\nresume = []\n", mgmt: []string{}, planner: []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if tc.body != "" {
				testutil.WriteFile(t, root, config.FileName, tc.body)
			}
			cfg, err := config.Load(root)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(cfg.Mgmt.Resume, tc.mgmt) || !slices.Equal(cfg.Planner.Resume, tc.planner) {
				t.Errorf("resume: mgmt %q, planner %q; want %q, %q", cfg.Mgmt.Resume, cfg.Planner.Resume, tc.mgmt, tc.planner)
			}
			if len(cfg.Worker.Resume) > 0 || len(cfg.Grader.Resume) > 0 {
				t.Errorf("worker or grader has a resume: %q, %q", cfg.Worker.Resume, cfg.Grader.Resume)
			}
		})
	}
}

func TestLoadData(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	t.Setenv("ROTOR_PROJECT", "")
	root := t.TempDir()
	testutil.WriteFile(t, root, config.FileName, "project = \"web\"\n")
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(data, "rotor", "projects", "web"); cfg.Data != want {
		t.Errorf("Data = %s, want %s", cfg.Data, want)
	}

	t.Setenv("ROTOR_PROJECT", "web-two")
	if cfg, err = config.Load(root); err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(data, "rotor", "projects", "web-two"); cfg.Data != want || cfg.Project != "web" {
		t.Errorf("Data = %s, project %s; want %s, web", cfg.Data, cfg.Project, want)
	}
	if d := config.Default(root).Data; d != filepath.Join(data, "rotor", "projects", "web-two") {
		t.Errorf("Default's Data = %s", d)
	}

	t.Setenv("ROTOR_PROJECT", "../x")
	if _, err := config.Load(root); err == nil || !strings.Contains(err.Error(), "ROTOR_PROJECT") {
		t.Errorf("bad ROTOR_PROJECT: got %v", err)
	}
}
