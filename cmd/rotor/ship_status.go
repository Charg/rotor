package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/ship"
)

// shipStatus is rotor ship status --json: the repo and its record.
type shipStatus struct {
	Repo string `json:"repo"`
	ship.Record
}

// printShipStatus writes repo's record for a person, or as JSON.
func printShipStatus(w io.Writer, repo string, r ship.Record, asJSON bool) error {
	if asJSON {
		b, err := json.MarshalIndent(shipStatus{Repo: repo, Record: r}, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(w, string(b))
		return err
	}
	at := func(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }
	line := func(k, v string) { fmt.Fprintf(w, "%-10s %s\n", k, v) }
	line("repo", repo)
	if r.Shipped == "" {
		line("shipped", "nothing yet")
	} else {
		line("shipped", ship.Short(r.Shipped)+" at "+at(r.ShippedAt))
	}
	if a := r.Attempt; a != nil {
		v := ship.Short(a.SHA) + " " + string(a.Outcome) + ", started " + at(a.Started)
		if !a.Ended.IsZero() {
			v += ", ended " + at(a.Ended)
		}
		line("attempt", v)
		for l := range strings.SplitSeq(strings.TrimRight(a.Tail, "\n"), "\n") {
			if l != "" {
				line("", l)
			}
		}
	}
	switch d := r.Delivery; {
	case d == nil:
		line("delivery", "none pending")
	case r.Delivering():
		line("delivery", ship.Short(d.SHA)+" under way since "+at(d.Started))
	case d.Attempts == 0:
		line("delivery", ship.Short(d.SHA)+" due now")
	default:
		line("delivery", fmt.Sprintf("%s failed %d tries since %s, next try at %s: %s", ship.Short(d.SHA), d.Attempts,
			at(d.FirstFailure), at(d.Next), strings.Join(strings.Fields(d.Error), " ")))
	}
	if r.Delivered != "" {
		line("delivered", ship.Short(r.Delivered)+" at "+at(r.DeliveredAt))
	}
	if q := r.Request; q != nil {
		what := "the head"
		if q.SHA != "" {
			what = ship.Short(q.SHA)
		}
		line("request", "build of "+what+", asked at "+at(q.At))
	}
	if len(r.Builds) == 0 {
		line("kept", "none")
	}
	for i, b := range r.Builds {
		k := ""
		if i == 0 {
			k = "kept"
		}
		line(k, ship.Short(b.SHA)+" built "+at(b.At))
	}
	return nil
}
