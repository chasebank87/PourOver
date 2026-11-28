# PourOver config schema

Config lives in `~/.pourover/` by default (`pourover.lua` + optional Lua modules). Go loads the Lua table and normalizes it into a `Manifest` (see `internal/config/types.go`).

## Top-level keys

| Key | Required | Type | Description |
|-----|----------|------|-------------|
| `packages` | no | table | Homebrew taps, formulae, casks, and Mac App Store apps |
| `files` | no | table | Dotfiles and other paths to reconcile |
| `policy` | no | table | Safety and behavior options |
| `backup` | no | table | Snapshot / iCloud settings |
| `macos` | no | table | macOS `defaults` preferences and optional `security.pam.sudo_local` |

Empty or omitted sections are treated as empty lists / defaults.

Unknown top-level or nested keys do not fail loading. They are reported as warnings with a "did you mean" hint: `plan`, `apply` and `upgrade` print them to stderr, `pourover config validate` lists them, and `config validate --strict` fails on them. Unknown `macos.defaults` sections and curated keys are errors, not warnings (see [`macos.defaults`](#macosdefaults)). Semantic validation runs after load via `Validate`.

Check a config without running Homebrew discovery or writing state:

```bash
pourover config validate            # exit 1 on errors; unknown keys are warnings
pourover config validate --strict   # unknown keys fail too
pourover config validate --json     # {config, valid, strict, errors[], warnings[]}
```

Each `--json` warning is `{path, message, suggestion?}`, e.g. `{"path": "policy.uninstal_mode", "message": "unknown key", "suggestion": "uninstall_mode"}`.

## `packages`

| Key | Type | Description |
|-----|------|-------------|
| `taps` | array of strings or tables | Homebrew taps to ensure are present (`owner/repo`); see below |
| `formulae` | array of strings | Homebrew formulae to install |
| `casks` | array of strings | Homebrew casks to install |
| `mas` | table of name → integer | Mac App Store apps (`packages.mas`); omit to leave App Store unmanaged |
| `auto_update` | boolean or table | Homebrew background autoupdate (`brew autoupdate`); omit to leave unmanaged |

### `packages.taps`

Each entry is either:

- a **string** tap name (`"owner/repo"`) — treated as `{ name = "…", trusted = true }`
- a **table** `{ name = "owner/repo", trusted = true|false }` — `trusted` defaults to **`true`** when omitted

`trusted = false` still ensures the tap is present (`brew tap`) but skips `brew trust --tap` and does not emit `tap_trust` drift for that tap.

Names must be **lowercase Homebrew tokens** (`"raycast"`, not `"Raycast"`; `"homebrew/cask-fonts"`, not `"Homebrew/Cask-Fonts"`). Capital letters fail `Validate` / `pourover doctor` / `plan` / `apply` so a mistyped token cannot install under one casing and then look undeclared later.

Apply order: **tap adds (with `brew trust --tap` only when `trusted` and the tap needs explicit trust, then `brew update`) → trust already-tapped untrusted taps (same gate) → formula/cask installs → removes** (untap follows `policy.uninstall_mode`; `homebrew/core` and `homebrew/cask` are never untapped). Official `homebrew/*` taps are always trusted by Homebrew and are not passed to `brew trust`. After any new tap, PourOver runs `brew update` once so packages from that tap are installable. Cask installs run in **chunks of 8** with an idle-output timeout (heartbeat lines do not reset idle) so a large restore does not kill the entire batch.

```lua
packages = {
  taps = {
    "homebrew/cask-fonts",
    { name = "oven-sh/bun", trusted = true },
    { name = "heroku/brew", trusted = false },
    -- Custom clone URL when the repo is not github.com/<user>/homebrew-<tap>:
    { name = "jundot/omlx", url = "https://github.com/jundot/omlx", trusted = true },
  },
  formulae = { "git" },
  casks = { "raycast" },
  mas = {
    Xcode = 497799835,
  },
}
```

Tap table fields:

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| `name` | string | required | Tap token (`user/repo`) |
| `trusted` | bool | `true` | When true, apply runs `brew trust --tap` (Homebrew 6+) |
| `url` | string | omit | Optional clone URL for `brew tap <name> <url>` |

`pourover import --packages` merges `brew tap` / `brew list` into `packages.lua` (add-only by default; `--force` replaces). Import emits plain tap **strings** (implicit `trusted = true`). Core taps (`homebrew/core`, `homebrew/cask`) are omitted from import output. When `mas` is available, import also writes `packages.mas` from `mas list`. Custom `url` values are not yet rewritten by import — keep them in the table form by hand.

### `packages.mas`

Name → numeric App Store ID map (nix-darwin `homebrew.masApps` style).

- **Omit** `mas` — App Store apps are unmanaged (no install/remove/upgrade actions).
- **`mas = {}`** — manage MAS and desire **zero** apps (undeclared installed apps follow `policy.uninstall_mode`).
- Declaring `mas` (even empty) implies the Homebrew formula `mas`.
- Install/upgrade needs you signed into the App Store in the GUI. Apply runs `mas install`, then `mas get` on failure (first-time apps).
- Planning uses `mas list` with `MAS_NO_AUTO_INDEX=1`. After wipe/restore, if Spotlight has not indexed an app yet but `/Applications/{Name}.app` (or `~/Applications`) exists for a **declared** ID, PourOver treats it as installed and skips `mas_install` (does not invent undeclared apps for remove).

IDs must be positive integers. Duplicate names or IDs fail validation. Declaring `mas` does not treat those apps as casks.

### `packages.auto_update`

Manages Homebrew's background updater (`brew autoupdate`, a launchd agent). **Omit the key to leave an existing agent unmanaged.** Declaring it implies the `domt4/autoupdate` tap (skipped if `homebrew/autoupdate` is already tapped).

The value may be a **boolean** or a **table**. A present table defaults `enable = true`.

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| `enable` | bool | `true` when the table is present | `false` runs `brew autoupdate delete` |
| `interval` | string or integer | `24h` | Seconds, a duration (`30m`, `12h`, `1d`, `1w`), or a daily clock time (`00:00`) |
| `upgrade` | bool | `false` | Also run `brew upgrade` (`--upgrade`) |
| `greedy` | bool | `false` | Include auto-updating casks (`--greedy`; requires `upgrade = true`) |
| `cleanup` | bool | `false` | Run `brew cleanup` after a successful run |
| `immediate` | bool | `false` | Run now and on login (`--immediate`) |

```lua
-- pourover.lua (hybrid layout)
local packages = require("packages")
packages.auto_update = true -- start with Homebrew defaults (update every 24h)

-- or a table:
packages.auto_update = {
  enable = true,
  interval = "12h", -- or 86400, or "00:00" for daily at midnight
  upgrade = true,
  cleanup = true,
}

return {
  packages = packages,
  -- ...
}
```

`auto_update = false` (or `{ enable = false }`) keeps the key managed and stops/deletes the agent on apply. Changing interval or flags plans `brew autoupdate delete` then `start` (Homebrew will not replace a running agent's options in place).

You can also put `auto_update` in `packages.lua`. Package import preserves it.

## `files`

| Key | Type | Status | Description |
|-----|------|--------|-------------|
| `links` | array of tables | **supported** | Declared files: `source` → `target` (activated as regular file copies) |
| `managed` | array of tables | **supported** | Copy source → target (`source`, `target`) |
| `templates` | array of tables | **supported** | Render text/template source → target (`source`, `target`) |
| `unlink` | array of strings | **supported** | Target paths to remove when safe (`~` ok) |

Every `target` (and every `unlink` path) must be absolute or start with `~` (`~` or `~/…`). PourOver does no shell expansion, so `$HOME/.x` and relative paths such as `rel/a` fail validation with `target "…" must be absolute or start with ~`.

Two declarations under `links`, `managed` and `templates` may not have the same target, and one target may not sit inside another (for example a directory link to `~/.config/nvim` and a managed file at `~/.config/nvim/init.lua`). Validation reports this as an error naming both entries, because the result would depend on apply order. `~/…` and the matching absolute home path are compared as the same path. Targets are compared ignoring case, because macOS volumes are case-insensitive by default (`~/Foo` and `~/foo` are one file). When a target's parent directory is a symlink, the target is also compared by where that symlink points, so `~/link/x` and `~/real/x` overlap when `~/link` points to `~/real`. A target that is itself a symlink to a directory is also compared by where it points, because a directory declared there writes into that directory. Names that differ only in Unicode normalization (`café` written precomposed or decomposed) are compared as one name, as APFS does.

Import, generation, and activation **skip** Finder junk, bytecode, and volatile caches: `.DS_Store`, AppleDouble `._*`, `__pycache__`, `.pyc` / `.pyo`, `.git` / `.svn`, `Thumbs.db`, `desktop.ini`, `statsig-cache.json`, `*.log`, and directories named `Cache`, `CachedData`, `Code Cache`, `GPUCache`, `logs`, `Crashpad`. Those names are never copied into a generation or planned as file actions; if they appear in `owned_files` they are dropped without prune.

### `files.links`

Each entry:

| Key | Required | Type | Description |
|-----|----------|------|-------------|
| `source` | yes | string | Path relative to the directory containing `pourover.lua`, or absolute |
| `target` | yes | string | Path on disk (`~` expanded) |

**Behavior:**

- Plan/apply materializes **regular files** at `target` from generation blobs (content copied from `source` at build time). Directory sources expand to a tree of files under `target`.
- Each file keeps its source's permission bits (a `0600` source becomes a `0600` target). When only the permissions differ, plan emits a mode-only `link_update` (text: `update file … (mode -> 0600)`) and apply runs a chmod without rewriting the file.
- Editing files under `~/.pourover` is **not** live — run `pourover build` or `pourover apply` to refresh.
- A **symlink at the target itself** is replaced with a regular file on apply.
- **Symlinked directories above the target** are handled by where they point. A legacy PourOver directory link (one that resolves into the config dir or the state/generation dirs, e.g. `~/.config/nvim -> ~/.pourover/config/nvim`) is planned as an update and replaced with a real directory on apply. Any other symlinked directory (your own layout, e.g. `~/.config -> ~/dotfiles/config`) is followed: PourOver compares and writes the file behind it and leaves the symlink in place.
- If `target` is an unexpected type (e.g. directory) → plan error unless `policy.file_replace = "backup"` (or `"force"`), which moves the target into a backup slot under `state/backups/files/` before writing.
- If a regular file at the target is not what PourOver last wrote (edited since, or never written by PourOver), apply backs it up first regardless of `file_replace` (see [Local edits](#local-edits-and-lockjson)).
- Undeclared **owned** paths may be pruned when `policy.files_mode` is `safe` or `strict` (see below). Use `files.unlink` for explicit removals.
- Typical layout: sources under `~/.pourover/config/...`, targets under `~/.config/...`.

`pourover import --files` discovers home dotfiles and top-level `~/.config/<name>` entries. On a TTY you **choose** which paths to manage (home dots pre-selected; `~/.config/*` is **opt-in** — apps like Cursor store worktrees and caches there, and a directory link owns the whole tree on apply). Scripts use `--target ~/.config/nvim` (repeatable) or `--files-all`. Use `pourover files unmanage ~/.config/cursor` to drop a link and clear ownership without deleting the live folder. After apply, live paths are regular files activated from the generation, not symlinks.

Import changes the config dir only when every step succeeds: it stages all file copies and checks the patched `pourover.lua` first, and if a later write fails it undoes the earlier ones.

### `files.managed`

Each entry:

| Key | Required | Type | Description |
|-----|----------|------|-------------|
| `source` | yes | string | Path relative to the config directory, or absolute |
| `target` | yes | string | Destination path on disk (`~` expanded) |

Copies `source` to `target` for apps that reject symlinks. The target keeps the source's permission bits. Empty `source`/`target` (after trim) fail validation. Plan emits `managed_copy` when the target is missing or content differs; apply writes atomically. Regular files are overwritten in place. Unexpected target types (e.g. directories) fail unless `policy.file_replace = "backup"`, which moves the target aside then writes.

### `files.templates`

Each entry:

| Key | Required | Type | Description |
|-----|----------|------|-------------|
| `source` | yes | string | Path to a Go `text/template` file (relative to the config directory, or absolute) |
| `target` | yes | string | Destination path on disk (`~` expanded) |

Renders `source` with a fixed sandboxed context (no arbitrary code execution) **at generation build time**, then writes the result to `target` like managed copies. Empty `source`/`target` (after trim) fail validation. Plan emits `template_write` when the target is missing or content differs; JSON `value` is the generation **content hash**. `pourover plan --diff` shows a diff of the rendered content. Apply writes the blob atomically.

Templates have no `mode` field. The rendered target gets the template source's permission bits, so keep a template that renders secrets at `0600` (`chmod 600 config/netrc.tmpl`). A permissions-only difference plans a mode-only `template_write` (text: `(mode -> 0600)`).

Template context fields include:

| Field | Example | Description |
|-------|---------|-------------|
| `{{.Hostname}}` | `mymac` | Machine hostname |
| `{{.User}}` | `chase` | Current username |
| `{{.Home}}` | `/Users/chase` | Home directory |

`.Env` exists on the context struct for a future allowlist but is empty — do not rely on `{{index .Env "…"}}` for secrets or arbitrary environment variables. Rendering uses Go `text/template` with `missingkey=error` and no custom FuncMap (no shell-out helpers).

Example source (`config/gitconfig.tmpl`):

```text
[user]
	name = {{.User}}
	email = {{.User}}@{{.Hostname}}.local
```

```lua
files = {
  templates = {
    { source = "config/gitconfig.tmpl", target = "~/.gitconfig" },
  },
}
```

### `files.unlink`

Array of target path strings to remove when safe (`~` expanded). Each entry must be non-empty after trim. Plan emits `file_unlink` for existing symlinks or regular files (directories are refused). Apply removes them with the same safeguards.

Example:

```lua
files = {
  links = {
    { source = "config/nvim", target = "~/.config/nvim" },
  },
  managed = {
    { source = "config/foo.conf", target = "~/.config/foo.conf" },
  },
  templates = {
    { source = "config/gitconfig.tmpl", target = "~/.gitconfig" },
  },
  unlink = { "~/.old-dotfile" },
}
```

## `policy`

| Key | Required | Type | Default | Values |
|-----|----------|------|---------|--------|
| `uninstall_mode` | no | string | `"safe"` | `safe`, `strict`, `non_destructive` |
| `file_replace` | no | string | `"error"` | `error`, `backup` (`force` is an alias for `backup`) |
| `files_mode` | no | string | `"safe"` | `safe`, `strict`, `non_destructive` |

- **safe** — prompt before uninstalling undeclared Homebrew packages/taps (only formulae installed on request; dependency-only packages are ignored; formulae that are runtime deps of *declared* formulae are never removed, even if also installed on request; `homebrew/core` / `homebrew/cask` never untapped) and undeclared App Store apps when `packages.mas` is managed. A package listed under `formulae` or `casks` counts as declared for either type.
- **strict** — uninstall undeclared packages/taps (and managed MAS apps) without prompting
- **non_destructive** — never uninstall undeclared packages/taps (including MAS when managed)

### `policy.files_mode`

Controls pruning of **PourOver-owned** file targets that are no longer declared under `files.links`, `files.managed`, or `files.templates`. Ownership comes from `lock.json` `owned_files` (empty for old locks → no prune). Paths listed in `files.unlink` get `file_unlink` instead and are not also pruned.

- **safe** (default) — plan emits `file_prune`; apply prompts once before removing
- **strict** — plan emits `file_prune`; apply removes without prompting
- **non_destructive** — never emit prune actions

A pruned regular file is moved into `state/backups/files/<stamp>/...` rather than deleted, so local edits can be recovered. Symlinks are removed.

An owned path that is still declared under another spelling is not pruned. That covers a case-only change (`~/Foo` renamed to `~/foo` in config, one file on a case-insensitive volume) and a path that reaches a declared target through a symlinked parent directory. After a case-only rename, PourOver reuses the hash it recorded under the old spelling, so the file is not treated as edited and is not backed up. The next write records the file under the new spelling and drops the old one from `lock.json`.

```lua
policy = {
  uninstall_mode = "safe",
  files_mode = "safe", -- or "strict", or "non_destructive"
}
```

### `policy.file_replace`

Controls what happens when a declared file target is an unexpected type (e.g. a directory blocking a regular-file write).

- **error** (default) — plan fails with a blocked-target error
- **backup** — move the existing target aside under the state directory, then write the file
- **force** — accepted synonym for `backup`

Backup destination:

```text
<stateDir>/backups/files/<UTC-timestamp>/<absolute-path-without-leading-slash>
```

Example: `~/Library/Application Support/PourOver/state/backups/files/20260815T053000.123456789Z/Users/chase/.zshrc`

The timestamp has nanosecond precision. An existing backup is never overwritten: if a slot is taken, PourOver uses `<timestamp>-1`, `<timestamp>-2`, and so on. Local-edit, existing-file and prune backups (below) use the same layout, and `backups/files-index.jsonl` records which path in each slot is the backup. A backup keeps the exact mode (including setuid, setgid and sticky bits), modification time and extended attributes of every file it holds, and symlinks stay symlinks; a restore puts them back the same way. List, restore and prune them with `pourover backups list`, `pourover backups restore` and `pourover backups prune`. After each successful apply, backups older than 90 days are removed, keeping the newest backup of each path.

```lua
policy = {
  uninstall_mode = "safe",
  files_mode = "safe",
  file_replace = "backup", -- or "error" (default), or "force"
}
```

### Local edits and `lock.json`

After each apply, `lock.json` in the state directory records the following (a partial apply updates `owned_files` and `applied_hashes` for the files it did write):

| Field | Description |
|-------|-------------|
| `applied_at` | Time of the last fully successful apply; failed or partial applies leave it unchanged |
| `owned_files` | Absolute targets PourOver manages (drives `file_prune`) |
| `applied_hashes` | Map of owned target → SHA-256 of the content PourOver last wrote there. A successful apply also records owned targets that were already in sync |
| `generation_id` | The generation that apply activated (each activation is also recorded in `activations.json`, which rollback reads) |
| `removals_confirmed` | `true` once the user opted in to removing undeclared packages (`--prune`, or yes at the interactive prompt) |
| `removals_declined_set` | Key of the held-back set the user last answered no to; the prompt is not shown again until the set changes. Cleared by an opt-in |

On the next plan, a write action that would replace an existing regular file whose content differs from the new generation blob is flagged when the file is not what PourOver last wrote:

- The file differs from its `applied_hashes` entry: it was edited outside PourOver. JSON `local_edits` and `backup`; text `(local edits will be backed up)`.
- The target has no `applied_hashes` entry (a file PourOver never wrote, e.g. on the first apply, or a lock from an older version): JSON `untracked` and `backup`; text `(existing file will be backed up)`.

Apply copies a flagged file into a backup slot before replacing it. This happens under every `policy.file_replace` value, including `error`. Apply also repeats the check right before each write, so a file changed after `plan` is backed up even when the plan did not flag it. Symlinks at the target are not flagged.

`lock.json` also drives the removal guard. Undeclared packages, taps and managed App Store apps are held back from removal until an apply has fully succeeded (`applied_at` is set) and `removals_confirmed` is `true`, unless `--prune` is passed (see [plan output](plan-output.md#held-back-removes)).

## `backup`

| Key | Type | Description |
|-----|------|-------------|
| `icloud` | table | iCloud Drive mirror settings for **state** snapshots |
| `git` | table | Git remote sync for **config** (`~/.pourover` as the repo) |

### `backup.icloud`

| Key | Required | Type | Default | Description |
|-----|----------|------|---------|-------------|
| `enabled` | no | boolean | `false` | Mirror snapshots to iCloud after successful apply |
| `path` | no | string | `~/Library/Mobile Documents/com~apple~CloudDocs/PourOver/` | Override iCloud destination directory |

Enable via CLI: `pourover config icloud enable` (optional `--path`).

### `backup.git`

| Key | Required | Type | Default | Description |
|-----|----------|------|---------|-------------|
| `enabled` | no | boolean | `false` | Treat config dir as a git repo and sync to `remote` |
| `remote` | no | string | (empty) | Git remote URL (e.g. `git@github.com:USER/pourover-config.git`) |
| `auto_push` | no | boolean | `true` when `git` table is present | After successful apply/import, commit+push when dirty (soft-fail) |
| `branch` | no | string | `"main"` | Branch to push/pull |

Setup: `pourover config git setup <url>`. Emergency restore: `pourover config git restore <url>`.

## `macos`

Declarative preferences via `defaults write` (nix-darwin `system.defaults`) plus optional security PAM. **Unset keys / omitted PAM tables are unmanaged.**

Searchable key list and Lua syntax: [`docs/macos-defaults.md`](macos-defaults.md).
Full nix-darwin option tree: [`docs/nix-darwin-options.md`](nix-darwin-options.md).

Generate from the live Mac: `pourover import macos` snapshots curated catalog keys into `macos.lua` (add-only merge by default; `--force` replaces curated sections; `--dry-run` previews). String values are written as Lua-safe UTF-8 (not Go `\uXXXX`); loaders also unescape leftover `\uXXXX` from older imports. Expanding coverage means editing `internal/config/macos_catalog.yaml`, not scraping arbitrary domains. PAM is not imported yet.

### `macos.defaults`

Named tables match nix-darwin sections (`dock`, `finder`, `NSGlobalDomain`, `screencapture`, `trackpad`, …). `custom` is `CustomUserPreferences` (any domain).

Scalar types: **boolean**, **integer**, **float**, **string**. Hyphenated keys: `["show-recents"] = false`.

Unknown section or key → config error (see the catalog). Arbitrary domains go under `custom`.

Example:

```lua
macos = {
  defaults = {
    dock = { autohide = true, ["show-recents"] = false },
    finder = { ShowPathbar = true },
    screencapture = { type = "png" },
    custom = {
      ["com.apple.Safari"] = { ShowFullURLInSmartSearchField = true },
    },
  },
}
```

`loginwindow` / `smb` / `SoftwareUpdate` write machine plists under `/Library/Preferences` via `sudo defaults` on apply. Wallpaper and Finder sidebar Favorites are not applied. Dock `persistent-apps` / `persistent-others` accept path arrays (nix-darwin-style tiles).

### `macos.security.pam.sudo_local`

Manages `/etc/pam.d/sudo_local` for Touch ID / Apple Watch / tmux reattach (nix-darwin `security.pam.sudo_local`). **Omitted `sudo_local` table = unmanaged** (no PAM plan actions).

| Key | Required | Type | Default | Description |
|-----|----------|------|---------|-------------|
| `enable` | no | boolean | `true` when the table is present | When `false`, write a managed stub (marker + disabled comment, no auth lines) instead of deleting — keeps `auth include sudo_local` safe |
| `reattach` | no | boolean | `false` | Emit `pam_reattach` line; auto-adds formula `pam-reattach` |
| `touch_id_auth` | no | boolean | `false` | Emit `auth sufficient pam_tid.so` |
| `watch_id_auth` | no | boolean | `false` | Emit `pam_watchid` line; resolves `pam_watchid.so` from common paths (not a Homebrew core formula — install manually, e.g. mostlygeek/pam-watchid) |

**Behavior:**

- Plan order includes brew first so implied PAM formulae (`pam-reattach` only) install before PAM file writes.
- Desired file starts with `# pourover: managed`, then lines in nix-darwin order: optional reattach → sufficient Touch ID → sufficient Watch ID.
- Ensures `auth include sudo_local` in `/etc/pam.d/sudo` when enabling.
- Writes under `/etc` need **admin** (`sudo` on apply). Pre-existing non-managed `sudo_local` is backed up then replaced when enabling.
- `enable = false` writes/replaces a PourOver-managed stub (or creates one if missing/empty); unmanaged non-empty files are left alone. Omitted table leaves any existing file alone.
- `watch_id_auth` omits the watchid PAM line (and plans the rest) if `pam_watchid.so` is not found; `pourover doctor` warns. Install pam-watchid manually under the Homebrew prefix `lib/pam` or `/opt/homebrew|/usr/local/lib/pam`.

```lua
macos = {
  security = {
    pam = {
      sudo_local = {
        enable = true, -- default when table present; set false to write disabled stub
        reattach = true,
        touch_id_auth = true,
        watch_id_auth = true,
      },
    },
  },
  defaults = {
    dock = { autohide = true },
  },
}
```

## Minimal example

See `test/fixtures/config/valid/pourover.lua`.

## Module layout (hybrid config)

Root `pourover.lua` may import modules from the same directory:

```lua
local packages = require("packages")

return {
  packages = packages,
  policy = { uninstall_mode = "safe", files_mode = "safe", file_replace = "error" },
}
```

`require("name")` resolves to `name.lua` next to the root config file.

## Host facts (`pourover.host`)

Configs run with a read-only global `pourover` (also available as `require("pourover")`). It is not a config key. Its `host` table describes the machine evaluating the config, so one config can cover several Macs:

| Field | Type | Example | Description |
|-------|------|---------|-------------|
| `hostname` | string | `"work-mbp.local"` | Full hostname |
| `short_hostname` | string | `"work-mbp"` | Hostname up to the first `.` |
| `arch` | string | `"arm64"` | CPU architecture: `"arm64"` or `"amd64"` |
| `macos_version` | string | `"15.1"` | macOS product version (empty if unknown) |
| `user` | string | `"alex"` | Login name of the user running PourOver |

```lua
local casks = { "raycast" }
if pourover.host.short_hostname == "work-mbp" then
  table.insert(casks, "slack")
end

return {
  packages = { casks = casks },
}
```

Assigning to `pourover` or `pourover.host` is an error. Read fields by name; `pairs(pourover.host)` returns nothing. Modules loaded with `require` see the same table.

The plan reflects the machine that runs it: running `plan` on another Mac evaluates the branches for that Mac. Templates have their own context (`{{.Hostname}}`, `{{.User}}`, `{{.Home}}`) and do not read `pourover.host`.
