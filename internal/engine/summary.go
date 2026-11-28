package engine

import "github.com/chasebank87/PourOver/internal/plan"

// PlanSummary counts plan actions by effect.
type PlanSummary struct {
	Add    int `json:"add"`
	Change int `json:"change"`
	Remove int `json:"remove"`
	Total  int `json:"total"`
}

// SummarizePlan classifies every action as add, change, or remove; Total is
// len(p.Actions).
//
//   - add: tap_add, formula/cask/mas install, link_create
//   - remove: tap/formula/cask/mas remove, file_unlink, file_prune,
//     brew_autoupdate_delete, pam_sudo_local_remove
//   - change: everything else (upgrades, trust, file updates/copies/templates,
//     defaults, PAM writes, autoupdate start, cask_rename advisories)
func SummarizePlan(p plan.Plan) PlanSummary {
	var s PlanSummary
	for _, a := range p.Actions {
		switch a.Type {
		case plan.ActionTapAdd, plan.ActionFormulaInstall, plan.ActionCaskInstall, plan.ActionMasInstall, plan.ActionLinkCreate:
			s.Add++
		case plan.ActionTapRemove, plan.ActionFormulaRemove, plan.ActionCaskRemove, plan.ActionMasRemove,
			plan.ActionFileUnlink, plan.ActionFilePrune, plan.ActionBrewAutoupdateDelete, plan.ActionPAMSudoLocalRemove:
			s.Remove++
		default:
			s.Change++
		}
	}
	s.Total = len(p.Actions)
	return s
}
