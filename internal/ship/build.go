package ship

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/hook"
)

// Environment of build and deliver commands.
const (
	EnvRoot      = dispatch.EnvRoot
	EnvRepo      = "ROTOR_REPO"
	EnvProject   = "ROTOR_PROJECT"
	EnvSHA       = "ROTOR_SHIP_SHA"
	EnvPrev      = "ROTOR_SHIP_PREV"
	EnvArtifacts = "ROTOR_ARTIFACTS"
)

// ErrNotKept is returned for a delivery of a build rotor doesn't keep.
var ErrNotKept = errors.New("no kept build")

// Git is what a Shipper asks git (gitx.Git does it).
type Git interface {
	Worktrees(ctx context.Context, dir string) ([]string, error)
	AddDetached(ctx context.Context, dir, path, sha string) error
	CheckoutDetached(ctx context.Context, path, sha string) error
	PruneWorktrees(ctx context.Context, dir string) error
	IsAncestor(ctx context.Context, dir, a, b string) (bool, error)
}

// Runner runs one command through sh -c in dir with env added, bounded by timeout, copying its
// output to w; a failure is a *hook.Error (hook.OutputTo).
type Runner func(ctx context.Context, dir string, env map[string]string, command string, timeout time.Duration, w io.Writer) error

// HookRunner runs a command with hook.OutputTo.
func HookRunner(ctx context.Context, dir string, env map[string]string, command string, timeout time.Duration, w io.Writer) error {
	_, err := hook.OutputTo(ctx, dir, env, command, timeout, w)
	return err
}

// DefaultLaneWait is how long Build and Deliver wait for the lane.
const DefaultLaneWait = 30 * time.Second

// Shipper builds and delivers one repo.
type Shipper struct {
	// Config is the repo's config (config.Config.ForRepo).
	Config config.Config
	Git    Git
	// Run runs a command (default HookRunner).
	Run Runner
	// Now is the clock (default time.Now).
	Now func() time.Time
	// Out hears the commands' output and what the Shipper does (default nowhere).
	Out io.Writer
	// LaneWait is how long to wait for the lane (default DefaultLaneWait).
	LaneWait time.Duration
}

func (s Shipper) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s Shipper) out() io.Writer {
	if s.Out != nil {
		return s.Out
	}
	return io.Discard
}

func (s Shipper) run(ctx context.Context, dir string, env map[string]string, command string) error {
	run := s.Run
	if run == nil {
		run = HookRunner
	}
	return run(ctx, dir, env, command, s.Config.Ship.Timeout, s.out())
}

func (s Shipper) data() string { return s.Config.Data }
func (s Shipper) repo() string { return s.Config.Repo }

func (s Shipper) lane(ctx context.Context) (func(), error) {
	wait := s.LaneWait
	if wait <= 0 {
		wait = DefaultLaneWait
	}
	return acquireLane(ctx, s.data(), wait)
}

// ArtifactsDir is where the build of sha keeps its artifacts.
func ArtifactsDir(rc config.Config, sha string) string { return filepath.Join(rc.ShipArtifacts(), sha) }

// Env is the environment build and deliver commands of repo rc's build of sha get, prev the commit
// shipped before it.
func Env(rc config.Config, sha, prev string) map[string]string {
	return map[string]string{
		EnvRoot:      rc.Root,
		EnvRepo:      rc.Repo,
		EnvProject:   rc.DataName(),
		EnvSHA:       sha,
		EnvPrev:      prev,
		EnvArtifacts: ArtifactsDir(rc, sha),
	}
}

// Build builds sha in the ship worktree (see the package doc) and returns the attempt as it ended.
// A failed build is an attempt with Outcome Failed, not an error; err is ErrBusy while the lane is
// taken, or a failure to read or write the record.
func (s Shipper) Build(ctx context.Context, sha string) (Attempt, error) {
	if !s.Config.Ship.Enabled() {
		return Attempt{}, fmt.Errorf("repo %s: ship is off: no [ship] build in %s", s.repo(), config.FileName)
	}
	release, err := s.lane(ctx)
	if err != nil {
		return Attempt{}, err
	}
	defer release()
	var a Attempt
	_, err = Update(s.data(), s.repo(), func(r *Record) error {
		a = Attempt{SHA: sha, Prev: r.Shipped, Outcome: Building, Started: s.now(), Ran: true}
		if r.Building() && r.Attempt.SHA == sha {
			a.Started, a.Terminal = r.Attempt.Started, r.Attempt.Terminal
		}
		r.Attempt = &a
		if r.Request != nil && (r.Request.SHA == "" || r.Request.SHA == sha) {
			r.Request = nil
		}
		return nil
	})
	if err != nil {
		return a, err
	}
	fmt.Fprintf(s.out(), "building %s of %s in %s\n", short(sha), s.repo(), s.Config.ShipWorktree())
	tail := s.build(ctx, a)
	end := s.now()
	a.Ended = end
	if tail != "" {
		a.Outcome, a.Tail = Failed, tail
		fmt.Fprintf(s.out(), "build failed: %s\n", tail)
	} else {
		a.Outcome = Built
		fmt.Fprintf(s.out(), "built %s\n", short(sha))
	}
	// Shipped moves only forward: a requested build of an older commit is kept and delivered, but
	// the branch's head stays shipped.
	forward := a.Prev == "" || a.Prev == sha
	if !forward && a.Outcome == Built {
		ok, err := s.Git.IsAncestor(ctx, s.Config.Root, a.Prev, sha)
		if err != nil {
			fmt.Fprintf(s.out(), "can't tell whether %s follows %s, leaving it shipped: %v\n", short(sha), short(a.Prev), err)
		}
		forward = ok
	}
	var drop []string
	_, err = Update(s.data(), s.repo(), func(r *Record) error {
		r.Attempt = &a
		if a.Outcome != Built {
			return nil
		}
		if forward || r.Shipped == "" {
			r.Shipped, r.ShippedAt = sha, end
		}
		r.Builds = slices.DeleteFunc(r.Builds, func(b Kept) bool { return b.SHA == sha })
		r.Builds = append([]Kept{{SHA: sha, Prev: a.Prev, At: end}}, r.Builds...)
		if keep := max(s.Config.Ship.Keep, 1); len(r.Builds) > keep {
			for _, b := range r.Builds[keep:] {
				drop = append(drop, b.SHA)
			}
			r.Builds = r.Builds[:keep]
		}
		if len(s.Config.Ship.Deliver) > 0 {
			r.Delivery = &Delivery{SHA: sha}
		}
		return nil
	})
	if err != nil {
		return a, err
	}
	if a.Outcome != Built {
		return a, Log(s.data(), s.repo(), "build of "+short(sha)+" failed: "+firstLine(a.Tail))
	}
	return a, errors.Join(s.prune(drop, sha), Log(s.data(), s.repo(), "built "+short(sha)))
}

// build moves the worktree to a.SHA, runs build and checks the artifacts. It returns why the
// build failed, with its output's tail, or "" when it was built.
func (s Shipper) build(ctx context.Context, a Attempt) string {
	path, err := s.worktree(ctx, a.SHA)
	if err != nil {
		return "worktree: " + err.Error()
	}
	// The build fills a staging directory, moved over the commit's artifacts only once it passed,
	// so a failed rebuild of a kept commit leaves its good build as it was.
	dir, stage := ArtifactsDir(s.Config, a.SHA), StagingDir(s.Config, a.SHA)
	defer func() { _ = os.RemoveAll(stage) }()
	if err := os.RemoveAll(stage); err != nil {
		return "artifacts: " + err.Error()
	}
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return "artifacts: " + err.Error()
	}
	env := Env(s.Config, a.SHA, a.Prev)
	env[EnvArtifacts] = stage
	for _, c := range s.Config.Ship.Build {
		if err := s.run(ctx, path, env, c); err != nil {
			return failure(c, err)
		}
	}
	entries, err := os.ReadDir(stage)
	switch {
	case err != nil:
		return "artifacts: " + err.Error()
	case len(entries) == 0:
		return "the build left $" + EnvArtifacts + " empty: copy what it makes into it"
	}
	if err := os.RemoveAll(dir); err != nil {
		return "artifacts: " + err.Error()
	}
	if err := os.Rename(stage, dir); err != nil {
		return "artifacts: " + err.Error()
	}
	return ""
}

// StagingDir is where a build of sha writes its artifacts ($ROTOR_ARTIFACTS while it builds),
// renamed to ArtifactsDir once the build passed.
func StagingDir(rc config.Config, sha string) string {
	return filepath.Join(rc.ShipArtifacts(), ".building-"+sha)
}

// worktree makes the repo's ship worktree at sha, or moves it there, and returns its path.
func (s Shipper) worktree(ctx context.Context, sha string) (string, error) {
	root, path := s.Config.Root, s.Config.ShipWorktree()
	paths, err := s.Git.Worktrees(ctx, root)
	if err != nil {
		return "", err
	}
	if dispatch.HasWorktree(paths, path) {
		return path, s.Git.CheckoutDetached(ctx, path, sha)
	}
	if _, err := os.Stat(path); err == nil {
		return "", fmt.Errorf("%s exists but is not a worktree of %s: remove it", path, root)
	}
	// A worktree whose directory went leaves git's record behind, which would refuse the path.
	if err := s.Git.PruneWorktrees(ctx, root); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	return path, s.Git.AddDetached(ctx, root, path, sha)
}

// prune removes the artifacts of the builds no longer kept (drop), and any directory beside them
// no kept build owns (one a killed build left). It runs holding the lane, just after a build of
// built: no other build is writing beside them.
func (s Shipper) prune(drop []string, built string) error {
	var errs []error
	for _, sha := range drop {
		errs = append(errs, os.RemoveAll(ArtifactsDir(s.Config, sha)))
	}
	rec, err := Load(s.data(), s.repo())
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	entries, err := os.ReadDir(s.Config.ShipArtifacts())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errors.Join(append(errs, err)...)
	}
	for _, e := range entries {
		if _, ok := rec.Build(e.Name()); !ok && e.Name() != built {
			errs = append(errs, os.RemoveAll(filepath.Join(s.Config.ShipArtifacts(), e.Name())))
		}
	}
	return errors.Join(errs...)
}

// failure words command c's failure: its error and its output's tail.
func failure(c string, err error) string {
	if he, ok := errors.AsType[*hook.Error](err); ok {
		s := fmt.Sprintf("%q: %v", c, he.Err)
		if he.Tail != "" {
			s += "\n" + he.Tail
		}
		return s
	}
	return fmt.Sprintf("%q: %v", c, err)
}

// Deliver runs deliver over the kept build of sha ("" the pending delivery's) and returns the
// delivery as it ended (nil once delivered). A failed delivery sets its next try (Backoff), and
// is returned with the failure; err is also ErrBusy while the lane is taken, ErrNotKept for a
// build rotor doesn't keep, and a failure to read or write the record.
func (s Shipper) Deliver(ctx context.Context, sha string) (*Delivery, error) {
	if len(s.Config.Ship.Deliver) == 0 {
		return nil, fmt.Errorf("repo %s: no [ship] deliver in %s", s.repo(), config.FileName)
	}
	release, err := s.lane(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	var kept Kept
	_, err = Update(s.data(), s.repo(), func(r *Record) error {
		if sha == "" {
			if r.Delivery == nil {
				return errors.New("no delivery pending")
			}
			sha = r.Delivery.SHA
		}
		var ok bool
		if kept, ok = r.Build(sha); !ok {
			return NotKept(*r, sha)
		}
		if r.Delivery == nil || r.Delivery.SHA != sha {
			r.Delivery = &Delivery{SHA: sha}
		}
		if r.Delivery.Started.IsZero() {
			r.Delivery.Started = s.now()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(s.out(), "delivering %s of %s\n", short(sha), s.repo())
	dir := s.Config.ShipWorktree()
	if _, err := os.Stat(dir); err != nil {
		dir = ArtifactsDir(s.Config, sha)
	}
	env := Env(s.Config, sha, kept.Prev)
	var tail string
	for _, c := range s.Config.Ship.Deliver {
		if err := s.run(ctx, dir, env, c); err != nil {
			tail = failure(c, err)
			break
		}
	}
	now := s.now()
	var d *Delivery
	_, err = Update(s.data(), s.repo(), func(r *Record) error {
		if tail == "" {
			r.Delivered, r.DeliveredAt = sha, now
			if r.Delivery != nil && r.Delivery.SHA == sha {
				r.Delivery = nil
			}
			return nil
		}
		if r.Delivery == nil || r.Delivery.SHA != sha {
			return nil // a newer build replaced it
		}
		failDelivery(r.Delivery, now, tail)
		c := *r.Delivery
		d = &c
		return nil
	})
	if err != nil {
		return d, err
	}
	if tail != "" {
		fmt.Fprintf(s.out(), "delivery failed: %s\n", tail)
		detail := "delivery of " + short(sha) + " failed: " + firstLine(tail)
		if d != nil {
			detail = fmt.Sprintf("delivery of %s failed (try %d, next at %s): %s", short(sha), d.Attempts, d.Next.Local().Format(time.TimeOnly), firstLine(tail))
		}
		return d, errors.Join(errors.New("deliver "+short(sha)+": "+tail), Log(s.data(), s.repo(), detail))
	}
	fmt.Fprintf(s.out(), "delivered %s\n", short(sha))
	return nil, Log(s.data(), s.repo(), "delivered "+short(sha))
}

// NotKept is ErrNotKept for sha, naming the builds rec keeps.
func NotKept(rec Record, sha string) error {
	shas := make([]string, len(rec.Builds))
	for i, b := range rec.Builds {
		shas[i] = short(b.SHA)
	}
	kept := "none"
	if len(shas) > 0 {
		kept = strings.Join(shas, ", ")
	}
	return fmt.Errorf("%w of %s (kept: %s)", ErrNotKept, short(sha), kept)
}

// short is a commit's first 12 characters.
func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// Short is a commit's first 12 characters, as ship's messages show it.
func Short(sha string) string { return short(sha) }
