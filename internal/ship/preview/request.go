package preview

import (
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// ErrDelivering: a delivery try of the job's preview is under way, so it can't be queued again.
var ErrDelivering = errors.New("a delivery of its preview is under way")

// Requestable returns the config of job serial's repo when a person may ask for its preview: the
// job is merging and its repo has [preview] on; otherwise an error saying which. cfg is any of
// the project's configs.
func Requestable(cfg config.Config, serial int) (config.Config, error) {
	f, err := job.Find(cfg.Data, serial)
	if err != nil {
		return config.Config{}, err
	}
	rc, err := cfg.ForRepo(f.Repo)
	if err != nil {
		return config.Config{}, err
	}
	rc.Data = cfg.Data
	if !rc.Preview.Enabled() {
		return config.Config{}, fmt.Errorf("repo %s: previews are off: add a [preview] section with build commands to %s",
			rc.Repo, filepath.Join(rc.Root, config.FileName))
	}
	if f.Status != ticket.Merging {
		return config.Config{}, fmt.Errorf("job %s is %s: a preview is built only while the job is %s", f.ID(), f.Status, ticket.Merging)
	}
	return rc, nil
}

// RequestBuild queues a rebuild of job serial's preview at its branch head for the reconciler's
// next pass, even of a head built or failed before (rotor preview, the board's rebuild key).
func RequestBuild(cfg config.Config, serial int, now time.Time) error {
	rc, err := Requestable(cfg, serial)
	if err != nil {
		return err
	}
	id := ticket.JobID(serial)
	if _, err := Update(rc.Data, id, func(r *Record) error {
		r.Repo = rc.Repo
		r.Request = &Request{At: now.UTC()}
		return nil
	}); err != nil {
		return err
	}
	return Log(rc.Data, id, "rebuild requested")
}

// Redeliver queues the delivery of job serial's current preview build for the reconciler's next
// pass, replacing a pending delivery and its retries (rotor preview deliver, the board's
// redeliver key), and returns the build's sha. A job with no build, or whose repo's [preview] has
// no deliver commands, is an error; a delivery try under way is ErrDelivering.
func Redeliver(cfg config.Config, serial int) (string, error) {
	rc, err := Requestable(cfg, serial)
	if err != nil {
		return "", err
	}
	if len(rc.Preview.Deliver) == 0 {
		return "", fmt.Errorf("repo %s: [preview] has no deliver commands", rc.Repo)
	}
	id := ticket.JobID(serial)
	var sha string
	if _, err := Update(rc.Data, id, func(r *Record) error {
		if r.Built == "" {
			return fmt.Errorf("job %s has no preview build to deliver", id)
		}
		if r.Delivering() {
			return fmt.Errorf("job %s: %w", id, ErrDelivering)
		}
		sha = r.Built
		r.Delivery = &Delivery{SHA: sha}
		return nil
	}); err != nil {
		return "", err
	}
	return sha, Log(rc.Data, id, "redelivery of "+Short(sha)+" requested")
}
