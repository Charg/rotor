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
	if cfg.Project != "my-project" || cfg.MaxWorkers != 3 || cfg.MaxAttempts != 3 || cfg.MaxPRRounds != 3 || cfg.StallAfter != 6*time.Hour ||
		cfg.MergePolicy != config.MergePR || !slices.Equal(cfg.Worker.Command, []string{"claude"}) || !slices.Equal(cfg.Grader.Command, []string{"codex"}) ||
		!slices.Equal(cfg.Mgmt.Command, []string{"claude"}) || !slices.Equal(cfg.Planner.Command, []string{"claude"}) {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if cfg.Path != "" {
		t.Fatalf("Path = %q, want empty for defaults", cfg.Path)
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
stall_after = "90m"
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
	if cfg.StallAfter != 90*time.Minute {
		t.Fatalf("stall_after = %s", cfg.StallAfter)
	}
	if strings.Join(cfg.Worker.Command, " ") != "claude --model sonnet" || !slices.Equal(cfg.Grader.Command, []string{"codex"}) {
		t.Fatalf("unexpected agents: %+v %+v", cfg.Worker, cfg.Grader)
	}
	if cfg.Path != filepath.Join(root, config.FileName) {
		t.Fatalf("Path = %q", cfg.Path)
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
		"zero workers": {
			body: "max_workers = 0\n",
			want: "max_workers 0",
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
