package main

import (
	"os"
	"testing"
)

// TestMain clears the worker environment, so the tests see a human caller unless they set it,
// even when a rotor worker runs them.
func TestMain(m *testing.M) {
	for _, k := range []string{envTicket, envFeature} {
		_ = os.Unsetenv(k)
	}
	os.Exit(m.Run())
}
