package commands

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/configimport"
	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/scaffold"
	"github.com/chasebank87/PourOver/internal/ui"
	"github.com/spf13/cobra"
)

// NewImportCmd returns the import subcommand.
func NewImportCmd() *cobra.Command {
	var (
		doPackages bool
		doFiles    bool
		dryRun     bool
		force      bool
		filesAll   bool
		targets    []string
	)
	cmd := &cobra.Command{
		Use:   "import",
		Short: "Import existing brew/mas packages and files into PourOver config",
		Long: `Import discovers installed Homebrew packages, Mac App Store apps
(via mas list), and common config/dotfile paths, then writes packages.lua
and files.links under ~/.pourover.

File import is selective: on a TTY you choose which paths to manage.
Home dotfiles are pre-selected; ~/.config/<app> trees are opt-in (apps like
Cursor store more than static config there). Use --target for scripts, or
--files-all to import every discovered candidate (CI).

By default a re-import merges: newly discovered packages and file targets are
added; existing declarations are kept (nothing is removed from config).
Use --force to replace packages (and, with --files-all, the full link set).
Use --dry-run to preview.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runImport(cmd, importFlags{
				packages: doPackages,
				files:    doFiles,
				dryRun:   dryRun,
				force:    force,
				filesAll: filesAll,
				targets:  targets,
			})
		},
	}
	cmd.Flags().BoolVar(&doPackages, "packages", true, "import installed brew formulae/casks and App Store apps into packages.lua")
	cmd.Flags().BoolVar(&doFiles, "files", true, "import existing config/dotfile paths into files.links")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "preview import without writing config or retargeting files")
	cmd.Flags().BoolVar(&force, "force", false, "replace packages with the discovered set; with --files-all also replace all links")
	cmd.Flags().BoolVar(&filesAll, "files-all", false, "import every discovered file candidate without a picker (required for non-TTY unless --target)")
	cmd.Flags().StringArrayVar(&targets, "target", nil, "import only these file targets (repeatable; e.g. --target ~/.config/nvim)")
	cmd.AddCommand(newImportMacOSCmd())
	return cmd
}

type importFlags struct {
	packages bool
	files    bool
	dryRun   bool
	force    bool
	filesAll bool
	targets  []string
}

func runImport(cmd *cobra.Command, flags importFlags) error {
	if !flags.packages && !flags.files {
		return fmt.Errorf("nothing to import: enable --packages and/or --files")
	}

	configFlag, err := configFlagPath(cmd)
	if err != nil {
		return err
	}
	verbose, err := cmd.Root().PersistentFlags().GetBool("verbose")
	if err != nil {
		return err
	}

	var cfgDir, configPath string
	if configFlag != "" {
		configPath = configFlag
		cfgDir = filepath.Dir(configPath)
	} else {
		cfgDir, err = paths.DefaultConfigDir()
		if err != nil {
			return err
		}
		configPath = filepath.Join(cfgDir, paths.ConfigFileName)
	}

	if verbose {
		ui.Mutedf(cmd.ErrOrStderr(), "import into %s", paths.DisplayHome(cfgDir))
	}
	if !flags.dryRun {
		release, err := acquireDefaultRunLock()
		if err != nil {
			return err
		}
		defer release()
	}

	// A missing config is scaffolded only once the import has passed its
	// checks (BeforeWrite), so a refused import leaves nothing behind.
	needScaffold := false
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		if flags.dryRun {
			fmt.Fprintf(cmd.OutOrStdout(), "would scaffold config in %s\n", paths.DisplayHome(cfgDir))
		} else {
			needScaffold = true
		}
	} else if err != nil {
		return fmt.Errorf("stat config %s: %w", configPath, err)
	}
	scaffolded := false

	var runner discovery.Runner
	if flags.packages {
		runner = discovery.NewExecRunner()
	}
	opts := engine.ImportOptions{
		ConfigDir:   cfgDir,
		ConfigPath:  configPath,
		Packages:    flags.packages,
		Files:       flags.files,
		DryRun:      flags.dryRun,
		Force:       flags.force,
		FilesAll:    flags.filesAll,
		FileTargets: flags.targets,
	}
	if needScaffold {
		opts.BeforeWrite = func() error {
			if err := scaffold.InitConfigDir(cfgDir, false); err != nil {
				return err
			}
			scaffolded = true
			return nil
		}
	}
	if flags.files && len(flags.targets) == 0 && !flags.filesAll {
		if ui.CanPickFiles() {
			managed := map[string]struct{}{}
			if m, err := config.LoadManifest(configPath); err == nil {
				for _, l := range m.Files.Links {
					managed[configimport.NormalizeTargetDecl(l.Target)] = struct{}{}
				}
			}
			opts.FileSelect = func(cands []configimport.FileCandidate) ([]configimport.FileCandidate, error) {
				items := ui.BuildFilePickItems(cands, managed)
				return ui.PickFileCandidates(items)
			}
		} else {
			return fmt.Errorf("file import on a non-TTY requires --target or --files-all")
		}
	}
	result, err := engine.Import(cmd.Context(), runner, opts)
	if err != nil {
		if err == ui.ErrPickAborted {
			ui.Mutedf(cmd.ErrOrStderr(), "Import cancelled.")
			return nil
		}
		if scaffolded {
			return fmt.Errorf("%w\n(only the config scaffold in %s was created)", err, paths.DisplayHome(cfgDir))
		}
		return err
	}

	out := cmd.OutOrStdout()
	printImportResult(out, cmd.ErrOrStderr(), verbose, result)

	if flags.dryRun {
		ui.Mutedf(out, "Dry run only; no files were modified.")
	} else {
		ui.Successf(out, "☕ Import complete. Run `pourover plan` to review.")
		if m, err := config.LoadManifest(configPath); err == nil {
			maybeAutoPushConfig(cmd, configPath, m)
		}
	}
	return nil
}

// importDest describes where an import writes path, to append directly
// after the summary: " -> ~/x" or, in a dry run, "; would write ~/x".
func importDest(dryRun bool, path string) string {
	if dryRun {
		return "; would write " + paths.DisplayHome(path)
	}
	return " -> " + paths.DisplayHome(path)
}

func printImportResult(out, errOut io.Writer, verbose bool, result engine.ImportResult) {
	if result.PackagesDone {
		dest := importDest(result.DryRun, result.PackagesPath)
		if result.ForceReplace {
			fmt.Fprintf(out, "packages: replace with %s%s\n",
				packageCounts("", len(result.Taps), len(result.Formulae), len(result.Casks), len(result.Mas)), dest)
		} else {
			fmt.Fprintf(out, "packages: %s (total %s)%s\n",
				packageCounts("+", len(result.AddedTaps), len(result.AddedFormulae), len(result.AddedCasks), len(result.AddedMas)),
				packageCounts("", len(result.Taps), len(result.Formulae), len(result.Casks), len(result.Mas)), dest)
			for _, name := range result.AddedTaps {
				fmt.Fprintf(out, "  + tap %s\n", name)
			}
			for _, name := range result.AddedFormulae {
				fmt.Fprintf(out, "  + formula %s\n", name)
			}
			for _, name := range result.AddedCasks {
				fmt.Fprintf(out, "  + cask %s\n", name)
			}
			for _, app := range result.AddedMas {
				fmt.Fprintf(out, "  + mas %s (%d)\n", app.Name, app.ID)
			}
		}
	}
	if result.FilesDone {
		if verbose {
			for _, target := range result.SkippedLinks {
				fmt.Fprintf(errOut, "skip existing link %s\n", target)
			}
		}
		for _, st := range result.SkippedTargets {
			fmt.Fprintf(out, "skipped %s (%s)\n", st.Target, st.Reason)
		}
		for _, line := range result.FileLines {
			if line.Note != "" {
				fmt.Fprintf(out, "file: %s -> %s (%s)\n", line.TargetDecl, line.RelSource, line.Note)
				continue
			}
			fmt.Fprintf(out, "file: %s -> %s\n", line.TargetDecl, line.RelSource)
		}
		switch {
		case result.ReplacedLinks:
			fmt.Fprintf(out, "files: replace with %s\n", plural(len(result.Links), "link", "links"))
		case result.ForceReplace:
			fmt.Fprintf(out, "files: add/replace %s (+%d new, total %d)\n",
				plural(len(result.ImportedLinks), "link", "links"), len(result.AddedLinks), len(result.Links))
		default:
			fmt.Fprintf(out, "files: +%s (total %d)\n", plural(len(result.AddedLinks), "link", "links"), len(result.Links))
		}
	}
	if result.WroteRoot {
		if result.DryRun {
			fmt.Fprintf(out, "would write %s\n", paths.DisplayHome(result.ConfigPath))
		} else {
			fmt.Fprintf(out, "wrote %s\n", paths.DisplayHome(result.ConfigPath))
		}
	}
}

// packageCounts formats "1 tap, 2 formulae, 0 casks, 1 mas app", each count
// prefixed with prefix (e.g. "+").
func packageCounts(prefix string, taps, formulae, casks, mas int) string {
	return strings.Join([]string{
		prefix + plural(taps, "tap", "taps"),
		prefix + plural(formulae, "formula", "formulae"),
		prefix + plural(casks, "cask", "casks"),
		prefix + plural(mas, "mas app", "mas apps"),
	}, ", ")
}

type importMacOSFlags struct {
	dryRun bool
	force  bool
}

func newImportMacOSCmd() *cobra.Command {
	var dryRun, force bool
	cmd := &cobra.Command{
		Use:   "macos",
		Short: "Import curated macOS defaults into macos.lua",
		Long: `Snapshot readable curated macOS defaults keys from the catalog into macos.lua.

By default merges newly discovered keys (add-only). Use --force to replace curated
macos.defaults sections with the snapshot. Use --dry-run to preview without writing.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runImportMacOS(cmd, importMacOSFlags{dryRun: dryRun, force: force}, discovery.NewExecDefaultsRunner())
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "preview import without writing macos.lua or pourover.lua")
	cmd.Flags().BoolVar(&force, "force", false, "replace curated macos.defaults with the discovered set (default: merge/add-only)")
	return cmd
}

func runImportMacOS(cmd *cobra.Command, flags importMacOSFlags, runner discovery.DefaultsRunner) error {
	configFlag, err := configFlagPath(cmd)
	if err != nil {
		return err
	}
	verbose, err := cmd.Root().PersistentFlags().GetBool("verbose")
	if err != nil {
		return err
	}

	var cfgDir, configPath string
	if configFlag != "" {
		configPath = configFlag
		cfgDir = filepath.Dir(configPath)
	} else {
		cfgDir, err = paths.DefaultConfigDir()
		if err != nil {
			return err
		}
		configPath = filepath.Join(cfgDir, paths.ConfigFileName)
	}

	if verbose {
		fmt.Fprintf(cmd.ErrOrStderr(), "import macos into %s\n", paths.DisplayHome(cfgDir))
	}
	if !flags.dryRun {
		release, err := acquireDefaultRunLock()
		if err != nil {
			return err
		}
		defer release()
	}

	result, err := engine.ImportMacOS(cmd.Context(), engine.ImportMacOSOptions{
		ConfigDir:  cfgDir,
		ConfigPath: configPath,
		DryRun:     flags.dryRun,
		Force:      flags.force,
		Runner:     runner,
	})
	if err != nil {
		return err
	}

	out := cmd.OutOrStdout()
	printImportMacOSResult(out, cmd.ErrOrStderr(), verbose, result)

	if flags.dryRun {
		ui.Mutedf(out, "Dry run only; no files were modified.")
	} else {
		ui.Successf(out, "☕ Import complete. Run `pourover plan` to review.")
		if m, err := config.LoadManifest(configPath); err == nil {
			maybeAutoPushConfig(cmd, configPath, m)
		}
	}
	return nil
}

const importMacOSPreviewLines = 40

func printImportMacOSResult(out, errOut io.Writer, verbose bool, result engine.ImportMacOSResult) {
	mode := "merge"
	if result.Force {
		mode = "replace"
	}
	if result.DryRun {
		fmt.Fprintf(out, "macos: read %s, +%d (%s); would write %s\n",
			plural(result.ReadCount, "key", "keys"), result.Added, mode, paths.DisplayHome(result.MacOSPath))
	} else {
		fmt.Fprintf(out, "macos: read %s, +%d (%s) -> %s\n",
			plural(result.ReadCount, "key", "keys"), result.Added, mode, paths.DisplayHome(result.MacOSPath))
	}
	if result.HasSystemScope && result.AdminNote != "" {
		ui.Mutedf(out, "%s", result.AdminNote)
	}
	if result.EnsuredRequire {
		ui.Successf(out, `☕ updated pourover.lua to require("macos")`)
	}
	if verbose {
		for _, w := range result.Warnings {
			ui.Warnf(errOut, "warning: %s", w)
		}
		if result.DryRun && result.Lua != "" {
			printLuaPreview(out, result.Lua, importMacOSPreviewLines)
		}
	}
}

func printLuaPreview(out io.Writer, lua string, maxLines int) {
	lines := strings.Split(lua, "\n")
	n := len(lines)
	truncated := false
	if n > maxLines {
		lines = lines[:maxLines]
		truncated = true
	}
	fmt.Fprintln(out, "--- macos.lua preview ---")
	for _, line := range lines {
		fmt.Fprintln(out, line)
	}
	if truncated {
		fmt.Fprintf(out, "... (%d more lines)\n", n-maxLines)
	}
}
