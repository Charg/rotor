package escalate_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ship"
)

const sha1 = "abc1234def5678abc1234def5678abc1234def56"

func shipRecord(t *testing.T, data string, edit func(*ship.Record)) {
	t.Helper()
	if _, err := ship.Update(data, "app", func(r *ship.Record) error { edit(r); return nil }); err != nil {
		t.Fatal(err)
	}
}

func (e *env) at(now time.Time) { e.relay.Now = func() time.Time { return now } }

func TestShipFailedOncePerSHA(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusIdle)
	e.at(t0)
	shipRecord(t, e.root, func(r *ship.Record) {
		r.Attempt = &ship.Attempt{SHA: sha1, Outcome: ship.Failed, Started: t0, Tail: "build: exit 2\nerror: undefined: foo"}
	})
	e.run(t)
	want := "rotor: ship-failed app abc1234def56 - build: exit 2 error: undefined: foo - see rotor ship status --repo app"
	if got := e.core.Sent(addr); len(got) != 1 || got[0] != want {
		t.Fatalf("sent %q, want %q", got, want)
	}
	// Not again: on the next pass, after a restart, nor when a requested rebuild of it fails too.
	e.run(t)
	e.relay = &escalate.Relay{Data: e.root, Project: "proj", Core: e.core, Now: e.relay.Now}
	e.run(t)
	shipRecord(t, e.root, func(r *ship.Record) {
		r.Attempt = &ship.Attempt{SHA: sha1, Outcome: ship.Failed, Started: t0.Add(time.Hour), Tail: "build: exit 2"}
	})
	e.run(t)
	if got := e.core.Sent(addr); len(got) != 1 {
		t.Fatalf("sent %q, want one line", got)
	}
	evs, err := events.Read(e.root)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Ticket != ship.EventKey("app") || !strings.Contains(evs[0].Detail, "escalation ship-failed delivered") {
		t.Errorf("events %+v", evs)
	}
}

func TestShipFailedDroppedOnceBuilt(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusWorking)
	shipRecord(t, e.root, func(r *ship.Record) { r.Attempt = &ship.Attempt{SHA: sha1, Outcome: ship.Failed, Started: t0} })
	e.run(t)
	if p := e.pending(t); len(p) != 1 || p[0] != "ship-failed app abc1234def56" {
		t.Fatalf("pending %v", p)
	}
	shipRecord(t, e.root, func(r *ship.Record) { r.Attempt = &ship.Attempt{SHA: "fff", Outcome: ship.Built, Started: t0} })
	e.status(t, addr, hc.StatusIdle)
	res := e.run(t)
	if len(res) != 1 || res[0].State != escalate.Dropped || len(e.core.Sent(addr)) != 0 {
		t.Fatalf("results %+v, sent %q", res, e.core.Sent(addr))
	}
}

func TestDeliverFailedAfterAnHour(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusIdle)
	fail := func(tries int) {
		shipRecord(t, e.root, func(r *ship.Record) {
			r.Delivery = &ship.Delivery{SHA: sha1, Attempts: tries, FirstFailure: t0, Error: "adb: device offline"}
		})
	}
	fail(1)
	for _, now := range []time.Time{t0, t0.Add(30 * time.Minute), t0.Add(59 * time.Minute)} {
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
	want := "rotor: deliver-failed app abc1234def56 - failing since " + t0.Local().Format("2006-01-02 15:04") +
		" (6 tries), rotor keeps retrying: adb: device offline - see rotor ship status --repo app"
	if got := e.core.Sent(addr); len(got) != 1 || got[0] != want {
		t.Fatalf("sent %q, want %q", got, want)
	}
}

func TestDeliveryRecoversBeforeTheHour(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusIdle)
	shipRecord(t, e.root, func(r *ship.Record) {
		r.Delivery = &ship.Delivery{SHA: sha1, Attempts: 3, FirstFailure: t0, Error: "offline"}
	})
	e.at(t0.Add(20 * time.Minute))
	e.run(t)
	shipRecord(t, e.root, func(r *ship.Record) { r.Delivery, r.Delivered = nil, sha1 })
	e.at(t0.Add(2 * time.Hour))
	e.run(t)
	if got := e.core.Sent(addr); len(got) != 0 {
		t.Fatalf("sent %q", got)
	}
	if p := e.pending(t); len(p) != 0 {
		t.Errorf("pending %v", p)
	}
}

func TestDetectShips(t *testing.T) {
	recs := map[string]ship.Record{
		"web": {Attempt: &ship.Attempt{SHA: "w1", Outcome: ship.Building}},
		"app": {Attempt: &ship.Attempt{SHA: "a1", Outcome: ship.Built},
			Delivery: &ship.Delivery{SHA: "a1"}},
		"api": {Attempt: &ship.Attempt{SHA: "p1", Outcome: ship.Failed},
			Delivery: &ship.Delivery{SHA: "p0", Attempts: 2, FirstFailure: t0.Add(-time.Hour)}},
	}
	var got []string
	for _, e := range escalate.DetectShips(recs, t0) {
		got = append(got, e.String())
	}
	if strings.Join(got, ",") != "ship-failed api p1,deliver-failed api p0" {
		t.Errorf("DetectShips = %q", got)
	}
}

// A ship record that can't be read keeps its queued escalation rather than dropping it.
func TestShipUnreadableKeepsQueued(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusWorking)
	shipRecord(t, e.root, func(r *ship.Record) { r.Attempt = &ship.Attempt{SHA: sha1, Outcome: ship.Failed} })
	e.run(t)
	if err := os.WriteFile(ship.Path(e.root, "app"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.status(t, addr, hc.StatusIdle)
	res := e.relay.Run(t.Context())
	if len(res) != 2 || res[0].Err == nil || res[1].State != escalate.Delivered {
		t.Fatalf("results %+v", res)
	}
}
