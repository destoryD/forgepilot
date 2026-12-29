package forge

import (
	"encoding/json"
	"errors"
)

// Omission preserves legacy journal bytes. Explicit zero/null cannot be
// allowed to silently erase an asserted numeric identity on re-encoding.
func (p *Publication) UnmarshalJSON(raw []byte) error {
	type record Publication
	var out record
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	var keys struct {
		Repo json.RawMessage `json:"ExpectedRepoID"`
		PR   json.RawMessage `json:"ExpectedPRID"`
	}
	if err := json.Unmarshal(raw, &keys); err != nil {
		return err
	}
	if (keys.Repo != nil || keys.PR != nil) && (out.ExpectedRepoID <= 0 || out.ExpectedPRID <= 0 || out.ExpectedPR <= 0) {
		return errors.New("invalid publication identity")
	}
	*p = Publication(out)
	return nil
}
