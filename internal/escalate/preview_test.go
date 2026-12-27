package escalate_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ship/preview"
	"github.com/Charg/rotor/internal/ticket"
)

func previewRecord(t *testing.T, data string, edit func(*preview.Record)) {
	t.Helper()
	if _, err := preview.Update(data, ticket.JobID(7), func(r *preview.Record) error { edit(r); return nil }); err != nil {
		t.Fatal(err)
	}
}

// A job's preview delivery failing for an hour escalates once as deliver-failed, naming the job,
// logged on the job's key.
func TestPreviewDeliverFailedAfterAnHour(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusIdle)
	fail := func(tries int) {
		previewRecord(t, e.root, func(r *preview.Record) {
			r.Repo, r.Built = "app", sha1
			r.Delivery = &preview.Delivery{SHA: sha1, Attempts: tries, FirstFailure: t0, Error: "adb: device offline"}
		})
	}
	fail(1)
	for _, now := range []time.Time{t0, t0.Add(59 * time.Minute)} {
		e.at(now)
		e.run(t)
	}
	if got := e.core.Sent(addr); len(got) != 0 {
		t.Fatalf("sent before the hour: %q", got)
	}
	fail(6)
	e.at(t0.Add(time.Hour))
	e.run(t)
	fail(7)
	e.at(t0.Add(2 * time.Hour))
	e.run(t)
	want := "rotor: deliver-failed 00007 abc1234def56 (preview of job 00007) - failing since " + t0.Local().Format("2006-01-02 15:04") +
		" (6 tries), rotor keeps retrying: adb: device offline - see rotor job show 00007"
	if got := e.core.Sent(addr); len(got) != 1 || got[0] != want {
		t.Fatalf("sent %q, want %q", got, want)
	}
	evs, err := events.Read(e.root)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Ticket != "00007" || !strings.Contains(evs[0].Detail, "escalation deliver-failed delivered") {
		t.Errorf("events %+v", evs)
	}
}

// A pending preview escalation is dropped once the reap deletes the record, and kept while the
// record can't be read.
func TestPreviewDeliverFailedDropped(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusWorking)
	previewRecord(t, e.root, func(r *preview.Record) {
		r.Delivery = &preview.Delivery{SHA: sha1, Attempts: 9, FirstFailure: t0, Error: "offline"}
	})
	e.at(t0.Add(2 * time.Hour))
	e.run(t)
	if p := e.pending(t); len(p) != 1 || p[0] != "deliver-failed 00007 abc1234def56" {
		t.Fatalf("pending %v", p)
	}
	path := preview.Path(e.root, ticket.JobID(7))
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := e.relay.Run(t.Context()); len(res) != 1 || res[0].Err == nil {
		t.Fatalf("results with the record unreadable %+v", res)
	}
	if p := e.pending(t); len(p) != 1 {
		t.Fatalf("pending after an unreadable record %v", p)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	e.status(t, addr, hc.StatusIdle)
	res := e.run(t)
	if len(res) != 1 || res[0].State != escalate.Dropped || len(e.core.Sent(addr)) != 0 {
		t.Fatalf("results %+v, sent %q", res, e.core.Sent(addr))
	}
}

func TestDetectPreviews(t *testing.T) {
	recs := map[ticket.ID]preview.Record{
		ticket.JobID(9): {Delivery: &preview.Delivery{SHA: "n9", Attempts: 2, FirstFailure: t0.Add(-time.Hour)}},
		ticket.JobID(3): {Delivery: &preview.Delivery{SHA: "n3", Attempts: 2, FirstFailure: t0.Add(-2 * time.Hour)}},
		ticket.JobID(4): {Delivery: &preview.Delivery{SHA: "n4", Attempts: 1, FirstFailure: t0.Add(-time.Minute)}},
		ticket.JobID(5): {Delivery: &preview.Delivery{SHA: "n5"}},
		ticket.JobID(6): {Built: "n6"},
	}
	var got []string
	for _, e := range escalate.DetectPreviews(recs, t0) {
		got = append(got, e.String())
	}
	if strings.Join(got, ",") != "deliver-failed 00003 n3,deliver-failed 00009 n9" {
		t.Errorf("DetectPreviews = %q", got)
	}
}
