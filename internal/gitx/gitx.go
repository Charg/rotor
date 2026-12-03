// Package gitx wraps the git operations rotor needs.
package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// Git runs git commands. The zero value runs the `git` on PATH.
type Git struct {
	// Bin overrides the git binary.
	Bin string
}

func (g Git) bin() string {
	if g.Bin != "" {
		return g.Bin
	}
	return "git"
}

// Run runs git with args in dir and returns trimmed stdout.
func (g Git) Run(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, g.bin(), append([]string{"-C", dir}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// ErrBare is returned by MainRoot for a bare repository, which has no main checkout.
var ErrBare = errors.New("bare repository has no main checkout")

// MainRoot returns the absolute path of the main checkout of the repository containing dir. From a
// linked worktree it returns the primary worktree, which is where ticket files and .rotor/ live.
func (g Git) MainRoot(ctx context.Context, dir string) (string, error) {
	common, err := g.Run(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("not inside a git repository: %w", err)
	}
	if filepath.Base(common) != ".git" {
		return "", ErrBare
	}
	return filepath.Dir(common), nil
}
