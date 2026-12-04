package hc

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ErrNoCore means there is no core socket at the resolved path. rotor never starts a core: the hc
// CLI auto-starts one on a missing socket, which would hand rotor a fresh, empty core.
var ErrNoCore = errors.New("herdr-core is not running")

// SocketPath resolves the core's socket the way hc does, from the process environment.
func SocketPath() (string, error) { return ResolveSocket(os.Getenv) }

// ResolveSocket resolves the core's socket from getenv, in hc's order: $HC_TERMINAL_SOCKET when rotor
// runs inside an hc terminal, else $HC_SOCKET, else $XDG_RUNTIME_DIR/herdr-core/<session>.sock when
// XDG_RUNTIME_DIR is set (Linux), else ${XDG_STATE_HOME:-$HOME/.local/state}/herdr-core/<session>/<session>.sock
// (macOS, which sets no XDG_RUNTIME_DIR). <session> is ${HC_SESSION:-default}.
func ResolveSocket(getenv func(string) string) (string, error) {
	for _, k := range []string{"HC_TERMINAL_SOCKET", "HC_SOCKET"} {
		if p := getenv(k); p != "" {
			return p, nil
		}
	}
	session := getenv("HC_SESSION")
	if session == "" {
		session = "default"
	}
	if dir := getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "herdr-core", session+".sock"), nil
	}
	state := getenv("XDG_STATE_HOME")
	if state == "" {
		home := getenv("HOME")
		if home == "" {
			return "", errors.New(
				"herdr-core socket: none of $HC_TERMINAL_SOCKET, $HC_SOCKET, $XDG_RUNTIME_DIR, $XDG_STATE_HOME or $HOME is set")
		}
		state = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(state, "herdr-core", session, session+".sock"), nil
}

// checkSocket returns an error wrapping ErrNoCore unless path is a unix socket.
func checkSocket(path string) error {
	fi, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%w: no socket at %s (start the herdr app, or run `hc server start`)", ErrNoCore, path)
	case err != nil:
		return fmt.Errorf("%w: %v", ErrNoCore, err)
	case fi.Mode()&fs.ModeSocket == 0:
		return fmt.Errorf("%w: %s is not a socket", ErrNoCore, path)
	}
	return nil
}
