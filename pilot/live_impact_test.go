package pilot

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

type liveAttempt struct {
	Provider    string          `json:"provider"`
	ProviderSHA string          `json:"providerSHA256"`
	Endpoint    string          `json:"endpoint"`
	Output      *ConsumerOutput `json:"output"`
	Error       string          `json:"executionError,omitempty"`
}

type livePair struct {
	Consumer    string      `json:"consumer"`
	ConsumerSHA string      `json:"consumerSHA256"`
	Setup       string      `json:"setup"`
	Expected    []string    `json:"expectedItemIDs"`
	Baseline    liveAttempt `json:"baseline"`
	Candidate   liveAttempt `json:"candidate"`
	Finding     string      `json:"finding"`
}

func runConsumer(ctx context.Context, binary, endpoint string) (*ConsumerOutput, error) {
	data, err := exec.CommandContext(ctx, binary, "-endpoint", endpoint).Output()
	if err != nil {
		return nil, fmt.Errorf("consumer process: %w", err)
	}
	var output ConsumerOutput
	if err := json.Unmarshal(data, &output); err != nil {
		return nil, err
	}
	return &output, nil
}

func TestCrashedConsumer(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "crash")
	// A process can emit a plausible empty collection before it crashes.
	if err := os.WriteFile(binary, []byte("#!/bin/sh\necho '{\"itemIDs\":[],\"requestedCursors\":[\"\"]}'\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	out, err := runConsumer(t.Context(), binary, "")
	if err == nil || out != nil {
		t.Fatalf("crashed process yielded %v, %v", out, err)
	}
}

func TestLiveConsumerImpact(t *testing.T) {
	var pairs []livePair
	for _, tc := range []struct {
		revision                         string
		candidateItems, candidateCursors []string
		finding                          string
	}{
		{"storefront-original", []string{}, []string{""}, "newly exposed failure"},
		{"catalog-export", []string{"B"}, []string{"", "C"}, "passed"},
		{"storefront-corrected", []string{"B"}, []string{"", "C"}, "passed"},
	} {
		revision := tc.revision
		binary := buildVariant(t, t.Context(), "catalog-client", revision)
		pair := livePair{
			Consumer:    revision,
			ConsumerSHA: fileDigest(t, binary),
			Setup:       "fresh catalog process per attempt, seed A=other and B=selected, category=selected",
			Expected:    []string{"B"},
		}
		for _, variant := range []string{"baseline", "candidate"} {
			var attempt liveAttempt
			t.Run(revision+"/"+variant, func(t *testing.T) {
				endpoint, sha := startProvider(t, t.Context(), variant)
				attempt = liveAttempt{Provider: variant, ProviderSHA: sha, Endpoint: endpoint}
				out, err := runConsumer(t.Context(), binary, endpoint)
				if err != nil {
					attempt.Error = err.Error()
					t.Error(err)
					return
				}
				attempt.Output = out
				ids, cursors := []string{"B"}, []string{""}
				if variant == "candidate" {
					ids, cursors = tc.candidateItems, tc.candidateCursors
				}
				if out.ItemIDs == nil || !slices.Equal(out.ItemIDs, ids) || !slices.Equal(out.RequestedCursors, cursors) {
					t.Errorf("got %+v; want items %v and cursors %q", out, ids, cursors)
				}
			})
			if variant == "baseline" {
				pair.Baseline = attempt
			} else {
				pair.Candidate = attempt
			}
		}
		pair.Finding = ClassifyImpact(pair.Baseline.Output, pair.Candidate.Output)
		if pair.Finding != tc.finding {
			t.Errorf("%s: got %s, want %s", revision, pair.Finding, tc.finding)
		}
		pairs = append(pairs, pair)
	}
	if dir := os.Getenv("RV_EVIDENCE_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		data, err := json.MarshalIndent(pairs, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "live-consumers.json"), append(data, '\n'), 0644); err != nil {
			t.Fatal(err)
		}
	}
}
