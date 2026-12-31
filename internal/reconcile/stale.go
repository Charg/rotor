package reconcile

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/slot"
	"github.com/Charg/rotor/internal/ticket"
)

// StaleKind is what a stale worktree is (StaleItem).
type StaleKind string

// Stale kinds, in the order Stale lists them.
const (
	// StaleJob is what a job that isn't active (dispatch.Active) left that blocks a dispatch
	// (Leftovers.Blocks): terminals, its worktree, its review worktrees.
	StaleJob StaleKind = "job"
	// StaleReview is a review worktree of an active job that isn't in review.
	StaleReview StaleKind = "review"
	// StaleOrphan is a worktree under a repo's worktree_root named the way rotor names a job's
	// worktree or review worktree (dispatch.NamedSerial) whose job doesn't exist in that repo.
	StaleOrphan StaleKind = "orphan"
	// StaleMeasure is a goal's measure worktree (dispatch.MeasureWorktree, named
	// <project>-goal-<slug>-measure) while no measurer of that goal is live: its run ended or died.
	StaleMeasure StaleKind = "measure"
	// StaleMissing is a worktree git lists whose directory is gone.
	StaleMissing StaleKind = "missing"
	// StaleSlot is a slot record (internal/slot) whose worktree is gone and is no active job's
	// own worktree or review worktree: an orphaned slot, always safe to free.
	StaleSlot StaleKind = "slot"
)

// StaleKinds are the kinds in the order Stale lists them.
var StaleKinds = []StaleKind{StaleJob, StaleReview, StaleOrphan, StaleMeasure, StaleMissing, StaleSlot}

// Noun is how a listing names n items of kind k: "job leftovers", "orphan worktree".
func (k StaleKind) Noun(n int) string {
	switch k {
	case StaleJob:
		return "job leftovers"
	case StaleReview:
		return "stale review worktree" + plural(n, "s")
	case StaleOrphan:
		return "orphan worktree" + plural(n, "s")
	case StaleMeasure:
		return "stale measure worktree" + plural(n, "s")
	case StaleSlot:
		return "orphaned slot" + plural(n, "s")
	default:
		if n == 1 {
			return "missing worktree directory"
		}
		return "missing worktree directories"
	}
}

// StaleItem is one stale thing Stale found.
type StaleItem struct {
	Kind StaleKind
	// Serial is the job's serial, or the one an orphan's name carries; 0 for a missing entry
	// rotor didn't name.
	Serial int
	// Job is the job of a StaleJob or StaleReview item, else nil.
	Job *job.Job
	// Repo is the name of the repo the item is in ("" the primary in a single-repo project).
	Repo string
	// Path is the worktree of a StaleReview, StaleOrphan or StaleMissing item.
	Path string
	// Leftovers are a StaleJob item's.
	Leftovers Leftovers
	// Branch is the branch checked out in an orphan, "" when detached. Removing the orphan keeps it.
	Branch string
	// Reasons say what of an orphan may hold work (StaleItem.Unsafe).
	Reasons []string
	// Slot is a StaleSlot item's slot; Path is the worktree its record names.
	Slot int
	// Goal is a StaleMeasure item's goal, or the goal a StaleSlot item's record names.
	Goal string
}

// Unsafe says what of the item may hold work, so that it is removed only by force: a job's
// leftovers by reap's rules (Leftovers.Unsafe); an orphan's uncommitted changes, its branch's
// commits not in the base, or git not saying. A review worktree (detached, it holds no work) and
// a missing directory are always safe.
func (i StaleItem) Unsafe() []string {
	if i.Kind == StaleJob {
		return i.Leftovers.Unsafe()
	}
	return i.Reasons
}

// String describes the item without its safety: "00004 (failed): worktree /wt/00004, branch
// rotor/00004-x", "00009: /wt/proj-00009-review-security", "/wt/00012 (branch rotor/00012-y)".
func (i StaleItem) String() string {
	var s string
	switch i.Kind {
	case StaleJob:
		s = fmt.Sprintf("%s (%s): %s", i.Job.ID(), i.Job.Status, i.Leftovers)
	case StaleReview:
		s = fmt.Sprintf("%s (%s): %s", i.Job.ID(), i.Job.Status, i.Path)
	case StaleOrphan:
		s = i.Path
		if i.Branch != "" {
			s += " (branch " + i.Branch + ")"
		}
	case StaleMeasure:
		s = fmt.Sprintf("goal %s: %s", i.Goal, i.Path)
	case StaleSlot:
		s = fmt.Sprintf("slot %d: %s (gone)", i.Slot, i.Path)
	default:
		s = i.Path
	}
	if i.Repo != "" {
		s = "[" + i.Repo + "] " + s
	}
	return s
}

// StaleReport is everything stale in a project (Stale).
type StaleReport struct {
	Items []StaleItem
	// NoTerminals is set when Stale had no core to ask: terminals are left out, so a job whose
	// only leftover is a terminal isn't found and none is checked for being live.
	NoTerminals bool
}

// Count returns how many items of kind k there are, and how many of them are unsafe.
func (r StaleReport) Count(k StaleKind) (n, unsafe int) {
	for _, it := range r.Items {
		if it.Kind == k {
			n++
			if len(it.Unsafe()) > 0 {
				unsafe++
			}
		}
	}
	return n, unsafe
}

// StaleGit is the git Stale asks: Git, and the branch checked out in an orphan.
type StaleGit interface {
	Git
	CurrentBranch(ctx context.Context, dir string) (string, error)
}

// Terminals lists the core's terminals. hc.API implements it, and so does doctor's core.
type Terminals interface {
	List(ctx context.Context, p hc.ListParams) ([]hc.Terminal, error)
}

// Stale finds what rotor left behind in every repo of cfg's project, store being the project's
// jobs (job.Load): leftovers of jobs that aren't active (StaleJob), review worktrees of active jobs not in
// review (StaleReview), worktrees rotor named whose job doesn't exist (StaleOrphan) and worktrees
// whose directory is gone (StaleMissing). An active job's own worktree and terminals are never
// in it. A job directory whose spec doesn't parse (left out of store.Jobs) still counts as a job,
// in every repo, so its worktree is never an orphan; an orphan with a live terminal labelled
// with its serial is unsafe. Paths are matched symlink-safely, as git lists resolved ones. core may be nil (doctor
// without a core): the report then has no terminals (NoTerminals). It changes nothing.
func Stale(ctx context.Context, cfg config.Config, core Terminals, git StaleGit, store *job.Store) (StaleReport, error) {
	var rep StaleReport
	jobs := store.Jobs
	unread, err := unreadJobs(store)
	if err != nil {
		return rep, err
	}
	var terms []hc.Terminal
	if core == nil {
		rep.NoTerminals = true
	} else {
		terms, err = core.List(ctx, hc.ListParams{All: true, Labels: map[string]string{hc.LabelProject: cfg.Project}})
		if err != nil {
			return rep, err
		}
	}

	type repoTrees struct {
		config.Repo
		present []string
	}
	var repos []repoTrees
	var present []string
	for _, r := range cfg.ProjectOf().Repos {
		wts, err := git.Worktrees(ctx, r.Config.Root)
		if err != nil {
			return rep, fmt.Errorf("%s: %w", r.Config.Root, err)
		}
		rt := repoTrees{Repo: r}
		for _, p := range wts {
			if config.SamePath(p, r.Config.Root) {
				continue
			}
			// Named as configured, not as git lists it (macOS's /tmp is /private/tmp).
			p, _ = dispatch.UnderWorktreeDir(r.Config, p)
			if _, err := os.Stat(p); errors.Is(err, fs.ErrNotExist) {
				if !activeWorktree(cfg, jobs, r, p) {
					serial, _, _ := namedUnder(r.Config, p)
					rep.Items = append(rep.Items, StaleItem{Kind: StaleMissing, Serial: serial, Repo: repoName(cfg, r), Path: p})
				}
				continue
			}
			rt.present = append(rt.present, p)
			present = append(present, p)
		}
		repos = append(repos, rt)
	}

	reviews := reviewWorktrees(cfg, jobs, present)
	s := State{Config: cfg, Jobs: jobs, Terminals: terms, Worktrees: jobWorktrees(cfg, jobs, slices.Clone(present)), Reviews: reviews}
	for _, f := range jobs {
		u := jobUnit(cfg, f)
		repo := repoName(cfg, config.Repo{Name: repoConfig(cfg, f).Repo})
		if !dispatch.Active(f.Status) {
			l := Leftovers{Terminals: s.terminals(u), Worktree: s.worktree(u), Reviews: s.Reviews[u.id]}
			if l.Blocks() {
				l.GitFacts = branchFacts(ctx, git, cfg, f, l.Worktree)
				rep.Items = append(rep.Items, StaleItem{Kind: StaleJob, Serial: f.Serial, Job: f, Repo: repo, Leftovers: l})
			}
			continue
		}
		if f.Status != ticket.Review {
			for _, p := range s.Reviews[u.id] {
				if f.Status == ticket.Merging && p == dispatch.LandingWorktree(repoConfig(cfg, f), f.Serial) {
					continue // an auto-accept's pre-push verify (merge.Verifier)
				}
				rep.Items = append(rep.Items, StaleItem{Kind: StaleReview, Serial: f.Serial, Job: f, Repo: repo, Path: p})
			}
		}
	}

	for _, r := range repos {
		for _, p := range r.present {
			if slug, ok := measureUnder(r.Config, p); ok {
				if it, stale := measureItem(rep.NoTerminals, terms, repoName(cfg, r.Repo), p, slug); stale {
					rep.Items = append(rep.Items, it)
				}
				continue
			}
			serial, _, ok := namedUnder(r.Config, p)
			if !ok || unread[serial] || slices.ContainsFunc(jobs, func(f *job.Job) bool {
				return f.Serial == serial && config.SamePath(repoConfig(cfg, f).Root, r.Config.Root)
			}) {
				continue
			}
			rep.Items = append(rep.Items, orphan(ctx, git, terms, r.Repo, repoName(cfg, r.Repo), p, serial))
		}
	}

	slots, err := staleSlots(cfg, jobs, terms)
	if err != nil {
		return rep, err
	}
	rep.Items = append(rep.Items, slots...)

	slices.SortStableFunc(rep.Items, func(a, b StaleItem) int {
		return cmp.Or(cmp.Compare(slices.Index(StaleKinds, a.Kind), slices.Index(StaleKinds, b.Kind)),
			cmp.Compare(a.Serial, b.Serial), strings.Compare(a.Path, b.Path))
	})
	return rep, nil
}

// staleSlots are the slot records of cfg's project whose worktree is gone (StaleSlot), except an
// active job's own worktree, a review worktree of a job in review or the measure worktree of a goal
// whose measurer is live (terms), which may be about to be made.
func staleSlots(cfg config.Config, jobs []*job.Job, terms []hc.Terminal) ([]StaleItem, error) {
	recs, err := slot.List(cfg.Data)
	if err != nil {
		return nil, err
	}
	var out []StaleItem
	for _, rec := range recs {
		if rec.Worktree != "" {
			if _, err := os.Stat(rec.Worktree); !errors.Is(err, fs.ErrNotExist) {
				continue
			}
		}
		if slices.ContainsFunc(cfg.ProjectOf().Repos, func(r config.Repo) bool {
			return rec.Worktree != "" && activeWorktree(cfg, jobs, r, rec.Worktree)
		}) {
			continue
		}
		if rec.Goal != "" && measuring(terms, rec.Goal) {
			continue
		}
		serial, _ := strconv.Atoi(rec.Job)
		repo := ""
		if cfg.MultiRepo() {
			repo = rec.Repo
		}
		out = append(out, StaleItem{Kind: StaleSlot, Serial: serial, Repo: repo, Path: rec.Worktree, Slot: rec.Slot, Goal: rec.Goal})
	}
	return out, nil
}

// unreadJobs are the serials of the job directories under store's jobs/ that store.Jobs lacks:
// those whose spec failed to parse (store.Problems). Their job exists; Stale never calls their
// worktrees orphans.
func unreadJobs(store *job.Store) (map[int]bool, error) {
	out := map[int]bool{}
	dirs, err := os.ReadDir(filepath.Join(store.Data, home.Jobs))
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, d := range dirs {
		if _, serial, ok := ticket.ParseJobDir(d.Name()); ok && d.IsDir() && store.Get(serial) == nil {
			out[serial] = true
		}
	}
	return out, nil
}

// orphan is the StaleOrphan item for the worktree at p of repo r, named for job serial. A live
// terminal labelled with the serial (terms, the project's) makes it unsafe, as for a job.
func orphan(ctx context.Context, git StaleGit, terms []hc.Terminal, r config.Repo, name, p string, serial int) StaleItem {
	it := StaleItem{Kind: StaleOrphan, Serial: serial, Repo: name, Path: p}
	for _, term := range terms {
		if term.Job() == job.FormatSerial(serial) && term.Live() {
			it.Reasons = append(it.Reasons, "terminal "+term.Address+" is live")
		}
	}
	var errs []error
	if dirty, err := git.Dirty(ctx, p); err != nil {
		errs = append(errs, err)
	} else if dirty {
		it.Reasons = append(it.Reasons, "worktree has uncommitted changes")
	}
	branch, err := git.CurrentBranch(ctx, p)
	switch {
	case errors.Is(err, gitx.ErrDetached):
	case err != nil:
		errs = append(errs, err)
	default:
		it.Branch = branch
		n, err := git.Unmerged(ctx, r.Config.Root, branch)
		if err != nil {
			errs = append(errs, err)
		} else if n > 0 {
			it.Reasons = append(it.Reasons, fmt.Sprintf("branch has %d commit%s", n, plural(n, "s")))
		}
	}
	if err := errors.Join(errs...); err != nil {
		it.Reasons = append(it.Reasons, "git: "+err.Error())
	}
	return it
}

// namedUnder reads the job serial from worktree p when it sits right under repo cfg's
// worktree_root (dispatch.UnderWorktreeDir) and is named the way rotor names a job's worktree or
// review worktree (dispatch.NamedSerial).
func namedUnder(cfg config.Config, p string) (serial int, review, ok bool) {
	if _, under := dispatch.UnderWorktreeDir(cfg, p); !under {
		return 0, false, false
	}
	return dispatch.NamedSerial(cfg, filepath.Base(p))
}

// measureUnder reads the goal slug from worktree p when it sits right under repo cfg's
// worktree_root and is named the way rotor names a goal's measure worktree (dispatch.NamedGoal).
func measureUnder(cfg config.Config, p string) (string, bool) {
	if _, under := dispatch.UnderWorktreeDir(cfg, p); !under {
		return "", false
	}
	return dispatch.NamedGoal(cfg, filepath.Base(p))
}

// measuring reports whether a live terminal of terms runs goal slug's measure.
func measuring(terms []hc.Terminal, slug string) bool {
	return slices.ContainsFunc(terms, func(t hc.Terminal) bool { return t.Measures(slug) })
}

// measureItem is the StaleMeasure item for goal slug's measure worktree p, and whether it is
// stale: it isn't while a measurer of the goal is live. Without a core (noCore) it is listed as
// unsafe, since its measure may be running.
func measureItem(noCore bool, terms []hc.Terminal, repo, p, slug string) (StaleItem, bool) {
	it := StaleItem{Kind: StaleMeasure, Repo: repo, Path: p, Goal: slug}
	if noCore {
		it.Reasons = []string{"no core to tell whether its measure is running"}
		return it, true
	}
	return it, !measuring(terms, slug)
}

// activeWorktree reports whether p, a worktree of repo r whose directory is gone, is an active
// job's own worktree or a review worktree of a job in review: those are the job's, never stale.
func activeWorktree(cfg config.Config, jobs []*job.Job, r config.Repo, p string) bool {
	for _, f := range jobs {
		rc := repoConfig(cfg, f)
		if !dispatch.Active(f.Status) || !config.SamePath(rc.Root, r.Config.Root) {
			continue
		}
		for _, w := range jobUnit(cfg, f).worktrees {
			if w != "" && samePlace(w, p) {
				return true
			}
		}
		if f.Status == ticket.Review {
			if serial, review, ok := namedUnder(rc, p); ok && review && serial == f.Serial {
				return true
			}
		}
	}
	return false
}

// samePlace reports whether paths a and b, which may not exist, name the same place: the same
// path once each is resolved, or the same name in the same (resolved) directory.
func samePlace(a, b string) bool {
	if config.SamePath(a, b) {
		return true
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	return filepath.Base(a) == filepath.Base(b) && config.SamePath(filepath.Dir(a), filepath.Dir(b))
}

// repoName is r's name in a project of several repos, else "": a single repo isn't named.
func repoName(cfg config.Config, r config.Repo) string {
	if !cfg.MultiRepo() {
		return ""
	}
	return r.Name
}
