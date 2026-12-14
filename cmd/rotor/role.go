package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/role"
)

func newRoleCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:    "role",
		Short:  "Commands the mgmt and planner sessions run",
		Hidden: true,
	}
	cmd.AddCommand(newRoleSessionCmd(a))
	return cmd
}

// sessionStart is the part of Claude Code's SessionStart hook input rotor reads.
type sessionStart struct {
	SessionID string `json:"session_id"`
	Cwd       string `json:"cwd"`
}

func newRoleSessionCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "session",
		Short: "Record the role's live Claude Code session and tell it its role (its SessionStart hook)",
		Long: "Record the role's live Claude Code session: Claude Code's SessionStart hook, which rotor init\n" +
			"installs in .claude/settings.local.json. It reads the hook's JSON from stdin and, when $" + role.Env + "\n" +
			"is mgmt or planner, writes the session id to state/roles/<role>.json in the project's data\n" +
			"directory and\n" +
			"prints the hook's JSON output, whose additionalContext tells the session its role and skill\n" +
			"(stdout goes into the agent's context). It prints that even when recording fails. For any other\n" +
			"role it does nothing and prints nothing. It always exits 0; errors go to stderr.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := recordRoleSession(cmd, a); err != nil {
				fmt.Fprintln(a.stderr, "rotor role session:", err)
			}
			if out := role.HookOutput(os.Getenv(role.Env)); out != nil {
				if _, err := a.stdout.Write(out); err != nil {
					fmt.Fprintln(a.stderr, "rotor role session:", err)
				}
			}
			return nil
		},
	}
}

func recordRoleSession(cmd *cobra.Command, a *app) error {
	r := os.Getenv(role.Env)
	if r != hc.RoleMgmt && r != hc.RolePlanner {
		return nil
	}
	b, err := io.ReadAll(cmd.InOrStdin())
	if err != nil {
		return err
	}
	var in sessionStart
	if err := json.Unmarshal(b, &in); err != nil {
		return fmt.Errorf("hook input: %w", err)
	}
	if in.SessionID == "" {
		return errors.New("hook input has no session_id")
	}
	dir := a.dir
	if in.Cwd != "" {
		dir = in.Cwd
	}
	root, err := a.git.MainRoot(cmd.Context(), dir)
	if err != nil {
		return err
	}
	cfg, err := config.Load(root)
	if err != nil {
		return err
	}
	// Recording in an unmigrated checkout would put state in the data directory rotor migrate
	// moves .rotor/ into, and it refuses a target that holds files.
	if err := checkHome(cfg); err != nil {
		return err
	}
	_, err = role.Save(cfg.Data, r, role.Record{Session: in.SessionID})
	return err
}
