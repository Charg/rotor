package ticket

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// FeedbackPath returns where revision feedback waits for a new worker:
// <root>/.rotor/feedback/<NNNNN>-<NN>.md. Grading saves it there when a needs_revision verdict
// can't reach the worker because it is gone; the redispatch that replaces the worker puts it in
// the new worker's first prompt and clears it.
func FeedbackPath(root string, id ID) string {
	return filepath.Join(root, RotorDir, "feedback", fmt.Sprintf("%05d-%02d.md", id.Feature, id.Number))
}

// SaveFeedback saves text, verbatim, as id's waiting feedback, replacing any already waiting: a
// ticket has one revision's feedback outstanding at a time. A sending mark (MarkSending) on the old
// feedback is dropped: the new feedback hasn't been sent.
func SaveFeedback(root string, id ID, text string) error {
	path := FeedbackPath(root, id)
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
func PendingFeedback(root string, id ID) (string, error) {
	b, err := os.ReadFile(FeedbackPath(root, id))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}

// ClearFeedback removes id's waiting feedback, and its sending mark, if any.
func ClearFeedback(root string, id ID) error {
	return clearCarried(FeedbackPath(root, id))
}
