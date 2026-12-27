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
	out, err := g.raw(ctx, dir, args...)
	return strings.TrimSpace(string(out)), err
}

// ErrBare is returned by MainRoot for a bare repository, which has no main checkout.
var ErrBare = errors.New("bare repository has no main checkout")

// MainRoot returns the absolute path of the main checkout of the repository containing dir. From a
// linked worktree it returns the primary worktree, which is where ticket files and state/ live.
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

// AddDetached checks out commit sha in a new detached worktree at path (git worktree add
// --detach).
func (g Git) AddDetached(ctx context.Context, dir, path, sha string) error {
	_, err := g.Run(ctx, dir, "worktree", "add", "--quiet", "--detach", path, sha)
	return err
}

// CheckoutDetached moves the worktree at path to commit sha, detached, discarding changes to
// tracked files. Untracked and ignored files (build caches) stay.
func (g Git) CheckoutDetached(ctx context.Context, path, sha string) error {
	_, err := g.Run(ctx, path, "checkout", "--quiet", "--force", "--detach", sha)
	return err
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
	return g.PruneWorktrees(ctx, dir)
}

// PruneWorktrees clears git's records of worktrees whose directory is gone (git worktree prune).
func (g Git) PruneWorktrees(ctx context.Context, dir string) error {
	_, err := g.Run(ctx, dir, "worktree", "prune")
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

// RenameBranch renames local branch from to to (git branch -m), refusing when to exists.
func (g Git) RenameBranch(ctx context.Context, dir, from, to string) error {
	_, err := g.Run(ctx, dir, "branch", "--quiet", "-m", from, to)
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
	_, files, err := g.mergeTree(ctx, dir, a, b)
	return files, err
}

// ConflictError is a merge that conflicts: merging Branch into Onto stops on Files.
type ConflictError struct {
	Onto, Branch string
	Files        []string
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("merging %s into %s conflicts on %s", e.Branch, e.Onto, strings.Join(e.Files, ", "))
}

// MergeTree writes the tree of merging branch into onto and returns it, without touching the work
// tree or index of dir (`git merge-tree --write-tree`, git 2.38 or newer). A conflict returns a
// *ConflictError naming the conflicting files, and no tree.
func (g Git) MergeTree(ctx context.Context, dir, onto, branch string) (string, error) {
	tree, files, err := g.mergeTree(ctx, dir, onto, branch)
	if err != nil {
		return "", err
	}
	if len(files) > 0 {
		return "", &ConflictError{Onto: onto, Branch: branch, Files: files}
	}
	return tree, nil
}

// mergeTree runs `git merge-tree --write-tree` of a and b: the tree it wrote, and the conflicting
// files (none when the merge is clean).
func (g Git) mergeTree(ctx context.Context, dir, a, b string) (tree string, files []string, err error) {
	args := []string{"merge-tree", "--write-tree", "--name-only", "--no-messages", a, b}
	cmd := exec.CommandContext(ctx, g.bin(), append([]string{"-C", dir}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 1 {
		if err != nil {
			return "", nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(stderr.String()+" "+err.Error()))
		}
		return strings.TrimSpace(lines[0]), nil, nil
	}
	// Exit 1: the first line is the tree, then one conflicted path per line. git also exits 1 for
	// a ref it can't resolve, with nothing on stdout.
	if strings.TrimSpace(stdout.String()) == "" {
		return "", nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(stderr.String()+" "+err.Error()))
	}
	for _, l := range lines[1:] {
		if l = strings.TrimSpace(l); l != "" && !slices.Contains(files, l) {
			files = append(files, l)
		}
	}
	return strings.TrimSpace(lines[0]), files, nil
}

// CommitTree creates a commit of tree with parents (in order) and message msg, and returns it. It
// moves no ref and touches no work tree or index (`git commit-tree`).
func (g Git) CommitTree(ctx context.Context, dir, tree string, parents []string, msg string) (string, error) {
	args := []string{"-C", dir, "commit-tree", tree}
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	cmd := exec.CommandContext(ctx, g.bin(), append(args, "-F", "-")...)
	cmd.Stdin = strings.NewReader(msg)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git commit-tree %s: %s", tree, strings.TrimSpace(stderr.String()+" "+err.Error()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

// PushRejectedError is a push the remote refused because its branch has commits the pushed one
// lacks (non-fast-forward, or "fetch first"): the remote moved.
type PushRejectedError struct {
	Remote, Branch string
	// Reason is git's word for it ("non-fast-forward", "fetch first").
	Reason string
}

func (e *PushRejectedError) Error() string {
	return fmt.Sprintf("push to %s/%s rejected (%s): the remote has commits the pushed one lacks", e.Remote, e.Branch, e.Reason)
}

// PushCommit pushes commit sha to branch on remote (`git push <remote> <sha>:refs/heads/<branch>`),
// never forced. A rejection because the remote moved returns a *PushRejectedError; any other
// failure (a hook, auth, a protected branch) an error with git's own words.
func (g Git) PushCommit(ctx context.Context, dir, remote, sha, branch string) error {
	ref := sha + ":refs/heads/" + branch
	cmd := exec.CommandContext(ctx, g.bin(), "-C", dir, "push", "--quiet", "--porcelain", remote, ref)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return nil
	}
	// --porcelain: a refused ref is "!\t<src>:<dst>\t[rejected] (<reason>)" on stdout; the
	// remote's own refusals are "[remote rejected]".
	for l := range strings.SplitSeq(stdout.String(), "\n") {
		f := strings.Split(l, "\t")
		if len(f) == 3 && f[0] == "!" && strings.HasPrefix(f[2], "[rejected]") {
			reason := strings.Trim(strings.TrimSpace(strings.TrimPrefix(f[2], "[rejected]")), "()")
			return &PushRejectedError{Remote: remote, Branch: branch, Reason: reason}
		}
	}
	return fmt.Errorf("git push %s %s: %s", remote, ref, pushProblem(stdout.String(), stderr.String(), err))
}

// pushProblem is the first telling line of a failed push: the remote's own message (a hook's
// output), else a refused ref's reason, else git's error.
func pushProblem(stdout, stderr string, err error) string {
	for l := range strings.SplitSeq(stderr, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "To ") && !strings.HasPrefix(l, "error: failed to push") {
			return l
		}
	}
	for l := range strings.SplitSeq(stdout, "\n") {
		if f := strings.Split(l, "\t"); len(f) == 3 && f[0] == "!" {
			return strings.TrimSpace(f[2])
		}
	}
	return err.Error()
}

// FastForwardResult is what FastForward did to a local branch.
type FastForwardResult struct {
	// Branch and Upstream name the local branch and the remote-tracking ref it was compared with
	// (<remote>/<branch>). Both are empty when there was nothing to compare.
	Branch, Upstream string
	// Old and New are the branch's commit before and the remote ref's commit.
	Old, New string
	// Updated reports whether the branch moved from Old to New.
	Updated bool
	// Behind counts the commits the local branch lacks.
	Behind int
	// Skipped says why a branch that is behind (or diverged) was left alone; empty otherwise.
	Skipped string
}

// String describes the result for the event log. It is empty when the branch was up to date.
func (r FastForwardResult) String() string {
	switch {
	case r.Updated:
		return fmt.Sprintf("%s fast-forwarded %s → %s (%s)", r.Branch, short(r.Old), short(r.New), commits(r.Behind))
	case r.Skipped != "":
		return fmt.Sprintf("%s not fast-forwarded, %d behind %s: %s", r.Branch, r.Behind, r.Upstream, r.Skipped)
	}
	return ""
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func commits(n int) string {
	return fmt.Sprintf("%d %s", n, plural(n, "commit"))
}

// FastForward moves local branch forward to refs/remotes/<remote>/<branch>, which the caller has
// fetched, when that is safe. dir is the main checkout. It never fetches, makes a merge commit,
// rebases or resets: a branch that has diverged, is checked out elsewhere or has uncommitted
// changes under it is skipped, with the reason in the result. A missing branch or remote ref is up
// to date.
func (g Git) FastForward(ctx context.Context, dir, remote, branch string) (FastForwardResult, error) {
	local, upstream := "refs/heads/"+branch, "refs/remotes/"+remote+"/"+branch
	old, okLocal := g.resolve(ctx, dir, local)
	tip, okRemote := g.resolve(ctx, dir, upstream)
	if !okLocal || !okRemote {
		return FastForwardResult{}, nil
	}
	r := FastForwardResult{Branch: branch, Upstream: remote + "/" + branch, Old: old, New: tip}
	if ok, err := g.IsAncestor(ctx, dir, tip, old); err != nil || ok {
		return FastForwardResult{}, err
	}
	behind, err := g.count(ctx, dir, old+".."+tip)
	if err != nil {
		return FastForwardResult{}, err
	}
	r.Behind = behind
	if ok, err := g.IsAncestor(ctx, dir, old, tip); err != nil {
		return FastForwardResult{}, err
	} else if !ok {
		ahead, err := g.count(ctx, dir, tip+".."+old)
		if err != nil {
			return FastForwardResult{}, err
		}
		r.Skipped = fmt.Sprintf("diverged: %d local %s not on %s", ahead, plural(ahead, "commit"), r.Upstream)
		return r, nil
	}
	at, err := g.checkedOut(ctx, dir, local)
	if err != nil {
		return FastForwardResult{}, err
	}
	switch {
	case at == "":
		if _, err := g.Run(ctx, dir, "update-ref", local, tip, old); err != nil {
			return FastForwardResult{}, err
		}
	case !samePath(at, dir):
		r.Skipped = "checked out in " + at
		return r, nil
	default:
		changes, err := g.Changes(ctx, dir)
		if err != nil {
			return FastForwardResult{}, err
		}
		if len(changes) > 0 {
			r.Skipped = "uncommitted changes in the main checkout"
			return r, nil
		}
		args := []string{"merge", "--ff-only", "--quiet", upstream}
		if _, err := g.Run(ctx, dir, args...); err != nil {
			// git refused, e.g. an untracked file would be overwritten: a skip, not a failure.
			msg, _ := strings.CutPrefix(err.Error(), "git "+strings.Join(args, " ")+": ")
			r.Skipped = FirstLine(msg)
			return r, nil
		}
	}
	r.Updated = true
	return r, nil
}

// Rev returns the commit ref points at.
func (g Git) Rev(ctx context.Context, dir, ref string) (string, error) {
	return g.Run(ctx, dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
}

// resolve returns the commit ref points at, and whether it exists.
func (g Git) resolve(ctx context.Context, dir, ref string) (string, bool) {
	sha, err := g.Run(ctx, dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	return sha, err == nil && sha != ""
}

func (g Git) count(ctx context.Context, dir, rng string) (int, error) {
	out, err := g.Run(ctx, dir, "rev-list", "--count", rng)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(out)
}

// checkedOut returns the path of the worktree that has ref checked out, or "" if none does.
func (g Git) checkedOut(ctx context.Context, dir, ref string) (string, error) {
	out, err := g.Run(ctx, dir, "worktree", "list", "--porcelain")
	if err != nil {
		return "", err
	}
	var path string
	for line := range strings.SplitSeq(out, "\n") {
		if p, ok := strings.CutPrefix(line, "worktree "); ok {
			path = p
		} else if line == "branch "+ref {
			return path, nil
		}
	}
	return "", nil
}

func samePath(a, b string) bool {
	clean := func(p string) string {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}
		return filepath.Clean(p)
	}
	return clean(a) == clean(b)
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// FirstLine returns the first non-empty line of s.
func FirstLine(s string) string {
	for line := range strings.SplitSeq(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// ChangedFiles lists the files branch adds or changes since it forked from base (`git diff
// base...branch`), in git's order. Deleted files and submodules are left out, and a renamed file is
// listed under its new name.
func (g Git) ChangedFiles(ctx context.Context, dir, base, branch string) ([]string, error) {
	return g.diffFiles(ctx, dir, base, branch, "--diff-filter=d")
}

// DiffFiles is ChangedFiles with deleted files too: every file branch adds, changes or deletes
// since it forked from base (`git diff base...branch`), in git's order. Submodules are left out,
// and a renamed file is listed under both names (its old one deleted, its new one added).
func (g Git) DiffFiles(ctx context.Context, dir, base, branch string) ([]string, error) {
	return g.diffFiles(ctx, dir, base, branch)
}

// diffFiles lists the files of `git diff base...branch`, with extra arguments (a --diff-filter).
func (g Git) diffFiles(ctx context.Context, dir, base, branch string, extra ...string) ([]string, error) {
	args := append([]string{"diff", "--raw", "-z", "--no-renames"}, extra...)
	out, err := g.raw(ctx, dir, append(args, base+"..."+branch, "--")...)
	if err != nil {
		return nil, err
	}
	return rawFiles(out), nil
}

// rawFiles reads the paths of `git diff --raw -z` output, submodules left out.
func rawFiles(out []byte) []string {
	// -z --raw prints ":<old mode> <new mode> <old sha> <new sha> <status>\0<path>\0" per file.
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	var files []string
	for i := 0; i+1 < len(fields); i += 2 {
		meta := strings.Fields(fields[i])
		if len(meta) < 2 || meta[0] == ":160000" || meta[1] == "160000" {
			continue
		}
		files = append(files, fields[i+1])
	}
	return files
}

// ChangedBetween lists the files that differ between commits a and b (`git diff a b`: added,
// changed or deleted, whatever their history), in git's order. Submodules are left out, and a
// renamed file is listed under both names.
func (g Git) ChangedBetween(ctx context.Context, dir, a, b string) ([]string, error) {
	out, err := g.raw(ctx, dir, "diff", "--raw", "-z", "--no-renames", a, b, "--")
	if err != nil {
		return nil, err
	}
	return rawFiles(out), nil
}

// ReadFile returns the content of path at rev, byte for byte.
func (g Git) ReadFile(ctx context.Context, dir, rev, path string) ([]byte, error) {
	return g.raw(ctx, dir, "cat-file", "blob", rev+":"+path)
}

// raw runs git with args in dir and returns its stdout untrimmed.
func (g Git) raw(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, g.bin(), append([]string{"-C", dir}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.Bytes(), nil
}
