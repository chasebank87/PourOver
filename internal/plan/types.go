package plan

// ActionType describes a single reconciliation step.
type ActionType string

const (
	ActionTapAdd               ActionType = "tap_add"
	ActionTapTrust             ActionType = "tap_trust"
	ActionTapRemove            ActionType = "tap_remove"
	ActionFormulaInstall       ActionType = "formula_install"
	ActionFormulaRemove        ActionType = "formula_remove"
	ActionFormulaUpgrade       ActionType = "formula_upgrade"
	ActionCaskInstall          ActionType = "cask_install"
	ActionCaskRemove           ActionType = "cask_remove"
	ActionCaskUpgrade          ActionType = "cask_upgrade"
	ActionCaskRename           ActionType = "cask_rename" // advise: Name is old token, Value is new token
	ActionMasInstall           ActionType = "mas_install"
	ActionMasRemove            ActionType = "mas_remove"
	ActionMasUpgrade           ActionType = "mas_upgrade"
	ActionLinkCreate           ActionType = "link_create"
	ActionLinkUpdate           ActionType = "link_update"
	ActionLinkReplace          ActionType = "link_replace" // backup existing target, then create link
	ActionManagedCopy          ActionType = "managed_copy"
	ActionTemplateWrite        ActionType = "template_write"
	ActionFileUnlink           ActionType = "file_unlink"
	ActionFilePrune            ActionType = "file_prune" // owned path no longer declared
	ActionDefaultsWrite        ActionType = "defaults_write"
	ActionPAMSudoLocalWrite    ActionType = "pam_sudo_local_write"   // Value = desired sudo_local body (or disabled stub)
	ActionPAMSudoLocalRemove   ActionType = "pam_sudo_local_remove"  // legacy: apply writes disabled stub (does not delete)
	ActionPAMSudoInclude       ActionType = "pam_sudo_include"       // ensure auth include sudo_local in sudo
	ActionBrewAutoupdateStart  ActionType = "brew_autoupdate_start"  // Name = interval display; Value = extra flags
	ActionBrewAutoupdateDelete ActionType = "brew_autoupdate_delete" // stop and remove the launch agent
)

// Action is one change to apply.
type Action struct {
	Type    ActionType `json:"type"`
	Name    string     `json:"name"`
	Source  string     `json:"source,omitempty"`
	Domain  string     `json:"domain,omitempty"`
	Key     string     `json:"key,omitempty"`
	Value   string     `json:"value,omitempty"`
	Kind    string     `json:"kind,omitempty"`
	Trusted bool       `json:"trusted,omitempty"` // tap_add: whether to brew trust after tap
	URL     string     `json:"url,omitempty"`     // tap_add: optional clone URL for brew tap name url
	// File write actions (link_*, managed_copy, template_write) only:
	Backup     bool `json:"backup,omitempty"`      // back up the existing target before writing
	LocalEdits bool `json:"local_edits,omitempty"` // live file differs from what PourOver last wrote; backed up first
	// Untracked: an existing live regular file differs from the new content
	// and PourOver has no record of writing it (first apply over an existing
	// file, an imported file, a lock from before applied_hashes); backed up first.
	Untracked bool `json:"untracked,omitempty"`
	ModeOnly  bool `json:"mode_only,omitempty"` // bytes already match; only permissions (Kind) change
	// AppliedHash is the SHA-256 PourOver last wrote to the target (lock.json
	// applied_hashes) when the plan was built, empty when none is recorded.
	// Apply re-checks the live file against it right before replacing.
	AppliedHash string `json:"applied_hash,omitempty"`
}

// Plan is an ordered list of actions to reconcile state.
type Plan struct {
	Actions []Action `json:"actions"`
}
