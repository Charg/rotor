package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/atotto/clipboard"
	"github.com/charmbracelet/x/ansi"
)

// Clipboard is the local system clipboard, written beside OSC 52: the board runs inside herdr,
// which may not pass OSC 52 on to the outer terminal.
type Clipboard interface {
	WriteAll(text string) error
}

// SystemClipboard is the machine's clipboard (wl-copy, xclip, xsel, pbcopy), or nil when it has
// none.
func SystemClipboard() Clipboard {
	if clipboard.Unsupported {
		return nil
	}
	return systemClipboard{}
}

type systemClipboard struct{}

func (systemClipboard) WriteAll(text string) error { return clipboard.WriteAll(text) }

// shortCopy is the widest one-line text a copy's notice quotes whole.
const shortCopy = 40

// copyText puts text on the clipboard: through OSC 52 (tea.SetClipboard) and the local clipboard
// when there is one, whose failure is ignored since OSC 52 went out. It notices the copy as
// "copied <what>", or when what is "", by the text itself (short and on one line) or its line
// count. Every copy goes through it.
func (m *Model) copyText(text, what string) tea.Cmd {
	if what == "" {
		n := strings.Count(text, "\n") + 1
		switch {
		case n == 1 && ansi.StringWidth(text) <= shortCopy:
			what = text
		case n == 1:
			what = "1 line"
		default:
			what = fmt.Sprintf("%d lines", n)
		}
	}
	m.notice, m.noticeErr = "copied "+what, false
	cmds := []tea.Cmd{tea.SetClipboard(text)}
	if cb := m.opts.Clipboard; cb != nil {
		cmds = append(cmds, func() tea.Msg {
			_ = cb.WriteAll(text)
			return nil
		})
	}
	return tea.Batch(cmds...)
}

// copyEntry copies the job view's open entry: the spec's or ticket's markdown, without its
// frontmatter.
func (m *Model) copyEntry() tea.Cmd {
	f := m.viewJob()
	if f == nil {
		return nil
	}
	if t := m.viewTicket(); t != nil {
		return m.copyText(string(t.Body), t.ID.String())
	}
	return m.copyText(string(f.Body), "spec")
}
