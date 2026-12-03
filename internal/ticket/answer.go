package ticket

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// AnswerPath returns where an answer waits for its worker: <root>/.rotor/answers/<NNNNN>-<NN>.md.
// An answer is saved there when it couldn't be relayed at once (the worker was busy or gone); the
// reconciler delivers it later, or a redispatch hands it to the new worker.
func AnswerPath(root string, id ID) string {
	return filepath.Join(root, RotorDir, "answers", fmt.Sprintf("%05d-%02d.md", id.Feature, id.Number))
}

// SaveAnswer adds text to id's waiting answer, after any answer already waiting. Hold Lock(root).
func SaveAnswer(root string, id ID, text string) error {
	prev, err := PendingAnswer(root, id)
	if err != nil {
		return err
	}
	text = strings.TrimSpace(text)
	if prev != "" {
		text = prev + "\n\n" + text
	}
	path := AnswerPath(root, id)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(text+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// PendingAnswer returns id's waiting answer, or "" when none is waiting.
func PendingAnswer(root string, id ID) (string, error) {
	b, err := os.ReadFile(AnswerPath(root, id))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// ClearAnswer removes id's waiting answer, if any. Hold Lock(root).
func ClearAnswer(root string, id ID) error {
	if err := os.Remove(AnswerPath(root, id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// PendingAnswers lists the tickets with an answer waiting under root.
func PendingAnswers(root string) ([]ID, error) {
	matches, err := filepath.Glob(filepath.Join(root, RotorDir, "answers", "*.md"))
	if err != nil {
		return nil, err
	}
	var out []ID
	for _, m := range matches {
		var id ID
		if _, err := fmt.Sscanf(filepath.Base(m), "%05d-%02d.md", &id.Feature, &id.Number); err == nil {
			out = append(out, id)
		}
	}
	return out, nil
}
