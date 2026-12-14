package doctor

import (
	"context"
	"fmt"
	"strings"

	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/touches"
)

// FileLister lists the files git tracks in the repository at dir, as slash-separated paths
// relative to it.
type FileLister func(ctx context.Context, dir string) ([]string, error)

// GitFiles is the FileLister that asks git (`git ls-files`).
func GitFiles(git gitx.Git) FileLister {
	return func(ctx context.Context, dir string) ([]string, error) {
		out, err := git.Run(ctx, dir, "ls-files", "-z")
		if err != nil {
			return nil, err
		}
		var files []string
		for f := range strings.SplitSeq(out, "\x00") {
			if f != "" {
				files = append(files, f)
			}
		}
		return files, nil
	}
}

// CheckSharedTouches is the shared_touches check `rotor doctor` reports for a repo: none
// configured passes; a shared glob that matches no file git tracks in root (touches.Match) warns,
// since a typo there silently does nothing; otherwise it passes listing the globs.
func CheckSharedTouches(ctx context.Context, root string, shared []string, files FileLister) Result {
	const name = "shared touches"
	if len(shared) == 0 {
		return Result{Name: name, Level: Pass, Detail: "none configured"}
	}
	tracked, err := files(ctx, root)
	if err != nil {
		return Result{Name: name, Level: Warn, Detail: "can't list tracked files: " + err.Error(),
			Fix: "run rotor doctor in a git checkout"}
	}
	var unmatched []string
	for _, g := range shared {
		hit := false
		for _, f := range tracked {
			if touches.Match(g, f) {
				hit = true
				break
			}
		}
		if !hit {
			unmatched = append(unmatched, fmt.Sprintf("%q", g))
		}
	}
	if len(unmatched) > 0 {
		return Result{Name: name, Level: Warn,
			Detail: "match no tracked file: " + strings.Join(unmatched, ", "),
			Fix:    "fix or remove them in shared_touches in rotor.toml"}
	}
	return Result{Name: name, Level: Pass, Detail: strings.Join(shared, ", ")}
}
