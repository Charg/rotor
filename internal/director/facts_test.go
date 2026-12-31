package director_test

import (
	"slices"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/testutil"
)

func TestFromLog(t *testing.T) {
	root := t.TempDir()
	write := func(serial, status, extra string) {
		testutil.WriteFile(t, root, "jobs/j-"+serial+"/spec.md", "---\nstatus: "+status+"\n"+extra+"---\n\n# J\n")
	}
	write("00001", "done", "goal: port\ncreated_by: tick 1\n")
	write("00002", "failed", "goal: port\ncreated_by: tick 1\n")
	write("00003", "ready", "goal: port\ncreated_by: tick 2\n")
	write("00004", "ready", "goal: port\n")
	write("00005", "failed", "")
	testutil.WriteFile(t, root, "goals/port/goal.md", "---\nstatus: active\ndone_when: x\nbudget:\n  total: 100\n---\n\n# port - P\n")
	store, err := job.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	g, err := goal.Load(root, "port")
	if err != nil {
		t.Fatal(err)
	}
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	evs := []events.Event{
		{TS: at(0), Ticket: goal.EventKey("port"), From: "draft", To: "active", Actor: "human"},
		{TS: at(1), Ticket: "00002", From: "in-progress", To: "failed"},
		{TS: at(2), Ticket: "00001", From: "merging", To: "done"},
		{TS: at(3), Ticket: goal.EventKey("port"), Detail: director.StartNote(1, "t1", "s1")},
		{TS: at(4), Ticket: "00005", From: "in-progress", To: "failed"},
		{TS: at(5), Ticket: "00002", From: "review", To: "in-progress"},
		{TS: at(6), Ticket: "00002", From: "in-progress", To: "failed"},
		{TS: at(7), Ticket: "00009/01", To: "draft", Detail: "concern raised by 00003/01"},
		{TS: at(8), Ticket: "00009/02", To: "draft", Detail: "concern raised by 00005"},
		{TS: at(9), Ticket: goal.EventKey("port"), Detail: director.WarnDetail(80, 100)},
		{TS: at(10), Ticket: goal.EventKey("port"), Detail: director.StartNote(2, "t2", "")},
	}
	measures := []goal.Point{{TS: at(1), Passing: 3}, {TS: at(2), Passing: 5}, {TS: at(3), Passing: 4}, {TS: at(4), Err: "boom"}}
	lf := director.FromLog(evs, store.Jobs, g, at(3), measures)
	var pending []string
	for _, p := range lf.Pending {
		pending = append(pending, p.String())
	}
	if want := []string{"job-sent-back 00002", "job-failed 00002", "job-concern 00003"}; !slices.Equal(pending, want) {
		t.Errorf("pending = %q, want %q", pending, want)
	}
	if lf.FailStreak != 1 || !lf.Resumed.Equal(at(0)) || !lf.Floor.Equal(at(2)) || lf.DoneSinceBest != 0 {
		t.Errorf("streak %d, resumed %v, floor %v, done since best %d", lf.FailStreak, lf.Resumed, lf.Floor, lf.DoneSinceBest)
	}
	if !lf.Warned || lf.Ready != 2 || lf.Created != 3 || lf.Ticks != 2 {
		t.Errorf("warned %v, ready %d, created %d, ticks %d", lf.Warned, lf.Ready, lf.Created, lf.Ticks)
	}
}
