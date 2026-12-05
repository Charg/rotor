package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// User is the user's own rotor config, $XDG_CONFIG_HOME/rotor/config.toml (UserPath): personal
// choices that don't belong in a project's checked-in rotor.toml. It is never read from a
// project.
type User struct {
	// Theme names the board's theme (tui.ThemeNamed); "" means the default.
	Theme string `toml:"theme"`

	// Path is the file the config was read from, or "" when there is none.
	Path string `toml:"-"`
}

// UserPath is the user config file: $XDG_CONFIG_HOME/rotor/config.toml, else
// ~/.config/rotor/config.toml.
func UserPath() (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("user config: %w", err)
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "rotor", "config.toml"), nil
}

// LoadUser reads the user config file. A missing file is the zero User; a file that doesn't
// parse, or has keys rotor doesn't know, is an error naming it.
func LoadUser() (User, error) {
	path, err := UserPath()
	if err != nil {
		return User{}, err
	}
	var u User
	md, err := toml.DecodeFile(path, &u)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return User{}, nil
	case err != nil:
		if perr, ok := errors.AsType[toml.ParseError](err); ok {
			return User{}, fmt.Errorf("%s:%d:%d: %s", path, perr.Position.Line, perr.Position.Col, perr.Message)
		}
		return User{}, fmt.Errorf("%s: %w", path, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, k := range undecoded {
			keys[i] = k.String()
		}
		return User{}, fmt.Errorf("%s: unknown keys: %s", path, strings.Join(keys, ", "))
	}
	u.Path = path
	return u, nil
}
