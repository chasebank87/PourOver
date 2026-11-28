package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// MaxActivations is how many generations activations.json keeps a record
// for (the most recently activated ones, one record each).
const MaxActivations = 100

// ActivationRecord is one successful run that activated a generation. The
// records live in stateDir/activations.json, apart from history, so history
// retention never forgets which generations were activated.
type ActivationRecord struct {
	GenerationID string      `json:"generation_id"`
	At           string      `json:"at"` // RFC 3339 with nanoseconds, UTC
	Kind         HistoryKind `json:"kind,omitempty"`
	ManifestHash string      `json:"manifest_hash,omitempty"`
	// Recovered marks a generation that was stored when a corrupt
	// activations.json was rebuilt and is not in what history still
	// records: it may have been activated, so pruning treats it as
	// activated, but it is never a rollback target or shown as applied. At
	// is its creation time. A later real activation replaces the record.
	Recovered bool `json:"recovered,omitempty"`
}

// ActivationsFile is stateDir/activations.json.
func ActivationsFile(stateDir string) string {
	return filepath.Join(stateDir, "activations.json")
}

// LoadActivations returns the recorded activations, oldest first. exists is
// false when activations.json does not exist yet (not an error). Corrupt
// JSON returns an error.
func LoadActivations(stateDir string) (recs []ActivationRecord, exists bool, err error) {
	data, err := os.ReadFile(ActivationsFile(stateDir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read activations.json: %w", err)
	}
	if err := json.Unmarshal(data, &recs); err != nil {
		return nil, true, fmt.Errorf("parse activations.json: %w", err)
	}
	return recs, true, nil
}

// AppendActivations appends recs (oldest first) to activations.json. The
// file keeps only the latest record of each generation id (a re-activation,
// such as a no-op re-apply or an A/B/A rollback, moves the generation's
// record to the end with the new time, kind and manifest hash), ordered by
// most recent activation, and at most the newest MaxActivations of them, so
// repeated applies or rollbacks never grow it or age earlier generations
// out. Callers hold the run lock.
func AppendActivations(stateDir string, recs ...ActivationRecord) error {
	if len(recs) == 0 {
		return nil
	}
	all, _, err := LoadActivations(stateDir)
	if err != nil {
		return err
	}
	all = append(all, recs...)
	all = latestPerGeneration(all, MaxActivations)
	if err := WriteJSONAtomic(ActivationsFile(stateDir), all); err != nil {
		return fmt.Errorf("write activations.json: %w", err)
	}
	return nil
}

// latestPerGeneration keeps the last record (by position: records are
// appended oldest first) of each generation id, in that order, and only the
// newest max of them.
func latestPerGeneration(all []ActivationRecord, max int) []ActivationRecord {
	seen := make(map[string]struct{}, len(all))
	out := make([]ActivationRecord, 0, len(all))
	for i := len(all) - 1; i >= 0 && len(out) < max; i-- {
		id := all[i].GenerationID
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, all[i])
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// ActivationStamp formats an activation time for ActivationRecord.At.
func ActivationStamp(at time.Time) string {
	return at.UTC().Format(time.RFC3339Nano)
}
