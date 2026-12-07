package main

import (
	"os"
	"testing"

	"github.com/Charg/rotor/internal/role"
)

// TestMain clears the worker, grader and role environment, so the tests see a human caller unless
// they set it, even when a rotor worker, grader or mgmt runs them.
func TestMain(m *testing.M) {
	for _, k := range []string{envJob, "ROTOR_TICKET", envGrading, role.Env} {
		_ = os.Unsetenv(k)
	}
	os.Exit(m.Run())
}
