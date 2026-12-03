package lock

import (
	"errors"
	"testing"
)

func TestTry(t *testing.T) {
	root := t.TempDir()
	release, held, err := Try(root)
	if err != nil || !held {
		t.Fatalf("first Try: held=%v err=%v", held, err)
	}
	_, held2, err := Try(root)
	if err != nil || held2 {
		t.Fatalf("second Try: held=%v err=%v, want not held", held2, err)
	}
	if _, err := Acquire(root); !errors.Is(err, ErrHeld) {
		t.Fatalf("Acquire while held: %v, want ErrHeld", err)
	}
	release()
	release3, err := Acquire(root)
	if err != nil {
		t.Fatalf("Acquire after release: %v", err)
	}
	release3()
}
