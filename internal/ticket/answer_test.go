package ticket

import (
	"slices"
	"testing"
)

func TestPendingAnswer(t *testing.T) {
	root := t.TempDir()
	id := ID{Feature: 1, Number: 3}
	if got, err := PendingAnswer(root, id); err != nil || got != "" {
		t.Fatalf("none waiting: %q, %v", got, err)
	}
	if err := SaveAnswer(root, id, " Use flock.\n"); err != nil {
		t.Fatal(err)
	}
	if err := SaveAnswer(root, id, "And log it."); err != nil {
		t.Fatal(err)
	}
	if got, _ := PendingAnswer(root, id); got != "Use flock.\n\nAnd log it." {
		t.Errorf("waiting = %q", got)
	}
	if ids, err := PendingAnswers(root); err != nil || !slices.Equal(ids, []ID{id}) {
		t.Errorf("PendingAnswers = %v, %v", ids, err)
	}
	if err := ClearAnswer(root, id); err != nil {
		t.Fatal(err)
	}
	if err := ClearAnswer(root, id); err != nil {
		t.Errorf("clear twice: %v", err)
	}
	if ids, _ := PendingAnswers(root); len(ids) != 0 {
		t.Errorf("after clear: %v", ids)
	}
}

func TestMarkSending(t *testing.T) {
	root := t.TempDir()
	id := ID{Feature: 1, Number: 3}
	path := AnswerPath(root, id)
	if got, err := SendingTo(path); err != nil || got != "" {
		t.Fatalf("no mark: %q, %v", got, err)
	}
	if err := SaveAnswer(root, id, "Use flock."); err != nil {
		t.Fatal(err)
	}
	if err := MarkSending(path, "t7"); err != nil {
		t.Fatal(err)
	}
	if got, err := SendingTo(path); err != nil || got != "t7" {
		t.Errorf("SendingTo = %q, %v", got, err)
	}
	// The mark is not a waiting answer of its own.
	if ids, _ := PendingAnswers(root); !slices.Equal(ids, []ID{id}) {
		t.Errorf("PendingAnswers = %v", ids)
	}
	if err := UnmarkSending(path); err != nil {
		t.Fatal(err)
	}
	if got, _ := SendingTo(path); got != "" {
		t.Errorf("after unmark: %q", got)
	}
	if err := UnmarkSending(path); err != nil {
		t.Errorf("unmark twice: %v", err)
	}
	if got, _ := PendingAnswer(root, id); got != "Use flock." {
		t.Errorf("unmark dropped the answer: %q", got)
	}

	// Clearing the answer clears its mark.
	if err := MarkSending(path, "t7"); err != nil {
		t.Fatal(err)
	}
	if err := ClearAnswer(root, id); err != nil {
		t.Fatal(err)
	}
	if got, _ := SendingTo(path); got != "" {
		t.Errorf("mark outlived the answer: %q", got)
	}

	// A mark left without its text doesn't carry over to a new answer.
	if err := MarkSending(path, "t7"); err != nil {
		t.Fatal(err)
	}
	if err := SaveAnswer(root, id, "Again."); err != nil {
		t.Fatal(err)
	}
	if got, _ := SendingTo(path); got != "" {
		t.Errorf("stale mark on a new answer: %q", got)
	}
}
