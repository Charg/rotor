package board

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/pause"
	"github.com/Charg/rotor/internal/proposal"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/ship"
	"github.com/Charg/rotor/internal/ship/preview"
	"github.com/Charg/rotor/internal/ticket"
)

// Verdict is a grader's verdict file (grade.VerdictPath): a ticket's, or a whole-unit grader's
// under the job's ticket.JobID. The board shows whatever decodes, valid or not.
type Verdict = grade.Verdict

// Criterion is one acceptance criterion as the grader judged it.
type Criterion = grade.Criterion

// Files is everything the board reads from the project's data directory: the tickets, the event
// log, the verdicts, the escalation queue, the PR snapshots and the rest below. It is rebuilt whole
// on every change, so a front end never holds half an update.
type Files struct {
	Store *ticket.Store
	// Jobs are the jobs the tickets belong to, by serial. A job whose spec failed to
	// load is missing, and Err says why.
	Jobs     map[int]*job.Job
	Events   []events.Event
	Verdicts map[ticket.ID]Verdict
	// Since is when each ticket, and each job (under its ticket.JobID), entered its current
	// status: its last transition into it in the event log, else the file's modification time.
	Since map[ticket.ID]time.Time
	// Escalations are the escalations waiting for mgmt, oldest first.
	Escalations []escalate.Pending
	// Paused is who paused rotor and when (internal/pause), nil when it isn't paused.
	Paused *pause.State
	// Limit is the account hold (internal/limit), nil when none is up.
	Limit *limit.State
	// Decision is the reconciler's last decision (reconcile.Record), whichever board hosts it; nil
	// when there is none.
	Decision *reconcile.Record
	// PRs are the merge watcher's PR snapshots, by job serial.
	PRs map[int]merge.PRSnapshot
	// Autos are the auto-accept progress of jobs' merge records (local_accept auto), by job
	// serial: only those with one.
	Autos map[int]merge.AutoLand
	// Reports are the reports of done jobs whose kind delivers one (a spike), by job
	// serial: only those with a report.md.
	Reports map[int]Report
	// Proposals are the kept proposals (internal/proposal) of done jobs whose kind delivers a
	// report (a spike), open and closed, by job serial: only those with any.
	Proposals map[int][]*proposal.Proposal
	// Reviews are the jobs' code reviews (a report, or records while in review), by job serial:
	// only those with one.
	Reviews map[int]Review
	// Goals are the project's goals (internal/goal), by slug, each with its live spend (not from
	// Load), measure history and director records.
	Goals []GoalInfo
	// Ships are the repos' ship records (internal/ship), by repo: only those with one.
	Ships map[string]ship.Record
	// Previews are the jobs' preview records (internal/ship/preview), by job: only those with one.
	Previews map[ticket.ID]preview.Record
	// Err is a failure to read the event log, verdicts, escalation queue, pause flag or reconciler
	// decision. The tickets are still usable.
	Err error
}

// Load reads the board's files under the project's data directory data, without the goals' spend:
// it reads no transcript, so a one-shot command can call it. Only a failure to list the tickets is
// an error; a bad event log or verdict lands in Files.Err.
func Load(data string) (Files, error) { return load(data, nil) }

// LoadWithSpend is Load with each goal's live spend, read through cache, which a long-running
// front end keeps between loads so a reload summarises only the transcripts that grew.
func LoadWithSpend(data string, cache *cost.SpendCache) (Files, error) { return load(data, cache) }

// load reads the files, and the goals' spend unless cache is nil.
func load(data string, cache *cost.SpendCache) (Files, error) {
	jobs, err := job.Load(data)
	if err != nil {
		return Files{}, err
	}
	store := jobs.Tickets
	f := Files{Store: store, Jobs: map[int]*job.Job{}, Verdicts: map[ticket.ID]Verdict{}, Since: map[ticket.ID]time.Time{}}
	var errs []error
	for _, ft := range jobs.Jobs {
		f.Jobs[ft.Serial] = ft
		if r, ok := readReport(ft); ok {
			if f.Reports == nil {
				f.Reports = map[int]Report{}
			}
			f.Reports[ft.Serial] = r
		}
		if action.Triage(ft) {
			ps, err := proposal.LoadKept(ft)
			if err != nil {
				errs = append(errs, fmt.Errorf("spike %s: %w", ft.ID(), err))
			}
			if len(ps) > 0 {
				if f.Proposals == nil {
					f.Proposals = map[int][]*proposal.Proposal{}
				}
				f.Proposals[ft.Serial] = ps
			}
		}
		switch r, ok, err := readReview(data, ft); {
		case err != nil:
			errs = append(errs, err)
		case ok:
			if f.Reviews == nil {
				f.Reviews = map[int]Review{}
			}
			f.Reviews[ft.Serial] = r
		}
		if info, err := os.Stat(ft.Path); err == nil {
			f.Since[ticket.JobID(ft.Serial)] = info.ModTime()
		}
		if !ft.Playbook().Grading.WholeUnit() {
			continue
		}
		// A whole-unit grader's verdict, under the job's ticket.JobID.
		id := ticket.JobID(ft.Serial)
		switch v, err := readVerdict(data, id); {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			errs = append(errs, err)
		default:
			f.Verdicts[id] = v
		}
	}
	// The ticket problems are in store.Problems; report only the specs' here.
	for _, p := range jobs.Problems[len(store.Problems):] {
		errs = append(errs, p)
	}
	f.Events, err = events.Read(data)
	if err != nil {
		errs = append(errs, err)
	}
	if f.Escalations, err = escalate.ReadPending(data); err != nil {
		errs = append(errs, err)
	}
	if s, ok, err := pause.Read(data); ok {
		f.Paused = &s
	} else if err != nil {
		errs = append(errs, err)
	}
	if s, err := limit.Read(data); s.Up() {
		f.Limit = &s
	} else if err != nil {
		errs = append(errs, err)
	}
	if f.Decision, err = reconcile.LoadRecord(data); err != nil {
		errs = append(errs, err)
	}
	var gerrs []error
	f.Goals, gerrs = loadGoals(data, jobs.Jobs, f.Events, cache)
	errs = append(errs, gerrs...)
	if f.Ships, err = loadShips(data); err != nil {
		errs = append(errs, err)
	}
	if f.Previews, err = loadPreviews(data); err != nil {
		errs = append(errs, err)
	}
	f.PRs = merge.LoadPRSnapshots(data)
	f.Autos = merge.LoadAutoLands(data)
	for _, t := range store.Tickets {
		if info, err := os.Stat(t.Path); err == nil {
			f.Since[t.ID] = info.ModTime()
		}
		v, err := readVerdict(data, t.ID)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			errs = append(errs, err)
		default:
			f.Verdicts[t.ID] = v
		}
	}
	for _, e := range f.Events {
		if e.To == "" {
			continue
		}
		if serial, err := job.ParseSerial(e.Ticket); err == nil {
			if ft := f.Jobs[serial]; ft != nil && string(ft.Status) == e.To {
				f.Since[ticket.JobID(serial)] = e.TS
			}
			continue
		}
		id, err := ticket.ParseID(e.Ticket)
		if err != nil {
			continue
		}
		if t := store.Get(id); t != nil && string(t.Status) == e.To {
			f.Since[id] = e.TS
		}
	}
	f.Err = errors.Join(errs...)
	return f, nil
}

// Report is a job's report.md (job.ReportPath): its path and its first lines.
type Report struct {
	Path    string
	Preview []string
	// Conclusion is the report's ## Conclusion (job.Conclusion), "" for a report without one.
	Conclusion string
}

// ReportPreview is how many of a report's first lines the board keeps.
const ReportPreview = 8

// readReport reads job f's report, if it has one (action.ReportPath: it is done and its kind
// delivers one) and it has been written.
func readReport(f *job.Job) (Report, bool) {
	path, err := action.ReportPath(f)
	if err != nil {
		return Report{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Report{}, false
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	return Report{Path: path, Preview: lines[:min(len(lines), ReportPreview)], Conclusion: job.Conclusion(data)}, true
}

func readVerdict(data string, id ticket.ID) (Verdict, error) {
	path := grade.VerdictPath(data, id)
	b, err := os.ReadFile(path)
	if err != nil {
		return Verdict{}, err
	}
	var v Verdict
	if err := json.Unmarshal(b, &v); err != nil {
		return Verdict{}, fmt.Errorf("%s: %w", path, err)
	}
	return v, nil
}

// loadShips reads every ship record under data, by repo (ship.LoadAll).
func loadShips(data string) (map[string]ship.Record, error) {
	recs, bad, err := ship.LoadAll(data)
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, err := range bad {
		errs = append(errs, err)
	}
	return recs, errors.Join(errs...)
}

// loadPreviews reads every job's preview record under data, by job (preview.LoadAll).
func loadPreviews(data string) (map[ticket.ID]preview.Record, error) {
	recs, bad, err := preview.LoadAll(data)
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, err := range bad {
		errs = append(errs, err)
	}
	return recs, errors.Join(errs...)
}
