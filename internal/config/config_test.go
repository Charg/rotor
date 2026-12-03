package config_test

import (
	"path/filepath"
	"strings"
	"testing"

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
	if cfg.Project != "my-project" || cfg.MaxWorkers != 3 || cfg.MaxAttempts != 3 ||
		cfg.MergePolicy != config.MergePR || cfg.Worker.Kind != "claude" || cfg.Grader.Kind != "codex" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if cfg.Path != "" {
		t.Fatalf("Path = %q, want empty for defaults", cfg.Path)
	}
	if got := cfg.WorktreeDir(); got != filepath.Join(filepath.Dir(root), "my-project-wt") {
		t.Fatalf("WorktreeDir = %s", got)
	}
	if got := cfg.MgmtAgent(); got != "my-project-mgmt" {
		t.Fatalf("MgmtAgent = %s", got)
	}
}

func TestLoadOverlaysFile(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, config.FileName, `
project = "home"
max_workers = 5
merge_policy = "local"
verify = ["just lint", "just test"]

[worker]
kind = "claude"
args = ["--model", "sonnet"]
`)
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Project != "home" || cfg.MaxWorkers != 5 || cfg.MaxAttempts != 3 || cfg.MergePolicy != "local" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if strings.Join(cfg.Worker.Args, " ") != "--model sonnet" || cfg.Grader.Kind != "codex" {
		t.Fatalf("unexpected agents: %+v %+v", cfg.Worker, cfg.Grader)
	}
	if cfg.Path != filepath.Join(root, config.FileName) {
		t.Fatalf("Path = %q", cfg.Path)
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
		"project too long for agent names": {
			body: "project = \"abcdefghijklmnopqrstuvwxyz\"\n",
			want: "project",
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
