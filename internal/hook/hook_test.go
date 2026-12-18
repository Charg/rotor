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

// OutputTo returns a command's stdout, without its stderr, on success and on failure; a failure is
// the same *Error as Run's; OutputTo copies both streams as they come.
func TestOutput(t *testing.T) {
	var tee strings.Builder
	out, err := hook.OutputTo(t.Context(), t.TempDir(), map[string]string{"HOOK_X": "x1"},
		"echo chatter >&2; echo $HOOK_X; echo '{\"passing\":1,\"total\":2}'", 0, &tee)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "x1\n{\"passing\":1,\"total\":2}\n" {
		t.Errorf("stdout = %q", out)
	}
	if !strings.Contains(tee.String(), "chatter") || !strings.Contains(tee.String(), "x1") {
		t.Errorf("tee = %q", tee.String())
	}

	out, err = hook.OutputTo(t.Context(), t.TempDir(), nil, "echo partial; echo boom >&2; exit 2", 0, nil)
	var he *hook.Error
	if !errors.As(err, &he) || !strings.Contains(he.Err.Error(), "exit status 2") || !strings.Contains(he.Tail, "boom") {
		t.Fatalf("err = %v, want a *hook.Error with the tail", err)
	}
	if string(out) != "partial\n" {
		t.Errorf("stdout of a failure = %q", out)
	}

	_, err = hook.OutputTo(t.Context(), t.TempDir(), nil, "sleep 5", 100*time.Millisecond, nil)
	if err == nil || !strings.Contains(err.Error(), "timed out after 100ms") {
		t.Errorf("err = %v, want a timeout", err)
	}
}

// OutputTo keeps only the last MaxOutput bytes of a long output, its last line whole.
func TestOutputTail(t *testing.T) {
	out, err := hook.OutputTo(t.Context(), t.TempDir(), nil, "head -c 200000 /dev/zero | tr '\\0' x; echo; echo 42", 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != hook.MaxOutput || !strings.HasSuffix(string(out), "x\n42\n") {
		t.Errorf("kept %d bytes ending %q, want %d ending in 42", len(out), out[max(0, len(out)-10):], hook.MaxOutput)
	}
}
