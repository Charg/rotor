package hook

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	environ := environ(env)
	for _, c := range commands {
		if err := run(ctx, dir, environ, c, timeout, nil, nil); err != nil {
			return err
		}
	}
	return nil
}

// OutputTo runs command through sh -c in dir with env added to rotor's own environment, as Run
// does (timeout, Timeout when zero, and the same *Error on failure, its Tail of the combined
// output), and returns the last MaxOutput bytes of its stdout, also when it failed. It copies the
// command's stdout and stderr to w as they come (nil: no copy), so a terminal running it shows
// its progress. A goal's measure runs through it (internal/director).
func OutputTo(ctx context.Context, dir string, env map[string]string, command string, timeout time.Duration, w io.Writer) ([]byte, error) {
	if timeout <= 0 {
		timeout = Timeout
	}
	stdout := tailBuffer{max: MaxOutput}
	err := run(ctx, dir, environ(env), command, timeout, &stdout, w)
	return []byte(stdout.String()), err
}

// environ is rotor's environment with env added, in key order.
func environ(env map[string]string) []string {
	out := os.Environ()
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}

// run runs command; its stdout also goes to stdout and both streams to tee when they are set.
func run(ctx context.Context, dir string, environ []string, command string, timeout time.Duration, stdout, tee io.Writer) error {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "sh", "-c", command)
	cmd.Dir, cmd.Env = dir, environ
	// A command that leaves a child holding its output open (a backgrounded server) must not hang
	// Run past the timeout.
	cmd.WaitDelay = 5 * time.Second
	buf := tailBuffer{max: MaxOutput}
	var out, errs io.Writer = &buf, &buf
	if tee != nil {
		tee = &syncWriter{w: tee}
		out, errs = io.MultiWriter(out, tee), io.MultiWriter(errs, tee)
	}
	if stdout != nil {
		out = io.MultiWriter(out, stdout)
	}
	cmd.Stdout, cmd.Stderr = out, errs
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

// MaxOutput is how much of a command's output, its last bytes, OutputTo returns and an Error's
// Tail is cut from: a verbose command's output is never held whole.
const MaxOutput = 64 << 10

// tailBuffer keeps the last max bytes written to it, serialising the writes of a command's
// stdout and stderr.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (s *tailBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(p) >= s.max {
		s.buf = append(s.buf[:0], p[len(p)-s.max:]...)
		return len(p), nil
	}
	if drop := len(s.buf) + len(p) - s.max; drop > 0 {
		s.buf = append(s.buf[:0], s.buf[drop:]...)
	}
	s.buf = append(s.buf, p...)
	return len(p), nil
}

func (s *tailBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.buf)
}

// syncWriter serialises writes to w from a command's two streams.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// lastLines returns the last n lines of s, trimmed.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
