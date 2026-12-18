package config_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/testutil"
)

func TestLoadDirector(t *testing.T) {
	root := t.TempDir()
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Director.Quiet != config.DefaultDirectorQuiet || cfg.Director.Gap != config.DefaultDirectorGap {
		t.Errorf("default director = %+v", cfg.Director)
	}
	testutil.WriteFile(t, root, config.FileName, "[director]\nquiet = \"30s\"\ngap = \"10m\"\n")
	if cfg, err = config.Load(root); err != nil {
		t.Fatal(err)
	}
	if cfg.Director.Quiet != 30*time.Second || cfg.Director.Gap != 10*time.Minute {
		t.Errorf("director = %+v, want quiet 30s, gap 10m", cfg.Director)
	}
	if !strings.Contains(strings.Join(config.ProjectKeys, " "), "director") {
		t.Errorf("ProjectKeys %v lack director", config.ProjectKeys)
	}
	testutil.WriteFile(t, root, config.FileName, "[director]\nquiet = \"0s\"\n")
	if _, err := config.Load(root); err == nil || !strings.Contains(err.Error(), "director.quiet") {
		t.Errorf("quiet 0: err = %v, want director.quiet refused", err)
	}
}
