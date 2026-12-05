package tui

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/ticket"
)

// phaseOrder is the order a job card counts its graders' phases in.
var phaseOrder = []hc.Phase{hc.PhaseWorking, hc.PhaseBooting, hc.PhaseBlocked, hc.PhaseIdle, hc.PhaseError, hc.PhaseExited, hc.PhaseUnknown}

// jobTitle is a job's title as the job view heads it: its serial and title, and its kind when it
// has one.
func jobTitle(f *job.Job) string {
	title := f.ID() + " " + f.Title()
	if f.Kind != "" {
		title += " (" + f.Kind + ")"
	}
	return title
}

// kindSuffix is the kind a card and the detail pane name after the title: "" for a feature.
func kindSuffix(f *job.Job) string {
	if k := f.Playbook().Kind; k != job.KindFeature {
		return k
	}
	return ""
}

// jobCard renders a job for a column w cells wide: its serial and title, then its ticket
// progress, age and state.
func (m *Model) jobCard(f *job.Job, w int) []string {
	lines, _ := m.jobCardHits(f, w)
	return lines
}

// jobCardHits is jobCard with each line's hits: the card, and on the second line each blocker
// and held id and the PR status.
//
//	00034  Per-job cost digest at reap, and rotor stats
//	●○○ 1/3 · 4h · ⧗ blocked by 00033
func (m *Model) jobCardHits(f *job.Job, w int) ([]string, [][]hit) {
	id := ticket.JobID(f.Serial)
	sel := id == m.sel
	card := []hit{{x0: 0, x1: w, t: target{kind: hitCard, id: id}}}

	title := stText.Render(f.ID() + "  " + f.Title())
	if k := kindSuffix(f); k != "" {
		title += stDim.Render(" · " + k)
	}

	st, refs := m.cardState(f)
	meta, x0 := m.cardMeta(f, ansi.StringWidth(st), w-1)
	stateHits := slices.Clone(card)
	for _, r := range refs {
		if x1 := min(1+x0+r.x1, w); 1+x0+r.x0 < x1 {
			stateHits = append(stateHits, hit{x0: 1 + x0 + r.x0, x1: x1, t: r.t})
		}
	}
	meta += st
	lines := []string{cardLine(title, w, sel), cardLine(meta, w, sel)}
	return lines, [][]hit{card, stateHits}
}

// cardMeta is what a card's second line shows before its state, in room cells with the state
// stateW wide after it, and the state's offset in the line. It is the ticket progress, age and
// try; when the state wouldn't fit it drops the try, then the progress dots, then the age.
func (m *Model) cardMeta(f *job.Job, stateW, room int) (string, int) {
	id := ticket.JobID(f.Serial)
	var dots, count, ago, try string
	if p := progress(f); p != "" {
		count = fmt.Sprintf("%d/%d", f.DoneTickets(), len(f.Tickets))
		dots = p
	}
	if since, ok := m.files.Since[id]; ok {
		ago = age(m.now.Sub(since))
	}
	if f.Attempts > 0 {
		try = fmt.Sprintf("try %d", f.Attempts)
	}
	var meta string
	for _, parts := range [][]string{{dots, ago, try}, {dots, ago}, {count, ago}, {count}, nil} {
		var keep []string
		for _, p := range parts {
			if p != "" {
				keep = append(keep, p)
			}
		}
		meta = strings.Join(keep, " · ")
		if meta != "" && stateW > 0 {
			meta += " · "
		}
		if ansi.StringWidth(meta)+stateW <= room {
			break
		}
	}
	return stDim.Render(meta), ansi.StringWidth(meta)
}

// cardLine lays out one line of a card w cells wide: a one-cell mark, then text. A selected
// card's line has the accent bar and the surface background.
func cardLine(text string, w int, sel bool) string {
	if !sel {
		return " " + fit(text, w-1)
	}
	return stCursor.Render("▌") + onSurface(fit(text, w-1))
}

// onSurface paints s on the theme's surface, through any styles inside it.
func onSurface(s string) string {
	pre, _, _ := strings.Cut(stSurface.Render("x"), "x")
	if pre == "" {
		return s
	}
	for _, reset := range []string{"\x1b[m", "\x1b[0m"} {
		s = strings.ReplaceAll(s, reset, reset+pre)
	}
	return pre + s + "\x1b[m"
}

// maxDots is the most tickets progress draws as dots; more show only the count.
const maxDots = 10

// progress is a job's ticket progress, "●●○ 2/3": a dot per ticket, done first, then the count.
// It is "" for a job with no tickets.
func progress(f *job.Job) string {
	n := len(f.Tickets)
	if n == 0 {
		return ""
	}
	done := f.DoneTickets()
	count := fmt.Sprintf("%d/%d", done, n)
	if n > maxDots {
		return count
	}
	return strings.Repeat("●", done) + strings.Repeat("○", n-done) + " " + count
}

// The state glyphs a card and the detail pane lead a job's state with.
const (
	glyphWorking = "●"
	glyphInput   = "◆"
	glyphBlocked = "⧗"
	glyphHeld    = "⚠"
	glyphFailed  = "✗"
	glyphDone    = "✓"
	glyphIdle    = "○"
)

// cardState is the one state a card shows, a glyph and a short phrase, with the hits on the
// ids and PR in it (x relative to its start): failed, held, blocked by, needs input, the PR's
// status, the graders', else the worker's.
func (m *Model) cardState(f *job.Job) (string, []hit) {
	id := ticket.JobID(f.Serial)
	refs := func(x0 int, ids []ticket.ID) []hit {
		var out []hit
		for _, r := range ids {
			x1 := x0 + ansi.StringWidth(r.String())
			out = append(out, hit{x0: x0, x1: x1, t: target{kind: hitRef, id: r}})
			x0 = x1 + 1
		}
		return out
	}
	if f.Status == ticket.Failed {
		return stErrText.Render(glyphFailed + " failed"), nil
	}
	if h := m.heldLine(f); h != "" {
		var on []ticket.ID
		if wt, _ := m.held(f); wt.Kind == reconcile.WaitOverlap {
			on = wt.On
		}
		return h, refs(ansi.StringWidth(glyphHeld+" held: touches overlap "), on)
	}
	if b := m.jobBlockers(f); b != "" {
		var ids []ticket.ID
		for s := range strings.FieldsSeq(b) {
			if n, err := job.ParseSerial(s); err == nil {
				ids = append(ids, ticket.JobID(n))
			}
		}
		prefix := glyphBlocked + " blocked by "
		return stWarn.Render(prefix + b), refs(ansi.StringWidth(prefix), ids)
	}
	term, hasWorker := m.jobWorker(f)
	if f.Status == ticket.NeedsInput || hasWorker && term.LiveState().Phase == hc.PhaseBlocked {
		return stWarn.Render(glyphInput + " needs input"), nil
	}
	if p := m.prLine(f); p != "" {
		text := stErrText.Render(glyphFailed+" ") + p
		if s, ok := m.prSnapshot(f); ok && s.Bounced == "" {
			tone := review.Status(s).Tone
			text = toneStyles[tone].Render(toneGlyph(tone)+" ") + p
		}
		return text, []hit{{x0: 0, x1: ansi.StringWidth(text), t: target{kind: hitPR, id: id}}}
	}
	if f.Status == ticket.Grading {
		if gs := m.jobGraders(f); len(gs) > 0 {
			return stInfo.Render(glyphWorking) + " graders " + phaseCounts(gs), nil
		}
	}
	if hasWorker {
		ls := term.LiveState()
		return phaseStyle(ls.Phase).Render(phaseGlyph(ls.Phase)) + " " + phase(ls), nil
	}
	if active(f.Status) && m.core == coreUp {
		return stErrText.Render(glyphFailed + " no worker"), nil
	}
	return "", nil
}

// phaseGlyph is the glyph for an agent in phase p.
func phaseGlyph(p hc.Phase) string {
	switch p {
	case hc.PhaseWorking:
		return glyphWorking
	case hc.PhaseBlocked:
		return glyphInput
	case hc.PhaseError, hc.PhaseExited, hc.PhaseUnknown:
		return glyphFailed
	}
	return glyphIdle
}

// phaseStyle is phase p's style, or muted for one without.
func phaseStyle(p hc.Phase) lipgloss.Style {
	if st, ok := phaseStyles[p]; ok {
		return st
	}
	return stDim
}

// toneGlyph is the glyph for a PR status of tone t.
func toneGlyph(t review.Tone) string {
	switch t {
	case review.ToneGood:
		return glyphDone
	case review.ToneWaiting:
		return glyphInput
	case review.ToneBad:
		return glyphFailed
	}
	return glyphWorking
}

// checkItem renders one ticket of a job's checklist: done or to do, its number and title.
func checkItem(t *ticket.Ticket) string {
	text := fmt.Sprintf("%02d %s", t.ID.Number, t.Title)
	if t.Status == ticket.Done {
		return phaseStyles[hc.PhaseIdle].Render("✓") + " " + stDim.Render(text)
	}
	return "○ " + text
}

// phaseCounts summarises terminals by phase: "2 working 1 idle".
func phaseCounts(terms []hc.Terminal) string {
	n := map[hc.Phase]int{}
	for _, t := range terms {
		n[t.LiveState().Phase]++
	}
	var out []string
	for _, p := range phaseOrder {
		if n[p] > 0 {
			out = append(out, phaseStyles[p].Render(fmt.Sprintf("%d %s", n[p], p)))
		}
	}
	return strings.Join(out, " ")
}

// jobBlockers lists the jobs blocking f that aren't done.
func (m *Model) jobBlockers(f *job.Job) string {
	var out []string
	for _, b := range f.BlockedBy {
		if bf := m.files.Jobs[b]; bf == nil || bf.Status != ticket.Done {
			out = append(out, job.FormatSerial(b))
		}
	}
	return strings.Join(out, " ")
}

// jobInfo is the detail pane's text about f: the facts (status, worker, branch, blockers, PR),
// then the sections (question and answer, the tickets with their verdicts, recent events).
func (m *Model) jobInfo(f *job.Job) (facts, sections []string) {
	sep := stDim.Render(" · ")
	id := ticket.JobID(f.Serial)
	head := []string{stBold.Render(string(f.Status))}
	if since, ok := m.files.Since[id]; ok {
		head = append(head, age(m.now.Sub(since)))
	}
	attempts := fmt.Sprintf("try %d", f.Attempts)
	if m.opts.MaxAttempts > 0 {
		attempts += fmt.Sprintf("/%d", m.opts.MaxAttempts)
	}
	head = append(head, attempts, stJob.Render(fmt.Sprintf("%d/%d tickets done", f.DoneTickets(), len(f.Tickets))))
	facts = []string{strings.Join(head, sep)}

	worker := "worker: none"
	if term, ok := m.jobWorker(f); ok {
		worker = "worker " + term.Address
		if term.Name != "" {
			worker += " " + stDim.Render(term.Name)
		}
		worker += sep + phase(term.LiveState())
	} else if f.Worker != "" {
		worker = "worker " + f.Worker + sep + stDim.Render("not seen")
	}
	if gs := m.jobGraders(f); len(gs) > 0 {
		worker += sep + "graders " + phaseCounts(gs)
	}
	facts = append(facts, worker)

	var refs []string
	if f.Branch != "" {
		refs = append(refs, "branch "+f.Branch)
	}
	if _, ok := m.prSnapshot(f); f.PR != "" && !ok {
		refs = append(refs, "pr "+f.PR)
	}
	if len(refs) > 0 {
		facts = append(facts, strings.Join(refs, sep))
	}
	if len(f.BlockedBy) > 0 && m.jobBlockers(f) != "" {
		facts = append(facts, stBlocker.Render("blocked by"))
		for _, b := range f.BlockedBy {
			bf := m.files.Jobs[b]
			switch {
			case bf == nil:
				facts = append(facts, "  "+stBlocker.Render(job.FormatSerial(b)+" missing"))
			case bf.Status != ticket.Done:
				facts = append(facts, "  "+stBlocker.Render(fmt.Sprintf("%s %s %s", bf.ID(), bf.Status, bf.Title())))
			}
		}
	}

	facts = append(facts, m.heldInfo(f)...)
	facts = append(facts, m.prInfo(f)...)

	sections = m.jobQA(f)
	if v, ok := m.files.Verdicts[id]; ok {
		sections = append(sections, stBold.Render("verdict")+stDim.Render(" · ")+v.Verdict+
			stDim.Render(fmt.Sprintf(" (%d/%d met)", v.Met(), len(v.Criteria))))
		for _, c := range v.Criteria {
			if !c.Met {
				sections = append(sections, "      "+stErrText.Render("✗")+" "+firstLine(c.Text))
			}
		}
	}
	sections = append(sections, stBold.Render("tickets"))
	for _, t := range f.Tickets {
		line := "  " + checkItem(t)
		if v, ok := m.files.Verdicts[t.ID]; ok {
			line += stDim.Render(" · ") + v.Verdict + stDim.Render(fmt.Sprintf(" (%d/%d met)", v.Met(), len(v.Criteria)))
			sections = append(sections, line)
			for _, c := range v.Criteria {
				if !c.Met {
					sections = append(sections, "      "+stErrText.Render("✗")+" "+firstLine(c.Text))
				}
			}
			continue
		}
		sections = append(sections, line)
	}
	sections = append(sections, m.eventLines(id, 5, true)...)
	return facts, sections
}

// jobQA is the job's question and its answer, from the spec or the ticket it was asked
// on: the open question if there is one, else the last one answered.
func (m *Model) jobQA(f *job.Job) []string {
	q, on := f.Question()
	body, where := f.Body, ""
	switch {
	case on != nil:
		body, where = on.Body, on.ID.String()
	case q == "":
		// No open question: the last one recorded, in the spec, else in a ticket.
		for i := len(f.Tickets) - 1; i >= 0 && section(body, job.QuestionHeading) == ""; i-- {
			body, where = f.Tickets[i].Body, f.Tickets[i].ID.String()
		}
	}
	var out []string
	for _, sec := range []string{job.QuestionHeading, job.AnswerHeading} {
		text := section(body, sec)
		if text == "" {
			continue
		}
		head := stBold.Render(strings.ToLower(sec))
		if sec == job.QuestionHeading && where != "" {
			head += stDim.Render(" on " + where)
		}
		out = append(out, head)
		out = append(out, indent(text, 3)...)
	}
	return out
}
