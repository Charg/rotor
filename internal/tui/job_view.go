package tui

import (
	"fmt"
	"net/url"
	"path"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/board"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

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
	if f.Status == ticket.Superseded {
		title = stStruck.Render(f.ID() + "  " + f.Title())
	}
	if k := kindSuffix(f); k != "" {
		title += stDim.Render(" · " + k)
	}

	st, refs := m.cardState(f)
	if b := m.previewBadge(f); b != "" {
		if st != "" {
			b = stDim.Render(" · ") + b
		}
		st += b
	}
	meta, x0 := m.cardMeta(f, ansi.StringWidth(st), w-2)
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
// stateW wide after it, and the state's offset in the line. It is the job's repo (in a project of
// several repos), its tracker refs (cardRefs), ticket progress, age and try; when the state wouldn't
// fit it drops the try, then the progress dots, then the age, then the progress, then the refs,
// then the repo.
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
	repo, refs := m.jobRepo(f), cardRefs(f)
	var gtag string
	if f.Goal != "" && m.goalFilter == "" {
		gtag = stDim.Render(glyphGoal + " " + f.Goal)
	}
	var meta string
	for _, parts := range [][]string{
		{repo, gtag, refs, dots, ago, try}, {repo, gtag, refs, dots, ago}, {repo, gtag, refs, count, ago}, {repo, gtag, refs, count},
		{repo, gtag, refs}, {repo, gtag}, {repo}, nil,
	} {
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

// cardRefs is how a card names f's tracker refs: the first (a closes entry before refs), a URL by
// its last path segment, then "+<n>" for the rest; "" with none.
func cardRefs(f *job.Job) string {
	refs := f.TrackerRefs()
	if len(refs) == 0 {
		return ""
	}
	s := refLabel(refs[0].Ref)
	if len(refs) > 1 {
		s += fmt.Sprintf(" +%d", len(refs)-1)
	}
	return s
}

// refLabel is a ref shortened for a card: a key as it is, a URL by its last path segment (its host
// when the path is empty).
func refLabel(ref string) string {
	if !job.IsRefURL(ref) {
		return ref
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	if seg := path.Base(strings.TrimRight(u.Path, "/")); seg != "" && seg != "." && seg != "/" {
		return seg
	}
	return u.Host
}

// cardLine lays out one line of a card w cells wide: text with a cell of padding on each side. A
// selected card's lines are a block on the surface background, padding and all.
func cardLine(text string, w int, sel bool) string {
	line := " " + fit(text, w-2) + " "
	if !sel {
		return line
	}
	return onSurface(line)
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

// lineGlyphs lead a state line by its kind: a PR's or auto-accept's comes from its tone
// (toneGlyph), a worker's from its phase, and a superseded job and a conclusion have none.
var lineGlyphs = map[board.LineKind]string{
	board.LineFailed:       glyphFailed,
	board.LineHeld:         glyphHeld,
	board.LineBlocked:      glyphBlocked,
	board.LineMergeWaiting: glyphBlocked,
	board.LineNeedsInput:   glyphInput,
	board.LineReviewing:    glyphWorking,
	board.LineJudging:      glyphWorking,
	board.LineSentBack:     glyphInput,
	board.LineGrading:      glyphWorking,
	board.LineNoWorker:     glyphFailed,
}

// cardState is the one state a card shows (board.State.Line), a glyph and a short phrase, with the
// hits on the ids and PR in it (x relative to its start).
func (m *Model) cardState(f *job.Job) (string, []hit) {
	l := m.state().Line(f)
	text := m.stateText(f, l)
	plain := ansi.Strip(text)
	if l.Kind == board.LinePR {
		return text, []hit{{x0: 0, x1: ansi.StringWidth(plain), t: target{kind: hitPR, id: cardID(f)}}}
	}
	var hits []hit
	at := 0
	for _, id := range l.Refs {
		i := strings.Index(plain[at:], id.String())
		if i < 0 {
			break
		}
		x0 := ansi.StringWidth(plain[:at+i])
		at += i + len(id.String())
		hits = append(hits, hit{x0: x0, x1: ansi.StringWidth(plain[:at]), t: target{kind: hitRef, id: id}})
	}
	return text, hits
}

// stateText draws job f's state line l in its tone.
func (m *Model) stateText(f *job.Job, l board.Line) string {
	st, glyph := toneStyles[l.Tone], lineGlyphs[l.Kind]
	switch l.Kind {
	case board.LinePR:
		glyph = toneGlyph(l.Tone)
		if l.Stale {
			return st.Render(glyph+" ") + stDim.Render(l.String())
		}
		return st.Render(glyph+" ") + st.Render(l.Text)
	case board.LineWorker:
		term, _ := m.state().Worker(f)
		ls := term.LiveState()
		return phaseStyle(ls.Phase).Render(phaseGlyph(ls.Phase)) + " " + phase(ls)
	case board.LineGrading:
		return st.Render(glyph) + " graders " + phaseCounts(m.state().Graders(f))
	case board.LineAutoAccept:
		glyph = toneGlyph(l.Tone)
	}
	if l.Stale {
		return stDim.Render(glyph + " " + l.String())
	}
	var out string
	switch {
	case l.Kind == board.LineReviewing:
		out = st.Render(glyph) + " " + l.Text
	case glyph == "":
		out = st.Render(l.Text)
	default:
		out = st.Render(glyph + " " + l.Text)
	}
	if l.Note != "" {
		out += stDim.Render(" (" + l.Note + ")")
	}
	if l.Wait != "" {
		out += stDim.Render(" · ") + stHeld.Render(glyphHeld+" "+l.Wait)
	}
	return out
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

// toneStyles colour what internal/board says by its tone (applyTheme): good as an idle agent, working
// as a working one, waiting as held work, warn and bad as a warning and an error.
var toneStyles map[board.Tone]lipgloss.Style

// toneGlyph is the glyph for a PR status of tone t.
func toneGlyph(t board.Tone) string {
	switch t {
	case board.ToneGood:
		return glyphDone
	case board.ToneWaiting:
		return glyphInput
	case board.ToneBad:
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
	var out []string
	for _, c := range board.Phases(terms) {
		out = append(out, phaseStyles[c.Phase].Render(c.String()))
	}
	return strings.Join(out, " ")
}

// job is the job with serial n, nil when there is none: the getter for job.Resolved.
func (m *Model) job(n int) *job.Job { return m.files.Jobs[n] }

// supersededText lists the jobs that replace superseded job f: "00119, 00120".
func supersededText(f *job.Job) string { return job.SerialsText(f.SupersededBy) }

// mergesAfterLines list f's merges_after, each job with its status and title: the expanded
// pane's and the job view's.
func (m *Model) mergesAfterLines(f *job.Job) []string {
	var out []string
	for _, n := range f.MergesAfter {
		d := m.files.Jobs[n]
		switch {
		case d == nil:
			out = append(out, stErrText.Render(job.FormatSerial(n)+" missing"))
		case d.Status == ticket.Done:
			out = append(out, stDim.Render(fmt.Sprintf("%s %s %s", d.ID(), d.Status, d.Title())))
		case d.Status == ticket.Superseded:
			st := stDim
			if !job.Resolved(n, m.job) {
				st = stText
			}
			out = append(out, st.Render(fmt.Sprintf("%s %s by %s %s", d.ID(), d.Status, supersededText(d), d.Title())))
		case d.Status == ticket.Failed:
			out = append(out, stErrText.Render(fmt.Sprintf("%s %s %s", d.ID(), d.Status, d.Title())))
		default:
			out = append(out, fmt.Sprintf("%s %s %s", d.ID(), d.Status, d.Title()))
		}
	}
	return out
}

// jobFacts are the job view's facts about f: status, worker, branch, blockers, hold and PR.
func (m *Model) jobFacts(f *job.Job) (facts []string) {
	sep := stDim.Render(" · ")
	id := ticket.JobID(f.Serial)
	head := []string{stBold.Render(string(f.Status))}
	if since, ok := m.files.Since[id]; ok {
		head = append(head, age(m.now.Sub(since)))
	}
	attempts := fmt.Sprintf("try %d", f.Attempts)
	if limit := m.maxAttempts(f); limit > 0 {
		attempts += fmt.Sprintf("/%d", limit)
	}
	head = append(head, attempts, stJob.Render(fmt.Sprintf("%d/%d tickets done", f.DoneTickets(), len(f.Tickets))))
	facts = []string{strings.Join(head, sep)}

	worker := "worker: none"
	if term, ok := m.state().Worker(f); ok {
		worker = "worker " + term.Address
		if term.Name != "" {
			worker += " " + stDim.Render(term.Name)
		}
		worker += sep + phase(term.LiveState())
	} else if f.Worker != "" {
		worker = "worker " + f.Worker + sep + stDim.Render("not seen")
	}
	if gs := m.state().Graders(f); len(gs) > 0 {
		worker += sep + "graders " + phaseCounts(gs)
	}
	facts = append(facts, worker)

	var refs []string
	if r := m.jobRepo(f); r != "" {
		refs = append(refs, "repo "+r)
	}
	if f.Branch != "" {
		refs = append(refs, "branch "+f.Branch)
	}
	if _, ok := m.files.PRs[f.Serial]; f.PR != "" && !ok {
		refs = append(refs, "pr "+f.PR)
	}
	for _, r := range f.TrackerRefs() {
		refs = append(refs, r.Field+" "+r.Ref)
	}
	if len(refs) > 0 {
		facts = append(facts, strings.Join(refs, sep))
	}
	if len(m.state().Blockers(f)) > 0 {
		facts = append(facts, stBlocker.Render("blocked by"))
		for _, b := range f.BlockedBy {
			if job.Resolved(b, m.job) {
				continue
			}
			bf := m.files.Jobs[b]
			switch {
			case bf == nil:
				facts = append(facts, "  "+stBlocker.Render(job.FormatSerial(b)+" missing"))
			case bf.Status == ticket.Superseded:
				facts = append(facts, "  "+stBlocker.Render(fmt.Sprintf("%s superseded by %s %s", bf.ID(), supersededText(bf), bf.Title())))
			default:
				facts = append(facts, "  "+stBlocker.Render(fmt.Sprintf("%s %s %s", bf.ID(), bf.Status, bf.Title())))
			}
		}
	}

	if len(f.MergesAfter) > 0 {
		facts = append(facts, stBold.Render("merges after"))
		for _, l := range m.mergesAfterLines(f) {
			facts = append(facts, "  "+l)
		}
	}

	facts = append(facts, m.heldInfo(f)...)
	facts = append(facts, m.prInfo(f)...)

	return facts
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
