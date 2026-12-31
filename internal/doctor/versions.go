package doctor

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Charg/rotor/internal/config"
)

// AppVersioner is the part of the herdr app that reports its version (*app.CLI, through
// herdr-app --version). An App without it gets no version on its line.
type AppVersioner interface {
	Version(ctx context.Context) (string, error)
}

// Exec runs argv in dir and returns its output (doctor reads tools' --version and claude doctor
// with it). ExecCommand is the real one.
type Exec func(ctx context.Context, dir string, argv ...string) (string, error)

// ExecTimeout bounds each command doctor runs to read a version.
const ExecTimeout = 15 * time.Second

// ExecCommand runs argv in dir with ExecTimeout and returns its stdout and stderr together.
func ExecCommand(ctx context.Context, dir string, argv ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, ExecTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		msg := firstLine(out.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), fmt.Errorf("%s: %s", strings.Join(argv, " "), msg)
	}
	return out.String(), nil
}

// Fixed sources doctor looks up for every project.
var fixedSources = []Source{RotorSource, GHSource, CoreSource, AppSource}

// install is how a tool was installed, read from its resolved binary path; it decides the fix.
type install int

const (
	installOther install = iota
	installNix
	installGo
)

// NixFix is the fix for a tool installed by nix.
const NixFix = "pinned by nix: update the input or package that provides it and rebuild"

// Rotor's fixes by install.
const (
	RotorNixFix   = "pinned by nix: run `nix flake update rotor` in the flake that installs it, and rebuild"
	RotorGoFix    = "run `go install github.com/Charg/rotor/cmd/rotor@latest`"
	RotorReleases = "https://github.com/Charg/rotor/releases/latest"
)

// AutoUpdateFix is the fix for Claude Code installed outside nix with auto-updates off.
const AutoUpdateFix = "unset DISABLE_AUTOUPDATER, or upgrade on a schedule of your own"

// DevBuildDetail is rotor's version verdict for a build that isn't a release.
const DevBuildDetail = "development build, not compared"

// resolve follows path's symlinks; on failure it returns path as it is.
func (d *Doctor) resolve(path string) string {
	if path == "" {
		return ""
	}
	eval := d.EvalSymlinks
	if eval == nil {
		eval = filepath.EvalSymlinks
	}
	if p, err := eval(path); err == nil {
		return p
	}
	return path
}

func (d *Doctor) getenv(k string) string {
	if d.Getenv == nil {
		return os.Getenv(k)
	}
	return d.Getenv(k)
}

// installOf says how the binary at resolved path was installed. goBin lets a binary in $GOBIN,
// $GOPATH/bin or ~/go/bin count as go install (rotor only).
func (d *Doctor) installOf(resolved string, goBin bool) install {
	if strings.HasPrefix(resolved, "/nix/store/") {
		return installNix
	}
	if goBin && resolved != "" {
		dir := filepath.Dir(resolved)
		var dirs []string
		if b := d.getenv("GOBIN"); b != "" {
			dirs = append(dirs, b)
		}
		if p := d.getenv("GOPATH"); p != "" {
			for _, e := range filepath.SplitList(p) {
				dirs = append(dirs, filepath.Join(e, "bin"))
			}
		}
		if h := d.getenv("HOME"); h != "" {
			dirs = append(dirs, filepath.Join(h, "go", "bin"))
		}
		for _, x := range dirs {
			if config.SamePath(dir, x) || dir == filepath.Clean(x) {
				return installGo
			}
		}
	}
	return installOther
}

// lookups holds the release lookups of one doctor run. The fixed sources are looked up together
// under one LookupTimeout deadline as soon as the run starts; the agent CLI's, which needs the
// config, under its own. A nil *lookups (no Releases) checks no versions.
type lookups struct {
	ctx   context.Context
	r     Releases
	fixed chan map[Source]Lookup
	mu    sync.Mutex
	got   map[Source]Lookup
}

// startLookups starts the fixed sources' lookups; nil when d has no Releases.
func (d *Doctor) startLookups(ctx context.Context) *lookups {
	if d.Releases == nil {
		return nil
	}
	l := &lookups{ctx: ctx, r: d.Releases, fixed: make(chan map[Source]Lookup, 1)}
	go func() { l.fixed <- LatestAll(ctx, d.Releases, fixedSources) }()
	return l
}

// get is a source's lookup: a fixed one waits for the batch, any other is looked up now.
func (l *lookups) get(s Source) Lookup {
	l.mu.Lock()
	if l.got == nil {
		l.got = <-l.fixed
	}
	r, ok := l.got[s]
	l.mu.Unlock()
	if ok {
		return r
	}
	r = LatestAll(l.ctx, l.r, []Source{s})[s]
	l.mu.Lock()
	l.got[s] = r
	l.mu.Unlock()
	return r
}

// applyVerdict folds a version verdict into r: behind raises Pass to Warn and adds fix, anything
// else only adds its detail. A version never fails a check.
func applyVerdict(r Result, v Verdict, fix string) Result {
	r.Detail += "; " + v.Detail
	if v.Kind == Behind {
		if r.Level == Pass {
			r.Level = Warn
		}
		r.Fix = joinFix(r.Fix, fix)
	}
	return r
}

func joinFix(a, b string) string {
	switch {
	case a == "" || a == b:
		return b
	case b == "":
		return a
	}
	return a + "; " + b
}

// herdrFix is the fix for a herdr tool (herdr-core's hc, the app's herdr-app) behind its release.
func (d *Doctor) herdrFix(prog, channel string) string {
	path, err := d.LookPath(prog)
	if err == nil && d.installOf(d.resolve(path), false) == installNix {
		return NixFix
	}
	return "update herdr (" + HerdrReleasesURL + "/" + channel + "/latest.json)"
}

// coreVersion extends the "core version" result r with herdr-core's verdict.
func (d *Doctor) coreVersion(l *lookups, r Result, installed string) Result {
	if l == nil || installed == "" || r.Name != "core version" || r.Level == Fail {
		return r
	}
	lk := l.get(CoreSource)
	return applyVerdict(r, Judge(installed, lk.Release, lk.Err), d.herdrFix("hc", "core"))
}

// appVersion extends the "herdr app" result r with the app's version and verdict. An app that
// can't say its version (unavailable, no herdr-app) gets nothing.
func (d *Doctor) appVersion(ctx context.Context, l *lookups, r Result, core string) Result {
	av, ok := d.App.(AppVersioner)
	if l == nil || !ok {
		return r
	}
	out, err := av.Version(ctx)
	if err != nil {
		return r
	}
	v, ok := ParseVersion(out)
	if !ok {
		return r
	}
	r.Detail += ", herdr-app " + v.String()
	lk := l.get(AppSource)
	fix := d.herdrFix("herdr-app", "app")
	if older(core, lk.Release.CoreMin) {
		fix = "update herdr-core to " + lk.Release.CoreMin + " or newer first, then the app: " + fix
	}
	return applyVerdict(r, Judge(out, lk.Release, lk.Err), fix)
}

// isDevBuild reports whether rotor's version isn't a release.
func isDevBuild(v string) bool {
	_, ok := ParseVersion(v)
	return !ok || strings.HasPrefix(v, "dev")
}

// rotorVersion is the "rotor version" result.
func (d *Doctor) rotorVersion(l *lookups) []Result {
	if l == nil || d.Version == "" {
		return nil
	}
	r := Result{Name: "rotor version", Level: Pass, Detail: d.Version}
	if isDevBuild(d.Version) {
		r.Detail += "; " + DevBuildDetail
		return []Result{r}
	}
	var path string
	if d.Executable != nil {
		path, _ = d.Executable()
	}
	fix := RotorReleases
	switch d.installOf(d.resolve(path), true) {
	case installNix:
		fix = RotorNixFix
	case installGo:
		fix = RotorGoFix
	}
	lk := l.get(RotorSource)
	return []Result{applyVerdict(r, Judge(d.Version, lk.Release, lk.Err), fix)}
}

// ghVersion is the "gh version" result; none when gh isn't on PATH (the gh check reports that).
func (d *Doctor) ghVersion(ctx context.Context, l *lookups) []Result {
	if l == nil || d.Exec == nil {
		return nil
	}
	path, err := d.LookPath("gh")
	if err != nil {
		return nil
	}
	r := Result{Name: "gh version", Level: Pass}
	out, err := d.Exec(ctx, "", "gh", "--version")
	v, ok := ParseVersion(out)
	if err != nil || !ok {
		r.Detail = "couldn't read gh's version"
		if err != nil {
			r.Detail += ": " + firstLine(err.Error())
		}
		return []Result{r}
	}
	r.Detail = v.String()
	fix := "https://github.com/cli/cli/releases/latest"
	if d.installOf(d.resolve(path), false) == installNix {
		fix = NixFix
	}
	lk := l.get(GHSource)
	return []Result{applyVerdict(r, Judge(out, lk.Release, lk.Err), fix)}
}

// agentRole is a role's agent command.
type agentRole struct {
	role    string
	command []string
}

// agentRoles are cfg's agent commands, roles adding mgmt's and the planner's.
func agentRoles(cfg config.Config, roles bool) []agentRole {
	rs := []agentRole{{"worker", cfg.Worker.Command}, {"grader", cfg.Grader.Command}}
	if cfg.Review.Enabled {
		for _, r := range cfg.Reviewers() {
			rs = append(rs, agentRole{"reviewer", r.Command})
		}
		rs = append(rs, agentRole{"judge", cfg.JudgeCommand()})
	}
	if roles {
		rs = append(rs, agentRole{"mgmt", cfg.Mgmt.Command}, agentRole{"planner", cfg.Planner.Command}, agentRole{"director", cfg.DirectorCommand("")})
	}
	return rs
}

// agentProgram is one distinct agent program and the roles using it.
type agentProgram struct {
	name  string
	bin   string // what to run: the path on the host's PATH, or the dev shell's program name
	path  string // resolved (symlinks followed) on the host's PATH, "" when only the dev shell has it
	nix   bool   // inside nix develop -c and not on the host's PATH
	roles []string
}

// agentPrograms groups the roles' commands by resolved program, in order of first use.
func (d *Doctor) agentPrograms(rs []agentRole) []*agentProgram {
	var out []*agentProgram
	byKey := map[string]*agentProgram{}
	for _, r := range rs {
		words, nix := unwrap(r.command)
		if len(words) == 0 {
			continue
		}
		p := &agentProgram{name: filepath.Base(words[0])}
		key := ""
		if path, err := d.LookPath(words[0]); err == nil {
			p.bin, p.path = path, d.resolve(path)
			key = p.path
		} else if nix {
			p.nix = true
			key = "nix develop:" + words[0]
		} else {
			continue // the command check fails it
		}
		if have, ok := byKey[key]; ok {
			if !slices.Contains(have.roles, r.role) {
				have.roles = append(have.roles, r.role)
			}
			continue
		}
		if p.nix {
			p.bin = words[0]
		}
		p.roles = []string{r.role}
		byKey[key] = p
		out = append(out, p)
	}
	return out
}

// claudeDoctor is what claude doctor says about updates.
type claudeDoctor struct {
	channel  string // latest or stable
	disabled bool   // Auto-updates: disabled
	read     bool   // the Auto-updates line was found
}

// parseClaudeDoctor reads claude doctor's "Auto-updates:" and "Auto-update channel:" lines.
func parseClaudeDoctor(out string) claudeDoctor {
	cd := claudeDoctor{channel: "latest"}
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "Auto-update channel:"); ok {
			if f := strings.Fields(v); len(f) > 0 && (f[0] == "latest" || f[0] == "stable") {
				cd.channel = f[0]
			}
			continue
		}
		if v, ok := strings.CutPrefix(line, "Auto-updates:"); ok {
			cd.read = true
			v = strings.ToLower(strings.TrimSpace(v))
			cd.disabled = strings.HasPrefix(v, "disabled") || strings.HasPrefix(v, "off") || strings.HasPrefix(v, "false")
		}
	}
	return cd
}

// agentVersions are the "agent CLI <program>" results, one per distinct program the roles use.
func (d *Doctor) agentVersions(ctx context.Context, l *lookups, dir string, rs []agentRole) []Result {
	if l == nil || d.Exec == nil {
		return nil
	}
	var out []Result
	for _, p := range d.agentPrograms(rs) {
		out = append(out, d.agentVersion(ctx, l, dir, p))
	}
	return out
}

func (d *Doctor) agentVersion(ctx context.Context, l *lookups, dir string, p *agentProgram) Result {
	r := Result{Name: "agent CLI " + p.name, Level: Pass}
	used := "used by " + strings.Join(p.roles, ", ")
	argv := []string{p.bin, "--version"}
	if p.nix {
		argv = []string{"nix", "develop", "-c", p.bin, "--version"}
	}
	ver, err := d.Exec(ctx, dir, argv...)
	v, ok := ParseVersion(ver)
	if err != nil || !ok {
		r.Detail = used + "; couldn't read its version"
		if err != nil {
			r.Detail += ": " + firstLine(err.Error())
		}
		return r
	}
	r.Detail = v.String() + ", " + used
	if p.name != "claude" {
		r.Detail += "; not compared"
		return r
	}
	viaNix := p.nix || d.installOf(p.path, false) == installNix
	cdArgv := []string{p.bin, "doctor"}
	if p.nix {
		cdArgv = []string{"nix", "develop", "-c", p.bin, "doctor"}
	}
	cdOut, cdErr := d.Exec(ctx, dir, cdArgv...)
	cd := parseClaudeDoctor(cdOut)
	lk := l.get(NPMTag{Package: ClaudePackage, Tag: cd.channel})
	fix := "run `" + p.name + " update` (https://www.npmjs.com/package/" + ClaudePackage + ")"
	if viaNix {
		fix = NixFix
	}
	r = applyVerdict(r, Judge(ver, lk.Release, lk.Err), fix)
	if viaNix {
		return r
	}
	switch {
	case cd.disabled:
		r.Level = Warn
		r.Detail += "; auto-updates are disabled"
		r.Fix = joinFix(r.Fix, AutoUpdateFix)
	case !cd.read && cdErr != nil:
		r.Detail += "; couldn't read its auto-update setting: " + firstLine(cdErr.Error())
	}
	return r
}
