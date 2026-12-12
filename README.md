# PourOver

Declarative Homebrew, Mac App Store, defaults, and dotfile management for macOS.

**macOS only.** Linux and other platforms are out of scope.

## Install

With [Homebrew](https://brew.sh):

```bash
brew install chasebank87/tap/pourover
```

That installs `pourover` plus a `pour` alias (same CLI). Update it with `brew upgrade pourover`.

Or use the install script:

```bash
/bin/bash -c "$(curl -fsSL https://raw.githubusercontent.com/chasebank87/PourOver/main/scripts/install.sh)"
```

The script downloads the latest GitHub Release, checks the archive against the release's `checksums.txt` (SHA-256), bootstraps Homebrew if it is missing, and installs `pourover` and `pour`. A published `v*` release must exist. The script refuses to install when the checksum is missing or does not match. If Homebrew already manages `pourover`, the script writes nothing and tells you to run `brew upgrade pourover`.

If the install directory is not on `PATH` (often `~/.local/bin`), add it:

```bash
export PATH="$HOME/.local/bin:$PATH"
eval "$(brew shellenv)"   # if brew was just installed
```

Then: `pour init` (or `pourover init`).

### Switching from the install script to Homebrew

Homebrew will not link over files that already exist, so remove every copy the script installed first. The script uses `$(brew --prefix)/bin` when it can write there, then `/opt/homebrew/bin` or `/usr/local/bin`, then `~/.local/bin`. `which -a pourover pour` lists every copy on your `PATH`:

```bash
which -a pourover pour
rm -f "$(brew --prefix)/bin/pourover" "$(brew --prefix)/bin/pour"
rm -f /usr/local/bin/pourover /usr/local/bin/pour
rm -f ~/.local/bin/pourover ~/.local/bin/pour
brew install chasebank87/tap/pourover
```

If you ran `brew install` before removing the old files, Homebrew installed pourover but did not link it, and the old copy is still the one on your `PATH`. Remove the old files, then run `brew link --overwrite pourover`.

To check the result, run `readlink -f "$(command -v pourover)"`. The path should contain `Cellar/pourover/`.

## Quick start

New machine:

```bash
pourover init
pourover doctor
pourover plan
pourover plan --diff     # also show file and template diffs
pourover apply --dry-run
pourover apply
```

Existing brew packages / configs already on the Mac:

```bash
pourover init          # if needed
pourover import        # seed packages.lua + pick file links (use --force to overwrite)
pourover import macos  # snapshot curated defaults into macos.lua
pourover plan
pourover apply
```

`init` scaffolds `~/.pourover/` (`pourover.lua`, `packages.lua`, example `config/`). Use `--force` to overwrite. `apply --dry-run` matches `plan`. Use `apply --yes` to skip confirmation prompts (CI). `pourover config validate` checks the config without touching Homebrew or state.

Installed packages that config does not declare are not removed until you opt in once (see [Removal guard](#safety)). Existing files at declared targets are backed up before apply replaces them (see [File backups](#file-backups)).

## What apply does

`pourover apply` evaluates Lua, writes an **activation generation** under Application Support (frozen packages + file blobs), then activates it onto the live system. Editing sources under `~/.pourover` is **not** live — run `apply` (or `build`) to refresh.

Declared `files.links` are copied to targets as **regular files** (legacy PourOver symlinks are replaced). JSON action types stay `link_create` / `link_update` / `link_replace`; plan text says `create file` / `update file` / `replace file`. Finder junk (`.DS_Store`, AppleDouble `._*`), `__pycache__` / `.pyc`, and `.git` directories are skipped during import and activation.

In `policy.files_mode = "safe"` (default), apply lists owned-but-undeclared files one per line and asks `Proceed? [y/N]` before prune. `--yes` skips that prompt. A pruned regular file is moved into the file backups, not deleted.

This is evaluate-then-activate (nix-darwin inspired), not a Nix store. Homebrew remains the package engine.

## TUI

On an interactive terminal (stdin and stdout are TTYs), `pourover` with **no arguments** opens the TUI, and so does `pourover --config PATH` with no subcommand (the TUI then uses that config). `pourover tui` always opens it. Subcommands stay CLI.

Auto-launch does **not** run when a subcommand is passed, when stdin/stdout are not a TTY, or when `CI` is `true`/`1` or `GITHUB_ACTIONS=true`. In those cases `pourover --config PATH` alone prints help.

Home screens: Plan, Apply, Upgrade, Doctor (opt-in fixes), History, Backup/Restore, Import, Config (iCloud + git), Self-update. The CLI equivalents are `pourover history` and `pourover generations list`. The home screen shows the current generation and the last run, and a `drift:` line with the number of pending plan actions and of held-back removals. Plan shows the list.

- **Plan:** `d` switches between the action list and unified diffs of file and template changes.
- **Apply:** plans first, shows that plan for review, and applies exactly that plan after `y`/`enter` (`n`/`esc` goes back; `d` toggles diffs). The run lock is held from planning to the end of the run. When held-back removals can be opted in (see [Removal guard](#safety)), `p` adds them to the reviewed plan and `p` again takes them out. Applying with them included saves the opt-in, as `apply --prune` does.
- **Backup/Restore → File backups:** lists the files apply backed up; `enter` restores the selected one after a confirmation.
- **History:** select a generation and press `R` to preview a rollback, then confirm.

## Commands

| Command | Purpose |
|---------|---------|
| `tui` | Open the interactive TUI (also auto-launches on interactive no-args) |
| `init` | Scaffold config (`--force` overwrites) |
| `import` | Import installed brew packages, App Store apps, and common files (see [Import flags](#import-flags); `import macos` for defaults → `macos.lua`) |
| `files unmanage <target>...` | Drop matching `files.links` entries and their `lock.json` ownership; live files are left in place |
| `config validate` | Load and validate the config without brew discovery or state writes (`--strict` fails on unknown keys) |
| `config` | iCloud mirror and git config sync (`config icloud`, `config git`, `push` / `pull`) |
| `build` | Freeze config into an activation generation (no live writes) |
| `plan` | Show pending actions (`--json`, `--diff` for unified file diffs, `--exit-code` for 0 = none / 2 = pending / 1 = error, `--prune` to include held-back removes) |
| `apply` | Reconcile the system (`--dry-run`, `--diff` with `--dry-run`, `--yes`, `--quiet`, `--prune`) |
| `upgrade` | Self-update pourover (Homebrew installs are upgraded with brew instead), `brew update`, upgrade **outdated** declared brew/mas packages, then reapply (`--dry-run`, `--yes`, `--skip-self-update`, `--quiet`, `--prune`) |
| `self-update` | Replace the pourover binary from the latest GitHub Release (`--force` to replace a development build). Homebrew installs print `brew upgrade pourover` instead |
| `doctor` | Check PATH, brew, config, state dir, `activations.json`, iCloud, git sync (`--json`). Text output shows paths under your home directory as `~/…`; `--json` keeps absolute paths. Ends with `All checks passed.`, or `All checks passed (1 warning).` / `(N warnings).` when some checks only warn |
| `backup` | Force a local state snapshot (+ iCloud mirror when enabled). File backups are `backups` |
| `backups list` | List file backups by original path, newest first (`--target <path>`, `--json`) |
| `backups restore <backup-or-target>` | Put a file backup back at its original path (`--yes`) |
| `backups prune` | Remove old file backups (`--keep N`, `--older-than DUR`, `--dry-run`) |
| `restore` | Restore `lock.json` / `last-plan.json` (`--snapshot`, `--icloud`) |
| `history` | List past apply, upgrade and rollback runs, newest first (`--json`, `--limit` / `-n`) |
| `generations list` | List stored activation generations (`pourover generations` with no subcommand does the same), newest first (`*` marks the current one, `-` one never applied successfully, explained in a legend line; `--json`) |
| `rollback [id]` | Re-apply a stored generation (default: the previous successfully applied one) through the normal apply path (`--dry-run`, `--diff` with `--dry-run`, `--yes`, `--quiet`, `--prune`) |
| `completion <shell>` | Print a shell completion script (`bash`, `zsh`, `fish`, `powershell`) |

Global flags: `--config` (`~` is expanded), `--verbose` / `-v`, `--json`. `--json` works only on `plan`, `apply --dry-run`, `upgrade --dry-run`, `rollback --dry-run`, `doctor`, `history`, `generations` / `generations list`, `backups list` and `config validate`; any other command exits 2.

Shell completion, e.g. for zsh:

```bash
pourover completion zsh > "${fpath[1]}/_pourover"
```

Run `pourover completion <shell> --help` for each shell's setup. An unknown shell exits 2.

### Safety

- **Run lock.** `apply`, `upgrade`, `build`, `restore`, `import`, `rollback`, `files unmanage`, `config git restore`, `backup`, `backups restore` and `backups prune` (not with `--dry-run`) take an exclusive lock (`run.lock` in the state directory). A second run fails right away with `another pourover run is in progress (pid N)`. `plan`, dry runs, `doctor` and `backups list` do not take it.
- **Removal guard.** Installed formulae, casks, taps and managed App Store apps that config does not declare are held back (listed, not removed) until you opt in once. Opt in by passing `--prune` to `apply`, `upgrade` or `rollback`, or by answering yes when one of them asks on an interactive terminal. They do not ask on the first apply on a machine (no apply has fully succeeded yet), with `--yes`, or without a terminal, so `--yes` alone never opts in. The opt-in is saved as `removals_confirmed` in `lock.json`, even if that apply fails; after it, undeclared packages are removed according to `policy.uninstall_mode`. A no is saved too, for that held-back set (`removals_declined_set` in `lock.json`): later runs do not ask again until the set of held-back packages changes. `--prune` still opts in after a no. `non_destructive` never removes anything. `plan --prune` previews what `apply --prune` would remove.
- **Large removals.** Removing more than 20 packages at once always asks first, even in `strict` mode. With `--yes` apply proceeds and prints a warning.
- **File backups.** Apply backs up a file before it replaces or prunes it, whatever `policy.file_replace` says. See [File backups](#file-backups).
- **Ctrl-C.** Apply and upgrade stop between actions (the running brew/mas step is cancelled), record what completed, and exit 130. Ctrl-C at a prompt is treated the same way. The error names the phase that was skipped, e.g. `apply interrupted before casks: context canceled`.
- **Unknown keys.** Config keys PourOver does not know (usually typos) are printed as warnings with a "did you mean" hint by `plan`, `apply` and `upgrade`. `config validate --strict` turns them into errors.

`plan` / `apply` / `upgrade` / `rollback` show a PourOver header on a TTY (`NO_COLOR` / pipes / `--json` stay plain). Dry runs name the command, e.g. `☕ PourOver  upgrade (dry run)`. Apply and upgrade use a progress bar; Homebrew logs scroll underneath. `--quiet` / `-q` is summary-only. Plan text shows paths under your home directory as `~/…`; JSON keeps absolute paths.

`plan --diff` (or `apply --dry-run --diff`, `rollback --dry-run --diff`) follows the action list with a unified diff of each file and template change, live file against new content, colored on a terminal unless `NO_COLOR` is set. The `---` line is labeled `(live)` and the `+++` line `(pourover)`, e.g. `--- ~/.zshrc (live)`. Templates diff the rendered output. Rollback diffs use the file contents stored in that generation; when that stored content is missing or unreadable, the diff shows `(frozen content unavailable; diff skipped)` and never falls back to the current config source. Binary files and files over 256 KiB show `(binary or large file; diff skipped)`. That limit is for diffs only; apply writes files of any size. With `--json`, each file action gets a `diff` string. `apply --diff` or `rollback --diff` without `--dry-run` exits 2.

### File backups

Apply backs up a declared target (link, managed copy or template) before it overwrites it when the live file is not what PourOver last wrote there. The plan marks these actions:

| Note | When |
|------|------|
| `(existing file will be backed up)` | A different file is already at the target and PourOver has no record of writing it, e.g. on the first apply on a machine that already has that dotfile |
| `(local edits will be backed up)` | The file was edited since PourOver last wrote it (its hash differs from `lock.json` `applied_hashes`) |

Apply checks the live file again right before it replaces it. If the file was changed after the plan was made, it is backed up even when the plan did not mark it. A file that already holds the new content, or exactly what PourOver last wrote, is not backed up. Blocked targets under `policy.file_replace = "backup"` and pruned files are moved into the backups too.

Backups are copies under `backups/files/<UTC timestamp>/<absolute path>` in the state directory. A backup keeps each file's exact mode (including setuid, setgid and sticky bits), modification time and extended attributes; directories are copied whole, symlinks are copied as symlinks and FIFOs are recreated as FIFOs. `backups restore` puts all of that back. Extended attributes the filesystem cannot store are skipped. Sockets and devices cannot be copied. After the run, apply prints one `backed up ~/.zshrc -> ~/Library/Application Support/PourOver/state/backups/files/<stamp>/…` line per backup, then `Restore with: pourover backups restore <target>`. A backup that holds a socket or device gets a note that `backups restore` cannot restore it instead of the hint.

```bash
pourover backups list                     # by original path, newest first
pourover backups list --target ~/.config/nvim
pourover backups restore ~/.zshrc         # newest backup of that path
pourover backups restore <backup path>    # a specific backup
pourover backups prune --dry-run
pourover backups prune --keep 3
pourover backups prune --older-than 30d   # units: d, w, h, m, s
```

`backups restore` asks first unless `--yes`. It first copies the backup into a staging path next to the original. Only when that copy succeeds does it back up the file at the original path (if it differs from the backup) and swap the staged copy in, so a restore that fails while copying the backup leaves the live file and the backup list as they were. If the final swap fails after the live file was backed up, that recovery backup stays in the backup list and the error prints its path. Restoring the new backup undoes the restore. The restored backup is kept. "Already matches" means the content, mode, modification time and extended attributes all match; a file that differs only in metadata is restored. Restore refuses, without touching anything, when restoring would write through a parent directory that leads somewhere else than at backup time: a parent that was a real directory is now a symlink, or the parent now resolves to a different directory. Move it aside or restore by hand. When PourOver still manages the path, the next apply backs up the restored file and writes the config version again; change the config source, or run `pourover files unmanage`, to keep it.

`backups prune` with no flags removes backups older than 90 days. `--keep N` keeps the newest N backups of each path and removes the rest whatever their age. With both `--keep` and `--older-than`, a backup goes only when it is beyond the newest N and older than the given age. The newest backup of each path is always kept.

### Retention

After every successful apply, upgrade or rollback, PourOver removes old state:

| What | Kept |
|------|------|
| Generations | The current one, the 5 most recently activated distinct generations, and the newest 3 that were never activated (build-only, failed or declined applies) |
| Activation records (`activations.json`) | The newest 100 distinct generations. Re-applying the generation that is already newest updates its record instead of adding one, so repeated no-op applies never push older rollback targets out |
| State snapshots (`snapshots/`) | Newest 20 |
| History records (`history/`) | Newest 50 |
| File backups (`backups/files/`) | 90 days; the newest backup of each path is always kept |

`pourover build` prunes generations with the same limits, so repeated builds keep only the newest 3 never-activated ones. When `activations.json` or the history cannot be read, PourOver cannot tell which generations were activated, so it skips generation pruning and apply prints a warning. It also skips generation pruning on the run that rebuilds a corrupt `activations.json` (see [Rollback](#rollback)), because the rebuilt file only knows the activations that history still records.

### Rollback

`pourover rollback` with no id re-applies the most recent generation that a successful apply, upgrade or rollback activated before the current one. Build-only generations and generations whose apply failed are skipped. An explicit id can name any stored generation; rollback warns when that generation was never applied successfully. `generations list` marks those with `-`. When a stored file of the target generation is missing, or its content no longer matches the hash recorded at build time, rollback fails while planning, before it runs Homebrew or changes anything. The error names the file and suggests `pourover generations list` to pick another generation. `pourover doctor` warns when the default rollback target is damaged this way.

Each successful run records the generation it activated in `activations.json` in the state directory. Rollback and `generations list` read that file, so history retention never loses a rollback target, and generation retention keeps activated generations ahead of build-only ones. State written by older versions has no `activations.json`: PourOver then works out the activations from history records and `lock.json`, and the next successful run writes them into `activations.json`. If `activations.json` cannot be parsed, the next successful run renames it to `activations.json.corrupt-<UTC timestamp>`, rebuilds it the same way and prints a warning. That run skips generation pruning; if it fails before saving the rebuilt file, the next successful run finishes the repair and skips pruning too. Retention keeps confirmed activations first. Generations that the rebuild can only guess were activated get the retention slots left over. `pourover doctor` warns about an unreadable or corrupt `activations.json` too.

A rollback reconciles packages to that generation's list at their current versions; it does not downgrade. The removal guard applies as it does for apply. macOS defaults declared in that generation are written again, but defaults it does not declare keep their current values. `pourover.lua` is not changed, so the next `pourover apply` returns to your current config.

### Import flags

| Flag | Default | Meaning |
|------|---------|---------|
| `--packages` | on | Merge installed brew taps/formulae/casks and App Store apps (`mas list`) into `packages.lua` |
| `--files` | on | Merge common home/`~/.config` paths into `files.links` |
| `--target <path>` | none | Import only this file target (repeatable, e.g. `--target ~/.config/nvim`). A target that matches no candidate prints `skipped <target> (<reason>)`, where the reason is `path does not exist`, `inside ~/.config/<app>` or `not an import candidate` |
| `--files-all` | off | Import every discovered file candidate without the picker |
| `--dry-run` | off | Preview only |
| `--force` | off | Replace packages with the discovered set; with `--files-all`, also replace all links (default is add-only merge) |

On a TTY, file import opens a picker: home dotfiles are pre-selected and `~/.config/<app>` folders are opt-in, because a directory link owns the whole tree on apply. Without a TTY, file import needs `--target` or `--files-all` (or `--files=false`). Use `pourover files unmanage ~/.config/cursor` to stop managing a folder without deleting it.

Import is all or nothing. It stages every file copy and checks the patched `pourover.lua` before it writes anything; if a step fails, the steps already done are undone and the config directory is left as it was.

Import also refuses, before writing anything, when one config copy would overwrite a source another declaration uses: two imported targets whose sources are the same path or nested (for example `~/.zshrc` -> `config/home/zshrc` and `~/.config/home` -> `config/home`), or a copied source that equals, contains or sits inside the source of an existing declaration for a different target. Symlinks are followed hop by hop: a source that is a symlink to another source, to a path inside it, or to a directory that contains it conflicts with it too, and so does a copy that would replace any symlink along another source's chain (for example `alias -> config/home/zshrc -> vault/zshrc`, where importing `~/.zshrc` would replace `config/home/zshrc`). `--force` does not override this; it can still replace a declaration's own source. The error names both paths; import only one of the overlapping targets.

Import also refuses a target that is the same as, inside, or contains a target that config already declares (other than the same link, which `--force` may replace). Unmanage the existing link first with `pourover files unmanage`, or remove the existing `files.managed` or `files.templates` entry.

Re-import without `--force` only adds newly discovered items. A config copy that already exists and differs from the live file is skipped with a note; an identical one is declared as is. `--force` replaces it. Core taps (`homebrew/core`, `homebrew/cask`) are not written. App Store import writes `packages.mas` when `mas` is available.

`pourover import macos` is a separate subcommand (not `--macos`). It snapshots readable curated catalog keys into `macos.lua` and wires `require("macos")`. Same `--dry-run` / `--force` semantics.

## Config sketch

Taps may be strings or `{ name, trusted = false, url = "…" }` (default `trusted = true`; `url` is an optional custom clone URL). Mac App Store apps are a name → numeric ID map. Omit `mas` to leave App Store unmanaged; `mas = {}` manages and desires zero apps. Declaring `mas` implies the `mas` Homebrew formula. Apply runs `mas install`, then `mas get` on failure (first-time apps). Sign in to the App Store in the GUI. After a wipe, declared apps already on disk are treated as installed even if Spotlight/`mas list` lag. Casks install in chunks of 8 with an idle-output timeout.

Homebrew background updates (`brew autoupdate`) are optional. Omit `packages.auto_update` to leave an existing agent alone. Set it in `pourover.lua` (or `packages.lua`) to start or stop the launchd job.

```lua
-- pourover.lua
local packages = require("packages")
packages.auto_update = {
  enable = true,
  interval = "24h",
  upgrade = true,
  cleanup = true,
}
```

```lua
-- packages.lua
return {
  formulae = { "git" },
  casks = { "raycast" },
  mas = {
    Xcode = 497799835,
    ["1Password for Safari"] = 1569813296,
  },
}
```

Configs can branch per machine with the read-only `pourover.host` table (`hostname`, `short_hostname`, `arch`, `macos_version`, `user`):

```lua
local casks = { "raycast" }
if pourover.host.short_hostname == "work-mbp" then
  table.insert(casks, "slack")
end
return { packages = { casks = casks } }
```

macOS preferences (nix-darwin-style `defaults`) are **not** in the default init config. Snapshot them:

```bash
pourover import macos            # merge into macos.lua (add-only)
pourover import macos --force    # replace curated sections
pourover import macos --dry-run
```

```lua
macos = {
  defaults = {
    dock = { autohide = true, ["show-recents"] = false, tilesize = 48 },
    finder = { ShowPathbar = true, AppleShowAllExtensions = true },
    screencapture = { type = "png" },
  },
}
```

System-scope keys (`loginwindow`, `smb`, `SoftwareUpdate`) write under `/Library/Preferences` via `sudo defaults`. Expand coverage in `internal/config/macos_catalog.yaml`.

Optional sudo Touch ID / Apple Watch (writes `/etc/pam.d`; needs admin on apply). `watch_id_auth` needs a manual `pam-watchid` install; if the `.so` is missing, apply still writes reattach/Touch ID and `doctor` warns:

```lua
macos = {
  security = {
    pam = {
      sudo_local = {
        enable = true,
        reattach = true,
        touch_id_auth = true,
        watch_id_auth = false,
      },
    },
  },
}
```

Keep packages (and PourOver itself) up to date. Only **outdated declared** brew and mas packages are upgraded. `upgrade` runs `brew update` before discovering outdated packages. If `brew update` fails (for example, one tap's repository was deleted), PourOver prints a warning that names the failing tap and keeps going with Homebrew's existing index. `--dry-run` skips it and uses Homebrew's existing index:

```bash
pourover self-update
pourover upgrade
pourover upgrade --dry-run          # skips self-update and brew update
pourover upgrade --skip-self-update
```

`self-update` and the self-update step of `upgrade` verify the downloaded archive against the release's `checksums.txt` and abort on a missing or mismatched checksum. Development builds (version `dev` or any non-release version) are not replaced: `upgrade` skips the step with a note, and `self-update` refuses unless you pass `--force`.

When Homebrew installed pourover (the binary resolves into `Cellar/pourover/<version>/bin`), neither command touches the binary, even with `--force`. Replacing it would leave Homebrew's record of the installed version wrong. `self-update` prints `brew upgrade pourover` and exits 0. `upgrade` skips the GitHub download and upgrades the `pourover` formula with brew alongside your packages when it is outdated, even if `packages.lua` does not declare it. The new version takes effect on the next run. `--skip-self-update` leaves an undeclared `pourover` formula alone. `apply` and `upgrade --prune` also leave the `pourover` formula and the `chasebank87/tap` tap installed even when `packages.lua` does not declare them, so PourOver never uninstalls itself.

`apply` only installs missing packages (`HOMEBREW_NO_INSTALL_UPGRADE`). Retired cask tokens show `cask renamed: …` — update `packages.lua`; apply will not keep re-installing the old name. Auto-updating casks that are already current on disk are skipped; use `brew upgrade --cask --greedy` for those.

## Policies

`policy.uninstall_mode`:

- **safe** (default) — prompt once before uninstalling undeclared on-request packages/taps (dependency-only formulae ignored; core taps never untapped), and undeclared App Store apps when `packages.mas` is managed
- **strict** — uninstall without prompting
- **non_destructive** — never uninstall undeclared packages (including MAS when managed)

In `safe` and `strict`, removals also wait for the one-time opt-in described under [Safety](#safety).

`policy.file_replace`:

- **error** (default) — plan fails when a declared file target is an unexpected type (e.g. a directory)
- **backup** — back the target up under `<stateDir>/backups/files/<timestamp>/…`, then write (`force` is an alias)

Regular files that differ from what PourOver last wrote are backed up under every value (see [File backups](#file-backups)).

`policy.files_mode` (PourOver-owned undeclared targets from `lock.json` `owned_files`):

- **safe** (default) — plan emits `file_prune`; apply prompts once (multiline list)
- **strict** — prune without prompting
- **non_destructive** — never plan or apply prune

Use `files.unlink` for explicit removals. Old locks with empty `owned_files` never invent prune candidates. Renaming a target only by case (`~/Foo` to `~/foo`) does not prune or back up the file.

Packages listed under `formulae` or `casks` count as declared for either type. Prefer GUI apps in `casks`. App Store apps are `packages.mas` by ID, not casks.

## Paths

| Role | Default |
|------|---------|
| Config | `~/.pourover/` |
| State | `~/Library/Application Support/PourOver/state/` |
| iCloud mirror | `~/Library/Mobile Documents/com~apple~CloudDocs/PourOver/` |

State artifacts: `lock.json` (`applied_at`, `owned_files`, `generation_id`, `applied_hashes`, `removals_confirmed`, `removals_declined_set`), `run.lock`, `current`, `activations.json`, `generations/<id>/` (manifest + blobs), `last-plan.json`, `history/`, `snapshots/`, `backups/files/`, `backups/files-index.jsonl`.

Generation ids are `<UTC timestamp with nanoseconds>-<content hash>`, e.g. `20261128T183353.123456789Z-1a2b3c4d5e6f`. Two generations with the same hash hold the same config. Ids from older versions (`20261128T183353Z-<hash>`) still work.

Each history record has a `kind` (`apply`, `upgrade` or `rollback`) and, for runs that activated one, a `generation_id`. Records written before `kind` existed count as `apply`. `pourover history` prints them as `[ok] <time>  <kind>  <n> actions  gen <id>` (`1 action` for one).

iCloud state mirroring:

```bash
pourover config icloud enable          # optional: --path /custom/dir
# or: backup = { icloud = { enabled = true } }
```

Successful `apply` and `backup` write a local snapshot and mirror it when iCloud Drive is available.

### GitHub config backup

Keep `~/.pourover` itself in a git repo:

```bash
pourover config git setup git@github.com:USER/pourover-config.git

# new machine
pourover config git restore git@github.com:USER/pourover-config.git
pourover apply

pourover config push
pourover config pull
```

With `backup.git.enabled` and `auto_push = true`, successful `apply` / `import` commit and push when the config tree is dirty (warnings only; they never fail apply).

## Exit codes

| Code | Meaning |
|------|---------|
| `0` | Success or no-op |
| `1` | Runtime failure (config, plan, apply, doctor, backup/restore, `config validate` errors) |
| `2` | Invalid invocation (unknown command, bad flags, `--json` on a command without it), or `plan --exit-code` with changes pending |
| `130` | Interrupted (Ctrl-C) |

## Docs

- [Config schema](docs/config-schema.md)
- [Plan output format](docs/plan-output.md)
- [macOS defaults catalog](docs/macos-defaults.md)
- [nix-darwin options map](docs/nix-darwin-options.md)

## Contributing

From source (needs Go):

```bash
git clone https://github.com/chasebank87/PourOver.git
cd PourOver
make build    # or: go build -o pourover ./cmd/pourover
make install  # ~/.local/bin by default (PREFIX=/usr/local make install)
make test
```

CI runs `make vet`, `make test`, and `make build` on push/PR. Tagged `v*` releases publish darwin archives via GoReleaser (`self-update` and the install script use those).

Publish a release:

1. **Tag push** — `git tag v0.3.3 && git push origin v0.3.3`
2. **Actions UI** — Actions → **release** → Run workflow → enter `0.3.3` or `v0.3.3` (tags current `main` and runs GoReleaser; token tag pushes do not start a second run)
