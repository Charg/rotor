package tui

import (
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/ticket"
)

const reportPath = "/repo/.scratch/why-00009/report.md"

// spikeBoard is the mixed board with feature 00009, a done spike with a report, selected.
func spikeBoard(t *testing.T) *Model {
	t.Helper()
	m, _ := mixed(t)
	f := m.files
	f.Features[9] = spec(t, 9, "why", "Why is the board slow?", "status: done\nkind: spike\n")
	f.Since[ticket.FeatureID(9)] = now.Add(-2 * time.Hour)
	f.Reports = map[int]Report{9: {Path: reportPath, Preview: []string{
		"# Why is the board slow?", "", "## Q1: where does the time go?", "", "Reloading every file on each event: files.go:61.",
	}}}
	send(t, m, FilesMsg{Files: f})
	m.showDone = true
	m.sel = ticket.FeatureID(9)
	return m
}

func TestGoldenSpikeReport(t *testing.T) {
	m := spikeBoard(t)
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 40}, key("enter"))
	if m.viewing != 9 {
		t.Fatalf("viewing %d, want the spike", m.viewing)
	}
	out := m.Render()
	checkSize(t, out, 160, 40)
	golden(t, "spike_report", out)
	plain := ansi.Strip(out)
	for _, w := range []string{"00009 Why is the board slow? (spike) · done", "report " + reportPath, "## Q1: where does the time go?",
		"files.go:61", "e report"} {
		if !strings.Contains(plain, w) {
			t.Errorf("lacks %q", w)
		}
	}
}

func TestReportKeyOpensReport(t *testing.T) {
	m := spikeBoard(t)
	var opened []string
	m.opts.Edit = func(path string) tea.Cmd {
		opened = append(opened, path)
		return nil
	}
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 40}, key("e"))
	if len(opened) != 1 || opened[0] != reportPath {
		t.Fatalf("board e opened %q, want the report", opened)
	}
	send(t, m, key("enter"), key("e"))
	if len(opened) != 2 || opened[1] != reportPath {
		t.Fatalf("view e opened %q, want the report", opened)
	}

	// A feature with no report refuses the key and shows no hint.
	send(t, m, key("esc"))
	m.sel = ticket.FeatureID(6)
	if hints := strings.Join(m.actionHints(), " "); strings.Contains(hints, "e report") {
		t.Errorf("hints %q offer a report for a feature", hints)
	}
	send(t, m, key("e"))
	if len(opened) != 2 || !m.noticeErr || !strings.Contains(m.notice, "has no report") {
		t.Errorf("e on a feature: opened %q, notice %q", opened, m.notice)
	}
}

func TestReportKeyRefusesMissingReport(t *testing.T) {
	m := spikeBoard(t)
	f := m.files
	f.Reports = nil
	send(t, m, FilesMsg{Files: f})
	m.opts.Edit = func(path string) tea.Cmd {
		t.Errorf("opened %q with no report.md", path)
		return nil
	}
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 40}, key("e"))
	if !m.noticeErr || !strings.Contains(m.notice, "report.md is missing") {
		t.Errorf("notice %q", m.notice)
	}
}

func TestReadReport(t *testing.T) {
	dir := t.TempDir()
	write := func(kind string) *feature.Feature {
		t.Helper()
		f, err := feature.Parse(9, "why", dir, dir+"/spec.md", []byte("---\nstatus: done\nkind: "+kind+"\n---\n# Why\n"), nil)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	spike := write("spike")
	if _, ok := readReport(spike); ok {
		t.Error("a report before report.md exists")
	}
	lines := strings.Repeat("line\n", ReportPreview+3)
	if err := os.WriteFile(dir+"/report.md", []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	r, ok := readReport(spike)
	if !ok || r.Path != dir+"/report.md" || len(r.Preview) != ReportPreview {
		t.Errorf("report = %+v, %v", r, ok)
	}
	if _, ok := readReport(write("chore")); ok {
		t.Error("a chore has a report")
	}
	unfinished, err := feature.Parse(9, "why", dir, dir+"/spec.md", []byte("---\nstatus: in-progress\nkind: spike\n---\n# Why\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := readReport(unfinished); ok {
		t.Error("an unfinished spike has a report")
	}
}
