package ship

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
)

// StartingFor is how long a build or delivery started in a terminal may go without holding the
// lane before a pass counts it as ended without a result: the time its terminal takes to start.
const StartingFor = 2 * time.Minute

// DefaultFetchEvery is how often Observe fetches a repo's default branch, so merges made outside
// rotor are seen.
const DefaultFetchEvery = 5 * time.Minute

// Facts is what a pass knows of one repo with [ship] on.
type Facts struct {
	Repo string
	// When are the repo's [ship] when globs.
	When []string
	// Head is the default branch's head: <remote>/<default>, or the local default branch without a
	// remote or under merge_policy local without local_push.
	Head   string
	Record Record
	// Changed are the files that differ between Record.Shipped and Head, gathered only with When
	// set; nil when unknown.
	Changed []string
	// Err is why the facts couldn't be read; a pass then does nothing for the repo.
	Err string
}

// HookGit is what a Hook asks git (gitx.Git does it).
type HookGit interface {
	Remote(ctx context.Context, dir string) (string, error)
	DefaultBranch(ctx context.Context, dir, remote string) (string, error)
	Fetch(ctx context.Context, dir, remote, branch string) error
	Rev(ctx context.Context, dir, ref string) (string, error)
	ChangedBetween(ctx context.Context, dir, a, b string) ([]string, error)
	DiffFiles(ctx context.Context, dir, base, branch string) ([]string, error)
}

// Hook is the reconciler's ship hook: it observes each repo's ship facts and starts builds and
// deliveries in terminals running rotor ship run.
type Hook struct {
	// D is the project's dispatcher: its Config (Data, the repos), Core and App.
	D *dispatch.Dispatcher
	// Git defaults to gitx.Git.
	Git HookGit
	// Rotor is the rotor binary the terminal runs (default: this one).
	Rotor string
	// Now is the clock (default time.Now).
	Now func() time.Time
	// FetchEvery is how often a repo's default branch is fetched (default DefaultFetchEvery).
	FetchEvery time.Duration

	mu      sync.Mutex
	fetched map[string]time.Time
}

func (h *Hook) now() time.Time {
	if h.Now != nil {
		return h.Now().UTC()
	}
	return time.Now().UTC()
}

func (h *Hook) git() HookGit {
	if h.Git != nil {
		return h.Git
	}
	return gitx.Git{}
}

func (h *Hook) data() string { return h.D.Config.Data }

// LaneBusy reports whether a build or delivery holds the project's lane.
func (h *Hook) LaneBusy() (bool, error) { return LaneBusy(h.data()) }

// Observe gathers repo rc's Facts.
func (h *Hook) Observe(ctx context.Context, rc config.Config) Facts {
	f := Facts{Repo: rc.Repo, When: rc.Ship.When}
	var err error
	if f.Record, err = Load(h.data(), rc.Repo); err != nil {
		f.Err = err.Error()
		return f
	}
	if f.Head, err = h.head(ctx, rc); err != nil {
		f.Err = "the default branch's head: " + err.Error()
		return f
	}
	if len(f.When) > 0 && needsChanged(f.Record, f.Head) {
		if changed, err := h.git().ChangedBetween(ctx, rc.Root, f.Record.Shipped, f.Head); err == nil {
			f.Changed = append([]string{}, changed...)
		}
	}
	return f
}

// head is rc's default branch's head, fetched at most every FetchEvery (a failed fetch reads
// the last fetched).
func (h *Hook) head(ctx context.Context, rc config.Config) (string, error) {
	g := h.git()
	remote, err := g.Remote(ctx, rc.Root)
	if err != nil {
		return "", err
	}
	def, err := g.DefaultBranch(ctx, rc.Root, remote)
	if err != nil {
		return "", err
	}
	if remote == "" || (rc.MergePolicy == config.MergeLocal && !rc.LocalPush) {
		return g.Rev(ctx, rc.Root, "refs/heads/"+def)
	}
	every := h.FetchEvery
	if every <= 0 {
		every = DefaultFetchEvery
	}
	h.mu.Lock()
	last, ok := h.fetched[rc.Root]
	due := !ok || h.now().Sub(last) >= every
	if due {
		if h.fetched == nil {
			h.fetched = map[string]time.Time{}
		}
		h.fetched[rc.Root] = h.now()
	}
	h.mu.Unlock()
	if due {
		fctx, cancel := context.WithTimeout(ctx, dispatch.FetchTimeout)
		_ = g.Fetch(fctx, rc.Root, remote, def) // offline: the last fetched head
		cancel()
	}
	return g.Rev(ctx, rc.Root, "refs/remotes/"+remote+"/"+def)
}

// Tab is the app tab of repo's ship terminal.
func Tab(repo string) string { return "ship-" + repo }

// Start starts a build of sha (or, with deliver, a delivery of the kept build of sha) of repo in a
// terminal of its own running rotor ship run, after claiming it in the record so neither a second
// pass nor a restart starts it again. It fails with ErrBusy while the lane is taken.
func (h *Hook) Start(ctx context.Context, repo, sha string, deliver bool) error {
	rc, err := h.D.Config.ForRepo(repo)
	if err != nil {
		return err
	}
	bin := h.Rotor
	if bin == "" {
		if bin, err = os.Executable(); err != nil {
			return fmt.Errorf("find the rotor binary: %w", err)
		}
	}
	busy, err := h.LaneBusy()
	if err != nil {
		return err
	}
	if busy {
		return ErrBusy
	}
	terms, err := h.D.Core.List(ctx, hc.ListParams{All: true, Labels: map[string]string{
		hc.LabelProject: h.D.Config.Project, hc.LabelRole: hc.RoleShipper, hc.LabelRepo: repo,
	}})
	if err != nil {
		return err
	}
	var errs []error
	for _, t := range terms {
		if t.Ships(repo) {
			return fmt.Errorf("repo %s: %w in terminal %s", repo, ErrBusy, t.Address)
		}
		errs = append(errs, app.CloseTerminalTab(ctx, h.D.App, h.D.Core, t.Address, ""))
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	now := h.now()
	var old Record
	if _, err := Update(h.data(), repo, func(r *Record) error {
		old = *r
		return claim(r, sha, deliver, now)
	}); err != nil {
		return err
	}
	argv := []string{bin, "ship", "run", "--repo", repo, "--sha", sha}
	if deliver {
		argv = []string{bin, "ship", "run", "--repo", repo, "--deliver", sha}
	}
	space, _, err := h.D.Space(ctx)
	var term hc.Terminal
	if err == nil {
		term, _, err = app.OpenTerminalTab(ctx, h.D.App, h.D.Core, space, Tab(repo), hc.RunParams{
			Argv:   argv,
			Cwd:    rc.Root,
			Env:    dispatch.AgentEnv(nil),
			Labels: map[string]string{hc.LabelProject: h.D.Config.Project, hc.LabelRole: hc.RoleShipper, hc.LabelRepo: repo},
		}, app.ShowTimeout(h.D.ShowTimeout), app.ShowPoll(h.D.Poll))
	}
	if err != nil {
		_, rerr := Update(h.data(), repo, func(r *Record) error {
			unclaim(r, old, sha, deliver, now)
			return nil
		})
		return errors.Join(fmt.Errorf("repo %s: start the ship terminal: %w", repo, err), rerr)
	}
	_, err = Update(h.data(), repo, func(r *Record) error {
		switch {
		case !deliver && r.Building() && r.Attempt.SHA == sha && r.Attempt.Started.Equal(now):
			r.Attempt.Terminal = term.Address
		case deliver && r.Delivering() && r.Delivery.SHA == sha && r.Delivery.Started.Equal(now):
			r.Delivery.Terminal = term.Address
		}
		return nil
	})
	return err
}

// claim marks a build of sha (or its delivery) as started at now in r.
func claim(r *Record, sha string, deliver bool, now time.Time) error {
	if r.Building() {
		return fmt.Errorf("%w: building %s", ErrBusy, short(r.Attempt.SHA))
	}
	if r.Delivering() {
		return fmt.Errorf("%w: delivering %s", ErrBusy, short(r.Delivery.SHA))
	}
	if !deliver {
		// The request stays until the build runs (Shipper.Build clears it), so a claim lost before
		// that is tried again.
		r.Attempt = &Attempt{SHA: sha, Prev: r.Shipped, Outcome: Building, Started: now}
		return nil
	}
	if _, ok := r.Build(sha); !ok {
		return NotKept(*r, sha)
	}
	if r.Delivery == nil || r.Delivery.SHA != sha {
		r.Delivery = &Delivery{SHA: sha}
	}
	r.Delivery.Started = now
	return nil
}

// unclaim puts back what claim changed, once a start failed, unless the record moved on since.
func unclaim(r *Record, old Record, sha string, deliver bool, now time.Time) {
	switch {
	case !deliver && r.Building() && r.Attempt.SHA == sha && r.Attempt.Started.Equal(now):
		r.Attempt = old.Attempt
	case deliver && r.Delivery != nil && r.Delivery.SHA == sha && r.Delivery.Started.Equal(now):
		r.Delivery = old.Delivery
	}
}

// MaxLostStarts is how many claims in a row may be lost before their build runs before MarkLost
// fails the build.
const MaxLostStarts = 3

// MarkLost ends repo's build or delivery that a pass found ended without a result (its process
// gone: the lane free and no live terminal, StartingFor after it started): the build fails, unless
// only its claim was written (Attempt.Ran unset), which is cleared so the build is tried again (the
// MaxLostStarts-th such loss in a row fails it, and drops the request it served); the
// delivery counts a failed try. It logs the outcome.
func MarkLost(data, repo string, now time.Time) error {
	var detail string
	_, err := Update(data, repo, func(r *Record) error {
		now := now.UTC()
		if r.Building() && !r.Attempt.Ran {
			r.LostStarts++
			if r.LostStarts < MaxLostStarts {
				// Claimed, but it went before the build started: it never ran, so it isn't a
				// failure; the next pass tries it again.
				detail = "start of the build of " + short(r.Attempt.SHA) + " was lost before it ran; trying again"
				r.Attempt = nil
				return nil
			}
			// It keeps going before it starts: a failure, so it stops and mgmt hears of it.
			sha := r.Attempt.SHA
			r.Attempt.Outcome, r.Attempt.Ended, r.LostStarts = Failed, now, 0
			r.Attempt.Tail = fmt.Sprintf("its ship terminal ended %d times in a row before the build started: run rotor ship run --repo %s --sha %s by hand to see why",
				MaxLostStarts, repo, sha)
			if r.Request != nil && (r.Request.SHA == "" || r.Request.SHA == sha) {
				r.Request = nil
			}
			detail = "build of " + short(sha) + " failed: " + r.Attempt.Tail
			return nil
		}
		if r.Building() {
			r.Attempt.Outcome, r.Attempt.Ended = Failed, now
			r.Attempt.Tail = "the build ended without a result (its terminal is gone)"
			detail = "build of " + short(r.Attempt.SHA) + " failed: " + r.Attempt.Tail
		}
		if r.Delivering() {
			failDelivery(r.Delivery, now, "the delivery ended without a result (its terminal is gone)")
			detail = fmt.Sprintf("delivery of %s failed (try %d, next at %s): %s", short(r.Delivery.SHA), r.Delivery.Attempts,
				r.Delivery.Next.Local().Format(time.TimeOnly), r.Delivery.Error)
		}
		return nil
	})
	if err != nil || detail == "" {
		return err
	}
	return Log(data, repo, detail)
}

// failDelivery counts a failed try of d at now, why: its next try backs off.
func failDelivery(d *Delivery, now time.Time, why string) {
	d.Started, d.Terminal = time.Time{}, ""
	d.Attempts++
	if d.FirstFailure.IsZero() {
		d.FirstFailure = now
	}
	d.Next, d.Error = now.Add(Backoff(d.Attempts)), why
}
