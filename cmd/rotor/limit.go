package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/limit"
)

func newLimitCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "limit",
		Short: "Show the account hold: whether a usage limit stops rotor starting agents",
		Long: "Show the account hold (read-only). When one of the project's agents stops on Claude Code's usage limit,\n" +
			"server throttling or an expired login, rotor starts no agent until the hold lifts (usage_limit_backoff,\n" +
			"throttle_backoff) or, for an expired login, until you log in again and run rotor resume, which clears it\n" +
			"early too. Running agents carry on, and the interrupted ones are told to carry on once it lifts.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			data, err := a.data(cmd.Context())
			if err != nil {
				return err
			}
			s, err := limit.Read(data)
			if err != nil {
				return err
			}
			fmt.Fprintln(a.stdout, s)
			return nil
		},
	}
}
