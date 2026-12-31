package job

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/ticket"
)

// TrailerKey is the git trailer that ties a commit on a job branch to one of its tickets:
// "Rotor-Ticket: <NNNNN>/<NN>".
const TrailerKey = "Rotor-Ticket"

// ResultPath returns where a job's worker writes its result: <data>/state/results/<NNNNN>.md.
func ResultPath(data string, serial int) string {
	return filepath.Join(data, home.State, "results", FormatSerial(serial)+".md")
}

// ReportPath returns where a done spike's report is kept: report.md in its spec directory, in the
// main checkout.
func ReportPath(f *Job) string { return filepath.Join(f.Dir, "report.md") }

// KeepReport copies job f's result file (ResultPath) to its ReportPath, replacing any earlier
// report. Grading calls it within the move of a spike from grading to done.
func KeepReport(data string, f *Job) error {
	b, err := os.ReadFile(ResultPath(data, f.Serial))
	if err != nil {
		return fmt.Errorf("keep the report: %w", err)
	}
	return ticket.WriteAtomic(ReportPath(f), b)
}

// ConclusionHeading is the result section a spike's worker sums up its answer in, one or two
// lines; rotor job submit refuses a spike without it.
const ConclusionHeading = "Conclusion"

// Conclusion returns the text of result's "## Conclusion" section (a spike's result or kept
// report), trimmed, or "" when it has none. Fenced code is skipped.
func Conclusion(result []byte) string { return sectionText(result, ConclusionHeading) }

// sectionText returns the trimmed text of body's first "## heading" section, up to the next "## "
// or "# " heading, skipping fenced code; "" when there is none.
func sectionText(body []byte, heading string) string {
	var lines []string
	in, found, fenced := false, false, false
	for line := range strings.SplitSeq(string(body), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
		}
		if !fenced && (strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "# ")) {
			if in {
				break
			}
			if strings.HasPrefix(line, "## ") && strings.TrimSpace(strings.TrimPrefix(line, "## ")) == heading && !found {
				in, found = true, true
				continue
			}
		}
		if in {
			lines = append(lines, line)
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// PrototypesPath returns where a done spike's prototypes are kept: prototypes/ in its spec
// directory, next to its ReportPath, in the main checkout.
func PrototypesPath(f *Job) string { return filepath.Join(f.Dir, "prototypes") }

// KeepPrototypes writes the files at paths (repository-relative, slash-separated), with the
// content read returns for each, under PrototypesPath(f), replacing any earlier prototypes. With
// no paths it leaves no prototypes directory. On an error the earlier prototypes stay. Grading
// calls it, after KeepReport, within the move of a spike from grading to done.
func KeepPrototypes(f *Job, paths []string, read func(path string) ([]byte, error)) error {
	dest := PrototypesPath(f)
	if len(paths) == 0 {
		if err := os.RemoveAll(dest); err != nil {
			return fmt.Errorf("keep the prototypes: %w", err)
		}
		return nil
	}
	tmp, err := os.MkdirTemp(f.Dir, ".prototypes-*")
	if err != nil {
		return fmt.Errorf("keep the prototypes: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	for _, p := range paths {
		rel := filepath.FromSlash(p)
		if !filepath.IsLocal(rel) {
			return fmt.Errorf("keep the prototypes: %q is not a path inside the repository", p)
		}
		data, err := read(p)
		if err != nil {
			return fmt.Errorf("keep the prototype %s: %w", p, err)
		}
		path := filepath.Join(tmp, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("keep the prototypes: %w", err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return fmt.Errorf("keep the prototypes: %w", err)
		}
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return fmt.Errorf("keep the prototypes: %w", err)
	}
	if err := os.RemoveAll(dest); err != nil {
		return fmt.Errorf("keep the prototypes: %w", err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		return fmt.Errorf("keep the prototypes: %w", err)
	}
	return nil
}

// Touches returns the paths the job declares it changes: the spec's touches (SpecTouches) when
// it has no tickets, else the union of its tickets' touches, in ticket order without repeats.
func (f *Job) Touches() []string {
	if len(f.Tickets) == 0 {
		return slices.Clone(f.SpecTouches)
	}
	var out []string
	for _, t := range f.Tickets {
		for _, g := range t.Touches {
			if !slices.Contains(out, g) {
				out = append(out, g)
			}
		}
	}
	return out
}

// Ticket returns the job's ticket number n, or nil.
func (f *Job) Ticket(n int) *ticket.Ticket {
	for _, t := range f.Tickets {
		if t.ID.Number == n {
			return t
		}
	}
	return nil
}

// Ordered returns the job's tickets that are not done, in blocked_by order: a ticket comes after
// the tickets of this job it is blocked by, and otherwise by number. Blockers outside the
// job, missing or done are ignored; tickets caught in a cycle follow in number order.
func (f *Job) Ordered() []*ticket.Ticket {
	var todo []*ticket.Ticket
	for _, t := range f.Tickets {
		if t.Status != ticket.Done {
			todo = append(todo, t)
		}
	}
	slices.SortStableFunc(todo, func(a, b *ticket.Ticket) int { return a.ID.Number - b.ID.Number })
	placed := map[ticket.ID]bool{}
	pending := func(b ticket.ID) bool {
		return !placed[b] && slices.ContainsFunc(todo, func(t *ticket.Ticket) bool { return t.ID == b })
	}
	out := make([]*ticket.Ticket, 0, len(todo))
	for len(out) < len(todo) {
		next := -1
		for i, t := range todo {
			if !placed[t.ID] && !slices.ContainsFunc(t.BlockedBy, pending) {
				next = i
				break
			}
		}
		if next < 0 { // a cycle: take the lowest number left
			next = slices.IndexFunc(todo, func(t *ticket.Ticket) bool { return !placed[t.ID] })
		}
		placed[todo[next].ID] = true
		out = append(out, todo[next])
	}
	return out
}

// Git runs git (gitx.Git does).
type Git interface {
	Run(ctx context.Context, dir string, args ...string) (string, error)
}

// TicketCommit returns the newest commit on branch whose Rotor-Ticket trailer names id, or "" if
// there is none. dir is any checkout of the repository.
func TicketCommit(ctx context.Context, git Git, dir, branch string, id ticket.ID) (string, error) {
	shas, err := TicketCommits(ctx, git, dir, branch, id)
	if err != nil || len(shas) == 0 {
		return "", err
	}
	return shas[0], nil
}

// TicketCommits returns every commit on branch whose Rotor-Ticket trailer names id, newest first.
// A ticket sent back for revision gains a commit per round. dir is any checkout of the repository.
func TicketCommits(ctx context.Context, git Git, dir, branch string, id ticket.ID) ([]string, error) {
	out, err := git.Run(ctx, dir, "log", "--format=%H %(trailers:key="+TrailerKey+",valueonly,separator=%x2C)",
		branch, "--")
	if err != nil {
		return nil, err
	}
	var shas []string
	for line := range strings.SplitSeq(out, "\n") {
		sha, values, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		for v := range strings.SplitSeq(values, ",") {
			if strings.TrimSpace(v) == id.String() {
				shas = append(shas, sha)
				break
			}
		}
	}
	return shas, nil
}

// TicketDone checks off ticket number n of job serial for the job's worker: it moves the
// ticket from ready to done, but only while the job is in progress and once a commit with the
// ticket's Rotor-Ticket trailer is on the job's branch. root is the main checkout (git), data the
// project's data directory.
func TicketDone(ctx context.Context, git Git, root, data string, serial, n int) (events.Event, error) {
	f, err := Find(data, serial)
	if err != nil {
		return events.Event{}, err
	}
	id := ticket.ID{Job: serial, Number: n}
	t := f.Ticket(n)
	switch {
	case t == nil:
		return events.Event{}, fmt.Errorf("job %s has no ticket %02d", f.ID(), n)
	case f.Status != ticket.InProgress:
		return events.Event{}, fmt.Errorf("job %s is %s, not %s", f.ID(), f.Status, ticket.InProgress)
	case t.Status != ticket.Ready:
		return events.Event{}, fmt.Errorf("ticket %s is %s, not %s", id, t.Status, ticket.Ready)
	case f.Branch == "":
		return events.Event{}, fmt.Errorf("job %s has no branch", f.ID())
	}
	sha, err := TicketCommit(ctx, git, root, f.Branch, id)
	if err != nil {
		return events.Event{}, fmt.Errorf("look for the ticket's commit: %w", err)
	}
	if sha == "" {
		return events.Event{}, fmt.Errorf("no commit on %s has the trailer \"%s: %s\": commit the ticket's work with it first",
			f.Branch, TrailerKey, id)
	}
	_, ev, err := ticket.Transition(data, ticket.Request{
		ID: id, From: ticket.Ready, To: ticket.Done, Actor: ticket.Worker, Detail: "commit " + sha,
	})
	return ev, err
}

// Submit moves job serial from in-progress to grading for its worker. It refuses while any of
// the job's tickets is not done or the result file is missing, and a job with no tickets
// until a commit with the bare-serial trailer "Rotor-Ticket: <NNNNN>" is on its branch. A kind that
// takes no tickets (TicketsNone, a spike) needs only the result file.
func Submit(ctx context.Context, git Git, root, data string, serial int) (events.Event, error) {
	result := ResultPath(data, serial)
	if _, err := os.Stat(result); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return events.Event{}, fmt.Errorf("write the result to %s before submitting", result)
		}
		return events.Event{}, err
	}
	_, ev, err := Transition(data, Request{
		Serial: serial, From: ticket.InProgress, To: ticket.Grading, Actor: ticket.Worker,
		Edit: func(f *Job) error {
			if f.Playbook().Tickets == TicketsNone {
				return nil
			}
			if len(f.Tickets) == 0 {
				return ticketlessCommit(ctx, git, root, f)
			}
			var open []string
			for _, t := range f.Tickets {
				if t.Status != ticket.Done {
					open = append(open, fmt.Sprintf("%02d is %s", t.ID.Number, t.Status))
				}
			}
			if len(open) > 0 {
				return fmt.Errorf("not every ticket is done: %s (run rotor ticket done <NN> after each ticket's commit)",
					strings.Join(open, ", "))
			}
			return nil
		},
	})
	return ev, err
}

// ticketlessCommit refuses a job with no tickets until a commit with its bare-serial trailer
// is on its branch.
func ticketlessCommit(ctx context.Context, git Git, root string, f *Job) error {
	if f.Branch == "" {
		return errors.New("it has no branch")
	}
	id := ticket.JobID(f.Serial)
	shas, err := TicketCommits(ctx, git, root, f.Branch, id)
	if err != nil {
		return fmt.Errorf("look for the job's commit: %w", err)
	}
	if len(shas) == 0 {
		return fmt.Errorf("it has no tickets and no commit on %s has the trailer \"%s: %s\": commit the work with it first",
			f.Branch, TrailerKey, id)
	}
	return nil
}
