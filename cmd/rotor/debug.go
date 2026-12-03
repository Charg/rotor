package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/herdr"
)

func newDebugCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:    "debug",
		Short:  "Low-level tools for poking at rotor's dependencies",
		Hidden: true,
	}
	cmd.AddCommand(newDebugHerdrCmd(a))
	return cmd
}

func newDebugHerdrCmd(a *app) *cobra.Command {
	var socket string
	cmd := &cobra.Command{
		Use:   "herdr <method> [json-params]",
		Short: "Send one raw request to the herdr socket and print the result",
		Long: "Send one raw request to the herdr socket and print the result.\n\n" +
			"events.subscribe is streamed: each event is printed as a JSON line until interrupted.",
		Example: `  rotor debug herdr workspace.list
  rotor debug herdr agent.get '{"target":"w1:p1"}'
  rotor debug herdr events.subscribe '{"subscriptions":[{"type":"tab.closed"}]}'`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if socket == "" {
				p, err := herdr.SocketPath()
				if err != nil {
					return err
				}
				socket = p
			}
			var params json.RawMessage
			if len(args) == 2 {
				if !json.Valid([]byte(args[1])) {
					return fmt.Errorf("params are not valid JSON: %s", args[1])
				}
				params = json.RawMessage(args[1])
			}
			c := herdr.New(socket)
			if args[0] == "events.subscribe" {
				return debugSubscribe(cmd, a, c, params)
			}
			res, err := c.Call(cmd.Context(), args[0], params)
			if err != nil {
				return err
			}
			var out bytes.Buffer
			if err := json.Indent(&out, res, "", "  "); err != nil {
				return err
			}
			fmt.Fprintln(a.stdout, out.String())
			return nil
		},
	}
	cmd.Flags().StringVar(&socket, "socket", "", "herdr API socket (default: resolved like the herdr CLI)")
	return cmd
}

// debugEvent is the printed form of a herdr.Event.
type debugEvent struct {
	Kind        herdr.EventKind   `json:"kind"`
	WorkspaceID string            `json:"workspace_id,omitempty"`
	TabID       string            `json:"tab_id,omitempty"`
	PaneID      string            `json:"pane_id,omitempty"`
	Agent       string            `json:"agent,omitempty"`
	AgentStatus herdr.AgentStatus `json:"agent_status,omitempty"`
	Reconnect   bool              `json:"reconnect,omitempty"`
	Err         string            `json:"error,omitempty"`
	Data        json.RawMessage   `json:"data,omitempty"`
}

func debugSubscribe(cmd *cobra.Command, a *app, c *herdr.Client, params json.RawMessage) error {
	var p struct {
		Subscriptions []herdr.Subscription `json:"subscriptions"`
	}
	if params != nil {
		if err := json.Unmarshal(params, &p); err != nil {
			return fmt.Errorf("events.subscribe params: %w", err)
		}
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	enc := json.NewEncoder(a.stdout)
	for ev := range c.Subscribe(ctx, p.Subscriptions).Events() {
		d := debugEvent{
			Kind: ev.Kind, WorkspaceID: ev.WorkspaceID, TabID: ev.TabID, PaneID: ev.PaneID,
			Agent: ev.Agent, AgentStatus: ev.AgentStatus, Reconnect: ev.Reconnect, Data: ev.Raw,
		}
		if ev.Err != nil {
			d.Err = ev.Err.Error()
		}
		if err := enc.Encode(d); err != nil {
			return err
		}
	}
	return nil
}
