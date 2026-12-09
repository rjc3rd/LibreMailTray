package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Baseline marks where "new since I last clicked" starts in one folder:
// messages with a UID at or above UID count as new. UIDValidity changes when
// the server renumbers a folder; the baseline is then reset.
type Baseline struct {
	UIDValidity uint32 `json:"uidValidity"`
	UID         uint32 `json:"uid"`
}

// State is the small amount of data the app keeps between runs. It is written
// only when the person clicks the icon, when accounts change, after the daily
// update check, and on exit.
type State struct {
	Baselines map[string]map[string]Baseline `json:"baselines"` // account ID → folder → baseline

	LastVersion     string    `json:"lastVersion,omitempty"`     // the version that ran last
	UpdatedFrom     string    `json:"updatedFrom,omitempty"`     // the version before the last update
	UpdatedAt       time.Time `json:"updatedAt,omitempty"`       // when that update was first started
	LastUpdateCheck time.Time `json:"lastUpdateCheck,omitempty"` // last successful update check
	LatestSeen      string    `json:"latestSeen,omitempty"`      // newest version found then
}

func statePath() string { return filepath.Join(stateDir(), "state.json") }

func loadState(path string) *State {
	s := &State{Baselines: map[string]map[string]Baseline{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	if json.Unmarshal(data, s) != nil || s.Baselines == nil {
		// The state only holds where the count starts. Losing it means the
		// count starts from now, so a damaged file is set aside and replaced.
		_ = os.Rename(path, path+".damaged")
		s.Baselines = map[string]map[string]Baseline{}
	}
	return s
}

func saveState(path string, s *State) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(data, '\n'), 0o600)
}

// countNew returns how many of the unseen UIDs count for the badge.
func countNew(mode string, unseen []uint32, b Baseline, haveBaseline bool) int {
	if mode == BadgeUnread {
		return len(unseen)
	}
	if !haveBaseline {
		return 0
	}
	n := 0
	for _, u := range unseen {
		if u >= b.UID {
			n++
		}
	}
	return n
}
