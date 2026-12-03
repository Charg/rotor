package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/ticket"
)

// A wide board gives its width to the columns with cards; the detail pane without a worker screen
// uses the full width; three tickets readied together are one event line.
func TestGoldenLayout(t *testing.T) {
	var ts []*ticket.Ticket
	for i, title := range []string{"Structured waits", "Held display", "Feature view"} {
		ts = append(ts, tk(t, 4, i+1, "board-ux", title, "ready", "", fmt.Sprintf(body, fmt.Sprintf("%02d", i+1))))
	}
	busy := tk(t, 3, 1, "agents", "Raise concerns into the inbox", "ready", "", fmt.Sprintf(body, "01"))
	f := files(append(ts, busy)...)
	f.Features = map[int]*feature.Feature{
		3: spec(t, 3, "agents", "Agents raise concerns into an inbox", "status: in-progress\n", busy),
		4: spec(t, 4, "board-ux", "The board explains held work and opens features", "status: ready\n", ts...),
	}
	f.Since[ticket.FeatureID(3)] = now.Add(-30 * time.Minute)
	f.Since[ticket.FeatureID(4)] = now.Add(-11 * time.Minute)
	at := now.Add(-11*time.Minute - 10*time.Second)
	for i, tc := range ts {
		f.Events = append(f.Events, events.Event{TS: at.Add(time.Duration(i) * time.Second), Ticket: tc.ID.String(),
			From: "draft", To: "ready", Actor: "human", Detail: "readied with feature 00004"})
	}
	f.Events = append(f.Events, events.Event{TS: at.Add(5 * time.Second), Ticket: "00004", From: "draft", To: "ready", Actor: "human"})

	m := newModel(hctest.New(), Options{})
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 30}, FilesMsg{Files: f}, CoreMsg{Event: hc.Event{Kind: hc.EventSnapshot}})
	if m.sel != ticket.FeatureID(4) {
		t.Fatalf("selected %s", m.sel)
	}
	out := m.Render()
	checkSize(t, out, 160, 30)
	golden(t, "layout", out)
	lines := strings.Split(ansi.Strip(out), "\n")
	// READY and IN-PROGRESS share the width the empty columns leave.
	head := lines[1]
	if ready, _, _ := strings.Cut(head, "│IN-PROGRESS"); ansi.StringWidth(ready) < 40 {
		t.Errorf("READY column is %d wide:\n%s", ansi.StringWidth(ready), head)
	}
	var detail []string
	for i, l := range lines {
		if strings.HasPrefix(l, "─ 00004") {
			detail = lines[i+1 : len(lines)-1]
		}
	}
	for _, l := range detail {
		if strings.Contains(l, "│") {
			t.Errorf("detail pane split without a screen: %q", l)
		}
	}
	got := strings.Join(detail, "\n")
	if !strings.Contains(got, "11m ago  01–03   draft→ready human: readied with feature 00004") {
		t.Errorf("events not collapsed:\n%s", got)
	}
	if strings.Count(got, "readied with feature") != 1 {
		t.Errorf("readied events shown more than once:\n%s", got)
	}
}

func TestTicketRange(t *testing.T) {
	for want, nums := range map[string][]int{
		"feature": nil, "02": {2}, "01–03": {3, 1, 2}, "01,03": {1, 3}, "04–05": {5, 4, 5},
	} {
		if got := ticketRange(nums); got != want {
			t.Errorf("ticketRange(%v) = %q, want %q", nums, got, want)
		}
	}
}
