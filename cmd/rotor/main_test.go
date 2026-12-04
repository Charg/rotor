package main

import (
	"os"
	"testing"
)

// TestMain clears the worker and grader environment, so the tests see a human caller unless
// they set it, even when a rotor worker or grader runs them.
func TestMain(m *testing.M) {
	for _, k := range []string{envJob, envFeature, "ROTOR_TICKET", envGrading} {
		_ = os.Unsetenv(k)
	}
	os.Exit(m.Run())
}
