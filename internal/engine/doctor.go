package engine

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/chasebank87/PourOver/internal/backup"
	"github.com/chasebank87/PourOver/internal/config"
	"github.com/chasebank87/PourOver/internal/configgit"
	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/pam"
	"github.com/chasebank87/PourOver/internal/state"
)

// DoctorCheck is one health check result.
type DoctorCheck struct {
	Name   string
	OK     bool
	Warn   bool // advisory; does not fail DoctorReport.OK()
	Detail string
}

// DoctorReport aggregates doctor checks.
type DoctorReport struct {
	Checks []DoctorCheck
}

// OK reports whether every non-warn check passed.
func (r DoctorReport) OK() bool {
	for _, c := range r.Checks {
		if !c.OK {
			return false
		}
	}
	return true
}

// Summary is the closing line for a passing report: "All checks passed." or,
// with advisory warnings, "All checks passed (1 warning)." /
// "All checks passed (2 warnings)."
func (r DoctorReport) Summary() string {
	n := 0
	for _, c := range r.Checks {
		if c.OK && c.Warn {
			n++
		}
	}
	if n == 0 {
		return "All checks passed."
	}
	return fmt.Sprintf("All checks passed (%s).", countNoun(n, "warning", "warnings"))
}

// DoctorInputs supplies paths and pre-probed PATH / brew status for Doctor.
// Frontends probe brew/pourover on PATH; engine runs filesystem and config checks.
type DoctorInputs struct {
	ConfigPath  string
	StateDir    string
	Manifest    config.Manifest
	BrewOK      bool
	BrewErr     string
	PouroverOK  bool
	PouroverErr string
}

// Doctor runs environment health checks and returns structured results.
// It parses the config once (in.Manifest is only used when that parse fails)
// and never creates the state dir: a missing one is reported as a failed
// "state" check so the opt-in doctor fix (EnsureStateDir) can create it.
func Doctor(in DoctorInputs) (DoctorReport, error) {
	var checks []DoctorCheck

	cfg := loadDoctorConfig(in.ConfigPath)
	manifest := in.Manifest
	if cfg.loaded {
		manifest = cfg.manifest
	}

	checks = append(checks, pouroverDoctorCheck(in.PouroverOK, in.PouroverErr))

	if in.BrewOK {
		checks = append(checks, DoctorCheck{Name: "brew", OK: true, Detail: "available"})
	} else {
		detail := in.BrewErr
		if detail == "" {
			detail = "brew not available"
		}
		checks = append(checks, DoctorCheck{Name: "brew", OK: false, Detail: detail})
	}

	switch {
	case cfg.statErr != nil && os.IsNotExist(cfg.statErr):
		checks = append(checks, DoctorCheck{
			Name:   "config",
			OK:     false,
			Detail: fmt.Sprintf("not found at %s (run pourover init)", in.ConfigPath),
		})
	case cfg.statErr != nil:
		checks = append(checks, DoctorCheck{Name: "config", OK: false, Detail: cfg.statErr.Error()})
	case cfg.loadErr != nil:
		checks = append(checks, DoctorCheck{Name: "config", OK: false, Detail: cfg.loadErr.Error()})
	default:
		checks = append(checks, DoctorCheck{Name: "config", OK: true, Detail: in.ConfigPath})
	}
	if cfg.statErr == nil && len(cfg.warnings) > 0 {
		msgs := make([]string, len(cfg.warnings))
		for i, w := range cfg.warnings {
			msgs[i] = w.String()
		}
		checks = append(checks, DoctorCheck{
			Name:   "config-keys",
			OK:     true,
			Warn:   true,
			Detail: fmt.Sprintf("%s: %s", countNoun(len(msgs), "unknown key", "unknown keys"), strings.Join(msgs, "; ")),
		})
	}

	checks = append(checks, packagesDoctorCheck(cfg)...)
	checks = append(checks, masDoctorChecks(manifest)...)
	checks = append(checks, autoUpdateDoctorCheck(manifest)...)
	checks = append(checks, pamWatchIDDoctorCheck(manifest)...)
	checks = append(checks, stateDoctorCheck(in.StateDir))
	checks = append(checks, activationsDoctorCheck(in.StateDir)...)
	checks = append(checks, rollbackDoctorCheck(in.StateDir)...)

	if manifest.Backup.ICloud.Enabled {
		path, enabled, err := backup.ResolveICloudDir(manifest)
		if err != nil {
			checks = append(checks, DoctorCheck{Name: "icloud", OK: false, Detail: err.Error()})
		} else if !enabled {
			checks = append(checks, DoctorCheck{
				Name:   "icloud",
				OK:     false,
				Detail: "enabled in config but path unavailable (is iCloud Drive signed in?)",
			})
		} else {
			checks = append(checks, DoctorCheck{Name: "icloud", OK: true, Detail: path})
		}
	} else {
		checks = append(checks, DoctorCheck{Name: "icloud", OK: true, Detail: "disabled"})
	}

	checks = append(checks, gitDoctorCheck(in.ConfigPath, manifest)...)

	return DoctorReport{Checks: checks}, nil
}

// countNoun formats a count for doctor details: countNoun(1, "app", "apps")
// is "1 app", any other count takes the plural form.
func countNoun(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// doctorExecutable reports the running binary's path; tests replace it.
var doctorExecutable = os.Executable

// pouroverDoctorCheck reports whether pourover is on PATH. Doctor runs inside
// the pourover binary, so a missing PATH entry is only a warning: the binary
// works, it just is not reachable by name from a new shell.
func pouroverDoctorCheck(onPath bool, errDetail string) DoctorCheck {
	if onPath {
		return DoctorCheck{Name: "pourover", OK: true, Detail: "on PATH"}
	}
	detail := errDetail
	if detail == "" {
		detail = "pourover not found on PATH"
	}
	if exe, err := doctorExecutable(); err == nil && exe != "" {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		dir := filepath.Dir(exe)
		detail = fmt.Sprintf("%s; running from %s; add its directory to PATH: export PATH=\"%s:$PATH\"", detail, exe, dir)
	} else {
		detail += "; add the directory containing pourover to PATH"
	}
	return DoctorCheck{Name: "pourover", OK: true, Warn: true, Detail: detail}
}

// doctorConfig is the single parse of the config for one doctor run.
type doctorConfig struct {
	statErr  error // config file stat error (missing file etc.)
	loadErr  error // parse/validation error
	loaded   bool
	manifest config.Manifest
	warnings []config.Warning
}

func loadDoctorConfig(configPath string) doctorConfig {
	var c doctorConfig
	if _, err := os.Stat(configPath); err != nil {
		c.statErr = err
		return c
	}
	res, err := config.Load(configPath, config.LoadOptions{})
	c.warnings = res.Warnings
	if err != nil {
		c.loadErr = err
		return c
	}
	c.loaded = true
	c.manifest = res.Manifest
	return c
}

// stateDoctorCheck checks the state dir without creating it. A missing dir is
// a warning (a fresh machine before the first apply), and the opt-in doctor
// fix can still offer to create it.
func stateDoctorCheck(stateDir string) DoctorCheck {
	info, err := os.Stat(stateDir)
	if err != nil {
		if os.IsNotExist(err) {
			return DoctorCheck{
				Name:   "state",
				OK:     true,
				Warn:   true,
				Detail: fmt.Sprintf("%s does not exist yet (apply creates it; doctor fix can create it now)", stateDir),
			}
		}
		return DoctorCheck{Name: "state", OK: false, Detail: err.Error()}
	}
	if !info.IsDir() {
		return DoctorCheck{Name: "state", OK: false, Detail: fmt.Sprintf("%s is not a directory", stateDir)}
	}
	probe := filepath.Join(stateDir, ".pourover-doctor-write")
	if err := os.WriteFile(probe, []byte("ok\n"), 0o644); err != nil {
		return DoctorCheck{Name: "state", OK: false, Detail: "not writable: " + err.Error()}
	}
	_ = os.Remove(probe)
	return DoctorCheck{Name: "state", OK: true, Detail: stateDir}
}

// activationsDoctorCheck warns about an activations.json that cannot be
// read or parsed (nothing is reported while it is fine or missing). Apply
// moves a corrupt one aside and rebuilds it from history, so it is advisory.
func activationsDoctorCheck(stateDir string) []DoctorCheck {
	if stateDir == "" {
		return nil
	}
	_, exists, err := state.LoadActivations(stateDir)
	if err == nil {
		return nil
	}
	path := state.ActivationsFile(stateDir)
	fix := "PourOver moves it aside and rebuilds it from history on the next apply"
	if !exists {
		fix = "check its permissions"
	}
	return []DoctorCheck{{
		Name:   "activations",
		OK:     true,
		Warn:   true,
		Detail: fmt.Sprintf("%s: %v (%s)", path, err, fix),
	}}
}

// rollbackDoctorCheck warns when the default rollback target (see
// ResolveRollbackTarget) is missing frozen file content or holds content
// that does not match its hash, so pourover rollback could fail. Nothing is reported when there is no target or it is
// complete.
func rollbackDoctorCheck(stateDir string) []DoctorCheck {
	if stateDir == "" {
		return nil
	}
	if _, err := os.Stat(stateDir); err != nil {
		return nil
	}
	gen, err := ResolveRollbackTarget(stateDir, "")
	if err != nil {
		return nil
	}
	blobErr := generationBlobError(stateDir, gen.ID, gen.Files, blobHintHistorical)
	if blobErr == nil {
		return nil
	}
	return []DoctorCheck{{
		Name:   "rollback",
		OK:     true,
		Warn:   true,
		Detail: "default rollback target: " + blobErr.Error(),
	}}
}

func packagesDoctorCheck(cfg doctorConfig) []DoctorCheck {
	if cfg.statErr != nil {
		return nil // config check already covers missing file
	}
	if cfg.loadErr != nil {
		if isPackageNameHealthError(cfg.loadErr) {
			return []DoctorCheck{{Name: "packages", OK: false, Detail: cfg.loadErr.Error()}}
		}
		return []DoctorCheck{{Name: "packages", OK: true, Detail: "skipped (config invalid)"}}
	}
	m := cfg.manifest
	n := len(m.Packages.Formulae) + len(m.Packages.Casks)
	detail := fmt.Sprintf("%s; Homebrew tokens are lowercase", countNoun(n, "brew package", "brew packages"))
	if m.Packages.MasConfigured {
		detail = fmt.Sprintf("%d brew + %s; Homebrew tokens are lowercase", n, countNoun(len(m.Packages.Mas), "mas app", "mas apps"))
	}
	return []DoctorCheck{{
		Name:   "packages",
		OK:     true,
		Detail: detail,
	}}
}

func masDoctorChecks(m config.Manifest) []DoctorCheck {
	if !m.Packages.MasConfigured {
		return nil
	}
	if _, err := exec.LookPath("mas"); err != nil {
		return []DoctorCheck{{
			Name:   "mas",
			OK:     true,
			Warn:   true,
			Detail: "packages.mas configured but mas not on PATH (will install via brew on apply)",
		}}
	}
	ctx := context.Background()
	state, err := discovery.DiscoverMas(ctx, discovery.NewExecMasRunner())
	if err != nil {
		return []DoctorCheck{{
			Name:   "mas",
			OK:     true,
			Warn:   true,
			Detail: "mas list failed: " + err.Error(),
		}}
	}
	listed := make(map[int64]struct{}, len(state.Apps))
	for _, app := range state.Apps {
		listed[app.ID] = struct{}{}
	}
	probe := discovery.DefaultMasDiskProbe
	if probe == nil {
		probe = discovery.HostMasDiskProbe{}
	}
	var lag []string
	for _, want := range m.Packages.Mas {
		if _, ok := listed[want.ID]; ok {
			continue
		}
		exists, adamID := probe.FindApp(want.Name)
		if !exists {
			continue
		}
		if adamID != 0 && adamID != want.ID {
			continue
		}
		lag = append(lag, discovery.FormatMasDiskHint(want.Name, want.ID))
	}
	detail := fmt.Sprintf("mas list reports %s; %d declared", countNoun(len(state.Apps), "app", "apps"), len(m.Packages.Mas))
	if len(lag) > 0 {
		return []DoctorCheck{{
			Name:   "mas",
			OK:     true,
			Warn:   true,
			Detail: detail + "; Spotlight lag: " + strings.Join(lag, "; "),
		}}
	}
	return []DoctorCheck{{Name: "mas", OK: true, Detail: detail}}
}

func autoUpdateDoctorCheck(m config.Manifest) []DoctorCheck {
	au := m.Packages.AutoUpdate
	if !au.Configured {
		return nil
	}
	if !au.Enable {
		return []DoctorCheck{{Name: "brew-autoupdate", OK: true, Detail: "managed, disabled"}}
	}
	st, err := discovery.DefaultAutoupdateProbe.Discover()
	if err != nil {
		return []DoctorCheck{{
			Name:   "brew-autoupdate",
			OK:     true,
			Warn:   true,
			Detail: "status unknown: " + err.Error(),
		}}
	}
	if st.Running {
		return []DoctorCheck{{
			Name:   "brew-autoupdate",
			OK:     true,
			Detail: "enabled; launch agent running",
		}}
	}
	return []DoctorCheck{{
		Name:   "brew-autoupdate",
		OK:     true,
		Warn:   true,
		Detail: "enabled in config but not running (will start on apply)",
	}}
}

func pamWatchIDDoctorCheck(m config.Manifest) []DoctorCheck {
	sl := m.MacOS.Security.PAM.SudoLocal
	if !sl.Configured || !sl.Enable || !sl.WatchIDAuth {
		return nil
	}
	candidates := pam.DefaultWatchIDSearchPaths("")
	if _, ok := pam.FindModule(candidates); ok {
		return []DoctorCheck{{Name: "pam-watchid", OK: true, Detail: "pam_watchid.so found"}}
	}
	return []DoctorCheck{{
		Name:   "pam-watchid",
		OK:     true,
		Warn:   true,
		Detail: "watch_id_auth enabled but pam_watchid.so not found; install pam-watchid manually (not a Homebrew core formula)",
	}}
}

func isPackageNameHealthError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "lowercase Homebrew token")
}

func gitDoctorCheck(configPath string, manifest config.Manifest) []DoctorCheck {
	if !manifest.Backup.Git.Enabled {
		return []DoctorCheck{{Name: "git", OK: true, Detail: "disabled"}}
	}
	cfgDir := filepath.Dir(configPath)
	if !configgit.IsRepo(cfgDir) {
		return []DoctorCheck{{
			Name:   "git",
			OK:     false,
			Detail: fmt.Sprintf("enabled but %s is not a git repo", cfgDir),
		}}
	}
	remote := manifest.Backup.Git.Remote
	if remote == "" {
		if u, err := configgit.RemoteURL(cfgDir); err == nil {
			remote = u
		}
	}
	dirty, err := configgit.StatusDirty(cfgDir)
	if err != nil {
		return []DoctorCheck{{Name: "git", OK: false, Detail: err.Error()}}
	}
	state := "clean"
	if dirty {
		state = "dirty"
	}
	detail := fmt.Sprintf("%s (%s)", remote, state)
	if remote == "" {
		detail = "repo local only; no remote configured (" + state + ")"
	}
	return []DoctorCheck{{Name: "git", OK: true, Detail: detail}}
}
