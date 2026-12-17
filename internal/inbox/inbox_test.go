package inbox_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/inbox"
)

func TestDir(t *testing.T) {
	if got, want := inbox.Dir("/d", 74), filepath.Join("/d", "state", "inbox", "00074"); got != want {
		t.Errorf("Dir = %q, want %q", got, want)
	}
}

func TestWritePendingDeliver(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inbox")
	if names, err := inbox.Pending(dir); err != nil || len(names) != 0 {
		t.Fatalf("missing inbox: %v, %v", names, err)
	}
	a, err := inbox.Write(dir, "first")
	if err != nil {
		t.Fatal(err)
	}
	b, err := inbox.Write(dir, "second\n\n")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(b); string(got) != "second\n" {
		t.Errorf("second message holds %q", got)
	}
	names, err := inbox.Pending(dir)
	if err != nil || len(names) != 2 || names[0] != filepath.Base(a) || names[1] != filepath.Base(b) {
		t.Fatalf("Pending = %v, %v; want %s, %s", names, err, filepath.Base(a), filepath.Base(b))
	}
	paths, err := inbox.Deliver(dir, names[:1])
	if err != nil || len(paths) != 1 || paths[0] != filepath.Join(dir, inbox.DeliveredDir, names[0]) {
		t.Fatalf("Deliver = %v, %v", paths, err)
	}
	if got, _ := os.ReadFile(paths[0]); string(got) != "first\n" {
		t.Errorf("delivered message holds %q", got)
	}
	if left, _ := inbox.Pending(dir); len(left) != 1 || left[0] != names[1] {
		t.Errorf("pending after deliver = %v", left)
	}
	if err := inbox.Undeliver(dir, names[:1]); err != nil {
		t.Fatal(err)
	}
	if left, _ := inbox.Pending(dir); len(left) != 2 {
		t.Errorf("pending after undeliver = %v", left)
	}
	if _, err := inbox.Deliver(dir, []string{"../x.md"}); err == nil {
		t.Error("Deliver took a path")
	}
}

func TestHookPostToolUse(t *testing.T) {
	dir := t.TempDir()
	ev := inbox.Event{Name: inbox.PostToolUse}
	if out, err := inbox.Hook(ev, dir); err != nil || out != nil {
		t.Fatalf("empty inbox: %q, %v", out, err)
	}
	p, err := inbox.Write(dir, "stop what you are doing")
	if err != nil {
		t.Fatal(err)
	}
	out, err := inbox.Hook(ev, dir)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Specific struct {
			Event   string `json:"hookEventName"`
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	delivered := filepath.Join(dir, inbox.DeliveredDir, filepath.Base(p))
	if got.Specific.Event != "PostToolUse" || !strings.Contains(got.Specific.Context, delivered) ||
		!strings.HasPrefix(got.Specific.Context, inbox.NotePrefix) {
		t.Errorf("output = %s", out)
	}
	if strings.Contains(string(out), "stop what you are doing") {
		t.Errorf("the note carries the message's text: %s", out)
	}
	if left, _ := inbox.Pending(dir); len(left) != 0 {
		t.Errorf("still pending: %v", left)
	}
	if out, err := inbox.Hook(ev, dir); err != nil || out != nil {
		t.Errorf("handed over twice: %q, %v", out, err)
	}
}

func TestHookStop(t *testing.T) {
	dir := t.TempDir()
	if out, err := inbox.Hook(inbox.Event{Name: inbox.Stop}, dir); err != nil || out != nil {
		t.Fatalf("empty inbox: %q, %v", out, err)
	}
	_, _ = inbox.Write(dir, "one")
	_, _ = inbox.Write(dir, "two")
	out, err := inbox.Hook(inbox.Event{Name: inbox.Stop}, dir)
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Decision, Reason string }
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	if got.Decision != "block" || !strings.Contains(got.Reason, "2 new messages") {
		t.Errorf("output = %s", out)
	}
	// The continuation the block started may stop: nothing new arrived.
	if out, err := inbox.Hook(inbox.Event{Name: inbox.Stop, StopHookActive: true}, dir); err != nil || out != nil {
		t.Errorf("continuation blocked again: %q, %v", out, err)
	}
	// A message that arrives during the continuation blocks it once more.
	_, _ = inbox.Write(dir, "three")
	if out, _ := inbox.Hook(inbox.Event{Name: inbox.Stop, StopHookActive: true}, dir); !strings.Contains(string(out), "block") {
		t.Errorf("new message during continuation: %q", out)
	}
}

func TestHookOtherEvent(t *testing.T) {
	dir := t.TempDir()
	_, _ = inbox.Write(dir, "x")
	if out, err := inbox.Hook(inbox.Event{Name: "PreToolUse"}, dir); err != nil || out != nil {
		t.Errorf("PreToolUse: %q, %v", out, err)
	}
	if left, _ := inbox.Pending(dir); len(left) != 1 {
		t.Errorf("pending = %v", left)
	}
}

func TestReadEvent(t *testing.T) {
	ev, err := inbox.ReadEvent(strings.NewReader(`{"hook_event_name":"Stop","stop_hook_active":true,"session_id":"s"}`))
	if err != nil || ev.Name != "Stop" || !ev.StopHookActive {
		t.Errorf("ReadEvent = %+v, %v", ev, err)
	}
	if _, err := inbox.ReadEvent(strings.NewReader("nope")); err == nil {
		t.Error("ReadEvent took garbage")
	}
}
