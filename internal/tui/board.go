package tui

import (
	"context"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/hc"
)

// Board runs the board for the project in cfg until the user quits. It takes the board lock; if
// another board holds it, this one opens read-only. A core that can't be reached is shown as a
// banner, and the board keeps working from files while the subscription retries.
func Board(ctx context.Context, cfg config.Config) error {
	release, held, err := TryLock(cfg.Root)
	if err != nil {
		return err
	}
	defer release()
	opts := Options{Project: cfg.Project, Root: cfg.Root, MaxAttempts: cfg.MaxAttempts, ReadOnly: !held}
	loops := []Loop{WatchFiles(cfg.Root)}
	if path, err := hc.SocketPath(); err != nil {
		opts.CoreErr = err
	} else {
		c := hc.New(path)
		opts.API = c
		loops = append(loops, WatchCore(c, cfg.Project))
	}
	return Run(ctx, New(opts), loops...)
}
