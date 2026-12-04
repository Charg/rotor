package tui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/ticket"
)

// phaseOrder is the order a feature card counts its graders' phases in.
var phaseOrder = []hc.Phase{hc.PhaseWorking, hc.PhaseBooting, hc.PhaseBlocked, hc.PhaseIdle, hc.PhaseError, hc.PhaseExited, hc.PhaseUnknown}

// featureTitle is a feature's card title: its serial and title, and its kind when it has one.
func featureTitle(f *feature.Feature) string {
	title := f.ID() + " " + f.Title()
	if f.Kind != "" {
		title += " (" + f.Kind + ")"
	}
	return title
}

// featureCard renders a feature for a column w cells wide: its title, its one-line state, its PR's
// status, its unfinished blockers and its tickets as a checklist.
func (m *Model) featureCard(f *feature.Feature, w int) []string {
	lines, _ := m.featureCardHits(f, w)
	return lines
}

// featureCardHits is featureCard with each line's hits: the card, each blocker and held id, the PR
// line, and each checklist row.
func (m *Model) featureCardHits(f *feature.Feature, w int) ([]string, [][]hit) {
	id := ticket.FeatureID(f.Serial)
	mark, title := " ", featureTitle(f)
	if id == m.sel {
		mark = stCursor.Render("▌")
		title = stCursor.Render(title)
	}
	card := []hit{{x0: 0, x1: w, t: target{kind: hitCard, id: id}}}
	lines := []string{mark + fit(title, w-1)}
	hits := [][]hit{card}
	// refs is the card with a hit on each id, the ids starting at cell x0 one space apart.
	refs := func(x0 int, ids []ticket.ID) []hit {
		out := slices.Clone(card)
		for _, r := range ids {
			x1 := min(x0+ansi.StringWidth(r.String()), w)
			if x0 < x1 {
				out = append(out, hit{x0: x0, x1: x1, t: target{kind: hitRef, id: r}})
			}
			x0 = x1 + 1
		}
		return out
	}
	if h := m.heldLine(f); h != "" {
		lines = append(lines, mark+fit(h, w-1))
		var on []ticket.ID
		if wt, _ := m.held(f); wt.Kind == reconcile.WaitOverlap {
			on = wt.On
		}
		hits = append(hits, refs(1+ansi.StringWidth("⏸ held: touches overlap "), on))
	}
	if s := m.featureStatus(f); s != "" {
		lines = append(lines, mark+fit(s, w-1))
		hits = append(hits, card)
	}
	if p := m.prLine(f); p != "" {
		lines = append(lines, mark+fit(p, w-1))
		hits = append(hits, append(slices.Clone(card), hit{x0: 1, x1: w, t: target{kind: hitPR, id: id}}))
	}
	if b := m.featureBlockers(f); b != "" {
		lines = append(lines, mark+fit(stBlocker.Render("blocked by "+b), w-1))
		var ids []ticket.ID
		for s := range strings.FieldsSeq(b) {
			if n, err := feature.ParseSerial(s); err == nil {
				ids = append(ids, ticket.FeatureID(n))
			}
		}
		hits = append(hits, refs(1+ansi.StringWidth("blocked by "), ids))
	}
	for i, t := range f.Tickets {
		lines = append(lines, mark+fit(" "+checkItem(t), w-1))
		hits = append(hits, []hit{{x0: 0, x1: w, t: target{kind: hitCheck, id: id, idx: i + 1}}})
	}
	return lines, hits
}

// checkItem renders one ticket of a feature's checklist: done or to do, its number and title.
func checkItem(t *ticket.Ticket) string {
	text := fmt.Sprintf("%02d %s", t.ID.Number, t.Title)
	if t.Status == ticket.Done {
		return phaseStyles[hc.PhaseIdle].Render("✓") + " " + stDim.Render(text)
	}
	return "○ " + text
}

// featureLine renders a feature as one line of the narrow layout, with its ticket progress.
func (m *Model) featureLine(f *feature.Feature, w int) string {
	mark, title := "  ", featureTitle(f)
	if ticket.FeatureID(f.Serial) == m.sel {
		mark = stCursor.Render("▌ ")
		title = stCursor.Render(title)
	}
	sep := stDim.Render(" · ")
	meta := stDim.Render(fmt.Sprintf("%d/%d done", f.DoneTickets(), len(f.Tickets)))
	if s := m.featureStatus(f); s != "" {
		meta += sep + s
	}
	if p := m.prLine(f); p != "" {
		meta += sep + p
	}
	if b := m.featureBlockers(f); b != "" {
		meta += sep + stBlocker.Render("blocked by "+b)
	}
	if h := m.heldLine(f); h != "" {
		meta += sep + h
	}
	return line(mark, title, meta, w)
}

// featureStatus is a feature's one-line state: live agent state, time in status, attempts.
func (m *Model) featureStatus(f *feature.Feature) string {
	var parts []string
	if live := m.featureLive(f); live != "" {
		parts = append(parts, live)
	}
	if since, ok := m.files.Since[ticket.FeatureID(f.Serial)]; ok {
		parts = append(parts, stDim.Render(age(m.now.Sub(since))))
	}
	if f.Attempts > 0 {
		parts = append(parts, stDim.Render(fmt.Sprintf("try %d", f.Attempts)))
	}
	return strings.Join(parts, stDim.Render(" · "))
}

// featureLive renders the agent state shown on a feature card: its graders' while grading, else
// its worker's.
func (m *Model) featureLive(f *feature.Feature) string {
	if f.Status == ticket.Grading {
		if gs := m.featureGraders(f); len(gs) > 0 {
			return "graders " + phaseCounts(gs)
		}
	}
	if term, ok := m.featureWorker(f); ok {
		return phase(term.LiveState())
	}
	if active(f.Status) && m.core == coreUp {
		return stErrText.Render("no worker")
	}
	return ""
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

// featureBlockers lists the features blocking f that aren't done.
func (m *Model) featureBlockers(f *feature.Feature) string {
	var out []string
	for _, b := range f.BlockedBy {
		if bf := m.files.Features[b]; bf == nil || bf.Status != ticket.Done {
			out = append(out, feature.FormatSerial(b))
		}
	}
	return strings.Join(out, " ")
}

// featureInfo is the detail pane's text about f: the facts (status, worker, branch, blockers, PR),
// then the sections (question and answer, the tickets with their verdicts, recent events).
func (m *Model) featureInfo(f *feature.Feature) (facts, sections []string) {
	sep := stDim.Render(" · ")
	id := ticket.FeatureID(f.Serial)
	head := []string{stBold.Render(string(f.Status))}
	if since, ok := m.files.Since[id]; ok {
		head = append(head, age(m.now.Sub(since)))
	}
	attempts := fmt.Sprintf("try %d", f.Attempts)
	if m.opts.MaxAttempts > 0 {
		attempts += fmt.Sprintf("/%d", m.opts.MaxAttempts)
	}
	head = append(head, attempts, stFeature.Render(fmt.Sprintf("%d/%d tickets done", f.DoneTickets(), len(f.Tickets))))
	facts = []string{strings.Join(head, sep)}

	worker := "worker: none"
	if term, ok := m.featureWorker(f); ok {
		worker = "worker " + term.Address
		if term.Name != "" {
			worker += " " + stDim.Render(term.Name)
		}
		worker += sep + phase(term.LiveState())
	} else if f.Worker != "" {
		worker = "worker " + f.Worker + sep + stDim.Render("not seen")
	}
	if gs := m.featureGraders(f); len(gs) > 0 {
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
	if len(f.BlockedBy) > 0 && m.featureBlockers(f) != "" {
		facts = append(facts, stBlocker.Render("blocked by"))
		for _, b := range f.BlockedBy {
			bf := m.files.Features[b]
			switch {
			case bf == nil:
				facts = append(facts, "  "+stBlocker.Render(feature.FormatSerial(b)+" missing"))
			case bf.Status != ticket.Done:
				facts = append(facts, "  "+stBlocker.Render(fmt.Sprintf("%s %s %s", bf.ID(), bf.Status, bf.Title())))
			}
		}
	}

	facts = append(facts, m.heldInfo(f)...)
	facts = append(facts, m.prInfo(f)...)

	sections = m.featureQA(f)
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

// featureQA is the feature's question and its answer, from the spec or the ticket it was asked
// on: the open question if there is one, else the last one answered.
func (m *Model) featureQA(f *feature.Feature) []string {
	q, on := f.Question()
	body, where := f.Body, ""
	switch {
	case on != nil:
		body, where = on.Body, on.ID.String()
	case q == "":
		// No open question: the last one recorded, in the spec, else in a ticket.
		for i := len(f.Tickets) - 1; i >= 0 && section(body, feature.QuestionHeading) == ""; i-- {
			body, where = f.Tickets[i].Body, f.Tickets[i].ID.String()
		}
	}
	var out []string
	for _, sec := range []string{feature.QuestionHeading, feature.AnswerHeading} {
		text := section(body, sec)
		if text == "" {
			continue
		}
		head := stBold.Render(strings.ToLower(sec))
		if sec == feature.QuestionHeading && where != "" {
			head += stDim.Render(" on " + where)
		}
		out = append(out, head)
		out = append(out, indent(text, 3)...)
	}
	return out
}
