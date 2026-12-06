package hook_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/hook"
)

func TestRunInOrderWithEnv(t *testing.T) {
	dir := t.TempDir()
	err := hook.Run(t.Context(), dir, map[string]string{"HOOK_X": "x1"},
		[]string{"echo one >> log", `echo "two $HOOK_X" >> log`}, 0)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "one\ntwo x1\n" {
		t.Errorf("log = %q", b)
	}
}

func TestRunStopsAtFirstFailure(t *testing.T) {
	dir := t.TempDir()
	var lines []string
	for i := range 30 {
		lines = append(lines, "echo line"+string(rune('a'+i%26)))
	}
	script := strings.Join(lines, "; ") + "; echo last >&2; exit 3"
	err := hook.Run(t.Context(), dir, nil, []string{"true", script, "touch after"}, 0)
	var he *hook.Error
	if !errors.As(err, &he) {
		t.Fatalf("err = %v, want a *hook.Error", err)
	}
	if he.Command != script || !strings.Contains(he.Err.Error(), "exit status 3") {
		t.Errorf("err = %+v", he)
	}
	if n := len(strings.Split(he.Tail, "\n")); n != hook.TailLines || !strings.HasSuffix(he.Tail, "last") {
		t.Errorf("tail has %d lines, want %d ending in last:\n%s", n, hook.TailLines, he.Tail)
	}
	if !strings.Contains(err.Error(), `"`+script[:10]) {
		t.Errorf("message %q doesn't name the command", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "after")); !errors.Is(err, os.ErrNotExist) {
		t.Error("a command after the failure ran")
	}
}

func TestRunTimeout(t *testing.T) {
	err := hook.Run(t.Context(), t.TempDir(), nil, []string{"sleep 5"}, 100*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "timed out after 100ms") {
		t.Errorf("err = %v, want a timeout", err)
	}
}

func TestRunNothing(t *testing.T) {
	if err := hook.Run(t.Context(), t.TempDir(), nil, nil, 0); err != nil {
		t.Error(err)
	}
}
