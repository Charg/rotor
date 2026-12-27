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

func TestPreviewDefaultOff(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, config.FileName, "verify = [\"just test\"]\n")
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Preview.Enabled() || cfg.Preview.Build != nil || cfg.Preview.Teardown != nil {
		t.Fatalf("preview = %+v, want off", cfg.Preview)
	}
	if cfg.Preview.Timeout != 30*time.Minute {
		t.Fatalf("preview timeout = %s, want the default", cfg.Preview.Timeout)
	}
	testutil.WriteFile(t, root, config.FileName, "[preview]\n")
	if cfg, err = config.Load(root); err != nil || cfg.Preview.Enabled() {
		t.Fatalf("empty [preview]: %+v, %v", cfg.Preview, err)
	}
}

func TestPreviewLoads(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, config.FileName, `
[preview]
build    = ["just apk-preview"]
deliver  = ["tailscale file cp $ROTOR_ARTIFACTS/*.apk my-phone:"]
teardown = ["adb uninstall com.example.app.j$ROTOR_JOB || true"]
when     = ["app/**"]
timeout  = "1h"
`)
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	p := cfg.Preview
	if !p.Enabled() || !slices.Equal(p.Build, []string{"just apk-preview"}) || len(p.Deliver) != 1 || len(p.Teardown) != 1 ||
		!slices.Equal(p.When, []string{"app/**"}) || p.Timeout != time.Hour {
		t.Fatalf("preview = %+v", p)
	}
	if cfg.Ship.Enabled() {
		t.Errorf("[preview] turned ship on: %+v", cfg.Ship)
	}
	if got, want := cfg.PreviewArtifacts(), filepath.Join(cfg.Data, "state", "artifacts", cfg.Repo, "preview"); got != want {
		t.Errorf("PreviewArtifacts = %s, want %s", got, want)
	}
}

func TestPreviewErrors(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"deliver without build":  {"[preview]\ndeliver = [\"cp\"]\n", "preview.deliver: needs preview.build"},
		"teardown without build": {"[preview]\nteardown = [\"adb uninstall x\"]\n", "preview.teardown: needs preview.build"},
		"timeout 0":              {"[preview]\nbuild = [\"make\"]\ntimeout = \"0s\"\n", "preview.timeout 0s: must be positive"},
		"empty command":          {"[preview]\nbuild = [\"make\"]\nteardown = [\"\"]\n", "preview.teardown: an empty command"},
		"bad when glob":          {"[preview]\nbuild = [\"make\"]\nwhen = [\"app/[x\"]\n", `preview.when "app/[x"`},
		"keep does not apply":    {"[preview]\nbuild = [\"make\"]\nkeep = 2\n", "unknown keys: preview.keep"},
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

// Each repo of a project has its own [preview] and its own preview artifacts.
func TestPreviewPerRepo(t *testing.T) {
	_, api, web := twoRepos(t)
	testutil.WriteFile(t, web, config.FileName, "[preview]\nbuild = [\"npm run build\"]\n")
	p, err := config.LoadProject(api)
	if err != nil {
		t.Fatal(err)
	}
	a, err := p.Primary().Config.ForRepo("api")
	if err != nil {
		t.Fatal(err)
	}
	w, err := a.ForRepo("web")
	if err != nil {
		t.Fatal(err)
	}
	if a.Preview.Enabled() || !w.Preview.Enabled() {
		t.Fatalf("api preview = %+v, web preview = %+v", a.Preview, w.Preview)
	}
	if a.PreviewArtifacts() == w.PreviewArtifacts() || !strings.HasSuffix(w.PreviewArtifacts(), filepath.Join("artifacts", "web", "preview")) {
		t.Errorf("preview artifacts api %s, web %s", a.PreviewArtifacts(), w.PreviewArtifacts())
	}
}
