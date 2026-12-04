package action

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"

	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/ticket"
)

// ReportPath is where done feature f's report is kept (feature.ReportPath). It refuses a feature
// that isn't done or whose kind delivers no report. It doesn't look for the file: Report does.
func ReportPath(f *feature.Feature) (string, error) {
	if f.Playbook().Deliverable != feature.DeliverReport {
		return "", fmt.Errorf("feature %s has no report: kind %s delivers none", f.ID(), f.Playbook().Kind)
	}
	if f.Status != ticket.Done {
		return "", fmt.Errorf("feature %s has no report yet: it is %s, not %s", f.ID(), f.Status, ticket.Done)
	}
	return feature.ReportPath(f), nil
}

// Report finds feature serial's report under root (`rotor feature report`, the board's e key): the
// path of a done spike's report.md. It refuses a feature with no report, and a report not written.
func Report(root string, serial int) (string, error) {
	f, err := feature.Find(root, serial)
	if err != nil {
		return "", err
	}
	path, err := ReportPath(f)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("feature %s has no report: %s is missing", f.ID(), path)
	} else if err != nil {
		return "", err
	}
	return path, nil
}

// EditorCommand opens path in $EDITOR, else vi, through sh so an $EDITOR with arguments works. The
// caller attaches the terminal: the board through tea.ExecProcess, `rotor feature report --open`
// directly.
func EditorCommand(path string) *exec.Cmd {
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}
	return exec.Command("sh", "-c", `exec $0 "$1"`, editor, path)
}
