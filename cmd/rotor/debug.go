package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/hc"
)

func newDebugCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:    "debug",
		Short:  "Low-level tools for poking at rotor's dependencies",
		Hidden: true,
	}
	cmd.AddCommand(newDebugHcCmd(a))
	return cmd
}

func newDebugHcCmd(a *app) *cobra.Command {
	var socket string
	cmd := &cobra.Command{
		Use:   "hc <method> [json-params]",
		Short: "Send one raw request to herdr-core and print the result",
		Long: "Send one raw request to herdr-core and print the result.\n\n" +
			"events.subscribe is streamed through rotor's reconnecting client: each event is printed as a\n" +
			"JSON line until interrupted. A missing socket is an error; no core is started.",
		Example: `  rotor debug hc server.status
  rotor debug hc terminal.get '{"terminal":"t1"}'
  rotor debug hc events.subscribe '{"labels":{"rotor.project":"home"}}'`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if socket == "" {
				p, err := hc.SocketPath()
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
			c := hc.New(socket)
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
	cmd.Flags().StringVar(&socket, "socket", "", "herdr-core socket (default: $HC_TERMINAL_SOCKET, else $HC_SOCKET, else the session socket)")
	return cmd
}

// debugEvent is the printed form of an hc.Event.
type debugEvent struct {
	Kind      hc.EventKind  `json:"kind"`
	Seq       uint64        `json:"seq"`
	Terminal  string        `json:"terminal,omitempty"`
	Reconnect bool          `json:"reconnect,omitempty"`
	Missed    bool          `json:"missed,omitempty"`
	Terminals []hc.Terminal `json:"terminals,omitempty"`
	// State is rotor's reading of the terminal after the event (hc.LiveState).
	State string          `json:"state,omitempty"`
	Err   string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

func debugSubscribe(cmd *cobra.Command, a *app, c *hc.Client, params json.RawMessage) error {
	var p hc.SubscribeParams
	if params != nil {
		dec := json.NewDecoder(bytes.NewReader(params))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			return fmt.Errorf("events.subscribe params (labels, terminal): %w", err)
		}
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	enc := json.NewEncoder(a.stdout)
	var m hc.Mirror
	for ev := range c.Subscribe(ctx, p).Events() {
		d := debugEvent{
			Kind: ev.Kind, Seq: ev.Seq, Terminal: ev.Terminal, Reconnect: ev.Reconnect, Missed: ev.Missed,
			Terminals: ev.Terminals, Data: ev.Data,
		}
		m.Apply(ev)
		if t, ok := m.Terminals[ev.Terminal]; ok {
			d.State = t.LiveState().String()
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
