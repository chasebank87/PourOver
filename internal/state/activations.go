package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// MaxActivations is how many activation records activations.json keeps
// (newest).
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

// AppendActivations appends recs (oldest first) to activations.json and
// keeps the newest MaxActivations. Callers hold the run lock.
func AppendActivations(stateDir string, recs ...ActivationRecord) error {
	if len(recs) == 0 {
		return nil
	}
	all, _, err := LoadActivations(stateDir)
	if err != nil {
		return err
	}
	all = append(all, recs...)
	if len(all) > MaxActivations {
		all = append([]ActivationRecord(nil), all[len(all)-MaxActivations:]...)
	}
	if err := WriteJSONAtomic(ActivationsFile(stateDir), all); err != nil {
		return fmt.Errorf("write activations.json: %w", err)
	}
	return nil
}

// ActivationStamp formats an activation time for ActivationRecord.At.
func ActivationStamp(at time.Time) string {
	return at.UTC().Format(time.RFC3339Nano)
}
