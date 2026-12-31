package mod

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"
)

//go:embed rotor/mod.json rotor/*.js
var files embed.FS

const (
	// Name is the mod's name in the app: its folder in mods/.
	Name = "rotor"
	// ManifestName is the file in the installed folder that records what Install wrote there.
	ManifestName = ".rotor-install.json"
	// BackupDir is the folder in the app's folder that Force moves a replaced mod to.
	BackupDir = "mod-backups"
	// HomeEnv overrides where the app's folder is, as it does for the app.
	HomeEnv = "HERDR_APP_HOME"
)

// Files are the mod's files by name.
func Files() map[string][]byte {
	out := map[string][]byte{}
	ents, err := files.ReadDir(Name)
	if err != nil {
		panic(err) // embedded
	}
	for _, e := range ents {
		b, err := files.ReadFile(Name + "/" + e.Name())
		if err != nil {
			panic(err) // embedded
		}
		out[e.Name()] = b
	}
	return out
}

// AppDir is the app's folder: $HERDR_APP_HOME, or ~/.config/herdr-app.
func AppDir() (string, error) {
	if dir := os.Getenv(HomeEnv); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "herdr-app"), nil
}

// Dir is where the mod is installed in the app's folder.
func Dir(appDir string) string { return filepath.Join(appDir, "mods", Name) }

// State is what Install did with the mod, or what Check found.
type State string

// States.
const (
	// Written: Install wrote it, where there was none or, with Force, in place of another.
	Written State = "written"
	// Updated: Install brought rotor's own copy up to date.
	Updated State = "updated"
	// Current: the installed copy is the embedded one.
	Current State = "current"
	// Linked: mods/rotor is a symlink, left alone.
	Linked State = "linked"
	// Missing: Check found none.
	Missing State = "missing"
	// Outdated: Check found an unedited copy of another version.
	Outdated State = "outdated"
	// Edited: a file rotor wrote, or is to write, holds something else.
	Edited State = "edited"
	// Foreign: rotor didn't install mods/rotor.
	Foreign State = "foreign"
)

// Change is what Install did.
type Change struct {
	State State
	// Dir is where the mod is.
	Dir string
	// Backup is where Force moved the folder that was there, "" when it moved none. It is set on an
	// error too, when the folder was moved before it.
	Backup string
}

// Options are Install's choices.
type Options struct {
	// Force replaces a mods/rotor that is Edited or Foreign, moving it to BackupDir first.
	Force bool
}

// manifest is ManifestName's content.
type manifest struct {
	// Files are the hashes of the files Install wrote, by name.
	Files map[string]string `json:"files"`
}

func hash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Check reports the State of the mod in appDir (Current, Linked, Missing, Outdated, Edited or
// Foreign) and writes nothing. An appDir that doesn't exist has none.
func Check(appDir string) (State, error) {
	st, _, err := inspect(Dir(appDir), Files())
	return st, err
}

// Install brings the mod in appDir up to date with the embedded one. It refuses an appDir that
// doesn't exist, and without Force a mods/rotor that is Edited or Foreign.
func Install(appDir string, opts Options) (Change, error) {
	c := Change{Dir: Dir(appDir)}
	if fi, err := os.Stat(appDir); errors.Is(err, fs.ErrNotExist) {
		return c, fmt.Errorf("the herdr app's folder %s doesn't exist: start herdr-app once, or set %s to its folder", appDir, HomeEnv)
	} else if err != nil {
		return c, err
	} else if !fi.IsDir() {
		return c, fmt.Errorf("the herdr app's folder %s isn't a directory", appDir)
	}
	embedded := Files()
	st, old, err := inspect(c.Dir, embedded)
	if err != nil {
		return c, err
	}
	c.State = st
	switch st {
	case Current, Linked:
		return c, nil
	case Edited, Foreign:
		if !opts.Force {
			why := "rotor didn't install it"
			if st == Edited {
				why = "it was edited since rotor installed it"
			}
			return c, fmt.Errorf("%s is left as it is: %s; --force replaces it and keeps the old folder in %s", c.Dir, why, filepath.Join(appDir, BackupDir))
		}
		if c.Backup, err = backup(appDir, c.Dir); err != nil {
			return c, err
		}
		old = manifest{}
	}
	if err := write(c.Dir, embedded, old); err != nil {
		return c, err
	}
	c.State = Written
	if st == Outdated {
		c.State = Updated
	}
	return c, nil
}

// inspect returns the State of dir, and its record when it has one.
func inspect(dir string, embedded map[string][]byte) (State, manifest, error) {
	var m manifest
	fi, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Missing, m, nil
	case err != nil:
		return "", m, err
	case fi.Mode()&fs.ModeSymlink != 0:
		return Linked, m, nil
	case !fi.IsDir():
		return Foreign, m, nil
	}
	b, err := os.ReadFile(filepath.Join(dir, ManifestName))
	if errors.Is(err, fs.ErrNotExist) {
		return Foreign, m, nil
	}
	if err != nil {
		return "", m, err
	}
	if json.Unmarshal(b, &m) != nil || m.Files == nil {
		return Foreign, manifest{}, nil
	}
	for name := range m.Files {
		if filepath.Base(name) != name || !filepath.IsLocal(name) {
			return Foreign, manifest{}, nil
		}
	}

	st := Current
	names := maps.Clone(m.Files)
	for name, body := range embedded {
		if m.Files[name] != hash(body) {
			st = Outdated
		}
		names[name] = ""
	}
	for name := range names {
		body, shipped := embedded[name]
		if !shipped {
			st = Outdated // a file this version dropped
		}
		got, err := os.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			st = Outdated
			continue
		}
		if err != nil {
			return "", m, err
		}
		h := hash(got)
		if shipped && h == hash(body) {
			continue
		}
		if h != m.Files[name] {
			return Edited, m, nil
		}
		st = Outdated
	}
	return st, m, nil
}

// write writes embedded into dir, removes what old recorded and embedded no longer has, and records
// the result last. A new dir gets an empty record first, so an interrupted write is still rotor's.
func write(dir string, embedded map[string][]byte, old manifest) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if old.Files == nil {
		if err := writeManifest(dir, manifest{Files: map[string]string{}}); err != nil {
			return err
		}
	}
	m := manifest{Files: map[string]string{}}
	for _, name := range slices.Sorted(maps.Keys(embedded)) {
		if err := writeFile(dir, name, embedded[name]); err != nil {
			return err
		}
		m.Files[name] = hash(embedded[name])
	}
	for name := range old.Files {
		if _, ok := embedded[name]; ok {
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return writeManifest(dir, m)
}

func writeManifest(dir string, m manifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(dir, ManifestName, append(b, '\n'))
}

// writeFile writes a file through a temporary one and a rename, so the app, which reloads a mod when
// its files change, never reads half of it.
func writeFile(dir, name string, body []byte) error {
	f, err := os.CreateTemp(dir, ".rotor-*")
	if err != nil {
		return err
	}
	_, err = f.Write(body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(dir, name))
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return fmt.Errorf("write %s: %w", filepath.Join(dir, name), err)
	}
	return nil
}

// backup moves dir into a new folder of BackupDir and returns where it is now.
func backup(appDir, dir string) (string, error) {
	root := filepath.Join(appDir, BackupDir)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	at, err := os.MkdirTemp(root, time.Now().Format("20060102-150405")+"-*")
	if err != nil {
		return "", err
	}
	to := filepath.Join(at, Name)
	if err := os.Rename(dir, to); err != nil {
		_ = os.Remove(at)
		return "", fmt.Errorf("back up %s: %w", dir, err)
	}
	return to, nil
}
