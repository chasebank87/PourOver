# Plan output format

`pourover plan` prints the reconciliation plan. Use `--json` for machine-readable output.

`plan` is read-only: it builds the activation generation in a temporary directory and discards it, so previews (`plan`, `apply --dry-run`, `upgrade --dry-run`, the TUI drift check) never add generations. Only `apply`, `upgrade` and `build` store one.

## Exit codes (`--exit-code`)

`pourover plan --exit-code` reports whether anything is pending:

| Code | Meaning |
|------|---------|
| `0` | No changes |
| `2` | Changes pending |
| `1` | Error |

Without `--exit-code`, `plan` exits 0 whenever it succeeds. Held-back removes (`deferred_removes`) do not count as pending changes.

On a TTY, text `plan` prints a PourOver header (`☕ PourOver  plan`) then the action list. Dry runs of other commands name the command instead: `☕ PourOver  apply (dry run)`, `upgrade (dry run)` or `rollback (dry run)`. `--json` and pipes stay plain (`plan.RenderText` / `plan.RenderJSON` with no header).

## JSON (`--json`)

Top-level object:

| Field | Type | Description |
|-------|------|-------------|
| `actions` | array | The plan actions (below); `[]` when there are none |
| `summary` | object | `{add, change, remove, total}` counts (see [Summary](#summary)) |
| `has_changes` | boolean | `true` when `actions` is non-empty |
| `deferred_removes` | array | Optional. Package, tap and App Store removes held back by the removal guard (same shape as actions); omitted when empty. Not counted in `summary` or `has_changes` |

Each action:

| Field | Type | Description |
|-------|------|-------------|
| `type` | string | See types below |
| `name` | string | Homebrew token, MAS display name, file target path, PAM path, or `domain key` for defaults |
| `source` | string | Link, managed, or template source path (as declared in config) |
| `domain` | string | Apple defaults domain (`defaults_write` only) |
| `key` | string | Preference key (`defaults_write` only) |
| `value` | string | See per-type notes below |
| `kind` | string | `defaults_write`: `bool`, `int`, `float`, `string`, or `array`. File writes (`link_*`, `managed_copy`, `template_write`): the target's octal permission mode, e.g. `0644` or `0600`. Plans saved by older versions may hold `backup` here instead |
| `trusted` | boolean | `tap_add` only: whether to `brew trust --tap` after tapping |
| `url` | string | `tap_add` only: custom clone URL (`brew tap <name> <url>`); omitted when the tap uses the default GitHub remote |
| `backup` | boolean | File writes only: the existing target is backed up under `state/backups/files/` before the write |
| `local_edits` | boolean | File writes only: the live file differs from what PourOver last wrote there (`lock.json` `applied_hashes`); implies `backup` |
| `untracked` | boolean | File writes only: a regular file already exists at the target, differs from the new content, and PourOver has no record of writing it (first apply, lock from an older version); implies `backup` |
| `mode_only` | boolean | File writes only: the content already matches; apply only changes permissions to `kind` |
| `applied_hash` | string | File writes only: SHA-256 PourOver last wrote to the target (`lock.json` `applied_hashes`) when the plan was made. Apply re-checks the live file against it right before replacing it |
| `diff` | string | File writes only, with `--diff`: unified diff of the live file against the new content (see [Diffs](#diffs---diff)) |

Fields other than `type` and `name` are omitted when false or empty.

### `type` values

| `type` | Meaning |
|--------|---------|
| `tap_add` | Ensure tap is present (`url` set for a custom remote) |
| `tap_trust` | `brew trust --tap` for an already-tapped untrusted tap |
| `tap_remove` | Untap (follows `policy.uninstall_mode`) |
| `formula_install` / `formula_remove` / `formula_upgrade` | Homebrew formula |
| `cask_install` / `cask_remove` / `cask_upgrade` | Homebrew cask |
| `cask_rename` | Advisory: old token in `name`, new token in `value` |
| `mas_install` / `mas_remove` / `mas_upgrade` | Mac App Store app (`name` = display name, `value` = numeric ID) |
| `link_create` / `link_update` / `link_replace` | Declared `files.links` (text says create/update/replace **file**) |
| `managed_copy` | `files.managed` copy |
| `template_write` | `files.templates` write; `value` is a **content hash** (`--diff` shows the rendered content diff) |
| `file_unlink` | Explicit `files.unlink` |
| `file_prune` | Owned path no longer declared |
| `defaults_write` | macOS `defaults`; `value` is the desired value as text |
| `pam_sudo_local_write` | Write `/etc/pam.d/sudo_local` (`value` = desired body or disabled stub) |
| `pam_sudo_local_remove` | Legacy: apply writes a disabled stub (does not delete) |
| `pam_sudo_include` | Ensure `auth include sudo_local` in `/etc/pam.d/sudo` |
| `brew_autoupdate_start` | `brew autoupdate start`; `name` is the interval, `value` is extra flags |
| `brew_autoupdate_delete` | `brew autoupdate delete` (stop and remove the launch agent) |

Example:

```json
{
  "actions": [
    {
      "type": "formula_install",
      "name": "git"
    }
  ],
  "summary": {
    "add": 1,
    "change": 0,
    "remove": 0,
    "total": 1
  },
  "has_changes": true
}
```

Field names are stable for tooling. New top-level fields are only ever added.

### Summary

`summary` classifies every action, so `add + change + remove == total`:

- **add**: `tap_add`, `formula_install`, `cask_install`, `mas_install`, `link_create`
- **remove**: `tap_remove`, `formula_remove`, `cask_remove`, `mas_remove`, `file_unlink`, `file_prune`, `brew_autoupdate_delete`, `pam_sudo_local_remove`
- **change**: everything else (upgrades, `tap_trust`, file updates, managed copies, templates, defaults, PAM writes, `brew_autoupdate_start`, `cask_rename`)

### Held-back removes

When `policy.uninstall_mode` is `safe` or `strict`, installed formulae, casks, taps and (when `packages.mas` is managed) App Store apps that config does not declare are held back until the user opts in once. They are left out of `actions` and listed under `deferred_removes`. Text output lists them after the actions:

```
install formula fzf
Held back (1; not removed; run with --prune to remove):
  remove formula wget
Plan: 1 to add, 0 to change, 0 to remove.
```

When nothing else is pending:

```
No changes. (1 removal held back: run with --prune to remove)
Held back (not removed; run with --prune to remove):
  remove formula wget
```

The opt-in is `--prune` on `apply`, `upgrade` or `rollback`, or a yes to the prompt those commands show on an interactive terminal. They never ask on the first apply on a machine (no apply has fully succeeded yet, so `lock.json` has no `applied_at`), with `--yes`, or without a terminal. A yes or `--prune` is saved as `removals_confirmed` in `lock.json`; after that, removes appear in `actions` and follow `policy.uninstall_mode`. A no is saved as `removals_declined_set` in `lock.json`, a key for that exact held-back set: later runs do not ask again until the set changes (a package is added to or drops off the list). `--prune` still opts in after a no. In the TUI apply review, `p` includes the held-back removes in the plan; applying them saves the opt-in like `--prune`. When apply does not ask, it prints the held-back list to stderr with how to remove them.

`plan --prune` includes the held-back removes, showing what `apply --prune` would do. File prunes (`file_prune`) are not affected: they come from `lock.json` `owned_files`.

### Diffs (`--diff`)

`plan --diff`, `apply --dry-run --diff` and `rollback --dry-run --diff` print a unified diff for every file write action (`link_*`, `managed_copy`, `template_write`) after the action list, live file first, new content second. The `---` line is the file on disk now, labeled `(live)`; the `+++` line is what apply would write, labeled `(pourover)`. Paths under `$HOME` are shown as `~/…`. A missing target diffs against `/dev/null`. Templates diff the rendered output. For a rollback, the new content is the file stored in that generation; the current config source is never used in its place. Colors are used on a terminal unless `NO_COLOR` is set.

```
--- ~/.zshrc (live)
+++ ~/.zshrc (pourover)
@@ -1 +1,2 @@
 export A=1
+export B=2
```

Some actions get a note in place of hunks:

| Note | Meaning |
|------|---------|
| `(binary or large file; diff skipped)` | Either side contains a NUL byte or invalid UTF-8, or is over 256 KiB. This includes a rollback's stored file content when it is over the limit |
| `(mode only -> 0600; content unchanged)` | Mode-only action |
| `(target is a directory; diff skipped)` | The target is a directory (`link_replace`) |
| `(not a regular file; diff skipped)` | The target is a FIFO, socket or device; it is never read |
| `(content unchanged)` | The bytes already match |
| `(new content unavailable; diff skipped)` | The new content could not be read (or its source is not a regular file) |
| `(frozen content unavailable; diff skipped)` | Rollback only: the file content stored in the generation is missing or cannot be read |

With `--json`, each file write action carries the same text in `diff` (same `~/…` labels); `name` keeps the absolute path. The `--diff` flag never changes the plan's actions.

The 256 KiB limit applies to diffs only. Apply has no size limit: it writes stored file content of any size.

## Text (default)

One action per line:

```
tap oven-sh/bun
trust tap heroku/brew
untap unused/tap
upgrade formula git
install formula fzf
remove cask slack
cask renamed: windsurf → devin-desktop (update packages.lua)
install mas Xcode (497799835)
remove mas WhatsApp Messenger (310633997)
upgrade mas Keynote (409183694)
defaults write com.apple.dock autohide = true
pam write /etc/pam.d/sudo_local
pam disable stub /etc/pam.d/sudo_local
pam include sudo_local in /etc/pam.d/sudo
brew autoupdate start 12h --upgrade --cleanup
brew autoupdate delete
create file ~/.config/nvim/init.lua <- config/nvim/init.lua
update file ~/.zshrc <- config/home/zshrc
update file ~/.gitconfig <- config/gitconfig (local edits will be backed up)
update file ~/.vimrc <- config/vimrc (existing file will be backed up)
update file ~/.ssh/config <- config/ssh/config (mode -> 0600)
replace file ~/.zshrc <- config/zshrc (backup)
managed copy ~/.config/foo <- config/foo
template write ~/.config/foo <- config/foo.tmpl
unlink ~/.old-dotfile
prune file ~/.config/old
```

File paths under `$HOME` are shown as `~/…` in text output (targets and absolute sources). JSON keeps absolute paths.

`cask_rename` is advisory only (apply does not mutate); replace the old token in config with the new name.

`link_replace` appears when `policy.file_replace` is `backup` (or `force`) and the target is an unexpected type (e.g. a directory); apply moves the target under `state/backups/files/` then writes a **regular file** from the generation blob. Text output is `replace file … (backup)`. Content drift and legacy PourOver symlinks are planned as `link_update` (`update file` in text) and written as regular files on apply. Missing targets are `link_create` (`create file`).

File write lines (`create file`, `update file`, `replace file`, `managed copy`, `template write`) can end with a note:

| Note | Meaning | JSON |
|------|---------|------|
| `(local edits will be backed up)` | The live file was edited since PourOver last wrote it. Apply copies it to `state/backups/files/` first, under any `file_replace` policy | `local_edits: true`, `backup: true` |
| `(existing file will be backed up)` | A regular file is at the target and PourOver has no record of writing it (first apply, older lock). Apply copies it to `state/backups/files/` first | `untracked: true`, `backup: true` |
| `(mode -> 0600)` | Content matches; apply only changes permissions | `mode_only: true`, `kind: "0600"` |
| `(backup)` | The target is an unexpected type and `file_replace = "backup"`; apply moves it aside first | `backup: true` |

Symlinks at the target have no content hash and get neither note. Apply also re-checks each live regular file right before replacing it: if it holds neither the new content nor `applied_hash`, it is backed up even when the plan carried no note, so edits made after `plan` are kept. Backups are listed with `pourover backups list` and restored with `pourover backups restore`.

`managed_copy` and `file_unlink` appear in the plan when discovered; apply copies atomically and unlinks with directory safeguards. Managed copies against unexpected target types (e.g. directories) require `file_replace = "backup"` and are labeled `(backup)` in text output.

`template_write` appears when a `files.templates` target is missing or its content differs from the generation blob (rendered at build time). Text output is one line; JSON `value` holds the **content hash** used to read the blob, and `--diff` shows the rendered change. Apply writes the blob atomically like managed copies. Blocked template targets follow the same `file_replace` backup/error rules as managed copies.

`file_prune` appears for PourOver-owned paths (from `lock.json`) that are no longer declared under links/managed/templates when `policy.files_mode` is `safe` or `strict`. `non_destructive` never plans prune. Apply prompts once in `safe` (multiline `Proceed? [y/N]` list; skipped if declined), removes without prompting in `strict`, and soft-fails per path. A pruned regular file is moved into `state/backups/files/`, not deleted.

`pourover upgrade` runs `brew update` before discovering outdated packages (a failed `brew update` is a warning, not an error), then merges upgrade actions (outdated declared packages only) ahead of the normal apply plan. `upgrade --dry-run` skips `brew update` and uses Homebrew's existing index.

Plan order: upgrade actions (upgrade command only), then brew (including autoupdate start/delete after tap adds), mas/pam/defaults, then generation file actions (links/managed/templates), then unlinks, then owned-file prunes.

After the actions (and any held-back removes and diffs), text output ends with a summary line:

```
Plan: 3 to add, 2 to change, 1 to remove.
```

When there is nothing to do:

```
No changes.
```
