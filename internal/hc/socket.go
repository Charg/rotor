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

// ResolveSocket resolves the core's socket from getenv: $HC_TERMINAL_SOCKET when rotor runs inside an
// hc terminal, else $XDG_RUNTIME_DIR/herdr-core/${HC_SESSION:-default}.sock.
func ResolveSocket(getenv func(string) string) (string, error) {
	if p := getenv("HC_TERMINAL_SOCKET"); p != "" {
		return p, nil
	}
	dir := getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		return "", errors.New("herdr-core socket: neither $HC_TERMINAL_SOCKET nor $XDG_RUNTIME_DIR is set")
	}
	session := getenv("HC_SESSION")
	if session == "" {
		session = "default"
	}
	return filepath.Join(dir, "herdr-core", session+".sock"), nil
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
