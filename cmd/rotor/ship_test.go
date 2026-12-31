package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/ship"
	"github.com/Charg/rotor/internal/ship/preview"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// shipRepo is a git repo with [ship] on and its data directory.
func shipRepo(t *testing.T) (repo, data string) {
	t.Helper()
	repo = testutil.GitRepo(t)
	testutil.WriteFile(t, repo, config.FileName, "[ship]\nbuild = [\"make apk\"]\ndeliver = [\"adb install $ROTOR_ARTIFACTS/app.apk\"]\n")
	return repo, dataDir(t, repo)
}

func repoName(t *testing.T, repo string) string {
	t.Helper()
	cfg, err := config.Load(repo)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Repo
}

func TestShipOff(t *testing.T) {
	repo := testutil.GitRepo(t)
	for _, args := range [][]string{{"ship"}, {"ship", "deliver"}, {"ship", "status"}} {
		_, _, err := run(t, append([]string{"-C", repo}, args...)...)
		if err == nil || !strings.Contains(err.Error(), "ship is off: add a [ship] section") {
			t.Errorf("rotor %s: %v", strings.Join(args, " "), err)
		}
	}
}

// rotor ship queues a build in the record, of the head or of --sha, even after a failure.
func TestShipRequestsBuild(t *testing.T) {
	repo, data := shipRepo(t)
	name := repoName(t, repo)
	head := testutil.Git(t, repo, "rev-parse", "HEAD")
	if _, err := ship.Update(data, name, func(r *ship.Record) error {
		r.Attempt = &ship.Attempt{SHA: head, Outcome: ship.Failed}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, "-C", repo, "ship")
	if err != nil || !strings.Contains(out, "build of the default branch's head queued") {
		t.Fatalf("rotor ship: %q, %v", out, err)
	}
	rec, _ := ship.Load(data, name)
	if rec.Request == nil || rec.Request.SHA != "" || rec.Request.At.IsZero() {
		t.Fatalf("request = %+v", rec.Request)
	}
	if d := ship.Next(rec, head, nil, nil); d.Step != ship.Build || d.SHA != head {
		t.Errorf("Next after the request = %+v, want a build of the failed head", d)
	}
	out, _, err = run(t, "-C", repo, "ship", "--sha", head[:8])
	if err != nil || !strings.Contains(out, "build of "+ship.Short(head)+" queued") {
		t.Fatalf("rotor ship --sha: %q, %v", out, err)
	}
	if rec, _ := ship.Load(data, name); rec.Request == nil || rec.Request.SHA != head {
		t.Fatalf("request = %+v, want the full sha", rec.Request)
	}
	if _, _, err := run(t, "-C", repo, "ship", "--sha", "nope"); err == nil || !strings.Contains(err.Error(), "no commit nope") {
		t.Errorf("unknown sha: %v", err)
	}
	t.Setenv("ROTOR_ROLE", "mgmt")
	if _, _, err := run(t, "-C", repo, "ship", "deliver"); err == nil || !strings.Contains(err.Error(), "only a person") {
		t.Errorf("mgmt's rotor ship deliver: %v", err)
	}
	t.Setenv("ROTOR_ROLE", "")
	t.Setenv("ROTOR_JOB", "00001")
	if _, _, err := run(t, "-C", repo, "ship"); err == nil || !strings.Contains(err.Error(), "only a person") {
		t.Errorf("a worker's rotor ship: %v", err)
	}
}

// rotor ship deliver queues a kept build's delivery, the newest by default; a pruned one fails
// naming the kept ones.
func TestShipDeliver(t *testing.T) {
	repo, data := shipRepo(t)
	name := repoName(t, repo)
	newest, older := strings.Repeat("a", 40), strings.Repeat("b", 40)
	if _, err := ship.Update(data, name, func(r *ship.Record) error {
		r.Builds = []ship.Kept{{SHA: newest}, {SHA: older}}
		r.Delivery = &ship.Delivery{SHA: newest, Attempts: 4, Error: "offline"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, "-C", repo, "ship", "deliver", "bbbbbbb")
	if err != nil || !strings.Contains(out, "delivery of "+ship.Short(older)+" queued") {
		t.Fatalf("deliver older: %q, %v", out, err)
	}
	if rec, _ := ship.Load(data, name); rec.Delivery == nil || rec.Delivery.SHA != older || rec.Delivery.Attempts != 0 {
		t.Fatalf("delivery = %+v", rec.Delivery)
	}
	if _, _, err := run(t, "-C", repo, "ship", "deliver"); err != nil {
		t.Fatal(err)
	}
	if rec, _ := ship.Load(data, name); rec.Delivery.SHA != newest {
		t.Fatalf("delivery = %+v, want the newest", rec.Delivery)
	}
	_, _, err = run(t, "-C", repo, "ship", "deliver", "cccccccc")
	if err == nil || !strings.Contains(err.Error(), "kept: aaaaaaaaaaaa, bbbbbbbbbbbb") {
		t.Errorf("deliver a pruned build: %v", err)
	}
}

func TestShipStatus(t *testing.T) {
	repo, data := shipRepo(t)
	name := repoName(t, repo)
	at := time.Date(2026, 5, 6, 7, 8, 0, 0, time.Local)
	a, b, c := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	if _, err := ship.Update(data, name, func(r *ship.Record) error {
		*r = ship.Record{Shipped: a, ShippedAt: at,
			Attempt:   &ship.Attempt{SHA: c, Outcome: ship.Failed, Started: at, Ended: at.Add(time.Minute), Tail: "make: *** [apk] Error 1"},
			Builds:    []ship.Kept{{SHA: a, At: at}, {SHA: b, At: at.Add(-time.Hour)}},
			Delivery:  &ship.Delivery{SHA: a, Attempts: 2, FirstFailure: at, Next: at.Add(2 * time.Minute), Error: "adb: device offline"},
			Delivered: b, DeliveredAt: at.Add(-time.Hour),
			Request: &ship.Request{At: at}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, "-C", repo, "ship", "status")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"repo       " + name,
		"shipped    aaaaaaaaaaaa at 2026-05-06 07:08",
		"attempt    cccccccccccc failed, started 2026-05-06 07:08, ended 2026-05-06 07:09",
		"make: *** [apk] Error 1",
		"delivery   aaaaaaaaaaaa failed 2 tries since 2026-05-06 07:08, next try at 2026-05-06 07:10: adb: device offline",
		"delivered  bbbbbbbbbbbb at 2026-05-06 06:08",
		"request    build of the head, asked at 2026-05-06 07:08",
		"kept       aaaaaaaaaaaa built 2026-05-06 07:08",
		"           bbbbbbbbbbbb built 2026-05-06 06:08",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	out, _, err = run(t, "-C", repo, "ship", "status", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Repo string `json:"repo"`
		ship.Record
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("--json: %v\n%s", err, out)
	}
	if got.Repo != name || got.Shipped != a || got.Attempt.Outcome != ship.Failed || len(got.Builds) != 2 || got.Delivery.Attempts != 2 {
		t.Errorf("--json = %+v", got)
	}
}

func TestShipStatusEmpty(t *testing.T) {
	repo, _ := shipRepo(t)
	out, _, err := run(t, "-C", repo, "ship", "status")
	if err != nil || !strings.Contains(out, "shipped    nothing yet") || !strings.Contains(out, "delivery   none pending") || !strings.Contains(out, "kept       none") {
		t.Fatalf("status: %q, %v", out, err)
	}
}

// rotor ship run, what a ship terminal runs: a build, a failed build, a delivery, and its flags.
func TestShipRun(t *testing.T) {
	repo := testutil.GitRepo(t)
	toml := func(build string) {
		testutil.WriteFile(t, repo, config.FileName, "[ship]\nbuild = ['"+build+"']\ndeliver = ['test -s \"$ROTOR_ARTIFACTS/app.apk\"']\n")
	}
	toml("echo apk > \"$ROTOR_ARTIFACTS/app.apk\"")
	data, name := dataDir(t, repo), repoName(t, repo)
	head := testutil.Git(t, repo, "rev-parse", "HEAD")
	for _, args := range [][]string{{}, {"--sha", "HEAD", "--deliver", "HEAD"}} {
		if _, _, err := run(t, append([]string{"-C", repo, "ship", "run"}, args...)...); err == nil || !strings.Contains(err.Error(), "give one of --sha and --deliver") {
			t.Errorf("ship run %q: %v", args, err)
		}
	}
	if _, _, err := run(t, "-C", repo, "ship", "run", "--sha", "../../.."); err == nil || !strings.Contains(err.Error(), "no commit ../../..") {
		t.Errorf("ship run with a path: %v", err)
	}
	if _, _, err := run(t, "-C", repo, "ship", "run", "--sha", "HEAD"); err != nil {
		t.Fatal(err)
	}
	rec, _ := ship.Load(data, name)
	if rec.Shipped != head || rec.Attempt.Outcome != ship.Built || rec.Delivery == nil {
		t.Fatalf("record after the build = %+v", rec)
	}
	if _, _, err := run(t, "-C", repo, "ship", "run", "--deliver", head[:10]); err != nil {
		t.Fatal(err)
	}
	if rec, _ := ship.Load(data, name); rec.Delivered != head || rec.Delivery != nil {
		t.Fatalf("record after the delivery = %+v", rec)
	}
	toml("exit 3")
	_, _, err := run(t, "-C", repo, "ship", "run", "--sha", head)
	if err == nil || !strings.Contains(err.Error(), "build of "+ship.Short(head)+" failed") {
		t.Fatalf("a failed build: %v", err)
	}
	if rec, _ := ship.Load(data, name); rec.Attempt.Outcome != ship.Failed || rec.Shipped != head {
		t.Errorf("record after the failure = %+v", rec)
	}
}

// rotor ship run --job, what a previewer terminal runs: the job's preview built in its worktree with
// ROTOR_JOB set, then delivered.
func TestShipRunPreview(t *testing.T) {
	repo := testutil.GitRepo(t)
	testutil.WriteFile(t, repo, config.FileName, "[preview]\nbuild = ['echo apk > \"$ROTOR_ARTIFACTS/app-j$ROTOR_JOB.apk\"']\n"+
		"deliver = ['test -s \"$ROTOR_ARTIFACTS/app-j$ROTOR_JOB.apk\"']\n")
	data := dataDir(t, repo)
	testutil.WriteFile(t, data, "jobs/x-00007/spec.md", "---\nstatus: merging\nbranch: main\nworktree: "+repo+"\n---\n# X\n")
	head := testutil.Git(t, repo, "rev-parse", "HEAD")
	if _, _, err := run(t, "-C", repo, "ship", "run", "--job", "00007/01", "--sha", "HEAD"); err == nil || !strings.Contains(err.Error(), "not a job") {
		t.Errorf("ship run --job of a ticket: %v", err)
	}
	if _, _, err := run(t, "-C", repo, "ship", "run", "--job", "00007", "--sha", "HEAD"); err != nil {
		t.Fatal(err)
	}
	id := ticket.JobID(7)
	rec, _ := preview.Load(data, id)
	if rec.Built != head || rec.Gate(head) != preview.GateReady {
		t.Fatalf("record after the build = %+v", rec)
	}
	cfg, err := config.Load(repo)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Data = data
	if _, err := os.Stat(filepath.Join(preview.ArtifactsDir(cfg, id), "app-j00007.apk")); err != nil {
		t.Fatalf("artifact: %v", err)
	}
	if _, _, err := run(t, "-C", repo, "ship", "run", "--job", "00007", "--deliver", head); err != nil {
		t.Fatal(err)
	}
	if rec, _ := preview.Load(data, id); rec.Delivered != head {
		t.Fatalf("record after the delivery = %+v", rec)
	}
}
