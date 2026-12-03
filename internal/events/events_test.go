package events_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/events"
)

func TestAppendAndRead(t *testing.T) {
	root := t.TempDir()
	ts := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	in := []events.Event{
		{TS: ts, Ticket: "00001/02", From: "draft", To: "ready", Actor: "human"},
		{Ticket: "00001/02", From: "ready", To: "in-progress", Actor: "rotor", Detail: "dispatched"},
	}
	for _, e := range in {
		if err := events.Append(root, e); err != nil {
			t.Fatal(err)
		}
	}
	got, err := events.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got[0].TS.Equal(ts) || got[1].TS.IsZero() || got[1].Detail != "dispatched" {
		t.Fatalf("Read = %+v", got)
	}

	data, err := os.ReadFile(events.Path(root))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 lines, got %q", data)
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &raw); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"ts", "ticket", "from", "to", "actor", "detail"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("line missing %q: %s", k, lines[0])
		}
	}
}

func TestReadMissing(t *testing.T) {
	got, err := events.Read(t.TempDir())
	if err != nil || got != nil {
		t.Fatalf("Read = %v, %v", got, err)
	}
}
