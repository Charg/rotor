package ticket

import (
	"github.com/Charg/rotor/internal/home"

	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// FeedbackPath returns where revision feedback waits for a new worker:
// <data>/state/feedback/<NNNNN>-<NN>.md. Grading saves it there when a needs_revision verdict
// can't reach the worker because it is gone; the redispatch that replaces the worker puts it in
// the new worker's first prompt and clears it.
func FeedbackPath(data string, id ID) string {
	return filepath.Join(data, home.State, "feedback", fmt.Sprintf("%05d-%02d.md", id.Job, id.Number))
}

// SaveFeedback saves text, verbatim, as id's waiting feedback, replacing any already waiting: a
// ticket has one revision's feedback outstanding at a time. A sending mark (MarkSending) on the old
// feedback is dropped: the new feedback hasn't been sent.
func SaveFeedback(data string, id ID, text string) error {
	path := FeedbackPath(data, id)
	if err := UnmarkSending(path); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// PendingFeedback returns id's waiting feedback, or "" when none is waiting.
func PendingFeedback(data string, id ID) (string, error) {
	b, err := os.ReadFile(FeedbackPath(data, id))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}

// ClearFeedback removes id's waiting feedback, and its sending mark, if any.
func ClearFeedback(data string, id ID) error {
	return clearCarried(FeedbackPath(data, id))
}
