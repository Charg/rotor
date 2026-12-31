package action

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/proposal"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/ticket"
)

// Event details of a proposal's changes; the event's Ticket is the proposal's ID.
const (
	ProposalClosedDetail   = "proposal closed"
	ProposalReopenedDetail = "proposal reopened"
)

// ProposalTriager refuses anyone but a person or the planner (the planner's terminal or a shaping
// session, $ROTOR_ROLE planner or shaper): mgmt, a goal director's tick, a job's worker
// ($ROTOR_JOB) and a judging agent ($ROTOR_GRADING) never triage a spike's proposals. getenv is
// os.Getenv. It is a guard against an agent closing them by mistake, not security.
func ProposalTriager(getenv func(string) string) error {
	for _, v := range []string{dispatch.EnvJob, grade.EnvGrading} {
		if getenv(v) != "" {
			return fmt.Errorf("only a person or the planner may triage proposals: $%s is set, so this is a job's agent", v)
		}
	}
	switch r := getenv(role.Env); r {
	case "", role.Planner, role.Shaper:
		return nil
	default:
		return fmt.Errorf("only a person or the planner may triage proposals: $%s is %s; ask the person or the planner", role.Env, r)
	}
}

// SpikeProposals is one done spike and its kept proposals.
type SpikeProposals struct {
	Job       *job.Job
	Proposals []*proposal.Proposal
}

// ListProposals returns the kept proposals of every done job whose kind delivers a report (a
// spike), or of spike alone when it is not 0, in serial order: the open ones, or with all the
// closed ones too. A spike with none listed is left out. A kept proposal that doesn't parse is
// reported in the error beside the rest.
func ListProposals(data string, spike int, all bool) ([]SpikeProposals, error) {
	store, err := job.Load(data)
	if err != nil {
		return nil, err
	}
	var jobs []*job.Job
	if spike != 0 {
		f := store.Get(spike)
		if f == nil {
			return nil, fmt.Errorf("no job %s", job.FormatSerial(spike))
		}
		if f.Playbook().Deliverable != job.DeliverReport {
			return nil, fmt.Errorf("job %s is a %s: only a spike has proposals", f.ID(), f.Playbook().Kind)
		}
		jobs = []*job.Job{f}
	} else {
		for _, f := range store.Jobs {
			if f.Playbook().Deliverable == job.DeliverReport && f.Status == ticket.Done {
				jobs = append(jobs, f)
			}
		}
	}
	var out []SpikeProposals
	var problems []error
	for _, f := range jobs {
		ps, err := proposal.LoadKept(f)
		if err != nil {
			problems = append(problems, fmt.Errorf("spike %s: %w", f.ID(), err))
		}
		if !all {
			ps = proposal.OpenOf(ps)
		}
		if len(ps) > 0 {
			out = append(out, SpikeProposals{Job: f, Proposals: ps})
		}
	}
	slices.SortFunc(out, func(a, b SpikeProposals) int { return a.Job.Serial - b.Job.Serial })
	return out, errors.Join(problems...)
}

// OpenProposals returns done spike f's open kept proposals; none for any other job.
func OpenProposals(f *job.Job) []*proposal.Proposal {
	if f.Playbook().Deliverable != job.DeliverReport || f.Status != ticket.Done {
		return nil
	}
	ps, _ := proposal.LoadKept(f)
	return proposal.OpenOf(ps)
}

// findProposal returns the spike and its kept proposal id.
func findProposal(data string, id proposal.ID) (*job.Job, *proposal.Proposal, error) {
	f, err := job.Find(data, id.Spike)
	if err != nil {
		return nil, nil, err
	}
	if f.Playbook().Deliverable != job.DeliverReport {
		return nil, nil, fmt.Errorf("job %s is a %s: only a spike has proposals", f.ID(), f.Playbook().Kind)
	}
	ps, err := proposal.LoadKept(f)
	p := proposal.Find(ps, id.N)
	if p == nil {
		if err != nil {
			return nil, nil, err
		}
		return nil, nil, fmt.Errorf("spike %s has no proposal %s", f.ID(), proposal.Ref(id.N))
	}
	return f, p, nil
}

// CloseProposal closes proposal id with note, its outcome (`rotor proposal close`, the board's X
// for each open one): "split into 00091 and 00092", "folded into 00088", "won't do: <reason>".
// Every job in jobs must exist; each gets origin: <id> (job.SetOrigin, its one setter) before the
// proposal closes. It logs one event per job and one for the proposal ("proposal closed: <note>").
func CloseProposal(data string, actor ticket.Actor, id proposal.ID, note string, jobs []int) (*proposal.Proposal, error) {
	note = strings.TrimSpace(note)
	if note == "" {
		return nil, errors.New("give a note: where the proposal went, e.g. \"won't do: <reason>\"")
	}
	_, p, err := findProposal(data, id)
	if err != nil {
		return nil, err
	}
	if !p.Open() {
		return nil, fmt.Errorf("proposal %s is %s, not %s", id, proposalStatus(p), proposal.Open)
	}
	jobs = union(nil, jobs)
	for _, n := range jobs {
		if _, err := job.Find(data, n); err != nil {
			return nil, fmt.Errorf("--jobs: %w", err)
		}
	}
	for _, n := range jobs {
		f, err := job.Find(data, n)
		if err != nil {
			return nil, err
		}
		if f.Origin == id.String() {
			continue
		}
		if _, _, err := job.Update(data, n, f.Status, actor, "origin: proposal "+id.String(),
			func(f *job.Job) error { f.SetOrigin(id.String()); return nil }); err != nil {
			return nil, err
		}
	}
	closed, err := proposal.Close(p.Path, note, jobs)
	if err != nil {
		return nil, err
	}
	detail := ProposalClosedDetail + ": " + note
	if len(jobs) > 0 {
		detail += " (jobs " + job.SerialsText(jobs) + ")"
	}
	return closed, logProposal(data, id, proposal.Open, proposal.Closed, actor, detail)
}

// ReopenProposal opens closed proposal id again (`rotor proposal reopen`): its outcome and jobs are
// cleared from the file and kept in the event log ("proposal reopened (was: <outcome>)"). The jobs
// it named keep their origin.
func ReopenProposal(data string, actor ticket.Actor, id proposal.ID) (*proposal.Proposal, error) {
	_, p, err := findProposal(data, id)
	if err != nil {
		return nil, err
	}
	was := p.Outcome
	opened, err := proposal.Reopen(p.Path)
	if err != nil {
		return nil, err
	}
	detail := ProposalReopenedDetail
	if was != "" {
		detail += " (was: " + was + ")"
	}
	return opened, logProposal(data, id, proposal.Closed, proposal.Open, actor, detail)
}

// DraftedPrefix starts the outcome DraftProposal closes a proposal with: "drafted as <NNNNN>".
const DraftedPrefix = "drafted as "

// DraftProposal writes a draft job from open proposal id (`rotor proposal draft`), for a proposal
// good as written: job.New (the next serial, under the ticket lock) with the proposal's kind, slug,
// title, touches, repo and body; its after becomes blocked_by on the jobs of the proposals already
// closed into exactly one job, and a note in the body names the others. Then it closes the
// proposal "drafted as <NNNNN>" into the job (CloseProposal), which sets the job's origin. repos
// are the project's repos.
func DraftProposal(data string, repos []string, actor ticket.Actor, id proposal.ID) (*job.Job, error) {
	f, p, err := findProposal(data, id)
	if err != nil {
		return nil, err
	}
	if !p.Open() {
		return nil, fmt.Errorf("proposal %s is %s, not %s", id, proposalStatus(p), proposal.Open)
	}
	ps, _ := proposal.LoadKept(f)
	var blocked []int
	var pending []string
	for _, a := range p.After {
		q := proposal.Find(ps, a)
		switch {
		case q != nil && q.Status == proposal.Closed && len(q.Jobs) == 1:
			blocked = append(blocked, q.Jobs[0])
		case q != nil:
			pending = append(pending, fmt.Sprintf("%s (%s, %s)", q.ID, q.Title, draftState(q)))
		default:
			pending = append(pending, proposal.ID{Spike: id.Spike, N: a}.String()+" (missing)")
		}
	}
	body := strings.TrimSpace(string(p.Body))
	note := fmt.Sprintf("Drafted from proposal %s of spike %s (rotor proposal draft); its report: %s.",
		id, f.ID(), job.ReportPath(f))
	if len(pending) > 0 {
		note += "\n\nIt comes after " + strings.Join(pending, "; ") +
			": add the jobs they become with `rotor job relate <NNNNN> --blocked-by <NNNNN>`."
	}
	body = string(ticket.WithSection([]byte(body), "Origin", note))
	nf, err := NewJob(data, repos, job.NewRequest{
		Kind: p.Kind, Slug: p.Slug, Title: p.Title, Repo: p.Repo, Actor: actor,
		Body: body, Touches: p.Touches, BlockedBy: blocked,
	})
	if err != nil {
		return nil, err
	}
	if _, err := CloseProposal(data, actor, id, DraftedPrefix+nf.ID(), []int{nf.Serial}); err != nil {
		return nf, fmt.Errorf("job %s drafted but proposal %s not closed: %w", nf.ID(), id, err)
	}
	return job.Find(data, nf.Serial)
}

// draftState says why a proposal's job can't be a blocked_by yet.
func draftState(p *proposal.Proposal) string {
	switch {
	case p.Status != proposal.Closed:
		return "not triaged yet"
	case len(p.Jobs) == 0:
		return "closed into no job"
	}
	return "closed into " + job.SerialsText(p.Jobs)
}

func logProposal(data string, id proposal.ID, from, to proposal.Status, actor ticket.Actor, detail string) error {
	if err := events.Append(data, events.Event{
		TS: time.Now().UTC(), Ticket: id.String(), From: string(from), To: string(to), Actor: string(actor), Detail: detail,
	}); err != nil {
		return fmt.Errorf("proposal %s written but event not logged: %w", id, err)
	}
	return nil
}

// proposalStatus is p's status for a message: "not kept" for a worker-written file.
func proposalStatus(p *proposal.Proposal) string {
	if p.Status == "" {
		return "not kept"
	}
	return string(p.Status)
}
