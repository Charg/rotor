package preview_test

import (
	"testing"

	"github.com/Charg/rotor/internal/ship/preview"
	"github.com/Charg/rotor/internal/ticket"
)

func TestGate(t *testing.T) {
	at := func(sha string, o preview.Outcome, bounced bool) preview.Record {
		return preview.Record{Attempt: &preview.Attempt{SHA: sha, Outcome: o, Bounced: bounced}}
	}
	for _, tc := range []struct {
		name string
		rec  preview.Record
		head string
		want preview.Gate
	}{
		{"no attempt", preview.Record{}, "h", preview.GateWait},
		{"no head", at("h", preview.Built, false), "", preview.GateWait},
		{"building", at("h", preview.Building, false), "h", preview.GateWait},
		{"built", at("h", preview.Built, false), "h", preview.GateReady},
		{"skipped", at("h", preview.Skipped, false), "h", preview.GateReady},
		{"built at another head", at("old", preview.Built, false), "h", preview.GateWait},
		{"failed", at("h", preview.Failed, false), "h", preview.GateFailed},
		{"failed and sent back", at("h", preview.Failed, true), "h", preview.GateWait},
	} {
		if got := tc.rec.Gate(tc.head); got != tc.want {
			t.Errorf("%s: Gate = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestUpdateLoadAll(t *testing.T) {
	data := t.TempDir()
	id := ticket.JobID(7)
	if recs, _, err := preview.LoadAll(data); err != nil || len(recs) != 0 {
		t.Fatalf("LoadAll of none = %v, %v", recs, err)
	}
	if _, err := preview.Update(data, id, func(r *preview.Record) error { r.Built = "h"; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := preview.MarkBounced(data, id, "h"); err != nil {
		t.Fatal(err)
	}
	recs, bad, err := preview.LoadAll(data)
	if err != nil || len(bad) != 0 || recs[id].Built != "h" || !preview.Exists(data, id) || !recs[id].Ran() {
		t.Fatalf("LoadAll = %v, %v, %v", recs, bad, err)
	}
}
