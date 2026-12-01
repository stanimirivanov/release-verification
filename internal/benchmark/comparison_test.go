package benchmark_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
)

func TestBenchmarkFreezeRejectsHoldoutArchive(t *testing.T) {
	archives, split := comparisonCorpus(t)
	var frozen json.RawMessage
	err := runBenchmark(t, "freeze", map[string]any{"split": split, "archives": archives}, &frozen)
	if err == nil || !strings.Contains(err.Error(), "holdout archive") {
		t.Fatalf("expected the freeze to reject holdout archives, got %v", err)
	}
}

func comparisonCorpus(t *testing.T) ([]json.RawMessage, json.RawMessage) {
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
	for pr := 1; pr <= 5; pr++ {
		input := live.Input{PR: registration.PullRequest{Number: pr, Head: fmt.Sprintf("%064x", pr)},
			Base: sha("b"), BaselineSHA: sha("c"), CandidateSHA: sha("d")}
		pop, err := registration.Pin(dir, "source/provider", "integration", input.PR)
		if err != nil {
			t.Fatal(err)
		}
		var reports []map[string]any
		for _, item := range pop.Obligations {
			request := input
			request.Identity, request.Scenario = item.Identity(), &scenario
			report, err := live.Collect(request, item.Receipt, pop.SnapshotRevision, routePath, dir)
			if err != nil {
				t.Fatal(err)
			}
			var costs []map[string]any
			paid := 150
			switch item.Registration.ID {
			case "required", "setup":
				paid = 25
			case "break":
				paid = 75
			}
			for _, attempt := range report.Attempts {
				costs = append(costs, map[string]any{"producer": attempt.Producer, "attemptID": attempt.ID,
					"paidMilliseconds": paid, "source": "runner:cost-export"})
			}
			reports = append(reports, map[string]any{"report": report, "runnerCosts": costs})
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
		archives = append(archives, archived)
	}
	var split json.RawMessage
	if err := runBenchmark(t, "split", map[string]any{"episodes": archives}, &split); err != nil {
		t.Fatal(err)
	}
	return archives, split
}

func TestBenchmarkFreezesCalibratedCapsAndOrdersWithoutHoldoutControls(t *testing.T) {
	archives, manifest := comparisonCorpus(t)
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
			Episodes []struct{ ID string }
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
			calibration = append(calibration, map[string]any{"episode": episode, "workerClass": "linux-ci", "source": "fixture:runner-bill",
				"setupMilliseconds": map[string]int64{"fixture": 50}, "selectorMilliseconds": map[string]int64{
					"full-control": 10, "declared-dependency": 5, "shape-sampling": 5, "recent-failure": 5, "argus": 5,
				}})
		}
	}
	input := map[string]any{"split": manifest, "archives": archives[:4], "policies": policies, "calibrationCosts": calibration,
		"scheduler": map[string]any{"executable": binary, "sha256": binarySHA, "timeoutMilliseconds": 2000}}
	if dir := os.Getenv("RV_BENCHMARK_FIXTURE_DIR"); dir != "" {
		writeJSON(t, filepath.Join(dir, "freeze-input.json"), input)
		writeJSON(t, filepath.Join(dir, "holdout-archive.json"), archives[4])
	}
	var baseline json.RawMessage
	if err := runBenchmark(t, "freeze", input, &baseline); err != nil {
		t.Fatal(err)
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
	costs := map[string]any{}
	for k, v := range calibration[0] {
		costs[k] = v
	}
	costs["episode"] = freeze.Schedules[1].Episode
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

	policies[0]["model"] = fixtureArgusDecision(t, "2026-01-04T00:00:00Z", inputSplit.Groups[1].Episodes[0].ID, false)
	policies[1]["model"] = fixtureArgusDecision(t, "2026-01-05T00:00:00Z", inputSplit.Groups[1].Episodes[0].ID, true)
	input["split"] = manifest
	freeze.Schedules = nil
	if err := runBenchmark(t, "freeze", input, &freeze); err != nil {
		t.Fatal(err)
	}
	learned := freeze.Schedules[0].Arms[3]
	if learned.Fallback != "" || !strings.HasSuffix(learned.Order[0], "/unclassified") {
		t.Fatalf("learned arm did not honor Argus probabilities: %+v", learned)
	}
	abstention := freeze.Schedules[1].Arms[3]
	if abstention.Fallback != "full-control:argus-abstention" {
		t.Fatalf("Argus abstention did not preserve full control: %+v", abstention)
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

func fixtureArgusDecision(t *testing.T, cutoff, historicalEpisode string, abstain bool) map[string]any {
	t.Helper()
	prefix := "consumer-owner/team/consumer/"
	ids := []string{"break", "other", "required", "setup", "unclassified"}
	candidateIDs := map[string]string{}
	var costs, gates []map[string]any
	for _, id := range ids {
		candidateIDs[prefix+id] = id
		probability := .1
		if id == "unclassified" {
			probability = .9
		}
		deps := []string{}
		if id == "break" || id == "required" {
			deps = []string{"setup"}
		}
		costs = append(costs, map[string]any{"id": id, "durationMs": 100, "source": "training-p90", "environment": "runner", "dependencies": deps})
		gates = append(gates, map[string]any{"id": id, "probability": probability})
	}
	mode := "eligible"
	required := []string{}
	if abstain {
		mode, required = "full-control", ids
	}
	manifest := strings.Repeat("a", 64)
	index := strings.Repeat("b", 64)
	replay := strings.Repeat("c", 64)
	document := map[string]any{
		"apiVersion": "argus.dev/predictive-decisions/v1", "trainingIndexSha256": index, "trainingReplaySha256": replay,
		"costs": map[string]any{"apiVersion": "argus.dev/predictive-stage-cost/v1", "episodes": []map[string]any{{
			"id": "owner-decision", "featureCutoffAt": cutoff, "manifestSha256": manifest, "tests": costs,
			"environments": []map[string]any{{"key": "runner", "setupDurationMs": 25}},
		}}},
		"abstention": map[string]any{"apiVersion": "argus.dev/predictive-abstention/v1", "fitEpisodeIds": []string{"prior-owner-episode"}, "episodes": []map[string]any{{
			"id": "owner-decision", "mode": mode, "evidenceState": "calibrated", "candidateTestIds": ids, "requiredTestIds": required, "tests": gates,
		}}},
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{"status": "available", "evidence": map[string]any{
		"episode": "owner-decision", "sha256": fmt.Sprintf("%x", sha256.Sum256(encoded)), "trainingIndexSHA256": index, "trainingReplaySHA256": replay, "manifestSHA256": manifest,
		"history": map[string]string{"prior-owner-episode": historicalEpisode}, "candidateIds": candidateIDs, "environmentIds": map[string]string{"fixture": "runner"}, "decision": document,
	}}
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
	}
	if err := json.NewDecoder(os.Stdin).Decode(&request); err != nil {
		t.Fatal(err)
	}
	if request.APIVersion != "argus.dev/predictive-ordered-schedule-request/v1" || request.OverheadMS != 5 || len(request.Order) != 5 {
		t.Fatalf("unexpected Argus request: %+v", request)
	}
	prefix := "consumer-owner/team/consumer/"
	selected := []map[string]any{
		{"id": prefix + "setup", "reason": "dependency", "startMs": 30, "endMs": 130},
		{"id": prefix + "required", "reason": "required", "startMs": 130, "endMs": 230},
	}
	required := []string{prefix + "required", prefix + "setup"}
	elapsed := int64(230)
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
		if !request.ForceFullControl && request.BudgetMS < elapsed+100 {
			omitted = append(omitted, id)
			continue
		}
		reason := "ranked"
		if request.ForceFullControl {
			reason = "fallback"
		}
		selected = append(selected, map[string]any{"id": id, "reason": reason, "startMs": elapsed, "endMs": elapsed + 100})
		elapsed += 100
	}
	slices.Sort(omitted)
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{"apiVersion": "argus.dev/predictive-ordered-schedule/v1", "mode": mode,
		"fallbackReason": fallback, "requiredIds": required, "omittedIds": omitted, "selected": selected, "estimatedDurationMs": elapsed, "overBudget": elapsed > request.BudgetMS}); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}
