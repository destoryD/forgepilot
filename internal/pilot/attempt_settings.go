package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
)

var errAttemptSettings = errors.New("invalid task attempt settings reference")

// Storage only. The zero value means the worker did not record a revision.
// The first deployment version (0) with a real revision is not the zero value.
type attemptSettings struct {
	Version  uint64 `json:"version"`
	Revision string `json:"revision"`
}

func (r *attemptSettings) UnmarshalJSON(raw []byte) error {
	var stored struct {
		Version  *uint64 `json:"version"`
		Revision string  `json:"revision"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&stored) != nil || stored.Version == nil || !accessDigest.MatchString(stored.Revision) {
		return errAttemptSettings
	}
	*r = attemptSettings{Version: *stored.Version, Revision: stored.Revision}
	return nil
}

// The null callback gives a row index local to each task's array, not
// the task ID. Inspect the two flags only for snapshots mixing an explicit
// null flag with claim evidence. Neither normal nor legacy-only data needs
// another pass. Never invalidate a claim for a different task's null flag.
func (s *State) validClaimNulls(raw []byte, nullVersion bool) bool {
	var flags struct {
		History map[string][]struct {
			Replay    json.RawMessage `json:"replay"`
			Simulated json.RawMessage `json:"simulated"`
		} `json:"history"`
	}
	for id, rows := range s.History {
		for i, row := range rows {
			if row.SettingsAtClaim.Revision == "" {
				continue
			}
			if nullVersion {
				return false
			}
			if flags.History == nil && json.Unmarshal(raw, &flags) != nil {
				return false
			}
			if i >= len(flags.History[id]) {
				return false
			}
			f := flags.History[id][i]
			if string(f.Replay) == "null" || string(f.Simulated) == "null" {
				return false
			}
		}
	}
	return true
}

type AttemptSettingsSnapshot struct {
	Version uint64 `json:"version"`
	State   string `json:"state"`
}

// A comparison describes global settings, not the subset used by a task.
// It never includes saved values, rollback IDs or deployment information.
type AttemptSettingsComparison struct {
	CurrentVersion uint64   `json:"current_version"`
	ChangedFields  []string `json:"changed_fields"`
}

// Share normalization and version validation across the cards of a single
// history response. A nil list means we cannot safely compare that version.
// A non-nil empty list means an earlier policy matches the current one.
type attemptSettingsCache struct {
	revision string
	current  fields
	seen     map[attemptSettings][]string
}

func (c *attemptSettingsCache) describe(e *Engine, ref attemptSettings) (*AttemptSettingsSnapshot, *AttemptSettingsComparison) {
	version := e.db.Settings.Version
	// A deployment can change without advancing the numeric counter.
	if ref.Version == version {
		if c.revision == "" {
			c.revision = e.revision()
		}
		if ref.Revision == c.revision {
			return &AttemptSettingsSnapshot{ref.Version, "current"}, nil
		}
		return &AttemptSettingsSnapshot{ref.Version, "unavailable"}, nil
	}
	keys, seen := c.seen[ref]
	if !seen {
		// Use the same resolver and credential checks as PreviewVersion.
		if saved, n, err := e.rollbackTarget(ref.Revision); err == nil && n == ref.Version {
			if c.current == nil {
				c.current = configFields(e.cfg)
			}
			diff := changedPolicyFields(c.current, configFields(saved), e.cfg.Mode == "live")
			keys = slices.AppendSeq([]string{}, maps.Keys(diff))
			slices.Sort(keys)
		}
		c.seen[ref] = keys
	}
	if keys == nil {
		return &AttemptSettingsSnapshot{ref.Version, "unavailable"}, nil
	}
	return &AttemptSettingsSnapshot{ref.Version, "retained"}, &AttemptSettingsComparison{
		CurrentVersion: version, ChangedFields: slices.Clone(keys),
	}
}

// CheckAttemptSettings lets offline maintenance verify support for the
// evidence before an older binary can silently drop it during a rewrite.
func CheckAttemptSettings(mode string, input io.Reader) error {
	var e Engine
	raw, err := io.ReadAll(input)
	if err != nil || mode != "live" || !decodeStoredState(raw, &e.db) || e.db.Mode != mode {
		return errAttemptSettings
	}
	if err := e.validateState(); err != nil {
		return err
	}
	for _, records := range e.db.History {
		for _, a := range records {
			if a.SettingsAtClaim.Revision != "" {
				return nil
			}
		}
	}
	return errAttemptSettings
}
