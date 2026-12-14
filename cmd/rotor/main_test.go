package main

import (
	"os"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/role"
)

// TestMain clears the worker, grader and role environment, so the tests see a human caller unless
// they set it, even when a rotor worker, grader or mgmt runs them.
//
// It also points $XDG_DATA_HOME at a directory of its own, so no test reaches the user's data
// directory; testutil.GitRepo gives each test a fresh one.
func TestMain(m *testing.M) {
	for _, k := range []string{envJob, "ROTOR_TICKET", envGrading, role.Env, home.ProjectEnv} {
		_ = os.Unsetenv(k)
	}
	dir, err := os.MkdirTemp("", "rotor-data-")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("XDG_DATA_HOME", dir)
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// dataDir is the data directory (config.Config.Data) of the project whose main checkout is repo.
func dataDir(t *testing.T, repo string) string {
	t.Helper()
	cfg, err := config.Load(repo)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Data
}
