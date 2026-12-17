package tui

import (
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// fakeClipboard records what the board copies to the local clipboard.
type fakeClipboard struct{ got []string }

func (c *fakeClipboard) WriteAll(text string) error {
	c.got = append(c.got, text)
	return nil
}

// osc52 runs cmd and returns the texts it sets through tea.SetClipboard.
func osc52(t *testing.T, cmd tea.Cmd) []string {
	t.Helper()
	if cmd == nil {
		return nil
	}
	var out []string
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			out = append(out, osc52(t, c)...)
		}
	default:
		if v := reflect.ValueOf(msg); v.IsValid() && v.Kind() == reflect.String && v.Type().Name() == "setClipboardMsg" {
			out = append(out, v.String())
		}
	}
	return out
}

func withClipboard(m *Model) *fakeClipboard {
	cb := &fakeClipboard{}
	m.opts.Clipboard = cb
	return cb
}

func TestCopySelection(t *testing.T) {
	m := selectView(t, "alpha beta gamma\n\ndelta epsilon\n")
	cb := withClipboard(m)
	x, y := at(t, m, "beta gamma", 0)
	press(t, m, x, y)
	motion(t, m, x+len("beta gamma")-1, y)
	_, cmd := m.Update(tea.MouseReleaseMsg{X: x + len("beta gamma") - 1, Y: y, Button: tea.MouseLeft})
	if got := osc52(t, cmd); len(got) != 1 || got[0] != "beta gamma" {
		t.Errorf("OSC 52: %q, want [beta gamma]", got)
	}
	if len(cb.got) != 1 || cb.got[0] != "beta gamma" {
		t.Errorf("clipboard: %q", cb.got)
	}
	if m.notice != "copied beta gamma" || m.noticeErr {
		t.Errorf("notice %q", m.notice)
	}
	if !strings.Contains(ansi.Strip(m.Render()), "copied beta gamma") {
		t.Error("status bar lacks the notice")
	}
	// The selection stays drawn after the copy.
	if !m.pick.active() {
		t.Error("selection cleared by the copy")
	}

	dx, dy := at(t, m, "delta epsilon", 0)
	dragTo(t, m, x, y, dx+len("delta")-1, dy)
	if got := cb.got[len(cb.got)-1]; got != "beta gamma\n\ndelta" || m.notice != "copied 3 lines" {
		t.Errorf("several lines: copied %q, notice %q", got, m.notice)
	}
}

func TestCopyClickCopiesNothing(t *testing.T) {
	m := selectView(t, "alpha beta gamma\n")
	cb := withClipboard(m)
	x, y := at(t, m, "beta", 0)
	press(t, m, x, y)
	_, cmd := m.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	if cmd != nil || len(cb.got) != 0 || m.notice != "" {
		t.Errorf("a click copied: %q, notice %q", cb.got, m.notice)
	}
}

func TestCopyEntry(t *testing.T) {
	m := selectView(t, "# Spec\n\nalpha beta gamma\n")
	cb := withClipboard(m)
	_, cmd := m.Update(key("y"))
	if got := osc52(t, cmd); len(got) != 1 || got[0] != "# Spec\n\nalpha beta gamma\n" {
		t.Errorf("spec OSC 52: %q", got)
	}
	if len(cb.got) != 1 || strings.Contains(cb.got[0], "---") || m.notice != "copied spec" {
		t.Errorf("spec: copied %q, notice %q", cb.got, m.notice)
	}

	send(t, m, key("j"))
	tk := m.viewTicket()
	send(t, m, key("y"))
	if got := cb.got[len(cb.got)-1]; got != string(tk.Body) || strings.HasPrefix(got, "---") || !strings.Contains(got, "What to build") {
		t.Errorf("ticket: copied %q", got)
	}
	if m.notice != "copied "+tk.ID.String() {
		t.Errorf("ticket notice %q", m.notice)
	}
}

func TestCopyNotice(t *testing.T) {
	m := selectView(t, "x\n")
	for _, tc := range []struct{ text, want string }{
		{"short", "copied short"},
		{strings.Repeat("long ", 20), "copied 1 line"},
		{"a\nb", "copied 2 lines"},
	} {
		m.copyText(tc.text, "")
		if m.notice != tc.want {
			t.Errorf("%q: notice %q, want %q", tc.text, m.notice, tc.want)
		}
	}
}
