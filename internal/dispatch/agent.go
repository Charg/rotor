package dispatch

import (
	"context"
	"maps"

	"github.com/Charg/rotor/internal/home"
)

// Helpers for other agents rotor starts the way it starts workers (graders).

// Boot waits for the agent at addr to come up idle, answering Claude Code's folder-trust prompt and
// nothing else on the way (Poll, BootTimeout).
func (d *Dispatcher) Boot(ctx context.Context, addr string) error { return d.boot(ctx, addr) }

// Space returns the project's space in the app, or "" and why the agent runs headless.
func (d *Dispatcher) Space(ctx context.Context) (space, headless string, err error) {
	var res Result
	space, err = d.space(ctx, &res)
	return space, res.Headless, err
}

// AgentEnv returns extra on top of SessionEnv blanked out, and $ROTOR_PROJECT when set
// (home.PassEnv).
func AgentEnv(extra map[string]string) map[string]string {
	env := map[string]string{}
	for _, k := range SessionEnv {
		env[k] = ""
	}
	home.PassEnv(env)
	maps.Copy(env, extra)
	return env
}
