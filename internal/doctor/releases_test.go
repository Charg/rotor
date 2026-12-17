package doctor_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/doctor"
)

func releaseServer(t *testing.T, delay time.Duration) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var agents []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		agents = append(agents, r.Header.Get("User-Agent"))
		mu.Unlock()
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		switch r.URL.Path {
		case "/core/latest.json":
			_, _ = w.Write([]byte(`{"version":"0.1.23","notes":"x"}`))
		case "/app/latest.json":
			_, _ = w.Write([]byte(`{"version":"0.1.21","core_min":"0.1.23"}`))
		case "/-/package/@anthropic-ai/claude-code/dist-tags":
			_, _ = w.Write([]byte(`{"latest":"2.1.350","stable":"2.1.345","next":"2.2.0"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &agents
}

func TestFetcher(t *testing.T) {
	srv, agents := releaseServer(t, 0)
	at := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	f := &doctor.Fetcher{
		GH: fakeGH{
			"release view --repo github.com/Charg/rotor --json tagName": {out: `{"tagName":"v0.6.0"}`},
			"release view --repo github.com/cli/cli --json tagName":     {out: `{"tagName":"v2.108.0"}`},
		},
		HTTP: srv.Client(), Version: "0.5.0", HerdrURL: srv.URL, NPMURL: srv.URL,
		Now: func() time.Time { return at },
	}
	for _, c := range []struct {
		src           doctor.Source
		want, coreMin string
	}{
		{doctor.RotorSource, "v0.6.0", ""},
		{doctor.GHSource, "v2.108.0", ""},
		{doctor.CoreSource, "0.1.23", ""},
		{doctor.AppSource, "0.1.21", "0.1.23"},
		{doctor.NPMTag{Package: doctor.ClaudePackage, Tag: "latest"}, "2.1.350", ""},
		{doctor.NPMTag{Package: doctor.ClaudePackage, Tag: "stable"}, "2.1.345", ""},
	} {
		rel, err := f.Latest(t.Context(), c.src)
		if err != nil {
			t.Fatalf("%s: %v", c.src.Key(), err)
		}
		if rel.Version != c.want || rel.CoreMin != c.coreMin || !rel.FetchedAt.Equal(at) {
			t.Errorf("%s = %+v, want %s core_min %q", c.src.Key(), rel, c.want, c.coreMin)
		}
	}
	for _, ua := range *agents {
		if ua != "rotor/0.5.0" {
			t.Errorf("User-Agent %q, want rotor/0.5.0", ua)
		}
	}
	if _, err := f.Latest(t.Context(), doctor.NPMTag{Package: doctor.ClaudePackage, Tag: "beta"}); err == nil {
		t.Error("a missing dist-tag: no error")
	}
	if _, err := f.Latest(t.Context(), doctor.HerdrManifest{Channel: "nope"}); err == nil {
		t.Error("a 404 manifest: no error")
	}
}

func TestLatestAllTimeout(t *testing.T) {
	srv, _ := releaseServer(t, time.Minute)
	f := &doctor.Fetcher{HTTP: srv.Client(), HerdrURL: srv.URL, NPMURL: srv.URL}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	got := doctor.LatestAll(ctx, f, []doctor.Source{doctor.CoreSource, doctor.AppSource})
	if time.Since(start) > 10*time.Second {
		t.Errorf("LatestAll took %s", time.Since(start))
	}
	for src, l := range got {
		if v := doctor.Judge("0.1.22", l.Release, l.Err); v.Kind != doctor.Unknown {
			t.Errorf("%s after a timeout: %+v, want Unknown", src.Key(), v)
		}
	}
	if len(got) != 2 {
		t.Errorf("LatestAll answered %d sources, want 2", len(got))
	}
}

// countingReleases answers every source with version and counts its calls.
type countingReleases struct {
	mu      sync.Mutex
	version string
	calls   int
	err     error
}

func (c *countingReleases) Latest(context.Context, doctor.Source) (doctor.Release, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if c.err != nil {
		return doctor.Release{}, c.err
	}
	return doctor.Release{Version: c.version}, nil
}

func TestCache(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	path := filepath.Join(t.TempDir(), "rotor", "releases.json")
	inner := &countingReleases{version: "0.1.23"}
	c := &doctor.Cache{Inner: inner, Path: path, Now: clock}

	rel, err := c.Latest(t.Context(), doctor.CoreSource)
	if err != nil || rel.Version != "0.1.23" || inner.calls != 1 {
		t.Fatalf("first lookup: %+v %v, %d calls", rel, err, inner.calls)
	}
	var file struct {
		Releases map[string]doctor.Release `json:"releases"`
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &file); err != nil || file.Releases["herdr:core"].Version != "0.1.23" {
		t.Fatalf("cache file %s: %v", b, err)
	}

	// Fresh: no lookup.
	now = now.Add(time.Hour)
	inner.version = "0.1.24"
	if rel, _ := c.Latest(t.Context(), doctor.CoreSource); rel.Version != "0.1.23" || inner.calls != 1 {
		t.Errorf("fresh entry: %+v, %d calls", rel, inner.calls)
	}

	// Offline: never the network, even when stale or missing.
	now = now.Add(doctor.CacheTTL)
	off := &doctor.Cache{Inner: inner, Path: path, Mode: doctor.Offline, Now: clock}
	if rel, err := off.Latest(t.Context(), doctor.CoreSource); err != nil || rel.Version != "0.1.23" {
		t.Errorf("offline stale: %+v %v", rel, err)
	}
	if _, err := off.Latest(t.Context(), doctor.AppSource); !errors.Is(err, doctor.ErrNotCached) {
		t.Errorf("offline missing: %v, want ErrNotCached", err)
	}
	if inner.calls != 1 {
		t.Errorf("offline looked up %d times", inner.calls-1)
	}
	if got := doctor.CachedRotor(path); got != "" {
		t.Errorf("CachedRotor with no rotor entry = %q", got)
	}

	// Stale: refreshed.
	if rel, _ := c.Latest(t.Context(), doctor.CoreSource); rel.Version != "0.1.24" || inner.calls != 2 {
		t.Errorf("stale entry: %+v, %d calls", rel, inner.calls)
	}

	// Refresh: always looks up.
	ref := &doctor.Cache{Inner: inner, Path: path, Mode: doctor.Refresh, Now: clock}
	inner.version = "0.1.25"
	if rel, _ := ref.Latest(t.Context(), doctor.CoreSource); rel.Version != "0.1.25" || inner.calls != 3 {
		t.Errorf("refresh: %+v, %d calls", rel, inner.calls)
	}

	// A failed lookup isn't cached and doesn't clobber the entry.
	inner.err = errors.New("offline")
	if _, err := ref.Latest(t.Context(), doctor.CoreSource); err == nil {
		t.Error("failed lookup: no error")
	}
	if rel, _ := off.Latest(t.Context(), doctor.CoreSource); rel.Version != "0.1.25" {
		t.Errorf("after a failed lookup the cache holds %+v", rel)
	}

	inner.err = nil
	inner.version = "v0.6.0"
	if _, err := c.Latest(t.Context(), doctor.RotorSource); err != nil {
		t.Fatal(err)
	}
	if got := doctor.CachedRotor(path); got != "v0.6.0" {
		t.Errorf("CachedRotor = %q, want v0.6.0", got)
	}
}

func TestResolveMode(t *testing.T) {
	t.Setenv(doctor.NoUpdateCheckEnv, "")
	if doctor.ResolveMode(false, false) != doctor.Normal || doctor.ResolveMode(true, false) != doctor.Refresh ||
		doctor.ResolveMode(true, true) != doctor.Offline {
		t.Error("flags")
	}
	t.Setenv(doctor.NoUpdateCheckEnv, "1")
	if doctor.ResolveMode(true, false) != doctor.Offline {
		t.Error("ROTOR_NO_UPDATE_CHECK=1 doesn't force offline")
	}
}

func TestCachePath(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", "/x/cache")
	if p, _ := doctor.CachePath(); p != "/x/cache/rotor/releases.json" {
		t.Errorf("CachePath = %s", p)
	}
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("HOME", "/h")
	if p, _ := doctor.CachePath(); p != "/h/.cache/rotor/releases.json" {
		t.Errorf("CachePath = %s", p)
	}
}
