package benchmark_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
)

const fixtureProducerRevision = "1234567890abcdef1234567890abcdef12345678"

func TestBenchmarkFreezeRejectsHoldoutArchive(t *testing.T) {
	archives, split, _ := comparisonCorpus(t)
	var frozen json.RawMessage
	err := runBenchmark(t, "freeze", map[string]any{"split": split, "archives": archives}, &frozen)
	if err == nil || !strings.Contains(err.Error(), "holdout archive") {
		t.Fatalf("expected the freeze to reject holdout archives, got %v", err)
	}
}

func comparisonCorpus(t *testing.T) ([]json.RawMessage, json.RawMessage, []map[string]any) {
	t.Helper()
	dir := t.TempDir()
	sha := func(c string) string { return strings.Repeat(c, 64) }
	ids := []string{"break", "other", "required", "setup", "unclassified"}
	var receipts []registration.Receipt
	var routes, eligible []map[string]any
	scenario := live.Scenario{Config: map[string]string{}, Start: map[string]string{"seed": "known"}}
	for _, id := range ids {
		receipt := registration.Receipt{Revision: sha("e"), Registration: registration.Registration{
			ID: id, Owner: "consumer-owner", Provider: "source/provider", Target: "integration",
			Consumer: "team/consumer", ConsumerRevision: sha("a"), Assertion: id,
			AssertionRevision: sha("b"), Runner: id, Capability: id,
			Disclosure: registration.Disclosure{Audience: []string{"benchmark-owner"}, Fields: []string{"outcome"}},
		}}
		receipts = append(receipts, receipt)
		routes = append(routes, map[string]any{"owner": "consumer-owner", "consumer": "team/consumer", "runner": id,
			"command": []string{os.Args[0], "-test.run=^TestBenchmarkRunner$", "--", id}})
		var prerequisites []string
		if id == "break" || id == "required" {
			prerequisites = []string{"consumer-owner/team/consumer/setup"}
		}
		eligible = append(eligible, map[string]any{"registrationIdentity": receipt.Identity(), "required": id == "required",
			"prerequisites": prerequisites, "scenario": scenario, "seed": "known", "environment": "fixture"})
	}
	routePath := filepath.Join(dir, "routes.json")
	writeJSON(t, routePath, routes)
	writeJSON(t, filepath.Join(dir, "index.json"), map[string]any{"version": 2, "publications": [][]registration.Receipt{receipts}})
	var archives []json.RawMessage
	var observed []map[string]any
	for pr := 1; pr <= 5; pr++ {
		input := live.Input{PR: registration.PullRequest{Number: pr, Head: fmt.Sprintf("%064x", pr)},
			Base: sha("b"), BaselineSHA: sha("c"), CandidateSHA: sha("d")}
		pop, err := registration.Pin(dir, "source/provider", "integration", input.PR)
		if err != nil {
			t.Fatal(err)
		}
		var reports []map[string]any
		records := []map[string]any{{"kind": "setup", "recordID": "owner/setup", "environment": "fixture", "paidMilliseconds": 50}}
		for selector, cost := range map[string]int{"full-control": 10, "declared-dependency": 5,
			"shape-sampling": 5, "recent-failure": 5, "argus": 5} {
			records = append(records, map[string]any{"kind": "selector", "recordID": "owner/selector/" + selector,
				"selector": selector, "paidMilliseconds": cost})
		}
		for _, item := range pop.Obligations {
			request := input
			request.Identity, request.Scenario = item.Identity(), &scenario
			report, err := live.Collect(request, item.Receipt, pop.SnapshotRevision, routePath, dir)
			if err != nil {
				t.Fatal(err)
			}
			paid := 150
			switch item.Registration.ID {
			case "required", "setup":
				paid = 25
			case "break":
				paid = 75
			}
			for _, attempt := range report.Attempts {
				records = append(records, map[string]any{"kind": "attempt", "recordID": "owner/attempt/" + attempt.Producer + "/" + attempt.ID,
					"producer": attempt.Producer, "attemptID": attempt.ID, "paidMilliseconds": paid})
			}
			reports = append(reports, map[string]any{"report": report})
		}
		data := map[string]any{
			"pullRequest": input.PR, "base": input.Base, "baselineSHA256": input.BaselineSHA, "candidateSHA256": input.CandidateSHA,
			"snapshot": pop, "eligible": eligible, "completedAt": fmt.Sprintf("2026-01-%02dT12:00:00Z", pr),
			"observations": reports, "lineage": map[string]any{"cohort": "natural", "enrolledAt": fmt.Sprintf("2026-01-%02dT00:00:00Z", pr)},
		}
		var archived json.RawMessage
		if err := runBenchmark(t, "archive", data, &archived); err != nil {
			t.Fatal(err)
		}
		var reconciled struct {
			Archive json.RawMessage
			Costs   map[string]any
			Gaps    []string
		}
		costImport := map[string]any{"archive": archived, "workflow": fixtureCostWorkflow, "workerClass": "linux-ci",
			"export": map[string]any{"episode": benchmarkEpisodeID(t, archived), "workflow": fixtureCostWorkflow,
				"workerClass": "linux-ci", "source": fixtureCostSource, "records": records}}
		if err := runBenchmark(t, "import-costs", costImport, &reconciled); err != nil {
			t.Fatal(err)
		}
		if len(reconciled.Gaps) != 0 {
			t.Fatalf("complete comparison cost export left gaps: %v", reconciled.Gaps)
		}
		archives = append(archives, reconciled.Archive)
		observed = append(observed, reconciled.Costs)
	}
	var split json.RawMessage
	if err := runBenchmark(t, "split", map[string]any{"episodes": archives}, &split); err != nil {
		t.Fatal(err)
	}
	return archives, split, observed
}

func TestBenchmarkFreezesCalibratedCapsAndOrdersWithoutHoldoutControls(t *testing.T) {
	archives, manifest, observed := comparisonCorpus(t)
	dir := t.TempDir()
	binary := os.Getenv("RV_ARGUS_ORDERED_SCHEDULE")
	if binary == "" {
		// The producer fixture captures serial results for this one case. The
		// same benchmark test can run the published Argus binary unchanged.
		binary = filepath.Join(dir, "argus-schedule-fixture")
		script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run=^TestOrderedSchedulerFixture$ -- scheduler\n", os.Args[0])
		if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	bytes, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	binarySHA := fmt.Sprintf("%x", sha256.Sum256(bytes))
	var inputSplit struct {
		Groups []struct {
			Episodes []fixtureHistoryEpisode
		}
	}
	if err := json.Unmarshal(manifest, &inputSplit); err != nil {
		t.Fatal(err)
	}
	var policies []map[string]any
	var calibration []map[string]any
	for _, i := range []int{3, 4} {
		var enrolled map[string]any
		if err := json.Unmarshal(archives[i], &enrolled); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"version", "checks", "controlComplete", "costsComplete", "exclusions", "completedAt"} {
			delete(enrolled, key)
		}
		episode := inputSplit.Groups[i].Episodes[0].ID
		prefix := "consumer-owner/team/consumer/"
		shapes := map[string]any{
			prefix + "break": map[string]any{"operation": "read", "assertionClass": "contract"},
			prefix + "other": map[string]any{"operation": "read", "assertionClass": "contract"},
			prefix + "setup": map[string]any{"operation": "boot", "assertionClass": "smoke"},
		}
		approx := map[string]int64{}
		for _, id := range []string{"break", "other", "required", "setup", "unclassified"} {
			approx[prefix+id] = 100
		}
		policies = append(policies, map[string]any{
			"episode": episode, "enrollment": enrolled, "source": "fixture:reviewed-policy",
			"recordedAt": fmt.Sprintf("2026-01-%02dT00:00:00Z", i+1), "workerClass": "linux-ci",
			"changedCapabilities": []string{"break"}, "changedOperations": []string{"read"},
			"dependencyEdges": []map[string]string{{"from": "other", "to": "middle"}, {"from": "middle", "to": "break"}}, "shapes": shapes,
			"estimate": map[string]any{"source": "fixture:pre-cutoff-reviewed-cost", "checkMilliseconds": approx,
				"setupMilliseconds": map[string]int64{"fixture": 25}, "selectorMilliseconds": 5},
			"dependencyDecision": "eligible",
		})
		if i == 3 {
			calibration = append(calibration, observed[i])
		}
	}
	input := map[string]any{"split": manifest, "archives": archives[:4], "policies": policies, "calibrationCosts": calibration,
		"scheduler": map[string]any{"executable": binary, "sha256": binarySHA, "timeoutMilliseconds": 2000,
			"producerRevision": fixtureProducerRevision, "requestVersion": "argus.dev/predictive-ordered-schedule-request/v1",
			"responseVersion": "argus.dev/predictive-ordered-schedule/v1"}}
	if dir := os.Getenv("RV_BENCHMARK_FIXTURE_DIR"); dir != "" {
		writeJSON(t, filepath.Join(dir, "freeze-input.json"), input)
		writeJSON(t, filepath.Join(dir, "holdout-archive.json"), archives[4])
	}
	var baseline json.RawMessage
	if err := runBenchmark(t, "freeze", input, &baseline); err != nil {
		t.Fatal(err)
	}
	for _, completedAt := range []string{"2026-01-05T00:00:00Z", "2026-01-05T12:00:00Z"} {
		t.Run("late calibration "+completedAt, func(t *testing.T) {
			var late map[string]any
			if err := json.Unmarshal(archives[3], &late); err != nil {
				t.Fatal(err)
			}
			late["completedAt"] = completedAt
			lateArchive, err := json.Marshal(late)
			if err != nil {
				t.Fatal(err)
			}
			lateArchives := slices.Clone(archives)
			lateArchives[3] = lateArchive
			lateInput := maps.Clone(input)
			lateInput["archives"] = lateArchives[:4]
			var sealed, unsealed, frozen json.RawMessage
			if err := runBenchmark(t, "split", map[string]any{"episodes": lateArchives, "sealHoldout": true}, &sealed); err != nil {
				t.Fatal(err)
			}
			lateInput["split"] = sealed
			if err := runBenchmark(t, "freeze", lateInput, &frozen); err == nil || !strings.Contains(err.Error(), "must complete before the earliest holdout enrollment") {
				t.Fatalf("sealed holdout used calibration from %s: %v", completedAt, err)
			}
			if err := runBenchmark(t, "split", map[string]any{"episodes": lateArchives}, &unsealed); err != nil {
				t.Fatal(err)
			}
			lateInput["split"] = unsealed
			if err := runBenchmark(t, "freeze", lateInput, &frozen); err != nil {
				t.Fatalf("legacy unsealed split was rejected: %v", err)
			}
		})
	}
	var freeze struct {
		Cohorts []struct {
			Cohort     string
			Caps       map[string]int64
			Comparator string
		}
		Schedules []struct {
			Episode string
			Split   string
			Arms    []struct {
				Arm               string
				Order             []string
				Fallback          string
				Schedules         map[string]json.RawMessage
				CalibrationReplay map[string]struct {
					Completed []struct {
						ID                    string
						WithinCap             bool
						CompletedMilliseconds int64
					}
					PaidMilliseconds int64
					RequiredOverrun  bool
				}
			}
		}
	}
	if err := json.Unmarshal(baseline, &freeze); err != nil {
		t.Fatal(err)
	}
	if len(freeze.Cohorts) != 1 || freeze.Cohorts[0].Cohort != "natural" ||
		!reflect.DeepEqual(freeze.Cohorts[0].Caps, map[string]int64{"25": 246, "50": 492, "75": 738}) ||
		freeze.Cohorts[0].Comparator != "declared-dependency" {
		t.Fatalf("unexpected frozen calibration: %+v", freeze.Cohorts)
	}
	if len(freeze.Schedules) != 2 || freeze.Schedules[1].Split != "holdout" || len(freeze.Schedules[1].Arms) != 4 {
		t.Fatalf("missing four-arm schedules: %+v", freeze.Schedules)
	}
	first := freeze.Schedules[0].Arms[0].CalibrationReplay["50"]
	if len(first.Completed) != 4 || first.Completed[0].CompletedMilliseconds != 105 ||
		!first.Completed[2].WithinCap || first.Completed[2].CompletedMilliseconds != 380 ||
		first.Completed[3].WithinCap || first.PaidMilliseconds != 680 {
		t.Fatalf("paired replay lost a prerequisite, retry or exact paid cutoff: %+v", first)
	}
	last := freeze.Schedules[1].Arms
	for _, arm := range last {
		if len(arm.Order) != 5 || !strings.HasSuffix(arm.Order[0], "/break") {
			t.Fatalf("%s did not lead with the direct, matching, or recently failed registration: %v", arm.Arm, arm.Order)
		}
		if arm.Arm == "argus" && (arm.Fallback != "declared-dependency:model-unavailable" || !slices.Equal(arm.Order, last[0].Order)) {
			t.Fatalf("model failure did not use the supported dependency order: %+v", arm)
		}
	}

	// Rebuild the pinned split after changing both the holdout outcome and
	// actual runtimes. The corpus identity changes and the schedules do not.
	mutated := mutateHoldout(t, archives[4])
	all := append(slices.Clone(archives[:4]), mutated)
	var changedSplit json.RawMessage
	if err := runBenchmark(t, "split", map[string]any{"episodes": all}, &changedSplit); err != nil {
		t.Fatal(err)
	}
	input["split"] = changedSplit
	var second json.RawMessage
	if err := runBenchmark(t, "freeze", input, &second); err != nil {
		t.Fatal(err)
	}
	if string(second) == string(baseline) {
		t.Fatal("changed holdout controls did not change the pinned corpus")
	}
	if got := frozenArmBytes(t, second); !reflect.DeepEqual(got, frozenArmBytes(t, baseline)) {
		t.Fatal("holdout labels or runtimes changed the frozen arm schedules")
	}

	baseDigest := fmt.Sprintf("%x", sha256.Sum256(baseline))
	costs := observed[4]
	var replay struct {
		FullControl struct{ PaidMilliseconds int64 }
		Arms        []struct {
			Arm  string
			Caps map[string]struct {
				PaidMilliseconds int64
				RequiredOverrun  bool
			}
		}
	}
	request := map[string]any{"freeze": baseline, "freezeSHA256": baseDigest, "archive": archives[4], "costs": costs}
	if err := runBenchmark(t, "replay", request, &replay); err != nil {
		t.Fatal(err)
	}
	if replay.FullControl.PaidMilliseconds != 985 || len(replay.Arms) != 4 || replay.Arms[0].Caps["50"].PaidMilliseconds != 680 {
		t.Fatalf("holdout replay lost full-control cost or arm coverage: %+v", replay)
	}
	t.Run("scorecard", func(t *testing.T) {
		scoreInput := map[string]any{"freeze": baseline, "freezeSHA256": baseDigest, "split": manifest,
			"archives": []json.RawMessage{archives[4]}, "costs": []map[string]any{costs}}
		var score struct {
			Comparator string
			Decision   struct {
				Recommendation string
			}
			Caps map[string]struct {
				All struct {
					Arms map[string]struct {
						YieldPer100RunnerMinutes float64
						ConfirmedExpectations    int
						PaidMilliseconds         int64
						FirstFindings            map[string]int64
						MissedChangeConsumers    []json.RawMessage
					}
				}
			}
		}
		if err := runBenchmark(t, "scorecard", scoreInput, &score); err != nil {
			t.Fatal(err)
		}
		argus := score.Caps["50"].All.Arms["argus"]
		if score.Comparator != "declared-dependency" || score.Decision.Recommendation != "retain deterministic selection" ||
			argus.ConfirmedExpectations != 1 || argus.PaidMilliseconds != 680 || len(argus.FirstFindings) != 1 ||
			len(argus.MissedChangeConsumers) != 0 || argus.YieldPer100RunnerMinutes < 8823 || argus.YieldPer100RunnerMinutes > 8824 {
			t.Fatalf("unexpected primary score: %+v, Argus: %+v", score, argus)
		}
		if misses := score.Caps["25"].All.Arms["argus"].MissedChangeConsumers; len(misses) != 1 {
			t.Fatalf("sensitivity cutoff must show the missed change and consumer: %s", misses)
		}
		t.Run("paid costs", func(t *testing.T) {
			for _, test := range []struct {
				name, field, key string
				value            any
				omit             bool
				gap, reject      string
				wantPaidMS       int64
			}{
				{name: "missing selector", field: "selectorMilliseconds", key: "argus", omit: true, gap: `paid selector cost missing for "argus"`},
				{name: "null selector", field: "selectorMilliseconds", key: "argus", gap: `paid selector cost missing for "argus"`},
				{name: "missing setup", field: "setupMilliseconds", key: "fixture", omit: true, gap: `paid setup cost missing for "fixture"`},
				{name: "null setup", field: "setupMilliseconds", key: "fixture", gap: `paid setup cost missing for "fixture"`},
				{name: "zero selector", field: "selectorMilliseconds", key: "argus", value: 0, wantPaidMS: 675},
				{name: "zero setup", field: "setupMilliseconds", key: "fixture", value: 0, wantPaidMS: 630},
				{name: "negative selector", field: "selectorMilliseconds", key: "argus", value: -1, reject: "selector"},
				{name: "extra setup", field: "setupMilliseconds", key: "other", value: 1, reject: "setup"},
				{name: "malformed setup", field: "setupMilliseconds", key: "fixture", value: "unknown", reject: "cannot unmarshal"},
				{name: "wrong worker", field: "workerClass", value: "other", reject: "worker class"},
				{name: "missing source", field: "source", value: " ", reject: "evidence source"},
				{name: "wrong episode", field: "episode", value: "other", reject: "unexpected or duplicate holdout cost evidence"},
			} {
				t.Run(test.name, func(t *testing.T) {
					report := maps.Clone(costs)
					if test.key == "" {
						report[test.field] = test.value
					} else {
						amounts := maps.Clone(costs[test.field].(map[string]any))
						if test.omit {
							delete(amounts, test.key)
						} else {
							amounts[test.key] = test.value
						}
						report[test.field] = amounts
					}
					input := maps.Clone(scoreInput)
					input["costs"] = []map[string]any{report}
					if test.field == "workerClass" {
						delete(input, "archives")
					}
					var scored struct {
						Episodes []struct {
							PaidCostsSHA256 string
							EvidenceGaps    []string
							Replay          *struct{}
						}
						Caps map[string]struct {
							All struct {
								PRGroups int
								Arms     map[string]struct{ PaidMilliseconds int64 }
							}
						}
					}
					err := runBenchmark(t, "scorecard", input, &scored)
					if test.reject != "" {
						if err == nil || !strings.Contains(err.Error(), test.reject) {
							t.Fatalf("want rejection containing %q, got %v", test.reject, err)
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					if len(scored.Episodes) != 1 || scored.Episodes[0].PaidCostsSHA256 == "" {
						t.Fatalf("paid report identity was lost: %+v", scored.Episodes)
					}
					episode := scored.Episodes[0]
					primary := scored.Caps["50"].All
					groups := primary.PRGroups
					if test.gap != "" {
						if groups != 0 || episode.Replay != nil || !slices.Equal(episode.EvidenceGaps, []string{test.gap}) {
							t.Fatalf("incomplete paid evidence should produce %q and exclude the group, got %+v and %d groups", test.gap, episode, groups)
						}
						replayInput := maps.Clone(request)
						replayInput["costs"] = report
						if err := runBenchmark(t, "replay", replayInput, new(json.RawMessage)); err == nil || !strings.Contains(err.Error(), test.gap) {
							t.Fatalf("single-episode replay should reject %q, got %v", test.gap, err)
						}
						return
					}
					if groups != 1 || episode.Replay == nil || len(episode.EvidenceGaps) != 0 {
						t.Fatalf("measured zero should preserve the scored group, got %+v and %d groups", episode, groups)
					}
					if duration := primary.Arms["argus"].PaidMilliseconds; duration != test.wantPaidMS {
						t.Fatalf("measured zero should charge %d ms in the Argus arm, got %d ms", test.wantPaidMS, duration)
					}
				})
			}
		})
		scoreInput["split"] = changedSplit
		if err := runBenchmark(t, "scorecard", scoreInput, new(json.RawMessage)); err == nil || !strings.Contains(err.Error(), "pinned split") {
			t.Fatalf("scorecard accepted a different split: %v", err)
		}
		scoreInput["split"], scoreInput["archives"] = manifest, []json.RawMessage{mutated}
		if err := runBenchmark(t, "scorecard", scoreInput, new(json.RawMessage)); err == nil || !strings.Contains(err.Error(), "pinned holdout archive") {
			t.Fatalf("scorecard accepted a different archive: %v", err)
		}
		delete(scoreInput, "archives")
		var incomplete struct {
			Episodes []struct{ EvidenceGaps []string }
		}
		if err := runBenchmark(t, "scorecard", scoreInput, &incomplete); err != nil {
			t.Fatal(err)
		}
		if len(incomplete.Episodes) != 1 || !slices.Equal(incomplete.Episodes[0].EvidenceGaps, []string{"holdout archive missing"}) {
			t.Fatalf("omitted holdout evidence was not reported: %+v", incomplete)
		}
	})

	request["archive"] = mutated
	if err := runBenchmark(t, "replay", request, &replay); err == nil || !strings.Contains(err.Error(), "pinned holdout archive") {
		t.Fatalf("replay accepted mutated evidence against the old freeze: %v", err)
	}
	request["freeze"], request["freezeSHA256"] = second, fmt.Sprintf("%x", sha256.Sum256(second))
	if err := runBenchmark(t, "replay", request, &replay); err != nil {
		t.Fatal(err)
	}
	if !replay.Arms[0].Caps["25"].RequiredOverrun || replay.Arms[0].Caps["25"].PaidMilliseconds != 40055 {
		t.Fatalf("required overrun dropped its mandatory checks or realized costs: %+v", replay.Arms[0])
	}

	var history []fixtureHistoryEpisode
	for _, group := range inputSplit.Groups[:4] {
		history = append(history, group.Episodes...)
	}
	policies[0]["model"] = fixtureArgusDecision(t, "2026-01-04T00:00:00Z", history[:3], false)
	policies[1]["model"] = fixtureArgusDecision(t, "2026-01-05T00:00:00Z", history, true)
	prefix := "consumer-owner/team/consumer/"
	policies[0]["estimate"].(map[string]any)["checkMilliseconds"].(map[string]int64)[prefix+"unclassified"] = 200
	model := policies[0]["model"].(map[string]any)["evidence"].(map[string]any)
	additional := model["additionalCheckMilliseconds"].(map[string]int64)
	additional[prefix+"unclassified"] = 100
	delete(additional, prefix+"other")
	input["split"] = manifest
	if err := runBenchmark(t, "freeze", input, new(json.RawMessage)); err == nil {
		t.Fatal("accepted additional costs with incomplete coverage")
	}
	additional[prefix+"other"] = -1
	if err := runBenchmark(t, "freeze", input, new(json.RawMessage)); err == nil {
		t.Fatal("accepted a negative added paired cost")
	}
	additional[prefix+"other"] = 0
	crosswalk := model["history"].(map[string]any)
	link := crosswalk["owner-episode-1"].(map[string]any)
	delete(crosswalk, "owner-episode-1")
	if err := runBenchmark(t, "freeze", input, new(json.RawMessage)); err == nil || !strings.Contains(err.Error(), "complete reviewed pre-cutoff controls") {
		t.Fatalf("freeze accepted omitted training history: %v", err)
	}
	crosswalk["owner-episode-1"] = link
	link["archiveSHA256"] = history[1].ArchiveSHA256
	if err := runBenchmark(t, "freeze", input, new(json.RawMessage)); err == nil || !strings.Contains(err.Error(), "complete reviewed pre-cutoff controls") {
		t.Fatalf("freeze accepted the wrong training archive digest: %v", err)
	}
	link["archiveSHA256"] = history[0].ArchiveSHA256
	observations := link["observations"].(map[string]string)
	observations[fixtureDigest("owner-episode-1")] = fixtureDigest("unreviewed coordinates")
	if err := runBenchmark(t, "freeze", input, new(json.RawMessage)); err == nil || !strings.Contains(err.Error(), "complete reviewed pre-cutoff controls") {
		t.Fatalf("freeze accepted unbound owner observation coordinates: %v", err)
	}
	observations[fixtureDigest("owner-episode-1")] = fixtureDigest("coordinates")
	freeze.Schedules = nil
	if err := runBenchmark(t, "freeze", input, &freeze); err != nil {
		t.Fatal(err)
	}
	learned := freeze.Schedules[0].Arms[3]
	if learned.Fallback != "" || !strings.HasSuffix(learned.Order[0], "/other") || !strings.HasSuffix(learned.Order[1], "/unclassified") {
		t.Fatalf("learned arm did not rank Argus probabilities by paired cost: %+v", learned)
	}
	abstention := freeze.Schedules[1].Arms[3]
	if abstention.Fallback != "full-control:argus-abstention" {
		t.Fatalf("Argus abstention did not preserve full control: %+v", abstention)
	}
	var projected struct {
		Order    []string
		Selected []struct {
			ID      string
			StartMS int64
			EndMS   int64
		}
	}
	for _, arm := range freeze.Schedules[0].Arms {
		if err := json.Unmarshal(arm.Schedules["75"], &projected); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(projected.Order, arm.Order) || !slices.ContainsFunc(projected.Selected, func(step struct {
			ID      string
			StartMS int64
			EndMS   int64
		}) bool {
			return step.ID == prefix+"unclassified" && step.EndMS-step.StartMS == 200
		}) {
			t.Fatalf("%s schedule did not preserve the order and shared 100+100 paired cost: %+v", arm.Arm, projected)
		}
	}
	var full struct {
		Mode       string
		Selected   []any
		OmittedIDs []any
	}
	if err := json.Unmarshal(abstention.Schedules["25"], &full); err != nil {
		t.Fatal(err)
	}
	if full.Mode != "full-control" || len(full.Selected) != 5 || len(full.OmittedIDs) != 0 {
		t.Fatalf("Argus abstention lost coverage: %+v", full)
	}
}

type fixtureHistoryEpisode struct {
	ID, ArchiveSHA256, FeatureCutoff string
}

func fixtureArgusDecision(t *testing.T, cutoff string, history []fixtureHistoryEpisode, abstain bool) map[string]any {
	t.Helper()
	prefix := "consumer-owner/team/consumer/"
	names := []string{"break", "other", "required", "setup", "unclassified"}
	candidateIDs := map[string]string{}
	additional := map[string]int64{}
	var ids []string
	for _, name := range names {
		id := fixtureDigest(name)
		candidateIDs[prefix+name], additional[prefix+name] = id, 0
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var costs, gates []map[string]any
	for _, name := range names {
		id := candidateIDs[prefix+name]
		probability, bin := .1, 1
		switch name {
		case "unclassified":
			probability, bin = .9, 9
		case "other":
			probability, bin = .49, 4
		}
		deps := []string{}
		if name == "break" || name == "required" {
			deps = []string{candidateIDs[prefix+"setup"]}
		}
		costs = append(costs, map[string]any{"id": id, "durationMs": 100, "coldStartDurationMs": 150, "source": "training-p90",
			"samples": 1, "environment": "runner", "dependencies": deps})
		prior, reasons := 1, []string{}
		if abstain && name == "break" {
			prior, reasons = 0, []string{"cold-start"}
		}
		gates = append(gates, map[string]any{"id": id, "probability": probability, "calibrationBin": bin,
			"calibrationSource": "cohort", "priorControls": prior, "cohortExamples": 3, "binExamples": 3, "reasons": reasons,
			"repositoryKey": fixtureDigest("repository"), "family": "functional-api"})
	}
	mode := "eligible"
	required := []string{}
	if abstain {
		mode, required = "full-control", ids
	}
	manifest, index, request, constraints := fixtureDigest("manifest"), fixtureDigest("index"), fixtureDigest("request"), fixtureDigest("constraints")
	crosswalk := map[string]any{}
	var records []map[string]any
	var trainingIDs []string
	for n, record := range history {
		day := n + 1
		id := fmt.Sprintf("owner-episode-%d", day)
		observation, coordinates := fixtureDigest(id), fixtureDigest("coordinates")
		crosswalk[id] = map[string]any{"episode": record.ID, "archiveSHA256": record.ArchiveSHA256, "observations": map[string]string{observation: coordinates}}
		records = append(records, map[string]any{"id": id, "provider": "source/provider", "pullRequest": day,
			"head": fmt.Sprintf("%064x", day), "base": strings.Repeat("b", 64), "featureCutoffAt": record.FeatureCutoff,
			"observations": []map[string]string{{"sha256": observation, "coordinates": coordinates, "controlAttemptId": id,
				"controlStartedAt":   fmt.Sprintf("2026-01-%02dT01:00:00Z", day),
				"controlCompletedAt": fmt.Sprintf("2026-01-%02dT02:00:00Z", day)}}})
		trainingIDs = append(trainingIDs, id)
	}
	replay := map[string]any{"windowStartAt": cutoff, "windowEndAt": "2026-01-06T00:00:00Z", "episodes": records}
	replayBytes, err := json.Marshal(replay)
	if err != nil {
		t.Fatal(err)
	}
	replaySHA := fixtureDigest(string(replayBytes))
	fitCount := len(trainingIDs) - 1
	document := map[string]any{
		"apiVersion": "argus.dev/predictive-decisions/v1", "requestSha256": request, "trainingIndexSha256": index,
		"trainingReplaySha256": replaySHA, "trainingReplay": replay,
		"costs": map[string]any{"apiVersion": "argus.dev/predictive-stage-cost/v1", "constraintsSha256": constraints, "episodes": []map[string]any{{
			"id": "owner-decision", "featureCutoffAt": cutoff, "reviewedAt": "2026-01-01T00:00:00Z", "reviewId": "review-id", "reviewedBy": "reviewer",
			"manifestSha256": manifest, "tests": costs, "environments": []map[string]any{{"key": "runner", "setupDurationMs": 25}},
		}}},
		"abstention": map[string]any{"apiVersion": "argus.dev/predictive-abstention/v1",
			"calibrationVersion": "argus.dev/predictive-calibration/v1", "minimumBinExamples": 3,
			"fitEpisodeIds": trainingIDs[:fitCount], "calibrationEpisodeIds": trainingIDs[fitCount:], "episodes": []map[string]any{{
				"id": "owner-decision", "mode": mode, "evidenceState": "calibrated", "candidateTestIds": ids, "requiredTestIds": required, "tests": gates,
			}}},
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{"status": "available", "evidence": map[string]any{
		"episode": "owner-decision", "sha256": fixtureDigest(string(encoded)), "producerRevision": fixtureProducerRevision,
		"requestVersion": "argus.dev/predictive-decisions-request/v1", "requestSHA256": request, "constraintsSHA256": constraints,
		"trainingIndexSHA256": index, "trainingReplaySHA256": replaySHA, "manifestSHA256": manifest,
		"history": crosswalk, "candidateIds": candidateIDs, "environmentIds": map[string]string{"fixture": "runner"},
		"additionalCheckMilliseconds": additional, "decision": document,
	}}
}

func fixtureDigest(content string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
}

func frozenArmBytes(t *testing.T, data json.RawMessage) []json.RawMessage {
	t.Helper()
	var frozen struct {
		Schedules []struct{ Arms json.RawMessage }
	}
	if err := json.Unmarshal(data, &frozen); err != nil {
		t.Fatal(err)
	}
	var arms []json.RawMessage
	for _, plan := range frozen.Schedules {
		arms = append(arms, plan.Arms)
	}
	return arms
}

func mutateHoldout(t *testing.T, raw json.RawMessage) json.RawMessage {
	t.Helper()
	var input map[string]any
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	var observations []map[string]any
	for _, value := range input["checks"].([]any) {
		check := value.(map[string]any)
		report := check["report"].(map[string]any)
		for _, value := range report["attempts"].([]any) {
			attempt := value.(map[string]any)
			attempt["outcome"], attempt["output"] = "passed", "record"
		}
		report["finding"] = "passed"
		for _, value := range check["runnerCosts"].([]any) {
			value.(map[string]any)["paidMilliseconds"] = 10000
		}
		observations = append(observations, map[string]any{"report": report, "runnerCosts": check["runnerCosts"]})
	}
	for _, key := range []string{"version", "checks", "controlComplete", "costsComplete", "exclusions"} {
		delete(input, key)
	}
	input["observations"] = observations
	var mutated json.RawMessage
	if err := runBenchmark(t, "archive", input, &mutated); err != nil {
		t.Fatal(err)
	}
	return mutated
}

// TestOrderedSchedulerFixture serves the known serial schedules for the
// comparison corpus. Argus's own CLI can be substituted in the end-to-end test.
func TestOrderedSchedulerFixture(t *testing.T) {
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
	if request.APIVersion != "argus.dev/predictive-ordered-schedule-request/v1" || request.OverheadMS != 5 || len(request.Order) != 5 {
		t.Fatalf("unexpected Argus request: %+v", request)
	}
	prefix := "consumer-owner/team/consumer/"
	durations := map[string]int64{}
	for _, check := range request.Checks {
		durations[check.ID] = check.DurationMS
	}
	setupEnd := 30 + durations[prefix+"setup"]
	elapsed := setupEnd + durations[prefix+"required"]
	selected := []map[string]any{
		{"id": prefix + "setup", "reason": "dependency", "startMs": 30, "endMs": setupEnd},
		{"id": prefix + "required", "reason": "required", "startMs": setupEnd, "endMs": elapsed},
	}
	required := []string{prefix + "required", prefix + "setup"}
	mode, fallback := "portfolio", ""
	if request.ForceFullControl {
		mode, fallback = "full-control", "abstention"
		required = slices.Clone(request.Order)
		slices.Sort(required)
		selected[0]["reason"], selected[1]["reason"] = "fallback", "fallback"
	} else if request.BudgetMS < elapsed {
		mode = "required-over-budget"
	}
	omitted := []string{}
	for _, id := range request.Order {
		if id == prefix+"required" || id == prefix+"setup" {
			continue
		}
		if !request.ForceFullControl && request.BudgetMS < elapsed+durations[id] {
			omitted = append(omitted, id)
			continue
		}
		reason := "ranked"
		if request.ForceFullControl {
			reason = "fallback"
		}
		selected = append(selected, map[string]any{"id": id, "reason": reason, "startMs": elapsed, "endMs": elapsed + durations[id]})
		elapsed += durations[id]
	}
	slices.Sort(omitted)
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{"apiVersion": "argus.dev/predictive-ordered-schedule/v1", "mode": mode,
		"fallbackReason": fallback, "order": request.Order, "requiredIds": required, "omittedIds": omitted, "selected": selected, "estimatedDurationMs": elapsed, "overBudget": elapsed > request.BudgetMS}); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}
