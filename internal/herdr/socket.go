package herdr

import (
	"errors"
	"os"
	"path/filepath"
)

// SocketPath returns the API socket of the herdr server rotor should talk to, resolved the same way
// the herdr CLI does: $HERDR_SOCKET_PATH if set, otherwise herdr.sock in herdr's config directory,
// or in sessions/$HERDR_SESSION under it for a named session.
func SocketPath() (string, error) {
	if p := os.Getenv("HERDR_SOCKET_PATH"); p != "" {
		return p, nil
	}
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", errors.New("herdr socket: no $HERDR_SOCKET_PATH, $XDG_CONFIG_HOME or home directory")
		}
		base = filepath.Join(home, ".config")
	}
	dir := filepath.Join(base, "herdr")
	if s := os.Getenv("HERDR_SESSION"); s != "" && s != "default" {
		dir = filepath.Join(dir, "sessions", s)
	}
	return filepath.Join(dir, "herdr.sock"), nil
}
