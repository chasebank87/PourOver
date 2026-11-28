package plan

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/chasebank87/PourOver/internal/paths"
)

// displayPath abbreviates $HOME to ~ in file paths for text output, matching
// prompts and docs/plan-output.md. RenderJSON keeps absolute paths.
var displayPath = paths.DisplayHome

// RenderText returns a stable, human-readable plan summary. File paths under
// $HOME are shown as ~/...
func RenderText(p Plan) string {
	if len(p.Actions) == 0 {
		return "No changes.\n"
	}
	var b strings.Builder
	for _, a := range p.Actions {
		if line := formatActionLine(a); line != "" {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// RenderJSON returns indented JSON for the plan (stable field names for tooling).
func RenderJSON(p Plan) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(p); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func formatActionLine(a Action) string {
	switch a.Type {
	case ActionTapAdd:
		if a.URL != "" {
			return fmt.Sprintf("tap %s %s", a.Name, a.URL)
		}
		return fmt.Sprintf("tap %s", a.Name)
	case ActionTapTrust:
		return fmt.Sprintf("trust tap %s", a.Name)
	case ActionTapRemove:
		return fmt.Sprintf("untap %s", a.Name)
	case ActionFormulaInstall:
		return fmt.Sprintf("install formula %s", a.Name)
	case ActionFormulaRemove:
		return fmt.Sprintf("remove formula %s", a.Name)
	case ActionFormulaUpgrade:
		return fmt.Sprintf("upgrade formula %s", a.Name)
	case ActionCaskInstall:
		return fmt.Sprintf("install cask %s", a.Name)
	case ActionCaskRemove:
		return fmt.Sprintf("remove cask %s", a.Name)
	case ActionCaskUpgrade:
		return fmt.Sprintf("upgrade cask %s", a.Name)
	case ActionCaskRename:
		return fmt.Sprintf("cask renamed: %s → %s (update packages.lua)", a.Name, a.Value)
	case ActionMasInstall:
		return fmt.Sprintf("install mas %s (%s)", a.Name, a.Value)
	case ActionMasRemove:
		return fmt.Sprintf("remove mas %s (%s)", a.Name, a.Value)
	case ActionMasUpgrade:
		return fmt.Sprintf("upgrade mas %s (%s)", a.Name, a.Value)
	case ActionLinkCreate:
		return fmt.Sprintf("create file %s <- %s", displayPath(a.Name), displayPath(a.Source)) + fileActionNote(a)
	case ActionLinkUpdate:
		return fmt.Sprintf("update file %s <- %s", displayPath(a.Name), displayPath(a.Source)) + fileActionNote(a)
	case ActionLinkReplace:
		note := fileActionNote(a)
		if note == "" {
			note = " (backup)" // link_replace always moves the target aside
		}
		return fmt.Sprintf("replace file %s <- %s", displayPath(a.Name), displayPath(a.Source)) + note
	case ActionManagedCopy:
		return fmt.Sprintf("managed copy %s <- %s", displayPath(a.Name), displayPath(a.Source)) + fileActionNote(a)
	case ActionTemplateWrite:
		return fmt.Sprintf("template write %s <- %s", displayPath(a.Name), displayPath(a.Source)) + fileActionNote(a)
	case ActionFileUnlink:
		return fmt.Sprintf("unlink %s", displayPath(a.Name))
	case ActionFilePrune:
		return fmt.Sprintf("prune file %s", displayPath(a.Name))
	case ActionDefaultsWrite:
		return fmt.Sprintf("defaults write %s %s = %s", a.Domain, a.Key, a.Value)
	case ActionPAMSudoLocalWrite:
		return fmt.Sprintf("pam write %s", a.Name)
	case ActionPAMSudoLocalRemove:
		return fmt.Sprintf("pam disable stub %s", a.Name)
	case ActionPAMSudoInclude:
		return fmt.Sprintf("pam include sudo_local in %s", a.Name)
	case ActionBrewAutoupdateStart:
		line := "brew autoupdate start " + a.Name
		if a.Value != "" {
			line += " " + a.Value
		}
		return line
	case ActionBrewAutoupdateDelete:
		return "brew autoupdate delete"
	default:
		return fmt.Sprintf("unknown %s %s", a.Type, a.Name)
	}
}

// fileActionNote is the parenthesized suffix for file write actions.
func fileActionNote(a Action) string {
	switch {
	case a.ModeOnly:
		return fmt.Sprintf(" (mode -> %s)", a.Kind)
	case a.LocalEdits:
		return " (local edits will be backed up)"
	case a.Untracked:
		return " (existing file will be backed up)"
	case a.Backup || a.Kind == "backup":
		return " (backup)"
	default:
		return ""
	}
}
