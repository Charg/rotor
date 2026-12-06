// Package hook runs a project's worktree setup and teardown commands (config.Setup,
// config.Teardown): each through sh -c, in order, stopping at the first failure.
package hook

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

// Timeout bounds each command when Run is given none: installs and image pulls are slow.
const Timeout = 10 * time.Minute

// TailLines is how many of a failed command's last output lines its Error keeps.
const TailLines = 20

// Error is a command that failed: it exited non-zero, timed out or couldn't start.
type Error struct {
	Command string
	Err     error
	// Tail is the last TailLines lines of the command's combined output, trimmed.
	Tail string
}

func (e *Error) Error() string {
	s := fmt.Sprintf("%q: %v", e.Command, e.Err)
	if e.Tail != "" {
		s += "\n" + e.Tail
	}
	return s
}

func (e *Error) Unwrap() error { return e.Err }

// Run runs commands in order, each through sh -c in dir with env added to rotor's own
// environment, and returns the first failure as an *Error. Each command gets timeout (Timeout
// when zero). No commands is no error.
func Run(ctx context.Context, dir string, env map[string]string, commands []string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = Timeout
	}
	environ := os.Environ()
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		environ = append(environ, k+"="+env[k])
	}
	for _, c := range commands {
		if err := run(ctx, dir, environ, c, timeout); err != nil {
			return err
		}
	}
	return nil
}

func run(ctx context.Context, dir string, environ []string, command string, timeout time.Duration) error {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "sh", "-c", command)
	cmd.Dir, cmd.Env = dir, environ
	// A command that leaves a child holding its output open (a backgrounded server) must not hang
	// Run past the timeout.
	cmd.WaitDelay = 5 * time.Second
	var buf syncBuffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	if err == nil {
		return nil
	}
	if errors.Is(cctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		err = fmt.Errorf("timed out after %s", timeout)
	} else if ctx.Err() != nil {
		err = ctx.Err()
	}
	return &Error{Command: command, Err: err, Tail: lastLines(buf.String(), TailLines)}
}

// syncBuffer serialises the writes of a command's stdout and stderr.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// lastLines returns the last n lines of s, trimmed.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
