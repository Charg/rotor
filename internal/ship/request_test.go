package ship_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/ship"
)

func TestRequestBuild(t *testing.T) {
	data := t.TempDir()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := ship.RequestBuild(data, "app", "", now); err != nil {
		t.Fatal(err)
	}
	if err := ship.RequestBuild(data, "app", strings.Repeat("a", 40), now); err != nil {
		t.Fatal(err)
	}
	rec, _ := ship.Load(data, "app")
	if rec.Request == nil || rec.Request.SHA != strings.Repeat("a", 40) || !rec.Request.At.Equal(now) {
		t.Fatalf("request = %+v", rec.Request)
	}
	evs, _ := events.Read(data)
	if len(evs) != 2 || evs[0].Detail != "ship: build of the head requested" || evs[1].Ticket != ship.EventKey("app") {
		t.Errorf("events %+v", evs)
	}
}

func TestRedeliver(t *testing.T) {
	data := t.TempDir()
	a, b := strings.Repeat("a", 40), strings.Repeat("b", 40)
	if _, err := ship.Redeliver(data, "app", ""); !errors.Is(err, ship.ErrNotKept) {
		t.Fatalf("nothing kept: %v", err)
	}
	if _, err := ship.Update(data, "app", func(r *ship.Record) error {
		r.Builds = []ship.Kept{{SHA: a}, {SHA: b}}
		r.Delivery = &ship.Delivery{SHA: a, Started: time.Now()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ship.Redeliver(data, "app", "bbbb"); !errors.Is(err, ship.ErrDelivering) {
		t.Fatalf("while delivering: %v", err)
	}
	if _, err := ship.Update(data, "app", func(r *ship.Record) error { r.Delivery = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := ship.Redeliver(data, "app", "bbb"); !errors.Is(err, ship.ErrNotKept) {
		t.Errorf("a too short prefix: %v", err)
	}
	got, err := ship.Redeliver(data, "app", "bbbb")
	if err != nil || got != b {
		t.Fatalf("Redeliver = %s, %v", got, err)
	}
	if rec, _ := ship.Load(data, "app"); rec.Delivery == nil || rec.Delivery.SHA != b {
		t.Errorf("delivery = %+v", rec.Delivery)
	}
}
