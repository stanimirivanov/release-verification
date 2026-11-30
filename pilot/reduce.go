package pilot

import (
	"fmt"
	"slices"
)

type fieldSelection struct{ scannedCount, nextCursor bool }

type ReductionTrial struct {
	Field    string `json:"removedField,omitempty"`
	Digest   string `json:"bundleSHA256"`
	Verified bool   `json:"verified"`
}

// ReduceCatalog establishes agreement on the original fixture, then tries one
// optional response field at a time. An execution error aborts the reduction.
// Only verified trials become the starting point for subsequent deletions.
func ReduceCatalog(baseline, candidate Capture, verify func([]byte) (bool, error)) ([]byte, []ReductionTrial, error) {
	var selected fieldSelection
	var accepted []byte
	var trials []ReductionTrial
	for _, field := range []string{"", "scannedCount", "nextCursor"} {
		proposal := selected
		switch field {
		case "scannedCount":
			proposal.scannedCount = true
		case "nextCursor":
			proposal.nextCursor = true
		}
		bundle, err := packageCatalog(baseline, candidate, proposal)
		if err != nil {
			return nil, trials, err
		}
		sha := digest(bundle)
		if len(accepted) > 0 && sha == digest(accepted) {
			continue
		}
		ok, err := verify(bundle)
		trials = append(trials, ReductionTrial{field, sha, ok && err == nil})
		if err != nil {
			return nil, trials, err
		}
		if !ok && field == "" {
			return nil, trials, fmt.Errorf("original fixture did not reproduce live observations")
		}
		if ok {
			selected = proposal
			accepted = bundle
		}
	}
	return accepted, trials, nil
}

// ReplayAgrees compares observed outputs including the number and order of
// page requests. The sanitized cursor has a different representation in HAR.
func ReplayAgrees(live, replay *ConsumerOutput) bool {
	if live == nil || replay == nil || live.ItemIDs == nil || replay.ItemIDs == nil || len(live.RequestedCursors) == 0 || len(live.RequestedCursors) != len(replay.RequestedCursors) {
		return false
	}
	for i, cursor := range live.RequestedCursors {
		if cursor == "C" {
			cursor = "page-1"
		}
		if cursor != replay.RequestedCursors[i] {
			return false
		}
	}
	return slices.Equal(live.ItemIDs, replay.ItemIDs)
}
