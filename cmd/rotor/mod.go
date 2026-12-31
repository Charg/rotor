package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/mod"
)

func newModCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mod",
		Short: "Install or uninstall the rotor board as a herdr-app mod",
	}
	cmd.AddCommand(newModInstallCmd(a), newModUninstallCmd(a))
	return cmd
}

func newModInstallCmd(a *app) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Write or update the rotor mod in the herdr app's folder",
		Long: "Write the rotor mod into mods/rotor of the herdr app's folder (~/.config/herdr-app, or\n" +
			"$HERDR_APP_HOME), or bring the one there up to this rotor's version. The mod shows the board of\n" +
			"the project its space is in, and runs rotor commands: to read it, and for each of its buttons.\n" +
			"Nothing else in rotor installs or updates it; rotor doctor warns when it differs.\n" +
			"Refuses a mods/rotor it didn't install, or one edited since: --force replaces it and keeps the\n" +
			"old folder in " + mod.BackupDir + "/ beside mods/. A symlinked mods/rotor is left alone.",
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			appDir, err := mod.AppDir()
			if err != nil {
				return err
			}
			c, err := mod.Install(appDir, mod.Options{Force: force})
			if c.Backup != "" {
				fmt.Fprintln(a.stdout, "moved the mod that was there to", c.Backup)
			}
			if err != nil {
				return err
			}
			switch c.State {
			case mod.Linked:
				fmt.Fprintf(a.stdout, "%s is a symlink, left alone\n", c.Dir)
				return nil
			case mod.Current:
				fmt.Fprintf(a.stdout, "the rotor mod in %s is current\n", c.Dir)
			case mod.Updated:
				fmt.Fprintf(a.stdout, "updated the rotor mod in %s\n", c.Dir)
			default:
				fmt.Fprintf(a.stdout, "wrote the rotor mod to %s\n", c.Dir)
			}
			fmt.Fprint(a.stdout, "It runs rotor commands: to read the board, and for each button you press in it.\n"+
				"Open it in herdr-app with \"Rotor board\" in the command palette, in a space of the project.\n"+
				"The board's tab still has to run: it runs the reconciler.\n")
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "replace a mods/rotor that was edited or that rotor didn't install, keeping a backup")
	return cmd
}

func newModUninstallCmd(a *app) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Remove the rotor mod from the herdr app's folder",
		Long: "Remove what rotor mod install wrote: mods/rotor in the herdr app's folder (~/.config/herdr-app, or\n" +
			"$HERDR_APP_HOME), of this rotor's version or another. Does nothing when it isn't installed.\n" +
			"Refuses a mods/rotor that was edited or holds files rotor doesn't know: --force moves the folder\n" +
			"to " + mod.BackupDir + "/ beside mods/. One that rotor didn't install, or that is a symlink, is always\n" +
			"refused.",
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			appDir, err := mod.AppDir()
			if err != nil {
				return err
			}
			c, err := mod.Uninstall(appDir, mod.Options{Force: force})
			if err != nil {
				return err
			}
			switch {
			case c.State == mod.Missing:
				fmt.Fprintf(a.stdout, "the rotor mod isn't installed: there is no %s\n", c.Dir)
				return nil
			case c.Backup != "":
				fmt.Fprintf(a.stdout, "moved the rotor mod from %s to %s\n", c.Dir, c.Backup)
			default:
				fmt.Fprintf(a.stdout, "removed the rotor mod from %s\n", c.Dir)
			}
			fmt.Fprintln(a.stdout, "A Rotor board tab still open in herdr-app can be closed.")
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "move a mods/rotor that was edited or holds other files to "+mod.BackupDir+"/")
	return cmd
}
