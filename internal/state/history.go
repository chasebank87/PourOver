package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/plan"
)

// HistoryKind says which command produced a history record.
type HistoryKind string

const (
	HistoryKindApply    HistoryKind = "apply"
	HistoryKindRollback HistoryKind = "rollback"
	HistoryKindUpgrade  HistoryKind = "upgrade"
	HistoryKindRestore  HistoryKind = "restore"
)

// HistoryEntry records one apply attempt (success or failure).
type HistoryEntry struct {
	Timestamp string `json:"timestamp"`
	// Kind is the command that ran; empty in records written before it
	// existed (treat as apply).
	Kind         HistoryKind   `json:"kind,omitempty"`
	Success      bool          `json:"success"`
	Error        string        `json:"error,omitempty"`
	ActionCount  int           `json:"action_count"`
	Actions      []plan.Action `json:"actions,omitempty"`
	ManifestHash string        `json:"manifest_hash,omitempty"`
	// GenerationID is the generation this run activated (or tried to);
	// empty for runs that activate none and for older records.
	GenerationID string `json:"generation_id,omitempty"`
}

// WithKind returns a copy of e with Kind set.
func (e HistoryEntry) WithKind(kind HistoryKind) HistoryEntry {
	e.Kind = kind
	return e
}

// historyStampLayout names history files: UTC with nanoseconds, colons
// replaced for filesystem-safe names. Files written before nanoseconds were
// added use historyLegacyStampLayout; both are read.
const (
	historyStampLayout       = "2006-01-02T15-04-05.000000000Z"
	historyLegacyStampLayout = "2006-01-02T15-04-05Z"
	// maxHistorySlots bounds the numeric-suffix search for a free file name.
	maxHistorySlots = 1000
)

// AppendHistory writes history/<timestamp>.json under stateDir and returns the
// path. The name has nanosecond precision and an existing file is never
// overwritten: a taken name gets a _NNN suffix (<stamp>_001.json, ...), which
// sorts after the unsuffixed name.
func AppendHistory(stateDir string, entry HistoryEntry, at time.Time) (string, error) {
	dir := paths.HistoryDir(stateDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("write history: mkdir %s: %w", dir, err)
	}
	path, err := reserveHistoryFile(dir, at.UTC())
	if err != nil {
		return "", fmt.Errorf("write history: %w", err)
	}
	// Replace our own empty placeholder atomically.
	if err := WriteJSONAtomic(path, entry); err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("write history: %w", err)
	}
	return path, nil
}

// reserveHistoryFile creates an empty, exclusively created file for at and
// returns its path, so concurrent writers never pick the same name.
func reserveHistoryFile(dir string, at time.Time) (string, error) {
	stamp := at.Format(historyStampLayout)
	for n := 0; n < maxHistorySlots; n++ {
		name := stamp + ".json"
		if n > 0 {
			name = fmt.Sprintf("%s_%03d.json", stamp, n)
		}
		path := filepath.Join(dir, name)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			if err := f.Close(); err != nil {
				return "", err
			}
			return path, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("no free history file name for %s", stamp)
}

// ParseHistoryFileName returns the time encoded in a history file name and
// its collision suffix (0 when none). Both the current nanosecond names and
// the older second-precision names ("2006-01-02T15-04-05Z.json") parse.
func ParseHistoryFileName(name string) (time.Time, int, bool) {
	base := strings.TrimSuffix(filepath.Base(name), ".json")
	seq := 0
	if i := strings.LastIndex(base, "_"); i >= 0 {
		n, err := strconv.Atoi(base[i+1:])
		if err != nil || n < 0 {
			return time.Time{}, 0, false
		}
		seq = n
		base = base[:i]
	}
	for _, layout := range []string{historyStampLayout, historyLegacyStampLayout} {
		if t, err := time.Parse(layout, base); err == nil {
			return t, seq, true
		}
	}
	return time.Time{}, 0, false
}

// HistoryFileLess orders history file names chronologically (oldest first),
// also across old second-precision and new nanosecond names written in the
// same second (an old name counts as that second's start). Names that do not
// parse sort before all others, by name.
func HistoryFileLess(a, b string) bool {
	ta, sa, oka := ParseHistoryFileName(a)
	tb, sb, okb := ParseHistoryFileName(b)
	switch {
	case !oka && !okb:
		return a < b
	case !oka:
		return true
	case !okb:
		return false
	case !ta.Equal(tb):
		return ta.Before(tb)
	case sa != sb:
		return sa < sb
	default:
		return a < b
	}
}

// SortHistoryFiles sorts history file names newest first.
func SortHistoryFiles(names []string) {
	sort.SliceStable(names, func(i, j int) bool { return HistoryFileLess(names[j], names[i]) })
}

// NewHistoryEntry builds a history record from a plan and optional error.
// Kind is left empty (apply); set it with WithKind.
func NewHistoryEntry(p plan.Plan, manifestHash string, at time.Time, applyErr error) HistoryEntry {
	entry := HistoryEntry{
		Timestamp:    at.UTC().Format(time.RFC3339),
		Success:      applyErr == nil,
		ActionCount:  len(p.Actions),
		Actions:      append([]plan.Action(nil), p.Actions...),
		ManifestHash: manifestHash,
	}
	if applyErr != nil {
		entry.Error = applyErr.Error()
	}
	return entry
}
