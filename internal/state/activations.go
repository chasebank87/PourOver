package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// MaxActivations is how many distinct generations activations.json keeps
// records for (the newest activated ones).
const MaxActivations = 100

// ActivationRecord is one successful run that activated a generation. The
// records live in stateDir/activations.json, apart from history, so history
// retention never forgets which generations were activated.
type ActivationRecord struct {
	GenerationID string      `json:"generation_id"`
	At           string      `json:"at"` // RFC 3339 with nanoseconds, UTC
	Kind         HistoryKind `json:"kind,omitempty"`
	ManifestHash string      `json:"manifest_hash,omitempty"`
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

// AppendActivations appends recs (oldest first) to activations.json. A
// record for the same generation as the newest one already listed (a no-op
// re-apply) replaces that record's time, kind and manifest hash instead of
// adding a row, and the file keeps the records of the newest MaxActivations
// distinct generations, so repeated applies of one generation never age the
// earlier generations out. Callers hold the run lock.
func AppendActivations(stateDir string, recs ...ActivationRecord) error {
	if len(recs) == 0 {
		return nil
	}
	all, _, err := LoadActivations(stateDir)
	if err != nil {
		return err
	}
	for _, r := range recs {
		if n := len(all); n > 0 && all[n-1].GenerationID == r.GenerationID {
			all[n-1] = r
			continue
		}
		all = append(all, r)
	}
	all = capDistinctActivations(all, MaxActivations)
	if err := WriteJSONAtomic(ActivationsFile(stateDir), all); err != nil {
		return fmt.Errorf("write activations.json: %w", err)
	}
	return nil
}

// capDistinctActivations keeps the records (oldest first) of the newest max
// distinct generation ids: it drops every record older than the newest
// record of the (max+1)th most recently activated generation.
func capDistinctActivations(all []ActivationRecord, max int) []ActivationRecord {
	seen := make(map[string]struct{}, max)
	for i := len(all) - 1; i >= 0; i-- {
		id := all[i].GenerationID
		if _, ok := seen[id]; ok {
			continue
		}
		if len(seen) == max {
			return append([]ActivationRecord(nil), all[i+1:]...)
		}
		seen[id] = struct{}{}
	}
	return all
}

// ActivationStamp formats an activation time for ActivationRecord.At.
func ActivationStamp(at time.Time) string {
	return at.UTC().Format(time.RFC3339Nano)
}
