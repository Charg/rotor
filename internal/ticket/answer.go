package ticket

import (
	"github.com/Charg/rotor/internal/home"

	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// AnswerPath returns where an answer waits for its worker: <data>/state/answers/<NNNNN>-<NN>.md.
// An answer is saved there when it couldn't be relayed at once (the worker was busy or gone); the
// reconciler delivers it later, or a redispatch hands it to the new worker.
func AnswerPath(data string, id ID) string {
	return filepath.Join(data, home.State, "answers", fmt.Sprintf("%05d-%02d.md", id.Job, id.Number))
}

// SaveAnswer adds text to id's waiting answer, after any answer already waiting. Hold Lock(data).
func SaveAnswer(data string, id ID, text string) error {
	prev, err := PendingAnswer(data, id)
	if err != nil {
		return err
	}
	text = strings.TrimSpace(text)
	path := AnswerPath(data, id)
	if prev != "" {
		text = prev + "\n\n" + text
	} else if err := UnmarkSending(path); err != nil {
		// A mark left behind by a cleared answer would claim this new one was sent.
		return err
	}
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
func PendingAnswer(data string, id ID) (string, error) {
	b, err := os.ReadFile(AnswerPath(data, id))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// ClearAnswer removes id's waiting answer, and its sending mark, if any. Hold Lock(data).
func ClearAnswer(data string, id ID) error {
	return clearCarried(AnswerPath(data, id))
}

// PendingAnswers lists the tickets with an answer waiting under root.
func PendingAnswers(data string) ([]ID, error) {
	matches, err := filepath.Glob(filepath.Join(data, home.State, "answers", "*.md"))
	if err != nil {
		return nil, err
	}
	var out []ID
	for _, m := range matches {
		var id ID
		if _, err := fmt.Sscanf(filepath.Base(m), "%05d-%02d.md", &id.Job, &id.Number); err == nil {
			out = append(out, id)
		}
	}
	return out, nil
}

// A carried-over text (a waiting answer at AnswerPath or lost feedback at FeedbackPath) is sent,
// then cleared. MarkSending records, durably and before the send, which terminal it is going to,
// so that rotor stopping between the send and the clear doesn't send it a second time: whoever
// picks the text up next reads the mark with SendingTo and decides whether that terminal already
// got it (clear the text) or never did (UnmarkSending and send it again). The mark lives next to
// the text at <path>.sending and goes with it when the text is cleared.

// MarkSending records that the text at path is about to be sent to terminal.
func MarkSending(path, terminal string) error {
	mark := path + ".sending"
	tmp := mark + ".tmp"
	if err := os.WriteFile(tmp, []byte(terminal+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, mark)
}

// SendingTo returns the terminal the text at path was marked as being sent to, or "" when it isn't
// marked.
func SendingTo(path string) (string, error) {
	b, err := os.ReadFile(path + ".sending")
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// UnmarkSending removes the text at path's sending mark, if any, keeping the text: the send failed
// and the text still waits.
func UnmarkSending(path string) error {
	return removeIfExists(path + ".sending")
}

// clearCarried removes a delivered text, then its mark. Rotor stopping in between leaves a mark
// without a text, which the next Save of a text drops.
func clearCarried(path string) error {
	if err := removeIfExists(path); err != nil {
		return err
	}
	return UnmarkSending(path)
}

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
