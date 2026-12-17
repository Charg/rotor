package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/inbox"
	"github.com/Charg/rotor/internal/job"
)

func newInboxCmd(a *app) *cobra.Command {
	var hook bool
	cmd := &cobra.Command{
		Use:   "inbox [<NNNNN>]",
		Short: "Print the messages waiting in a job worker's inbox",
		Long: "Print the messages waiting in a job's inbox: the worker's own ($" + inbox.Env + "), which it then\n" +
			"counts as read, or job NNNNN's, which a person only looks at. rotor puts a message there when it\n" +
			"(or rotor job tell) has one for a worker that is working, and the worker's hooks point it at them.\n\n" +
			"With --hook it is that hook: Claude Code's PostToolUse or Stop hook input on stdin, $" + inbox.Env + "\n" +
			"naming the inbox. It prints the hook's JSON when messages are waiting, naming their files, and\n" +
			"marks them read. It always exits 0, errors going to stderr, so a broken inbox never stops the agent.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if hook {
				if len(args) > 0 {
					return errors.New("--hook takes no job: it reads $" + inbox.Env)
				}
				if err := inboxHook(cmd, a); err != nil {
					fmt.Fprintln(a.stderr, "rotor inbox:", err)
				}
				return nil
			}
			dir, take := os.Getenv(inbox.Env), true
			if len(args) == 1 {
				n, err := job.ParseSerial(args[0])
				if err != nil {
					return err
				}
				data, err := a.data(cmd.Context())
				if err != nil {
					return err
				}
				dir, take = inbox.Dir(data, n), false
			}
			if dir == "" {
				return errors.New("no inbox: name a job, or run it as a job's worker ($" + inbox.Env + ")")
			}
			return printInbox(a, dir, take)
		},
	}
	cmd.Flags().BoolVar(&hook, "hook", false, "run as the worker's Claude Code hook (PostToolUse, Stop)")
	return cmd
}

// inboxHook answers one hook call for the inbox $ROTOR_INBOX names; without one it does nothing.
func inboxHook(cmd *cobra.Command, a *app) error {
	dir := os.Getenv(inbox.Env)
	if dir == "" {
		return nil
	}
	ev, err := inbox.ReadEvent(cmd.InOrStdin())
	if err != nil {
		return err
	}
	out, err := inbox.Hook(ev, dir)
	if err != nil || out == nil {
		return err
	}
	_, err = a.stdout.Write(out)
	return err
}

// printInbox prints the pending messages in dir, each under its path, and, when take, marks them
// read.
func printInbox(a *app, dir string, take bool) error {
	names, err := inbox.Pending(dir)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		fmt.Fprintln(a.stdout, "no messages waiting")
		return nil
	}
	for i, n := range names {
		b, err := os.ReadFile(filepath.Join(dir, inbox.PendingDir, n))
		if err != nil {
			return err
		}
		if i > 0 {
			fmt.Fprintln(a.stdout)
		}
		fmt.Fprintf(a.stdout, "== %s\n%s", n, b)
	}
	if take {
		_, err = inbox.Deliver(dir, names)
	}
	return err
}
