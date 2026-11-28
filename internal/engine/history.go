package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/chasebank87/PourOver/internal/paths"
	"github.com/chasebank87/PourOver/internal/state"
)

// HistoryRecord is one apply attempt from stateDir/history.
type HistoryRecord struct {
	File  string             `json:"file"`
	Entry state.HistoryEntry `json:"entry"`
}

// ListHistory returns apply history entries, newest first. A missing history
// dir is an empty list; unreadable or corrupt entries are skipped.
func ListHistory(stateDir string) ([]HistoryRecord, error) {
	dir := paths.HistoryDir(stateDir)
	ents, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []HistoryRecord
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var entry state.HistoryEntry
		if err := json.Unmarshal(data, &entry); err != nil {
			continue
		}
		out = append(out, HistoryRecord{File: e.Name(), Entry: entry})
	}
	// File names are UTC stamps, so name order is time order.
	sort.Slice(out, func(i, j int) bool { return out[i].File > out[j].File })
	return out, nil
}
