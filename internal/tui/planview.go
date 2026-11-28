package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/chasebank87/PourOver/internal/discovery"
	"github.com/chasebank87/PourOver/internal/engine"
	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
)

// PlanModel shows the current reconcile plan / drift list (read-only preview).
type PlanModel struct {
	configPath string
	home       HomeModel
	plan       plan.Plan
	notes      []string      // config warnings + held-back removals
	deferred   []plan.Action // removals the plan held back
	diffs      []plan.FileDiff
	showDiff   bool // d toggles the unified diff view
	err        string
	loading    bool
	status     string // transient status (e.g. apply stub)
	// loadCtx/cancel scope the in-flight plan build (esc cancels it).
	loadCtx context.Context
	cancel  context.CancelFunc
	top     int
	diffTop int
	width   int
	height  int
}

// NewPlanModel constructs a plan view for configPath, returning to home on esc.
func NewPlanModel(configPath string, home HomeModel) PlanModel {
	ctx, cancel := context.WithCancel(context.Background())
	return PlanModel{
		configPath: configPath,
		home:       home,
		loading:    true,
		loadCtx:    ctx,
		cancel:     cancel,
		width:      home.width,
		height:     home.height,
	}
}

type planLoadedMsg struct {
	plan     plan.Plan
	notes    []string
	deferred []plan.Action
	diffs    []plan.FileDiff
	err      error
}

func (m PlanModel) Init() tea.Cmd {
	ctx := m.loadCtx
	if ctx == nil {
		ctx = context.Background()
	}
	return refreshPlan(ctx, m.configPath)
}

// planPreviewFn builds the read-only plan; tests replace it.
var planPreviewFn = func(ctx context.Context, configPath string) (engine.PlanResult, error) {
	return engine.PlanFor(ctx, engine.PlanOptions{
		ConfigPath: configPath,
		Runner:     discovery.NewExecRunner(),
	})
}

func refreshPlan(ctx context.Context, configPath string) tea.Cmd {
	return func() tea.Msg {
		res, err := planPreviewFn(ctx, configPath)
		if err != nil {
			return planLoadedMsg{err: err}
		}
		var diffs []plan.FileDiff
		if stateDir, err := paths.DefaultStateDir(); err == nil {
			diffs = planFileDiffsFn(res, stateDir, filepath.Dir(configPath))
		}
		return planLoadedMsg{
			plan:     res.Plan,
			notes:    planNoteLines(res.Warnings, res.DeferredRemoves),
			deferred: res.DeferredRemoves,
			diffs:    diffs,
		}
	}
}

// startLoad begins a cancellable plan build.
func (m PlanModel) startLoad() (PlanModel, tea.Cmd) {
	if m.cancel != nil {
		m.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.loadCtx = ctx
	m.cancel = cancel
	m.loading = true
	m.status = ""
	m.err = ""
	return m, refreshPlan(ctx, m.configPath)
}

func (m PlanModel) stopLoad() {
	if m.cancel != nil {
		m.cancel()
	}
}

func (m PlanModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.top = clampTop(m.top, len(m.planLines()), m.bodyRows())
		m.diffTop = clampTop(m.diffTop, len(diffLines(m.diffs)), m.bodyRows())
		return m, nil

	case planLoadedMsg:
		m.loading = false
		m.stopLoad()
		m.loadCtx, m.cancel = nil, nil
		if msg.err != nil {
			m.err = friendlyErr(msg.err)
			m.plan = plan.Plan{}
			m.notes = nil
			m.deferred = nil
			m.diffs = nil
			return m, nil
		}
		m.err = ""
		m.plan = msg.plan
		m.notes = msg.notes
		m.deferred = msg.deferred
		m.diffs = msg.diffs
		m.top = clampTop(m.top, len(m.planLines()), m.bodyRows())
		m.diffTop = clampTop(m.diffTop, len(diffLines(m.diffs)), m.bodyRows())
		return m, nil

	case tea.KeyMsg:
		key := msg.String()
		switch key {
		case "ctrl+c", "q":
			m.stopLoad()
			return m, tea.Quit
		case "esc":
			if m.showDiff {
				m.showDiff = false
				return m, nil
			}
			// The plan is read-only, so leaving mid-load just cancels it.
			m.stopLoad()
			return backHome(m.home, m.width, m.height)
		}
		if m.loading {
			return m, nil
		}
		switch key {
		case "r":
			return m.startLoad()
		case "a":
			rm := NewRunModel(RunApply, m.configPath, m.home)
			rm.width, rm.height = m.width, m.height
			return rm, rm.Init()
		case "d":
			if m.err == "" {
				m.showDiff = !m.showDiff
			}
			return m, nil
		}
		if m.showDiff {
			if top, ok := scrollKey(key, m.diffTop, len(diffLines(m.diffs)), m.bodyRows()); ok {
				m.diffTop = top
			}
			return m, nil
		}
		if top, ok := scrollKey(key, m.top, len(m.planLines()), m.bodyRows()); ok {
			m.top = top
		}
	}
	return m, nil
}

func (m PlanModel) header() string {
	var b strings.Builder
	b.WriteString(styleTitle.Render("PourOver"))
	b.WriteString("\n\n")
	b.WriteString(styleMuted.Render("config: " + m.configPath))
	b.WriteString("\n")
	n := len(m.plan.Actions)
	header := fmt.Sprintf("Plan — %d action(s)", n)
	if m.showDiff {
		header += " · file diffs"
	}
	switch {
	case m.loading || m.err != "":
		b.WriteString(styleMuted.Render("Plan"))
	case n == 0:
		b.WriteString(styleSuccess.Render(header))
	default:
		b.WriteString(styleWarning.Render(header))
	}
	b.WriteString("\n\n")
	return b.String()
}

func (m PlanModel) footer() string {
	var b strings.Builder
	if m.status != "" {
		b.WriteString("\n")
		b.WriteString(styleMuted.Render(m.status))
		b.WriteString("\n")
	}
	if !m.loading && m.err == "" && len(m.plan.Actions) > 0 {
		b.WriteString("\n")
		b.WriteString(styleSummary.Render(planSummaryText(m.plan)))
		b.WriteString("\n")
	}
	b.WriteString("\n")
	if m.loading {
		b.WriteString(styleMuted.Render("esc cancel · q quit"))
	} else {
		esc := "esc back"
		if m.showDiff {
			esc = "esc plan"
		}
		b.WriteString(styleMuted.Render("↑/↓ pgup/pgdn scroll · " + diffToggleLabel(m.showDiff) + " · r refresh · a apply · " + esc + " · q quit"))
	}
	b.WriteString("\n")
	return b.String()
}

// planLines are the scrollable plan lines.
func (m PlanModel) planLines() []string {
	switch {
	case m.loading:
		return []string{styleMuted.Render("loading plan…")}
	case m.err != "":
		return []string{styleFail.Render("error: " + m.err)}
	}
	var lines []string
	if len(m.plan.Actions) == 0 {
		if len(m.deferred) > 0 {
			lines = append(lines, styleSuccess.Render("No changes. ("+heldBackSummary(len(m.deferred))+")"))
		} else {
			lines = append(lines, styleSuccess.Render("in sync."))
		}
	}
	lines = append(lines, planActionLines(m.plan)...)
	if len(m.notes) > 0 {
		lines = append(lines, "")
		for _, n := range m.notes {
			lines = append(lines, styleWarning.Render(n))
		}
	}
	return lines
}

// bodyLines is what the body shows: the plan, or its diffs.
func (m PlanModel) bodyLines() []string {
	if m.showDiff && !m.loading && m.err == "" {
		return diffLines(m.diffs)
	}
	return m.planLines()
}

func (m PlanModel) bodyRows() int {
	return bodyRows(m.height, m.header(), m.footer())
}

func (m PlanModel) View() string {
	top := m.top
	if m.showDiff && !m.loading && m.err == "" {
		top = m.diffTop
	}
	var b strings.Builder
	b.WriteString(m.header())
	b.WriteString(renderWindow(m.bodyLines(), top, m.bodyRows(), m.width))
	b.WriteString(m.footer())
	return b.String()
}
