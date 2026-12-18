package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/Charg/rotor/internal/home"
)

// ProjectFileName is a project's own config file, in its directory under ProjectsDir.
const ProjectFileName = "project.toml"

// ProjectKeys are the whole-project settings: one value for the project, whatever repo a job is
// in. In a project with a project.toml they come from it, and a repo's rotor.toml setting one is
// ignored (Project.Ignored). Every other key of rotor.toml is per repo.
var ProjectKeys = []string{"project", "max_workers", "adhoc_weight", "stall_after", "usage_limit_backoff", "throttle_backoff", "mgmt", "planner", "tracker", "slots", "director"}

// Project is a project: its data directory, its whole-project settings and its repositories, each
// with its own resolved rotor.toml. Without a project.toml a project is the one repo it was
// loaded from, its whole-project settings taken from that repo's rotor.toml.
type Project struct {
	// Name is the project's name: its directory under ProjectsDir, or the repo's rotor.toml
	// project for a project without a project.toml.
	Name string
	// Data is the project's data directory (home.Project of its name, or of $ROTOR_PROJECT).
	Data string
	// Path is the project.toml the project was read from, "" for a single-repo project without
	// one.
	Path string

	// The whole-project settings (ProjectKeys besides project), also copied into every repo's
	// Config.
	MaxWorkers        int
	AdhocWeight       int
	StallAfter        time.Duration
	UsageLimitBackoff time.Duration
	ThrottleBackoff   time.Duration
	Mgmt              Agent
	Planner           Agent
	Tracker           Tracker
	Slots             Slots
	Director          Director

	// Repos are the project's repositories in project.toml's order; the first is the primary.
	Repos []Repo

	ignored []Ignored
}

// Repo is one of a project's repositories.
type Repo struct {
	// Name is the repo's name, what a job's repo field names.
	Name string
	// Config is the repo's rotor.toml over the defaults, with the project's whole-project settings
	// and data directory; Config.Root is the repo's main checkout.
	Config Config
}

// Ignored is a whole-project key set in a repo's rotor.toml of a project with a project.toml,
// where it has no effect.
type Ignored struct {
	Repo string
	Key  string
	// Path is the repo's rotor.toml.
	Path string
}

// Primary is the project's primary repo, the first: a job without a repo field works in it, and
// mgmt, the planner and the board start in its main checkout.
func (p *Project) Primary() Repo { return p.Repos[0] }

// Repo returns the repo named name; "" names the primary.
func (p *Project) Repo(name string) (Repo, bool) {
	if name == "" {
		return p.Primary(), true
	}
	i := slices.IndexFunc(p.Repos, func(r Repo) bool { return r.Name == name })
	if i < 0 {
		return Repo{}, false
	}
	return p.Repos[i], true
}

// Names are the repos' names in order.
func (p *Project) Names() []string {
	names := make([]string, len(p.Repos))
	for i, r := range p.Repos {
		names[i] = r.Name
	}
	return names
}

// Multi reports whether the project has more than one repo.
func (p *Project) Multi() bool { return len(p.Repos) > 1 }

// Ignored lists, repo by repo, the whole-project keys (ProjectKeys) a repo's rotor.toml sets that
// project.toml overrides. A project without a project.toml has none.
func (p *Project) Ignored() []Ignored { return slices.Clone(p.ignored) }

// Checkout returns the repo whose main checkout is dir, compared symlink-resolved.
func (p *Project) Checkout(dir string) (Repo, bool) {
	for _, r := range p.Repos {
		if SamePath(r.Config.Root, dir) {
			return r, true
		}
	}
	return Repo{}, false
}

// ProjectOf returns the project the repo belongs to: the one LoadProject found, or, for a config
// loaded alone or built by hand, a single-repo project of the config itself.
func (c Config) ProjectOf() *Project {
	if c.project != nil {
		return c.project
	}
	return single(c)
}

// ForRepo returns the config of the project's repo named name, "" naming the primary: what a job
// whose repo field is name works with. A config loaded alone is its own project's only repo.
func (c Config) ForRepo(name string) (Config, error) {
	p := c.ProjectOf()
	if name == "" || (c.project == nil && name == c.Repo) {
		return p.Primary().Config, nil
	}
	r, ok := p.Repo(name)
	if !ok {
		return Config{}, fmt.Errorf("project %s has no repo %q (repos: %s)", p.Name, name, strings.Join(p.Names(), ", "))
	}
	return r.Config, nil
}

// MultiRepo reports whether the config's project has more than one repo.
func (c Config) MultiRepo() bool { return c.project != nil && c.project.Multi() }

// NewProject assembles a project from repos (the first the primary), its name, data directory
// and whole-project settings taken from whole and copied into every repo's Config, each repo's
// Repo set to its name. It is how LoadProject links a project; tests build one with it.
func NewProject(whole Config, repos ...Repo) *Project {
	p := &Project{
		Name:              whole.Project,
		Data:              whole.Data,
		Path:              whole.Path,
		MaxWorkers:        whole.MaxWorkers,
		AdhocWeight:       whole.AdhocWeight,
		StallAfter:        whole.StallAfter,
		UsageLimitBackoff: whole.UsageLimitBackoff,
		ThrottleBackoff:   whole.ThrottleBackoff,
		Mgmt:              whole.Mgmt,
		Planner:           whole.Planner,
		Tracker:           whole.Tracker,
		Slots:             whole.Slots,
		Director:          whole.Director,
	}
	for _, r := range repos {
		c := r.Config
		c.Project, c.MaxWorkers, c.StallAfter, c.Mgmt, c.Planner = p.Name, p.MaxWorkers, p.StallAfter, p.Mgmt, p.Planner
		c.Tracker, c.UsageLimitBackoff, c.ThrottleBackoff = p.Tracker, p.UsageLimitBackoff, p.ThrottleBackoff
		c.Slots, c.AdhocWeight, c.Director = p.Slots, p.AdhocWeight, p.Director
		c.Data, c.Repo, c.project = p.Data, r.Name, p
		p.Repos = append(p.Repos, Repo{Name: r.Name, Config: c})
	}
	return p
}

// single is the project of one repo, cfg, without a project.toml.
func single(cfg Config) *Project {
	p := &Project{
		Name:              cfg.Project,
		Data:              cfg.Data,
		MaxWorkers:        cfg.MaxWorkers,
		AdhocWeight:       cfg.AdhocWeight,
		StallAfter:        cfg.StallAfter,
		UsageLimitBackoff: cfg.UsageLimitBackoff,
		ThrottleBackoff:   cfg.ThrottleBackoff,
		Mgmt:              cfg.Mgmt,
		Planner:           cfg.Planner,
		Tracker:           cfg.Tracker,
		Slots:             cfg.Slots,
		Director:          cfg.Director,
	}
	if cfg.Repo == "" {
		cfg.Repo = projectName(filepath.Base(cfg.Root))
	}
	cfg.project = p
	p.Repos = []Repo{{Name: cfg.Repo, Config: cfg}}
	return p
}

// ProjectsDir holds the projects' own config, one <project>/project.toml each: the projects
// directory of rotor's config directory (home.ConfigDir).
func ProjectsDir() (string, error) {
	dir, err := home.ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "projects"), nil
}

// ProjectPath is project name's project.toml.
func ProjectPath(name string) (string, error) {
	dir, err := ProjectsDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name, ProjectFileName), nil
}

// projectFile is project.toml as written.
type projectFile struct {
	MaxWorkers        int           `toml:"max_workers"`
	AdhocWeight       int           `toml:"adhoc_weight"`
	StallAfter        time.Duration `toml:"stall_after"`
	UsageLimitBackoff time.Duration `toml:"usage_limit_backoff"`
	ThrottleBackoff   time.Duration `toml:"throttle_backoff"`
	Mgmt              Agent         `toml:"mgmt"`
	Planner           Agent         `toml:"planner"`
	Tracker           Tracker       `toml:"tracker"`
	Slots             Slots         `toml:"slots"`
	Director          Director      `toml:"director"`
	Repo              []repoEntry   `toml:"repo"`
}

type repoEntry struct {
	Name string `toml:"name"`
	// Path is the repo's main checkout: absolute, starting with ~, or relative to project.toml.
	Path string `toml:"path"`
}

// repoNameRe is a repo's name: it shows on cards and in a job's repo field.
var repoNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

// LoadProject loads the project the main checkout dir belongs to: the one $ROTOR_PROJECT names
// when it has a project.toml; else the one whose project.toml lists dir (compared
// symlink-resolved; a checkout listed by two projects is an error naming both); else dir's own
// rotor.toml as a single-repo project, exactly as Load. Every repo's rotor.toml is loaded over the
// defaults, its whole-project settings replaced by project.toml's.
func LoadProject(dir string) (*Project, error) {
	path, err := findProject(dir)
	if err != nil {
		return nil, err
	}
	if path == "" {
		cfg, err := Load(dir)
		if err != nil {
			return nil, err
		}
		return single(cfg), nil
	}
	return readProject(path)
}

// findProject returns the project.toml of dir's project, "" when it has none.
func findProject(dir string) (string, error) {
	if name := os.Getenv(home.ProjectEnv); name != "" {
		if !projectRe.MatchString(name) {
			return "", fmt.Errorf("$%s %q: must match %s", home.ProjectEnv, name, projectRe)
		}
		path, err := ProjectPath(name)
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(path); err == nil {
			return path, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		return "", nil
	}
	projects, err := ProjectsDir()
	if err != nil {
		return "", err
	}
	paths, err := filepath.Glob(filepath.Join(projects, "*", ProjectFileName))
	if err != nil {
		return "", err
	}
	var found []string
	for _, path := range paths {
		f, _, err := decodeProject(path)
		if err != nil {
			return "", err
		}
		if slices.ContainsFunc(f.Repo, func(r repoEntry) bool { return SamePath(repoPath(path, r.Path), dir) }) {
			found = append(found, path)
		}
	}
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("%s is a repo of more than one project (%s): set $%s to the one to use",
		dir, strings.Join(found, ", "), home.ProjectEnv)
}

// decodeProject reads a project.toml over the whole-project defaults.
func decodeProject(path string) (projectFile, toml.MetaData, error) {
	def := Default("")
	f := projectFile{MaxWorkers: def.MaxWorkers, AdhocWeight: def.AdhocWeight, StallAfter: def.StallAfter, UsageLimitBackoff: def.UsageLimitBackoff,
		ThrottleBackoff: def.ThrottleBackoff, Mgmt: def.Mgmt, Planner: def.Planner, Director: def.Director}
	md, err := toml.DecodeFile(path, &f)
	if err != nil {
		return projectFile{}, md, fileError(path, err)
	}
	if err := undecoded(path, md); err != nil {
		return projectFile{}, md, err
	}
	return f, md, nil
}

// repoPath resolves a [[repo]] path: ~ is the home directory, a relative path is relative to
// project.toml's directory.
func repoPath(projectToml, path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(h, strings.TrimPrefix(path, "~"))
		}
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(projectToml), path)
	}
	return filepath.Clean(path)
}

// readProject loads the project of the project.toml at path and every repo it lists.
func readProject(path string) (*Project, error) {
	f, md, err := decodeProject(path)
	if err != nil {
		return nil, err
	}
	roleResume(md, &f.Mgmt, &f.Planner)
	name := filepath.Base(filepath.Dir(path))
	whole := Config{Project: name, Path: path, MaxWorkers: f.MaxWorkers, AdhocWeight: f.AdhocWeight, StallAfter: f.StallAfter,
		UsageLimitBackoff: f.UsageLimitBackoff, ThrottleBackoff: f.ThrottleBackoff, Mgmt: f.Mgmt, Planner: f.Planner, Tracker: f.Tracker,
		Slots: f.Slots, Director: f.Director}
	var errs []error
	if err := whole.validateProject(); err != nil {
		errs = append(errs, err)
	}
	if len(f.Repo) == 0 {
		errs = append(errs, errors.New("no [[repo]]: a project lists at least one repo"))
	}
	for i, r := range f.Repo {
		switch {
		case !repoNameRe.MatchString(r.Name):
			errs = append(errs, fmt.Errorf("repo %d: name %q must match %s", i+1, r.Name, repoNameRe))
		case slices.ContainsFunc(f.Repo[:i], func(o repoEntry) bool { return o.Name == r.Name }):
			errs = append(errs, fmt.Errorf("repo %q: listed twice", r.Name))
		}
		if r.Path == "" {
			errs = append(errs, fmt.Errorf("repo %q: path must not be empty", r.Name))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	data, err := home.Project(whole.DataName())
	if err != nil {
		return nil, err
	}
	whole.Data = data
	var repos []Repo
	var ignored []Ignored
	for _, r := range f.Repo {
		root := repoPath(path, r.Path)
		if st, err := os.Stat(root); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("%s: repo %q: %s is not a directory", path, r.Name, root)
		}
		cfg, md, err := decode(root)
		if err != nil {
			return nil, err
		}
		for _, key := range ProjectKeys {
			if setsKey(md, key) {
				ignored = append(ignored, Ignored{Repo: r.Name, Key: key, Path: cfg.Path})
			}
		}
		if err := cfg.validateRepo(); err != nil {
			return nil, fmt.Errorf("%s: %w", or(cfg.Path, root), err)
		}
		repos = append(repos, Repo{Name: r.Name, Config: cfg})
	}
	p := NewProject(whole, repos...)
	p.ignored = ignored
	return p, nil
}

// setsKey reports whether a rotor.toml sets key: a value, or a table with a value in it (init's
// rotor.toml has a [mgmt] table with every setting commented out).
func setsKey(md toml.MetaData, key string) bool {
	for _, k := range md.Keys() {
		if len(k) > 0 && k[0] == key && (len(k) > 1 || md.Type(key) != "Hash") {
			return true
		}
	}
	return false
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// SamePath reports whether paths a and b name the same directory, compared absolute and
// symlink-resolved (macOS's /tmp is a symlink).
func SamePath(a, b string) bool {
	clean := func(p string) string {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}
		return filepath.Clean(p)
	}
	return a == b || clean(a) == clean(b)
}
