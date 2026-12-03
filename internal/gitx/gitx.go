// Package gitx wraps the git operations rotor needs.
package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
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

// BranchExists reports whether the local branch exists in the repository containing dir.
func (g Git) BranchExists(ctx context.Context, dir, branch string) (bool, error) {
	cmd := exec.CommandContext(ctx, g.bin(), "-C", dir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	err := cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("git show-ref %s: %w", branch, err)
	}
	return true, nil
}

// AddWorktree checks out branch in a new worktree at path. If the branch doesn't exist it is created
// at base; created reports whether it was.
func (g Git) AddWorktree(ctx context.Context, dir, path, branch, base string) (created bool, err error) {
	exists, err := g.BranchExists(ctx, dir, branch)
	if err != nil {
		return false, err
	}
	if exists {
		_, err = g.Run(ctx, dir, "worktree", "add", "--quiet", path, branch)
		return false, err
	}
	_, err = g.Run(ctx, dir, "worktree", "add", "--quiet", "-b", branch, path, base)
	return err == nil, err
}

// Worktrees returns the absolute paths of the repository's worktrees, the main checkout first.
func (g Git) Worktrees(ctx context.Context, dir string) ([]string, error) {
	out, err := g.Run(ctx, dir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var paths []string
	for line := range strings.SplitSeq(out, "\n") {
		if p, ok := strings.CutPrefix(line, "worktree "); ok {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// RemoveWorktree removes the worktree at path, discarding any uncommitted changes in it, and prunes
// git's record of it. A path that is not a worktree is not an error.
func (g Git) RemoveWorktree(ctx context.Context, dir, path string) error {
	paths, err := g.Worktrees(ctx, dir)
	if err != nil {
		return err
	}
	path = filepath.Clean(path)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	if slices.Contains(paths, path) {
		if _, err := g.Run(ctx, dir, "worktree", "remove", "--force", "--force", path); err != nil {
			return err
		}
	}
	_, err = g.Run(ctx, dir, "worktree", "prune")
	return err
}

// DeleteBranch force-deletes a local branch. A missing branch is not an error.
func (g Git) DeleteBranch(ctx context.Context, dir, branch string) error {
	exists, err := g.BranchExists(ctx, dir, branch)
	if err != nil || !exists {
		return err
	}
	_, err = g.Run(ctx, dir, "branch", "--quiet", "-D", branch)
	return err
}

// Remote returns the remote rotor pushes to: origin if there is one, else the first remote, else
// "" when the repository has none.
func (g Git) Remote(ctx context.Context, dir string) (string, error) {
	out, err := g.Run(ctx, dir, "remote")
	if err != nil {
		return "", err
	}
	remotes := strings.Fields(out)
	switch {
	case len(remotes) == 0:
		return "", nil
	case slices.Contains(remotes, "origin"):
		return "origin", nil
	}
	return remotes[0], nil
}

// ErrDetached is returned by CurrentBranch when HEAD is not on a branch.
var ErrDetached = errors.New("HEAD is detached")

// CurrentBranch returns the branch checked out in dir.
func (g Git) CurrentBranch(ctx context.Context, dir string) (string, error) {
	ref, err := g.Run(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return "", ErrDetached
	}
	return ref, nil
}

// DefaultBranch returns the repository's default branch: the branch remote/HEAD points at, else
// the branch checked out in dir. remote may be "".
func (g Git) DefaultBranch(ctx context.Context, dir, remote string) (string, error) {
	if remote != "" {
		if ref, err := g.Run(ctx, dir, "symbolic-ref", "--quiet", "--short", "refs/remotes/"+remote+"/HEAD"); err == nil {
			return strings.TrimPrefix(ref, remote+"/"), nil
		}
	}
	return g.CurrentBranch(ctx, dir)
}

// Changes lists dir's uncommitted changes to tracked files, in `git status --porcelain` form.
// Untracked files are left out: a merge that would overwrite one refuses by itself.
func (g Git) Changes(ctx context.Context, dir string) ([]string, error) {
	out, err := g.Run(ctx, dir, "status", "--porcelain", "--untracked-files=no")
	if err != nil || out == "" {
		return nil, err
	}
	return strings.Split(out, "\n"), nil
}

// IsAncestor reports whether commit a is an ancestor of (or the same as) commit b.
func (g Git) IsAncestor(ctx context.Context, dir, a, b string) (bool, error) {
	cmd := exec.CommandContext(ctx, g.bin(), "-C", dir, "merge-base", "--is-ancestor", a, b)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("git merge-base --is-ancestor %s %s: %s", a, b, strings.TrimSpace(stderr.String()+" "+err.Error()))
	}
	return true, nil
}

// Dirty reports whether the worktree at dir has uncommitted changes: tracked changes or untracked
// files, ignored ones aside.
func (g Git) Dirty(ctx context.Context, dir string) (bool, error) {
	out, err := g.Run(ctx, dir, "status", "--porcelain")
	return out != "", err
}

// Unmerged counts the commits on local branch beyond its base: commits neither the main checkout's
// HEAD nor, when there is a remote, its default branch has.
func (g Git) Unmerged(ctx context.Context, dir, branch string) (int, error) {
	args := []string{"rev-list", "--count", "refs/heads/" + branch, "--not", "HEAD"}
	remote, err := g.Remote(ctx, dir)
	if err != nil {
		return 0, err
	}
	if remote != "" {
		if def, err := g.DefaultBranch(ctx, dir, remote); err == nil {
			ref := "refs/remotes/" + remote + "/" + def
			if _, err := g.Run(ctx, dir, "rev-parse", "--verify", "--quiet", ref); err == nil {
				args = append(args, ref)
			}
		}
	}
	out, err := g.Run(ctx, dir, args...)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(out)
}

// Fetch updates remote's branch into refs/remotes/<remote>/<branch>, leaving the main checkout as it
// is.
func (g Git) Fetch(ctx context.Context, dir, remote, branch string) error {
	_, err := g.Run(ctx, dir, "fetch", "--quiet", remote, "+refs/heads/"+branch+":refs/remotes/"+remote+"/"+branch)
	return err
}

// Conflicts lists the files that conflict when commits a and b are merged, without touching the
// work tree or index (`git merge-tree --write-tree`). None means they merge cleanly.
func (g Git) Conflicts(ctx context.Context, dir, a, b string) ([]string, error) {
	args := []string{"merge-tree", "--write-tree", "--name-only", "--no-messages", a, b}
	cmd := exec.CommandContext(ctx, g.bin(), append([]string{"-C", dir}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 1 {
		if err != nil {
			return nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(stderr.String()+" "+err.Error()))
		}
		return nil, nil
	}
	// Exit 1: the first line is the tree, then one conflicted path per line. git also exits 1 for
	// a ref it can't resolve, with nothing on stdout.
	if strings.TrimSpace(stdout.String()) == "" {
		return nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(stderr.String()+" "+err.Error()))
	}
	var files []string
	for _, l := range strings.Split(strings.TrimSpace(stdout.String()), "\n")[1:] {
		if l = strings.TrimSpace(l); l != "" && !slices.Contains(files, l) {
			files = append(files, l)
		}
	}
	return files, nil
}
