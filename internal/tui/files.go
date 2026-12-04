package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/pause"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/ticket"
)

// VerdictDir is where graders write verdicts, relative to the main checkout.
const VerdictDir = grade.VerdictDir

// PRDir is where the review watcher keeps its PR snapshots, relative to the main checkout.
const PRDir = review.PRDir

// Verdict is a grader's verdict file (grade.VerdictPath): a ticket's, or a whole-unit grader's
// under the feature's ticket.FeatureID. The board shows whatever decodes, valid or not.
type Verdict = grade.Verdict

// Criterion is one acceptance criterion as the grader judged it.
type Criterion = grade.Criterion

// Files is everything the board reads from the main checkout: the tickets, the event log, the
// verdicts, the escalation queue and the PR snapshots. It is rebuilt whole on every change, so the
// board never holds half an update.
type Files struct {
	Store *ticket.Store
	// Features are the features the tickets belong to, by serial. A feature whose spec failed to
	// load is missing, and Err says why.
	Features map[int]*feature.Feature
	Events   []events.Event
	Verdicts map[ticket.ID]Verdict
	// Since is when each ticket, and each feature (under its ticket.FeatureID), entered its current
	// status: its last transition into it in the event log, else the file's modification time.
	Since map[ticket.ID]time.Time
	// Escalations are the escalations waiting for mgmt, oldest first.
	Escalations []escalate.Pending
	// Paused is who paused rotor and when (internal/pause), nil when it isn't paused.
	Paused *pause.State
	// Decision is the reconciler's last decision (reconcile.Record), whichever board hosts it; nil
	// when there is none.
	Decision *reconcile.Record
	// PRs are the review watcher's PR snapshots, by feature serial.
	PRs map[int]review.PRSnapshot
	// Reports are the reports of done features whose kind delivers one (a spike), by feature
	// serial: only those with a report.md.
	Reports map[int]Report
	// Err is a failure to read the event log, verdicts, escalation queue, pause flag or reconciler
	// decision. The tickets are still usable.
	Err error
}

// LoadFiles reads the board's files under the main checkout root. Only a failure to list the
// tickets is an error; a bad event log or verdict lands in Files.Err.
func LoadFiles(root string) (Files, error) {
	features, err := feature.Load(root)
	if err != nil {
		return Files{}, err
	}
	store := features.Tickets
	f := Files{Store: store, Features: map[int]*feature.Feature{}, Verdicts: map[ticket.ID]Verdict{}, Since: map[ticket.ID]time.Time{}}
	var errs []error
	for _, ft := range features.Features {
		f.Features[ft.Serial] = ft
		if r, ok := readReport(ft); ok {
			if f.Reports == nil {
				f.Reports = map[int]Report{}
			}
			f.Reports[ft.Serial] = r
		}
		if info, err := os.Stat(ft.Path); err == nil {
			f.Since[ticket.FeatureID(ft.Serial)] = info.ModTime()
		}
		if !ft.Playbook().Grading.WholeUnit() {
			continue
		}
		// A whole-unit grader's verdict, under the feature's ticket.FeatureID.
		id := ticket.FeatureID(ft.Serial)
		switch v, err := readVerdict(root, id); {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			errs = append(errs, err)
		default:
			f.Verdicts[id] = v
		}
	}
	// The ticket problems are in store.Problems; report only the specs' here.
	for _, p := range features.Problems[len(store.Problems):] {
		errs = append(errs, p)
	}
	f.Events, err = events.Read(root)
	if err != nil {
		errs = append(errs, err)
	}
	if f.Escalations, err = escalate.ReadPending(root); err != nil {
		errs = append(errs, err)
	}
	if s, ok, err := pause.Read(root); ok {
		f.Paused = &s
	} else if err != nil {
		errs = append(errs, err)
	}
	if f.Decision, err = reconcile.LoadRecord(root); err != nil {
		errs = append(errs, err)
	}
	f.PRs = review.LoadPRSnapshots(root)
	for _, t := range store.Tickets {
		if info, err := os.Stat(t.Path); err == nil {
			f.Since[t.ID] = info.ModTime()
		}
		v, err := readVerdict(root, t.ID)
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
		if serial, err := feature.ParseSerial(e.Ticket); err == nil {
			if ft := f.Features[serial]; ft != nil && string(ft.Status) == e.To {
				f.Since[ticket.FeatureID(serial)] = e.TS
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

// Report is a feature's report.md (feature.ReportPath): its path and its first lines.
type Report struct {
	Path    string
	Preview []string
}

// ReportPreview is how many of a report's first lines the board keeps.
const ReportPreview = 8

// readReport reads feature f's report, if it has one (action.ReportPath: it is done and its kind
// delivers one) and it has been written.
func readReport(f *feature.Feature) (Report, bool) {
	path, err := action.ReportPath(f)
	if err != nil {
		return Report{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Report{}, false
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	return Report{Path: path, Preview: lines[:min(len(lines), ReportPreview)]}, true
}

func readVerdict(root string, id ticket.ID) (Verdict, error) {
	path := grade.VerdictPath(root, id)
	data, err := os.ReadFile(path)
	if err != nil {
		return Verdict{}, err
	}
	var v Verdict
	if err := json.Unmarshal(data, &v); err != nil {
		return Verdict{}, fmt.Errorf("%s: %w", path, err)
	}
	return v, nil
}
