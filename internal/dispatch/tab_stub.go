package dispatch

// Stand-ins for app.OpenTerminalTab and app.CloseTerminalTab (ticket 05), with the same signatures.
// They are headless-only: delete this file and call the app package once it has them.

import (
	"context"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/hc"
)

func openTerminalTab(ctx context.Context, _ app.App, core hc.API, _, _ string, p hc.RunParams) (hc.Terminal, app.Tab, error) {
	t, err := core.Run(ctx, p)
	return t, app.Tab{}, err
}

func closeTerminalTab(ctx context.Context, _ app.App, core hc.API, terminal, _ string) error {
	return removeTerminal(ctx, core, terminal)
}
