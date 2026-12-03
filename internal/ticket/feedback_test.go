package ticket

import "testing"

func TestPendingFeedback(t *testing.T) {
	root := t.TempDir()
	id := ID{Feature: 1, Number: 3}
	if got, err := PendingFeedback(root, id); err != nil || got != "" {
		t.Fatalf("none waiting: %q, %v", got, err)
	}
	// Kept verbatim, and a later save replaces it: there is one revision's feedback at a time.
	if err := SaveFeedback(root, id, "old"); err != nil {
		t.Fatal(err)
	}
	want := "  Fix TestIt:\n\n\t- it panics on nil\n"
	if err := SaveFeedback(root, id, want); err != nil {
		t.Fatal(err)
	}
	if got, _ := PendingFeedback(root, id); got != want {
		t.Errorf("waiting = %q, want %q", got, want)
	}
	if err := ClearFeedback(root, id); err != nil {
		t.Fatal(err)
	}
	if err := ClearFeedback(root, id); err != nil {
		t.Errorf("clear twice: %v", err)
	}
	if got, _ := PendingFeedback(root, id); got != "" {
		t.Errorf("after clear: %q", got)
	}
}
