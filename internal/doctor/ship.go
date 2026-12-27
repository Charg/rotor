package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/Charg/rotor/internal/config"
)

// shipDirs checks, for a repo with [ship] on, its ship worktree (config.ShipWorktree: absent, or
// a worktree git lists) and that its artifacts directory (config.ShipArtifacts) can be written.
// It writes nothing.
func (d *Doctor) shipDirs(ctx context.Context, cfg config.Config) []Result {
	if !cfg.Ship.Enabled() {
		return nil
	}
	return []Result{d.shipWorktree(ctx, cfg), shipArtifacts(cfg)}
}

func (d *Doctor) shipWorktree(ctx context.Context, cfg config.Config) Result {
	r := Result{Name: "ship worktree"}
	path := cfg.ShipWorktree()
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		r.Level, r.Detail = Pass, path+" (made at the first build)"
		return r
	}
	wts, err := d.Git.Worktrees(ctx, cfg.Root)
	if err != nil {
		r.Level, r.Detail, r.Fix = Fail, err.Error(), "check that git works in "+cfg.Root
		return r
	}
	listed := false
	for _, wt := range wts {
		listed = listed || config.SamePath(wt, path)
	}
	if !listed {
		r.Level, r.Detail = Fail, path+" exists but is not a worktree of "+cfg.Root
		r.Fix = "remove " + path + " (rotor makes the ship worktree again at the next build)"
		return r
	}
	head, err := d.Git.Run(ctx, path, "rev-parse", "--short=12", "HEAD")
	if err != nil {
		r.Level, r.Detail = Fail, fmt.Sprintf("%s: %v", path, err)
		r.Fix = "run git worktree remove --force " + path + " in " + cfg.Root + " (rotor makes it again at the next build)"
		return r
	}
	r.Level, r.Detail = Pass, path+" at "+head
	return r
}

// shipArtifacts checks that the artifacts directory, or the nearest directory above it that
// exists, is writable.
// wOK is access(2)'s W_OK.
const wOK = 2

func shipArtifacts(cfg config.Config) Result {
	r := Result{Name: "ship artifacts"}
	dir := cfg.ShipArtifacts()
	p := dir
	for {
		if _, err := os.Stat(p); err == nil {
			break
		}
		parent := filepath.Dir(p)
		if parent == p {
			break
		}
		p = parent
	}
	if err := syscall.Access(p, wOK); err != nil {
		r.Level, r.Detail = Fail, fmt.Sprintf("%s: %v", p, err)
		r.Fix = "make " + p + " writable for rotor"
		return r
	}
	r.Level, r.Detail = Pass, dir
	return r
}
