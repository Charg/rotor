package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/ship"
)

func shipConfig() config.Config {
	c := config.Default("/repo")
	c.Ship = config.Ship{Build: []string{"just apk"}, Deliver: []string{"adb install"}, Timeout: time.Minute, Keep: 5}
	return c
}

func (b *actionBoard) shipRecord(t *testing.T, r ship.Record) {
	t.Helper()
	if _, err := ship.Update(b.root, "repo", func(rec *ship.Record) error { *rec = r; return nil }); err != nil {
		t.Fatal(err)
	}
	b.reload(t)
}

func (b *actionBoard) headerLine() string {
	return ansi.Strip(strings.Split(b.Render(), "\n")[0])
}

// The header shows the repo's ship state from its record.
func TestShipHeader(t *testing.T) {
	b := newActionBoard(t, Options{Config: shipConfig()})
	a, c := strings.Repeat("a", 40), strings.Repeat("c", 40)
	if h := b.headerLine(); strings.Contains(h, "ship") {
		t.Errorf("header before any build: %q", h)
	}
	retry := time.Date(2026, 1, 2, 14, 5, 0, 0, time.Local)
	for _, tc := range []struct {
		rec  ship.Record
		want string
	}{
		{ship.Record{Shipped: a}, "ship aaaaaaa ✓"},
		{ship.Record{Shipped: a, Attempt: &ship.Attempt{SHA: c, Outcome: ship.Building}}, "building ccccccc"},
		{ship.Record{Shipped: a, Attempt: &ship.Attempt{SHA: c, Outcome: ship.Failed}}, "ship failed ccccccc"},
		{ship.Record{Shipped: a, Delivery: &ship.Delivery{SHA: a}}, "delivering aaaaaaa"},
		{ship.Record{Shipped: a, Delivery: &ship.Delivery{SHA: a, Attempts: 2, Next: retry}}, "delivering aaaaaaa (retry 14:05)"},
	} {
		b.shipRecord(t, tc.rec)
		if h := b.headerLine(); !strings.Contains(h, tc.want) {
			t.Errorf("header %q lacks %q", h, tc.want)
		}
	}
}

// Without [ship] the header shows nothing of a record, and S says ship is off.
func TestShipOffBoard(t *testing.T) {
	b := newActionBoard(t, Options{Config: config.Default("/repo")})
	b.shipRecord(t, ship.Record{Shipped: strings.Repeat("a", 40)})
	if h := b.headerLine(); strings.Contains(h, "ship") {
		t.Errorf("header %q", h)
	}
	if hasHint(b.helpHints(), "S rebuild") {
		t.Errorf("hints %v", b.helpHints())
	}
	b.keys(t, "S")
	b.wantNotice(t, "S: ship is off", true)
}

// S and L write the same request to the record as rotor ship and rotor ship deliver.
func TestShipKeys(t *testing.T) {
	b := newActionBoard(t, Options{Config: shipConfig()})
	for _, h := range []string{"S rebuild", "L redeliver"} {
		if !hasHint(b.helpHints(), h) {
			t.Errorf("help lacks %q: %v", h, b.helpHints())
		}
	}
	a, older := strings.Repeat("a", 40), strings.Repeat("b", 40)
	b.shipRecord(t, ship.Record{Shipped: a, Builds: []ship.Kept{{SHA: a}, {SHA: older}},
		Delivery: &ship.Delivery{SHA: older, Attempts: 3, Error: "offline"}})

	b.keys(t, "S", "y")
	b.wantNotice(t, "build of repo queued", false)
	cli := t.TempDir()
	if err := ship.RequestBuild(cli, "repo", "", now); err != nil {
		t.Fatal(err)
	}
	got, _ := ship.Load(b.root, "repo")
	want, _ := ship.Load(cli, "repo")
	if got.Request == nil || *got.Request != *want.Request {
		t.Errorf("request %+v, want %+v", got.Request, want.Request)
	}

	b.keys(t, "L", "y")
	b.wantNotice(t, "delivery of repo aaaaaaa queued", false)
	if got, _ := ship.Load(b.root, "repo"); got.Delivery == nil || *got.Delivery != (ship.Delivery{SHA: a}) {
		t.Errorf("delivery %+v, want the newest build's, fresh", got.Delivery)
	}
}

func TestShipKeysReadOnly(t *testing.T) {
	b := newActionBoard(t, Options{Config: shipConfig(), ReadOnly: true})
	b.keys(t, "S")
	b.wantNotice(t, "S: read-only board", true)
	if got, _ := ship.Load(b.root, "repo"); got.Request != nil {
		t.Errorf("request %+v", got.Request)
	}
}
