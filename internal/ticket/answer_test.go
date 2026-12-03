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
