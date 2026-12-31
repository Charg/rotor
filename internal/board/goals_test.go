package board

import (
	"os"
	"reflect"
	"syscall"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/testutil"
)

// Load reads each goal with its measure history, tick record and collected ticks, newest
// first; a draft goal's spend isn't read.
func TestLoadGoals(t *testing.T) {
	data := t.TempDir()
	testutil.WriteFile(t, data, "goals/port/goal.md", "---\nstatus: active\ndone_when: passing == total\nbudget: {total: 10}\n---\n# Port it\n")
	testutil.WriteFile(t, data, "goals/later/goal.md", "---\nstatus: draft\ndone_when: x\nbudget: {total: 5}\n---\n# Later\n")
	testutil.WriteFile(t, data, "state/director/port/measure.jsonl", "{\"ts\":\"2026-01-02T10:00:00Z\",\"passing\":3,\"total\":9}\n")
	testutil.WriteFile(t, data, "state/director/port/tick.json", "{\"n\":2,\"triggers\":[],\"since\":\"2026-01-02T10:00:00Z\",\"started\":\"2026-01-02T10:00:00Z\",\"state\":\"done\"}\n")
	testutil.WriteFile(t, data, "state/director/port/ticks/0001.json", "{\"n\":1,\"state\":\"done\",\"summary\":\"first\"}\n")
	testutil.WriteFile(t, data, "state/director/port/ticks/0002.json", "{\"n\":2,\"state\":\"failed\",\"problem\":\"no result\"}\n")
	f, err := Load(data)
	if err != nil || f.Err != nil {
		t.Fatal(err, f.Err)
	}
	if len(f.Goals) != 2 || f.Goals[0].Goal.Slug != "later" || f.Goals[1].Goal.Slug != "port" {
		t.Fatalf("goals %+v", f.Goals)
	}
	p := f.Goals[1]
	if len(p.Measures) != 1 || p.Measures[0].Passing != 3 || p.Tick == nil || p.Tick.N != 2 ||
		len(p.Ticks) != 2 || p.Ticks[0].N != 2 || p.Ticks[1].Summary != "first" {
		t.Errorf("port: %+v", p)
	}
}

// Load returns the goals LoadWithSpend does, but with no spend and without opening a transcript:
// here the transcript is a pipe nobody writes, so reading it would never return.
func TestLoadGoalsWithoutSpend(t *testing.T) {
	data, claude := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	testutil.WriteFile(t, data, "goals/port/goal.md", "---\nstatus: active\ndone_when: x\nbudget: {total: 10}\n---\n# Port it\n")
	testutil.WriteFile(t, data, "state/director/port/measure.jsonl", "{\"ts\":\"2026-01-02T10:00:00Z\",\"passing\":3,\"total\":9}\n")
	if err := events.Append(data, events.Event{Ticket: goal.EventKey("port"), Detail: "director tick 1 t5, session tick1"}); err != nil {
		t.Fatal(err)
	}
	opus, err := os.ReadFile("../cost/testdata/opus.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	transcript := testutil.WriteFile(t, claude, "projects/-wt/tick1.jsonl", string(opus))
	with, err := LoadWithSpend(data, cost.NewSpendCache(cost.ConfigDir(), data))
	if err != nil || with.Err != nil {
		t.Fatal(err, with.Err)
	}
	if len(with.Goals) != 1 || with.Goals[0].Spend == 0 {
		t.Fatalf("with spend: %+v, want one goal that spent", with.Goals)
	}

	if err := os.Remove(transcript); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(transcript, 0o600); err != nil {
		t.Fatal(err)
	}
	type loaded struct {
		f   Files
		err error
	}
	got := make(chan loaded, 1)
	go func() {
		f, err := Load(data)
		got <- loaded{f, err}
	}()
	select {
	case l := <-got:
		if l.err != nil || l.f.Err != nil {
			t.Fatal(l.err, l.f.Err)
		}
		want := with.Goals
		want[0].Spend = 0
		if !reflect.DeepEqual(l.f.Goals, want) {
			t.Errorf("goals %+v, want %+v", l.f.Goals, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Load read the transcript")
	}
}
