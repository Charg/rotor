package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Source is where a tool's latest release is looked up: GitHubRelease, HerdrManifest or NPMTag.
type Source interface {
	// Key names the source in the release cache.
	Key() string
}

// GitHubRelease is a GitHub repository's latest release, asked through gh. Host is explicit, so
// a project on GitHub Enterprise Server still asks github.com about rotor and gh.
type GitHubRelease struct {
	Host string // e.g. github.com
	Repo string // owner/name
}

// Key implements Source.
func (s GitHubRelease) Key() string { return "github:" + s.Host + "/" + s.Repo }

// HerdrManifest is herdr's release manifest for a channel, "core" or "app":
// https://releases.herdr.dev/<channel>/latest.json.
type HerdrManifest struct {
	Channel string
}

// Key implements Source.
func (s HerdrManifest) Key() string { return "herdr:" + s.Channel }

// NPMTag is an npm package's version on a dist-tag (latest, stable).
type NPMTag struct {
	Package string
	Tag     string
}

// Key implements Source.
func (s NPMTag) Key() string { return "npm:" + s.Package + "@" + s.Tag }

// Well-known sources.
var (
	RotorSource = GitHubRelease{Host: "github.com", Repo: "Charg/rotor"}
	GHSource    = GitHubRelease{Host: "github.com", Repo: "cli/cli"}
	CoreSource  = HerdrManifest{Channel: "core"}
	AppSource   = HerdrManifest{Channel: "app"}
)

// ClaudePackage is Claude Code's npm package.
const ClaudePackage = "@anthropic-ai/claude-code"

// Release is a source's latest release.
type Release struct {
	Version string `json:"version"`
	// CoreMin is the oldest herdr-core the release works with (the app's manifest), "" otherwise.
	CoreMin   string    `json:"core_min,omitempty"`
	FetchedAt time.Time `json:"fetched_at"`
}

// Releases looks up a source's latest release. Fetcher asks the network, Cache wraps one with
// the host-wide cache; tests use a fake.
type Releases interface {
	Latest(ctx context.Context, s Source) (Release, error)
}

// LookupTimeout bounds all of doctor's release lookups together.
const LookupTimeout = 5 * time.Second

// Lookup is one source's answer from LatestAll.
type Lookup struct {
	Release Release
	Err     error
}

// LatestAll looks every source up at once under one LookupTimeout deadline. A nil r answers every
// source with an error.
func LatestAll(ctx context.Context, r Releases, srcs []Source) map[Source]Lookup {
	out := make(map[Source]Lookup, len(srcs))
	if r == nil {
		for _, s := range srcs {
			out[s] = Lookup{Err: errors.New("no release lookup")}
		}
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, LookupTimeout)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, s := range srcs {
		mu.Lock()
		_, seen := out[s]
		out[s] = Lookup{}
		mu.Unlock()
		if seen {
			continue
		}
		wg.Go(func() {
			rel, err := r.Latest(ctx, s)
			mu.Lock()
			out[s] = Lookup{Release: rel, Err: err}
			mu.Unlock()
		})
	}
	wg.Wait()
	return out
}

// Default endpoints of Fetcher.
const (
	HerdrReleasesURL = "https://releases.herdr.dev"
	NPMRegistryURL   = "https://registry.npmjs.org"
)

// Fetcher looks releases up on the network: GitHub through gh, herdr's manifests and npm over
// HTTP. It sends nothing identifying beyond a rotor/<version> User-Agent.
type Fetcher struct {
	GH   GH
	HTTP *http.Client
	// Version is rotor's, for the User-Agent.
	Version string
	// HerdrURL and NPMURL override the endpoints (tests); "" is the default.
	HerdrURL, NPMURL string
	// Now is the clock (time.Now when nil).
	Now func() time.Time
}

var _ Releases = (*Fetcher)(nil)

// Latest implements Releases.
func (f *Fetcher) Latest(ctx context.Context, s Source) (Release, error) {
	var rel Release
	var err error
	switch s := s.(type) {
	case GitHubRelease:
		rel, err = f.github(ctx, s)
	case HerdrManifest:
		rel, err = f.herdr(ctx, s)
	case NPMTag:
		rel, err = f.npm(ctx, s)
	default:
		return Release{}, fmt.Errorf("unknown release source %T", s)
	}
	if err != nil {
		return Release{}, err
	}
	rel.FetchedAt = now(f.Now)
	return rel, nil
}

func (f *Fetcher) github(ctx context.Context, s GitHubRelease) (Release, error) {
	if f.GH == nil {
		return Release{}, errors.New("no gh")
	}
	out, err := f.GH.Run(ctx, "", "release", "view", "--repo", s.Host+"/"+s.Repo, "--json", "tagName")
	if err != nil {
		return Release{}, err
	}
	var v struct {
		TagName string `json:"tagName"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return Release{}, fmt.Errorf("decode %s's latest release: %w", s.Repo, err)
	}
	if v.TagName == "" {
		return Release{}, fmt.Errorf("%s has no latest release", s.Repo)
	}
	return Release{Version: v.TagName}, nil
}

func (f *Fetcher) herdr(ctx context.Context, s HerdrManifest) (Release, error) {
	base := cmpOr(f.HerdrURL, HerdrReleasesURL)
	var m struct {
		Version string `json:"version"`
		CoreMin string `json:"core_min"`
	}
	if err := f.getJSON(ctx, base+"/"+url.PathEscape(s.Channel)+"/latest.json", &m); err != nil {
		return Release{}, err
	}
	if m.Version == "" {
		return Release{}, fmt.Errorf("herdr's %s manifest has no version", s.Channel)
	}
	return Release{Version: m.Version, CoreMin: m.CoreMin}, nil
}

func (f *Fetcher) npm(ctx context.Context, s NPMTag) (Release, error) {
	base := cmpOr(f.NPMURL, NPMRegistryURL)
	var tags map[string]string
	if err := f.getJSON(ctx, base+"/-/package/"+s.Package+"/dist-tags", &tags); err != nil {
		return Release{}, err
	}
	v := tags[s.Tag]
	if v == "" {
		return Release{}, fmt.Errorf("%s has no %s tag", s.Package, s.Tag)
	}
	return Release{Version: v}, nil
}

func (f *Fetcher) getJSON(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "rotor/"+cmpOr(f.Version, "dev"))
	req.Header.Set("Accept", "application/json")
	client := f.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", u, resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out); err != nil {
		return fmt.Errorf("decode %s: %w", u, err)
	}
	return nil
}

// Mode is how Cache uses the network.
type Mode int

// Cache modes.
const (
	// Normal uses a fresh cached release and looks up the rest.
	Normal Mode = iota
	// Refresh ignores the cache on read and writes what it looks up.
	Refresh
	// Offline never touches the network: it answers from the cache, whatever its age.
	Offline
)

// NoUpdateCheckEnv, set to 1, makes every release lookup offline (ResolveMode).
const NoUpdateCheckEnv = "ROTOR_NO_UPDATE_CHECK"

// ResolveMode is the mode for doctor's --refresh and --offline flags: offline wins, and
// $ROTOR_NO_UPDATE_CHECK=1 forces it.
func ResolveMode(refresh, offline bool) Mode {
	switch {
	case offline || os.Getenv(NoUpdateCheckEnv) == "1":
		return Offline
	case refresh:
		return Refresh
	}
	return Normal
}

// CacheTTL is how long a cached release is fresh.
const CacheTTL = 6 * time.Hour

// ErrNotCached is an offline lookup's error for a source the cache has no release of.
var ErrNotCached = errors.New("offline, and no release cached")

// CachePath is the host-wide release cache: $XDG_CACHE_HOME/rotor/releases.json, else
// ~/.cache/rotor/releases.json.
func CachePath() (string, error) {
	dir := os.Getenv("XDG_CACHE_HOME")
	if dir == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(h, ".cache")
	}
	return filepath.Join(dir, "rotor", "releases.json"), nil
}

// Cache is Releases through the host-wide cache file at Path. Only successful lookups are
// cached; writes are atomic (a temporary file renamed over it).
type Cache struct {
	// Inner looks releases up on the network; Offline never calls it.
	Inner Releases
	Path  string
	Mode  Mode
	// Now is the clock (time.Now when nil).
	Now func() time.Time

	mu sync.Mutex
}

var _ Releases = (*Cache)(nil)

type cacheFile struct {
	Releases map[string]Release `json:"releases"`
}

// Latest implements Releases.
func (c *Cache) Latest(ctx context.Context, s Source) (Release, error) {
	if c.Mode != Refresh {
		c.mu.Lock()
		rel, ok := c.read()[s.Key()]
		c.mu.Unlock()
		switch {
		case ok && c.Mode == Offline:
			return rel, nil
		case ok && now(c.Now).Sub(rel.FetchedAt) < CacheTTL:
			return rel, nil
		case c.Mode == Offline:
			return Release{}, ErrNotCached
		}
	}
	if c.Inner == nil {
		return Release{}, errors.New("no release lookup")
	}
	rel, err := c.Inner.Latest(ctx, s)
	if err != nil {
		return Release{}, err
	}
	if rel.FetchedAt.IsZero() {
		rel.FetchedAt = now(c.Now)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	all := c.read()
	all[s.Key()] = rel
	if err := c.write(all); err != nil {
		return rel, nil // the answer stands; the next run looks it up again
	}
	return rel, nil
}

// read loads the cache; a missing or unreadable file is empty.
func (c *Cache) read() map[string]Release {
	var f cacheFile
	if b, err := os.ReadFile(c.Path); err == nil {
		_ = json.Unmarshal(b, &f)
	}
	if f.Releases == nil {
		f.Releases = map[string]Release{}
	}
	return f.Releases
}

func (c *Cache) write(all map[string]Release) error {
	b, err := json.MarshalIndent(cacheFile{Releases: all}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.Path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(c.Path), ".releases-*.json")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), c.Path)
}

// CachedRotor is the latest rotor release in the cache at path, whatever its age, or "" when
// there is none. It never touches the network: the board reads it once at start.
func CachedRotor(path string) string {
	c := &Cache{Path: path, Mode: Offline}
	rel, err := c.Latest(context.Background(), RotorSource)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(rel.Version)
}

func now(f func() time.Time) time.Time {
	if f == nil {
		return time.Now()
	}
	return f()
}

func cmpOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
