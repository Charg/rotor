// Package escalate tells the mgmt agent about events that need judgment: a job that failed,
// a job that is done, a job whose PR has stalled in merging, a job whose worker asked a
// question, and a concern an agent raised into the inbox. Each escalation is a single line typed into the
// project's mgmt terminal (label rotor.role=mgmt) only when it is ready for input; until then it
// waits in <data>/state/escalations.jsonl.
//
// What to escalate is derived from the job and ticket files and the event log (Detect), so it
// doesn't matter which code path failed a job. Each escalation has a key built from the event that
// caused it; the queue file records every key ever queued and how it ended, so a board that
// restarts neither repeats nor loses one.
//
// Goals escalate too (goal.go, DetectGoals, from goal.md, the event log and the measure history):
// "rotor: goal-<hold> <slug> <reason>" for each hold but paused, "rotor: goal-budget-warn",
// "rotor: goal-confirm <slug>" (a person accepts it) and "rotor: goal-measure-broken <slug>" (no
// number twice at one head). Their Subject is the goal's slug, their delivery is logged on the
// goal's event key (goal.EventKey), and one whose goal left that state before delivery is dropped.
//
// So do shipped repos (ship.go, DetectShips, from each repo's ship record): "rotor: ship-failed
// <repo> <sha>" once per failed commit, and "rotor: deliver-failed <repo> <sha>" once a pending
// delivery has failed for DeliverFailedAfter. Their delivery is logged on the repo's ship key
// (ship.EventKey); one whose record moved on before delivery is dropped. A merging job's preview
// delivery ([preview], preview.go, DetectPreviews) escalates the same way as "rotor:
// deliver-failed <NNNNN> <sha> (preview of job <NNNNN>)", with Job set and Repo unset, logged on
// the job's own key.
package escalate

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/proposal"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/ticket"
)

// File is the escalation queue's path relative to the project's data directory.
const File = home.State + "/escalations.jsonl"

// Path returns the queue's path under the project's data directory.
func Path(data string) string { return filepath.Join(data, File) }

// Event is what an escalation is about.
type Event string

// Escalation events.
const (
	// Failed: a job went to failed. mgmt writes a handoff summary in the job's spec.
	Failed Event = "failed"
	// JobDone: a job is done (through grading and merging, or, without frontmatter, every
	// ticket done). Its worker recorded the conventions it created in AGENTS.md in the job's
	// own PR. mgmt reads the job's notes for future agents alongside recent done jobs'
	// results and adds only the gotchas that recur in two or more jobs and aren't in
	// AGENTS.md yet: one docs commit each on the standing docs/agents-md PR, which the human
	// reviews and merges.
	JobDone Event = "job-done"
	// Concern: an agent raised a concern into the inbox. mgmt removes duplicates; the planner
	// shapes the concern into a job with the human and resolves it with where it went.
	Concern Event = "concern"
	// Stalled: a merging job's open PR sat unchanged for stall_after. mgmt works out why it
	// isn't landing and proposes a fix to the human.
	Stalled Event = "stalled"
	// NeedsInput: a job's worker asked a question (`rotor job ask`) and waits in needs-input.
	// mgmt puts the question to the human and records their decision with `rotor job answer`;
	// it never answers on its own.
	NeedsInput Event = "needs-input"
	// Limited: the account hold went up (internal/limit): a usage limit whose rateLimitType mgmt
	// hasn't heard of since the last rotor resume, or an expired login. No agent starts until it
	// lifts (limit) or a person logs in and runs rotor resume (auth). mgmt tells the human.
	Limited Event = "limited"
	// Cancelled: a merging job's PR's required checks were cancelled again after rotor reran them
	// merge.MaxCancelledReruns times at one head (or couldn't be rerun). The job stays in merging
	// and costs no attempt; mgmt finds out what keeps cancelling them and tells the human.
	Cancelled Event = "cancelled"
)

// StallPrefix starts the event-log detail the merge watcher writes (a merging → merging update) when
// a job's PR has stalled. Detect turns the last one since the job went to merging into a
// stalled escalation.
const StallPrefix = "stalled: "

// CancelledPrefix starts the event-log detail the merge watcher writes (a merging → merging update)
// when a job's PR's required checks keep being cancelled at one head (CancelledDetail). Detect turns
// the last one since the job went to merging into a cancelled escalation.
const CancelledPrefix = "checks cancelled: "

// CancelledMarker starts the cancelled detail of the PR at url and head; it is logged once per head.
func CancelledMarker(url, head string) string {
	return CancelledPrefix + "PR " + url + " at " + head + " "
}

// CancelledDetail is the event-log detail for the PR at url whose required checks (their labels,
// "test (ci), lint (ci)") keep being cancelled at head, and why rotor stopped rerunning them.
func CancelledDetail(url, head, checks, why string) string {
	return CancelledMarker(url, head) + "(" + checks + "): " + why + "; the job stays in merging"
}

// parseCancelled reads the head and the checks back from a CancelledDetail.
func parseCancelled(detail string) (head, checks string, ok bool) {
	rest, ok := strings.CutPrefix(detail, CancelledPrefix)
	if !ok {
		return "", "", false
	}
	_, rest, ok = strings.Cut(rest, " at ")
	if !ok {
		return "", "", false
	}
	head, rest, ok = strings.Cut(rest, " (")
	if !ok {
		return "", "", false
	}
	checks, _, ok = strings.Cut(rest, "): ")
	return head, checks, ok
}

// Escalation is one message for mgmt.
type Escalation struct {
	// Key identifies the escalation across passes and restarts: the event, its subject and the
	// time of the transition that caused it (see Detect).
	Key   string `json:"key"`
	Event Event  `json:"event"`
	// Subject is a job serial (00003) for failed, stalled and needs-input, a job directory
	// (rotor-00001) for job-done, a ticket ID (00004/02) for concern, "<repo> <short sha>" for
	// ship-failed and deliver-failed, "<NNNNN> <short sha>" for a preview's deliver-failed.
	Subject string `json:"subject"`
	// Kind and Report are set on a job-done for a kind that delivers a report (a spike): the
	// kind, and the report's absolute path (<data>/jobs/<dir>/report.md). On a failed for a job
	// that failed at code review, Stage is "review" and Report the review report's absolute path
	// (<data>/state/reports/<NNNNN>.json).
	Kind   string `json:"kind,omitempty"`
	Report string `json:"report,omitempty"`
	Stage  string `json:"stage,omitempty"`
	// RateLimitType and Lifts are set on a limited escalation of a usage limit: the limit's
	// rateLimitType, when Claude Code named one, and when the hold lifts. Its Subject is the
	// hold's kind (limit or auth).
	RateLimitType string    `json:"rate_limit_type,omitempty"`
	Lifts         time.Time `json:"lifts,omitzero"`
	// Job and Agent are set on a limited poisoned escalation: the job whose agent's replacement
	// couldn't carry on after the hold either, and that agent (limit.ParseBrickedAgain). Job
	// alone is set on a preview's deliver-failed: the job whose preview it is.
	Job   string `json:"job,omitempty"`
	Agent string `json:"agent,omitempty"`
	// Head and Checks are set on a cancelled escalation: the PR head and the labels of the
	// checks that keep being cancelled there.
	Head   string `json:"head,omitempty"`
	Checks string `json:"checks,omitempty"`
	// Reason is set on a goal escalation (Subject the goal's slug): why it is held, the budget
	// warning, or the broken measure's error; and on a ship escalation: the failed build's tail,
	// or the delivery's last error.
	Reason string `json:"reason,omitempty"`
	// Repo is set on a ship escalation (Head its full sha); Since and Tries on a deliver-failed:
	// its first failure and how many tries failed.
	Repo  string    `json:"repo,omitempty"`
	Since time.Time `json:"since,omitzero"`
	Tries int       `json:"tries,omitempty"`
	// Data is the project's data directory, set on a job-done: its line names the job's
	// directory and the results under it.
	Data string `json:"data,omitempty"`
	// Conclusion and Proposals are set on a done spike's job-done: its report's ## Conclusion
	// (job.Conclusion) and how many proposals it kept (internal/proposal). A spike done before
	// proposals has no conclusion, and its line names only the report.
	Conclusion string `json:"conclusion,omitempty"`
	Proposals  int    `json:"proposals,omitempty"`
	// rekeyed is set on a job-done for a job with frontmatter, whose key moved from its
	// last ticket done to its own done: one already delivered for it under another key may cover
	// this one (see Relay.Run). A derived job's key never moved, so it is never set there.
	rekeyed bool
	// since is, for a rekeyed job-done, when the job last left done before this
	// escalation's done (zero if it never did): a job-done for the same subject delivered with
	// a key at or after it covers this one.
	since time.Time
}

// Line is the message mgmt is sent.
func (e Escalation) Line() string {
	if isGoal(e.Event) {
		return e.goalLine()
	}
	if e.isPreview() {
		return e.previewLine()
	}
	if isShip(e.Event) {
		return e.shipLine()
	}
	see := "rotor job show " + e.Subject
	switch e.Event {
	case Failed:
		if e.Stage != "" {
			return fmt.Sprintf("rotor: %s %s at %s - see %s and %s", e.Event, e.Subject, e.Stage, e.Report, see)
		}
	case JobDone:
		if e.Report != "" && e.Conclusion != "" {
			return fmt.Sprintf("rotor: %s %s (%s, %s) - %s - see %s", e.Event, e.Subject, e.Kind,
				proposalCount(e.Proposals), oneLine(e.Conclusion, conclusionMax), e.Report)
		}
		if e.Report != "" {
			return fmt.Sprintf("rotor: %s %s (%s) - see %s", e.Event, e.Subject, e.Kind, e.Report)
		}
		see = "rotor ticket ls, " + filepath.Join(e.Data, home.Jobs, e.Subject) + "/ and " +
			filepath.Join(e.Data, home.State, "results") + "/"
	case Concern:
		see = "rotor ticket show " + e.Subject
	case Limited:
		return e.limitedLine()
	case Cancelled:
		head := e.Head
		if len(head) > 7 {
			head = head[:7]
		}
		return fmt.Sprintf("rotor: %s %s - required checks keep being cancelled on %s: %s - see %s", e.Event, e.Subject, head, e.Checks, see)
	}
	return fmt.Sprintf("rotor: %s %s - see %s", e.Event, e.Subject, see)
}

// conclusionMax is how many characters of a spike's conclusion its job-done line carries.
const conclusionMax = 200

// proposalCount is "no proposals", "1 proposal" or "<n> proposals".
func proposalCount(n int) string {
	switch n {
	case 0:
		return "no proposals"
	case 1:
		return "1 proposal"
	}
	return fmt.Sprintf("%d proposals", n)
}

// oneLine collapses s's whitespace to single spaces and cuts it to at most limit characters,
// ending a cut one with "…".
func oneLine(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > limit {
		return strings.TrimSpace(string(r[:limit-1])) + "…"
	}
	return s
}

// limitedLine is a limited escalation's line.
func (e Escalation) limitedLine() string {
	if e.Subject == string(cost.RefusalPoisoned) {
		return fmt.Sprintf("rotor: %s %s %s - %s's session broke after the usage limit, and so did its replacement's; "+
			"rotor left it as it is - see rotor job log %s", e.Event, e.Subject, e.Job, e.Agent, e.Job)
	}
	if e.Subject == string(cost.RefusalAuth) {
		return fmt.Sprintf("rotor: %s %s - Claude Code's login expired and no agent starts: log in with claude, then "+
			"`rotor resume` - see rotor limit", e.Event, e.Subject)
	}
	what := e.Subject
	if e.RateLimitType != "" {
		what += " (" + e.RateLimitType + ")"
	}
	return fmt.Sprintf("rotor: %s %s - the account hit its usage limit; no agent starts until %s, then rotor resumes "+
		"the interrupted ones - see rotor limit", e.Event, what, e.Lifts.Local().Format("2006-01-02 15:04"))
}

// goalLine is a goal escalation's line: "rotor: goal-<event> <slug> <reason> - see ...".
func (e Escalation) goalLine() string {
	what := e.Subject
	if r := strings.Join(strings.Fields(e.Reason), " "); r != "" {
		what += " " + r
	}
	see := "see rotor goal status " + e.Subject
	if e.Event == GoalConfirm {
		see = "a person accepts it with rotor goal accept " + e.Subject + " - " + see
	}
	return fmt.Sprintf("rotor: %s %s - %s", e.Event, what, see)
}

func (e Escalation) String() string { return string(e.Event) + " " + e.Subject }

// key builds an escalation's key. at is the time of the event-log transition that caused it, as
// written to the log, so it reads back the same after any restart; it tells a job that fails,
// is retried and fails again apart from the first failure. A zero at (no transition in the log,
// e.g. a hand-edited spec) still gives one stable key.
func key(ev Event, subject string, at time.Time) string {
	return string(ev) + " " + subject + " " + at.UTC().Format(time.RFC3339Nano)
}

// Detect returns the escalations the project's current state calls for, oldest first:
//
//   - failed, for each failed job, keyed by its last transition into failed; one that failed at
//     code review names the stage and the review report;
//   - job-done, for each other job that is done, keyed by its last transition into done
//     (the "<NNNNN> done" entry in the log), so one that is reopened and done again makes a new
//     key. A kind that delivers a report (a spike) names its kind and report.md, and,
//     when the report has a ## Conclusion, its kept proposal count and the conclusion on one line. A job whose tickets are all done but which is still in progress, grading or in
//     merging raises nothing. A job without frontmatter (status derived, done*) is done exactly
//     when its tickets all parsed and are all done; it is keyed by the last of their transitions
//     into done, so a ticket added later and done again makes a new key;
//   - concern, for each unresolved ticket of the concern inbox, keyed by its creation in the log;
//   - stalled, for each merging job with a stall logged since it went to merging, keyed by the
//     last such log entry;
//   - cancelled, for each merging job with checks that keep being cancelled (CancelledPrefix)
//     logged since it went to merging, keyed by the last such log entry;
//   - needs-input, for each job waiting in needs-input, keyed by its last transition into
//     needs-input, so asking again after an answer makes a new key;
//   - limited, for each raise of the account hold that tells mgmt (limit.ParseEscalation), keyed
//     by its log entry, until the hold is cleared or lowered (limit.Ended); and limited poisoned,
//     for each agent given up on because its replacement broke after the hold too
//     (limit.ParseBrickedAgain), keyed by its log entry.
//
// It is pure; Relay compares its keys with the queue to find what is new.
func Detect(store *job.Store, evs []events.Event) []Escalation {
	last := map[string]time.Time{}    // "<ticket or job> <to>" -> last transition time
	left := map[string]time.Time{}    // job -> last time it left done
	since := map[string]time.Time{}   // job -> when it last left done before its last done
	stalled := map[string]time.Time{} // job -> last stall logged in its current stay in merging
	type cancel struct {
		at           time.Time
		head, checks string
	}
	cancelled := map[string]cancel{} // job -> last cancellation logged in its current stay in merging
	type raise struct {
		e  Escalation
		at time.Time
	}
	var limited []raise // raises of the account hold that tell mgmt, since it last ended
	var bricked []raise // replacements that broke after the hold too
	for _, e := range evs {
		if a, ok := limit.ParseBrickedAgain(e.Detail); ok && e.Ticket != "" && e.Actor == string(ticket.Rotor) {
			s := string(cost.RefusalPoisoned)
			bricked = append(bricked, raise{Escalation{Key: key(Limited, s+" "+e.Ticket, e.TS), Event: Limited, Subject: s,
				Job: e.Ticket, Agent: a}, e.TS})
		}
		if e.Ticket == "" {
			if l, ok := limit.ParseEscalation(e.Detail); ok && e.Actor == string(ticket.Rotor) {
				s := string(l.Kind)
				limited = append(limited, raise{Escalation{Key: key(Limited, s+" "+l.RateLimitType, e.TS), Event: Limited, Subject: s,
					RateLimitType: l.RateLimitType, Lifts: l.Lifts}, e.TS})
			} else if limit.Ended(e.Detail) {
				limited = nil
			}
		}
		if e.To == string(ticket.Failed) || e.To == string(ticket.Done) || e.To == string(ticket.NeedsInput) || (e.From == "" && e.To == string(ticket.Draft)) {
			last[e.Ticket+" "+e.To] = e.TS
		}
		if e.From == string(ticket.Done) {
			left[e.Ticket] = e.TS
		}
		if e.To == string(ticket.Done) {
			since[e.Ticket] = left[e.Ticket]
		}
		switch {
		case e.From == string(ticket.Merging) && e.To == string(ticket.Merging) && strings.HasPrefix(e.Detail, StallPrefix):
			stalled[e.Ticket] = e.TS
		case e.From == string(ticket.Merging) && e.To == string(ticket.Merging) && strings.HasPrefix(e.Detail, CancelledPrefix):
			if head, checks, ok := parseCancelled(e.Detail); ok {
				cancelled[e.Ticket] = cancel{e.TS, head, checks}
			}
		case e.To == string(ticket.Merging):
			delete(stalled, e.Ticket)
			if e.From != string(ticket.Merging) {
				delete(cancelled, e.Ticket)
			}
		}
	}
	type found struct {
		Escalation
		at time.Time
	}
	var out []found
	for _, f := range store.Jobs {
		if job.IsInbox(f) {
			// The inbox is never done: each open concern is told to mgmt.
			for _, t := range f.Tickets {
				if t.Status != ticket.Done {
					at := last[t.ID.String()+" "+string(ticket.Draft)]
					s := t.ID.String()
					out = append(out, found{Escalation{Key: key(Concern, s, at), Event: Concern, Subject: s}, at})
				}
			}
			continue
		}
		if f.Status == ticket.Failed {
			at := last[f.ID()+" "+string(ticket.Failed)]
			e := Escalation{Key: key(Failed, f.ID(), at), Event: Failed, Subject: f.ID()}
			if job.FailedFrom(evs, f.Serial) == ticket.Review {
				e.Stage, e.Report = string(ticket.Review), review.ReportPath(store.Data, f.Serial)
			}
			out = append(out, found{e, at})
			continue // its failure is what mgmt needs to hear, not that its tickets are checked off
		}
		if f.Status == ticket.NeedsInput {
			at := last[f.ID()+" "+string(ticket.NeedsInput)]
			out = append(out, found{Escalation{Key: key(NeedsInput, f.ID(), at), Event: NeedsInput, Subject: f.ID()}, at})
		}
		if at, ok := stalled[f.ID()]; ok && f.Status == ticket.Merging {
			out = append(out, found{Escalation{Key: key(Stalled, f.ID(), at), Event: Stalled, Subject: f.ID()}, at})
		}
		if c, ok := cancelled[f.ID()]; ok && f.Status == ticket.Merging {
			out = append(out, found{Escalation{Key: key(Cancelled, f.ID(), c.at), Event: Cancelled, Subject: f.ID(),
				Head: c.head, Checks: c.checks}, c.at})
		}
		dir := filepath.Base(f.Dir)
		if !f.Derived {
			if f.Status == ticket.Done {
				at := last[f.ID()+" "+string(ticket.Done)]
				e := Escalation{Key: key(JobDone, dir, at), Event: JobDone, Subject: dir, Data: store.Data, rekeyed: true, since: since[f.ID()]}
				if p := f.Playbook(); p.Deliverable == job.DeliverReport {
					e.Kind, e.Report = p.Kind, job.ReportPath(f)
					if b, err := os.ReadFile(e.Report); err == nil {
						e.Conclusion = job.Conclusion(b)
					}
					// The count is of the kept proposals that parse; the rest surface in triage.
					ps, _ := proposal.LoadKept(f)
					e.Proposals = len(ps)
				}
				out = append(out, found{e, at})
			}
			continue
		}
		if len(f.Tickets) == 0 || slices.ContainsFunc(store.Problems, func(p ticket.Problem) bool {
			// A ticket that didn't parse may not be done.
			return strings.Contains(filepath.ToSlash(p.Path), "/"+home.Jobs+"/"+dir+"/")
		}) {
			continue
		}
		var at time.Time
		done := true
		for _, t := range f.Tickets {
			if t.Status != ticket.Done {
				done = false
				break
			}
			if ts := last[t.ID.String()+" "+string(ticket.Done)]; ts.After(at) {
				at = ts
			}
		}
		if done {
			out = append(out, found{Escalation{Key: key(JobDone, dir, at), Event: JobDone, Subject: dir, Data: store.Data}, at})
		}
	}
	for _, r := range append(limited, bricked...) {
		out = append(out, found{r.e, r.at})
	}
	slices.SortStableFunc(out, func(a, b found) int { return a.at.Compare(b.at) })
	res := make([]Escalation, len(out))
	for i, f := range out {
		res[i] = f.Escalation
	}
	return res
}

// State is where a queued escalation stands.
type State string

// Queue states. An escalation is queued once, then ends delivered or dropped.
const (
	Queued    State = "queued"
	Delivered State = "delivered"
	// Dropped: the state that caused it went away before mgmt was free (the job was retried,
	// or got a new ticket, or the concern was resolved).
	Dropped State = "dropped"
)

// Record is one line of the queue file.
type Record struct {
	TS time.Time `json:"ts"`
	Escalation
	State State `json:"state"`
	// Detail says where it was delivered, or why it was dropped.
	Detail string `json:"detail,omitempty"`
}

// Pending is a queued escalation that hasn't been delivered or dropped.
type Pending struct {
	Escalation
	Queued time.Time
}

// Read returns every record in root's queue, oldest first. A missing queue is empty.
func Read(data string) ([]Record, error) {
	f, err := os.Open(Path(data))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out []Record
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for n := 1; sc.Scan(); n++ {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var r Record
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", File, n, err)
		}
		out = append(out, r)
	}
	return out, sc.Err()
}

// Append writes r as one line to root's queue, creating it if needed. A zero TS is set to now.
func Append(data string, r Record) error {
	if r.TS.IsZero() {
		r.TS = time.Now().UTC()
	}
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	path := Path(data)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// PendingOf returns the escalations recs queue and don't end, in queue order.
func PendingOf(recs []Record) []Pending {
	var out []Pending
	ended := map[string]bool{}
	for _, r := range recs {
		if r.State == Delivered || r.State == Dropped {
			ended[r.Key] = true
		}
	}
	seen := map[string]bool{}
	for _, r := range recs {
		if r.State == Queued && !ended[r.Key] && !seen[r.Key] {
			seen[r.Key] = true
			out = append(out, Pending{Escalation: r.Escalation, Queued: r.TS})
		}
	}
	return out
}

// ReadPending returns root's pending escalations, oldest first (the board shows them).
func ReadPending(data string) ([]Pending, error) {
	recs, err := Read(data)
	if err != nil {
		return nil, err
	}
	return PendingOf(recs), nil
}
