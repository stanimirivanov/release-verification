package benchmark_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
)

func TestSplitKeepsLineageTogetherAndReleasesOnlyEarlierControls(t *testing.T) {
	dir := t.TempDir()
	sha := func(c string) string { return strings.Repeat(c, 64) }
	receipt := registration.Receipt{Revision: sha("e"), Registration: registration.Registration{
		ID: "break", Owner: "consumer-owner", Provider: "source/provider", Target: "integration",
		Consumer: "team/consumer", ConsumerRevision: sha("a"), Assertion: "retrieves seeded record",
		AssertionRevision: sha("b"), Runner: "break",
		Disclosure: registration.Disclosure{Audience: []string{"benchmark-owner"}, Fields: []string{"outcome"}},
	}}
	writeJSON(t, filepath.Join(dir, "index.json"), map[string]any{"version": 2, "publications": [][]registration.Receipt{{receipt}}})
	routes := filepath.Join(dir, "routes.json")
	writeJSON(t, routes, []map[string]any{{
		"owner": "consumer-owner", "consumer": "team/consumer", "runner": "break",
		"command": []string{os.Args[0], "-test.run=^TestBenchmarkRunner$", "--", "break"},
	}})
	archiveEpisode := func(pr, enrolled, completed int, cohort string, linked ...map[string]any) json.RawMessage {
		t.Helper()
		s := live.Scenario{Config: map[string]string{}, Start: map[string]string{"seed": "known"}}
		in := live.Input{PR: registration.PullRequest{Number: pr, Head: fmt.Sprintf("%064x", enrolled)}, Base: sha("b"),
			BaselineSHA: sha("c"), CandidateSHA: sha("d"), Identity: receipt.Identity(), Scenario: &s}
		pop, err := registration.Pin(dir, "source/provider", "integration", in.PR)
		if err != nil {
			t.Fatal(err)
		}
		report, err := live.Collect(in, receipt, pop.SnapshotRevision, routes, dir)
		if err != nil {
			t.Fatal(err)
		}
		var costs []map[string]any
		for _, attempt := range report.Attempts {
			costs = append(costs, map[string]any{"producer": attempt.Producer, "attemptID": attempt.ID,
				"paidMilliseconds": 1000, "source": "runner:cost-export"})
		}
		at := func(day int) string { return fmt.Sprintf("2026-01-%02dT00:00:00Z", day) }
		episode := map[string]any{
			"pullRequest": in.PR, "base": in.Base, "baselineSHA256": in.BaselineSHA, "candidateSHA256": in.CandidateSHA,
			"snapshot": pop, "eligible": []map[string]any{{"registrationIdentity": receipt.Identity(), "required": true,
				"scenario": s, "seed": "known", "environment": "fixture"}}, "completedAt": at(completed),
			"observations": []map[string]any{{"report": report, "runnerCosts": costs}},
			"lineage":      map[string]any{"cohort": cohort, "enrolledAt": at(enrolled), "linkedPullRequests": linked},
		}
		var archived json.RawMessage
		if err := runBenchmark(t, "archive", episode, &archived); err != nil {
			t.Fatal(err)
		}
		return archived
	}
	episodes := []json.RawMessage{
		archiveEpisode(1, 1, 2, "natural"),
		archiveEpisode(2, 2, 3, "natural"),
		archiveEpisode(3, 5, 15, "natural"),
		archiveEpisode(1, 6, 7, "natural"),
		archiveEpisode(99, 7, 9, "natural", map[string]any{"provider": "source/provider", "number": 1}),
		archiveEpisode(4, 8, 12, "natural"),
		archiveEpisode(5, 12, 13, "natural"),
		archiveEpisode(40, 4, 5, "pilot"),
		archiveEpisode(41, 5, 6, "seeded"),
	}
	var manifest struct {
		Groups []struct {
			ID       string
			Split    string
			Episodes []struct {
				ID      string
				History []string
			}
		}
		Census struct {
			CompleteHoldoutGroups  int
			ConfirmedHoldoutGroups int
			CompleteGroupGap       int
			ConfirmedGroupGap      int
		}
	}
	if err := runBenchmark(t, "split", map[string]any{"episodes": episodes}, &manifest); err != nil {
		t.Fatal(err)
	}
	splits := make(map[string]string)
	for _, group := range manifest.Groups {
		splits[group.ID] = group.Split
		switch group.ID {
		case "source/provider#1":
			if len(group.Episodes) != 3 {
				t.Fatalf("revisions and backport did not stay together: %+v", group)
			}
		case "source/provider#5":
			if history := group.Episodes[0].History; len(history) != 4 {
				t.Fatalf("history must exclude controls on/after cutoff and both non-natural cohorts: %v", history)
			}
		}
	}
	if len(splits) != 7 || splits["source/provider#1"] != "training" || splits["source/provider#4"] != "calibration" ||
		splits["source/provider#5"] != "holdout" || splits["source/provider#40"] != "pilot" || splits["source/provider#41"] != "seeded" {
		t.Fatalf("unexpected group split: %v", splits)
	}
	census := manifest.Census
	if census.CompleteHoldoutGroups != 1 || census.ConfirmedHoldoutGroups != 1 || census.CompleteGroupGap != 49 || census.ConfirmedGroupGap != 19 {
		t.Fatalf("unexpected target census: %+v", census)
	}
}
