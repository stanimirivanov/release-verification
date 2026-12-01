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
	archiveEpisodeWithPins := func(pr, enrolled, completed int, cohort, baseline, provider, consumer string, linked ...map[string]any) json.RawMessage {
		t.Helper()
		receipt := registration.Receipt{Revision: sha("e"), Registration: registration.Registration{
			ID: "break", Owner: "consumer-owner", Provider: provider, Target: "integration",
			Consumer: consumer, ConsumerRevision: sha("a"), Assertion: "retrieves seeded record",
			AssertionRevision: sha("b"), Runner: "break",
			Disclosure: registration.Disclosure{Audience: []string{"benchmark-owner"}, Fields: []string{"outcome"}},
		}}
		writeJSON(t, filepath.Join(dir, "index.json"), map[string]any{"version": 2, "publications": [][]registration.Receipt{{receipt}}})
		routes := filepath.Join(dir, "routes.json")
		writeJSON(t, routes, []map[string]any{{
			"owner": "consumer-owner", "consumer": consumer, "runner": "break",
			"command": []string{os.Args[0], "-test.run=^TestBenchmarkRunner$", "--", "break"},
		}})
		s := live.Scenario{Config: map[string]string{}, Start: map[string]string{"seed": "known"}}
		in := live.Input{PR: registration.PullRequest{Number: pr, Head: fmt.Sprintf("%064x", enrolled)}, Base: sha("b"),
			BaselineSHA: baseline, CandidateSHA: sha("d"), Identity: receipt.Identity(), Scenario: &s}
		pop, err := registration.Pin(dir, provider, "integration", in.PR)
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
	archiveEpisode := func(pr, enrolled, completed int, cohort string, linked ...map[string]any) json.RawMessage {
		t.Helper()
		return archiveEpisodeWithPins(pr, enrolled, completed, cohort, sha("c"), "source/provider", "team/consumer", linked...)
	}
	episodes := []json.RawMessage{
		archiveEpisode(1, 1, 2, "natural"),
		archiveEpisode(2, 2, 3, "natural"),
		archiveEpisode(3, 5, 15, "natural"),
		archiveEpisode(1, 6, 7, "natural"),
		archiveEpisode(99, 7, 9, "natural", map[string]any{"provider": "source/provider", "number": 1}),
		archiveEpisode(4, 8, 12, "natural"),
		archiveEpisode(5, 12, 13, "natural"),
		archiveEpisodeWithPins(5, 12, 13, "natural", sha("f"), "source/provider", "team/consumer"),
		archiveEpisodeWithPins(5, 13, 14, "natural", sha("c"), "Source/Provider", "Team/Consumer"),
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
	}
	var frozen json.RawMessage
	if err := runBenchmark(t, "split", map[string]any{"episodes": episodes}, &frozen); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"confirmedBreak", "census", "finding", "confirmedHoldoutGroups"} {
		if strings.Contains(string(frozen), `"`+field+`"`) {
			t.Fatalf("split leaks %q before the freeze", field)
		}
	}
	if err := json.Unmarshal(frozen, &manifest); err != nil {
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
			if len(group.Episodes) != 3 || group.Episodes[0].ID == group.Episodes[1].ID {
				t.Fatalf("same-head rebuild should be a separate episode in the same PR group: %+v", group.Episodes)
			}
			if history := group.Episodes[0].History; len(history) != 4 {
				t.Fatalf("history must exclude controls on/after cutoff and both non-natural cohorts: %v", history)
			}
		}
	}
	if len(splits) != 7 || splits["source/provider#1"] != "training" || splits["source/provider#4"] != "calibration" ||
		splits["source/provider#5"] != "holdout" || splits["source/provider#40"] != "pilot" || splits["source/provider#41"] != "seeded" {
		t.Fatalf("unexpected group split: %v", splits)
	}
	var census struct {
		CompleteHoldoutGroups  int
		ConfirmedHoldoutGroups int
		CompleteGroupGap       int
		ConfirmedGroupGap      int
		HoldoutPairs           []string
		PairGap                int
	}
	if err := runBenchmark(t, "census", map[string]any{"episodes": episodes, "split": frozen}, &census); err != nil {
		t.Fatal(err)
	}
	if err := runBenchmark(t, "census", map[string]any{"episodes": episodes[1:], "split": frozen}, &census); err == nil {
		t.Fatal("census accepted archives that do not match the frozen split")
	}
	duplicates := append(append([]json.RawMessage{}, episodes...), episodes[0])
	if err := runBenchmark(t, "split", map[string]any{"episodes": duplicates}, &frozen); err == nil {
		t.Fatal("split accepted a duplicate episode")
	}
	if len(census.HoldoutPairs) != 1 || census.HoldoutPairs[0] != "source/provider → team/consumer" || census.PairGap != 1 {
		t.Fatalf("expected one observed pair regardless of GitHub repository casing: %+v", census)
	}
	if census.CompleteHoldoutGroups != 1 || census.ConfirmedHoldoutGroups != 1 || census.CompleteGroupGap != 49 || census.ConfirmedGroupGap != 19 {
		t.Fatalf("unexpected target census: %+v", census)
	}
}
