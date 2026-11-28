package commands

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/scaffold"
	"github.com/chasebank87/PourOver/internal/ui"
	"github.com/spf13/cobra"
)

// NewInitCmd returns the init subcommand.
func NewInitCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Scaffold ~/.pourover config",
		Long: `Create ~/.pourover with pourover.lua, packages.lua, and an example
config/ tree for file-link sources. Refuses to overwrite existing files
unless --force is set.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runInit(cmd, force)
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "overwrite existing scaffold files")
	return cmd
}

func runInit(cmd *cobra.Command, force bool) error {
	configPath, err := configFlagPath(cmd)
	if err != nil {
		return err
	}

	var cfgDir string
	if configPath != "" {
		cfgDir = filepath.Dir(configPath)
	} else {
		cfgDir, err = paths.DefaultConfigDir()
		if err != nil {
			return err
		}
	}

	if !force {
		// Checked here (scaffold checks again) so the message shows ~/...
		rootPath := filepath.Join(cfgDir, paths.ConfigFileName)
		if _, err := os.Stat(rootPath); err == nil {
			return fmt.Errorf("config already exists at %s (use --force to overwrite)", paths.DisplayHome(rootPath))
		}
	}
	if err := scaffold.InitConfigDir(cfgDir, force); err != nil {
		return err
	}
	ui.Successf(cmd.OutOrStdout(), "☕ Initialized PourOver config in %s", paths.DisplayHome(cfgDir))
	return nil
}
