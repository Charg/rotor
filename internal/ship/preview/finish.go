package preview

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/hook"
)

// Finish ends job t's preview when the job is reaped (done or failed): with a record whose build
// ever ran and [preview] teardown set, it runs teardown with Env, in t's worktree when it is
// still there, else in the repo's main checkout; then it deletes the job's artifacts and record,
// and logs what it did. A failed teardown doesn't stop the rest: it is returned as note
// ("preview teardown failed: ..."), never retried. No record is nothing to do. err is a failure
// to read or remove the record or the artifacts.
func Finish(ctx context.Context, rc config.Config, t Target) (note string, err error) {
	data := rc.Data
	if !Exists(data, t.ID) {
		return "", nil
	}
	rec, err := Load(data, t.ID)
	if err != nil {
		return "", err
	}
	ran := false
	if rec.Ran() && len(rc.Preview.Teardown) > 0 {
		dir := t.Worktree
		if st, err := os.Stat(dir); dir == "" || err != nil || !st.IsDir() {
			dir = rc.Root
		}
		ran = true
		if err := hook.Run(ctx, dir, Env(rc, t, rec.Built), rc.Preview.Teardown, rc.Preview.Timeout); err != nil {
			note = teardownNote(err)
		}
	}
	errs := []error{os.RemoveAll(ArtifactsDir(rc, t.ID)), os.RemoveAll(StagingDir(rc, t.ID))}
	if err := os.Remove(Path(data, t.ID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return note, err
	}
	detail := "removed its artifacts and record"
	switch {
	case note != "":
		detail = note + "; " + detail
	case ran:
		detail = "torn down; " + detail
	}
	return note, Log(data, t.ID, detail)
}

// teardownNote is a failed teardown as a one-line note: the command and its error.
func teardownNote(err error) string {
	if he, ok := errors.AsType[*hook.Error](err); ok {
		return fmt.Sprintf("preview teardown failed: %q: %v", he.Command, he.Err)
	}
	return "preview teardown failed: " + err.Error()
}
