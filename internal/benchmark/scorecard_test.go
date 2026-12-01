package benchmark_test

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
)

func TestBenchmarkScorecardAdvancesOnlyWhenComparatorConsumersArePreserved(t *testing.T) {
	input, costs := scorecardCorpus(t)
	type changeConsumer struct{ Change, Consumer, Pair string }
	var score struct {
		UnassessableChangeConsumers []changeConsumer
		Decision                    struct {
			Recommendation              string
			Reasons                     []string
			CompleteHoldoutGroups       int
			ComparatorDetectedPairsLost []struct {
				Change, Consumer string
			}
		}
		Caps map[string]struct {
			All struct {
				Episodes, PRGroups      int
				AffectedChangeConsumers []changeConsumer
				Arms                    map[string]struct {
					ConfirmedExpectations int
				}
				ArgusGainOverComparator struct {
					RelativeYieldGain                  float64
					AbsoluteYieldGain95PercentInterval struct {
						Lower, Upper float64
					}
				}
			}
		}
	}
	if err := runBenchmark(t, "scorecard", input, &score); err != nil {
		t.Fatal(err)
	}
	primary := score.Caps["50"].All
	if score.Decision.Recommendation != "advance to an independent prospective shadow trial" ||
		primary.Episodes != 51 || primary.PRGroups != 50 || primary.Arms["argus"].ConfirmedExpectations != 50 {
		t.Fatalf("complete PR groups should advance, with a duplicated expectation counted once: %+v", score)
	}
	// The duplicated expectation and both of its costs travel together. The
	// paired group's multiplicity is Binomial(50, .02), with its equal-tailed
	// ranks at 0 and 3. Every other group has one confirmation at 270/470 ms.
	gain := primary.ArgusGainOverComparator.AbsoluteYieldGain95PercentInterval
	wantUpper := 6_000_000.0/270 - 6_000_000.0/470
	wantLower := wantUpper * 50 / 53
	if math.Abs(gain.Lower-wantLower) > 1e-8 || math.Abs(gain.Upper-wantUpper) > 1e-8 {
		t.Fatalf("paired interval split a PR group: got %+v, want [%f, %f]", gain, wantLower, wantUpper)
	}

	// Increase only the Argus selector time for the final second-pair
	// change. Full controls and the frozen comparator are unchanged.
	costs[len(costs)-1]["selectorMilliseconds"].(map[string]int64)["argus"] = 231
	if err := runBenchmark(t, "scorecard", input, &score); err != nil {
		t.Fatal(err)
	}
	primary = score.Caps["50"].All
	lost := score.Decision.ComparatorDetectedPairsLost
	if primary.ArgusGainOverComparator.RelativeYieldGain < .10 ||
		primary.ArgusGainOverComparator.AbsoluteYieldGain95PercentInterval.Lower <= 0 ||
		score.Decision.Recommendation != "retain deterministic selection" ||
		!slices.Equal(score.Decision.Reasons, []string{"Argus missed an affected change–consumer pair surfaced by the comparator"}) ||
		len(lost) != 1 || lost[0].Consumer != "team/second" || !strings.Contains(lost[0].Change, "#250/") {
		t.Fatalf("aggregate gain concealed the comparator's affected consumer: %+v", score)
	}

	// Lose the archive for one episode in the duplicated PR group and the
	// paid report for a separate PR. The first pair is known from the
	// complete sibling and the second from the costless episode's control.
	input["archives"] = input["archives"].([]json.RawMessage)[1:]
	input["costs"] = costs[:len(costs)-1]
	if err := runBenchmark(t, "scorecard", input, &score); err != nil {
		t.Fatal(err)
	}
	want := []changeConsumer{
		{fmt.Sprintf("source/provider#201/%064x", 201), "team/first", "source/provider → team/first"},
		{fmt.Sprintf("source/provider#250/%064x", 250), "team/second", "source/provider → team/second"},
	}
	if !slices.Equal(score.UnassessableChangeConsumers, want) ||
		score.Decision.Recommendation != "retain deterministic selection" ||
		!slices.Contains(score.Decision.Reasons, "missing held-out evidence") ||
		len(score.Decision.ComparatorDetectedPairsLost) != 0 {
		t.Fatalf("want unassessable pairs %v, got %v and decision %+v", want, score.UnassessableChangeConsumers, score.Decision)
	}
	for share, cap := range score.Caps {
		if cap.All.PRGroups != 48 || cap.All.Episodes != 48 || len(cap.All.AffectedChangeConsumers) != 48 {
			t.Fatalf("cap %s included episodes from PR groups with evidence gaps: %+v", share, cap.All)
		}
		for _, pair := range want {
			if slices.Contains(cap.All.AffectedChangeConsumers, pair) {
				t.Fatalf("cap %s included unassessable pair %+v among its affected pairs", share, pair)
			}
		}
	}
}

func scorecardCorpus(t *testing.T) (map[string]any, []map[string]any) {
	t.Helper()
	root := t.TempDir()
	first := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	revision := strings.Repeat("a", 64)
	provider, target := "source/provider", "integration"
	scenario := live.Scenario{Config: map[string]string{}, Start: map[string]string{"seed": "known"}}
	consumers := []string{"team/first", "team/second"}
	registrations := make([]registration.Receipt, len(consumers))
	for i, consumer := range consumers {
		registrations[i] = registration.Receipt{Revision: revision, Registration: registration.Registration{
			ID: "check", Owner: "consumer-owner", Provider: provider, Target: target, Consumer: consumer,
			ConsumerRevision: revision, Assertion: "retrieves seeded record", AssertionRevision: revision, Runner: "runner",
			Disclosure: registration.Disclosure{Audience: []string{"benchmark-owner"}, Fields: []string{"outcome"}},
		}}
	}
	var archives []json.RawMessage
	var policies []map[string]any
	var paid, calibration []map[string]any
	var paidStart int
	// A fixed 60/20/20 split needs 250 complete groups for 50 held-out
	// groups. The duplicate at the first held-out group shares the PR head
	// and consumer, with a different provider build receipt.
	for pr := 1; pr <= 250; pr++ {
		reg := registrations[(pr+1)%2]
		writeJSON(t, filepath.Join(root, "index.json"), map[string]any{"version": 2, "publications": [][]registration.Receipt{{reg}}})
		enrolled := first.AddDate(0, 0, pr)
		count := 1
		if pr == 201 {
			count = 2
		}
		for build := range count {
			pull := registration.PullRequest{Number: pr, Head: fmt.Sprintf("%064x", pr)}
			pop, err := registration.Pin(root, provider, target, pull)
			if err != nil {
				t.Fatal(err)
			}
			episode := live.Input{PR: pull, Base: revision, BaselineSHA: revision,
				CandidateSHA: fixtureDigest(fmt.Sprintf("candidate build %d", build))}
			eligible := []map[string]any{{"registrationIdentity": reg.Identity(),
				"required": false, "criticality": "non-critical", "environment": "runner",
				"seed": "known", "scenario": scenario}}
			base := map[string]any{"pullRequest": pull, "base": episode.Base, "baselineSHA256": episode.BaselineSHA,
				"candidateSHA256": episode.CandidateSHA, "snapshot": pop, "eligible": eligible,
				"lineage": map[string]any{"cohort": "natural", "enrolledAt": enrolled}}
			episode.Identity, episode.Scenario = reg.Identity(), &scenario
			report, err := live.Retained(episode, reg, pop.SnapshotRevision, root)
			if err != nil {
				t.Fatal(err)
			}
			report.Finding, report.Reason = live.NewlyExposedFailure, ""
			before := live.Attempt{ID: "baseline", Side: "baseline", Mode: "live", ProviderSHA: episode.BaselineSHA,
				RequestID: report.Request.RequestID, Producer: reg.Registration.Runner,
				Consumer: reg.Registration.ConsumerRevision, Assertion: reg.Registration.AssertionRevision,
				Config: scenario.Config, Start: scenario.Start, Outcome: "passed", Output: "record"}
			after := before
			after.ID, after.Side, after.ProviderSHA, after.Outcome, after.Output = "candidate", "candidate", episode.CandidateSHA, "failed", "empty"
			retry := after
			retry.ID = "retry"
			report.Attempts = []live.Attempt{before, after, retry}
			var runtime []map[string]any
			for _, attempt := range report.Attempts {
				runtime = append(runtime, map[string]any{"producer": attempt.Producer, "attemptID": attempt.ID,
					"paidMilliseconds": 90, "source": "fixture:runner-bill"})
			}
			complete := map[string]any{"observations": []map[string]any{{"report": report, "runnerCosts": runtime}},
				"completedAt": enrolled.Add(time.Hour)}
			for key, value := range base {
				complete[key] = value
			}
			var archived json.RawMessage
			if err := runBenchmark(t, "archive", complete, &archived); err != nil {
				t.Fatal(err)
			}
			archives = append(archives, archived)
			if pr <= 150 {
				continue
			}
			id := fmt.Sprintf("%s#%d/%s/%s/%s/%s/%s/%s", provider, pr, pull.Head, episode.Base, episode.BaselineSHA,
				episode.CandidateSHA, target, pop.SnapshotRevision)
			policies = append(policies, map[string]any{"episode": id, "enrollment": base, "source": "fixture:reviewed-policy",
				"recordedAt": enrolled, "workerClass": "linux", "dependencyDecision": "eligible",
				"estimate": map[string]any{"source": "fixture:pre-cutoff-review", "checkMilliseconds": map[string]int{reg.Identity(): 100},
					"setupMilliseconds": map[string]int{"runner": 0}, "selectorMilliseconds": 0}})
			cost := map[string]any{"episode": id, "source": "fixture:paid-cost", "workerClass": "linux",
				"setupMilliseconds": map[string]int{"runner": 0}, "selectorMilliseconds": map[string]int64{
					"full-control": 730, "declared-dependency": 200, "shape-sampling": 200, "recent-failure": 200, "argus": 0,
				}}
			if pr <= 200 {
				calibration = append(calibration, cost)
				paidStart = len(archives)
			} else {
				paid = append(paid, cost)
			}
		}
	}
	var split, frozen json.RawMessage
	if err := runBenchmark(t, "split", map[string]any{"episodes": archives}, &split); err != nil {
		t.Fatal(err)
	}
	binary := os.Getenv("RV_ARGUS_ORDERED_SCHEDULE")
	if binary == "" {
		binary = filepath.Join(root, "scorecard-scheduler")
		script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run=^TestScorecardSchedulerFixture$ -- scheduler\n", os.Args[0])
		if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	executable, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	if err := runBenchmark(t, "freeze", map[string]any{"split": split, "archives": archives[:paidStart], "policies": policies,
		"calibrationCosts": calibration, "scheduler": map[string]any{"executable": binary, "sha256": fixtureDigest(string(executable)),
			"timeoutMilliseconds": 2000, "producerRevision": fixtureProducerRevision,
			"requestVersion":  "argus.dev/predictive-ordered-schedule-request/v1",
			"responseVersion": "argus.dev/predictive-ordered-schedule/v1"}}, &frozen); err != nil {
		t.Fatal(err)
	}
	pairs := []map[string]string{
		{"pair": "source/provider → team/first", "source": "fixture:reviewed-independent-pairs"},
		{"pair": "source/provider → team/second", "source": "fixture:reviewed-independent-pairs"},
	}
	return map[string]any{"freeze": frozen, "freezeSHA256": fixtureDigest(string(frozen)), "split": split,
		"archives": archives[paidStart:], "costs": paid, "independentPairs": pairs}, paid
}

func TestScorecardSchedulerFixture(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-1] != "scheduler" {
		return
	}
	var request struct {
		APIVersion       string
		BudgetMS         int64
		OverheadMS       int64
		ForceFullControl bool
		Order            []string
		Checks           []struct {
			ID         string
			DurationMS int64
		}
	}
	if err := json.NewDecoder(os.Stdin).Decode(&request); err != nil {
		t.Fatal(err)
	}
	if request.APIVersion != "argus.dev/predictive-ordered-schedule-request/v1" || request.OverheadMS != 0 ||
		request.ForceFullControl || len(request.Order) != 1 || len(request.Checks) != 1 || request.BudgetMS < 100 ||
		request.Checks[0].DurationMS != 100 || request.Order[0] != request.Checks[0].ID {
		t.Fatalf("unexpected Argus request: %+v", request)
	}
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{
		"apiVersion": "argus.dev/predictive-ordered-schedule/v1", "mode": "portfolio",
		"order": request.Order, "requiredIds": []string{}, "omittedIds": []string{},
		"selected":            []map[string]any{{"id": request.Order[0], "reason": "ranked", "startMs": 0, "endMs": 100}},
		"estimatedDurationMs": 100, "overBudget": false,
	}); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}
