package tui

import (
	"slices"
	"strings"

	"github.com/Charg/rotor/internal/board"
	"github.com/charmbracelet/x/ansi"
)

// The board's footer lists only the selected job's action keys and navHints; ? opens the help
// overlay, which lists every board key in groups. Its single-key entries are clickable like the
// footer's hints.

// navHints are the keys the board's footer always shows, after the selected job's actions: v
// names the view it switches to.
func (m *Model) navHints() []string {
	v := "v kanban"
	if m.kanban {
		v = "v list"
	}
	return []string{v, "enter open", "/ filter", "? keys", "q quit"}
}

// helpGroup is one titled group of the help overlay's keys, as footer hints ("r ready").
type helpGroup struct {
	title string
	hints []string
}

// actionKey is a job action's key and what its hint calls it.
type actionKey struct{ key, text string }

func (k actionKey) hint() string { return k.key + " " + k.text }

// actionKeys are the keys of the actions a job can have (board.Action): the one place an action gets
// its key and hint.
var actionKeys = map[board.Action]actionKey{
	board.ActionReady:            {"r", "ready"},
	board.ActionPark:             {"P", "park"},
	board.ActionAnswer:           {"a", "answer"},
	board.ActionTell:             {"T", "tell"},
	board.ActionFocus:            {"f", "focus"},
	board.ActionBrainstorm:       {"B", "brainstorm"},
	board.ActionCloseAll:         {"X", "close all"},
	board.ActionLog:              {"l", "log"},
	board.ActionFail:             {"x", "fail"},
	board.ActionRetry:            {"R", "retry"},
	board.ActionWaive:            {"W", "waive"},
	board.ActionMerge:            {"m", "merge"},
	board.ActionRebuildPreview:   {"V", "rebuild preview"},
	board.ActionRedeliverPreview: {"U", "redeliver preview"},
	board.ActionOpenPR:           {"o", "open PR"},
	board.ActionTracker:          {"t", "tracker"},
	board.ActionReap:             {"D", "reap"},
	board.ActionReport:           {"e", "report"},
}

// jobHints are every action's hint for the help overlay, in the order the footer offers them but with
// the preview's last.
var jobHints = func() []string {
	var out, last []string
	for _, a := range board.AllActions {
		h := actionKeys[a].hint()
		if a == board.ActionRebuildPreview || a == board.ActionRedeliverPreview {
			last = append(last, h)
			continue
		}
		out = append(out, h)
	}
	return append(out, last...)
}()

// helpGroups are the board's keys by what they act on: the selected job, moving around the
// board, what it shows, and the app as a whole.
func (m *Model) helpGroups() []helpGroup {
	return []helpGroup{
		{"Job", jobHints},
		{"Board", []string{"←→↑↓ move", "enter open", "/ filter", "esc clear filter", "i inbox"}},
		{"Goal", goalHelp},
		{"View", []string{"v kanban", "tab detail", "s screen", "b drafts", "d done", "y copy", "drag copy text", m.mouseHint()}},
		{"App", slices.Concat(m.boardHints(), []string{"g go to", "g g goals", "g m mgmt", "g p planner", "? keys", "q quit"})},
	}
}

// helpHints are every hint the help overlay lists.
func (m *Model) helpHints() []string {
	var out []string
	for _, g := range m.helpGroups() {
		out = append(out, g.hints...)
	}
	return out
}

// helpHint splits a hint into its key and what it does; "g m mgmt" is the chord "g m".
func helpHint(h string) (key, what string) {
	k, rest, _ := strings.Cut(h, " ")
	if k2, rest2, ok := strings.Cut(rest, " "); k == "g" && ok && len([]rune(k2)) == 1 {
		return k + " " + k2, rest2
	}
	return k, rest
}

// helpKeyWidth is the width of the help overlay's key column, and helpColumn of one group.
const (
	helpKeyWidth = 6
	helpColumn   = 26
)

// helpView renders the help overlay in h lines from row y0: the groups side by side, as many as
// fit across, each entry "key  what it does". It records each single-key entry's hit.
func (m *Model) helpView(w, h, y0 int) []string {
	title := "─ keys (? or esc closes) "
	out := []string{stPaneTitle.Render(title) + stDim.Render(strings.Repeat("─", max(w-ansi.StringWidth(title), 0)))}
	groups := m.helpGroups()
	per := max(w/helpColumn, 1)
	for start := 0; start < len(groups); start += per {
		row := groups[start:min(start+per, len(groups))]
		tall := 0
		for _, g := range row {
			tall = max(tall, len(g.hints)+1)
		}
		y := y0 + len(out)
		for i := range tall {
			var b strings.Builder
			for c, g := range row {
				x := c * helpColumn
				cell := ""
				switch {
				case i == 0:
					cell = stColHead.Render(g.title)
				case i <= len(g.hints):
					hint := g.hints[i-1]
					k, what := helpHint(hint)
					cell = stBold.Render(fit(k, helpKeyWidth)) + " " + stDim.Render(what)
					if !strings.Contains(k, " ") && y+i < y0+h {
						if key, ok := hintKey(hint); ok {
							m.addHit(x, y+i, x+helpColumn-1, y+i+1, target{kind: hitHint, key: key})
						}
					}
				}
				b.WriteString(fit(cell, helpColumn))
			}
			out = append(out, b.String())
		}
		out = append(out, "")
	}
	if len(out) > h {
		out = out[:h]
	}
	return out
}
